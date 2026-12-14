package bees

import (
	"context"
	"errors"
	"time"

	"github.com/llsforset/HiveStrike/internal/board"
	"github.com/llsforset/HiveStrike/internal/llm"
)

// How the lead a bee held is settled when the bee ends, however it ends.

// settleLead settles the lead a bee held, and runs however the bee leaves: by
// its report, by a flag it found, through a fault, or because it was stopped.
// A bee that held no lead has nothing to settle.
//
// stopped says that the bee did not get to finish its try: its challenge was
// cancelled under it, or it came to a fault. A bee that found no model did
// not get to try either.
func (sr *SwarmRunner) settleLead(ch board.Challenge, claimed, angle, attemptID string, started time.Time, beforeDead int64, solved, stopped bool, runErr error) {
	if claimed == "" {
		return
	}
	ctx := context.Background()
	// The flag may have come in on the capture path, which cancelled the bee
	// before its final report: the board's status decides whether it did.
	if fresh, err := sr.board.GetChallenge(ctx, ch.ID); err == nil && fresh.Status == board.StatusSolved {
		solved = true
	}
	// The challenge itself was cancelled (solved, parked, SIGTERM): the bee
	// was stopped, not finished, so the signal keeps its strength. A bee that
	// ended because no model was available did not get to try either.
	if !solved && (stopped || errors.Is(runErr, llm.ErrExhausted)) {
		sr.closeAttempt(ch.ID, attemptID, started, false, true, false)
		_ = sr.board.ReleaseLease(ctx, claimed, angle)
		return
	}
	afterDead, _ := sr.board.CountDeadEnds(ctx, ch.ID)
	madeDeadEnd := afterDead > beforeDead
	if madeDeadEnd {
		_ = sr.board.ResolveSignal(ctx, claimed, ch.ID)
	} else {
		_ = sr.board.DecaySignalPheromone(ctx, claimed, 0.4)
	}
	sr.closeAttempt(ch.ID, attemptID, started, solved, false, madeDeadEnd)
	_ = sr.board.ReleaseLease(ctx, claimed, angle)
}
