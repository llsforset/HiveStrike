package app

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/llsforset/blacklance/internal/arena"
	"github.com/llsforset/blacklance/internal/arena/tsecbench"
	"github.com/llsforset/blacklance/internal/board"
	"github.com/llsforset/blacklance/internal/config"
	"github.com/llsforset/blacklance/internal/manual"
)

// rangeFor builds the range the configuration names, and the platform the
// ledger submits flags to. They are one object for every range the engine
// knows: a range is asked for its list and its lifecycle, and the same
// object takes the submissions. It is the only place that decides which
// range an engine talks to.
//
// A range that was not chosen is the competition platform, as it was before
// the setting existed. Both are nil when the configuration names no address
// at all: the engine then runs without a platform, as a local rehearsal
// does.
func rangeFor(cfg *config.Config) (arena.Range, arena.Client) {
	switch cfg.Target {
	case config.TargetTSecBench:
		c := tsecbench.New(cfg.BenchmarkBaseURL, cfg.BenchmarkToken)
		// With challenges selected, the engine sees the range through them
		// and nothing of any other reaches the platform.
		return buildThePlatformOf(arena.Only(c, cfg.EffectiveAllowlist()))
	}
	if cfg.ArenaBaseURL == "" {
		// No address was named: there is no platform to talk to, and the
		// engine runs without one, as a local rehearsal does.
		return nil, nil
	}
	c := arena.NewHTTPClient(cfg.ArenaBaseURL, cfg.ArenaToken)
	return c, c
}

// buildThePlatformOf answers a range and the platform the ledger submits
// through. A range that is a platform is both; one that is not has no
// platform, and the ledger submits nothing.
func buildThePlatformOf(rng arena.Range) (arena.Range, arena.Client) {
	client, _ := rng.(arena.Client)
	return rng, client
}

// ErrNotManual is what manualRange answers for a configuration that does not
// name the manual range.
var ErrNotManual = errors.New("this is not the manual range")

// manualRange builds the manual range: the penetration test of the scope
// file. It is built in Wire and not by rangeFor because whether a goal was
// reached is read from the board, which has to be open by then. No platform
// takes its flags: there are none.
func manualRange(cfg *config.Config, b *board.Board) (arena.Range, error) {
	if cfg.Target != config.TargetManual {
		return nil, ErrNotManual
	}
	if strings.TrimSpace(cfg.Manual.ScopeFile) == "" && cfg.Manual.Dynamic {
		return manual.NewEmpty("Interactive Tasks", goalReader(b, cfg.Features.Verification)), nil
	}
	scope, err := manual.Load(cfg.Manual.ScopeFile)
	if err != nil {
		return nil, err
	}
	return manual.New(scope, goalReader(b, cfg.Features.Verification)), nil
}

// goalReader answers whether a goal of a target was reached, by what the
// board holds.
//
// With verification on, a goal counts as reached when a operator wrote that it
// was and another operator checked it: that is what the engine asks of every
// conclusion, and a report should claim nothing less. A goal nobody checked
// yet stays open until a operator checks it.
//
// A check counts as one whatever it found: the board knows that a
// verification rests on a goal and by whom, and not whether it said the goal
// holds. So a goal a checker found not to be reached counts as reached all
// the same. That is a limit of what a verification says today, the same for
// every conclusion of the board, and not of the goals alone.
//
// With verification off no operator is ever sent to check a conclusion, so a
// waiting goal would wait for ever: a fact that says it was reached, with
// its evidence, is then all there is, and it counts.
func goalReader(b *board.Board, verifiedOnly bool) manual.Reached {
	return func(target, goal string) (bool, error) {
		facts, err := b.ListFacts(context.Background(), target, 200)
		if err != nil {
			return false, err
		}
		for _, f := range facts {
			if f.Kind == "goal_met" && strings.Contains(f.Title, goal) {
				return !verifiedOnly || f.VerificationStatus == "verified", nil
			}
		}
		return false, nil
	}
}

// RangeStatus is what one read of a range's list says. It is what -check
// prints before a run is left alone on a range.
type RangeStatus struct {
	// Challenges is how many the range lists.
	Challenges int
	// Completed is how many of them the range says are complete.
	Completed int
	// Flags is how many flags the range counts, and FlagsTaken how many of
	// them were taken, by this run or by an earlier one.
	Flags      int
	FlagsTaken int
	// Started is how many targets the range runs right now, and Slots how
	// many it allows at once.
	Started int
	Slots   int
	// Running is what the range says about the targets it runs, by challenge.
	Running []string
	// Goals says the range counts a target by its goals and takes no flag,
	// as in a penetration test. Challenges is then how many targets it lists
	// and Completed how many of them have every goal reached and checked,
	// and nothing is counted as a flag.
	Goals bool
	// Targets names each target of a range that counts goals, as its list
	// reads: the id, and whether every goal of it is reached and checked.
	Targets []string
}

// String is the one line -check prints.
func (s *RangeStatus) String() string {
	if s.Goals {
		return fmt.Sprintf("range answers: %d targets, %d with every goal reached and checked | nothing is started%s",
			s.Challenges, s.Completed, s.targetLines())
	}
	return fmt.Sprintf("range answers: %d challenges, %d complete, %d of %d flags taken | targets running %d of %d slots",
		s.Challenges, s.Completed, s.FlagsTaken, s.Flags, s.Started, s.Slots)
}

// targetLines is what the one line says of each target, after a new line
// each, when the range counts goals; nothing on a range that counts flags.
func (s *RangeStatus) targetLines() string {
	if len(s.Targets) == 0 {
		return ""
	}
	return "\n  " + strings.Join(s.Targets, "\n  ")
}

// CheckRange reads the range's list once. Nothing is started and nothing is
// written: it is a look, taken before a run is left alone on a range, at
// what the range would offer it. A range with a lifecycle, or one whose list
// says how far each target is, is asked for its list; a range without either,
// or none at all, has nothing to read here, and its list is read by the first
// sync.
//
// The errors are the range's own: ErrNoTask when the token is not known,
// ErrTaskOver when the task ended, and a transport error when nothing
// answered. The command ends with 2 on each of them, so the watchdog does
// not restart what the same token would fail the same way.
func (a *App) CheckRange(ctx context.Context) (*RangeStatus, error) {
	if a.rng == nil {
		return nil, nil
	}
	caps := a.rng.Capabilities()
	if !caps.HasLifecycle && !caps.TracksProgress {
		return nil, nil
	}
	chals, err := a.rng.List(ctx)
	if err != nil {
		return nil, err
	}
	st := &RangeStatus{Slots: caps.MaxStarted, Goals: caps.NoFlags}
	for _, ci := range chals {
		st.Challenges++
		if ci.Completed {
			st.Completed++
		}
		if st.Goals {
			// The count of a range that takes flags would read here as the
			// goals of a target; nothing is counted as a flag.
			word := "goals not all reached and checked"
			if ci.Completed {
				word = "every goal reached and checked"
			}
			st.Targets = append(st.Targets, fmt.Sprintf("%s: %s", ci.ID, word))
			continue
		}
		st.Flags += ci.FlagCount
		st.FlagsTaken += ci.FlagsAccepted
		switch ci.State {
		case arena.ChRunning, arena.ChPending, arena.ChStopping:
			st.Started++
			st.Running = append(st.Running, ci.ID)
		}
	}
	return st, nil
}
