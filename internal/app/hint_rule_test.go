package app

import (
	"testing"
	"time"
)

// A hint on the TSecBench platform costs score, by a share the platform
// does not name until the hint is read. So the engine never weighs a hint
// against a challenge, and never reads one to find out what it costs: a
// hint is a last resort. The rule itself is one function over what the
// engine knows about a challenge and the task.

// Every reason there is not to read a hint, and the one case where there
// is: late in a task in which something was solved, for a challenge on
// which nothing was taken.
func TestAHintIsALastResort(t *testing.T) {
	late := hintNeed{elapsed: 4 * time.Hour, deadline: 6 * time.Hour, solved: 2}
	cases := []struct {
		name string
		need hintNeed
		want bool
	}{
		{"late in the task, nothing taken on this challenge", late, true},
		{"early in the task", hintNeed{elapsed: time.Hour, deadline: 6 * time.Hour, solved: 2}, false},
		{"just before the line", hintNeed{elapsed: 4*time.Hour - time.Minute, deadline: 6 * time.Hour, solved: 2}, false},
		{"this challenge has a flag already", hintNeed{elapsed: 4 * time.Hour, deadline: 6 * time.Hour, flagsTaken: 1, solved: 2}, false},
		{"a hint was read for it already", hintNeed{elapsed: 4 * time.Hour, deadline: 6 * time.Hour, solved: 2, taken: true}, false},
		{"the range says the challenge is complete", hintNeed{elapsed: 4 * time.Hour, deadline: 6 * time.Hour, solved: 2, complete: true}, false},
		{"nothing of the task was solved", hintNeed{elapsed: 4 * time.Hour, deadline: 6 * time.Hour}, false},
		{"a task with no deadline", hintNeed{elapsed: 4 * time.Hour, solved: 2}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := lastResort(tc.need); got != tc.want {
				t.Fatalf("lastResort(%+v) = %v, want %v", tc.need, got, tc.want)
			}
		})
	}
}

// How late is late is not a number of minutes but a share of the task: a
// task of ninety minutes and a task of twelve hours both reach their last
// resort.
func TestLateIsAShareOfTheTask(t *testing.T) {
	for _, deadline := range []time.Duration{90 * time.Minute, 6 * time.Hour, 12 * time.Hour} {
		early := hintNeed{elapsed: deadline / 2, deadline: deadline, solved: 1}
		late := hintNeed{elapsed: deadline * 3 / 4, deadline: deadline, solved: 1}
		if lastResort(early) || !lastResort(late) {
			t.Fatalf("for a task of %s: half-way is too early (%v) and three quarters is late enough (%v)",
				deadline, lastResort(early), lastResort(late))
		}
	}
}
