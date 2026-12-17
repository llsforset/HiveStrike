package observer

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/llsforset/HiveStrike/internal/runtime"
)

func TestDistinctNumberedScriptsAreNotManualEnumeration(t *testing.T) {
	ctx := context.Background()
	obs := New(nil, openBoard(t))
	var trace []runtime.TraceEvent
	for i := 1; i <= 8; i++ {
		trace = append(trace, runtime.TraceEvent{
			Turn: i, ToolName: "bash",
			Arguments: fmt.Sprintf(`{"command":"python3 /work/p%d.py 2>&1 | tail -60"}`, i),
			Summary:   "ok",
		})
	}
	if d := obs.Inspect(ctx, "c01", "b1", view(trace)); d.Action != "ok" {
		t.Fatalf("distinct scripts p1..p8.py must stay ok, got %+v", d)
	}
}

func TestForkExhaustionSkippedFromRepeatCount(t *testing.T) {
	ctx := context.Background()
	obs := New(nil, openBoard(t))
	var trace []runtime.TraceEvent
	for i := 1; i <= 8; i++ {
		trace = append(trace, runtime.TraceEvent{
			Turn: i, ToolName: "bash",
			Arguments: fmt.Sprintf(`{"command":"curl -s http://10.0.1.5/item?id=%d"}`, i),
			Summary:   "/bin/bash: fork: retry: Resource temporarily unavailable",
		})
	}
	if d := obs.Inspect(ctx, "c01", "b1", view(trace)); d.Action != "ok" {
		t.Fatalf("fork exhaustion calls must not trigger repeat rule, got %+v", d)
	}
}

func TestSlidingWindowClearsOldPatternCount(t *testing.T) {
	ctx := context.Background()
	obs := New(nil, openBoard(t))
	var trace []runtime.TraceEvent
	for i := 1; i <= 5; i++ {
		trace = append(trace, runtime.TraceEvent{
			Turn: i, ToolName: "bash",
			Arguments: fmt.Sprintf(`{"command":"curl -s http://10.0.1.5/item?id=%d"}`, i),
			Summary:   "404",
		})
	}
	for i := 0; i < 6; i++ {
		trace = append(trace, runtime.TraceEvent{
			Turn: 6 + i, ToolName: "bash",
			Arguments: fmt.Sprintf(`{"command":"curl -s http://10.0.1.5/path_%c"}`, 'a'+i),
			Summary:   "200",
		})
	}
	trace = append(trace, runtime.TraceEvent{
		Turn: 12, ToolName: "bash",
		Arguments: `{"command":"curl -s http://10.0.1.5/item?id=6"}`,
		Summary:   "404",
	})
	if d := obs.Inspect(ctx, "c01", "b1", view(trace)); d.Action != "ok" {
		t.Fatalf("old pattern outside sliding window must not trigger, got %+v", d)
	}
}

func TestWriteFileResetsExactRepeatForScript(t *testing.T) {
	ctx := context.Background()
	obs := New(nil, openBoard(t))
	trace := []runtime.TraceEvent{
		{Turn: 1, ToolName: "bash", Arguments: `{"command":"python3 solve.py"}`, Summary: "v1"},
		{Turn: 2, ToolName: "write_file", Arguments: `{"path":"solve.py","content":"v2"}`, Summary: "wrote"},
		{Turn: 3, ToolName: "bash", Arguments: `{"command":"python3 solve.py"}`, Summary: "v2"},
		{Turn: 4, ToolName: "bash", Arguments: `{"command":"python3 solve.py"}`, Summary: "v2"},
	}
	if d := obs.Inspect(ctx, "c01", "b1", view(trace)); d.Action != "ok" {
		t.Fatalf("running solve.py after write_file must not be counted as 3x exact repeat, got %+v", d)
	}
}

func TestRecentBreakthroughDowngradesModelKillToSteer(t *testing.T) {
	ctx := context.Background()
	model := &fixedModel{content: `{"action":"kill","working":"probing","on_course":false,"reason":"stop it"}`}
	obs := New(model, openBoard(t))
	obs.SetLookEvery(time.Minute)
	trace := variedCalls(7, 0)
	trace = append(trace, runtime.TraceEvent{Turn: 8, ToolName: "bash", Arguments: `{"command":"id"}`, Summary: "uid=0(root) gid=0(root)"})
	d := obs.Inspect(ctx, "c01", "b1", ranFor(time.Minute, trace))
	if d.Action != "steer" {
		t.Fatalf("recent uid=0(root) breakthrough must downgrade kill to steer, got %+v", d)
	}
}
