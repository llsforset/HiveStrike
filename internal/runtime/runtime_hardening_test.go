package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/llsforset/blacklance/internal/config"
	"github.com/llsforset/blacklance/internal/llm"
)

// recordingCompleter answers with tool calls until it has seen `stopAfter` of
// them, then with a final JSON object. It remembers the shape of every request.
type recordingCompleter struct {
	mu        sync.Mutex
	calls     []requestShape
	stopAfter int
	payload   string
}

type requestShape struct {
	msgs      int
	mission   bool
	summaries []int
}

func (c *recordingCompleter) Complete(_ context.Context, req llm.CompletionRequest) (*llm.CompletionResponse, error) {
	shape := requestShape{msgs: len(req.Messages)}
	concluding := false
	for _, m := range req.Messages {
		if strings.Contains(m.Content, "MISSION-MARKER") {
			shape.mission = true
		}
		if strings.HasPrefix(m.Content, summaryHeader) {
			shape.summaries = append(shape.summaries, len([]rune(m.Content)))
		}
		if strings.Contains(m.Content, "BUDGET EXHAUSTED") {
			concluding = true
		}
	}
	c.mu.Lock()
	c.calls = append(c.calls, shape)
	n := len(c.calls)
	c.mu.Unlock()
	if concluding || n > c.stopAfter {
		return &llm.CompletionResponse{Content: `{"done":true}`, FinishReason: "stop"}, nil
	}
	return &llm.CompletionResponse{
		ToolCalls: []llm.ToolCall{{ID: "tc" + time.Now().Format("150405.000000000"), Name: "echo_tool", Arguments: `{"text":"` + c.payload + `"}`}},
	}, nil
}

func (c *recordingCompleter) last() requestShape {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.calls[len(c.calls)-1]
}

// validatePairing rejects a history in which a tool result lost the assistant
// message that requested it: gateways refuse such a request outright.
func validatePairing(t *testing.T, msgs []llm.Message) {
	t.Helper()
	pending := map[string]bool{}
	for i, m := range msgs {
		switch m.Role {
		case "assistant":
			pending = map[string]bool{}
			for _, tc := range m.ToolCalls {
				pending[tc.ID] = true
			}
		case "tool":
			if !pending[m.ToolCallID] {
				t.Fatalf("message %d is a tool result without its request: %q", i, m.Content)
			}
			delete(pending, m.ToolCallID)
		default:
			pending = map[string]bool{}
		}
	}
}

func TestHistoryStaysIntactWhileContextIsSmall(t *testing.T) {
	rc := &recordingCompleter{stopAfter: 30, payload: "x"}
	s := NewSession(SessionConfig{
		ChallengeID: "c01", OperatorID: "b", Tier: "code", SystemPrompt: "operator",
		RunBudget: 20 * time.Second, Completer: rc, Tools: []Tool{echoTool{}},
	})
	if _, err := s.Run(context.Background(), "MISSION-MARKER solve it"); err != nil {
		t.Fatal(err)
	}
	if last := rc.last(); !last.mission || len(last.summaries) != 0 || last.msgs < 60 {
		t.Fatalf("a small context must never be compacted: %+v", last)
	}
	validatePairing(t, s.messages)
}

func TestCompactionKeepsMissionAndPairsTools(t *testing.T) {
	rc := &recordingCompleter{stopAfter: 40, payload: strings.Repeat("data ", 300)}
	s := NewSession(SessionConfig{
		ChallengeID: "c01", OperatorID: "b", Tier: "code", SystemPrompt: "operator",
		RunBudget: 20 * time.Second, ContextWindow: 1500, Completer: rc, Tools: []Tool{echoTool{}},
	})
	if _, err := s.Run(context.Background(), "MISSION-MARKER solve it"); err != nil {
		t.Fatal(err)
	}
	rc.mu.Lock()
	calls := append([]requestShape(nil), rc.calls...)
	rc.mu.Unlock()
	compactions := 0
	for _, c := range calls {
		if !c.mission {
			t.Fatalf("the mission prompt disappeared from a request: %+v", c)
		}
		if len(c.summaries) > 1 {
			t.Fatalf("more than one summary block in a request: %+v", c)
		}
		if c.msgs > 14 {
			t.Fatalf("history grew past mission + summary + tail: %d messages", c.msgs)
		}
	}
	last := calls[len(calls)-1]
	if len(last.summaries) == 0 {
		t.Fatalf("expected a summary after 40 large turns, calls=%+v", calls)
	}
	if compactions = len(last.summaries); last.summaries[0] <= 400 {
		t.Fatalf("the carried summary was cut back instead of accumulating: %d runes", last.summaries[0])
	}
	validatePairing(t, s.messages)
	for i, m := range s.messages {
		if strings.HasPrefix(m.Content, summaryHeader) && i+1 < len(s.messages) && s.messages[i+1].Role == "tool" {
			t.Fatalf("the kept tail opens on an orphan tool result")
		}
	}
	if s.messages[0].Role != "system" || !strings.Contains(s.messages[1].Content, "MISSION-MARKER") {
		t.Fatalf("system prompt and mission must head the history")
	}
	_ = compactions
}

// A turn is an assistant message with the results of every tool it called.
// Eight messages are only two such turns for a operator that calls three tools at
// once, and the contract keeps four.
func TestCompactionKeepsFourWholeRounds(t *testing.T) {
	payload := strings.Repeat("data ", 100)
	countTurns := func(msgs []llm.Message) int {
		n := 0
		for _, m := range msgs {
			if m.Role == "assistant" {
				n++
			}
		}
		return n
	}
	// turns that follow the summary, for every request that carries one
	var tails []int
	c := CompleterFunc(func(_ context.Context, req llm.CompletionRequest) (*llm.CompletionResponse, error) {
		summary := -1
		for i, m := range req.Messages {
			if strings.HasPrefix(m.Content, summaryHeader) {
				summary = i
			}
		}
		if summary >= 0 {
			if req.Messages[summary+1].Role == "tool" {
				t.Errorf("a request opens its tail on a tool result without its request")
			}
			tails = append(tails, countTurns(req.Messages[summary+1:]))
		}
		if n := countTurns(req.Messages); n >= 30 {
			return &llm.CompletionResponse{Content: `{"done":true}`, FinishReason: "stop"}, nil
		}
		var calls []llm.ToolCall
		for i := 0; i < 3; i++ {
			calls = append(calls, llm.ToolCall{ID: fmt.Sprintf("tc%d-%d", countTurns(req.Messages), i), Name: "echo_tool", Arguments: `{"text":"` + payload + `"}`})
		}
		return &llm.CompletionResponse{ToolCalls: calls}, nil
	})
	s := NewSession(SessionConfig{
		ChallengeID: "c01", OperatorID: "b", Tier: "code", SystemPrompt: "operator",
		RunBudget: 20 * time.Second, ContextWindow: 16000, Completer: c, Tools: []Tool{echoTool{}},
	})
	if _, err := s.Run(context.Background(), "MISSION-MARKER solve it"); err != nil {
		t.Fatal(err)
	}
	if len(tails) == 0 {
		t.Fatal("expected the history to be compacted")
	}
	// The first request after a compaction carries exactly four turns; the
	// ones after it carry more, until the next compaction.
	smallest, largest := tails[0], tails[0]
	for _, n := range tails[1:] {
		smallest, largest = min(smallest, n), max(largest, n)
	}
	if smallest != compactRounds {
		t.Fatalf("after a compaction the tail holds %d turns, want %d (requests with a summary: %d, largest tail %d)",
			smallest, compactRounds, len(tails), largest)
	}
	validatePairing(t, s.messages)
	if s.messages[0].Role != "system" || !strings.Contains(s.messages[1].Content, "MISSION-MARKER") {
		t.Fatal("system prompt and mission must head the history")
	}
}

// Turns of single messages must still keep the last compactTail messages: four
// one-message turns would be a smaller tail than before.
func TestRoundStartNeverKeepsFewerThanTheTail(t *testing.T) {
	s := &Session{messages: []llm.Message{
		{Role: "system"}, {Role: "user", Content: "mission"},
		{Role: "assistant"}, {Role: "tool"}, {Role: "assistant"}, {Role: "tool"},
		{Role: "assistant"}, {Role: "tool"}, {Role: "assistant"}, {Role: "tool"},
		{Role: "assistant"}, {Role: "tool"},
	}}
	if got := s.roundStart(2); got != 4 {
		t.Fatalf("roundStart = %d, want the last %d messages from index 4", got, compactTail)
	}
	s.messages = append(s.messages, llm.Message{Role: "assistant"}, llm.Message{Role: "tool"})
	if got := s.roundStart(2); got != 6 {
		t.Fatalf("roundStart = %d, want the last four turns from index 6", got)
	}
	// Four turns of four messages are sixteen, and all sixteen stay.
	wide := []llm.Message{{Role: "system"}, {Role: "user"}}
	for i := 0; i < 4; i++ {
		wide = append(wide, llm.Message{Role: "assistant"}, llm.Message{Role: "tool"}, llm.Message{Role: "tool"}, llm.Message{Role: "tool"})
	}
	s.messages = wide
	if got := s.roundStart(2); got != 2 {
		t.Fatalf("roundStart = %d, want all four turns from index 2", got)
	}
}

func looksLikeFinalJSON(text string) bool {
	start, end := strings.IndexByte(text, '{'), strings.LastIndexByte(text, '}')
	if start < 0 || end <= start {
		return false
	}
	var probe map[string]any
	return json.Unmarshal([]byte(text[start:end+1]), &probe) == nil
}

func TestChatterIsNudgedBackToWork(t *testing.T) {
	var turns atomic.Int32
	c := CompleterFunc(func(_ context.Context, req llm.CompletionRequest) (*llm.CompletionResponse, error) {
		if turns.Add(1) <= 2 {
			return &llm.CompletionResponse{Content: "Let me think about the plan first. I would start by..."}, nil
		}
		return &llm.CompletionResponse{Content: `{"track":"web","difficulty":"easy"}`}, nil
	})
	s := NewSession(SessionConfig{
		ChallengeID: "c01", OperatorID: "scout", Tier: "fast", SystemPrompt: "operator",
		RunBudget: 5 * time.Second, Completer: c, IsFinalText: looksLikeFinalJSON,
	})
	res, err := s.Run(context.Background(), "go")
	if err != nil {
		t.Fatal(err)
	}
	if res.Nudges != 2 || res.TerminatedBy != "completed" || !strings.Contains(res.FinalText, `"track"`) {
		t.Fatalf("two nudges then the final JSON expected, got %+v", res)
	}
	if turns.Load() != 3 {
		t.Fatalf("want 3 model calls, got %d", turns.Load())
	}
}

func TestChatterStopsAfterMaxNudges(t *testing.T) {
	c := CompleterFunc(func(context.Context, llm.CompletionRequest) (*llm.CompletionResponse, error) {
		return &llm.CompletionResponse{Content: "still thinking out loud"}, nil
	})
	s := NewSession(SessionConfig{
		ChallengeID: "c01", OperatorID: "b", Tier: "fast", SystemPrompt: "operator",
		RunBudget: 5 * time.Second, Completer: c, IsFinalText: looksLikeFinalJSON,
	})
	res, err := s.Run(context.Background(), "go")
	if err != nil || res.Nudges != maxNudges || res.TerminatedBy != "completed" {
		t.Fatalf("a operator that keeps chatting ends after %d nudges: %+v err=%v", maxNudges, res, err)
	}
}

// A operator that spends its time still hands over a summary: the model is asked
// for its last word without its tools, and the leads it found reach the board.
// A operator is bound by its time alone (TestAOperatorIsBoundByTimeAlone); this is the
// other half of that change, that the time ending a operator is not a silent one.
func TestAOperatorOutOfTimeStillConcludes(t *testing.T) {
	c := CompleterFunc(func(_ context.Context, req llm.CompletionRequest) (*llm.CompletionResponse, error) {
		for _, m := range req.Messages {
			if strings.Contains(m.Content, "BUDGET EXHAUSTED") {
				if len(req.Tools) != 0 {
					t.Fatalf("execution tools must be withdrawn in the conclude phase")
				}
				return &llm.CompletionResponse{Content: `{"facts":[]}`}, nil
			}
		}
		return &llm.CompletionResponse{ToolCalls: []llm.ToolCall{{ID: "x", Name: "echo_tool", Arguments: `{"text":"p"}`}}}, nil
	})
	s := NewSession(SessionConfig{
		ChallengeID: "c01", OperatorID: "b", Tier: "code", SystemPrompt: "operator",
		RunBudget: 60 * time.Millisecond, ConcludeBudget: time.Second, Completer: c, Tools: []Tool{echoTool{}},
	})
	res, err := s.Run(context.Background(), "go")
	if err != nil || !res.Concluded || res.TerminatedBy != "timeout_concluded" || res.Turns < 1 {
		t.Fatalf("running out of time must still hand over a summary: %+v err=%v", res, err)
	}
}

func TestBashTimeoutClamp(t *testing.T) {
	cases := map[int]time.Duration{0: defaultBashTimeout, -5: defaultBashTimeout, 30: 30 * time.Second, 180: 180 * time.Second, 600: maxBashTimeout}
	for in, want := range cases {
		if got := bashTimeout(in); got != want {
			t.Errorf("bashTimeout(%d) = %s, want %s", in, got, want)
		}
	}
}

func TestScopedEnvCarriesOnlyTheAllowlist(t *testing.T) {
	t.Setenv("ARENA_TOKEN", "super-secret-token")
	// The TSecBench platform issues its token under its own name.
	t.Setenv("BENCHMARK_TOKEN", "00000000-0000-4000-8000-0000000000ff")
	t.Setenv("BENCHMARK_BASE_URL", "https://tsec.example/api")
	t.Setenv("SOME_MODEL_KEY", "sk-leak")
	t.Setenv("HOME", "/root")
	t.Setenv("PLAYWRIGHT_BROWSERS_PATH", "/opt/ms-playwright")
	env := strings.Join(ScopedEnv("/data/workspaces/c1", "http://127.0.0.1:18888", "socks5://127.0.0.1:20000"), "\n")
	for _, forbidden := range []string{
		"super-secret-token", "sk-leak", "ARENA_TOKEN", "SOME_MODEL_KEY", "HOME=/root",
		"00000000-0000-4000-8000-0000000000ff", "BENCHMARK_TOKEN", "BENCHMARK_BASE_URL", "tsec.example",
	} {
		if strings.Contains(env, forbidden) {
			t.Fatalf("operator environment leaked %q:\n%s", forbidden, env)
		}
	}
	for _, wanted := range []string{"HOME=/data/workspaces/c1", "NO_PROXY=localhost,127.0.0.1,::1", "http_proxy=http://127.0.0.1:18888", "ALL_PROXY=socks5://127.0.0.1:20000", "PLAYWRIGHT_BROWSERS_PATH=/opt/ms-playwright"} {
		if !strings.Contains(env, wanted) {
			t.Fatalf("operator environment is missing %q:\n%s", wanted, env)
		}
	}
}

func TestReadFileRefusesSymlinkEscape(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	secret := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(secret, []byte("TOP SECRET"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "innocent.txt")
	if err := os.Symlink(secret, link); err != nil {
		t.Fatal(err)
	}
	tool := NewReadFileTool(root)
	out, err := tool.Execute(context.Background(), `{"path":"innocent.txt"}`)
	if err != nil || strings.Contains(out, "TOP SECRET") {
		t.Fatalf("a symlink out of the workspace must be refused, got %q err=%v", out, err)
	}
	if pathAllowed(filepath.Join(root, "new", "file.txt"), []string{root}) != true {
		t.Fatalf("a new file inside the workspace must be allowed")
	}
}

func TestBackgroundProcessesDieWithTheChallenge(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	reg := NewBackgroundRegistry(ctx, "c01", t.TempDir(), "", "", nil, nil)
	tools := reg.Tools()
	if _, err := tools[0].Execute(ctx, `{"name":"sleeper","command":"sleep 60"}`); err != nil {
		t.Fatal(err)
	}
	reg.mu.Lock()
	p := reg.procs["sleeper"]
	reg.mu.Unlock()
	if p == nil || p.cmd.Process == nil {
		t.Fatalf("process was not registered")
	}
	if out, err := tools[0].Execute(ctx, `{"name":"bad name!","command":"sleep 1"}`); err != nil || !strings.Contains(out, "invalid process name") {
		t.Fatalf("a process name must be validated before it becomes a file name, got %q err=%v", out, err)
	}
	cancel()
	select {
	case <-p.done:
	case <-time.After(5 * time.Second):
		t.Fatalf("background process survived the challenge cancel")
	}
	reg.mu.Lock()
	_, stillRegistered := reg.procs["sleeper"]
	reg.mu.Unlock()
	if stillRegistered {
		t.Fatalf("a killed process must leave the registry")
	}
}

func TestBackgroundLogCanBeReadWhileWritten(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	reg := NewBackgroundRegistry(ctx, "c01", t.TempDir(), "", "", nil, nil)
	tools := reg.Tools()
	if _, err := tools[0].Execute(ctx, `{"name":"flood","command":"yes 012345678901234567890123456789 | head -c 300000"}`); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(800 * time.Millisecond)
	reads := 0
	for time.Now().Before(deadline) {
		if _, err := tools[1].Execute(ctx, `{"name":"flood"}`); err != nil {
			t.Fatal(err)
		}
		reads++
	}
	if reads == 0 {
		t.Fatalf("expected concurrent log reads")
	}
}

// countingTool counts how often it ran.
type countingTool struct {
	echoTool
	runs *int
}

func (c countingTool) Execute(ctx context.Context, args string) (string, error) {
	*c.runs++
	return c.echoTool.Execute(ctx, args)
}

// A real gateway drops a stream now and then over a long day. The router does
// not replay a stream that had started, so the kernel sends the request again
// itself: nothing had been executed, and the operator goes on instead of ending.
func TestStreamThatBreaksAfterItStartedIsSentAgain(t *testing.T) {
	old := lostAnswerPause
	lostAnswerPause = 5 * time.Millisecond
	defer func() { lostAnswerPause = old }()

	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		if calls.Add(1) <= 2 {
			_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"partial answer\"}}]}\n\n"))
			return // the connection closes after the stream had started
		}
		_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"{\\\"done\\\":true}\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n"))
	}))
	defer srv.Close()
	router := llm.NewRouter([]config.ModelProfile{{ID: "m", Tier: "fast", Model: "x", BaseURL: srv.URL}}, nil)
	s := NewSession(SessionConfig{
		ChallengeID: "c01", OperatorID: "b", Tier: "fast", SystemPrompt: "operator",
		RunBudget: 20 * time.Second, Completer: router, Tools: []Tool{echoTool{}},
		IsFinalText: looksLikeFinalJSON,
	})
	res, err := s.Run(context.Background(), "solve it")
	if err != nil {
		t.Fatalf("the operator ended on two dropped streams: %v", err)
	}
	if res.FinalText != `{"done":true}` || res.Turns != 1 || res.LostAnswers != 2 || calls.Load() != 3 {
		t.Fatalf("res=%+v calls=%d", res, calls.Load())
	}
	// A lost answer leaves nothing behind in the history that is sent next.
	validatePairing(t, s.messages)
	for _, m := range s.messages {
		if strings.Contains(m.Content, "partial answer") {
			t.Fatal("a lost answer must not stay in the history")
		}
	}
}

// When every profile is out of quota there is nothing to send again.
func TestRefusalToServeIsNotSentAgain(t *testing.T) {
	var calls atomic.Int32
	c := CompleterFunc(func(context.Context, llm.CompletionRequest) (*llm.CompletionResponse, error) {
		calls.Add(1)
		return nil, fmt.Errorf("%w: quota", llm.ErrExhausted)
	})
	s := NewSession(SessionConfig{ChallengeID: "c01", OperatorID: "b", Tier: "fast", RunBudget: 5 * time.Second, Completer: c})
	if _, err := s.Run(context.Background(), "solve it"); !errors.Is(err, llm.ErrExhausted) {
		t.Fatalf("the error must reach the operator as it is: %v", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("the request was sent %d times", calls.Load())
	}
}

// max_tokens cuts a thinking model first: its reasoning counts as output. A
// cut-off answer is not executed, not kept as final, not kept in the history,
// and the model is asked to say less. The notice reaches it as a user message.
// Why the cut-off call is not kept is TestACutOffToolCallIsNotSentBackToTheGateway.
func TestTruncatedAnswerIsNotExecuted(t *testing.T) {
	var runs int
	c := CompleterFunc(func(_ context.Context, req llm.CompletionRequest) (*llm.CompletionResponse, error) {
		if len(req.Messages) > 2 {
			return &llm.CompletionResponse{Content: `{"done":true}`, FinishReason: "stop"}, nil
		}
		return &llm.CompletionResponse{
			Content:      "Let me run a very long comma",
			FinishReason: "length",
			ToolCalls:    []llm.ToolCall{{ID: "tc1", Name: "echo_tool", Arguments: `{"text":"cut off rig`}},
		}, nil
	})
	s := NewSession(SessionConfig{
		ChallengeID: "c01", OperatorID: "b", Tier: "code", SystemPrompt: "operator",
		RunBudget: 5 * time.Second, Completer: c,
		Tools: []Tool{countingTool{echoTool{}, &runs}}, IsFinalText: looksLikeFinalJSON,
	})
	res, err := s.Run(context.Background(), "solve it")
	if err != nil || res.FinalText != `{"done":true}` || res.Truncations != 1 {
		t.Fatalf("res=%+v err=%v", res, err)
	}
	if runs != 0 {
		t.Fatalf("a cut-off tool call ran %d times", runs)
	}
	validatePairing(t, s.messages)
	var told bool
	for i, m := range s.messages {
		if len(m.ToolCalls) > 0 && i > 1 {
			t.Fatalf("a cut-off answer stays out of the history, message %d holds tool calls: %+v", i, m.ToolCalls)
		}
		if m.Role == "user" && strings.Contains(m.Content, "[TRUNCATED]") {
			told = true
		}
	}
	if !told {
		t.Fatalf("the model must be told with the notice that its answer was cut off: %+v", s.messages)
	}

	// Without a tool call the notice goes to the model as a user message.
	s = NewSession(SessionConfig{ChallengeID: "c01", OperatorID: "b", Tier: "code", SystemPrompt: "operator",
		RunBudget: 5 * time.Second, Completer: CompleterFunc(func(_ context.Context, req llm.CompletionRequest) (*llm.CompletionResponse, error) {
			if len(req.Messages) > 3 {
				return &llm.CompletionResponse{Content: `{"done":true}`, FinishReason: "stop"}, nil
			}
			return &llm.CompletionResponse{Content: "thinking and thinking and", FinishReason: "length"}, nil
		}), IsFinalText: looksLikeFinalJSON})
	if res, err := s.Run(context.Background(), "solve it"); err != nil || res.FinalText != `{"done":true}` {
		t.Fatalf("res=%+v err=%v", res, err)
	}
	validatePairing(t, s.messages)
	if last := s.messages[len(s.messages)-2]; last.Role != "user" || !strings.Contains(last.Content, "[TRUNCATED]") {
		t.Fatalf("the notice must reach the model as a user message: %+v", last)
	}
}

// A gateway checks what it is sent. It refuses a conversation that holds a
// tool call whose arguments are not valid JSON, as one cut off by max_tokens
// is: the whole request is answered with 400, and every request after it, for
// the cut-off call stays in the history. The operator is asked to say less, and
// that request is refused too. In the first real run an exploit operator ended
// this way after fifteen turns, with the fault written as the gateway's.
//
// So a cut-off tool call is not kept in the history at all. The model is told
// in a user message that its answer was cut off, and nothing else of that
// answer is sent again.
func TestACutOffToolCallIsNotSentBackToTheGateway(t *testing.T) {
	var mu sync.Mutex
	var refused int
	var asked int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []struct {
				Role      string `json:"role"`
				ToolCalls []struct {
					Function struct {
						Arguments string `json:"arguments"`
					} `json:"function"`
				} `json:"tool_calls"`
			} `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("the request does not decode: %v", err)
			return
		}
		mu.Lock()
		asked++
		n := asked
		mu.Unlock()
		for _, m := range req.Messages {
			for _, tc := range m.ToolCalls {
				if !json.Valid([]byte(tc.Function.Arguments)) {
					// What a gateway does with a tool call it cannot read.
					mu.Lock()
					refused++
					mu.Unlock()
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusBadRequest)
					fmt.Fprint(w, `{"error":{"message":"Assistant tool call function.arguments must be valid JSON"}}`)
					return
				}
			}
		}
		w.Header().Set("Content-Type", "text/event-stream")
		if n == 1 {
			// A long command cut off in the middle of its string.
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"tc1\",\"type\":\"function\",\"function\":{\"name\":\"bash\",\"arguments\":\"{\\\"command\\\":\\\"cat > oracle.py <<'PY'\\nimport sys\\n\"}}]},\"finish_reason\":null}]}\n\n"+
				"data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"length\"}]}\n\ndata: [DONE]\n\n")
			return
		}
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"{\\\"done\\\":true}\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	}))
	defer srv.Close()

	router := llm.NewRouter([]config.ModelProfile{{ID: "m", Tier: "fast", Model: "x", BaseURL: srv.URL}}, nil)
	s := NewSession(SessionConfig{
		ChallengeID: "c01", OperatorID: "b", Tier: "fast", SystemPrompt: "operator",
		RunBudget: 20 * time.Second, Completer: router, Tools: []Tool{echoTool{}},
		IsFinalText: looksLikeFinalJSON,
	})
	res, err := s.Run(context.Background(), "solve it")
	if err != nil {
		t.Fatalf("the operator ended on its own cut-off answer: %v", err)
	}
	if res.FinalText != `{"done":true}` || res.Truncations != 1 {
		t.Fatalf("res=%+v", res)
	}
	mu.Lock()
	defer mu.Unlock()
	if refused != 0 {
		t.Fatalf("the gateway refused %d of %d requests: a cut-off tool call was sent back to it", refused, asked)
	}
	for _, m := range s.messages {
		for _, tc := range m.ToolCalls {
			if !json.Valid([]byte(tc.Arguments)) {
				t.Fatalf("a tool call that is not valid JSON is in the history: %q", tc.Arguments)
			}
		}
	}
	var told bool
	for _, m := range s.messages {
		if m.Role == "user" && strings.Contains(m.Content, "[TRUNCATED]") {
			told = true
		}
	}
	if !told {
		t.Fatalf("the model must be told that its answer was cut off: %+v", s.messages)
	}
}

// The transcript is the record of what a operator saw and did. It lives in a
// directory of the operator's own that nobody had created, so it was never written.
func TestTranscriptIsWrittenIntoItsOwnDirectory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "c01", ".operators", "operator-1", "transcript.jsonl")
	c := CompleterFunc(func(_ context.Context, _ llm.CompletionRequest) (*llm.CompletionResponse, error) {
		return &llm.CompletionResponse{Content: `{"done":true}`, FinishReason: "stop"}, nil
	})
	s := NewSession(SessionConfig{ChallengeID: "c01", OperatorID: "operator-1", Tier: "fast", SystemPrompt: "operator",
		Completer: c, TranscriptPath: path, IsFinalText: looksLikeFinalJSON})
	if _, err := s.Run(context.Background(), "solve it"); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("the transcript must be written: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) != 3 {
		t.Fatalf("system, mission and the answer are three lines, got %d", len(lines))
	}
	var first llm.Message
	if err := json.Unmarshal([]byte(lines[0]), &first); err != nil || first.Role != "system" {
		t.Fatalf("each line is a message: %v %+v", err, first)
	}
}

// A operator is bound by time alone. It used to be stopped by its number of turns,
// while it was still in the middle of what it had found: in a real run every
// operator of a challenge ended on its turns, none on its time, and none had
// reached the step the challenge was about. A operator that keeps working now runs
// until its time is spent, and the reason it ended never names its turns.
func TestAOperatorIsBoundByTimeAlone(t *testing.T) {
	c := CompleterFunc(func(_ context.Context, req llm.CompletionRequest) (*llm.CompletionResponse, error) {
		for _, m := range req.Messages {
			if strings.Contains(m.Content, "BUDGET EXHAUSTED") {
				return &llm.CompletionResponse{Content: `{"facts":[]}`}, nil
			}
		}
		// A turn that takes a little time, so that the budget is spent by
		// the clock and not at once.
		time.Sleep(20 * time.Millisecond)
		return &llm.CompletionResponse{ToolCalls: []llm.ToolCall{{ID: "x", Name: "echo_tool", Arguments: `{"text":"p"}`}}}, nil
	})
	s := NewSession(SessionConfig{
		ChallengeID: "c01", OperatorID: "b", Tier: "code", SystemPrompt: "operator",
		// Two turns, as the smallest budget a operator could be sent with.
		RunBudget: 700 * time.Millisecond, ConcludeBudget: time.Second, Completer: c, Tools: []Tool{echoTool{}},
	})
	res, err := s.Run(context.Background(), "go")
	if err != nil || !res.Concluded {
		t.Fatalf("a operator that spent its time must hand over a summary: %+v err=%v", res, err)
	}
	if strings.Contains(res.TerminatedBy, "turns") {
		t.Fatalf("a operator is bound by time alone, and ended on %q after %d turns", res.TerminatedBy, res.Turns)
	}
	if !res.TimedOut || res.TerminatedBy != "timeout_concluded" {
		t.Fatalf("a operator that spent its time ends on its time, got %+v", res)
	}
	if res.Turns <= 2 {
		t.Fatalf("the operator was stopped by its number of turns: %d turns", res.Turns)
	}
}
