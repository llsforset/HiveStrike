package firewall

import (
	"context"
	"fmt"
	"net"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// DenialFunc receives every refusal of the command or network fence.
// kind is one of cmd_guard, http_deny, socks_deny.
type DenialFunc func(kind, host, detail string)

type Scope struct {
	mu    sync.RWMutex
	hosts map[string]struct{}
	// challengeHosts holds the addresses a range handed to each challenge,
	// by challenge id. They are set as a whole and taken back as a whole,
	// because a range gives an address to a challenge only between the
	// start and the stop of its target.
	challengeHosts map[string]map[string]struct{}
	// observedHosts holds hostnames seen verbatim inside a challenge's own
	// tool outputs (e.g. placeholder URLs in HTML/JSON). Allowed in command-text
	// checks only (never in the egress dial proxy).
	observedHosts map[string]map[string]struct{}
	// callbackIPs holds the engine container's own non-loopback IPv4 addresses
	// (e.g. tun0) allowed in command-text checks for reverse shells / OOB
	// listeners (never in the egress dial proxy).
	callbackIPs    map[string]struct{}
	denyHosts      map[string]struct{}
	denyLocalPorts map[string]struct{}
	proxyTokens    map[string]string // token -> challengeID
	cidrs          []*net.IPNet
	denyCIDRs      []*net.IPNet
	protected      []string
	// closedDirs are the directories of the engine itself, which no bee is
	// to read or write: openDirs are what lies inside them that a bee works
	// with, the workspace of its challenge and the artifacts. workParent is
	// the directory the workspaces are in: a command runs with a workspace
	// as its working directory, so a relative path in it is read from
	// workParent/<a challenge>/.
	closedDirs []string
	openDirs   []string
	workParent string
	// forbidden is what the operator forbade on this test, one rule each.
	forbidden       []forbiddenRule
	onDeny          DenialFunc
	onDenyChallenge func(challengeID, kind, host, detail string)

	dnsMu    sync.Mutex
	dnsCache map[string]dnsEntry
}

type dnsEntry struct {
	ips []net.IP
	at  time.Time
}

func NewScope(allowedHosts []string, allowedCIDRs []string) (*Scope, error) {
	s := &Scope{
		hosts:          make(map[string]struct{}),
		challengeHosts: make(map[string]map[string]struct{}),
		observedHosts:  make(map[string]map[string]struct{}),
		callbackIPs:    make(map[string]struct{}),
		denyHosts:      make(map[string]struct{}),
		denyLocalPorts: make(map[string]struct{}),
		proxyTokens:    make(map[string]string),
		dnsCache:       make(map[string]dnsEntry),
	}
	if err := s.Add(allowedHosts, allowedCIDRs); err != nil {
		return nil, err
	}
	// Hard denials win over any allow entry: link-local (cloud metadata),
	// IPv6 link-local, and the Alibaba Cloud metadata address.
	for _, cidr := range []string{"169.254.0.0/16", "fe80::/10", "100.100.100.200/32"} {
		_, ipnet, err := net.ParseCIDR(cidr)
		if err != nil {
			return nil, err
		}
		s.denyCIDRs = append(s.denyCIDRs, ipnet)
	}
	return s, nil
}

func (s *Scope) DenyHosts(hosts []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, h := range hosts {
		h = normalizeHost(h)
		if h != "" {
			s.denyHosts[h] = struct{}{}
		}
	}
}

// DenyLocalPorts blocks loopback/unspecified connections to the given TCP ports
// (such as the engine's own management console port 8765/8080) in both
// cmd_guard and the egress HTTP/SOCKS5 proxies.
func (s *Scope) DenyLocalPorts(ports ...string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.denyLocalPorts == nil {
		s.denyLocalPorts = make(map[string]struct{})
	}
	for _, p := range ports {
		p = strings.TrimSpace(p)
		if p != "" {
			s.denyLocalPorts[p] = struct{}{}
		}
	}
}

// IsLocalPortDenied reports whether hostport targets a loopback/unspecified
// host on a denied local port (e.g. engine console).
func (s *Scope) IsLocalPortDenied(hostport string) bool {
	if s == nil {
		return false
	}
	h, port, err := net.SplitHostPort(strings.TrimSpace(hostport))
	if err != nil || port == "" {
		return false
	}
	nh := normalizeHost(h)
	isLocal := nh == "localhost"
	if !isLocal {
		if ip := net.ParseIP(nh); ip != nil && (ip.IsLoopback() || ip.IsUnspecified()) {
			isLocal = true
		}
	}
	if !isLocal {
		return false
	}
	s.mu.RLock()
	_, denied := s.denyLocalPorts[port]
	s.mu.RUnlock()
	return denied
}

// RegisterProxyToken binds an opaque per-challenge proxy credential to
// challengeID so the shared egress proxy can enforce per-challenge host scope.
func (s *Scope) RegisterProxyToken(token, challengeID string) {
	if s == nil || token == "" || challengeID == "" {
		return
	}
	s.mu.Lock()
	if s.proxyTokens == nil {
		s.proxyTokens = make(map[string]string)
	}
	s.proxyTokens[token] = challengeID
	s.mu.Unlock()
}

// ChallengeForProxyToken returns the challengeID bound to token, if any.
func (s *Scope) ChallengeForProxyToken(token string) string {
	if s == nil || token == "" {
		return ""
	}
	s.mu.RLock()
	cid := s.proxyTokens[token]
	s.mu.RUnlock()
	return cid
}

// OnDeny installs the audit sink for refusals. Call it once at wiring time.
func (s *Scope) OnDeny(fn DenialFunc) {
	s.mu.Lock()
	s.onDeny = fn
	s.mu.Unlock()
}

// OnDenyWithChallenge installs an audit sink that also receives the challengeID
// associated with the refused command (empty for proxy dials).
func (s *Scope) OnDenyWithChallenge(fn func(challengeID, kind, host, detail string)) {
	s.mu.Lock()
	s.onDenyChallenge = fn
	s.mu.Unlock()
}

func (s *Scope) report(kind, host, detail string) {
	s.reportFor("", kind, host, detail)
}

func (s *Scope) reportFor(challengeID, kind, host, detail string) {
	s.mu.RLock()
	fnC := s.onDenyChallenge
	fn := s.onDeny
	s.mu.RUnlock()
	if fnC != nil {
		fnC(challengeID, kind, host, detail)
		return
	}
	if fn != nil {
		fn(kind, host, detail)
	}
}

// forbiddenRule is one forbidden technique as the operator wrote it, with the
// expression it is matched by.
type forbiddenRule struct {
	re   *regexp.Regexp
	text string
}

// Forbid lists the techniques the bees may not use on this test. Each is a
// regular expression looked for in every command a bee runs, without regard
// to case; the operator writes them in the words of the tools they fear,
// such as "dos", "sqlmap" or "DROP TABLE". The list replaces the one before.
//
// It answers the patterns that are not valid expressions: they are answered
// rather than dropped quietly, so that a typo is told at start-up.
//
// The rules are told to every bee in its prompt, and a command that matches
// one is refused before it runs. This is a best effort: the same tool can be
// named another way in a command. What holds the boundary of the targets is
// the address check of the command fence and the egress proxy.
func (s *Scope) Forbid(patterns ...string) (invalid []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.forbidden = nil
	for _, p := range patterns {
		if p = strings.TrimSpace(p); p == "" {
			continue
		}
		re, err := regexp.Compile(`(?i)` + p)
		if err != nil {
			invalid = append(invalid, p)
			continue
		}
		s.forbidden = append(s.forbidden, forbiddenRule{re: re, text: p})
	}
	return invalid
}

// Forbidden is what was forbidden on this test, as it was written.
func (s *Scope) Forbidden() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]string, 0, len(s.forbidden))
	for _, r := range s.forbidden {
		out = append(out, r.text)
	}
	return out
}

// Refusal says of a command whether it uses a technique forbidden on this
// test. It answers the pattern that matched, or "" when none did.
func (s *Scope) Refusal(command string) string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, r := range s.forbidden {
		if r.re.MatchString(command) {
			return r.text
		}
	}
	return ""
}

// ProtectPaths lists file paths that model-driven commands and tools must not
// read, such as the blackboard database and the engine configuration.
func (s *Scope) ProtectPaths(paths ...string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, p := range paths {
		if p = strings.TrimSpace(p); p != "" {
			s.protected = append(s.protected, p)
		}
	}
}

func (s *Scope) ProtectedPaths() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return append([]string(nil), s.protected...)
}

// CloseToBees names a directory of the engine that no bee is to read or
// write. What a bee works with inside it is opened by OpenToBees.
func (s *Scope) CloseToBees(dir string) {
	if dir = cleanDir(dir); dir == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, d := range s.closedDirs {
		if d == dir {
			return
		}
	}
	s.closedDirs = append(s.closedDirs, dir)
}

// OpenToBees names directories inside a closed one that a bee may read and
// write: the workspace of its challenge and the directory of the artifacts.
func (s *Scope) OpenToBees(dirs ...string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, dir := range dirs {
		if dir = cleanDir(dir); dir == "" {
			continue
		}
		dup := false
		for _, existing := range s.openDirs {
			if existing == dir {
				dup = true
				break
			}
		}
		if !dup {
			s.openDirs = append(s.openDirs, dir)
		}
	}
}

// WorkspacesAreIn tells the fence where the workspaces are, each of them a
// directory inside dir. A command runs with the workspace of its challenge as
// its working directory, so a relative path in a command reaches from there.
func (s *Scope) WorkspacesAreIn(dir string) {
	if dir = cleanDir(dir); dir != "" {
		s.mu.Lock()
		s.workParent = dir
		s.mu.Unlock()
	}
}

// cleanDir is a directory as the fence keeps it: absolute, cleaned, and
// without a trailing separator.
func cleanDir(dir string) string {
	dir = filepath.Clean(strings.TrimSpace(dir))
	if !filepath.IsAbs(dir) || dir == string(filepath.Separator) {
		return ""
	}
	return dir
}

func (s *Scope) Add(hosts []string, cidrs []string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, h := range hosts {
		h = normalizeHost(h)
		if h != "" {
			s.hosts[h] = struct{}{}
		}
	}
	for _, c := range cidrs {
		c = strings.TrimSpace(c)
		if c == "" {
			continue
		}
		if !strings.Contains(c, "/") {
			if ip := net.ParseIP(c); ip != nil {
				if ip.To4() != nil {
					c += "/32"
				} else {
					c += "/128"
				}
			}
		}
		_, ipnet, err := net.ParseCIDR(c)
		if err != nil {
			return fmt.Errorf("invalid cidr %q: %w", c, err)
		}
		s.cidrs = append(s.cidrs, ipnet)
	}
	return nil
}

func (s *Scope) AllowHostPort(hostport string) bool {
	if s.IsLocalPortDenied(hostport) {
		s.report("scope_dial", hostport, "denied local engine port")
		return false
	}
	return s.AllowDial(splitHostPort(hostport), nil)
}

// AllowDial decides on the IPs a name resolved to. Any denied IP rejects the
// whole name, so a whitelisted host that resolves into 169.254.169.254 is refused.
// A name that is neither denied nor listed is resolved first: the decision is
// made on the addresses, never on the spelling.
func (s *Scope) AllowDial(host string, ips []net.IP) bool {
	if s.IsLocalPortDenied(host) {
		s.report("scope_dial", host, "denied local engine port")
		return false
	}
	host, ips = s.prepare(host, ips)
	allowed := s.allowDialLocked(host, ips)
	if !allowed {
		s.report("scope_dial", host, joinIPs(ips))
	}
	return allowed
}

// Allows is AllowDial without the audit sink; the command fence files its own event.
func (s *Scope) Allows(host string, ips []net.IP) bool {
	host, ips = s.prepare(host, ips)
	return s.allowDialLocked(host, ips)
}

// AllowsForChallenge is Allows scoped to one challenge: when the range tracks
// per-challenge target hosts (SetChallengeHosts), a host held only by another
// challenge is refused so bees never probe a different challenge's container.
func (s *Scope) AllowsForChallenge(challengeID, host string, ips []net.IP) bool {
	if challengeID == "" {
		return s.Allows(host, ips)
	}
	host, ips = s.prepareForChallenge(challengeID, host, ips)
	return s.allowDialForChallengeLocked(challengeID, host, ips)
}

func (s *Scope) prepareForChallenge(challengeID, host string, ips []net.IP) (string, []net.IP) {
	host = normalizeHost(splitHostPort(host))
	if len(ips) > 0 || host == "" || net.ParseIP(host) != nil {
		return host, ips
	}
	s.mu.RLock()
	_, denied := s.denyHosts[host]
	_, listed := s.hosts[host]
	if !denied && !listed {
		if len(s.challengeHosts) > 0 {
			_, listed = s.challengeHosts[challengeID][host]
		}
	}
	s.mu.RUnlock()
	if denied || listed {
		return host, nil
	}
	return host, s.Resolve(host)
}

func (s *Scope) allowDialForChallengeLocked(challengeID, host string, ips []net.IP) bool {
	if host == "" {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if host == "localhost" {
		return true
	}
	if _, ok := s.denyHosts[host]; ok {
		return false
	}
	if ip := net.ParseIP(host); ip != nil && (ip.IsLoopback() || ip.IsUnspecified()) {
		return !s.ipDeniedLocked(ip)
	}
	for _, ip := range ips {
		if s.ipDeniedLocked(ip) {
			return false
		}
	}
	if _, ok := s.hosts[host]; ok {
		return true
	}
	if len(s.challengeHosts) > 0 {
		if _, ok := s.challengeHosts[challengeID][host]; ok {
			return true
		}
	}
	if ip := net.ParseIP(host); ip != nil {
		return s.cidrAllowedLocked(ip)
	}
	for _, ip := range ips {
		if s.cidrAllowedLocked(ip) {
			return true
		}
	}
	return false
}

func (s *Scope) prepare(host string, ips []net.IP) (string, []net.IP) {
	host = normalizeHost(splitHostPort(host))
	if len(ips) > 0 || host == "" || net.ParseIP(host) != nil {
		return host, ips
	}
	s.mu.RLock()
	_, denied := s.denyHosts[host]
	_, listed := s.hosts[host]
	if !denied && !listed {
		listed = s.challengeHoldsLocked(host)
	}
	s.mu.RUnlock()
	if denied || listed {
		return host, nil
	}
	return host, s.Resolve(host)
}

func (s *Scope) allowDialLocked(host string, ips []net.IP) bool {
	if host == "" {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if host == "localhost" {
		return true
	}
	if _, ok := s.denyHosts[host]; ok {
		return false
	}
	if ip := net.ParseIP(host); ip != nil && (ip.IsLoopback() || ip.IsUnspecified()) {
		return !s.ipDeniedLocked(ip)
	}
	for _, ip := range ips {
		if s.ipDeniedLocked(ip) {
			return false
		}
	}
	if _, ok := s.hosts[host]; ok {
		return true
	}
	if s.challengeHoldsLocked(host) {
		return true
	}
	if ip := net.ParseIP(host); ip != nil {
		return s.cidrAllowedLocked(ip)
	}
	for _, ip := range ips {
		if s.cidrAllowedLocked(ip) {
			return true
		}
	}
	return false
}

// SetCallbackIPs registers local interface IPs (e.g. VPN tun0) that bees may
// name inside command payloads for reverse shells / OOB callbacks.
func (s *Scope) SetCallbackIPs(ips []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, raw := range ips {
		ip := net.ParseIP(strings.TrimSpace(raw))
		if ip == nil || ip.To4() == nil || ip.IsLoopback() || ip.IsLinkLocalUnicast() {
			continue
		}
		if s.callbackIPs == nil {
			s.callbackIPs = make(map[string]struct{})
		}
		s.callbackIPs[ip.String()] = struct{}{}
	}
}

// AddObservedHost records a hostname observed in the target's own output for
// challengeID so quoting it in a subsequent payload is not rejected by
// cmd_guard. Egress dialing through the proxy still stays strictly scoped.
func (s *Scope) AddObservedHost(challengeID, raw string) {
	if s == nil || challengeID == "" {
		return
	}
	h := normalizeHost(splitHostPort(raw))
	if h == "" || len(h) > 128 || net.ParseIP(h) != nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, denied := s.denyHosts[h]; denied {
		return
	}
	if s.challengeHoldsOtherLocked(challengeID, h) {
		return
	}
	if s.observedHosts == nil {
		s.observedHosts = make(map[string]map[string]struct{})
	}
	set := s.observedHosts[challengeID]
	if set == nil {
		set = make(map[string]struct{})
		s.observedHosts[challengeID] = set
	}
	if len(set) >= 64 {
		return
	}
	set[h] = struct{}{}
}

func (s *Scope) challengeHoldsOtherLocked(challengeID, host string) bool {
	for id, set := range s.challengeHosts {
		if id == challengeID {
			continue
		}
		if _, ok := set[host]; ok {
			return true
		}
	}
	return false
}

var benignLiteralHosts = map[string]struct{}{
	"www.w3.org": {}, "w3.org": {}, "www.opengis.net": {}, "opengis.net": {},
	"schemas.xmlsoap.org": {}, "xml.org": {}, "www.xml.org": {},
	// Common OS file paths and JVM package/property identifiers that match bare
	// hostTLDs (.net/.home) in shell commands; never granted egress dial access.
	"issue.net": {}, "java.net": {}, "user.home": {},
}

var (
	_, cidr172, _ = net.ParseCIDR("172.16.0.0/12")
	_, cidr192, _ = net.ParseCIDR("192.168.0.0/16")
	_, cidr101, _ = net.ParseCIDR("10.1.0.0/16")
	_, cidr102, _ = net.ParseCIDR("10.2.0.0/16")
)

// AllowsCommandLiteral reports whether a single IP/host literal may appear
// inside a challenge command's text (e.g. a remote webshell/SSRF payload
// targeting an internal Docker bridge 172.16/12 or 192.168/16, the engine's
// own VPN callback IP, a hostname seen in the target's own output, or an XML
// namespace domain). Never grants egress proxy dial permission, never allows
// denied hosts/CIDRs, and never allows another active challenge's host.
func (s *Scope) AllowsCommandLiteral(challengeID, raw string) bool {
	h := normalizeHost(splitHostPort(raw))
	if h == "" {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if _, denied := s.denyHosts[h]; denied {
		return false
	}
	if s.challengeHoldsOtherLocked(challengeID, h) {
		return false
	}
	if ip := net.ParseIP(h); ip != nil {
		if s.ipDeniedLocked(ip) {
			return false
		}
		if _, ok := s.callbackIPs[ip.String()]; ok {
			return true
		}
		// Allow Docker-internal bridge literals (172.16/12, 192.168/16, 10.1/16,
		// 10.2/16) inside per-challenge commands (10.0/16 range IPs stay strictly
		// gated so bees cannot name another challenge's 10.0.x.x container).
		if challengeID != "" && (cidr172.Contains(ip) || cidr192.Contains(ip) || cidr101.Contains(ip) || cidr102.Contains(ip)) {
			return true
		}
		return false
	}
	if _, ok := benignLiteralHosts[h]; ok {
		return true
	}
	if challengeID != "" {
		if _, ok := s.observedHosts[challengeID][h]; ok {
			return true
		}
	}
	return false
}

// Resolve returns the addresses of a name through a short-lived cache. A failure
// yields nil, which every caller treats as not allowed.
func (s *Scope) Resolve(host string) []net.IP {
	host = normalizeHost(host)
	if ip := net.ParseIP(host); ip != nil {
		return []net.IP{ip}
	}
	s.dnsMu.Lock()
	if e, ok := s.dnsCache[host]; ok && time.Since(e.at) < 10*time.Second {
		s.dnsMu.Unlock()
		return e.ips
	}
	s.dnsMu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	addrs, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	ips := make([]net.IP, 0, len(addrs))
	for _, a := range addrs {
		ips = append(ips, a.IP)
	}
	if err != nil || len(ips) == 0 {
		ips = nil
	}
	s.dnsMu.Lock()
	if len(s.dnsCache) > 4096 {
		s.dnsCache = make(map[string]dnsEntry)
	}
	s.dnsCache[host] = dnsEntry{ips: ips, at: time.Now()}
	s.dnsMu.Unlock()
	return ips
}

func (s *Scope) ipDeniedLocked(ip net.IP) bool {
	for _, n := range s.denyCIDRs {
		if n.Contains(ip) {
			return true
		}
	}
	return false
}

func (s *Scope) cidrAllowedLocked(ip net.IP) bool {
	if s.ipDeniedLocked(ip) {
		return false
	}
	for _, n := range s.cidrs {
		if n.Contains(ip) {
			return true
		}
	}
	return false
}

func normalizeHost(host string) string {
	return strings.ToLower(strings.Trim(strings.TrimSpace(host), "[]"))
}

func splitHostPort(host string) string {
	if h, _, err := net.SplitHostPort(host); err == nil {
		return h
	}
	return host
}

func joinIPs(ips []net.IP) string {
	parts := make([]string, 0, len(ips))
	for _, ip := range ips {
		parts = append(parts, ip.String())
	}
	return strings.Join(parts, ",")
}

// SetChallengeHosts makes hosts the addresses challenge id may reach, and
// takes back the ones it held before. An empty or nil list closes the
// challenge: none of its addresses is reachable until it is set again.
//
// A denial is not undone by it: the platform and the model endpoints are
// denied below in allowDialLocked, whatever a challenge holds.
func (s *Scope) SetChallengeHosts(challengeID string, hosts []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.challengeHosts, challengeID)
	if len(hosts) == 0 {
		return
	}
	set := make(map[string]struct{}, len(hosts))
	for _, h := range hosts {
		if h = normalizeHost(h); h != "" {
			set[h] = struct{}{}
		}
	}
	if len(set) > 0 {
		s.challengeHosts[challengeID] = set
	}
}

// ChallengeHosts is the addresses a challenge may reach now, as
// SetChallengeHosts was given them. Empty when the challenge holds none: its
// target is not running, or it never had one.
func (s *Scope) ChallengeHosts(challengeID string) []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	set := s.challengeHosts[challengeID]
	out := make([]string, 0, len(set))
	for h := range set {
		out = append(out, h)
	}
	sort.Strings(out)
	return out
}

// challengeHoldsLocked reports whether any challenge holds host. The caller
// holds the lock, for reading or for writing.
func (s *Scope) challengeHoldsLocked(host string) bool {
	for _, set := range s.challengeHosts {
		if _, ok := set[host]; ok {
			return true
		}
	}
	return false
}
