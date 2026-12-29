package llm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/llsforset/blacklance/internal/config"
)

func TestRouterFailoverQuotaExhaustedAndThinkingMirror(t *testing.T) {
	t.Setenv("KEY_A", "sk-a")
	t.Setenv("KEY_B", "sk-b")

	var callsA, callsB atomic.Int32
	srvA := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		callsA.Add(1)
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"error":{"message":"insufficient_quota: credit balance depleted"}}`))
	}))
	defer srvA.Close()

	var gotReasoning string
	srvB := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		callsB.Add(1)
		var payload map[string]any
		_ = json.NewDecoder(r.Body).Decode(&payload)
		if v, ok := payload["reasoning_effort"].(string); ok {
			gotReasoning = v
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"choices":[{"message":{"role":"assistant","content":"PONG"},"finish_reason":"stop"}],
			"usage":{"prompt_tokens":100,"completion_tokens":20}
		}`))
	}))
	defer srvB.Close()

	router := NewRouter([]config.ModelProfile{
		{ID: "m-a", Tier: "fast", Model: "ds-flash", BaseURL: srvA.URL, APIKeyEnv: "KEY_A"},
		{ID: "m-b", Tier: "fast", Model: "qwen-flash", BaseURL: srvB.URL, APIKeyEnv: "KEY_B", ReasoningEffort: "medium"},
	}, nil)

	resp, err := router.Complete(context.Background(), CompletionRequest{
		ChallengeID: "c01", OperatorID: "scout-1", Tier: "fast",
		Messages: []Message{{Role: "user", Content: "ping"}},
	})
	if err != nil {
		t.Fatalf("Complete failed: %v", err)
	}
	if resp.Content != "PONG" || resp.ModelID != "m-b" {
		t.Fatalf("unexpected resp: %+v", resp)
	}
	if callsA.Load() != 1 || callsB.Load() != 1 {
		t.Fatalf("want callsA=1 callsB=1, got A=%d B=%d", callsA.Load(), callsB.Load())
	}
	if gotReasoning != "medium" {
		t.Fatalf("expected reasoning_effort=medium mirrored, got %q", gotReasoning)
	}
}

// Gateways switch thinking in two ways: thinking.type, or a plain
// enable_thinking flag. A profile sends only the one it was given, because a
// gateway that does not know a field answers 400.
func TestThinkingSwitchesFollowTheProfile(t *testing.T) {
	type switches struct{ thinking, enableThinking any }
	for _, tc := range []struct {
		name     string
		profile  config.ModelProfile
		expected switches
	}{
		{"unset", config.ModelProfile{}, switches{}},
		{"thinking type", config.ModelProfile{ThinkingType: "disabled"}, switches{thinking: map[string]any{"type": "disabled"}}},
		{"flag off", config.ModelProfile{EnableThinking: ptrOf(false)}, switches{enableThinking: false}},
		{"flag on with effort", config.ModelProfile{EnableThinking: ptrOf(true), ReasoningEffort: "high"}, switches{enableThinking: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got switches
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var payload map[string]any
				_ = json.NewDecoder(r.Body).Decode(&payload)
				got.thinking, got.enableThinking = payload["thinking"], payload["enable_thinking"]
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1}}`))
			}))
			defer srv.Close()
			tc.profile.ID, tc.profile.Tier, tc.profile.Model, tc.profile.BaseURL = "m", "fast", "x", srv.URL
			router := NewRouter([]config.ModelProfile{tc.profile}, nil)
			if _, err := router.Complete(context.Background(), CompletionRequest{Tier: "fast", Messages: []Message{{Role: "user", Content: "ping"}}}); err != nil {
				t.Fatalf("Complete: %v", err)
			}
			if !reflect.DeepEqual(got, tc.expected) {
				t.Fatalf("switches sent: %+v, want %+v", got, tc.expected)
			}
		})
	}
}

func ptrOf(v bool) *bool { return &v }

// Only an answer that was lost is worth asking for again.
func TestLostAnswerNamesWhatIsWorthAnotherCall(t *testing.T) {
	wrapped := func(ae *apiError) error { return fmt.Errorf("%w: %w", ErrExhausted, ae) }
	for _, tc := range []struct {
		name string
		err  error
		lost bool
	}{
		{"stream broke after it started", wrapped(&apiError{Committed: true, Body: "stream idle after commit"}), true},
		{"connection failed", wrapped(&apiError{StatusCode: 0, Retryable: true}), true},
		{"quota", wrapped(&apiError{StatusCode: 402, QuotaExhausted: true}), false},
		{"invalid request", wrapped(&apiError{StatusCode: 400, Body: "bad request"}), false},
		{"server error", wrapped(&apiError{StatusCode: 503, Retryable: true}), false},
		{"not a gateway error", ErrExhausted, false},
	} {
		if got := LostAnswer(tc.err); got != tc.lost {
			t.Errorf("%s: LostAnswer=%v, want %v", tc.name, got, tc.lost)
		}
	}
	// The cause of an exhausted call can still be read by callers.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"message":"invalid request"}}`))
	}))
	defer srv.Close()
	router := NewRouter([]config.ModelProfile{{ID: "m", Tier: "fast", Model: "x", BaseURL: srv.URL}}, nil)
	_, err := router.Complete(context.Background(), CompletionRequest{Tier: "fast"})
	var ae *apiError
	if !errors.Is(err, ErrExhausted) || !errors.As(err, &ae) || ae.StatusCode != 400 {
		t.Fatalf("an exhausted call should keep its cause: %v (%T)", err, err)
	}
	if LostAnswer(err) {
		t.Fatal("an invalid request must not be sent again")
	}
}

// A stream without a usage block must still land in the token ledger: the
// reason-tier quota lock reads that ledger.
func TestStreamWithoutUsageGetsEstimatedTokens(t *testing.T) {
	var recorded int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload map[string]any
		_ = json.NewDecoder(r.Body).Decode(&payload)
		if _, hasOpt := payload["stream_options"]; hasOpt {
			t.Errorf("stream_options must stay off unless the profile asks for it")
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"hello world\"},\"finish_reason\":\"stop\"}]}\n\n"))
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
	}))
	defer srv.Close()

	router := NewRouter([]config.ModelProfile{{ID: "m", Tier: "fast", Model: "x", BaseURL: srv.URL, ContextWindow: 32000}},
		recorderFunc(func(_ context.Context, _, _, _, _ string, promptTok, compTok int, _ float64) {
			recorded = promptTok + compTok
		}))
	_, err := router.Complete(context.Background(), CompletionRequest{
		Tier: "fast",
		Messages: []Message{
			{Role: "system", Content: strings.Repeat("abcdef ghij ", 400)},
			{Role: "user", Content: "ping"},
		},
	})
	if err != nil {
		t.Fatalf("Complete: %v", err)
	}
	if recorded < 1100 || recorded > 1400 {
		t.Fatalf("expected an estimate near 4800 chars / 4 plus completion, got %d", recorded)
	}
	if w := router.WindowForTier("fast", ""); w != 32000 {
		t.Fatalf("WindowForTier = %d", w)
	}
}

func TestStreamUsageOptIn(t *testing.T) {
	var seen bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload map[string]any
		_ = json.NewDecoder(r.Body).Decode(&payload)
		_, seen = payload["stream_options"]
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"ok\"}}]}\n\n"))
		_, _ = w.Write([]byte("data: {\"choices\":[],\"usage\":{\"prompt_tokens\":11,\"completion_tokens\":2}}\n\n"))
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
	}))
	defer srv.Close()
	router := NewRouter([]config.ModelProfile{{ID: "m", Tier: "fast", Model: "x", BaseURL: srv.URL, StreamUsage: true}}, nil)
	resp, err := router.Complete(context.Background(), CompletionRequest{Tier: "fast", Messages: []Message{{Role: "user", Content: "ping"}}})
	if err != nil || !seen {
		t.Fatalf("stream_options not sent: seen=%v err=%v", seen, err)
	}
	if resp.PromptTokens != 11 || resp.CompletionTokens != 2 {
		t.Fatalf("gateway usage must win over the estimate: %+v", resp)
	}
}

// Every profile in cooldown used to fail the operator at once. It now waits for the
// circuit to reopen, bounded, and reports ErrExhausted when it never does.
func TestRouterWaitsForCooldownInsteadOfFailing(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"error":{"message":"rate limited"}}`))
	}))
	defer srv.Close()
	router := NewRouter([]config.ModelProfile{{ID: "m", Tier: "fast", Model: "x", BaseURL: srv.URL}}, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	_, err := router.Complete(ctx, CompletionRequest{Tier: "fast", Messages: []Message{{Role: "user", Content: "ping"}}})
	if !errors.Is(err, ErrExhausted) {
		t.Fatalf("want ErrExhausted once the retries are spent, got %v", err)
	}
	if calls.Load() != 3 {
		t.Fatalf("want the 3 in-call retries, got %d", calls.Load())
	}
	// One exhausted call is a single strike. The third consecutive one trips the
	// circuit, and from then on callers wait instead of hammering the gateway.
	for i := 0; i < 2; i++ {
		_, _ = router.Complete(ctx, CompletionRequest{Tier: "fast", Messages: []Message{{Role: "user", Content: "ping"}}})
	}
	if router.Available() {
		t.Fatalf("a tripped circuit must report unavailable")
	}
	if calls.Load() != 9 {
		t.Fatalf("want exactly three calls of three attempts, got %d", calls.Load())
	}
	shortCtx, cancelNow := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancelNow()
	_, err = router.Complete(shortCtx, CompletionRequest{Tier: "fast", Messages: []Message{{Role: "user", Content: "ping"}}})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("a caller must wait on the open circuit until its own context ends, got %v", err)
	}
	if calls.Load() != 9 {
		t.Fatalf("no request may reach the gateway while its profile is cooling down, got %d", calls.Load())
	}
}

type recorderFunc func(ctx context.Context, challengeID, operatorID, modelID, tier string, promptTok, compTok int, costUSD float64)

func (f recorderFunc) RecordTokens(ctx context.Context, challengeID, operatorID, modelID, tier string, promptTok, compTok int, costUSD float64) {
	f(ctx, challengeID, operatorID, modelID, tier, promptTok, compTok, costUSD)
}

// A stream that arrives in one piece used to race the EOF signal against the
// buffered lines and fail about half the time. Run it many times.
func TestShortStreamIsNeverMisreadAsTruncated(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"c1\",\"function\":{\"name\":\"bash\",\"arguments\":\"{\\\"command\\\":\\\"id\\\"}\"}}]},\"finish_reason\":\"tool_calls\"}]}\n\n"))
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
	}))
	defer srv.Close()
	router := NewRouter([]config.ModelProfile{{ID: "m", Tier: "fast", Model: "x", BaseURL: srv.URL}}, nil)
	for i := 0; i < 200; i++ {
		resp, err := router.Complete(context.Background(), CompletionRequest{Tier: "fast", Messages: []Message{{Role: "user", Content: "ping"}}})
		if err != nil {
			t.Fatalf("run %d: %v", i, err)
		}
		if len(resp.ToolCalls) != 1 || resp.ToolCalls[0].Name != "bash" || resp.ToolCalls[0].ID != "c1" {
			t.Fatalf("run %d: tool call lost: %+v", i, resp)
		}
	}
}

// Gateways that stop after the finish_reason chunk, without a [DONE] line,
// must not be treated as a broken stream.
func TestStreamClosedAfterFinishReasonIsAccepted(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"done\"},\"finish_reason\":\"stop\"}]}\n\n"))
	}))
	defer srv.Close()
	router := NewRouter([]config.ModelProfile{{ID: "m", Tier: "fast", Model: "x", BaseURL: srv.URL}}, nil)
	resp, err := router.Complete(context.Background(), CompletionRequest{Tier: "fast", Messages: []Message{{Role: "user", Content: "ping"}}})
	if err != nil || resp.Content != "done" || resp.FinishReason != "stop" {
		t.Fatalf("stream closed after finish_reason must be accepted: %+v err=%v", resp, err)
	}
}

func TestTruncatedStreamIsNotReplayed(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"partial ans\"}}]}\n\n"))
	}))
	defer srv.Close()
	router := NewRouter([]config.ModelProfile{{ID: "m", Tier: "fast", Model: "x", BaseURL: srv.URL}}, nil)
	_, err := router.Complete(context.Background(), CompletionRequest{Tier: "fast", Messages: []Message{{Role: "user", Content: "ping"}}})
	if !errors.Is(err, ErrExhausted) {
		t.Fatalf("a stream cut before finish_reason is an error, got %v", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("a stream that already delivered content must not be replayed, got %d calls", calls.Load())
	}
}

// The commander asks the router whether a operator can be sent at all, and holds the
// ladder while the answer is no. The answer must be about the tiers operators are
// sent with: a request falls to a lower tier (reason to code to fast, code to
// fast) and never to a higher one, so the fast tier is where every request
// can be served, and the only one it cannot be served without.
//
// A configuration with models but none of the fast tier is refused at
// start-up (internal/app). What is left is a profile of the fast tier that
// is cooling down while the others are well: the commander was told a operator could
// be sent, sent a scout, and the scout ended at once with no profile for its
// tier; the next tick sent another. The operators of a challenge go out by
// hundreds and nothing is ever done.
func TestTheRouterIsAvailableOnlyWhenTheFastTierCanTakeARequest(t *testing.T) {
	router := NewRouter([]config.ModelProfile{
		{ID: "code-1", Tier: "code", Model: "x", BaseURL: "http://127.0.0.1:1"},
		{ID: "reason-1", Tier: "reason", Model: "y", BaseURL: "http://127.0.0.1:1"},
	}, nil)
	// No profile of the fast tier: no request of that tier has anywhere to go.
	if router.Available() {
		t.Fatal("with no profile of the fast tier the router is not available: a scout cannot be sent")
	}

	router = NewRouter([]config.ModelProfile{
		{ID: "fast-1", Tier: "fast", Model: "x", BaseURL: "http://127.0.0.1:1"},
		{ID: "code-1", Tier: "code", Model: "x", BaseURL: "http://127.0.0.1:1"},
	}, nil)
	if !router.Available() {
		t.Fatal("with a profile of the fast tier that can take a request the router is available")
	}
	// The fast profile is cooling down and the code profile is well: a scout
	// still has nowhere to go, and a request of the code tier can only fall
	// to the fast tier, where nothing takes it either.
	router.tripCircuit("fast-1", time.Minute)
	if router.Available() {
		t.Fatal("while every profile of the fast tier is cooling down the router is not available")
	}
	// Only the code profile is cooling down: every request can still be
	// served, by the fast one.
	router = NewRouter([]config.ModelProfile{
		{ID: "fast-1", Tier: "fast", Model: "x", BaseURL: "http://127.0.0.1:1"},
		{ID: "code-1", Tier: "code", Model: "x", BaseURL: "http://127.0.0.1:1"},
	}, nil)
	router.tripCircuit("code-1", time.Minute)
	if !router.Available() {
		t.Fatal("a request of the code tier falls to the fast tier, so the router is available while that one is well")
	}
}

// A profile that is put into cooldown takes the commander's ladder with it: while
// every profile of the fast tier is cooling down no operator is sent. The run of
// 2026-12-15 was held for two minutes and its log said only "no model profile
// is available": not which profile, nor what the gateway had answered. The
// calls that fail are not in the token ledger either, which holds the ones
// that were served. So each failed call is written to the log, with what the
// gateway said, and so is the moment a profile is put into cooldown.
func TestAFailedCallIsWrittenToTheLog(t *testing.T) {
	var mu sync.Mutex
	var lines []string
	logf := func(format string, args ...any) {
		mu.Lock()
		defer mu.Unlock()
		lines = append(lines, fmt.Sprintf(format, args...))
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"error":{"message":"rate limited"}}`))
	}))
	defer srv.Close()
	router := NewRouter([]config.ModelProfile{{ID: "fast-1", Tier: "fast", Model: "x", BaseURL: srv.URL}}, nil)
	router.SetLogf(logf)
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	// One call is three attempts; three calls trip the circuit.
	for i := 0; i < 3; i++ {
		_, _ = router.Complete(ctx, CompletionRequest{Tier: "fast", OperatorID: "operator-7", ChallengeID: "c1",
			Messages: []Message{{Role: "user", Content: "ping"}}})
	}
	mu.Lock()
	defer mu.Unlock()
	joined := strings.Join(lines, "\n")
	for _, want := range []string{
		"status=429",       // what the gateway answered
		"fast-1",           // which profile
		"cooling down for", // that the profile was taken out, and for how long
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("the log says %q:\n%s", want, joined)
		}
	}
	var cooled int
	for _, line := range lines {
		if strings.Contains(line, "cooling down for") {
			cooled++
		}
	}
	if cooled != 1 {
		t.Fatalf("the cooldown is written once, when the profile is taken out, got %d times:\n%s", cooled, joined)
	}
}

func TestSkipCircuitLeavesStreakAndCooldownUntouched(t *testing.T) {
	status := http.StatusForbidden
	body := `{"error":{"message":"forbidden"}}`
	var mu sync.Mutex
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		st, b := status, body
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(st)
		_, _ = w.Write([]byte(b))
	}))
	defer srv.Close()

	router := NewRouter([]config.ModelProfile{{ID: "fast-1", Tier: "fast", Model: "x", BaseURL: srv.URL}}, nil)
	ctx := context.Background()

	// Repeated non-retryable failures and 402 quota errors with SkipCircuit must
	// not trip cooldown or mark the fast tier unavailable.
	for i := 0; i < 4; i++ {
		_, _ = router.Complete(ctx, CompletionRequest{
			Tier: "fast", SkipCircuit: true, Messages: []Message{{Role: "user", Content: "hi"}},
		})
	}
	mu.Lock()
	status, body = http.StatusPaymentRequired, `{"error":{"message":"insufficient_quota"}}`
	mu.Unlock()
	_, _ = router.Complete(ctx, CompletionRequest{
		Tier: "fast", SkipCircuit: true, Messages: []Message{{Role: "user", Content: "hi"}},
	})
	if !router.Available() || router.CooldownUntil("fast-1") != 0 {
		t.Fatalf("SkipCircuit calls must not trip cooldown: available=%v until=%d", router.Available(), router.CooldownUntil("fast-1"))
	}

	// Build 2 normal failures (one away from tripping), then a SkipCircuit success
	// must NOT clear that streak.
	mu.Lock()
	status, body = http.StatusForbidden, `{"error":{"message":"forbidden"}}`
	mu.Unlock()
	for i := 0; i < 2; i++ {
		_, _ = router.Complete(ctx, CompletionRequest{Tier: "fast", Messages: []Message{{Role: "user", Content: "hi"}}})
	}
	mu.Lock()
	status, body = http.StatusOK, `{"choices":[{"finish_reason":"stop","message":{"content":"ok"}}]}`
	mu.Unlock()
	if _, err := router.Complete(ctx, CompletionRequest{Tier: "fast", SkipCircuit: true, Messages: []Message{{Role: "user", Content: "hi"}}}); err != nil {
		t.Fatalf("unexpected SkipCircuit success error: %v", err)
	}
	mu.Lock()
	status, body = http.StatusForbidden, `{"error":{"message":"forbidden"}}`
	mu.Unlock()
	_, _ = router.Complete(ctx, CompletionRequest{Tier: "fast", Messages: []Message{{Role: "user", Content: "hi"}}})
	if router.Available() {
		t.Fatal("third normal failure should have tripped cooldown; SkipCircuit success must not reset streak")
	}
}

func TestDistinctPlanningProfilesDeduplicatesAndSkipsCooldown(t *testing.T) {
	single := NewRouter([]config.ModelProfile{
		{ID: "ds-fast", Tier: "fast", Model: "jd/deepseek-v4.1-flash-1214"},
		{ID: "ds-code", Tier: "code", Model: "jd/deepseek-v4.1-flash-1214"},
		{ID: "ds-reason", Tier: "reason", Model: "deepseek-v4.1-flash-1214"},
	}, nil)
	if got := single.DistinctPlanningProfiles(); len(got) != 1 || got[0] != "ds-code" {
		t.Fatalf("same underlying model across tiers/prefixes must collapse to 1 profile, got %v", got)
	}

	hetero := NewRouter([]config.ModelProfile{
		{ID: "fast-flash", Tier: "fast", Model: "jd/deepseek-v4.1-flash-1214"},
		{ID: "code-ds", Tier: "code", Model: "jd/deepseek-v4.1"},
		{ID: "code-ds-backup", Tier: "code", Model: "ark/deepseek-v4.1"},
		{ID: "code-qwen", Tier: "code", Model: "qwen3-coder-plus"},
		{ID: "reason-r1", Tier: "reason", Model: "deepseek-r1"},
	}, nil)
	got := hetero.DistinctPlanningProfiles()
	want := []string{"code-ds", "code-qwen", "reason-r1"}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] || got[2] != want[2] {
		t.Fatalf("DistinctPlanningProfiles = %v, want %v", got, want)
	}

	// Putting code-qwen into cooldown removes it dynamically from distinct seats.
	hetero.tripCircuit("code-qwen", time.Minute)
	gotAfter := hetero.DistinctPlanningProfiles()
	if len(gotAfter) != 2 || gotAfter[0] != "code-ds" || gotAfter[1] != "reason-r1" {
		t.Fatalf("cooling-down profile must be excluded dynamically, got %v", gotAfter)
	}
}
