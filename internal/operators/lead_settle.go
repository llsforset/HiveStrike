package operators

import (
	"context"
	"errors"
	"time"

	"github.com/llsforset/blacklance/internal/board"
	"github.com/llsforset/blacklance/internal/llm"
)

// How the lead a operator held is settled when the operator ends, however it ends.

// settleLead settles the lead a operator held, and runs however the operator leaves: by
// its report, by a flag it found, through a fault, or because it was stopped.
// A operator that held no lead has nothing to settle.
//
// stopped says that the operator did not get to finish its try: its challenge was
// cancelled under it, or it came to a fault. A operator that found no model did
// not get to try either.
func (sr *SquadRunner) settleLead(ch board.Challenge, claimed, angle, attemptID string, started time.Time, beforeDead int64, solved, stopped bool, runErr error, operatorID string) {
	if claimed == "" {
		return
	}
	ctx := context.Background()
	// The flag may have come in on the capture path, which cancelled the operator
	// before its final report: the board's status decides whether it did.
	if fresh, err := sr.board.GetChallenge(ctx, ch.ID); err == nil && fresh.Status == board.StatusSolved {
		solved = true
	}
	// The challenge itself was cancelled (solved, parked, SIGTERM): the operator
	// was stopped, not finished, so the signal keeps its strength. A operator that
	// ended because no model was available did not get to try either.
	if !solved && (stopped || errors.Is(runErr, llm.ErrExhausted)) {
		sr.closeAttempt(ch.ID, attemptID, started, false, true, false, "")
		_ = sr.board.ReleaseLease(ctx, claimed, angle)
		return
	}
	afterDead, _ := sr.board.CountDeadEnds(ctx, ch.ID)
	madeDeadEnd := afterDead > beforeDead
	author := ""
	if ch.LocalWorkflow(sr.noFlags, sr.startsTargets) {
		author = operatorID
		madeDeadEnd = false
		deads, _ := sr.board.DeadEndsSince(ctx, ch.ID, started.Unix()-1)
		for _, d := range deads {
			if d.CreatorOperator == operatorID {
				madeDeadEnd = true
				break
			}
		}
	}
	if madeDeadEnd {
		_ = sr.board.ResolveSignal(ctx, claimed, ch.ID)
	} else {
		_ = sr.board.DecaySignalPriority(ctx, claimed, 0.4)
	}
	sr.closeAttempt(ch.ID, attemptID, started, solved, false, madeDeadEnd, author)
	_ = sr.board.ReleaseLease(ctx, claimed, angle)
}
