package app

import (
	"context"
	"fmt"

	"github.com/llsforset/HiveStrike/internal/arena"
	"github.com/llsforset/HiveStrike/internal/arena/tsecbench"
	"github.com/llsforset/HiveStrike/internal/config"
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
		return c, c
	}
	if cfg.ArenaBaseURL == "" {
		// No address was named: there is no platform to talk to, and the
		// engine runs without one, as a local rehearsal does.
		return nil, nil
	}
	c := arena.NewHTTPClient(cfg.ArenaBaseURL, cfg.ArenaToken)
	return c, c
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
}

// String is the one line -check prints.
func (s *RangeStatus) String() string {
	return fmt.Sprintf("range answers: %d challenges, %d complete, %d of %d flags taken | targets running %d of %d slots",
		s.Challenges, s.Completed, s.FlagsTaken, s.Flags, s.Started, s.Slots)
}

// CheckRange reads the range's list once. Nothing is started and nothing is
// written: it is a look, taken before a run is left alone on a range, at
// what the range would offer it. A range without a lifecycle, or none at
// all, has nothing to read here: its list is read by the first sync.
//
// The errors are the range's own: ErrNoTask when the token is not known,
// ErrTaskOver when the task ended, and a transport error when nothing
// answered. The command ends with 2 on each of them, so the watchdog does
// not restart what the same token would fail the same way.
func (a *App) CheckRange(ctx context.Context) (*RangeStatus, error) {
	if a.rng == nil || !a.rng.Capabilities().HasLifecycle {
		return nil, nil
	}
	chals, err := a.rng.List(ctx)
	if err != nil {
		return nil, err
	}
	st := &RangeStatus{Slots: a.rng.Capabilities().MaxStarted}
	for _, ci := range chals {
		st.Challenges++
		if ci.Completed {
			st.Completed++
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
