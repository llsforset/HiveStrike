package app

import (
	"context"
	"time"

	"github.com/llsforset/HiveStrike/internal/board"
	"github.com/llsforset/HiveStrike/internal/config"
)

// hintLateShare is how much of a task must have run before a hint is a last
// resort. Two thirds leaves the bees the first part of the task on their own.
const hintLateShare = 2.0 / 3.0

// hintNeed is what the last-resort rule knows about one challenge and the
// task, at the moment a hint would be read for it.
type hintNeed struct {
	// elapsed is how long the task has run, counted from the start of the
	// engine, and deadline how long the task lasts.
	elapsed, deadline time.Duration
	// flagsTaken is how many flags of this challenge were accepted.
	flagsTaken int
	// solved is how many challenges of the task are complete.
	solved int
	// taken says a hint of this challenge was read already, and complete
	// that the challenge is done: the range says it is, or the board holds
	// it as solved.
	taken    bool
	complete bool
}

// lastResort says whether a hint may be read now, as a last resort:
//
//   - late in the task, past hintLateShare of it. A task with no deadline
//     never reaches a last resort: there is always more time to try.
//   - for a challenge with no flag at all. One that has a flag was solved
//     partly by the bees, and they go on.
//   - once per challenge, and never for one that is done, by the range's
//     word or by the board's: it has nothing left that a hint helps with.
//   - when something else of the task was solved, which says that the bees
//     can solve this task and the challenge is what they cannot. When
//     nothing was solved, a hint is unlikely to be what was missing.
func lastResort(n hintNeed) bool {
	if n.deadline <= 0 || n.taken || n.complete || n.flagsTaken > 0 || n.solved == 0 {
		return false
	}
	return float64(n.elapsed) >= float64(n.deadline)*hintLateShare
}

// hintGate is the question the queen asks before a hint is read. It is the
// TSecBench setting that decides: with hints switched off it never says yes,
// and with last_resort it says what lastResort says for what the board holds
// at the moment of the question.
func (a *App) hintGate(cfg *config.Config) func(challengeID string) bool {
	// An empty setting is the default, last_resort: a configuration built
	// by hand did not go through the loader that fills the default in.
	if h := cfg.TSecBench.Hints; h != config.HintsLastResort && h != "" {
		return func(string) bool { return false }
	}
	return func(id string) bool { return lastResort(a.hintNeedOf(id)) }
}

// hintNeedOf is what the gate reads from the board for one challenge, at the
// moment it is asked. A challenge the board does not hold holds no flag and
// no hint; whether it is late in the task is the clock's answer.
func (a *App) hintNeedOf(id string) hintNeed {
	n := hintNeed{elapsed: time.Since(a.start), deadline: a.cfg.TaskDeadline}
	if ch, err := a.board.GetChallenge(context.Background(), id); err == nil {
		n.taken = ch.HintUnlocked
		n.complete = ch.Status == board.StatusSolved
	}
	n.flagsTaken, _ = a.board.AcceptedFlagCount(context.Background(), id)
	if a.coord != nil {
		if ci, listed := a.coord.Progress(id); listed && ci.Completed {
			n.complete = true
		}
	}
	chals, _ := a.board.ListChallenges(context.Background())
	for _, c := range chals {
		if c.Status == board.StatusSolved {
			n.solved++
		}
	}
	return n
}
