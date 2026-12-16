package runtime

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/llsforset/HiveStrike/internal/llm"
)

// The guard of a session is asked of every tool call before it runs.

// guardModel asks for the given calls on every turn until it sees the mark of
// a budget that ran out, and keeps how many requests it answered. A bee is
// bound by its time alone, so a test that needs the bee to stop after a
// number of turns gives the model a number of turns to ask for: after them
// it answers with a final text, as a bee does when it is done.
type guardModel struct {
	calls      []llm.ToolCall
	asks       atomic.Int32
	turnsLeft  atomic.Int32
	hasTurnCap bool
}

func (g *guardModel) Complete(_ context.Context, req llm.CompletionRequest) (*llm.CompletionResponse, error) {
	g.asks.Add(1)
	for _, m := range req.Messages {
		if strings.Contains(m.Content, "BUDGET EXHAUSTED") {
			return &llm.CompletionResponse{Content: `{"status":"concluded","summary":"wrap"}`, FinishReason: "stop"}, nil
		}
	}
	if g.hasTurnCap && g.turnsLeft.Add(-1) < 0 {
		// The turns it was given are spent: its last word.
		return &llm.CompletionResponse{Content: `{"status":"done"}`, FinishReason: "stop"}, nil
	}
	return &llm.CompletionResponse{ToolCalls: g.calls}, nil
}

// countingCall counts how often a tool of that name ran.
type ranTools struct {
	runs atomic.Int32
}

func (r *ranTools) Def() llm.ToolDef {
	return llm.ToolDef{Name: "count", Description: "counts", Parameters: map[string]any{"type": "object"}}
}
func (r *ranTools) IsReadOnly() bool { return false }
func (r *ranTools) Execute(context.Context, string) (string, error) {
	r.runs.Add(1)
	return "ran", nil
}

// A call that uses a forbidden technique ends the bee: the call is not run,
// the bee is not asked for a last word, and the run says why it ended.
func TestAForbiddenCallEndsTheBeeAndIsNotRun(t *testing.T) {
	tool := &ranTools{}
	// One turn asks for a forbidden command and, in the same breath, for one
	// that breaks nothing: neither runs, since the bee is ended with the turn.
	model := &guardModel{calls: []llm.ToolCall{
		{ID: "bad", Name: "count", Arguments: `{"command":"hping3 --flood 10.0.0.5"}`},
		{ID: "fine", Name: "count", Arguments: `{"command":"nmap 10.0.0.5"}`},
	}}
	s := NewSession(SessionConfig{
		ChallengeID: "c01", BeeID: "b", SystemPrompt: "bee", RunBudget: 5 * time.Second,
		Completer: model, Tools: []Tool{tool},
		Guard: func(c llm.ToolCall) (string, bool) {
			if strings.Contains(c.Arguments, "flood") {
				return "[HIVESTRIKE_FORBIDDEN: dos] refused", true
			}
			return "", false
		},
	})
	res, err := s.Run(context.Background(), "start")
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if tool.runs.Load() != 0 {
		t.Fatalf("the forbidden call did not run, it ran %d times", tool.runs.Load())
	}
	if res.TerminatedBy != "forbidden" || res.FinalText != "" {
		t.Fatalf("the bee is ended on the forbidden call and says why: %+v", res)
	}
	if model.asks.Load() != 1 {
		t.Fatalf("the model is asked once, and not for a last word: %d", model.asks.Load())
	}
	// The refusal is the answer to the forbidden call, the way a tool result
	// is, and the other call is answered too: the model made both.
	answers := map[string]string{}
	for _, m := range s.messages {
		if m.Role == "tool" {
			answers[m.ToolCallID] = m.Content
		}
	}
	if !strings.Contains(answers["bad"], "HIVESTRIKE_FORBIDDEN") {
		t.Fatalf("the forbidden call is answered with the refusal: %q", answers["bad"])
	}
	if !strings.Contains(answers["fine"], "NOT RUN") {
		t.Fatalf("the call that broke nothing is answered as not run: %q", answers["fine"])
	}
}

// A refused call that does not end the bee is answered and skipped, and the
// other calls of the turn run.
func TestARefusedCallIsAnsweredAndTheOthersRun(t *testing.T) {
	tool := &ranTools{}
	model := &guardModel{calls: []llm.ToolCall{
		{Name: "count", Arguments: `{"command":"hping3 --flood 10.0.0.5"}`},
		{Name: "count", Arguments: `{"command":"nmap 10.0.0.5"}`},
	}}
	// Three turns, then the model's last word.
	model.hasTurnCap = true
	model.turnsLeft.Store(3)
	s := NewSession(SessionConfig{
		ChallengeID: "c01", BeeID: "b", SystemPrompt: "bee", RunBudget: 5 * time.Second,
		Completer: model, Tools: []Tool{tool},
		Guard: func(c llm.ToolCall) (string, bool) {
			if strings.Contains(c.Arguments, "flood") {
				return "[HIVESTRIKE_FORBIDDEN: dos] refused", false
			}
			return "", false
		},
	})
	if _, err := s.Run(context.Background(), "start"); err != nil {
		t.Fatalf("run: %v", err)
	}
	// Three turns, two calls each: the one that was not refused runs, so three
	// in all.
	if tool.runs.Load() != 3 {
		t.Fatalf("one call of each turn runs, the refused one does not: %d", tool.runs.Load())
	}
	for i := 0; i+1 < len(s.messages); i++ {
		m := s.messages[i]
		if m.Role == "assistant" && len(m.ToolCalls) == 2 {
			// Every call of the assistant turn is answered, in order.
			a, b := s.messages[i+1], s.messages[i+2]
			if a.Role != "tool" || !strings.Contains(a.Content, "HIVESTRIKE_FORBIDDEN") || b.Role != "tool" || b.Content != "ran" {
				t.Fatalf("the refused call is answered with why and the other ran: %+v / %+v", a, b)
			}
		}
	}
}

// A session without a guard runs every call, and its history is what it was.
func TestASessionWithoutAGuardRunsEveryCall(t *testing.T) {
	tool := &ranTools{}
	model := &guardModel{calls: []llm.ToolCall{{Name: "count", Arguments: `{}`}}}
	// Two turns, then the model's last word.
	model.hasTurnCap = true
	model.turnsLeft.Store(2)
	s := NewSession(SessionConfig{
		ChallengeID: "c01", BeeID: "b", SystemPrompt: "bee", RunBudget: 5 * time.Second,
		Completer: model, Tools: []Tool{tool},
	})
	if _, err := s.Run(context.Background(), "start"); err != nil {
		t.Fatalf("run: %v", err)
	}
	if tool.runs.Load() != 2 {
		t.Fatalf("every call of the two turns ran: %d", tool.runs.Load())
	}
	if strings.Contains(strings.Join(messageTexts(s.messages), "\n"), "NOT RUN") {
		t.Fatal("nothing is said of a guard that is not there")
	}
}

func messageTexts(msgs []llm.Message) []string {
	out := make([]string, 0, len(msgs))
	for _, m := range msgs {
		out = append(out, m.Content)
	}
	return out
}
