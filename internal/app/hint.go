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

// SmartHintNeed captures the four-gate per-challenge stagnation state for
// config.HintsSmart ("smart"):
//  1. Pass-1 Zero-Hint Sweep: HasUntouchedPending must be false (all challenges
//     have been tried for free at least once before spending hint deductions).
//  2. Difficulty & Multi-Flag Free Grind Floor: >=24m active elapsed on Easy/Medium
//     single-flag challenges; >=40m active elapsed on Hard / Multi-Flag / RE /
//     Source / Intranet challenges (scaled down proportionally when ChallengeBudget < 20m).
//  3. Progress Veto: if any substantive breakthrough fact (cred/vuln/foothold/pivot/loot/flag)
//     was discovered recently (within 15m, or during the latest specialist wave),
//     veto opening the hint so slow-but-progressing Hard solves finish at 100% points.
//  4. Two-Stagnant-Wave Gate: at least 2 non-scout specialist waves must have
//     completed since the last substantive breakthrough without advancing.
type SmartHintNeed struct {
	Taken                   bool
	Complete                bool
	HasUntouchedPending     bool
	IsHardOrMultiFlag       bool
	ChallengeBudget         time.Duration
	ActiveElapsed           time.Duration
	HasBreakthrough         bool
	SinceLastBreakthrough   time.Duration
	LastWaveHadBreakthrough bool
	StagnantSpecialistWaves int
}

// SmartHintFloor returns the minimum free active-elapsed grind duration before
// a hint can be considered under HintsSmart. Preserves the full 24m/40m free
// grind bar for standard 4-tier budgets (Round 1 = 15m, Round 2 = 30m -> 45m),
// scaling down proportionally only for tiny <12m benchmark/test budgets.
func SmartHintFloor(baseBudget time.Duration, isHardOrMultiFlag bool) time.Duration {
	if baseBudget <= 0 {
		baseBudget = 24 * time.Minute
	}
	if baseBudget < 12*time.Minute {
		if isHardOrMultiFlag {
			return baseBudget * 5 / 3
		}
		return baseBudget
	}
	if isHardOrMultiFlag {
		hardFloor := baseBudget * 5 / 3
		if hardFloor < 40*time.Minute {
			hardFloor = 40 * time.Minute
		}
		return hardFloor
	}
	if baseBudget < 24*time.Minute {
		return 24 * time.Minute
	}
	return baseBudget
}

// SmartHintVetoWindow returns how recently a substantive breakthrough fact must
// have landed to veto unlocking a paid platform hint.
func SmartHintVetoWindow(baseBudget time.Duration) time.Duration {
	if baseBudget <= 0 || baseBudget >= 12*time.Minute {
		return 15 * time.Minute
	}
	w := baseBudget * 5 / 8
	if w < time.Minute {
		w = time.Minute
	}
	return w
}

// SmartHintDecision evaluates all four gates of HintsSmart and returns a
// concise diagnostic reason code when held so runs remain observable.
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
	floor := SmartHintFloor(n.ChallengeBudget, n.IsHardOrMultiFlag)
	if n.ActiveElapsed < floor {
		return false, "below_free_grind_floor"
	}
	if n.LastWaveHadBreakthrough {
		return false, "last_wave_had_breakthrough"
	}
	if n.StagnantSpecialistWaves < 2 {
		return false, "waiting_stagnant_waves"
	}
	if n.HasBreakthrough && n.SinceLastBreakthrough < SmartHintVetoWindow(n.ChallengeBudget) {
		return false, "recent_breakthrough_veto"
	}
	return true, "ready"
}

// SmartHintReady evaluates all four gates of the HintsSmart policy.
func SmartHintReady(n SmartHintNeed) bool {
	ok, _ := SmartHintDecision(n)
	return ok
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
			if !ok && !n.Taken && !n.Complete && n.ActiveElapsed >= 20*time.Minute && a.logf != nil {
				now := time.Now()
				mu.Lock()
				prev := lastLog[id]
				shouldLog := prev.reason != reason || now.Sub(prev.at) >= 2*time.Minute
				if shouldLog {
					lastLog[id] = logState{reason: reason, at: now}
				}
				mu.Unlock()
				if shouldLog {
					floor := SmartHintFloor(n.ChallengeBudget, n.IsHardOrMultiFlag)
					a.logf("[hint] %s held: %s (elapsed=%s floor=%s stagnant_waves=%d last_wave_break=%v since_break=%s)",
						id, reason, n.ActiveElapsed.Round(time.Second), floor, n.StagnantSpecialistWaves,
						n.LastWaveHadBreakthrough, n.SinceLastBreakthrough.Round(time.Second))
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
	now := time.Now()
	n := SmartHintNeed{ChallengeBudget: a.cfg.ChallengeBudget}
	if a.commander != nil {
		n.HasUntouchedPending = a.commander.HasUntouchedPending()
	}
	flagTotal := 1
	if a.coord != nil {
		if ci, listed := a.coord.Progress(id); listed {
			if ci.Completed {
				n.Complete = true
			}
			if ci.FlagCount > flagTotal {
				flagTotal = ci.FlagCount
			}
		}
	}
	if ch, err := a.board.GetChallenge(ctx, id); err == nil && ch != nil {
		n.Taken = ch.HintUnlocked
		if ch.Status == board.StatusSolved {
			n.Complete = true
		}
		n.ActiveElapsed = time.Duration(ch.ActiveElapsedSec) * time.Second
		n.IsHardOrMultiFlag = ch.Difficulty == board.DiffHard ||
			flagTotal > 1 ||
			ch.Track == board.TrackBinary ||
			ch.Track == board.TrackSource ||
			ch.Track == board.TrackIntranet ||
			ch.Track == board.TrackFullChain
	}

	lastBreakAt := a.board.LatestSubstantiveAt(ctx, id)
	if !lastBreakAt.IsZero() {
		n.HasBreakthrough = true
		if now.After(lastBreakAt) {
			n.SinceLastBreakthrough = now.Sub(lastBreakAt)
		}
	}

	if runs, err := a.board.OperatorRunsOf(ctx, id); err == nil {
		var latestEnded board.OperatorRun
		hasEnded := false
		for _, r := range runs {
			if r.Role == "scout" || r.Outcome == "" || r.Outcome == "cancelled" || r.EndedAt <= 0 {
				continue
			}
			if !hasEnded || r.EndedAt >= latestEnded.EndedAt {
				latestEnded = r
				hasEnded = true
			}
			if lastBreakAt.IsZero() || r.StartedAt >= lastBreakAt.Unix() {
				n.StagnantSpecialistWaves++
			}
		}
		if hasEnded && !lastBreakAt.IsZero() && lastBreakAt.Unix() >= latestEnded.StartedAt {
			n.LastWaveHadBreakthrough = true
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
