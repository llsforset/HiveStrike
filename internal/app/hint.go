package app

import (
	"context"
	"sync"
	"time"

	"github.com/llsforset/blacklance/internal/board"
	"github.com/llsforset/blacklance/internal/config"
)

// hintLateShare is how much of a task must have run before a hint is a last
// resort under the legacy HintsLastResort policy.
const hintLateShare = 2.0 / 3.0

type hintNeed struct {
	elapsed, deadline time.Duration
	flagsTaken        int
	solved            int
	taken             bool
	complete          bool
}

func lastResort(n hintNeed) bool {
	if n.deadline <= 0 || n.taken || n.complete || n.flagsTaken > 0 || n.solved == 0 {
		return false
	}
	return float64(n.elapsed) >= float64(n.deadline)*hintLateShare
}

// SmartHintNeed captures per-challenge stagnation state for config.HintsSmart ("smart"):
//  1. Pass-1 Zero-Hint Sweep: HasUntouchedPending must be false (every challenge
//     gets its free initial attempt before any paid hint is unlocked).
//  2. Cumulative 60-Minute No-Breakthrough Clock: StalledActive accumulates ONLY
//     while this challenge has running operators (automatically paused when
//     parked during multi-challenge rotation) and resets to 0 ONLY on a genuine
//     deduplicated milestone (new distinct accepted flag or first achievement of
//     a new attack stage: AuthAccess / ExecFoothold / FileOrSource / PivotInternal).
//     Routine notes, dead-ends, duplicate flags, and repeated same-stage findings
//     never reset StalledActive. Once StalledActive >= 60m, unlock the hint.
type SmartHintNeed struct {
	Taken               bool
	Complete            bool
	HasUntouchedPending bool
	ChallengeBudget     time.Duration
	ActiveElapsed       time.Duration
	StalledActive       time.Duration
	MilestoneMask       int64
	FlagTotal           int
	FlagsTaken          int
}

// SmartHintStallBudget returns the cumulative active time without a genuine
// deduplicated breakthrough required before unlocking a paid platform hint.
// Standard runs use 60m; tiny (<12m) test budgets scale proportionally.
func SmartHintStallBudget(baseBudget time.Duration) time.Duration {
	if baseBudget <= 0 || baseBudget >= 12*time.Minute {
		return 60 * time.Minute
	}
	w := baseBudget * 3
	if w < 2*time.Minute {
		w = 2 * time.Minute
	}
	return w
}

// SmartHintDecision evaluates the cumulative-stall smart hint policy and
// returns a concise diagnostic reason code so runs remain observable.
func SmartHintDecision(n SmartHintNeed) (bool, string) {
	if n.Taken {
		return false, "already_unlocked"
	}
	if n.Complete {
		return false, "already_complete"
	}
	if n.HasUntouchedPending {
		return false, "pass1_untouched_pending"
	}
	budget := SmartHintStallBudget(n.ChallengeBudget)
	if n.StalledActive < budget {
		return false, "below_stalled_active_budget"
	}
	return true, "ready_stalled_60m"
}

// hintGate builds the Commander hint authorization callback for TSecBench.
func (a *App) hintGate(cfg *config.Config) func(challengeID string) bool {
	switch cfg.TSecBench.Hints {
	case config.HintsNever:
		return func(string) bool { return false }
	case config.HintsSmart:
		type logState struct {
			reason string
			at     time.Time
		}
		var mu sync.Mutex
		lastLog := make(map[string]logState)
		return func(id string) bool {
			n := a.smartHintNeedOf(id)
			ok, reason := SmartHintDecision(n)
			budget := SmartHintStallBudget(n.ChallengeBudget)
			if ok && a.logf != nil {
				a.logf("[hint] %s approved: %s (stalled=%s/%s active=%s flags=%d/%d milestones=0x%x)",
					id, reason, n.StalledActive.Round(time.Second), budget, n.ActiveElapsed.Round(time.Second),
					n.FlagsTaken, max(n.FlagTotal, 1), n.MilestoneMask)
			} else if !ok && !n.Taken && !n.Complete && n.StalledActive >= 15*time.Minute && a.logf != nil {
				now := time.Now()
				mu.Lock()
				prev := lastLog[id]
				shouldLog := prev.reason != reason || now.Sub(prev.at) >= 5*time.Minute
				if shouldLog {
					lastLog[id] = logState{reason: reason, at: now}
				}
				mu.Unlock()
				if shouldLog {
					a.logf("[hint] %s held: %s (stalled=%s/%s active=%s flags=%d/%d milestones=0x%x)",
						id, reason, n.StalledActive.Round(time.Second), budget, n.ActiveElapsed.Round(time.Second),
						n.FlagsTaken, max(n.FlagTotal, 1), n.MilestoneMask)
				}
			}
			return ok
		}
	case "", config.HintsLastResort:
		return func(id string) bool { return lastResort(a.hintNeedOf(id)) }
	default:
		return func(string) bool { return false }
	}
}

func (a *App) smartHintNeedOf(id string) SmartHintNeed {
	ctx := context.Background()
	n := SmartHintNeed{ChallengeBudget: a.cfg.ChallengeBudget}
	if a.commander != nil {
		n.HasUntouchedPending = a.commander.HasUntouchedPending(ctx)
	}
	flagTotal := 1
	platformFlags := 0
	if a.coord != nil {
		if ci, listed := a.coord.Progress(id); listed {
			if ci.Completed {
				n.Complete = true
			}
			if ci.FlagCount > flagTotal {
				flagTotal = ci.FlagCount
			}
			if ci.FlagsAccepted > platformFlags {
				platformFlags = ci.FlagsAccepted
			}
		}
	}
	n.FlagTotal = flagTotal
	if a.board != nil {
		a.board.SyncMilestoneProgress(ctx, id)
		n.FlagsTaken, _ = a.board.AcceptedFlagCount(ctx, id)
		if platformFlags > n.FlagsTaken {
			n.FlagsTaken = platformFlags
		}
		if ch, err := a.board.GetChallenge(ctx, id); err == nil && ch != nil {
			n.Taken = ch.HintUnlocked
			if ch.Status == board.StatusSolved {
				n.Complete = true
			}
			n.ActiveElapsed = time.Duration(ch.ActiveElapsedSec) * time.Second
			n.StalledActive = time.Duration(ch.StalledActiveSec) * time.Second
			n.MilestoneMask = ch.MilestoneMask
		}
	}
	return n
}

func (a *App) hintNeedOf(id string) hintNeed {
	n := hintNeed{elapsed: time.Since(a.start), deadline: a.cfg.TaskDeadline}
	if ch, err := a.board.GetChallenge(context.Background(), id); err == nil && ch != nil {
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
