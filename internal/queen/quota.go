package queen

import (
	"math"
	"sort"
	"strings"

	"github.com/llsforset/HiveStrike/internal/board"
)

// Exclusive attack lanes enforced by the Commander planner and SwarmRunner so
// 5-8 concurrent operators on one challenge never duplicate work.
const (
	LaneSurfaceEnum    = "surface-enum"
	LaneAuthSession    = "auth-session"
	LaneInjectionRCE   = "injection-rce"
	LaneFileLeakConfig = "file-leak-config"
	LaneStaticAudit    = "static-audit"
	LaneDynamicRE      = "dynamic-re"
	LaneLateralHost    = "lateral-host"
	LaneTunnelKeeper   = "tunnel-keeper"
	LaneDevilsAdvocate = "devils-advocate"
)

// singletonLanes may have at most 1 concurrent operator per challenge (count=1).
var singletonLanes = map[string]bool{
	LaneSurfaceEnum:    true,
	LaneTunnelKeeper:   true,
	LaneDevilsAdvocate: true,
}

var validLanes = map[string]bool{
	LaneSurfaceEnum:    true,
	LaneAuthSession:    true,
	LaneInjectionRCE:   true,
	LaneFileLeakConfig: true,
	LaneStaticAudit:    true,
	LaneDynamicRE:      true,
	LaneLateralHost:    true,
	LaneTunnelKeeper:   true,
	LaneDevilsAdvocate: true,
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

// laneFormationGuide describes the orthogonal lane contract injected into the
// Commander planning prompt whenever a challenge can run multiple operators.
const laneFormationGuide = `
BLACKLANCE STRIKE CELL FORMATION (STRICT ANTI-DUPLICATION):
Assign each line a distinct "lane" and "scope_key" (endpoint, host:port, CVE id, or search-space partition). Two concurrent operators on the same challenge MUST NEVER share the same (lane, scope_key) — the engine drops duplicates automatically (demand-gated: if only 4 genuinely distinct lanes exist, emit only 4 lines even if max is 8; NEVER pad with duplicates).
Lanes:
- surface-enum (max 1): route/port/JS/API/vhost mapping (omit once surface is mapped).
- auth-session: login, JWT, OAuth, cookies, IDOR, RBAC, credentials.
- injection-rce: SQLi, SSTI, XXE, deserialization, CMDi, upload, CVE PoC (if 2 lines, MUST bind distinct scope_key endpoints/CVEs).
- file-leak-config: path traversal, LFI, SSRF, .git/backup/config/env leak.
- static-audit (cipher): offline decompile/CFG, source audit, version diff (ZERO target traffic).
- dynamic-re (cipher): gdb/qemu/angr/unicorn, crib-drag/transform search (if 2+ lines, partition scope_key e.g. "ops:xor+add" vs "ops:xor+rol").
- lateral-host (ghost): internal host pivot — split scope_key by target host:service (e.g. "172.18.0.2:ssh", "172.18.0.4:oa").
- tunnel-keeper (ghost, max 1, multi-flag only): maintain foothold.py/relay/creds.json and local priv-esc; NO destructive ops.
- devils-advocate (max 1, only when N>=5 and stuck): challenge [unverified]/[stale-unverified] dead-ends and test overlooked attack classes (e.g. time-based blind SQLi on HTTP 500 login, non-HTTP ports).
Preferred tactical role aliases: "vanguard" (generalist primary attacker), "cipher" (RE/source/crypto), "ghost" (internal pivot/tunnel).
`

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
		var minQ, baseQ, capQ int
		if multi {
			minQ, baseQ, capQ = 3, 6, 8
		} else {
			switch c.Difficulty {
			case board.DiffEasy:
				minQ, baseQ, capQ = 1, 2, 3
			case board.DiffMedium, board.DiffUnknown:
				minQ, baseQ, capQ = 2, 3, 5
			default: // DiffHard
				minQ, baseQ, capQ = 3, 5, 8
			}
		}
		// Single-file binary RE tasks rarely benefit from 8 concurrent operators.
		if c.Track == board.TrackBinary && len(c.TargetEndpoints) <= 1 && capQ > 6 {
			capQ = 6
		}
		// No-progress shrink guard for single-flag tasks (8 -> 4 -> 2).
		if !multi && noProgress != nil {
			if np := noProgress[c.ID]; np >= 4 && capQ > 2 {
				capQ = 2
			} else if np >= 2 && capQ > 4 {
				capQ = 4
			}
		}
		if capQ > hardMax {
			capQ = hardMax
		}
		if minQ < hardMin {
			minQ = hardMin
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
		if np := noProgress[c.ID]; !multi && np > 0 {
			w /= math.Pow(1.3, float64(min(np, 4)))
		}
		specs = append(specs, &spec{id: c.ID, minQ: minQ, baseQ: baseQ, capQ: capQ, weight: w})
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

	// Pass 2: greedily allocate elastic surplus to highest weight/current below capQ.
	for used < totalPool {
		var best *spec
		bestScore := -1.0
		for _, s := range specs {
			if s.cur >= s.capQ {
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
