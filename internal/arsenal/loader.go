package arsenal

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"strings"

	"github.com/llsforset/blacklance/internal/llm"
	"github.com/llsforset/blacklance/internal/runtime"
	"gopkg.in/yaml.v3"
)

// Entry is one verification: how to tell a product and its exact version
// apart. It carries no exploitation steps.
type Entry struct {
	ID                string   `yaml:"id" json:"id"`
	Product           string   `yaml:"product" json:"product"`
	Aliases           []string `yaml:"aliases,omitempty" json:"aliases,omitempty"`
	Versions          []string `yaml:"versions" json:"versions"`
	AutoHint          bool     `yaml:"auto_hint,omitempty" json:"auto_hint,omitempty"`
	Fingerprint       string   `yaml:"fingerprint" json:"fingerprint"`
	VerifyTemplate    string   `yaml:"verify_template" json:"verify_template"`
	SuccessOracle     string   `yaml:"success_oracle" json:"success_oracle"`
	Pitfall           string   `yaml:"pitfall" json:"pitfall"`
	AuthLevel         string   `yaml:"auth_level,omitempty" json:"auth_level,omitempty"` // none|user|admin
	RiskLevel         string   `yaml:"risk_level,omitempty" json:"risk_level,omitempty"` // safe_check|intrusive|destructive
	Tags              []string `yaml:"tags,omitempty" json:"tags,omitempty"`
	UnverifiedVersion bool     `yaml:"-" json:"unverified_version,omitempty"`
}

type Catalog struct {
	Entries []Entry `yaml:"entries"`
	// exploits is the offline exploit index and exploitsRoot the directory its
	// scripts are in, both set by SetExploits before the engine runs and only
	// read afterwards. A lookup that reaches a CVE with a script carries it.
	exploits     *ExploitIndex
	exploitsRoot string
}

// MaxEntryRunes is the size bound of one entry, so a hit stays a short read.
const MaxEntryRunes = 600

// LoadCatalog reads the catalog and refuses one that could mislead: a missing
// id, product, version, check or oracle, an id used twice, or an entry too
// long to be worth reading.
func LoadCatalog(yamlPath string) (*Catalog, error) {
	raw, err := os.ReadFile(yamlPath)
	if err != nil {
		return nil, fmt.Errorf("read arsenal catalog: %w", err)
	}
	var c Catalog
	if err := yaml.Unmarshal(raw, &c); err != nil {
		return nil, fmt.Errorf("parse arsenal catalog: %w", err)
	}
	ids := map[string]bool{}
	for i := range c.Entries {
		e := &c.Entries[i]
		e.ID, e.Product = strings.TrimSpace(e.ID), strings.TrimSpace(e.Product)
		switch {
		case e.ID == "":
			return nil, fmt.Errorf("arsenal catalog: entry %d has no id", i+1)
		case ids[e.ID]:
			return nil, fmt.Errorf("arsenal catalog: id %s is used twice", e.ID)
		case e.Product == "":
			return nil, fmt.Errorf("arsenal catalog: entry %s has no product", e.ID)
		case len(e.Versions) == 0:
			return nil, fmt.Errorf("arsenal catalog: entry %s has no versions", e.ID)
		case strings.TrimSpace(e.VerifyTemplate) == "" || strings.TrimSpace(e.SuccessOracle) == "":
			return nil, fmt.Errorf("arsenal catalog: entry %s needs a verify_template and a success_oracle", e.ID)
		}
		ids[e.ID] = true
		if size := len([]rune(e.ID + e.Product + e.Fingerprint + e.VerifyTemplate + e.SuccessOracle + e.Pitfall)); size > MaxEntryRunes {
			return nil, fmt.Errorf("arsenal catalog: entry %s is %d runes, the limit is %d", e.ID, size, MaxEntryRunes)
		}
	}
	return &c, nil
}

// calVer is a calendar version such as 2023-11-20.
var reCalVer = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}`)

// productAliases folds the spellings a model is likely to use onto the names
// the catalog is written in. Spaces, dashes and underscores are dropped first.
var productAliases = map[string]string{
	"apache": "apachehttpd", "apache2": "apachehttpd", "httpd": "apachehttpd", "apachehttpserver": "apachehttpd",
	"apachetomcat":        "tomcat",
	"spring":              "springboot",
	"springbootframework": "springboot",
	"mysqlserver":         "mysql", "mysqld": "mysql",
	"postgres": "postgresql", "postgresqlserver": "postgresql",
	"mongo": "mongodb", "mongodbserver": "mongodb",
	"redisserver":    "redis",
	"apacheactivemq": "activemq", "activemqserver": "activemq",
	"rabbitmqserver": "rabbitmq", "apacherabbitmq": "rabbitmq",
	"apachezookeeper": "zookeeper", "zookeeperserver": "zookeeper",
	"opensshserver": "openssh", "sshd": "openssh",
	"oracleweblogic": "weblogic", "weblogicserver": "weblogic",
	"jboss": "jbossas", "jbossas": "jbossas", "jbossas7": "jbossas",
	"k8s":     "kubernetes",
	"node":    "nodejs",
	"python3": "python",
	"iis":     "iis", "microsoftiis": "iis", "internetinformationservices": "iis",
}

// resolveProduct maps an alias onto the product name the entries are written
// in, so every entry of that product is found whatever the model called it.
// An exact canonical product name always wins over another product's alias list.
func (c *Catalog) resolveProduct(prod string) string {
	for _, e := range c.Entries {
		if normalizeProduct(e.Product) == prod {
			return prod
		}
	}
	for _, e := range c.Entries {
		for _, a := range e.Aliases {
			if normalizeProduct(a) == prod {
				return normalizeProduct(e.Product)
			}
		}
	}
	return prod
}

func normalizeProduct(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		}
	}
	key := b.String()
	if canonical, ok := productAliases[key]; ok && canonical != "" {
		return canonical
	}
	return key
}

func versionToken(raw string) string {
	raw = strings.ToLower(strings.TrimSpace(raw))
	raw = strings.TrimPrefix(raw, "v")
	// A calendar version keeps its dashes. In anything else a dash starts a
	// build suffix, as in 2.4.50-Debian.
	if m := reCalVer.FindString(raw); m != "" {
		return m
	}
	for i, r := range raw {
		if (r < '0' || r > '9') && r != '.' {
			return strings.Trim(raw[:i], ".")
		}
	}
	return strings.Trim(raw, ".")
}

func versionMatch(catalogVer, observed string) bool {
	c := strings.TrimSpace(catalogVer)
	if c == "*" {
		return true
	}
	obs := versionToken(observed)
	if strings.Contains(c, ">=") || strings.Contains(c, "<=") || strings.HasPrefix(c, ">") || strings.HasPrefix(c, "<") {
		return semverInRange(obs, c)
	}
	return versionToken(c) == obs && obs != ""
}

func semverParts(v string) [3]int {
	var out [3]int
	tok := versionToken(v)
	if y, m, d, ok := calVerParts(tok); ok {
		// 2023-11-20 becomes 20231120, so a range compares the whole date.
		out[0] = y*10000 + m*100 + d
		return out
	}
	bits := strings.Split(tok, ".")
	for i := 0; i < len(bits) && i < 3; i++ {
		fmt.Sscanf(bits[i], "%d", &out[i])
	}
	return out
}

var reCalVerParts = regexp.MustCompile(`^(\d{4})-(\d{2})-(\d{2})`)

func calVerParts(tok string) (y, m, d int, ok bool) {
	mm := reCalVerParts.FindStringSubmatch(tok)
	if mm == nil {
		return 0, 0, 0, false
	}
	_, _ = fmt.Sscanf(mm[1], "%d", &y)
	_, _ = fmt.Sscanf(mm[2], "%d", &m)
	_, _ = fmt.Sscanf(mm[3], "%d", &d)
	return y, m, d, true
}

func semverLess(a, b string) bool {
	pa, pb := semverParts(a), semverParts(b)
	for i := 0; i < 3; i++ {
		if pa[i] != pb[i] {
			return pa[i] < pb[i]
		}
	}
	return false
}

func semverInRange(obs, expr string) bool {
	for _, part := range strings.Split(expr, ",") {
		part = strings.TrimSpace(part)
		switch {
		case strings.HasPrefix(part, ">="):
			if semverLess(obs, strings.TrimPrefix(part, ">=")) {
				return false
			}
		case strings.HasPrefix(part, "<="):
			bound := strings.TrimPrefix(part, "<=")
			if semverLess(bound, obs) {
				return false
			}
		case strings.HasPrefix(part, ">"):
			bound := strings.TrimPrefix(part, ">")
			if !semverLess(bound, obs) {
				return false
			}
		case strings.HasPrefix(part, "<"):
			bound := strings.TrimPrefix(part, "<")
			if !semverLess(obs, bound) {
				return false
			}
		default:
			if versionToken(part) != obs {
				return false
			}
		}
	}
	return obs != ""
}

var reCVEQuery = regexp.MustCompile(`(?i)\bCVE-\d{4}-\d{4,}\b`)

// MatchExact returns the entries of a product whose version list covers the
// observed version. It also accepts an exact catalog entry ID or CVE ID in the
// product field (e.g. "CVE-2025-55182" or "REACT-CVE-2025-55182"). An empty
// version matches version-discovery and advisory entries of the product.
// When a version is supplied, up to 2 version-confirming entries and up to 3
// matching CVE advisory entries are returned (at most 5 total, staying concise).
func (c *Catalog) MatchExact(product, version string) []Entry {
	rawProd := strings.TrimSpace(product)
	if rawProd == "" {
		return nil
	}
	// 1. Direct lookup by entry ID or embedded CVE ID (operators frequently copy
	// an injected advisory ID such as "REACT-CVE-2025-55182" or "CVE-2025-55182").
	normRaw := normalizeProduct(rawProd)
	upperRaw := strings.ToUpper(rawProd)
	cveTok := strings.ToUpper(reCVEQuery.FindString(rawProd))
	var idExact, cveIDHits []Entry
	for _, e := range c.Entries {
		if strings.EqualFold(e.ID, rawProd) || (normRaw != "" && normalizeProduct(e.ID) == normRaw) {
			idExact = append(idExact, e)
			continue
		}
		if cveTok != "" && (strings.Contains(strings.ToUpper(e.ID), cveTok) || strings.Contains(strings.ToUpper(e.Pitfall), cveTok)) {
			cveIDHits = append(cveIDHits, e)
		}
	}
	if len(idExact) > 0 {
		if len(idExact) > 5 {
			idExact = idExact[:5]
		}
		return idExact
	}
	if len(cveIDHits) > 0 {
		// If the query carried a product prefix alongside the CVE token (e.g.
		// "REACT-CVE-2025-55182"), prefer entries whose product/alias matches first.
		prefixPart := strings.TrimSpace(strings.ReplaceAll(upperRaw, cveTok, ""))
		if normPrefix := normalizeProduct(prefixPart); normPrefix != "" {
			resolvedPrefix := c.resolveProduct(normPrefix)
			var preferred []Entry
			for _, e := range cveIDHits {
				if normalizeProduct(e.Product) == resolvedPrefix {
					preferred = append(preferred, e)
				}
			}
			if len(preferred) > 0 {
				cveIDHits = preferred
			}
		}
		if len(cveIDHits) > 5 {
			cveIDHits = cveIDHits[:5]
		}
		return cveIDHits
	}

	prod := c.resolveProduct(normRaw)
	if prod == "" {
		return nil
	}
	verTrim := strings.TrimSpace(version)
	var verHits, cveHits []Entry
	for _, e := range c.Entries {
		if normalizeProduct(e.Product) != prod {
			continue
		}
		isCVE := strings.Contains(strings.ToUpper(e.ID), "CVE-")
		if verTrim == "" {
			if isCVE {
				cveHits = append(cveHits, e)
			} else {
				verHits = append(verHits, e)
			}
			continue
		}
		for _, v := range e.Versions {
			if versionMatch(v, verTrim) {
				if isCVE {
					cveHits = append(cveHits, e)
				} else {
					verHits = append(verHits, e)
				}
				break
			}
		}
	}
	if verTrim == "" {
		out := append(verHits, cveHits...)
		if len(out) > 4 {
			out = out[:4]
		}
		return out
	}
	if len(verHits) > 2 {
		verHits = verHits[:2]
	}
	if len(cveHits) > 3 {
		cveHits = cveHits[:3]
	}
	out := make([]Entry, 0, len(verHits)+len(cveHits))
	out = append(out, verHits...)
	out = append(out, cveHits...)
	return out
}

var reNearbyVer = regexp.MustCompile(`(?i)(?:^|[\s/:="'v(])(\d{4}-\d{2}-\d{2}|\d+\.\d+(?:\.\d+)?)`)

// MatchText scans free-form text (challenge description and recent facts) for
// known catalog products and nearby version numbers, returning up to limit
// matching entries. Entries with "CVE-" in their ID are prioritized so known
// advisories (e.g. post-cutoff CVEs) surface automatically in planning.
func (c *Catalog) MatchText(text string, limit int) []Entry {
	if c == nil || strings.TrimSpace(text) == "" || limit <= 0 {
		return nil
	}
	lower := strings.ToLower(text)
	seenID := map[string]bool{}
	var cveHits, otherHits, unverifiedHits []Entry
	add := func(e Entry) {
		if seenID[e.ID] {
			return
		}
		seenID[e.ID] = true
		if e.UnverifiedVersion {
			unverifiedHits = append(unverifiedHits, e)
			return
		}
		if strings.Contains(strings.ToUpper(e.ID), "CVE-") {
			cveHits = append(cveHits, e)
		} else {
			otherHits = append(otherHits, e)
		}
	}
	// Avoid turning generic English words, role aliases, or bare runtimes into
	// unverified-version product candidates.
	genericWords := map[string]bool{
		"craft": true, "ghost": true, "vault": true, "proxy": true, "send": true,
		"plain": true, "stage": true, "admin": true, "panel": true, "portal": true,
		"relay": true, "shelf": true, "notes": true, "board": true, "studio": true,
		"pivot": true, "cipher": true, "vanguard": true, "specter": true,
		"apache": true, "nginx": true, "mysql": true, "redis": true, "docker": true,
		"linux": true, "python": true, "nodejs": true,
	}
	prof := InferAssetProfile(text, false)
	// Collect candidate product keywords (length >= 4, or exact distinct tokens like n8n/php/dify).
	for _, e := range c.Entries {
		isCVE := strings.Contains(strings.ToUpper(e.ID+" "+e.Pitfall), "CVE-")
		if !isCVE && !e.AutoHint {
			continue
		}
		if conflictsWithProfile(e, prof) {
			continue
		}
		isWildcard := len(e.Versions) == 1 && strings.TrimSpace(e.Versions[0]) == "*"
		names := append([]string{e.Product}, e.Aliases...)
		matched := false
		sawNearbyVersion := false
		matchedUnambiguousName := false
		for _, rawName := range names {
			needle := strings.ToLower(strings.TrimSpace(rawName))
			if len(needle) < 3 {
				continue
			}
			// Match hyphen/space/dot-insensitive via simple scan of raw lower & stripped variant.
			idx := findProductWord(lower, needle)
			if idx < 0 {
				continue
			}
			if isWildcard && e.AutoHint {
				add(e)
				matched = true
				break
			}
			if nameIsDistinct(needle, genericWords) {
				matchedUnambiguousName = true
			}
			// Inspect a window around the product mention for a version string.
			// Snap wStart backward to a whitespace boundary so slicing never
			// cuts an IPv4 address (e.g. 10.0.187.5) into a fake "7.5" version.
			wStart := idx - 16
			if wStart < 0 {
				wStart = 0
			} else {
				for wStart > 0 && lower[wStart-1] != ' ' && lower[wStart-1] != '\n' && lower[wStart-1] != '\t' {
					wStart--
				}
			}
			wEnd := idx + len(needle) + 48
			if wEnd > len(lower) {
				wEnd = len(lower)
			}
			window := lower[wStart:wEnd]
			for _, loc := range reNearbyVer.FindAllStringSubmatchIndex(window, 6) {
				obs := window[loc[2]:loc[3]]
				// Skip IPv4 addresses (e.g. 10.0.187.5) whose octets resemble
				// semver triples when preceded by "<digit>." or followed by ".<digit>".
				if loc[2] >= 2 && window[loc[2]-1] == '.' && window[loc[2]-2] >= '0' && window[loc[2]-2] <= '9' {
					continue
				}
				if loc[3]+1 < len(window) && window[loc[3]] == '.' && window[loc[3]+1] >= '0' && window[loc[3]+1] <= '9' && strings.Count(obs, ".") == 2 {
					continue
				}
				sawNearbyVersion = true
				for _, cv := range e.Versions {
					if versionMatch(cv, obs) {
						add(e)
						matched = true
						break
					}
				}
			}
		}
		if !matched && isWildcard && e.AutoHint && matchesFingerprintClause(lower, e.Fingerprint) {
			add(e)
			matched = true
		}
		// When an unambiguous product name appears with NO version string anywhere
		// nearby, emit as an explicitly marked unverified-version candidate so the
		// operator knows to verify the exact release version first. Never emit when
		// an explicit (patched) version was observed nearby.
		if !matched && isCVE && !isWildcard && matchedUnambiguousName && !sawNearbyVersion {
			cand := e
			cand.UnverifiedVersion = true
			add(cand)
		}
	}
	// Prioritize exact-version CVE entries ahead of tactical auto-hints, and
	// append unverified-version candidates last (at most 1 per product unless
	// backfilling) while enforcing a fair per-product quota on the first pass.
	all := make([]Entry, 0, len(cveHits)+len(otherHits)+len(unverifiedHits))
	all = append(all, cveHits...)
	all = append(all, otherHits...)
	all = append(all, unverifiedHits...)
	out := make([]Entry, 0, limit)
	perProd := make(map[string]int, limit)
	var overflow []Entry
	const maxPerProductFirstPass = 2
	for _, e := range all {
		prodKey := strings.ToLower(strings.TrimSpace(e.Product))
		if limit >= 3 && prodKey != "" && perProd[prodKey] >= maxPerProductFirstPass {
			overflow = append(overflow, e)
			continue
		}
		perProd[prodKey]++
		out = append(out, e)
		if len(out) >= limit {
			break
		}
	}
	for _, e := range overflow {
		if len(out) >= limit {
			break
		}
		out = append(out, e)
	}
	return out
}

func matchesFingerprintClause(lowerText, fingerprint string) bool {
	fp := strings.ToLower(strings.TrimSpace(fingerprint))
	if len(fp) < 4 {
		return false
	}
	for _, part := range strings.Split(fp, " or ") {
		clause := strings.TrimSpace(part)
		if len(clause) < 4 {
			continue
		}
		if strings.Contains(lowerText, clause) {
			return true
		}
		// Match RFC1918 Docker bridge prefix patterns like "172.18.0.0/16" against observed 172.18.x / 172.19.x / 172.20.x addresses.
		if strings.HasSuffix(clause, ".0.0/16") {
			prefix := strings.TrimSuffix(clause, "0.0/16")
			if len(prefix) >= 5 && strings.Contains(lowerText, prefix) {
				return true
			}
		}
	}
	return false
}

func findProductWord(haystack, needle string) int {
	// Check exact needle and common variants (e.g. "nextjs" vs "next.js").
	variants := []string{needle}
	if needle == "nextjs" {
		variants = append(variants, "next.js")
	}
	if strings.Contains(needle, "-") {
		variants = append(variants, strings.ReplaceAll(needle, "-", " "), strings.ReplaceAll(needle, "-", "_"))
	}
	for _, v := range variants {
		off := 0
		for {
			i := strings.Index(haystack[off:], v)
			if i < 0 {
				break
			}
			pos := off + i
			beforeOK := pos == 0 || !isWordChar(haystack[pos-1]) || !isWordChar(v[0])
			after := pos + len(v)
			afterOK := after >= len(haystack) || !isWordChar(haystack[after]) || !isWordChar(v[len(v)-1])
			if beforeOK && afterOK {
				return pos
			}
			off = pos + 1
		}
	}
	return -1
}

func isWordChar(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= '0' && b <= '9') || b == '_'
}

func (c *Catalog) LookupTool() runtime.Tool { return &lookupTool{cat: c} }

type lookupTool struct{ cat *Catalog }

func (t *lookupTool) Def() llm.ToolDef {
	return llm.ToolDef{
		Name:        "arsenal_lookup",
		Description: "Offline M:N security catalog matching target component, version, fingerprint, OS/runtime, or CVE ID into Tier-1 strong matches, Tier-2 suspected/unverified-version leads, and Tier-3 MCP/Skill recommendations. Pass product+version, fingerprint/banner text, or a CVE/entry ID whenever a framework, CMS, middleware, or service is identified. Returns NO_EXACT_MATCH when nothing matches.",
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"product":     map[string]any{"type": "string", "description": "Product name as seen on the target (e.g. nginx, Apache Tomcat, next.js, hugegraph) or a catalog/CVE ID (e.g. CVE-2025-55182)."},
				"version":     map[string]any{"type": "string", "description": "Observed version. Optional: leave it out when the version is unknown or querying by CVE/entry ID."},
				"fingerprint": map[string]any{"type": "string", "description": "Optional raw banner, HTTP headers, OS/runtime note (e.g. 'Linux nginx/1.10.3 PHP/5.6.40 php-fpm'), or feature text for M:N conflict-pruned 3-tier matching."},
			},
			"required": []string{"product"},
		},
	}
}

func (t *lookupTool) IsReadOnly() bool { return true }

func (t *lookupTool) Execute(_ context.Context, argsJSON string) (string, error) {
	var in struct {
		Product     string `json:"product"`
		Version     string `json:"version"`
		Fingerprint string `json:"fingerprint"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &in); err != nil {
		return "", err
	}
	if fp := strings.TrimSpace(in.Fingerprint); fp != "" {
		raw := strings.TrimSpace(in.Product + " " + in.Version + " " + fp)
		tiered := t.cat.MatchTiered(InferAssetProfile(raw, false), 5)
		if len(tiered) > 0 {
			var out bytes.Buffer
			enc := json.NewEncoder(&out)
			enc.SetEscapeHTML(false)
			enc.SetIndent("", "  ")
			if err := enc.Encode(tiered); err != nil {
				return "", err
			}
			return out.String(), nil
		}
	}
	hits := t.cat.MatchExact(in.Product, strings.TrimSpace(in.Version))
	if len(hits) == 0 {
		return "NO_EXACT_MATCH", nil
	}
	// Without HTML escaping: a range reads as ">=2.4.0,<2.5.0" and not as
	// two unicode escapes the model has to decode first.
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(t.cat.answerOf(hits, in.Product)); err != nil {
		return "", err
	}
	return out.String(), nil
}
