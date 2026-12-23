package queen

import (
	"math"
	"regexp"
	"sort"
	"strings"

	"github.com/llsforset/HiveStrike/internal/board"
)

// Exclusive attack lanes enforced by the Commander planner and SwarmRunner so
// 5-8 concurrent operators on one challenge never duplicate work.
const (
	LaneSurfaceEnum      = "surface-enum"
	LaneJSBundleAudit    = "js-bundle-audit"
	LaneAuthSession      = "auth-session"
	LaneInjectionRCE     = "injection-rce"
	LaneProtoVariant     = "proto-variant"
	LaneFileLeakConfig   = "file-leak-config"
	LaneSSRFInternal     = "ssrf-internal"
	LaneProxyParserDiff  = "proxy-parser-diff"
	LaneTimingOracle     = "timing-oracle"
	LaneCVECatalogVerify = "cve-catalog-verify"
	LaneStaticAudit      = "static-audit"
	LaneDynamicRE        = "dynamic-re"
	LaneSymExec          = "sym-exec"
	LaneTransformSearch  = "transform-search"
	LaneDCEBoundaryAudit = "dce-boundary-audit"
	LaneLateralHost      = "lateral-host"
	LaneTunnelKeeper     = "tunnel-keeper"
	LaneFootholdPersist  = "foothold-persist"
	LaneLocalPrivescLoot = "local-privesc-loot"
	LaneArchiveCrack     = "archive-crack"
	LaneDevilsAdvocate   = "devils-advocate"
)

// singletonLanes may have at most 1 concurrent operator per challenge (count=1).
var singletonLanes = map[string]bool{
	LaneSurfaceEnum:      true,
	LaneJSBundleAudit:    true,
	LaneTunnelKeeper:     true,
	LaneDCEBoundaryAudit: true,
	LaneDevilsAdvocate:   true,
}

var validLanes = map[string]bool{
	LaneSurfaceEnum:      true,
	LaneJSBundleAudit:    true,
	LaneAuthSession:      true,
	LaneInjectionRCE:     true,
	LaneProtoVariant:     true,
	LaneFileLeakConfig:   true,
	LaneSSRFInternal:     true,
	LaneProxyParserDiff:  true,
	LaneTimingOracle:     true,
	LaneCVECatalogVerify: true,
	LaneStaticAudit:      true,
	LaneDynamicRE:        true,
	LaneSymExec:          true,
	LaneTransformSearch:  true,
	LaneDCEBoundaryAudit: true,
	LaneLateralHost:      true,
	LaneTunnelKeeper:     true,
	LaneFootholdPersist:  true,
	LaneLocalPrivescLoot: true,
	LaneArchiveCrack:     true,
	LaneDevilsAdvocate:   true,
}

// NormalizeLane returns a canonical lowercase lane id, or "" if empty/unknown.
func NormalizeLane(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	s = strings.ReplaceAll(s, "_", "-")
	if validLanes[s] {
		return s
	}
	return ""
}

// NormalizePlanRole maps both BLACKLANCE tactical role names (vanguard, cipher,
// ghost) and legacy names (exploit, neuro_sym, pivot, psych_redteam) to the
// canonical internal role key, returning ("", false) for unknown values.
func NormalizePlanRole(raw string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "vanguard", "striker", "scout", "blitz", RoleExploit:
		return RoleExploit, true
	case "cipher", "analyst", RoleNeuroSym:
		return RoleNeuroSym, true
	case "ghost", "breacher", "infiltrator", RolePivot:
		return RolePivot, true
	case "specter", "redteam", RolePsychRedTeam:
		return RolePsychRedTeam, true
	default:
		return "", false
	}
}

// trackAllowsLane prevents assigning irrelevant lanes to a challenge track
// (e.g. lateral-host or tunnel-keeper on a standalone offline binary task).
func trackAllowsLane(track board.Track, lane string) bool {
	if lane == "" {
		return true
	}
	switch track {
	case board.TrackBinary:
		switch lane {
		case LaneLateralHost, LaneTunnelKeeper, LaneFootholdPersist, LaneJSBundleAudit, LaneSSRFInternal, LaneProxyParserDiff:
			return false
		}
	case board.TrackWeb, board.TrackSource:
		// Allow tunnel-keeper/lateral-host on web tracks because multi-flag
		// web-entry intranet chains are typically classified as web on recon.
		switch lane {
		case LaneDynamicRE, LaneSymExec, LaneDCEBoundaryAudit:
			return false
		}
	}
	return true
}

// trackMatrixGuide returns the 2D orthogonal (dimension x partition) matrix
// prompt tailored to the challenge's track so up to 15 concurrent operators
// divide work cleanly without duplication.
func trackMatrixGuide(track board.Track) string {
	header := `
BLACKLANCE 2D ORTHOGONAL FORMATION (DIMENSION x PARTITION — STRICT ANTI-DUPLICATION):
Assign EVERY line a distinct ("lane", "scope_key") pair. Two concurrent operators MUST NEVER share the same (lane, scope_key) — duplicates are dropped automatically.
Populate up to MAXBEES genuinely orthogonal lines where distinct hosts, endpoints, hypotheses, or search partitions exist (never pad with redundant micro-variants just to fill slots).
Preferred tactical role aliases: "vanguard" (generalist/web/app), "cipher" (RE/source/crypto), "ghost" (internal network/tunnel/relay).
`
	switch track {
	case board.TrackIntranet, board.TrackFullChain:
		return header + `Intranet / Full-Chain Lanes (up to 8 slots):
- tunnel-keeper (ghost, MANDATORY max 1 once foothold exists): maintain compact POST upload helper + single clean persistent chisel/socat relay and shared creds.json; reap stale duplicate socat child relays if >15 so conntrack never saturates; NEVER send large payloads over GET query strings.
- foothold-persist (ghost): stabilize initial access, check /etc/hosts, routes, and workspace helper scripts.
- local-privesc-loot (ghost/vanguard): inspect local config, history, permissions, and services on a named host.
- lateral-host (ghost, split scope_key strictly by host:service, e.g. "172.19.0.2:ssh", "172.19.0.4:web", "core:8080"): one operator per host:service target. NEVER assign lateral-host or auth-session to a container bridge default gateway (.1) whose evidence shows host/range infrastructure (e.g. /api/v1/ranges, cloud host OS banner, or metadata) rather than a challenge service.
- auth-session (vanguard/pivot, STRICTLY MAX 1 concurrent operator per target host IP — combine SSH/FTP/service checks on the same host sequentially at <=2-3 sockets so sibling lanes never collide on MaxStartups/fail2ban from a shared pivot IP; stop immediately on repeated connection drops and cool down 60s before single-connection verification).
- archive-crack (cipher, split by file/wordlist-slice): offline analysis/recovery of captured archives or hashes.
- injection-rce (vanguard, split by host:endpoint): application input/protocol handling.
- file-leak-config (vanguard, split by host:path): config/backup/traversal/SSRF checks.
- devils-advocate (max 1): re-check [stale-unverified] dead-ends and alternative routes.
`
	case board.TrackBinary:
		return header + `Binary / Reverse-Engineering Lanes (up to 4 slots; DO NOT emit lateral-host or tunnel-keeper):
- static-audit (cipher, split by function/section e.g. "0x1100-main", "0x12b0-vm", ".rodata-tables"): offline disassembly/decompile via re-mcp, radare2/r2, binutils-multiarch objdump, readelf (ZERO target traffic).
- dynamic-re (cipher, split by scenario/breakpoint): gdb-multiarch + qemu-x86_64/arm, unicorn emulation, strace/ltrace.
- sym-exec (cipher): angr/z3 constraint solving (note: in angr 10, check angr.claripy / z3).
- transform-search (cipher, split scope_key strictly by algorithm family, e.g. "ops:xor-add-sub", "ops:rol-ror-cbc", "ops:rc4-tea-xtea", "ops:key-schedule", "ops:multi-step"): fast compiled C/Python offline search over candidate .data/.rodata buffers against both flag{ and FLAG{ prefixes.
- dce-boundary-audit (cipher, max 1): verify whether compiler -O2 eliminated unreachable stub logic or left alternate data sections/overlays.
- surface-enum (vanguard, max 1, omit once verified): confirm whether the remote service exposes any other endpoints/ports/artifacts besides the downloaded binary.
- devils-advocate (max 1): challenge refuted assumptions or unexamined sections.
`
	default:
		return header + `Web / Application Lanes (up to 6 slots, or up to 8 on multi-flag intranet chains):
- surface-enum (vanguard, max 1, omit once mapped): routes, ports, APIs, vhosts, HTTP methods.
- js-bundle-audit (cipher/vanguard, max 1): static JS/manifest/chunk inspection (zero brute force).
- cve-catalog-verify (vanguard, split by CVE id): strictly test matched catalog advisories following their protocol caveats (do NOT ignore pitfall notes).
- proto-variant (vanguard, split scope_key strictly by endpoint/encoding/hypothesis, e.g. "signin:multipart-v1", "apps:multipart-v2", "signin:text-component", "signin:redirect-digest"): test distinct protocol variations without duplicating another operator's exact script.
- auth-session (vanguard, split by mechanism e.g. "cookies", "jwt", "oauth", "rbac"): authentication and session handling.
- injection-rce (vanguard, split by endpoint/param): input handling on distinct endpoints.
- file-leak-config (vanguard, split by surface e.g. "static-dotfiles", "backup", "lfi"): configuration/source/path exposure.
- ssrf-internal (ghost/vanguard, split by target port/service): internal service reachability.
- proxy-parser-diff (vanguard): reverse-proxy, header, and method normalization differences.
- timing-oracle (vanguard/cipher): differential timing or error-class analysis.
- static-audit (cipher, split by module/file): offline source/artifact review (use ast-audit-mcp / re-mcp).
- tunnel-keeper / foothold-persist / local-privesc-loot / lateral-host (ghost, activate ONLY once an initial shell/foothold or internal subnet is discovered on a multi-flag web target): maintain compact POST upload helper + persistent chisel/socat relay; split lateral-host by host:service.
- devils-advocate (max 1): challenge [stale-unverified] dead-ends and overlooked attack classes.
`
	}
}

var rePrivateIPv4 = regexp.MustCompile(`\b(?:10\.\d{1,3}\.\d{1,3}\.(\d{1,3})|192\.168\.\d{1,3}\.(\d{1,3})|172\.(?:1[6-9]|2\d|3[0-1])\.\d{1,3}\.(\d{1,3}))\b`)

// DetectWideBoardTopology inspects blackboard facts and signals to determine
// whether a single-entry challenge has expanded into a multi-host / foothold
// topology that warrants unlocking wide-swarm concurrency (6-8 operators).
func DetectWideBoardTopology(facts []board.Fact, signals []board.RankedSignal) bool {
	hosts := make(map[string]bool)
	serviceFacts := 0
	recordIPs := func(text string) {
		for _, m := range rePrivateIPv4.FindAllStringSubmatch(text, -1) {
			ip := m[0]
			lastOctet := m[1] + m[2] + m[3]
			if lastOctet == "1" {
				// Ignore container bridge default gateways (.1).
				continue
			}
			hosts[ip] = true
		}
	}
	for _, f := range facts {
		switch strings.ToLower(strings.TrimSpace(f.Kind)) {
		case "foothold", "pivot", "tunnel", "relay":
			return true
		case "service":
			serviceFacts++
		}
		recordIPs(f.Title + " " + f.Summary)
	}
	if serviceFacts >= 3 || len(hosts) >= 2 {
		return true
	}
	for _, s := range signals {
		recordIPs(s.Title + " " + s.PayloadJSON)
		if len(hosts) >= 2 {
			return true
		}
	}
	return false
}

// ComputeQuotas distributes the global dynamic operator pool across active
// challenges (default pool 15, per-challenge cap 8). Returns nil when dynamic
// pool sizing is not configured so legacy MaxBeesPerChallenge behavior remains
// untouched.
func ComputeQuotas(
	candidates []board.Challenge,
	cfg QueenConfig,
	noProgress map[string]int,
	flagProgress func(string) (taken, total int),
) map[string]int {
	return ComputeQuotasWithTopology(candidates, cfg, noProgress, flagProgress, nil)
}

// ComputeQuotasWithTopology scales concurrency by actual problem topology width:
// narrow single-target tasks stay lean (1-3 operators, never greedily stuffed by
// idle pool surplus, and converging down to 1 when stalled), whereas multi-flag,
// multi-endpoint, intranet/source tracks, or targets where the blackboard
// discovered wider internal topology dynamically expand up to 6-8 operators.
func ComputeQuotasWithTopology(
	candidates []board.Challenge,
	cfg QueenConfig,
	noProgress map[string]int,
	flagProgress func(string) (taken, total int),
	wideBoard map[string]bool,
) map[string]int {
	if cfg.MaxTotalOperators <= 0 && cfg.MaxOperatorsPerChallenge <= 0 {
		return nil
	}
	totalPool := cfg.MaxTotalOperators
	if totalPool <= 0 {
		totalPool = 15
	}
	hardMax := cfg.MaxOperatorsPerChallenge
	if hardMax <= 0 {
		hardMax = 8
	}
	if hardMax > PlanMaxBees {
		hardMax = PlanMaxBees
	}
	hardMin := cfg.MinOperatorsPerChallenge
	if hardMin <= 0 {
		hardMin = 1
	}

	type spec struct {
		id     string
		wide   bool
		minQ   int
		baseQ  int
		capQ   int
		weight float64
		cur    int
	}
	specs := make([]*spec, 0, len(candidates))
	for _, c := range candidates {
		taken, total := 0, 1
		if flagProgress != nil {
			taken, total = flagProgress(c.ID)
			if total <= 0 {
				total = 1
			}
		}
		multi := total > 1
		wide := multi ||
			c.Track == board.TrackIntranet ||
			c.Track == board.TrackFullChain ||
			c.Track == board.TrackSource ||
			len(c.TargetEndpoints) > 1 ||
			(wideBoard != nil && wideBoard[c.ID])

		np := 0
		if noProgress != nil {
			np = noProgress[c.ID]
		}

		var minQ, baseQ, capQ int
		if wide {
			minQ, baseQ, capQ = 3, 6, 8
			// Stalled wide topologies smoothly step down concurrency (preserving
			// relay + focused leads) rather than burning 8 operators in circles;
			// any new fact/signal/flag resets noProgress and restores 6-8 slots.
			if np >= 3 && capQ > 3 {
				capQ = 3
			} else if np >= 2 && capQ > 4 {
				capQ = 4
			}
		} else {
			switch c.Difficulty {
			case board.DiffEasy:
				minQ, baseQ, capQ = 1, 2, 2
			case board.DiffMedium, board.DiffUnknown:
				minQ, baseQ, capQ = 1, 2, 3
			default: // DiffHard narrow single-target web/app or single-file binary
				minQ, baseQ, capQ = 1, 3, 3
			}
			// Converge narrow single-target challenges down to 2 -> 1 operator
			// on consecutive zero-progress rounds instead of padding companions.
			if np >= 2 {
				minQ, baseQ, capQ = 1, 1, 1
			} else if np == 1 && baseQ > 2 {
				baseQ, capQ = 2, 2
			}
		}
		if capQ > hardMax {
			capQ = hardMax
		}
		// Allow stalled narrow tasks (np >= 2) to converge to 1 operator even if
		// MinOperatorsPerChallenge was configured to 2.
		effectiveMin := hardMin
		if !wide && np >= 2 {
			effectiveMin = 1
		}
		if minQ < effectiveMin {
			minQ = effectiveMin
		}
		if minQ > capQ {
			minQ = capQ
		}
		if baseQ > capQ {
			baseQ = capQ
		}
		if baseQ < minQ {
			baseQ = minQ
		}
		remPts := float64(c.BasePoints)
		if remPts <= 0 {
			remPts = 100
		}
		if multi {
			remPts = remPts * float64(max(1, total-taken)) / float64(total)
		}
		w := remPts
		if multi {
			w *= 1.6
		}
		if taken > 0 {
			w *= 1.2
		}
		if np > 0 {
			decayBase := 1.3
			if multi {
				decayBase = 1.25
			}
			w /= math.Pow(decayBase, float64(min(np, 4)))
		}
		specs = append(specs, &spec{id: c.ID, wide: wide, minQ: minQ, baseQ: baseQ, capQ: capQ, weight: w})
	}
	if len(specs) == 0 {
		return map[string]int{}
	}

	// Sort deterministically by weight descending for tie-breaking.
	sort.SliceStable(specs, func(i, j int) bool {
		if specs[i].weight != specs[j].weight {
			return specs[i].weight > specs[j].weight
		}
		return specs[i].id < specs[j].id
	})

	used := 0
	// Pass 1: allocate baseQ (or scale down to minQ if pool is tight).
	sumBase := 0
	for _, s := range specs {
		sumBase += s.baseQ
	}
	if sumBase <= totalPool {
		for _, s := range specs {
			s.cur = s.baseQ
			used += s.cur
		}
	} else {
		// Guarantee minQ first (while budget permits), then distribute remaining by weight.
		for _, s := range specs {
			if used+s.minQ <= totalPool {
				s.cur = s.minQ
				used += s.cur
			} else if used < totalPool {
				s.cur = 1
				used++
			}
		}
	}

	// Pass 2: greedily allocate elastic surplus ONLY to wide-topology challenges
	// (multi-flag, multi-host, intranet/source, or board-expanded surfaces) so
	// narrow single-target tasks are never over-stuffed with redundant operators.
	for used < totalPool {
		var best *spec
		bestScore := -1.0
		for _, s := range specs {
			if !s.wide || s.cur >= s.capQ {
				continue
			}
			sc := s.weight / float64(s.cur+1)
			if sc > bestScore {
				bestScore = sc
				best = s
			}
		}
		if best == nil {
			break
		}
		best.cur++
		used++
	}

	out := make(map[string]int, len(specs))
	for _, s := range specs {
		if s.cur > 0 {
			out[s.id] = s.cur
		}
	}
	return out
}

// overlapsConfirmedDead reports whether candidate text substantially matches a
// dead-end fingerprint confirmed by at least 2 distinct operators.
func overlapsConfirmedDead(text string, confirmed []string) bool {
	if len(confirmed) == 0 {
		return false
	}
	low := strings.ToLower(strings.TrimSpace(text))
	if low == "" {
		return false
	}
	tokens := significantWords(low)
	if len(tokens) < 3 {
		return false
	}
	for _, fp := range confirmed {
		if len(fp) >= 12 && strings.Contains(low, fp) {
			return true
		}
		fpToks := significantWords(fp)
		if len(fpToks) < 3 {
			continue
		}
		overlap := 0
		for w := range fpToks {
			if tokens[w] {
				overlap++
			}
		}
		if float64(overlap)/float64(len(fpToks)) >= 0.72 {
			return true
		}
	}
	return false
}

func significantWords(s string) map[string]bool {
	out := map[string]bool{}
	cur := strings.Builder{}
	flush := func() {
		if cur.Len() >= 4 {
			w := cur.String()
			switch w {
			case "with", "that", "this", "from", "into", "over", "using", "check", "test", "probe", "prove", "return", "exact", "target", "challenge":
			default:
				out[w] = true
			}
		}
		cur.Reset()
	}
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '/' || r == '-' || r == '_' {
			cur.WriteRune(r)
		} else {
			flush()
		}
	}
	flush()
	return out
}

var (
	reArsenalCVE  = regexp.MustCompile(`(?i)\bcve-\d{4}-\d+\b`)
	reArsenalLine = regexp.MustCompile(`(?im)^\s*-\s*\[([a-z0-9_.-]+)\]\s*([a-z0-9_.-]+)`)
)

// matchesArsenalAdvisory reports whether a planned operator focus/goal targets
// an active offline catalog advisory matched to the challenge's observed stack.
// Matched advisories are exempted from ConfirmedDead suppression so an unverified
// or premature dead-end vote cannot permanently lock out a version-matched CVE.
func matchesArsenalAdvisory(text, arsenalHints string) bool {
	if strings.TrimSpace(text) == "" || strings.TrimSpace(arsenalHints) == "" {
		return false
	}
	lowText := strings.ToLower(text)
	lowHints := strings.ToLower(arsenalHints)
	for _, cve := range reArsenalCVE.FindAllString(lowHints, -1) {
		if strings.Contains(lowText, cve) {
			return true
		}
	}
	for _, line := range strings.Split(lowHints, "\n") {
		m := reArsenalLine.FindStringSubmatch(line)
		if len(m) < 3 {
			continue
		}
		entryID, product := m[1], m[2]
		if len(entryID) >= 4 && strings.Contains(lowText, entryID) {
			return true
		}
		if strings.Contains(line, "cve-") && len(product) >= 4 {
			if strings.Contains(lowText, product) {
				return true
			}
			if product == "nextjs" && strings.Contains(lowText, "next.js") {
				return true
			}
		}
	}
	return false
}
