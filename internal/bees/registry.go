package bees

import (
	"encoding/json"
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

type RoleSpec struct {
	Role           BeeRole
	DefaultTier    string
	MaxTurns       int
	RunBudget      time.Duration
	ConcludeBudget time.Duration
	MCPServers     []string
}

var RoleRegistry = map[BeeRole]RoleSpec{
	RoleScout:        {Role: RoleScout, DefaultTier: "fast", MaxTurns: 8, RunBudget: 2 * time.Minute, ConcludeBudget: 20 * time.Second},
	RoleBlitz:        {Role: RoleBlitz, DefaultTier: "fast", MaxTurns: 28, RunBudget: 9 * time.Minute, ConcludeBudget: 45 * time.Second},
	RoleExploit:      {Role: RoleExploit, DefaultTier: "code", MaxTurns: 36, RunBudget: 12 * time.Minute, ConcludeBudget: 45 * time.Second},
	RoleNeuroSym:     {Role: RoleNeuroSym, DefaultTier: "code", MaxTurns: 40, RunBudget: 15 * time.Minute, ConcludeBudget: 60 * time.Second, MCPServers: []string{"gdb-mcp", "ast-audit-mcp"}},
	RolePsychRedTeam: {Role: RolePsychRedTeam, DefaultTier: "code", MaxTurns: 35, RunBudget: 12 * time.Minute, ConcludeBudget: 45 * time.Second, MCPServers: []string{"redteam-mcp"}},
	RolePivot:        {Role: RolePivot, DefaultTier: "code", MaxTurns: 32, RunBudget: 12 * time.Minute, ConcludeBudget: 45 * time.Second},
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
