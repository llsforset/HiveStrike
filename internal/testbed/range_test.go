// The built-in testbed as a range: the same calls as every other range, with
// targets that run from the moment the testbed starts.
package testbed

import (
	"context"
	"testing"

	"github.com/llsforset/HiveStrike/internal/arena"
)

// The built-in testbed is the second range the engine already had. It must
// answer the same calls, with no start and no stop of its own: its targets
// run from the moment the testbed starts.
func TestTheTestbedIsARange(t *testing.T) {
	tb := New(func(string, ...any) {})
	if err := tb.Start(context.Background()); err != nil {
		t.Fatalf("start the testbed: %v", err)
	}
	t.Cleanup(tb.Close)
	var r arena.Range = tb
	// The testbed has hints and no operator messages: its
	// PollOperatorMessages always answers none.
	caps := r.Capabilities()
	if caps.HasLifecycle || caps.MultiFlag || !caps.HasHints || caps.HasMessages {
		t.Fatalf("testbed capabilities: %+v", caps)
	}
	info, err := r.List(context.Background())
	if err != nil || len(info) != len(tb.Challenges()) {
		t.Fatalf("List: %d challenges, err %v", len(info), err)
	}
	first := info[0]
	if first.FlagCount != 1 || first.State != arena.ChRunning || len(first.Endpoints) == 0 || first.Completed {
		t.Fatalf("a testbed challenge: %+v", first)
	}
	v, err := r.Submit(context.Background(), first.ID, "flag{made_up}")
	if err != nil || v.Code != arena.VerdictRefused {
		t.Fatalf("a made-up flag must be refused: %+v %v", v, err)
	}
	target, _ := tb.Target(first.ID)
	v, err = r.Submit(context.Background(), first.ID, target.Flag)
	if err != nil || v.Code != arena.VerdictAccepted || first.Completed {
		t.Fatalf("the testbed's flag must be accepted: %+v %v", v, err)
	}
	if _, err := r.StartChallenge(context.Background(), first.ID); err != nil {
		t.Fatalf("start on the testbed: %v", err)
	}
	if err := r.StopChallenge(context.Background(), first.ID); err != nil {
		t.Fatalf("stop on the testbed: %v", err)
	}
}
