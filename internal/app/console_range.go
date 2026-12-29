package app

import (
	"context"
	"time"

	"github.com/llsforset/blacklance/internal/arena"
	"github.com/llsforset/blacklance/internal/board"
	"github.com/llsforset/blacklance/internal/config"
	"github.com/llsforset/blacklance/internal/console"
	"github.com/llsforset/blacklance/internal/manual"
)

// What the management page reads of the range the engine fights on. All of it
// comes from what the engine holds already — the coordinator's last list, the
// board and the clock — so a page that polls never asks the range for anything.

// rangeName is the range an engine really fights on, in the configuration's
// words. A rehearsal on the built-in targets names them whatever the YAML says:
// a range put in front of them by a test is not the configuration's range.
func (a *App) rangeName() string {
	if a.rng == nil {
		return ""
	}
	if a.rng == a.testbed {
		return config.TargetLocal
	}
	if a.cfg.Target == "" {
		// A range chosen by its address alone: the competition platform.
		return config.TargetAliCTF
	}
	return a.cfg.Target
}

// rangeView is what the page shows about the range. An engine without a range
// answers an empty view, and its page shows no range.
func (a *App) rangeView(ctx context.Context) console.RangeView {
	if a.rng == nil {
		return console.RangeView{}
	}
	caps := a.rng.Capabilities()
	// An empty hints setting is the default, last_resort, as the gate reads
	// it: the page shows what is in force, not what the YAML left out.
	hints := a.cfg.TSecBench.Hints
	if hints == "" {
		hints = config.HintsLastResort
	}
	v := console.RangeView{
		Name: a.rangeName(), Lifecycle: caps.HasLifecycle, Slots: caps.MaxStarted,
		Hints: hints, CapturePath: a.Runner().CapturePath(),
	}
	if p, ok := a.rng.(arena.Penalises); ok {
		v.Penalises = p.WrongSubmissionsCost()
	}
	if a.coord != nil {
		listed := a.coord.Listed()
		started, waiting := a.Targets()
		for id, ci := range listed {
			v.Challenges++
			if ci.Completed {
				v.Completed++
			}
			// The same count the commander closes a challenge by, and the one the
			// page shows beside each challenge.
			taken, total, _, _ := a.flagProgress(id)
			if caps.NoFlags {
				// A penetration test counts its goals where a range counts
				// its flags: the view says nothing of flags at all.
				total, taken = 0, 0
			}
			v.Flags += total
			v.FlagsTaken += taken
		}
		if caps.NoFlags {
			v.Goals = true
			if mr, ok := a.rng.(interface{ Scope() *manual.Scope }); ok {
				v.Forbidden = append([]string(nil), mr.Scope().Forbidden...)
			}
		}
		for _, id := range started {
			v.Started++
			v.Targets = append(v.Targets, rangeTarget(id, listed, a.targetStateOf(id), a.board))
		}
		for _, id := range waiting {
			v.Waiting++
			v.Targets = append(v.Targets, rangeTarget(id, listed, a.targetStateOf(id), a.board))
		}
		v.Over = a.coord.Over()
	}
	if caps.Timed {
		v.Deadline = int64(a.cfg.TaskDeadline / time.Second)
		v.EndsAt = a.start.Add(a.cfg.TaskDeadline).Unix()
		v.SecondsLeft = max(0, v.EndsAt-time.Now().Unix())
	}
	return v
}

// rangeTarget is one target of the range as the page shows it, in the state the
// engine holds it. The addresses are the board's for a started target, and
// none for one that waits.
func rangeTarget(id string, listed map[string]arena.ChallengeInfo, state string, b *board.Board) console.RangeTarget {
	t := console.RangeTarget{ID: id, State: state}
	if ci, ok := listed[id]; ok {
		t.Title = ci.Title
		if state == "available" {
			// The addresses are the board's: a start that came after the last
			// list put them there, and the list has none of them yet.
			if ch, err := b.GetChallenge(context.Background(), id); err == nil && len(ch.TargetEndpoints) > 0 {
				t.Addresses = append([]string{}, ch.TargetEndpoints...)
			} else {
				t.Addresses = append([]string{}, ci.Endpoints...)
			}
		}
	}
	return t
}

var _ console.RangeReader = consoleState{}

// Range is what the page reads of the range.
func (s consoleState) Range(ctx context.Context) console.RangeView {
	return s.app.rangeView(ctx)
}

// FlagProgress is what the engine holds about the flags of one challenge. It
// is the count the commander closes a challenge by, so the page shows what will
// happen and not a second count of its own.
//
// A range that takes no flag counts goals where another counts flags, for
// its own word on whether a target is complete. The page is told of no
// flags there: it shows the challenge as solved or not, and the range card
// says that the range counts goals.
func (s consoleState) FlagProgress(ctx context.Context, id string) (taken, total int, listed bool) {
	if s.app.rng != nil && s.app.rng.Capabilities().NoFlags {
		return 0, 0, false
	}
	taken, total, listed, _ = s.app.flagProgress(id)
	return taken, total, listed
}

// TargetState is what the page reads of a challenge's target.
func (s consoleState) TargetState(_ context.Context, id string) string {
	return s.app.targetStateOf(id)
}

// targetStateOf is the page's word for what the range and the engine hold
// about a challenge's target. Nothing is asked of the range.
func (a *App) targetStateOf(id string) string {
	if a.coord == nil {
		return ""
	}
	started, waiting := a.Targets()
	for _, w := range waiting {
		if w == id {
			return "waiting"
		}
	}
	for _, s := range started {
		if s == id {
			if ci, ok := a.coord.Progress(id); ok && ci.State == arena.ChPending {
				return "pending"
			}
			return "available"
		}
	}
	if ci, ok := a.coord.Progress(id); ok {
		switch ci.State {
		case arena.ChRunning:
			return "available"
		case arena.ChPending:
			return "pending"
		case arena.ChStopping:
			return "stop_pending"
		}
		return "stopped"
	}
	return ""
}
