package console

import (
	"context"
	"net/http"
	"sort"
)

// The page's view of the range the engine fights on: how far the task is, and
// which targets are started and waiting. Everything here is read from what the
// engine already holds — the last list the range answered, the board and the
// clock. A page that polls never asks the range for anything.

// RangeTarget is one target of the range as the page shows it.
type RangeTarget struct {
	// ID is the challenge the target belongs to.
	ID string `json:"id"`
	// Title is the challenge's title, as the board holds it.
	Title string `json:"title"`
	// State is what the range says about the target: available, pending,
	// stop_pending or waiting (asked for a target and waiting for a slot).
	State string `json:"state"`
	// Addresses is where the target is, while it runs.
	Addresses []string `json:"addresses"`
}

// RangeView is what the page shows about the range and the task on it.
type RangeView struct {
	// Name is the range the engine fights on, in the configuration's words:
	// tsecbench, alictf, manual or local. Empty when there is none.
	Name string `json:"name"`
	// Lifecycle says whether the engine starts and stops the targets itself.
	Lifecycle bool `json:"lifecycle"`
	// Challenges is how many the range lists, and Completed how many of them
	// are complete by the range's word.
	Challenges int `json:"challenges"`
	Completed  int `json:"completed"`
	// Flags is how many flags the range counts, and FlagsTaken how many were
	// accepted, by this run or an earlier one.
	Flags      int `json:"flags"`
	FlagsTaken int `json:"flags_taken"`
	// Slots is how many targets may run at once; Started is how many do, and
	// Waiting how many challenges asked for a target and have none.
	Slots   int `json:"slots"`
	Started int `json:"started"`
	Waiting int `json:"waiting"`
	// Targets is every target that is started or waiting. It is there, empty
	// or not: a page reads targets.length.
	Targets []RangeTarget `json:"targets"`
	// Deadline is how long the scoring task lasts, in seconds; zero when the
	// range sets no deadline. EndsAt is when it ends, by the engine's clock,
	// and SecondsLeft how long that is from now. Over says the range said the
	// task has ended.
	Deadline    int64 `json:"deadline_sec"`
	EndsAt      int64 `json:"ends_at,omitempty"`
	SecondsLeft int64 `json:"seconds_left,omitempty"`
	Over        bool  `json:"over"`
	// Hints is the engine's setting for hints on this range, in the
	// configuration's words (never, last_resort), and CapturePath whether a
	// flag seen in tool output is submitted at once.
	Hints       string `json:"hints"`
	CapturePath bool   `json:"capture_path"`
	// Penalises says a wrong or repeated flag lowers the score here.
	Penalises bool `json:"penalises"`
	// Goals says the range has no flag and counts a target by its goals, as
	// in a penetration test. Challenges is then how many targets it lists
	// and Completed how many of them have every goal reached and checked;
	// Flags and FlagsTaken are then 0, whatever the count stands for inside
	// the engine. The chips about submissions, score and hints are not for
	// such a range.
	Goals bool `json:"goals"`
	// Forbidden is what the operator forbade on this test, as written in the
	// scope file. A operator that uses one is ended.
	Forbidden []string `json:"forbidden"`
}

// RangeReader is what an engine on a range that starts its targets offers the
// page besides EngineState. It is optional: a console over a board alone has
// none, and its page shows no range.
type RangeReader interface {
	// Range is the page's view of the range. It must ask the range for
	// nothing: a page polls.
	Range(ctx context.Context) RangeView
	// FlagProgress is how many flags of a challenge were taken and how many
	// it has, and whether the range lists it at all. A challenge the range
	// does not list, and an engine with no range, answers 0, 0, false: the
	// page then shows the challenge as solved or not, and no count.
	FlagProgress(ctx context.Context, challengeID string) (taken, total int, listed bool)
	// TargetState is the page's word for what is held about the target of a
	// challenge: available, pending, stop_pending, waiting or stopped. Empty
	// when the range starts no targets.
	TargetState(ctx context.Context, challengeID string) string
}

// apiRange is GET /api/range: what the engine holds about its range.
func (c *Console) apiRange(w http.ResponseWriter, r *http.Request) {
	if c.ranges == nil {
		writeJSON(w, RangeView{Targets: []RangeTarget{}})
		return
	}
	v := c.ranges.Range(r.Context())
	if v.Targets == nil {
		v.Targets = []RangeTarget{}
	}
	for i := range v.Targets {
		if v.Targets[i].Addresses == nil {
			v.Targets[i].Addresses = []string{}
		}
	}
	if v.Forbidden == nil {
		v.Forbidden = []string{}
	}
	// Every text of the view goes through the gate like every other text a
	// page reads: a title, a challenge id and an address are text of the
	// range, and a flag can sit in any of them.
	for i := range v.Targets {
		v.Targets[i].Title = c.quiet(v.Targets[i].Title)
		v.Targets[i].ID = c.quiet(v.Targets[i].ID)
		for j := range v.Targets[i].Addresses {
			v.Targets[i].Addresses[j] = c.quiet(v.Targets[i].Addresses[j])
		}
	}
	writeJSON(w, v)
}

// SetRange gives the console the engine's range. Without one the page is told
// there is no range.
func (c *Console) SetRange(r RangeReader) { c.ranges = r }

// rangeChallengeOrder is the order the page lists targets in: the started
// ones first, then the waiting ones, each by challenge id.
func rangeChallengeOrder(targets []RangeTarget) {
	rank := func(t RangeTarget) int {
		if t.State == "waiting" {
			return 1
		}
		return 0
	}
	sort.SliceStable(targets, func(i, j int) bool {
		if rank(targets[i]) != rank(targets[j]) {
			return rank(targets[i]) < rank(targets[j])
		}
		return targets[i].ID < targets[j].ID
	})
}
