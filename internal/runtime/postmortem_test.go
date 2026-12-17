package runtime

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/llsforset/HiveStrike/internal/llm"
)

type blockingTool struct {
	started chan struct{}
}

func (b *blockingTool) Def() llm.ToolDef { return llm.ToolDef{Name: "slow"} }
func (b *blockingTool) IsReadOnly() bool { return true }
func (b *blockingTool) Execute(ctx context.Context, _ string) (string, error) {
	close(b.started)
	<-ctx.Done()
	return "[cancelled]", nil
}

func TestSoftStopRunsConcludePhase(t *testing.T) {
	var calls atomic.Int32
	comp := CompleterFunc(func(ctx context.Context, req llm.CompletionRequest) (*llm.CompletionResponse, error) {
		n := calls.Add(1)
		if n == 1 {
			return &llm.CompletionResponse{
				ToolCalls: []llm.ToolCall{{ID: "tc1", Name: "slow", Arguments: "{}"}},
			}, nil
		}
		return &llm.CompletionResponse{Content: `{"facts":[{"title":"saved"}]}`}, nil
	})
	tool := &blockingTool{started: make(chan struct{})}
	sess := NewSession(SessionConfig{
		RunBudget:      10 * time.Second,
		ConcludeBudget: 2 * time.Second,
		Completer:      comp,
		Tools:          []Tool{tool},
	})
	go func() {
		<-tool.started
		sess.SoftStop()
	}()
	res, err := sess.Run(context.Background(), "go")
	if err != nil {
		t.Fatalf("SoftStop should not return error, got %v", err)
	}
	if !res.Concluded || res.TerminatedBy != "timeout_concluded" || !strings.Contains(res.FinalText, "saved") {
		t.Fatalf("expected conclude phase to run and save output, got %+v", res)
	}
}

func TestCompactIfNeededTrimsOversizedInitialBoard(t *testing.T) {
	big := "HEADER\n" + strings.Repeat("A", 100000) + "\n### MISSION (plan0)\nKeep this mission."
	sess := NewSession(SessionConfig{HistoryRoom: 4000, ContextWindow: 128000})
	sess.messages = []llm.Message{
		{Role: "system", Content: "sys"},
		{Role: "user", Content: big},
	}
	sess.compactIfNeeded()
	if len(sess.messages[1].Content) >= 20000 {
		t.Fatalf("expected oversized msg[1] to be trimmed, still %d bytes", len(sess.messages[1].Content))
	}
	if !strings.Contains(sess.messages[1].Content, "Keep this mission.") {
		t.Fatalf("expected mission tail preserved after trim")
	}
}

func TestIsResourceExhaustion(t *testing.T) {
	if !IsResourceExhaustion("/bin/bash: fork: retry: Resource temporarily unavailable") {
		t.Fatal("expected fork EAGAIN to match")
	}
	if !IsResourceExhaustion("RuntimeError: can't start new thread") {
		t.Fatal("expected thread exhaustion to match")
	}
	if IsResourceExhaustion("HTTP/1.1 404 Not Found") {
		t.Fatal("normal 404 must not match")
	}
}
