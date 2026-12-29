package board

import (
	"context"
	"encoding/json"
	"strings"
	"time"
)

// A bounty is a lead a operator offers to the squad: something it suspects and
// could not prove, the role it takes to prove it, and the evidence it rests
// on.

// SigBounty is the kind of a lead that is a bounty. Its payload names the
// role that could prove it, as {"role": "exploit|neuro_sym|psych_redteam|pivot"}.
const SigBounty SignalKind = "bounty"

// bountyRoleName is the role a bounty asks for, as written in its payload, or
// "" when it names none.
func bountyRoleName(payloadJSON string) string {
	var payload struct {
		Role string `json:"role"`
	}
	_ = json.Unmarshal([]byte(payloadJSON), &payload)
	return strings.TrimSpace(payload.Role)
}

// OpenBounties lists the bounties of a challenge that no operator has worked on
// yet, strongest first. A operator takes a bounty by working its lead; from then
// on the bounty is claimed, whatever came of the try.
func (b *Board) OpenBounties(ctx context.Context, challengeID string) ([]RankedSignal, error) {
	sigs, err := b.ActiveSignals(ctx, challengeID, time.Now(), 0.05)
	if err != nil {
		return nil, err
	}
	var out []RankedSignal
	for _, s := range sigs {
		if s.Kind != SigBounty {
			continue
		}
		// A operator that has a try at the lead, open or closed, took the bounty.
		rows, err := b.db.QueryContext(ctx, `SELECT 1 FROM signal_attempts WHERE signal_id = ? LIMIT 1`, s.ID)
		if err != nil {
			return nil, err
		}
		tried := rows.Next()
		_ = rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
		if !tried {
			out = append(out, s)
		}
	}
	return out, nil
}

// BountyTakes is the role a bounty says could prove it, as one of the roles
// of the squad, and "" for any other record. A operator chooses the role out of
// the ones the squad has; one it made up names no operator.
func BountyTakes(kind string, payloadJSON string) string {
	if SignalKind(kind) != SigBounty {
		return ""
	}
	switch role := bountyRoleName(payloadJSON); role {
	case "exploit", "neuro_sym", "psych_redteam", "pivot":
		return role
	}
	return ""
}
