package app

import (
	"testing"
	"time"
)

// A scoring task ends at its deadline, whichever of its calls is made after
// it. A run must not outlast the task it scores on: the last part of such a
// run would spend operators and tokens on a task that no longer takes answers.
// The engine counts from its own start, since the document says nothing
// about when the platform created the task, and stops a little before the
// deadline, to close the targets it still holds and send what was found.

func TestARunDoesNotOutlastTheTaskItScoresOn(t *testing.T) {
	hour := time.Hour
	cases := []struct {
		name          string
		configured    time.Duration // daily_run_duration, or -duration
		deadline      time.Duration // task_deadline; zero: the range sets none
		want          time.Duration
		wantUnbounded bool
	}{
		{"longer than the task", 8 * hour, 6 * hour, 6*hour - deadlineMargin, false},
		{"shorter than the task", 2 * hour, 6 * hour, 2 * hour, false},
		{"no run duration, a task", 0, 6 * hour, 6*hour - deadlineMargin, false},
		{"no run duration, no task", 0, 0, 0, true},
		{"run duration, no task", 2 * hour, 0, 2 * hour, false},
		{"a task shorter than the margin", 8 * hour, time.Minute, time.Minute, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, unbounded := runDuration(tc.configured, tc.deadline)
			if got != tc.want || unbounded != tc.wantUnbounded {
				t.Fatalf("runDuration(%s, %s) = %s unbounded=%v, want %s unbounded=%v",
					tc.configured, tc.deadline, got, unbounded, tc.want, tc.wantUnbounded)
			}
		})
	}
}

// The margin is what a run has left to close its targets and send its last
// flags after it stops. It is not nothing, and it is not a part of the task.
func TestTheDeadlineMarginIsSmallButNotEmpty(t *testing.T) {
	if deadlineMargin < 30*time.Second || deadlineMargin > 5*time.Minute {
		t.Fatalf("the margin must leave time to shut down and be a small part of a task, got %s", deadlineMargin)
	}
}
