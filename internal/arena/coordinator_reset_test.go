package arena

import (
	"context"
	"errors"
	"testing"
)

// Operators can leave a target worse than they found it: a shell dropped where a
// page was, a password changed, a table dropped. Every operator after that works
// on what is left. On a range that starts its targets the engine can close
// the target and start it again, a limited number of times per challenge.

// startedAndBroughtUp syncs, starts the challenge and makes the range say it
// runs, so that a reset has something to close.
func (f *coordinatorFixture) startedAndBroughtUp(t *testing.T, id string) {
	t.Helper()
	f.bringUp(t)
	if _, err := f.c.EnsureStarted(context.Background(), id); err != nil {
		t.Fatalf("start %s: %v", id, err)
	}
	if err := f.c.Sync(context.Background()); err != nil {
		t.Fatalf("sync: %v", err)
	}
}

// A reset closes the target and takes its addresses back, and the challenge
// is started again afterwards as a new target: one more start on the range.
func TestAResetClosesTheTargetSoThatItIsStartedAgain(t *testing.T) {
	f := newFixture(t, 1)
	f.r.add("c1")
	f.c.MaxResets = 2
	f.startedAndBroughtUp(t, "c1")
	if _, waiting := f.c.Started(); len(waiting) != 0 {
		t.Fatalf("nothing waits before the reset: %v", waiting)
	}
	reset, err := f.c.Reset(context.Background(), "c1")
	if err != nil || !reset {
		t.Fatalf("a started target is reset: reset=%v err=%v", reset, err)
	}
	started, _ := f.c.Started()
	if len(started) != 0 {
		t.Fatalf("the target is closed by the reset: started=%v", started)
	}
	if len(f.hosts["c1"]) != 0 {
		t.Fatalf("the addresses of the target are taken back: %v", f.hosts["c1"])
	}
	ch, _ := f.b.GetChallenge(context.Background(), "c1")
	if len(ch.TargetEndpoints) != 0 {
		t.Fatalf("the board holds no address for a reset target: %v", ch.TargetEndpoints)
	}
	// The operators are sent at it again: the target is started afresh.
	if addrs, err := f.c.EnsureStarted(context.Background(), "c1"); err != nil || len(addrs) == 0 {
		t.Fatalf("the target is started again after the reset: addrs=%v err=%v", addrs, err)
	}
	starts, stops := f.r.calls("c1")
	if starts != 2 || stops != 1 {
		t.Fatalf("a reset is one close and one new start: starts=%d stops=%d", starts, stops)
	}
}

// The number of resets is a limit: past it a reset is refused, and nothing
// is closed.
func TestAResetIsRefusedPastTheConfiguredNumber(t *testing.T) {
	f := newFixture(t, 1)
	f.r.add("c1")
	f.c.MaxResets = 1
	f.startedAndBroughtUp(t, "c1")
	if reset, err := f.c.Reset(context.Background(), "c1"); err != nil || !reset {
		t.Fatalf("the first reset is made: reset=%v err=%v", reset, err)
	}
	if _, err := f.c.EnsureStarted(context.Background(), "c1"); err != nil {
		t.Fatalf("start again: %v", err)
	}
	reset, err := f.c.Reset(context.Background(), "c1")
	if err != nil || reset {
		t.Fatalf("the second reset is refused: reset=%v err=%v", reset, err)
	}
	started, _ := f.c.Started()
	if len(started) != 1 || started[0] != "c1" {
		t.Fatalf("a refused reset closes nothing: started=%v", started)
	}
	if _, stops := f.r.calls("c1"); stops != 1 {
		t.Fatalf("only the reset that was made closed the target: stops=%d", stops)
	}
}

// With no reset allowed at all, nothing is ever closed for a reset.
func TestNoResetIsMadeWhenNoneIsAllowed(t *testing.T) {
	f := newFixture(t, 1)
	f.r.add("c1")
	f.startedAndBroughtUp(t, "c1")
	if reset, err := f.c.Reset(context.Background(), "c1"); err != nil || reset {
		t.Fatalf("no reset is allowed: reset=%v err=%v", reset, err)
	}
	if _, stops := f.r.calls("c1"); stops != 0 {
		t.Fatalf("nothing was closed: stops=%d", stops)
	}
}

// A reset whose close failed is not a reset: the challenge keeps its count,
// the target is still held, and the error is answered. The next attempt
// finds the slot still taken and tries again.
func TestAResetWhoseCloseFailedDoesNotCount(t *testing.T) {
	f := newFixture(t, 1)
	f.r.add("c1")
	f.c.MaxResets = 1
	f.startedAndBroughtUp(t, "c1")
	f.r.failNext["stop"] = errors.New("the range did not answer")
	if reset, err := f.c.Reset(context.Background(), "c1"); err == nil || reset {
		t.Fatalf("a reset whose close failed answers the error: reset=%v err=%v", reset, err)
	}
	started, _ := f.c.Started()
	if len(started) != 1 {
		t.Fatalf("a target whose close failed is still held: started=%v", started)
	}
	// The close is made again and succeeds: this is the one reset allowed.
	if reset, err := f.c.Reset(context.Background(), "c1"); err != nil || !reset {
		t.Fatalf("the failed close did not use up the reset: reset=%v err=%v", reset, err)
	}
	if reset, _ := f.c.Reset(context.Background(), "c1"); reset {
		t.Fatalf("and it is the last: the target is no longer started, so there is nothing to reset")
	}
}

// A challenge whose target is not started has nothing to reset: the reset
// says so without a call to the range.
func TestThereIsNothingToResetForATargetThatIsNotStarted(t *testing.T) {
	f := newFixture(t, 1)
	f.r.add("c1")
	f.c.MaxResets = 3
	f.bringUp(t)
	lists := f.r.lists
	if reset, err := f.c.Reset(context.Background(), "c1"); err != nil || reset {
		t.Fatalf("nothing to reset: reset=%v err=%v", reset, err)
	}
	if f.r.lists != lists {
		t.Fatalf("a reset asks the range for no list")
	}
	if _, stops := f.r.calls("c1"); stops != 0 {
		t.Fatalf("nothing was closed: stops=%d", stops)
	}
}
