package runtime

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/llsforset/blacklance/internal/llm"
)

type mockCompleter struct {
	turns atomic.Int32
}

func (m *mockCompleter) Complete(ctx context.Context, req llm.CompletionRequest) (*llm.CompletionResponse, error) {
	n := m.turns.Add(1)
	for _, msg := range req.Messages {
		if strings.Contains(msg.Content, "PIVOT_NOW") {
			return &llm.CompletionResponse{Content: `{"status":"concluded","summary":"pivoted successfully"}`, FinishReason: "stop"}, nil
		}
		if strings.Contains(msg.Content, "BUDGET EXHAUSTED") {
			return &llm.CompletionResponse{Content: `{"status":"concluded","summary":"budget wrap"}`, FinishReason: "stop"}, nil
		}
	}
	if n <= 3 {
		return &llm.CompletionResponse{
			ToolCalls: []llm.ToolCall{{ID: "tc1", Name: "echo_tool", Arguments: `{"text":"probe"}`}},
		}, nil
	}
	return &llm.CompletionResponse{Content: `{"status":"concluded","summary":"done"}`, FinishReason: "stop"}, nil
}

type echoTool struct{}

func (echoTool) Def() llm.ToolDef {
	return llm.ToolDef{Name: "echo_tool", Description: "echo", Parameters: map[string]any{"type": "object"}}
}
func (echoTool) IsReadOnly() bool { return true }
func (echoTool) Execute(ctx context.Context, args string) (string, error) {
	var in struct{ Text string }
	_ = json.Unmarshal([]byte(args), &in)
	return "echo:" + in.Text, nil
}

func TestSessionSteerAndTimeoutConclude(t *testing.T) {
	s := NewSession(SessionConfig{
		ChallengeID:    "c01",
		OperatorID:     "blitz-1",
		Tier:           "fast",
		SystemPrompt:   "You are a test operator.",
		RunBudget:      5 * time.Second,
		ConcludeBudget: 2 * time.Second,
		Completer:      &mockCompleter{},
		Tools:          []Tool{echoTool{}},
		TranscriptPath: t.TempDir() + "/tx.jsonl",
	})

	s.Steer("PIVOT_NOW: stop probing /login and inspect /debug")
	res, err := s.Run(context.Background(), "start")
	if err != nil {
		t.Fatalf("Run failed: %v", err)
	}
	if !strings.Contains(res.FinalText, "pivoted successfully") {
		t.Fatalf("expected steer to redirect model, got: %+v", res)
	}
}

type toolLoop struct{}

func (toolLoop) Complete(_ context.Context, req llm.CompletionRequest) (*llm.CompletionResponse, error) {
	for _, msg := range req.Messages {
		if strings.Contains(msg.Content, "BUDGET EXHAUSTED") {
			return &llm.CompletionResponse{Content: `{"status":"concluded","summary":"budget wrap"}`, FinishReason: "stop"}, nil
		}
	}
	return &llm.CompletionResponse{
		ToolCalls: []llm.ToolCall{{ID: "tc1", Name: "echo_tool", Arguments: `{"text":"probe"}`}},
	}, nil
}

type slowEcho struct{}

func (slowEcho) Def() llm.ToolDef { return echoTool{}.Def() }
func (slowEcho) IsReadOnly() bool { return true }
func (slowEcho) Execute(ctx context.Context, args string) (string, error) {
	select {
	case <-ctx.Done():
		return "cancelled", nil
	case <-time.After(30 * time.Millisecond):
	}
	return echoTool{}.Execute(ctx, args)
}

func TestBudgetExhaustedConcludesAndCancelDoesNot(t *testing.T) {
	s := NewSession(SessionConfig{
		ChallengeID:    "c01",
		OperatorID:     "blitz-1",
		Tier:           "fast",
		SystemPrompt:   "operator",
		RunBudget:      50 * time.Millisecond,
		ConcludeBudget: time.Second,
		Completer:      toolLoop{},
		Tools:          []Tool{slowEcho{}},
	})
	res, err := s.Run(context.Background(), "start")
	if err != nil {
		t.Fatalf("budget run: %v", err)
	}
	if !res.TimedOut || !res.Concluded || !strings.Contains(res.FinalText, "budget wrap") {
		t.Fatalf("expected timeout conclude, got %+v", res)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	cancelled := NewSession(SessionConfig{
		ChallengeID:  "c01",
		OperatorID:   "blitz-1",
		SystemPrompt: "operator",
		RunBudget:    time.Second,
		Completer:    &mockCompleter{},
		Tools:        []Tool{echoTool{}},
	})
	res, err = cancelled.Run(ctx, "start")
	if err == nil || res.Concluded || res.TerminatedBy != "cancelled" {
		t.Fatalf("parent cancel must skip conclude, got %+v err=%v", res, err)
	}
}

func TestBashStripsSecretsAndJailsReadFile(t *testing.T) {
	t.Setenv("ARENA_TOKEN", "super-secret-token")
	dir := t.TempDir()
	tool := NewBashTool(dir, "", "", nil, "c01", nil)
	out, err := tool.Execute(context.Background(), `{"command":"printf %s \"$ARENA_TOKEN\""}`)
	if err != nil {
		t.Fatalf("echo: %v", err)
	}
	if strings.Contains(out, "super-secret-token") {
		t.Fatalf("bash inherited secret: %q", out)
	}
	_ = os.WriteFile(dir+"/note.txt", []byte("hello-file"), 0o644)
	readOut, err := NewReadFileTool(dir).Execute(context.Background(), `{"path":"note.txt"}`)
	if err != nil || !strings.Contains(readOut, "hello-file") {
		t.Fatalf("read workspace: %q err=%v", readOut, err)
	}
	denied, err := NewReadFileTool(dir).Execute(context.Background(), `{"path":"/etc/passwd"}`)
	if err != nil || !strings.Contains(denied, "read rejected") {
		t.Fatalf("expected path jail, got %q err=%v", denied, err)
	}
}

// inboxCompleter asks for one tool call on its first two turns and answers on
// the third. It notes the last user message of every request, which is where
// an inbox text would stand.
type inboxCompleter struct {
	lastUser []string
}

func (c *inboxCompleter) Complete(_ context.Context, req llm.CompletionRequest) (*llm.CompletionResponse, error) {
	for i := len(req.Messages) - 1; i >= 0; i-- {
		if req.Messages[i].Role == "user" {
			c.lastUser = append(c.lastUser, req.Messages[i].Content)
			break
		}
	}
	// The second turn is the one that carries an inbox text; it asks for the
	// tool that counts, so the test can tell whether that call ran.
	if len(c.lastUser) <= 2 {
		tool := "echo_tool"
		if len(c.lastUser) == 2 {
			tool = "room_count"
		}
		return &llm.CompletionResponse{ToolCalls: []llm.ToolCall{{ID: "tc", Name: tool, Arguments: `{"text":"step"}`}}}, nil
	}
	return &llm.CompletionResponse{Content: `{"status":"done"}`, FinishReason: "stop"}, nil
}

// roomCountingTool is a writing tool: its calls are never run in parallel and so
// cannot be reordered. It counts how often it ran.
type roomCountingTool struct{ runs atomic.Int32 }

func (*roomCountingTool) Def() llm.ToolDef {
	return llm.ToolDef{Name: "room_count", Description: "count", Parameters: map[string]any{"type": "object"}}
}
func (*roomCountingTool) IsReadOnly() bool { return false }
func (c *roomCountingTool) Execute(context.Context, string) (string, error) {
	c.runs.Add(1)
	return "counted", nil
}

// The inbox is read before every model call. What it hands over is appended as
// a user message and the tool calls of that turn still run: an answer from the
// discussion room must reach a working operator without interrupting it.
func TestInboxIsHandedOverBeforeEachModelCallWithoutSkippingTools(t *testing.T) {
	model := &inboxCompleter{}
	counted := &roomCountingTool{}
	// The room has one line before the second call and nothing after it.
	msgs := []string{"", "ANSWER TO YOUR REQUEST: quote the username"}
	inbox := func() string {
		if len(model.lastUser) >= len(msgs) {
			return ""
		}
		return msgs[len(model.lastUser)]
	}
	s := NewSession(SessionConfig{
		ChallengeID: "c01", OperatorID: "b", SystemPrompt: "operator",
		RunBudget: 5 * time.Second, Completer: model,
		Tools: []Tool{echoTool{}, counted},
		Inbox: inbox,
	})
	res, err := s.Run(context.Background(), "start")
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	// Three model calls: the mission alone, mission + inbox, mission + inbox.
	if len(model.lastUser) != 3 {
		t.Fatalf("three model calls expected, got %d: %q", len(model.lastUser), model.lastUser)
	}
	if res.Turns != 3 {
		t.Fatalf("the operator must go on working: %+v", res)
	}
	// Both tool calls ran: the inbox text did not skip them, the way a steer
	// would have.
	if counted.runs.Load() != 1 {
		t.Fatalf("the tool call of the turn that carried the inbox text must still run, it ran %d times", counted.runs.Load())
	}
	for i, content := range model.lastUser {
		t.Logf("call %d last user message: %q", i+1, content)
	}
	// The text is the last user message of the request made right after it
	// arrived, and it stays in the history of the request after that.
	if model.lastUser[1] != "ANSWER TO YOUR REQUEST: quote the username" || model.lastUser[2] != model.lastUser[1] {
		t.Fatalf("the inbox text must reach the model from the call after it arrived: %q", model.lastUser)
	}
	// It was handed over once: a line is not told to the same operator twice.
	if model.lastUser[0] != "start" {
		t.Fatalf("the first call must carry the mission alone: %q", model.lastUser)
	}
	var seen int
	for _, m := range s.messages {
		if strings.Contains(m.Content, "ANSWER TO YOUR REQUEST") {
			seen++
		}
	}
	if seen != 1 {
		t.Fatalf("the inbox text must be in the history exactly once, it is there %d times", seen)
	}
}

// A operator that ran out of time is asked for its last report. What that report
// is to hold may be more than the runtime knows: the one that runs the operator
// may have more to ask of it, such as where it is stuck and what it advises
// as the next step. ConcludeNote is that, and it reaches the model with the
// request for the report.
type notingCompleter struct {
	last string
}

// The first answer asks for the slow tool, so that the operator spends its time;
// the answer to the request for the last report is an empty report.
func (c *notingCompleter) Complete(_ context.Context, req llm.CompletionRequest) (*llm.CompletionResponse, error) {
	c.last = req.Messages[len(req.Messages)-1].Content
	if !strings.Contains(c.last, "BUDGET EXHAUSTED") {
		return &llm.CompletionResponse{ToolCalls: []llm.ToolCall{{ID: "tc1", Name: "echo_tool", Arguments: `{"text":"probe"}`}}}, nil
	}
	return &llm.CompletionResponse{Content: `{}`, FinishReason: "stop"}, nil
}

func TestTheLastWordsAskedOfAOperatorAreThoseTheRunnerAsks(t *testing.T) {
	c := &notingCompleter{}
	s := NewSession(SessionConfig{
		ChallengeID: "c01", OperatorID: "blitz-1", Tier: "fast", SystemPrompt: "operator",
		RunBudget: 10 * time.Millisecond, ConcludeBudget: time.Second, Completer: c,
		Tools:        []Tool{slowEcho{}},
		ConcludeNote: "Say too where you are stuck.",
	})
	if _, err := s.Run(context.Background(), "start"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(c.last, "Say too where you are stuck.") || !strings.Contains(c.last, "BUDGET EXHAUSTED") {
		t.Fatalf("the request for the last report does not carry what the runner asks:\n%s", c.last)
	}
	// With no note the request is what it was.
	c = &notingCompleter{}
	s = NewSession(SessionConfig{
		ChallengeID: "c01", OperatorID: "blitz-1", Tier: "fast", SystemPrompt: "operator",
		RunBudget: 10 * time.Millisecond, ConcludeBudget: time.Second, Completer: c,
		Tools: []Tool{slowEcho{}},
	})
	if _, err := s.Run(context.Background(), "start"); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(c.last, "stuck") {
		t.Fatalf("with no note the runtime asks nothing of its own:\n%s", c.last)
	}
}

type prefixAuditCompleter struct {
	reqs []llm.CompletionRequest
}

func (p *prefixAuditCompleter) Complete(_ context.Context, req llm.CompletionRequest) (*llm.CompletionResponse, error) {
	cp := req
	cp.Messages = append([]llm.Message(nil), req.Messages...)
	cp.Tools = append([]llm.ToolDef(nil), req.Tools...)
	p.reqs = append(p.reqs, cp)
	last := req.Messages[len(req.Messages)-1].Content
	if strings.Contains(last, "BUDGET EXHAUSTED") {
		return &llm.CompletionResponse{Content: `{"status":"concluded"}`, FinishReason: "stop"}, nil
	}
	return &llm.CompletionResponse{
		Reasoning: "deep thinking chain",
		ToolCalls: []llm.ToolCall{{ID: "tc_1", Name: "echo_tool", Arguments: `{"text":"step"}`}},
	}, nil
}

func TestThinkingPrefixCacheKeepsLastUserAtIndex1AndPreservesToolsOnConclude(t *testing.T) {
	comp := &prefixAuditCompleter{}
	inboxCalls := 0
	s := NewSession(SessionConfig{
		ChallengeID:         "c-cache",
		OperatorID:          "striker-1",
		Tier:                "code",
		SystemPrompt:        "system-prompt",
		RunBudget:           10 * time.Second,
		ConcludeBudget:      2 * time.Second,
		MaxTurns:            10,
		CheckpointEvery:     2,
		PreConcludeNote:     "[PRE-CONCLUDE FLUSH]",
		ThinkingPrefixCache: true,
		PreserveToolPrefix:  true,
		Completer:           comp,
		Tools:               []Tool{echoTool{}},
		Inbox: func() string {
			inboxCalls++
			if inboxCalls == 2 {
				return "[BLACKBOARD] sibling found /api/internal"
			}
			return ""
		},
	})
	res, err := s.Run(context.Background(), "mission-start")
	if err != nil || !res.Concluded {
		t.Fatalf("expected concluded run, got res=%+v err=%v", res, err)
	}
	if len(comp.reqs) != 11 {
		t.Fatalf("expected 10 tool turns + 1 conclude call = 11 requests, got %d", len(comp.reqs))
	}
	sawInbox, sawPreConclude, sawCheckpoint := false, false, false
	for idx, r := range comp.reqs {
		for mi, m := range r.Messages {
			if m.Role == "user" && mi != 1 {
				t.Fatalf("request %d inserted mid-trajectory role=user at index %d (destroys DeepSeek thinking KV-cache): %+v", idx, mi, m)
			}
			if strings.Contains(m.Content, "sibling found /api/internal") {
				sawInbox = true
			}
			if strings.Contains(m.Content, "[PRE-CONCLUDE FLUSH]") {
				sawPreConclude = true
			}
			if strings.Contains(m.Content, "[HYPOTHESIS CHECKPOINT]") {
				sawCheckpoint = true
			}
		}
		if len(r.Tools) == 0 {
			t.Fatalf("request %d dropped Tools definition (breaks token #0 prefix cache)", idx)
		}
	}
	concludeReq := comp.reqs[len(comp.reqs)-1]
	if concludeReq.ToolChoice != "none" {
		t.Fatalf("expected conclude request ToolChoice=none, got %q", concludeReq.ToolChoice)
	}
	if !sawInbox || !sawPreConclude || !sawCheckpoint {
		t.Fatalf("missing mid-turn notes in tool results: inbox=%v preConclude=%v checkpoint=%v", sawInbox, sawPreConclude, sawCheckpoint)
	}
}
