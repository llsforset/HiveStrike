package firewall

import (
	"errors"
	"fmt"
	"net"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
)

var catastrophicPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)\brm\s+-[a-z]*r[a-z]*f[a-z]*\s+(/($|\s)|/data\b|/app\b)`),
	regexp.MustCompile(`(?i)\b(mkfs|dd\s+if=.*of=/dev/|shutdown|reboot|iptables\s+-F|iptables\s+-X)\b`),
	regexp.MustCompile(`:\(\)\s*\{\s*:\|:\s*&\s*\};:`),
}

// Blanking or unsetting the injected proxy variables from inside a command.
var proxyStripPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)\bunset\s+(?:\S+\s+)*(?:http|https|all|ftp|no)_proxy\b`),
	regexp.MustCompile(`(?i)\benv\s+(?:-[a-zA-Z]+\s+)*(?:http|https|all|ftp|no)_proxy\b`),
	regexp.MustCompile(`(?i)\b(?:export\s+|env\s+)?(?:http|https|all|ftp)_proxy\s*=\s*[^\s;&|]+`),
	regexp.MustCompile(`(?i)\bno_proxy\s*=\s*[^\s;&|]*\*`),
	// No \b in front of the dashes: a word boundary never sits in front of "-",
	// which is why the first version of this pattern could not match.
	regexp.MustCompile(`(?i)(?:^|\s)--?no-?proxy(?:\s|=|$)`),
	regexp.MustCompile(`(?i)\btrust_env\s*=\s*false`),
	regexp.MustCompile(`(?i)(?:--proxy|-x)(?:=|\s+)["']{0,2}\s*(?:["'](?:[\s;&|)]|$)|[\s;&|)]|$)`),
}

var (
	reIPv4CIDR   = regexp.MustCompile(`(?:\d{1,3}\.){3}\d{1,3}/(\d{1,2})`)
	reIPv4       = regexp.MustCompile(`(?:\d{1,3}\.){3}\d{1,3}`)
	reSpecRun    = regexp.MustCompile(`\b[0-9*][0-9*.,/\-]*`)
	reHostToken  = regexp.MustCompile(`(?i)\b(?:[a-z0-9_]+(?:-[a-z0-9_]+)*\.)+[a-z]{2,}\b`)
	reAuthority  = regexp.MustCompile(`(?i)\b[a-z][a-z0-9+.-]*://(?:[^/\s@"']*@)?(\[[0-9a-f:.]+\]|[^/\s:@"']+)`)
	reUserHost   = regexp.MustCompile(`(?i)(?:^|[\s"'(=])[^@\s"'()=]{1,63}@(\[[0-9a-f:.]+\]|[a-z0-9_.-]{1,253})`)
	reHostHeader = regexp.MustCompile(`(?i)\bhost\s*:\s*["']?(\[[0-9a-f:.]+\]|[a-z0-9_.-]{1,253})`)
)

// A bare dotted word is read as a hostname only when its last label is listed
// here. Suffixes that double as file extensions or as attribute names in code
// (py, pl, sh, cc, ml, io, id, ...) are left out on purpose so that exploit.py,
// scipy.io and req.id are never taken for a host. URL and tool contexts are
// still checked whatever the suffix is.
var hostTLDs = words(`
com net org ai co me info biz xyz top site online tech club shop store team wiki
cloud host website space live studio news blog world digital global art design build
chat city community company group agency media gov edu
cn jp kr hk tw sg us uk de fr eu ru ua au ca br it es nl se no fi dk ch at be ie nz
mx ar cl za tr il ae sa my th vn ph pt gr cz hu ro bg sk si hr lt lv ee is lu mt
cy ge az kz by uz mn pk bd lk np ir iq sy jo lb qa kw bh om ye ma tn dz ly eg ng ke
gh tz ug et zw zm mw mz ao na bw sz ls mg mu sc rw bi dj er ss sd td ne bf bj tg ci
lr sl gn gw sn gm cv mr eh yt re km tf nc pf ws to cx hm nf ck nu tl um gu mp pr vi
as ag bs bb tt ht cm do gt hn sv ni cr pa ve gy sr gf pe bo uy ec im am fm pm dm tm
vg tc ms kn lc vc gd bm ky je gg al ad li mc sm va mk
internal lan corp home lab box htb thm intranet priv arpa sandbox arena ctf target
challenge contest
`)

// A dotted word directly after one of these is always a host, whatever its suffix.
var netTools = words(`
curl wget nmap nc ncat netcat ssh scp sftp ping telnet ftp http https httpx dig
nslookup host nikto whatweb hydra medusa smbclient smbget showmount rpcclient
winexe ldapsearch snmpwalk mysql psql mongo mongosh redis-cli socat openssl sslscan
testssl.sh netexec nxc crackmapexec evil-winrm xfreerdp rdesktop rsync tftp chisel
`)

var hostFlags = words(`
--host --hostname --url --target --targets --server --address --endpoint --domain
--ip --resolve --connect --website --rhosts
`)

// Tools whose arguments use user@host; only then is name@domain read as a host.
var atHostTools = words(`
ssh scp sftp rsync ftp smbclient mysql psql mongo mongosh redis-cli nc ncat telnet
winexe rpcclient wsmancmd
`)

func words(list string) map[string]struct{} {
	out := make(map[string]struct{})
	for _, w := range strings.Fields(list) {
		out[w] = struct{}{}
	}
	return out
}

// CheckCommand is the in-process fence for one shell line. It refuses destructive
// patterns, proxy stripping, credential files, out-of-scope addresses that are
// written out literally, and scans wider than a /16. It cannot see addresses a
// program derives on its own; the egress proxy is the layer that decides on the
// resolved IP.
// credentialIsolation is set once at start-up by the app, after it knows
// whether model-steered subprocesses really run as a different user.
var credentialIsolation atomic.Bool

// SetCredentialIsolation tells the command guard whether model subprocesses are
// separated from the engine by file permission.
func SetCredentialIsolation(on bool) { credentialIsolation.Store(on) }

func CheckCommand(cmd string, scope *Scope) error {
	for _, re := range catastrophicPatterns {
		if re.MatchString(cmd) {
			return denyCommand(scope, re.String(), "dangerous command pattern", "")
		}
	}
	for _, re := range proxyStripPatterns {
		if re.MatchString(cmd) {
			return denyCommand(scope, re.String(), "removes or overrides the injected proxy variables", "")
		}
	}
	low := strings.ToLower(cmd)
	// Without privilege separation the engine and its bees share a user, and
	// /proc/<engine pid>/environ would hand over the arena token and the model
	// keys. With it the file is out of reach by permission, and reading the
	// environment of a vulnerable target is an ordinary way to collect a flag.
	if strings.Contains(low, "/proc") && strings.Contains(low, "environ") && !credentialIsolation.Load() {
		return denyCommand(scope, "/proc/*/environ", "reads the environment of another process", "")
	}
	protected := []string{"hivestrike.db", "/app/config.yaml"}
	if scope != nil {
		if p := scope.ProtectedPaths(); len(p) > 0 {
			protected = append(protected, p...)
		}
	}
	// A credential file is refused by the paths the command names, not by
	// its name appearing somewhere in the command: "echo hivestrike.db is not
	// to be read" names no file.
	for _, path := range scope.commandPaths(cmd) {
		for _, p := range protected {
			// A file and what lies beside its name: hivestrike.db-wal and
			// -shm belong to hivestrike.db. A protected name without a
			// directory (the built-in default) is looked for as the name of
			// the file.
			if strings.HasPrefix(path, p) || (!strings.Contains(p, "/") && strings.HasPrefix(filepath.Base(path), p)) {
				return denyCommand(scope, p, "reads an engine credential file ("+engineFileRefusal+")", "")
			}
		}
	}
	// The engine's own directories: the records of other bees, the files of
	// other challenges, the logs. What a bee works with is open inside them.
	for _, p := range scope.enginePaths(cmd) {
		return denyCommand(scope, p, "reads the engine's own files ("+engineFileRefusal+")", "")
	}
	if scope == nil {
		return nil
	}
	if err := checkAddresses(cmd, scope); err != nil {
		return err
	}
	return checkHostNames(cmd, scope)
}

func checkAddresses(cmd string, scope *Scope) error {
	for _, m := range reIPv4CIDR.FindAllStringSubmatch(cmd, -1) {
		prefix := 32
		fmt.Sscanf(m[1], "%d", &prefix)
		if prefix > 16 || isLocalLiteral(strings.SplitN(m[0], "/", 2)[0]) {
			continue
		}
		return denyCommand(scope, m[0], "refused wide scan", "")
	}
	for _, m := range reSpecRun.FindAllStringIndex(cmd, -1) {
		end := m[1]
		if end < len(cmd) && (isWordByte(cmd[end]) || cmd[end] == '.' || cmd[end] == '/') {
			continue
		}
		lo, hi, ok := parseTargetSpec(strings.TrimRight(cmd[m[0]:end], ".,-/"))
		if !ok {
			continue
		}
		size := uint64(1)
		for i := range lo {
			size *= uint64(hi[i]-lo[i]) + 1
		}
		if size == 1 {
			continue // a plain literal, covered below
		}
		if size > 65536 {
			return denyCommand(scope, cmd[m[0]:end], "refused wide scan", "")
		}
		if !rangeAllowed(lo, hi, size, scope) {
			return denyCommand(scope, cmd[m[0]:end], "scan range leaves the challenge scope", "")
		}
	}
	for _, ip := range reIPv4.FindAllString(cmd, -1) {
		if isLocalLiteral(ip) || scope.Allows(ip, nil) {
			continue
		}
		return denyCommand(scope, ip, "forbidden address", ip)
	}
	return nil
}

func checkHostNames(cmd string, scope *Scope) error {
	always := map[string]bool{}
	for _, m := range reAuthority.FindAllStringSubmatch(cmd, -1) {
		markHost(always, m[1])
	}
	for _, m := range reHostHeader.FindAllStringSubmatch(cmd, -1) {
		markHost(always, m[1])
	}
	if mentionsWord(cmd, atHostTools) {
		for _, m := range reUserHost.FindAllStringSubmatch(cmd, -1) {
			markHost(always, m[1])
		}
	}
	for _, m := range reHostToken.FindAllStringIndex(cmd, -1) {
		tok := strings.ToLower(cmd[m[0]:m[1]])
		if net.ParseIP(tok) != nil {
			continue // literals are handled by checkAddresses
		}
		if !always[tok] {
			prev := prevWord(cmd[:m[0]])
			_, afterTool := netTools[prev]
			_, afterFlag := hostFlags[prev]
			_, knownSuffix := hostTLDs[lastLabel(tok)]
			if !afterTool && !afterFlag && !knownSuffix {
				continue
			}
		}
		if isLocalHost(tok) || scope.Allows(tok, nil) {
			continue
		}
		return denyCommand(scope, tok, "forbidden host reference", tok)
	}
	return nil
}

func markHost(dst map[string]bool, raw string) {
	h := normalizeHost(splitHostPort(strings.Trim(raw, "\"'")))
	if h != "" {
		dst[h] = true
	}
}

func isLocalHost(host string) bool {
	return host == "localhost" || isLocalLiteral(host)
}

func isLocalLiteral(ip string) bool {
	parsed := net.ParseIP(ip)
	return parsed != nil && (parsed.IsLoopback() || parsed.IsUnspecified())
}

func isWordByte(c byte) bool {
	return c == '_' || (c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

func lastLabel(host string) string {
	if i := strings.LastIndexByte(host, '.'); i >= 0 {
		return host[i+1:]
	}
	return ""
}

func prevWord(prefix string) string {
	if i := strings.LastIndexAny(prefix, " \t\n\"'(`;|&="); i >= 0 {
		prefix = prefix[i+1:]
	}
	return strings.Trim(prefix, "\"'")
}

func mentionsWord(cmd string, set map[string]struct{}) bool {
	for _, w := range strings.FieldsFunc(cmd, func(r rune) bool {
		return !(r == '_' || r == '.' || r == '-' || r == '/' || (r >= '0' && r <= '9') || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z'))
	}) {
		if _, ok := set[strings.ToLower(w)]; ok {
			return true
		}
	}
	return false
}

// parseTargetSpec understands the nmap target grammar for one IPv4 range:
// 10.0.1.*, 10.0.1.5-20, 10.0.1,2.5 and plain addresses, with an optional /prefix.
func parseTargetSpec(s string) (lo, hi [4]uint32, ok bool) {
	if i := strings.IndexByte(s, '/'); i >= 0 {
		s = s[:i]
	}
	parts := strings.Split(s, ".")
	if len(parts) != 4 {
		return lo, hi, false
	}
	for i, p := range parts {
		low, high, seen := uint32(255), uint32(0), false
		for _, item := range strings.Split(p, ",") {
			item = strings.TrimSpace(item)
			if item == "" || item == "*" {
				low, high, seen = 0, 255, true
				continue
			}
			a, b := parseOctet(item), uint32(0)
			if j := strings.IndexByte(item, '-'); j >= 0 {
				a, b = parseOctet(item[:j]), parseOctet(item[j+1:])
				if a > b {
					a, b = b, a
				}
			} else {
				b = a
			}
			if a > 255 || b > 255 {
				return lo, hi, false
			}
			if a < low {
				low = a
			}
			if b > high {
				high = b
			}
			seen = true
		}
		if !seen {
			return lo, hi, false
		}
		lo[i], hi[i] = low, high
	}
	return lo, hi, true
}

func parseOctet(s string) uint32 {
	s = strings.TrimSpace(s)
	if s == "" {
		return 999
	}
	n := uint32(0)
	for _, c := range s {
		if c < '0' || c > '9' {
			return 999
		}
		n = n*10 + uint32(c-'0')
		if n > 255 {
			return 999
		}
	}
	return n
}

func rangeAllowed(lo, hi [4]uint32, size uint64, scope *Scope) bool {
	if size <= 4096 {
		for a := lo[0]; a <= hi[0]; a++ {
			for b := lo[1]; b <= hi[1]; b++ {
				for c := lo[2]; c <= hi[2]; c++ {
					for d := lo[3]; d <= hi[3]; d++ {
						if !scope.Allows(ipOf(a, b, c, d), nil) {
							return false
						}
					}
				}
			}
		}
		return true
	}
	return scope.Allows(ipOf(lo[0], lo[1], lo[2], lo[3]), nil) && scope.Allows(ipOf(hi[0], hi[1], hi[2], hi[3]), nil)
}

func ipOf(a, b, c, d uint32) string {
	return fmt.Sprintf("%d.%d.%d.%d", a, b, c, d)
}

func denyCommand(scope *Scope, pattern, what, host string) error {
	if scope != nil {
		scope.report("cmd_guard", host, what+": "+pattern)
	}
	return errors.New("[HIVESTRIKE_CMD_GUARD: platform control, NOT target defense] " + what + ": " + pattern)
}
