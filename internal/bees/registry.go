package bees

import (
	"encoding/json"
	"math"
	"strings"
	"time"

	"github.com/llsforset/HiveStrike/internal/board"
)

type BeeRole string

const (
	RoleScout        BeeRole = "scout"
	RoleBlitz        BeeRole = "blitz"
	RoleExploit      BeeRole = "exploit"
	RoleNeuroSym     BeeRole = "neuro_sym"
	RolePsychRedTeam BeeRole = "psych_redteam"
	RolePivot        BeeRole = "pivot"
)

// RoleSpec is what a bee of a role may spend: how long it may run, and how
// long its last word may take. RunBudget and ConcludeBudget are the base
// values; see BudgetFor.
//
// A bee is bound by its time alone. It used to be bound by its number of
// turns as well, and that is what stopped it: in the second real run the
// scout ended on its sixteenth turn with half of its time left, and every
// blitz bee on its fifty-sixth, none of them at the step the challenge was
// about.
type RoleSpec struct {
	Role           BeeRole
	DefaultTier    string
	RunBudget      time.Duration
	ConcludeBudget time.Duration
	MCPServers     []string
}

// RoleRegistry is what a bee of each role may spend at a budget scale of one:
// the time, and the time of its last word. A scout is small and quick, a
// blitz bee is the fast path, and the roles of the swarm are larger;
// neuro_sym, which reads binaries and source, is the largest.
var RoleRegistry = map[BeeRole]RoleSpec{
	RoleScout:        {Role: RoleScout, DefaultTier: "fast", RunBudget: 2 * time.Minute, ConcludeBudget: 20 * time.Second},
	RoleBlitz:        {Role: RoleBlitz, DefaultTier: "code", RunBudget: 9 * time.Minute, ConcludeBudget: 45 * time.Second, MCPServers: []string{"ast-audit-mcp", "browser-mcp", "gdb-mcp", "re-mcp"}},
	RoleExploit:      {Role: RoleExploit, DefaultTier: "code", RunBudget: 12 * time.Minute, ConcludeBudget: 45 * time.Second, MCPServers: []string{"ast-audit-mcp", "browser-mcp", "gdb-mcp", "re-mcp"}},
	RoleNeuroSym:     {Role: RoleNeuroSym, DefaultTier: "code", RunBudget: 15 * time.Minute, ConcludeBudget: 60 * time.Second, MCPServers: []string{"gdb-mcp", "ast-audit-mcp", "browser-mcp", "re-mcp"}},
	RolePsychRedTeam: {Role: RolePsychRedTeam, DefaultTier: "code", RunBudget: 12 * time.Minute, ConcludeBudget: 45 * time.Second, MCPServers: []string{"redteam-mcp"}},
	RolePivot:        {Role: RolePivot, DefaultTier: "code", RunBudget: 12 * time.Minute, ConcludeBudget: 45 * time.Second, MCPServers: []string{"ast-audit-mcp", "browser-mcp", "gdb-mcp", "re-mcp"}},
}

// DefaultBudgetScale is how many times the base budget a bee may spend when
// the configuration says nothing. It is twice what it was at first: on a real
// target a blitz bee ended on its turn limit while it was still working
// through what it had found, and the bees that reached the target were the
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
// scales (>= 0.1) so shrinking bee_budget_scale never starves a bee (especially
// a scout with a large recon trace) of time to emit its structured JSON summary.
const MinConcludeBudget = 45 * time.Second

// BudgetFor is what a bee of a role may spend at a budget scale: RunBudget is
// the base value times scale; ConcludeBudget is at least MinConcludeBudget for
// normal scales (>= 0.1). Tiny test scales (< 0.1) scale both down to a minimum
// of one second.
func BudgetFor(role BeeRole, scale float64) RoleSpec {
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

// LongestBudget is the longest time a bee of any role may run at a scale,
// its last word included. A lease on a lead is taken for at least this long,
// so that it does not run out under a bee that is still at work.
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

func SelectRoleForSignal(ch board.Challenge, sig board.Signal) BeeRole {
	switch sig.Kind {
	case board.SigBounty:
		// A bounty names the role that could prove it; one the swarm has
		// not sends the bee as the track calls for.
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

// roleForTrack is the role a lead of no special kind sends its bee as.
func roleForTrack(ch board.Challenge) BeeRole {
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
// specter) and legacy role names to the canonical BeeRole.
func NormalizeRole(raw string) (BeeRole, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case string(RoleScout):
		return RoleScout, true
	case string(RoleBlitz):
		return RoleBlitz, true
	case string(RoleExploit), "vanguard", "striker":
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
// that names no role the swarm has leaves the choice to the track.
func bountyRoleOf(payloadJSON string, fallback BeeRole) BeeRole {
	var payload struct {
		Role string `json:"role"`
	}
	if err := json.Unmarshal([]byte(payloadJSON), &payload); err != nil {
		return fallback
	}
	if r, ok := NormalizeRole(payload.Role); ok {
		switch r {
		case RoleExploit, RoleNeuroSym, RolePsychRedTeam, RolePivot:
			return r
		}
	}
	return fallback
}
