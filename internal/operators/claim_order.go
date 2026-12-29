package operators

import (
	"context"
	"strings"
	"time"

	"github.com/llsforset/blacklance/internal/board"
)

// The order a operator is sent at the leads of its challenge, and what it is told
// of those it holds: a lead that failed before ranks lower, and the way that
// failed on a lead is not sent again.

// leadsInClaimOrder is the open leads of a challenge, strongest first. With
// the claim-order switch on, how each lead went before moves it: one that
// failed ranks lower, one that worked or that other records rest on ranks
// higher.
func (sr *SquadRunner) leadsInClaimOrder(ctx context.Context, challengeID string) ([]board.RankedSignal, error) {
	if !sr.features.ClaimOrder {
		return sr.board.ActiveSignals(ctx, challengeID, time.Now(), 0.05)
	}
	ranked, err := sr.board.RankedForClaim(ctx, challengeID, time.Now())
	if err != nil {
		return nil, err
	}
	out := make([]board.RankedSignal, len(ranked))
	for i, s := range ranked {
		out[i] = s.RankedSignal
	}
	return out, nil
}

// failedApproachesNote is what a operator is told of the ways that failed on the
// lead it holds, so that the same thing is not sent again. Empty when nothing
// failed on it, or when the switch is off.
func (sr *SquadRunner) failedApproachesNote(ctx context.Context, signalID string) string {
	if !sr.features.ClaimOrder {
		return ""
	}
	h, err := sr.board.SignalHistory(ctx, signalID)
	if err != nil || len(h.FailedApproaches) == 0 {
		return ""
	}
	return " Approaches that failed on this signal before, which are not to be tried again: " + strings.Join(h.FailedApproaches, "; ") + "."
}
