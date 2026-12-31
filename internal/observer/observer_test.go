package observer

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/llsforset/blacklance/internal/board"
	"github.com/llsforset/blacklance/internal/llm"
	"github.com/llsforset/blacklance/internal/runtime"
)

type stubModel struct {
	mu      sync.Mutex
	content string
	calls   int
}

func (m *stubModel) Complete(_ context.Context, _ llm.CompletionRequest) (*llm.CompletionResponse, error) {
	m.mu.Lock()
	m.calls++
	m.mu.Unlock()
	return &llm.CompletionResponse{Content: m.content, FinishReason: "stop"}, nil
}

func openTestBoard(t *testing.T) *board.Board {
	t.Helper()
	b, err := board.Open(filepath.Join(t.TempDir(), "obs.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = b.Close() })
	_ = b.UpsertChallenge(context.Background(), board.Challenge{ID: "c01", Title: "Web Target"})
	return b
}

func TestL1LoopSteerKillAndRecordAttempt(t *testing.T) {
	ctx := context.Background()
	b := openTestBoard(t)
	obs := New(nil, b)
	trace := make([]runtime.TraceEvent, 4)
	for i := range trace {
		trace[i] = runtime.TraceEvent{Turn: i + 1, ToolName: "bash", Arguments: `{"command":"curl -s http://10.0.1.5/status"}`, Summary: "200 OK"}
	}
	v := OperatorView{Ran: time.Minute, Trace: trace}

	if d := obs.Inspect(ctx, "c01", "op-1", v); d.Action != "steer" {
		t.Fatalf("strike 1 must steer, got %+v", d)
	}
	if d := obs.Inspect(ctx, "c01", "op-1", v); d.Action != "steer" {
		t.Fatalf("strike 2 must steer, got %+v", d)
	}
	if d := obs.Inspect(ctx, "c01", "op-1", v); d.Action != "kill" {
		t.Fatalf("strike 3 must kill, got %+v", d)
	}
	attempts, _ := b.ListProbeAttempts(ctx, "c01", 10)
	if len(attempts) != 1 {
		t.Fatalf("expected kill to record non-blocking ProbeAttempt, got %+v", attempts)
	}
}

func TestL1RateLimitStormAndCrossClaimPoaching(t *testing.T) {
	ctx := context.Background()
	b := openTestBoard(t)
	obs := New(nil, b)

	// 1. Rate-limit / timeout storm steers at 0 tokens.
	storm := []runtime.TraceEvent{
		{Turn: 1, ToolName: "bash", Arguments: `{"command":"curl http://10.0.1.5/a"}`, Summary: "429 Too Many Requests"},
		{Turn: 2, ToolName: "bash", Arguments: `{"command":"curl http://10.0.1.5/b"}`, Summary: "Connection reset by peer"},
		{Turn: 3, ToolName: "bash", Arguments: `{"command":"curl http://10.0.1.5/c"}`, Summary: "Operation timed out"},
		{Turn: 4, ToolName: "bash", Arguments: `{"command":"curl http://10.0.1.5/d"}`, Summary: "200 OK"},
	}
	if dec, hit := obs.CheckDeterministic(ctx, "c01", "op-storm", OperatorView{Trace: storm}); !hit || dec.Action != "steer" {
		t.Fatalf("expected L1 rate-limit storm steer, got hit=%v dec=%+v", hit, dec)
	}

	// 2. Cross-claim poaching guard catches operator repeatedly hitting peer-leased target.
	now := time.Now()
	sigID, _ := b.EmitSignal(ctx, board.Signal{
		ChallengeID: "c01", Kind: board.SigVulnLead, Target: "172.19.0.4:8080/admin", Title: "admin endpoint", PriorityBase: 2, CreatedAt: now,
	})
	_, _ = b.ClaimSignalLease(ctx, sigID, "op-peer", "primary", 10*time.Minute, now)
	poach := []runtime.TraceEvent{
		{Turn: 1, ToolName: "bash", Arguments: `{"command":"curl http://172.19.0.4:8080/admin"}`, Summary: "403"},
		{Turn: 2, ToolName: "bash", Arguments: `{"command":"curl http://172.19.0.4:8080/admin?x=1"}`, Summary: "403"},
		{Turn: 3, ToolName: "bash", Arguments: `{"command":"curl http://172.19.0.4:8080/admin?x=2"}`, Summary: "403"},
	}
	if dec, hit := obs.CheckDeterministic(ctx, "c01", "op-intruder", OperatorView{Trace: poach}); !hit || dec.Action != "steer" || !strings.Contains(dec.Reason, "poached") {
		t.Fatalf("expected cross-claim poaching steer, got hit=%v dec=%+v", hit, dec)
	}
}

func TestL2EventGatingSkipsProductiveOperator(t *testing.T) {
	ctx := context.Background()
	b := openTestBoard(t)
	m := &stubModel{content: `{"action":"steer","working":"x","next":"y","reason":"z"}`}
	obs := New(m, b)
	obs.SetLookEvery(2 * time.Minute)

	var trace []runtime.TraceEvent
	for i := 1; i <= 5; i++ {
		trace = append(trace, runtime.TraceEvent{Turn: i, ToolName: "bash", Arguments: fmt.Sprintf(`{"command":"curl http://10.0.1.5/p%d"}`, i), Summary: "200"})
	}
	trace = append(trace, runtime.TraceEvent{Turn: 6, ToolName: "record_finding", Summary: "saved vault_123"})

	dec := obs.InspectModel(ctx, "c01", "op-prod", OperatorView{Ran: 3 * time.Minute, Trace: trace})
	if dec.Action != "ok" || m.calls != 0 {
		t.Fatalf("expected L2 skip on productive operator, got dec=%+v calls=%d", dec, m.calls)
	}
}
