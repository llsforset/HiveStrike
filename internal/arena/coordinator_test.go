package arena

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/llsforset/blacklance/internal/board"
)

// These tests hold the coordinator to the rules every range with a
// lifecycle needs: a target is started before anything works on its
// challenge, no more targets run than the range allows, a target is closed
// when its challenge is done, and what the engine believes is set right by
// the range's list.

// coordinatorFixture is a coordinator over a stub range and a fresh board.
// hosts records what the coordinator asked to be reachable, per challenge.
type coordinatorFixture struct {
	r     *stubRange
	b     *board.Board
	c     *Coordinator
	hosts map[string][]string
}

func newFixture(t *testing.T, max int) *coordinatorFixture {
	t.Helper()
	f := &coordinatorFixture{r: newStubRange(max), hosts: map[string][]string{}}
	b, err := board.Open(filepath.Join(t.TempDir(), "lance.db"))
	if err != nil {
		t.Fatalf("open board: %v", err)
	}
	t.Cleanup(func() { _ = b.Close() })
	f.b = b
	f.c = NewCoordinator(f.r, b)
	f.c.Wait = time.Millisecond
	f.c.SetHosts = func(id string, hosts []string) { f.hosts[id] = hosts }
	return f
}

// sync brings the challenge list onto the board, as the engine does before
// the first decision.
func (f *coordinatorFixture) bringUp(t *testing.T) {
	t.Helper()
	if err := f.c.Sync(context.Background()); err != nil {
		t.Fatalf("sync: %v", err)
	}
}

// A challenge is started before anything works on it, and what the start
// answered is where its operators may go.
func TestAChallengeIsStartedBeforeItIsWorkedOn(t *testing.T) {
	f := newFixture(t, 3)
	f.r.add("c1")
	f.bringUp(t)
	want := "10.0.0.1"
	if got := f.hosts["c1"]; len(got) != 0 {
		t.Fatalf("before a start none of the challenge's addresses may be reachable, got %v", got)
	}
	addrs, err := f.c.EnsureStarted(context.Background(), "c1")
	if err != nil || len(addrs) != 1 || addrs[0] != want+":80" {
		t.Fatalf("start: %v %v", addrs, err)
	}
	if starts, _, _ := f.r.counters(); starts != 1 {
		t.Fatalf("one start call, got %d", starts)
	}
	if got := f.hosts["c1"]; len(got) != 1 || got[0] != want {
		t.Fatalf("after the start its address must be reachable, got %v", got)
	}
	// A challenge that runs is started again by no one: the call is
	// idempotent on the range, but it is a call to a scoring platform.
	if _, err := f.c.EnsureStarted(context.Background(), "c1"); err != nil {
		t.Fatalf("second start: %v", err)
	}
	if starts, _, _ := f.r.counters(); starts != 1 {
		t.Fatalf("a running challenge must not be started again, starts=%d", starts)
	}
}

// No more targets run at once than the range allows. The rest wait.
func TestNoMoreTargetsRunThanTheRangeAllows(t *testing.T) {
	f := newFixture(t, 2)
	for _, id := range []string{"c1", "c2", "c3"} {
		f.r.add(id)
	}
	f.bringUp(t)
	for _, id := range []string{"c1", "c2"} {
		if _, err := f.c.EnsureStarted(context.Background(), id); err != nil {
			t.Fatalf("start %s: %v", id, err)
		}
	}
	if _, err := f.c.EnsureStarted(context.Background(), "c3"); !errors.Is(err, ErrQueueFull) {
		t.Fatalf("the third start must wait for a slot, got %v", err)
	}
	if err := f.c.Release(context.Background(), "c1"); err != nil {
		t.Fatalf("release c1: %v", err)
	}
	if _, err := f.c.EnsureStarted(context.Background(), "c3"); err != nil {
		t.Fatalf("after a release the waiting challenge must start: %v", err)
	}
	if _, stops, _ := f.r.counters(); stops != 1 {
		t.Fatalf("the released challenge's target must be closed, stops=%d", stops)
	}
	if got := f.hosts["c1"]; len(got) != 0 {
		t.Fatalf("a released challenge has no reachable address, got %v", got)
	}
}

// A operator reads where the target is from the board, so the addresses a start
// answered must be on the board as the operator uses them, port included.
func TestAStartedChallengeCarriesItsAddressesOnTheBoard(t *testing.T) {
	f := newFixture(t, 3)
	f.r.add("c1")
	f.bringUp(t)
	if _, err := f.c.EnsureStarted(context.Background(), "c1"); err != nil {
		t.Fatalf("start: %v", err)
	}
	ch, err := f.b.GetChallenge(context.Background(), "c1")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if len(ch.TargetEndpoints) != 1 || ch.TargetEndpoints[0] != f.r.addr("c1") {
		t.Fatalf("the board must hold the address the range answered, got %v want %s", ch.TargetEndpoints, f.r.addr("c1"))
	}
	if err := f.c.Release(context.Background(), "c1"); err != nil {
		t.Fatalf("release: %v", err)
	}
	ch, _ = f.b.GetChallenge(context.Background(), "c1")
	if len(ch.TargetEndpoints) != 0 {
		t.Fatalf("a closed target has no address on the board, got %v", ch.TargetEndpoints)
	}
}

// A start that the range did not answer is made again later on its own. A
// hosted run has nobody to restart it by hand.
func TestAStartThatFailedIsTriedAgainLater(t *testing.T) {
	f := newFixture(t, 3)
	f.r.add("c1")
	f.bringUp(t)
	f.r.failNext["start"] = ErrRangeDown
	if _, err := f.c.EnsureStarted(context.Background(), "c1"); !errors.Is(err, ErrRangeDown) {
		t.Fatalf("a start that failed must report why: %v", err)
	}
	// Before its next attempt the same error is answered and nothing is
	// called: a retry on every tick would be a storm against the range.
	if _, err := f.c.EnsureStarted(context.Background(), "c1"); !errors.Is(err, ErrRangeDown) {
		t.Fatalf("before the wait is over the same error is answered: %v", err)
	}
	if starts, _, _ := f.r.counters(); starts != 1 {
		t.Fatalf("one start call so far, got %d", starts)
	}
	time.Sleep(5 * time.Millisecond)
	if err := f.c.Flush(context.Background()); err != nil {
		t.Fatalf("flush must start what waited: %v", err)
	}
	if starts, _, _ := f.r.counters(); starts != 2 {
		t.Fatalf("the start must be made again, starts=%d", starts)
	}
	if got := f.hosts["c1"]; len(got) != 1 {
		t.Fatalf("and its address must be reachable, got %v", got)
	}
}

// A process that was restarted finds the targets it left running on the
// range's list. It takes them over and starts none of them again, and it
// holds no more than the range allows.
func TestARestartedProcessTakesOverTheTargetsItLeftRunning(t *testing.T) {
	f := newFixture(t, 2)
	for _, id := range []string{"c1", "c2", "c3"} {
		f.r.add(id)
	}
	// The earlier process started two targets and then died.
	_, _ = f.r.StartChallenge(context.Background(), "c1")
	_, _ = f.r.StartChallenge(context.Background(), "c2")
	beforeStarts, _, _ := f.r.counters()

	f.bringUp(t)
	started, _ := f.c.Started()
	if len(started) != 2 {
		t.Fatalf("the two running targets must be taken over, started=%v", started)
	}
	if len(f.hosts["c1"]) != 1 || len(f.hosts["c2"]) != 1 {
		t.Fatalf("a target found running must be reachable at once: %v", f.hosts)
	}
	if starts, _, _ := f.r.counters(); starts != beforeStarts {
		t.Fatalf("nothing may be started on a sync, starts=%d", starts)
	}
	// Both slots are taken by the targets that were found.
	if _, err := f.c.EnsureStarted(context.Background(), "c3"); !errors.Is(err, ErrQueueFull) {
		t.Fatalf("the third challenge must wait: %v", err)
	}
	addrs, err := f.c.EnsureStarted(context.Background(), "c1")
	if err != nil || len(addrs) != 1 {
		t.Fatalf("a target found running answers its address: %v %v", addrs, err)
	}
	if starts, _, _ := f.r.counters(); starts != beforeStarts {
		t.Fatalf("a target found running must not be started again, starts=%d", starts)
	}
}

// A close that the range did not answer is made again later, and until it
// succeeds the challenge keeps its slot: the range may still be running the
// target, and starting another in its place would exceed the range's limit.
func TestAFailedCloseIsRetriedAndKeepsTheSlot(t *testing.T) {
	f := newFixture(t, 1)
	f.r.add("c1")
	f.r.add("c2")
	f.bringUp(t)
	if _, err := f.c.EnsureStarted(context.Background(), "c1"); err != nil {
		t.Fatalf("start c1: %v", err)
	}
	f.r.failNext["stop"] = ErrRangeDown
	if err := f.c.Release(context.Background(), "c1"); !errors.Is(err, ErrRangeDown) {
		t.Fatalf("a close that failed must report why: %v", err)
	}
	if _, err := f.c.EnsureStarted(context.Background(), "c2"); !errors.Is(err, ErrQueueFull) {
		t.Fatalf("a target that could not be closed still holds its slot: %v", err)
	}
	time.Sleep(5 * time.Millisecond)
	if err := f.c.Flush(context.Background()); err != nil {
		t.Fatalf("flush must close what waited: %v", err)
	}
	if starts, stops, _ := f.r.counters(); stops != 2 {
		t.Fatalf("the close must be made again, stops=%d starts=%d", stops, starts)
	}
	if _, err := f.c.EnsureStarted(context.Background(), "c2"); err != nil {
		t.Fatalf("once the target is closed its slot is free: %v", err)
	}
	if got := f.hosts["c1"]; len(got) != 0 {
		t.Fatalf("a closed target has no reachable address, got %v", got)
	}
}

// A start may be answered before the target has an address. The challenge is
// then started and holds its slot, and the next sync brings its address:
// nothing is started again.
func TestAStartThatGaveNoAddressWaitsForTheList(t *testing.T) {
	f := newFixture(t, 1)
	f.r.add("c1")
	c1 := f.r.chals["c1"]
	c1.addr = nil
	f.bringUp(t)
	if addrs, err := f.c.EnsureStarted(context.Background(), "c1"); err != nil || len(addrs) != 0 {
		t.Fatalf("a start with no address yet is no failure: %v %v", addrs, err)
	}
	if started, _ := f.c.Started(); len(started) != 1 {
		t.Fatalf("the challenge holds a slot from the moment the range started it: %v", started)
	}
	if len(f.hosts["c1"]) != 0 {
		t.Fatalf("and nothing of it is reachable yet: %v", f.hosts["c1"])
	}
	// The target comes up and the list says where it is.
	f.r.mu.Lock()
	c1.addr = []string{"10.0.0.9:443"}
	f.r.mu.Unlock()
	if err := f.c.Sync(context.Background()); err != nil {
		t.Fatalf("sync: %v", err)
	}
	if got := f.hosts["c1"]; len(got) != 1 || got[0] != "10.0.0.9" {
		t.Fatalf("the address from the list must be reachable: %v", got)
	}
	ch, _ := f.b.GetChallenge(context.Background(), "c1")
	if len(ch.TargetEndpoints) != 1 || ch.TargetEndpoints[0] != "10.0.0.9:443" {
		t.Fatalf("and on the board: %v", ch.TargetEndpoints)
	}
}

// When the range says the scoring task has ended, the coordinator remembers
// it: the engine ends the run cleanly instead of asking a dead task forever.
func TestAnEndedTaskIsRemembered(t *testing.T) {
	f := newFixture(t, 3)
	f.r.add("c1")
	f.bringUp(t)
	if f.c.Over() {
		t.Fatal("a task that answered the list is not over")
	}
	f.r.listErr = fmt.Errorf("%w: the task ran out of time", ErrTaskOver)
	if err := f.c.Sync(context.Background()); !errors.Is(err, ErrTaskOver) {
		t.Fatalf("sync must report what the range said: %v", err)
	}
	if !f.c.Over() {
		t.Fatal("an ended task must be remembered")
	}
}

func TestTransientStartupInvalidStateDoesNotAbortImmediately(t *testing.T) {
	f := newFixture(t, 3)
	f.r.add("c1")
	f.r.listErr = fmt.Errorf("%w: task initializing", ErrTaskOver)
	if err := f.c.Sync(context.Background()); !errors.Is(err, ErrTaskOver) {
		t.Fatalf("sync 1: %v", err)
	}
	if f.c.Over() {
		t.Fatal("first startup invalid_state before any sync must not abort the run")
	}
	if err := f.c.Sync(context.Background()); !errors.Is(err, ErrTaskOver) {
		t.Fatalf("sync 2: %v", err)
	}
	if f.c.Over() {
		t.Fatal("second startup invalid_state before any sync must not abort the run")
	}
	// If the task recovers on attempt 3, it stays alive.
	f.r.listErr = nil
	if err := f.c.Sync(context.Background()); err != nil {
		t.Fatalf("sync 3 recovery: %v", err)
	}
	if f.c.Over() {
		t.Fatal("recovered task must not be marked over")
	}
	// Once synced, an ended task is recognized immediately.
	f.r.listErr = ErrTaskOver
	_ = f.c.Sync(context.Background())
	if !f.c.Over() {
		t.Fatal("ended task after a prior sync must be marked over immediately")
	}
}

// A token the range does not know is not the end of the task: nothing was
// ever scored. The start-up check refuses on it.
func TestAnUnknownTokenIsNotAnEndedTask(t *testing.T) {
	f := newFixture(t, 3)
	f.r.add("c1")
	f.r.listErr = ErrNoTask
	if err := f.c.Sync(context.Background()); !errors.Is(err, ErrNoTask) {
		t.Fatalf("sync must report the token: %v", err)
	}
	if f.c.Over() {
		t.Fatal("an unknown token is not an ended task")
	}
}

// A range that has no lifecycle is left alone: its list carries the
// addresses, and nothing is ever started or closed for it.
func TestARangeWithoutALifecycleIsLeftAlone(t *testing.T) {
	f := newFixture(t, 0)
	c1 := f.r.add("c1")
	c1.info.Endpoints = []string{"10.0.0.7:80"}
	c1.info.State = ChRunning
	// The range says it has no lifecycle.
	f.r.noLifecycle = true
	f.bringUp(t)
	if starts, stops, _ := f.r.counters(); starts != 0 || stops != 0 {
		t.Fatalf("nothing may be started or closed: starts=%d stops=%d", starts, stops)
	}
	addrs, err := f.c.EnsureStarted(context.Background(), "c1")
	if err != nil || len(addrs) != 1 || addrs[0] != "10.0.0.7:80" {
		t.Fatalf("the addresses come from the list: %v %v", addrs, err)
	}
	if err := f.c.Release(context.Background(), "c1"); err != nil {
		t.Fatalf("release: %v", err)
	}
	if starts, stops, _ := f.r.counters(); starts != 0 || stops != 0 {
		t.Fatalf("still nothing started or closed: starts=%d stops=%d", starts, stops)
	}
}

// Progress is read from the list the coordinator already holds. It says how
// many flags a challenge has and how many were taken, and what the range
// says about it, without another call to the range.
func TestProgressIsReadFromTheLastList(t *testing.T) {
	f := newFixture(t, 3)
	// Two flags on c1, of which one was taken by an earlier run of the task.
	c1 := f.r.add("c1")
	c1.info.FlagCount, c1.info.FlagsAccepted = 2, 1
	done := f.r.add("c2")
	done.info.FlagCount, done.info.FlagsAccepted, done.info.Completed = 1, 1, true
	// c3 has one flag and nothing taken yet.
	f.r.add("c3")
	if err := f.c.Sync(context.Background()); err != nil {
		t.Fatalf("sync: %v", err)
	}
	f.r.mu.Lock()
	lists := f.r.lists
	f.r.mu.Unlock()

	got, ok := f.c.Progress("c1")
	if !ok {
		t.Fatal("c1 is on the list and must be found")
	}
	if got.FlagCount != 2 || got.FlagsAccepted != 1 || got.Completed {
		t.Fatalf("c1 has one flag outstanding: %+v", got)
	}
	if !f.c.Outstanding("c1") || !f.c.Outstanding("c3") {
		t.Fatal("a challenge with fewer accepted flags than it has is outstanding")
	}
	if got, ok := f.c.Progress("c2"); !ok || !got.Completed || f.c.Outstanding("c2") {
		t.Fatalf("a complete challenge is not outstanding: %+v found=%v", got, ok)
	}
	if _, ok := f.c.Progress("c9"); ok {
		t.Fatal("a challenge that is not on the list is not found")
	}
	if f.c.Outstanding("c9") {
		t.Fatal("what the range does not list holds no flags to take")
	}
	f.r.mu.Lock()
	after := f.r.lists
	f.r.mu.Unlock()
	if after != lists {
		t.Fatalf("reading the progress must not ask the range for its list again: %d lists before, %d after", lists, after)
	}
}

// ReleaseAll closes every target the coordinator still holds, and only
// those: what the range runs for other reasons, or what another process
// holds, is left alone unless the list said it is ours. It is what a run
// calls when it ends.
//
// A close that failed is answered, and the target is remembered as still
// running: a caller that retries can ask again, and the next list sets the
// record right.
func TestReleaseAllClosesWhatTheCoordinatorHolds(t *testing.T) {
	f := newFixture(t, 3)
	for _, id := range []string{"c1", "c2", "c3"} {
		f.r.add(id)
	}
	ctx := context.Background()
	for _, id := range []string{"c1", "c2", "c3"} {
		if _, err := f.c.EnsureStarted(ctx, id); err != nil {
			t.Fatalf("start %s: %v", id, err)
		}
	}
	// The next close fails once: one target cannot be closed at the moment.
	f.r.failNext["stop"] = ErrRangeDown
	err := f.c.ReleaseAll(ctx)
	if err == nil {
		t.Fatal("a close that failed must be answered, not dropped")
	}
	f.r.mu.Lock()
	stops := f.r.stops
	f.r.mu.Unlock()
	started, _ := f.c.Started()
	if stops != 3 || len(started) != 1 {
		t.Fatalf("all three were asked to close and one is still held: stops=%d started=%v", stops, started)
	}
	if len(started) != 1 {
		t.Fatalf("exactly the target whose close failed is still held, got %v", started)
	}
	// A target that is still running keeps its addresses reachable, and the
	// ones that were closed lose theirs.
	if hosts := f.hosts[started[0]]; len(hosts) == 0 {
		t.Fatalf("%s is still started, so its addresses must stay reachable until it is closed", started[0])
	}
	for _, id := range []string{"c2", "c3"} {
		if hosts := f.hosts[id]; len(hosts) != 0 {
			t.Fatalf("%s was closed, so its addresses must be taken back: %v", id, hosts)
		}
	}
	// The second call closes the one that failed and answers nothing.
	if err := f.c.ReleaseAll(ctx); err != nil {
		t.Fatalf("the second call closes what is left: %v", err)
	}
	if started, _ := f.c.Started(); len(started) != 0 {
		t.Fatalf("nothing is held any more, got %v", started)
	}
	// A range that runs nothing for the engine has nothing to close.
	if err := f.c.ReleaseAll(ctx); err != nil {
		t.Fatalf("nothing to close is not an error: %v", err)
	}
}

// A coordinator that holds nothing has nothing to close, and asks the range
// for nothing. It is what a look at the range comes to when the engine is
// shut down: no run happened, and no list is needed.
func TestReleaseAllAsksForNothingWhenNothingIsHeld(t *testing.T) {
	f := newFixture(t, 3)
	if err := f.c.ReleaseAll(context.Background()); err != nil {
		t.Fatalf("nothing to close is not an error: %v", err)
	}
	f.r.mu.Lock()
	lists, stops := f.r.lists, f.r.stops
	f.r.mu.Unlock()
	if lists != 0 || stops != 0 {
		t.Fatalf("a coordinator that holds nothing must ask for no list and close nothing: lists=%d stops=%d", lists, stops)
	}
}

func TestTakeoverRepopulatesHostsWhenBoardAlreadyHasEndpoints(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, 3)
	f.r.add("c1")
	f.bringUp(t)
	addrs, err := f.c.EnsureStarted(ctx, "c1")
	if err != nil || len(addrs) == 0 {
		t.Fatalf("initial start failed: addrs=%v err=%v", addrs, err)
	}
	// Simulate a process restart: same persisted board and running range target,
	// fresh in-memory Coordinator and empty scope hosts map.
	freshHosts := map[string][]string{}
	c2 := NewCoordinator(f.r, f.b)
	c2.Wait = time.Millisecond
	c2.SetHosts = func(id string, hosts []string) { freshHosts[id] = hosts }
	if err := c2.Sync(ctx); err != nil {
		t.Fatalf("sync after restart: %v", err)
	}
	if len(freshHosts["c1"]) == 0 {
		if got, err := c2.EnsureStarted(ctx, "c1"); err != nil || len(got) == 0 {
			t.Fatalf("EnsureStarted after restart failed: got=%v err=%v", got, err)
		}
	}
	if len(freshHosts["c1"]) == 0 {
		t.Fatalf("takeover must repopulate in-memory SetHosts even when board already persists endpoints")
	}
}

func TestFlushStartsQueuedChallengesInFIFOOrder(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, 1)
	for _, id := range []string{"c1", "e-first", "m-second", "h-third"} {
		f.r.add(id)
	}
	f.bringUp(t)
	if _, err := f.c.EnsureStarted(ctx, "c1"); err != nil {
		t.Fatalf("start c1: %v", err)
	}
	// Queue three waiting challenges in strict priority order while the single slot is occupied.
	for _, id := range []string{"e-first", "m-second", "h-third"} {
		if _, err := f.c.EnsureStarted(ctx, id); !errors.Is(err, ErrQueueFull) {
			t.Fatalf("queue %s: got %v, want ErrQueueFull", id, err)
		}
	}
	if err := f.c.Release(ctx, "c1"); err != nil {
		t.Fatalf("release c1: %v", err)
	}
	time.Sleep(5 * time.Millisecond)
	if err := f.c.Flush(ctx); err != nil {
		t.Fatalf("flush: %v", err)
	}
	started, _ := f.c.Started()
	if len(started) != 1 || started[0] != "e-first" {
		t.Fatalf("Flush must start queued challenges in FIFO order (e-first), got %v", started)
	}
}
