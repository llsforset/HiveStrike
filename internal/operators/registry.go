package operators

import (
	"encoding/json"
	"math"
	"regexp"
	"strings"
	"time"

	"github.com/llsforset/blacklance/internal/board"
)

type OperatorRole string

const (
	RoleScout        OperatorRole = "scout"
	RoleBlitz        OperatorRole = "blitz"
	RoleStriker      OperatorRole = "striker"
	RoleVerifier     OperatorRole = "verifier"
	RoleExploit      OperatorRole = "exploit"
	RoleNeuroSym     OperatorRole = "neuro_sym"
	RolePsychRedTeam OperatorRole = "psych_redteam"
	RolePivot        OperatorRole = "pivot"
)

// RoleSpec is what a operator of a role may spend: how long it may run, and how
// long its last word may take. RunBudget and ConcludeBudget are the base
// values; see BudgetFor.
//
// A operator is bound by its time alone. It used to be bound by its number of
// turns as well, and that is what stopped it: in the second real run the
// scout ended on its sixteenth turn with half of its time left, and every
// blitz operator on its fifty-sixth, none of them at the step the challenge was
// about.
type RoleSpec struct {
	Role           OperatorRole
	DefaultTier    string
	RunBudget      time.Duration
	ConcludeBudget time.Duration
	MCPServers     []string
}

// RoleRegistry is what a operator of each role may spend at a budget scale of one:
// the time, and the time of its last word. A scout is small and quick, a
// blitz operator is the fast path, and the roles of the squad are larger;
// neuro_sym, which reads binaries and source, is the largest.
var fullStackMCPs = []string{"ast-audit-mcp", "browser-mcp", "gdb-mcp", "re-mcp"}

// BlitzMaxRunBudget is the hard single-agent fast-path ceiling for Easy/Medium
// targets at normal runtime scales: if a target does not fall within 8m, Blitz
// flushes its recon/dead-ends and hands off immediately to multi-agent Squad waves.
const BlitzMaxRunBudget = 8 * time.Minute

var RoleRegistry = map[OperatorRole]RoleSpec{
	RoleScout:        {Role: RoleScout, DefaultTier: "fast", RunBudget: 2 * time.Minute, ConcludeBudget: 20 * time.Second},
	RoleBlitz:        {Role: RoleBlitz, DefaultTier: "code", RunBudget: 9 * time.Minute, ConcludeBudget: 45 * time.Second, MCPServers: fullStackMCPs},
	RoleStriker:      {Role: RoleStriker, DefaultTier: "code", RunBudget: 12 * time.Minute, ConcludeBudget: 45 * time.Second, MCPServers: fullStackMCPs},
	RoleVerifier:     {Role: RoleVerifier, DefaultTier: "reason", RunBudget: 12 * time.Minute, ConcludeBudget: 45 * time.Second, MCPServers: fullStackMCPs},
	RoleExploit:      {Role: RoleExploit, DefaultTier: "code", RunBudget: 12 * time.Minute, ConcludeBudget: 45 * time.Second, MCPServers: fullStackMCPs},
	RoleNeuroSym:     {Role: RoleNeuroSym, DefaultTier: "code", RunBudget: 15 * time.Minute, ConcludeBudget: 60 * time.Second, MCPServers: fullStackMCPs},
	RolePsychRedTeam: {Role: RolePsychRedTeam, DefaultTier: "code", RunBudget: 12 * time.Minute, ConcludeBudget: 45 * time.Second, MCPServers: []string{"redteam-mcp"}},
	RolePivot:        {Role: RolePivot, DefaultTier: "code", RunBudget: 12 * time.Minute, ConcludeBudget: 45 * time.Second, MCPServers: fullStackMCPs},
}

// DefaultBudgetScale is how many times the base budget a operator may spend when
// the configuration says nothing. It is twice what it was at first: on a real
// target a blitz operator ended on its turn limit while it was still working
// through what it had found, and the operators that reached the target were the
// only ones that had.
const DefaultBudgetScale = 2

// BudgetScale is the scale the configuration named, or the default.
func BudgetScale(scale float64) float64 {
	if scale <= 0 {
		return DefaultBudgetScale
	}
	return scale
}

// MinConcludeBudget is the floor applied to ConcludeBudget for normal runtime
// scales (>= 0.1) so shrinking operator_budget_scale never starves an operator (especially
// a scout with a large recon trace) of time to emit its structured JSON summary.
const MinConcludeBudget = 45 * time.Second

// BudgetFor is what a operator of a role may spend at a budget scale: RunBudget is
// the base value times scale; ConcludeBudget is at least MinConcludeBudget for
// normal scales (>= 0.1). Tiny test scales (< 0.1) scale both down to a minimum
// of one second.
func BudgetFor(role OperatorRole, scale float64) RoleSpec {
	spec, ok := RoleRegistry[role]
	if !ok {
		spec = RoleRegistry[RoleExploit]
	}
	scale = BudgetScale(scale)
	spec.RunBudget = scaledTime(spec.RunBudget, scale)
	spec.ConcludeBudget = scaledTime(spec.ConcludeBudget, scale)
	if scale >= 0.1 && spec.ConcludeBudget < MinConcludeBudget {
		spec.ConcludeBudget = MinConcludeBudget
	}
	return spec
}

// LongestBudget is the longest time a operator of any role may run at a scale,
// its last word included. A lease on a lead is taken for at least this long,
// so that it does not run out under a operator that is still at work.
func LongestBudget(scale float64) time.Duration {
	longest := time.Duration(0)
	for role := range RoleRegistry {
		spec := BudgetFor(role, scale)
		if took := spec.RunBudget + spec.ConcludeBudget; took > longest {
			longest = took
		}
	}
	return longest
}

func scaledTime(d time.Duration, scale float64) time.Duration {
	if d <= 0 {
		return 0
	}
	out := time.Duration(math.Round(float64(d) * scale))
	if out < time.Second {
		out = time.Second
	}
	return out
}

func SelectRoleForSignal(ch board.Challenge, sig board.Signal) OperatorRole {
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(sig.Title)), "contextual wordlist") {
		return roleForTrack(ch)
	}
	switch sig.Kind {
	case board.SigBounty:
		// A bounty names the role that could prove it; one the squad has
		// not sends the operator as the track calls for.
		return bountyRoleOf(sig.PayloadJSON, roleForTrack(ch))
	case board.SigCredential, board.SigShellSession, board.SigInternalNet:
		return RolePivot
	case board.SigBinarySample, board.SigSourceRepo:
		return RoleNeuroSym
	case board.SigAIAgentTarget:
		return RolePsychRedTeam
	}
	return roleForTrack(ch)
}

// roleForTrack is the role a lead of no special kind sends its operator as.
func roleForTrack(ch board.Challenge) OperatorRole {
	switch ch.Track {
	case board.TrackBinary, board.TrackSource:
		return RoleNeuroSym
	case board.TrackAIAgent, board.TrackSocial:
		return RolePsychRedTeam
	case board.TrackIntranet:
		return RolePivot
	default:
		return RoleExploit
	}
}

// NormalizeRole maps BLACKLANCE tactical role aliases (vanguard, cipher, ghost,
// specter) and legacy role names to the canonical OperatorRole.
func NormalizeRole(raw string) (OperatorRole, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case string(RoleScout):
		return RoleScout, true
	case string(RoleBlitz):
		return RoleBlitz, true
	case string(RoleStriker):
		return RoleStriker, true
	case string(RoleVerifier), "challenger", "auditor":
		return RoleVerifier, true
	case string(RoleExploit), "vanguard":
		return RoleExploit, true
	case string(RoleNeuroSym), "cipher", "analyst":
		return RoleNeuroSym, true
	case string(RolePivot), "ghost", "breacher", "infiltrator":
		return RolePivot, true
	case string(RolePsychRedTeam), "specter", "redteam":
		return RolePsychRedTeam, true
	default:
		return "", false
	}
}

// bountyRoleOf reads the role a bounty asks for out of its payload. A bounty
// that names no role the squad has leaves the choice to the track.
func bountyRoleOf(payloadJSON string, fallback OperatorRole) OperatorRole {
	var payload struct {
		Role string `json:"role"`
	}
	if err := json.Unmarshal([]byte(payloadJSON), &payload); err != nil {
		return fallback
	}
	if r, ok := NormalizeRole(payload.Role); ok {
		switch r {
		case RoleStriker, RoleVerifier, RoleExploit, RoleNeuroSym, RolePsychRedTeam, RolePivot:
			return r
		}
	}
	return fallback
}

var reBinaryMCPCues = regexp.MustCompile(`(?i)(?:\b(?:elf|pwn|gdb|radare|r2|angr|firmware|decompile|disassembl\w*|rop|shellcode|checksec|libc|apk|binary|ghidra|objdump|readelf)\b|逆向|二进制|固件|嵌入式|\.(?:elf|bin|so|apk|ko)\b)`)

// SelectMCPServers chooses the minimal lossless set of MCP servers for an
// operator given its role, challenge track, and live board evidence. Pure Web
// and source-audit challenges omit re-mcp/gdb-mcp to cut per-turn tool schema
// overhead, while automatically restoring them the moment binary cues,
// SigBinarySample signals, or TrackFullChain/TrackIntranet/TrackUnknown appear.
func SelectMCPServers(role OperatorRole, base []string, ch board.Challenge, taskKind board.TaskKind, mission string, facts []board.Fact, sigs []board.RankedSignal) []string {
	if len(base) == 0 {
		return nil
	}
	// Non-security everyday workbench / local workflow tasks never mount
	// security MCP toolsets (ast-audit, browser, gdb, re, redteam).
	if taskKind != "" && !taskKind.IsSecurityMode() {
		return nil
	}
	if role == RoleScout || role == RolePsychRedTeam {
		return base
	}
	allowed := make(map[string]bool, len(base))
	for _, s := range base {
		allowed[s] = true
	}
	hasHTTP := false
	for _, ep := range ch.TargetEndpoints {
		low := strings.ToLower(strings.TrimSpace(ep))
		if strings.HasPrefix(low, "http://") || strings.HasPrefix(low, "https://") {
			hasHTTP = true
			break
		}
	}
	hasBinary := ch.Track == board.TrackBinary || ch.Track == board.TrackFullChain ||
		ch.Track == board.TrackIntranet || ch.Track == board.TrackUnknown ||
		role == RoleNeuroSym
	if !hasBinary {
		for _, s := range sigs {
			if s.Kind == board.SigBinarySample {
				hasBinary = true
				break
			}
		}
	}
	if !hasBinary {
		var corpus strings.Builder
		corpus.WriteString(ch.Title)
		corpus.WriteByte('\n')
		corpus.WriteString(ch.Description)
		corpus.WriteByte('\n')
		corpus.WriteString(mission)
		for _, f := range facts {
			corpus.WriteByte('\n')
			corpus.WriteString(f.Title)
			corpus.WriteByte(' ')
			corpus.WriteString(f.Summary)
		}
		hasBinary = reBinaryMCPCues.MatchString(corpus.String())
	}

	want := make(map[string]bool, len(base))
	switch ch.Track {
	case board.TrackWeb, board.TrackSource:
		want["ast-audit-mcp"] = true
		if taskKind != board.TaskAudit || hasHTTP || len(ch.TargetEndpoints) > 0 {
			want["browser-mcp"] = true
		}
		if hasBinary {
			want["re-mcp"] = true
			want["gdb-mcp"] = true
		}
	case board.TrackBinary:
		want["ast-audit-mcp"] = true
		want["re-mcp"] = true
		want["gdb-mcp"] = true
		if hasHTTP {
			want["browser-mcp"] = true
		}
	default:
		// TrackFullChain, TrackIntranet, TrackUnknown, TrackSocial, TrackAIAgent:
		// keep the full role MCP stack so mixed-domain paths never lose tooling.
		return base
	}
	out := make([]string, 0, len(base))
	for _, s := range base {
		if want[s] && allowed[s] {
			out = append(out, s)
		}
	}
	return out
}
