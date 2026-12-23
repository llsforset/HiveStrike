package observer

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/llsforset/HiveStrike/internal/board"
	"github.com/llsforset/HiveStrike/internal/llm"
	"github.com/llsforset/HiveStrike/internal/runtime"
)

// view is a bee as the runner shows one to the observer when it is not at a
// challenge the observer knows of, for the rules about repeats.
func view(trace []runtime.TraceEvent) BeeView { return BeeView{Ran: time.Minute, Trace: trace} }

func openBoard(t *testing.T) *board.Board {
	t.Helper()
	b, err := board.Open(filepath.Join(t.TempDir(), "hive.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = b.Close() })
	_ = b.UpsertChallenge(context.Background(), board.Challenge{ID: "c01", Title: "t"})
	return b
}

func sameCall(n int) []runtime.TraceEvent {
	trace := make([]runtime.TraceEvent, 0, n)
	for i := 0; i < n; i++ {
		trace = append(trace, runtime.TraceEvent{Turn: i + 1, ToolName: "bash", Arguments: `{"command":"curl -s http://10.0.1.5/status"}`, Summary: "200 OK"})
	}
	return trace
}

// A looping bee is dealt with in three steps: told to change course, then
// asked for in the room, then stopped, with its loop on the board as a dead end.
// Nothing is on the board until the bee is stopped: a bee that was asked for
// may still get an answer.
func TestALoopingBeeIsSteeredAskedForAndStopped(t *testing.T) {
	ctx := context.Background()
	b := openBoard(t)
	obs := New(nil, b)
	trace := sameCall(4)

	d := obs.Inspect(ctx, "c01", "blitz-1", view(trace))
	if d.Action != "steer" {
		t.Fatalf("the first strike must steer, got %+v", d)
	}
	d = obs.Inspect(ctx, "c01", "blitz-1", view(trace))
	if d.Action != "ask" || !strings.Contains(d.Guidance, "help request was posted") {
		t.Fatalf("the second strike must ask the room, got %+v", d)
	}
	if dead, _ := b.ListDeadEnds(ctx, "c01"); len(dead) != 0 {
		t.Fatalf("nothing is on the board before the bee is stopped: %+v", dead)
	}
	d = obs.Inspect(ctx, "c01", "blitz-1", view(trace))
	if d.Action != "kill" {
		t.Fatalf("the third strike must stop the bee, got %+v", d)
	}
	deads, _ := b.ListDeadEnds(ctx, "c01")
	if len(deads) != 1 {
		t.Fatalf("a stopped bee leaves its loop on the board as a dead end, got %+v", deads)
	}
	steers, kills := obs.Stats()
	if steers != 1 || kills != 1 || obs.Asks() != 1 {
		t.Fatalf("stats = steers %d kills %d asks %d", steers, kills, obs.Asks())
	}
}

// A bee that changed course after a steer starts again from the first step:
// the strike it was given does not count against it later.
func TestAStoppedStrikeDoesNotCountAgainstTheBee(t *testing.T) {
	obs := New(nil, openBoard(t))
	trace := sameCall(4)
	if d := obs.Inspect(context.Background(), "c01", "b", view(trace)); d.Action != "steer" {
		t.Fatalf("the first strike must steer, got %+v", d)
	}
	// The model said the bee is fine: its strike is forgotten.
	if d := obs.Inspect(context.Background(), "c01", "b", view([]runtime.TraceEvent{})); d.Action != "ok" {
		t.Fatalf("a bee that is not looping is left alone, got %+v", d)
	}
	if d := obs.Inspect(context.Background(), "c01", "b", view(trace)); d.Action != "steer" {
		t.Fatalf("a loop seen later is a first strike again, got %+v", d)
	}
}

// Reading a source file in chunks is the main activity of the audit track.
// It used to be treated as a loop: steer, then kill, then a DeadEnd on the file.
func TestPagingThroughAFileIsNotALoop(t *testing.T) {
	ctx := context.Background()
	obs := New(nil, openBoard(t))
	var trace []runtime.TraceEvent
	for i := 0; i < 8; i++ {
		trace = append(trace, runtime.TraceEvent{
			Turn: i + 1, ToolName: "read_file",
			Arguments: fmt.Sprintf(`{"path":"app/controllers/user.py","start_line":%d}`, i*200+1),
			Summary:   "def update_user ...",
		})
	}
	for i := 0; i < 3; i++ {
		if d := obs.Inspect(ctx, "c01", "neuro_sym_a", view(trace)); d.Action != "ok" {
			t.Fatalf("paging read_file must stay ok, got %+v", d)
		}
	}
}

// Checking three or four ids by hand is ordinary work. Six or more of the same
// call with only the number changed is the loop worth stopping.
func TestShortManualEnumerationIsAllowedLongOneIsStopped(t *testing.T) {
	ctx := context.Background()
	obs := New(nil, openBoard(t))
	build := func(n int) []runtime.TraceEvent {
		var trace []runtime.TraceEvent
		for i := 0; i < n; i++ {
			trace = append(trace, runtime.TraceEvent{
				Turn: i + 1, ToolName: "bash",
				Arguments: fmt.Sprintf(`{"command":"curl -s http://10.0.1.5/item?id=%d"}`, i+1),
				Summary:   "404 Not Found",
			})
		}
		return trace
	}
	if d := obs.Inspect(ctx, "c01", "blitz-1", view(build(4))); d.Action != "ok" {
		t.Fatalf("four varied probes are not a loop, got %+v", d)
	}
	d := obs.Inspect(ctx, "c01", "blitz-1", view(build(6)))
	if d.Action != "steer" || !strings.Contains(d.Reason, "manual enumeration") {
		t.Fatalf("six varied probes should steer, got %+v", d)
	}
}

func TestAfterSteerOkWithoutObeyedFieldDoesNotKill(t *testing.T) {
	ctx := context.Background()
	model := &scriptedModel{answers: []string{
		`{"action":"steer","working":"looping on /a","on_course":false,"next":"check /b instead","reason":"repeating /a"}`,
		`{"action":"ok","working":"following steer on /b","on_course":true,"reason":"it obeyed the steer"}`,
	}}
	obs := New(model, openBoard(t))
	obs.SetLookEvery(time.Minute)
	d1 := obs.Inspect(ctx, "c01", "b1", ranFor(time.Minute, variedCalls(8, 0)))
	if d1.Action != "steer" {
		t.Fatalf("first look should steer, got %+v", d1)
	}
	d2 := obs.Inspect(ctx, "c01", "b1", ranFor(2*time.Minute, variedCalls(8, 8)))
	if d2.Action != "ok" {
		t.Fatalf("post-steer ok without explicit obeyed field must not kill, got %+v", d2)
	}
}

func TestOnCourseTrueWithSteerActionDoesNotSteer(t *testing.T) {
	ctx := context.Background()
	model := &fixedModel{content: `{"action":"steer","working":"exploring new surface","on_course":true,"next":"keep going","reason":"genuinely on mission"}`}
	obs := New(model, openBoard(t))
	obs.SetLookEvery(time.Minute)
	d := obs.Inspect(ctx, "c01", "b1", ranFor(time.Minute, variedCalls(8, 0)))
	if d.Action != "ok" {
		t.Fatalf("on_course=true must not steer, got %+v", d)
	}
}

func TestObserverDisablesThinkingSkipsScoutAndRelaxesBlitzCadence(t *testing.T) {
	ctx := context.Background()
	var seenReqs []bool
	comp := runtime.CompleterFunc(func(_ context.Context, req llm.CompletionRequest) (*llm.CompletionResponse, error) {
		seenReqs = append(seenReqs, req.DisableThinking)
		return &llm.CompletionResponse{Content: `{"action":"ok","on_course":true,"working":"steady","reason":"ok"}`}, nil
	})
	obs := New(comp, openBoard(t))
	obs.SetLookEvery(2 * time.Minute)

	// 1. Scout never invokes LLM observer check (0 supervision model calls), while repeatRule still works.
	scoutView := BeeView{Ran: 3 * time.Minute, Role: "scout", Trace: variedCalls(8, 0)}
	if d := obs.Inspect(ctx, "c01", "scout-1", scoutView); d.Action != "ok" || len(seenReqs) != 0 {
		t.Fatalf("scout must skip model look, action=%s calls=%d", d.Action, len(seenReqs))
	}
	if d := obs.Inspect(ctx, "c01", "scout-loop", BeeView{Ran: time.Minute, Role: "scout", Trace: sameCall(4)}); d.Action != "steer" {
		t.Fatalf("scout deterministic repeatRule must still fire, got %+v", d)
	}

	// 2. Unsteered Blitz relaxes cadence from 2m to 3m (1.5x), and sets DisableThinking=true.
	blitzAt2m := BeeView{Ran: 2 * time.Minute, Role: "blitz", Trace: variedCalls(8, 0)}
	obs.Inspect(ctx, "c01", "blitz-1", blitzAt2m)
	if len(seenReqs) != 0 {
		t.Fatalf("unsteered blitz should not invoke model look at 2m (relaxed to 3m), calls=%d", len(seenReqs))
	}
	blitzAt3m := BeeView{Ran: 3 * time.Minute, Role: "blitz", Trace: variedCalls(8, 0)}
	obs.Inspect(ctx, "c01", "blitz-1", blitzAt3m)
	if len(seenReqs) != 1 || !seenReqs[0] {
		t.Fatalf("blitz at 3m must invoke 1 model look with DisableThinking=true, got %v", seenReqs)
	}
}
