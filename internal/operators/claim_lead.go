package operators

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/llsforset/blacklance/internal/board"
	"github.com/llsforset/blacklance/internal/llm"
)

// claimIntelTool lets an autonomous operator claim an unclaimed Intel signal
// (acquiring an exclusive lease visible as [CLAIMED by op_X]), resolve it when
// finished, or release it cleanly if pivoting.
type claimIntelTool struct {
	board      *board.Board
	challenge  string
	operatorID string
	leaseTTL   time.Duration
	onClaimed  func(signalID string)
}

func (t *claimIntelTool) Def() llm.ToolDef {
	return llm.ToolDef{
		Name:        "claim_intel",
		Description: "Claim an unclaimed Intel signal from HOT INTEL SIGNALS (action='claim'), mark your current signal resolved when done (action='resolve'), or release your lease when pivoting (action='release').",
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"action":    map[string]any{"type": "string", "enum": []string{"claim", "resolve", "release"}, "description": "Default 'claim'"},
				"signal_id": map[string]any{"type": "string", "description": "Signal ID from HOT INTEL SIGNALS (e.g. sig_...)"},
			},
			"required": []string{"signal_id"},
		},
	}
}

func (t *claimIntelTool) IsReadOnly() bool { return false }

func (t *claimIntelTool) Execute(ctx context.Context, raw string) (string, error) {
	if t.board == nil {
		return "error: board unavailable", nil
	}
	var in struct {
		Action   string `json:"action"`
		SignalID string `json:"signal_id"`
	}
	if err := json.Unmarshal([]byte(raw), &in); err != nil {
		return "error: invalid JSON: " + err.Error(), nil
	}
	sid := strings.TrimSpace(in.SignalID)
	if sid == "" {
		return "error: signal_id is required", nil
	}
	act := strings.ToLower(strings.TrimSpace(in.Action))
	if act == "" {
		act = "claim"
	}
	switch act {
	case "resolve":
		if err := t.board.ResolveSignal(ctx, sid, t.challenge); err != nil {
			return "error: " + err.Error(), nil
		}
		_ = t.board.ReleaseLease(ctx, sid, "primary")
		return fmt.Sprintf("resolved intel signal %s", sid), nil

	case "release":
		_ = t.board.ReleaseLease(ctx, sid, "primary")
		return fmt.Sprintf("released lease on %s", sid), nil

	default:
		ttl := t.leaseTTL
		if ttl <= 0 {
			ttl = 12 * time.Minute
		}
		ok, err := t.board.ClaimSignalLease(ctx, sid, t.operatorID, "primary", ttl, time.Now())
		if err != nil {
			return "error: " + err.Error(), nil
		}
		if !ok {
			claims := t.board.ActiveSignalClaims(ctx, t.challenge, time.Now())
			return fmt.Sprintf("refused: %s is already [CLAIMED by %s]; pick another UNCLAIMED signal from board_read", sid, claims[sid]), nil
		}
		_ = t.board.OperatorClaimed(ctx, t.operatorID, sid)
		if t.onClaimed != nil {
			t.onClaimed(sid)
		}
		return fmt.Sprintf("claimed %s (lease %s); proceed with exclusive focus on this lead", sid, ttl.Round(time.Second)), nil
	}
}
