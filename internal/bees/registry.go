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

// RoleSpec is what a bee of a role may spend: how many turns, how long, and
// how long its last word may take. MaxTurns, RunBudget and ConcludeBudget
// are the base values; see BudgetFor.
type RoleSpec struct {
	Role           BeeRole
	DefaultTier    string
	MaxTurns       int
	RunBudget      time.Duration
	ConcludeBudget time.Duration
	MCPServers     []string
}

// RoleRegistry is what a bee of each role may spend at a budget scale of one:
// the turns, the time, and the time of its last word. A scout is small and
// quick, a blitz bee is the fast path, and the roles of the swarm are larger;
// neuro_sym, which reads binaries and source, is the largest.
var RoleRegistry = map[BeeRole]RoleSpec{
	RoleScout:        {Role: RoleScout, DefaultTier: "fast", MaxTurns: 8, RunBudget: 2 * time.Minute, ConcludeBudget: 20 * time.Second},
	RoleBlitz:        {Role: RoleBlitz, DefaultTier: "fast", MaxTurns: 28, RunBudget: 9 * time.Minute, ConcludeBudget: 45 * time.Second},
	RoleExploit:      {Role: RoleExploit, DefaultTier: "code", MaxTurns: 36, RunBudget: 12 * time.Minute, ConcludeBudget: 45 * time.Second},
	RoleNeuroSym:     {Role: RoleNeuroSym, DefaultTier: "code", MaxTurns: 40, RunBudget: 15 * time.Minute, ConcludeBudget: 60 * time.Second, MCPServers: []string{"gdb-mcp", "ast-audit-mcp"}},
	RolePsychRedTeam: {Role: RolePsychRedTeam, DefaultTier: "code", MaxTurns: 35, RunBudget: 12 * time.Minute, ConcludeBudget: 45 * time.Second, MCPServers: []string{"redteam-mcp"}},
	RolePivot:        {Role: RolePivot, DefaultTier: "code", MaxTurns: 32, RunBudget: 12 * time.Minute, ConcludeBudget: 45 * time.Second},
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

// BudgetFor is what a bee of a role may spend at a budget scale: as many
// turns and as much time as the base values, times the scale. A scale below
// one gives a bee less than the base; a turn is never taken away by rounding,
// so a bee always has at least one turn and one second.
func BudgetFor(role BeeRole, scale float64) RoleSpec {
	spec, ok := RoleRegistry[role]
	if !ok {
		spec = RoleRegistry[RoleExploit]
	}
	scale = BudgetScale(scale)
	spec.MaxTurns = scaledCount(spec.MaxTurns, scale)
	spec.RunBudget = scaledTime(spec.RunBudget, scale)
	spec.ConcludeBudget = scaledTime(spec.ConcludeBudget, scale)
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

func scaledCount(n int, scale float64) int {
	if n <= 0 {
		return 0
	}
	out := int(math.Round(float64(n) * scale))
	if out < 1 {
		out = 1
	}
	return out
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

// bountyRoleOf reads the role a bounty asks for out of its payload. A bounty
// that names no role the swarm has leaves the choice to the track.
func bountyRoleOf(payloadJSON string, fallback BeeRole) BeeRole {
	var payload struct {
		Role string `json:"role"`
	}
	if err := json.Unmarshal([]byte(payloadJSON), &payload); err != nil {
		return fallback
	}
	switch r := BeeRole(strings.TrimSpace(payload.Role)); r {
	case RoleExploit, RoleNeuroSym, RolePsychRedTeam, RolePivot:
		return r
	}
	return fallback
}
