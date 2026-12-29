package commander

import (
	"context"
	"log"
	"time"

	"github.com/llsforset/blacklance/internal/board"
)

// How the difficulty of a challenge is corrected as the work goes.

// fastSolve is how little active time a solve may take for the challenge to
// be taken easier than it was graded. A challenge solved in this time was
// not as hard as its grade said.
const fastSolve = 5 * time.Minute

// nextDifficulty is the grade one step up (or down), and the same at the top
// (or the bottom).
func nextDifficulty(d board.Difficulty, up bool) board.Difficulty {
	ladder := []board.Difficulty{board.DiffEasy, board.DiffMedium, board.DiffHard}
	at := -1
	for i, step := range ladder {
		if step == d {
			at = i
		}
	}
	// A challenge never graded starts in the middle when it goes up, and
	// stays ungraded when it goes down: nothing says where it stood.
	if at < 0 {
		if up {
			return board.DiffMedium
		}
		return d
	}
	if up && at < len(ladder)-1 {
		return ladder[at+1]
	}
	if !up && at > 0 {
		return ladder[at-1]
	}
	return d
}

// correctDifficulty raises the difficulty of a challenge when a round of the
// squad has ended without a flag. A round is one plan of the squad stage; the
// commander notes the plan it sent the last round with (noteRound), and when that
// round is over — no operator of the challenge is running and it is still
// unsolved — the difficulty goes up one step and the round is struck.
//
// What was struck is forgotten with this commander. After a restart the first
// round run is counted as a first one: the round that ended while the engine
// was down is not counted.
func (q *Commander) correctDifficulty(ctx context.Context, c board.Challenge) board.Challenge {
	q.mu.Lock()
	open := q.roundOpen[c.ID]
	q.mu.Unlock()
	if !open {
		return c
	}
	next := nextDifficulty(c.Difficulty, true)
	if next != c.Difficulty {
		if err := q.board.SetClassification(ctx, c.ID, c.Track, next); err != nil {
			log.Printf("[commander] %s could not have its difficulty set to %s: %v", c.ID, next, err)
			return c
		}
		// On a range that takes no flag the round ends without every goal of
		// the target reached, and the log says that.
		ended := "without a flag"
		if !q.takesFlags {
			ended = "without every goal of the target reached"
		}
		log.Printf("[commander] %s: a round of the squad ended %s; difficulty %s -> %s", c.ID, ended, c.Difficulty, next)
		c.Difficulty = next
	}
	q.mu.Lock()
	delete(q.roundOpen, c.ID)
	q.mu.Unlock()
	return c
}

// noteRound says that the challenge was sent a round of the squad with the
// plan: when no operator of it runs any more, the round is over.
func (q *Commander) noteRound(challengeID string) {
	var snap board.ProgressSnapshot
	if q.board != nil {
		snap = q.board.ProgressSnapshot(context.Background(), challengeID)
	}
	q.mu.Lock()
	if !q.roundOpen[challengeID] {
		q.roundStartFlags[challengeID] = snap.Flags
	}
	if _, seen := q.lastProgress[challengeID]; !seen && q.board != nil {
		q.lastProgress[challengeID] = snap
	}
	q.roundOpen[challengeID] = true
	q.mu.Unlock()
}

// lowerDifficultyWhenSolvedFast lowers the difficulty of a challenge the
// commander sees solved when the solve took little active time: the challenge was
// easier than its grade said. The board keeps that it was done, so that the
// ticks that follow — which see the same solved challenge — leave it.
func (q *Commander) lowerDifficultyWhenSolvedFast(ctx context.Context, c board.Challenge) {
	if time.Duration(c.ActiveElapsedSec)*time.Second > fastSolve {
		return
	}
	lowered, err := q.board.DifficultyLowered(ctx, c.ID)
	if err != nil || lowered {
		if err != nil {
			log.Printf("[commander] %s: could not read whether its difficulty was lowered: %v", c.ID, err)
		}
		return
	}
	next := nextDifficulty(c.Difficulty, false)
	if next == c.Difficulty {
		return
	}
	if err := q.board.SetClassification(ctx, c.ID, c.Track, next); err != nil {
		log.Printf("[commander] %s could not have its difficulty set to %s: %v", c.ID, next, err)
		return
	}
	if err := q.board.NoteDifficultyLowered(ctx, c.ID); err != nil {
		log.Printf("[commander] %s was lowered to %s but the board could not keep it: %v", c.ID, next, err)
	}
	log.Printf("[commander] %s solved in %s: difficulty %s -> %s", c.ID, time.Duration(c.ActiveElapsedSec)*time.Second, c.Difficulty, next)
}

// operatorsFor is how many operators a plan may name for a challenge. With the
// difficulty correction on, an easy challenge gets one operator fewer and a hard
// one one more than the limit says; never none, and never more than the most
// a plan may hold.
func (q *Commander) operatorsFor(c board.Challenge) int {
	limit := q.cfg.MaxOperatorsPerChallenge
	if limit <= 0 {
		limit = 3
	}
	if !q.adaptiveDifficulty {
		return limit
	}
	switch c.Difficulty {
	case board.DiffEasy:
		limit--
	case board.DiffHard:
		limit++
	}
	if limit < 1 {
		limit = 1
	}
	if limit > PlanMaxOperators {
		limit = PlanMaxOperators
	}
	return limit
}
