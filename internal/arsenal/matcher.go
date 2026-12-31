package arsenal

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// AssetProfile captures observed multi-dimensional target characteristics for
// M:N conflict-pruning and 3-tier weighted recall across CVEs, CLI tools, MCPs,
// and tactical SKILL.md playbooks.
type AssetProfile struct {
	RawText         string
	OS              string // "linux" | "windows" | ""
	Runtime         string // "php-fpm" | "php-cgi" | "gunicorn" | "nginx" | "apache" | ""
	AuthLevel       string // "none" | "user" | "admin" | ""
	PentestSafeOnly bool   // prunes destructive advisories when true
}

// TieredMatch represents one ranked match produced by MatchTiered.
type TieredMatch struct {
	Tier              int      `json:"tier"` // 1=strong, 2=suspected/missing-prereq, 3=broad MCP/skill
	Score             float64  `json:"score"`
	Entry             *Entry   `json:"entry,omitempty"`
	MissingPrereq     string   `json:"missing_prereq,omitempty"`
	RecommendedMCPs   []string `json:"recommended_mcps,omitempty"`
	RecommendedSkills []string `json:"recommended_skills,omitempty"`
	Reason            string   `json:"reason"`
}

var (
	reUbuntuBackport = regexp.MustCompile(`(?i)ubuntu-\d+ubuntu\d+\.\d+`)
	reDebianBackport = regexp.MustCompile(`(?i)deb\d+u\d+`)
)

// InferAssetProfile extracts coarse OS, runtime/SAPI, and distro-patch hints
// from raw board/vault text. Unknown dimensions remain empty and NEVER exclude
// candidate matches (unknown != conflict).
func InferAssetProfile(raw string, pentestSafeOnly bool) AssetProfile {
	low := strings.ToLower(raw)
	p := AssetProfile{
		RawText:         raw,
		PentestSafeOnly: pentestSafeOnly,
	}
	hasLinux := strings.Contains(low, "linux") || strings.Contains(low, "ubuntu") ||
		strings.Contains(low, "debian") || strings.Contains(low, "/var/www/") ||
		strings.Contains(low, "/etc/passwd") || strings.Contains(low, "alpine")
	hasWindows := strings.Contains(low, "windows") || strings.Contains(low, "win32") ||
		strings.Contains(low, "win64") || strings.Contains(low, "microsoft-iis") ||
		strings.Contains(low, "xampp") || strings.Contains(low, `c:\`)
	switch {
	case hasLinux && !hasWindows:
		p.OS = "linux"
	case hasWindows && !hasLinux:
		p.OS = "windows"
	}
	switch {
	case strings.Contains(low, "php-fpm") || strings.Contains(low, "fastcgi"):
		p.Runtime = "php-fpm"
	case strings.Contains(low, "php-cgi"):
		p.Runtime = "php-cgi"
	case strings.Contains(low, "gunicorn"):
		p.Runtime = "gunicorn"
	}
	return p
}

// conflictsWithProfile implements strict known-conflict pruning:
// unknown target properties NEVER prune an entry; only confirmed contradictions
// (e.g. Windows-only CVE on confirmed Linux, PHP-CGI CVE on confirmed PHP-FPM,
// patched Ubuntu/Debian OpenSSH backport vs regreSSHion, or destructive entry
// in pentest-safe mode) are pruned.
func conflictsWithProfile(e Entry, prof AssetProfile) bool {
	blob := strings.ToLower(e.ID + " " + e.Product + " " + e.Fingerprint + " " + e.Pitfall + " " + e.VerifyTemplate)
	lowRaw := strings.ToLower(prof.RawText)

	// 1. OS conflict pruning.
	windowsOnly := strings.Contains(blob, "windows") || strings.Contains(blob, "cve-2024-4577") || strings.Contains(blob, "microsoft iis")
	if prof.OS == "linux" && windowsOnly && !strings.Contains(blob, "linux") {
		return true
	}
	linuxOnly := strings.Contains(blob, "linux only") || strings.Contains(blob, "ebpf") || strings.Contains(blob, "overlayfs")
	if prof.OS == "windows" && linuxOnly {
		return true
	}

	// 2. Runtime/SAPI conflict pruning (e.g. PHP-CGI soft-hyphen bug vs PHP-FPM).
	if prof.Runtime == "php-fpm" && (strings.Contains(blob, "php-cgi") || strings.Contains(blob, "cve-2024-4577")) && !strings.Contains(blob, "php-fpm") {
		return true
	}

	// 3. Patched distro backport pruning for OpenSSH regreSSHion (CVE-2024-6387):
	// Ubuntu 22.04 OpenSSH 8.9p1 Ubuntu-3ubuntu0.10+ and Debian deb11u/deb12u
	// patched builds are immune even though upstream base version is 8.9p1.
	if strings.Contains(blob, "cve-2024-6387") {
		if strings.Contains(lowRaw, "openssh_8.9p1 ubuntu-3ubuntu0.1") ||
			strings.Contains(lowRaw, "openssh_8.9p1 ubuntu-3ubuntu0.14") ||
			reDebianBackport.MatchString(lowRaw) {
			return true
		}
		if reUbuntuBackport.MatchString(lowRaw) && strings.Contains(lowRaw, "8.9p1") {
			return true
		}
	}

	// 4. Risk and auth-level pruning.
	if prof.PentestSafeOnly {
		if strings.EqualFold(e.RiskLevel, "destructive") ||
			strings.Contains(blob, "dos only") || strings.Contains(blob, "destructive") || strings.Contains(blob, "crash the server") {
			return true
		}
	}
	if prof.AuthLevel == "none" && strings.EqualFold(e.AuthLevel, "admin") {
		return true
	}

	// 5. Known SemVer conflict pruning (unknown target versions are NEVER pruned).
	if len(e.Versions) > 0 {
		if targetVer := extractProductVersion(prof.RawText, e.Product, e.Aliases); targetVer != "" {
			if !matchesAnyVersionConstraint(targetVer, e.Versions) {
				return true
			}
		}
	}
	return false
}

var reSemver = regexp.MustCompile(`(\d+)\.(\d+)(?:\.(\d+))?`)

func extractProductVersion(raw, product string, aliases []string) string {
	low := strings.ToLower(raw)
	names := append([]string{strings.ToLower(product)}, aliases...)
	for _, n := range names {
		n = strings.TrimSpace(strings.ToLower(n))
		if len(n) < 2 {
			continue
		}
		idx := strings.Index(low, n)
		if idx < 0 {
			continue
		}
		end := idx + len(n) + 24
		if end > len(low) {
			end = len(low)
		}
		seg := low[idx+len(n) : end]
		if m := reSemver.FindString(seg); m != "" {
			return m
		}
	}
	return ""
}

func parseSemver(v string) ([3]int, bool) {
	m := reSemver.FindStringSubmatch(v)
	if len(m) < 3 {
		return [3]int{}, false
	}
	maj, err1 := strconv.Atoi(m[1])
	min, err2 := strconv.Atoi(m[2])
	pat := 0
	if m[3] != "" {
		pat, _ = strconv.Atoi(m[3])
	}
	if err1 != nil || err2 != nil {
		return [3]int{}, false
	}
	return [3]int{maj, min, pat}, true
}

func cmpSemver(a, b [3]int) int {
	for i := 0; i < 3; i++ {
		if a[i] < b[i] {
			return -1
		}
		if a[i] > b[i] {
			return 1
		}
	}
	return 0
}

func matchesAnyVersionConstraint(target string, constraints []string) bool {
	tv, ok := parseSemver(target)
	if !ok {
		return true
	}
	parsedAny := false
	for _, c := range constraints {
		c = strings.TrimSpace(strings.ToLower(c))
		if c == "" || c == "*" || c == "all" {
			return true
		}
		// Support compound ranges like ">=8.1,<8.3.8" or single bounds.
		parts := strings.Split(c, ",")
		allOK := true
		for _, p := range parts {
			p = strings.TrimSpace(p)
			if p == "" {
				continue
			}
			op := "="
			rest := p
			for _, cand := range []string{">=", "<=", ">", "<", "="} {
				if strings.HasPrefix(p, cand) {
					op = cand
					rest = strings.TrimSpace(strings.TrimPrefix(p, cand))
					break
				}
			}
			cv, ok := parseSemver(rest)
			if !ok {
				continue
			}
			parsedAny = true
			cmp := cmpSemver(tv, cv)
			switch op {
			case ">=":
				if cmp < 0 {
					allOK = false
				}
			case "<=":
				if cmp > 0 {
					allOK = false
				}
			case ">":
				if cmp <= 0 {
					allOK = false
				}
			case "<":
				if cmp >= 0 {
					allOK = false
				}
			default:
				if strings.Count(rest, ".") == 1 {
					if tv[0] != cv[0] || tv[1] != cv[1] {
						allOK = false
					}
				} else if cmp != 0 {
					allOK = false
				}
			}
		}
		if allOK && parsedAny {
			return true
		}
	}
	return !parsedAny
}

// MatchVaultFingerprint is a convenience entry point triggered automatically
// when a new host/service/fingerprint asset enters Vault.
func (c *Catalog) MatchVaultFingerprint(raw string, pentestSafeOnly bool, limit int) []TieredMatch {
	return c.MatchTiered(InferAssetProfile(raw, pentestSafeOnly), limit)
}

// RecommendCapabilities returns Tier-3 broad MCP and SKILL.md recommendations
// derived from observed target technologies so operators mount only relevant
// stateful MCPs instead of carrying all schemas unconditionally.
func RecommendCapabilities(rawText string) (mcps []string, skills []string) {
	low := strings.ToLower(rawText)
	addUniq := func(dst *[]string, val string) {
		for _, cur := range *dst {
			if cur == val {
				return
			}
		}
		*dst = append(*dst, val)
	}
	if strings.Contains(low, "react") || strings.Contains(low, "vue") || strings.Contains(low, "next.js") ||
		strings.Contains(low, "webpack") || strings.Contains(low, "spa") || strings.Contains(low, "bundle.js") {
		addUniq(&mcps, "browser-mcp")
		addUniq(&skills, "web-spa-recon")
	}
	if strings.Contains(low, "elf") || strings.Contains(low, ".so") || strings.Contains(low, "binary") ||
		strings.Contains(low, "firmware") || strings.Contains(low, "disassembl") || strings.Contains(low, "pwn") ||
		strings.Contains(low, "rodata") {
		addUniq(&mcps, "re-mcp")
		addUniq(&mcps, "gdb-mcp")
		addUniq(&skills, "binary-reverse-pwn")
	}
	if strings.Contains(low, "source") || strings.Contains(low, ".git") || strings.Contains(low, "repo") ||
		strings.Contains(low, "ast") || strings.Contains(low, ".php") || strings.Contains(low, ".py") {
		addUniq(&mcps, "ast-audit-mcp")
		addUniq(&skills, "whitebox-source-audit")
	}
	if strings.Contains(low, "172.18.") || strings.Contains(low, "172.19.") || strings.Contains(low, "172.20.") ||
		strings.Contains(low, "192.168.") || strings.Contains(low, "intranet") || strings.Contains(low, "lateral") ||
		strings.Contains(low, "pivot") || strings.Contains(low, "ssh") || strings.Contains(low, "smb") {
		addUniq(&skills, "intranet-lateral")
	}
	return mcps, skills
}

// MatchTiered performs M:N conflict-pruned 3-tier weighted recall across the
// offline catalog and capability tags, returning up to limit concise matches.
func (c *Catalog) MatchTiered(prof AssetProfile, limit int) []TieredMatch {
	if limit <= 0 {
		limit = 5
	}
	var out []TieredMatch
	if c != nil && strings.TrimSpace(prof.RawText) != "" {
		rawHits := c.MatchText(prof.RawText, limit*2)
		for _, e := range rawHits {
			if conflictsWithProfile(e, prof) {
				continue
			}
			ecopy := e
			if e.UnverifiedVersion {
				out = append(out, TieredMatch{
					Tier:          2,
					Score:         0.65,
					Entry:         &ecopy,
					MissingPrereq: fmt.Sprintf("confirm exact %s version/runtime before exploitation", e.Product),
					Reason:        "product/fingerprint matched with unknown version",
				})
			} else {
				out = append(out, TieredMatch{
					Tier:   1,
					Score:  0.95,
					Entry:  &ecopy,
					Reason: "component + version/fingerprint matched without env conflict",
				})
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Tier != out[j].Tier {
			return out[i].Tier < out[j].Tier
		}
		return out[i].Score > out[j].Score
	})
	if len(out) > limit {
		out = out[:limit]
	}
	mcps, skills := RecommendCapabilities(prof.RawText)
	if len(mcps) > 0 || len(skills) > 0 {
		out = append(out, TieredMatch{
			Tier:              3,
			Score:             0.40,
			RecommendedMCPs:   mcps,
			RecommendedSkills: skills,
			Reason:            "broad asset/tech capability recommendation",
		})
	}
	return out
}
