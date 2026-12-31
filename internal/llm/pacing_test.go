package llm

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/llsforset/blacklance/internal/config"
)

func TestMinuteTPM429BacksOffPerChallengeWithoutBlockingPeers(t *testing.T) {
	var b02Calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		buf := make([]byte, 4096)
		n, _ := r.Body.Read(buf)
		s := string(buf[:n])
		if containsSubstr(s, "b02_op") {
			if b02Calls.Add(1) <= 3 {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = w.Write([]byte(`{"error":{"cause":"tokens limit for minute","code":429,"message":"访问限制","status":"RATE_LIMIT"}}`))
				return
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"OK"},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":2}}`))
	}))
	defer srv.Close()

	router := NewRouter([]config.ModelProfile{
		{ID: "ds-flash", Tier: "fast", Model: "jd/deepseek-v4.1-flash-1214", BaseURL: srv.URL, MaxConcurrency: 16},
		{ID: "ds-flash-reason", Tier: "reason", Model: "jd/deepseek-v4.1-flash-1214", BaseURL: srv.URL, MaxConcurrency: 16},
	}, nil)
	router.minuteRLSchedule = []time.Duration{15 * time.Millisecond, 25 * time.Millisecond, 35 * time.Millisecond, 45 * time.Millisecond}
	router.chalPaceWindow = 25 * time.Millisecond
	router.chalStaggerStep = 5 * time.Millisecond

	// 1. b-02 survives 3 consecutive minute TPM 429s via cross-window backoff without failing the operator.
	resp, err := router.Complete(context.Background(), CompletionRequest{
		Tier:        "reason",
		ChallengeID: "b-02",
		OperatorID:  "b02_op_1",
		Messages:    []Message{{Role: "user", Content: "ping"}},
	})
	if err != nil || resp == nil || resp.Content != "OK" {
		t.Fatalf("b-02 should survive 3 minute-TPM 429s via cross-window backoff, got resp=%+v err=%v", resp, err)
	}
	if got := b02Calls.Load(); got != 4 {
		t.Fatalf("expected 4 attempts for b-02 (3x 429 + 1x 200), got %d", got)
	}

	// 2. Global router MUST remain available (NO 2-minute profile circuit breaker tripped!).
	if !router.Available() {
		t.Fatal("minute-level 429 must NOT trip global fast-tier circuit breaker")
	}

	// 3. Per-challenge isolation: a-03 executes immediately without waiting on b-02's pacing window.
	start := time.Now()
	respA, errA := router.Complete(context.Background(), CompletionRequest{
		Tier:        "fast",
		ChallengeID: "a-03",
		OperatorID:  "a03_op_1",
		Messages:    []Message{{Role: "user", Content: "ping"}},
	})
	if errA != nil || respA.Content != "OK" {
		t.Fatalf("a-03 failed: %v", errA)
	}
	if elapsed := time.Since(start); elapsed > 200*time.Millisecond {
		t.Fatalf("a-03 should not be stalled by b-02 pacing, took %s", elapsed)
	}

	// 4. Concurrent stampede test: 8 concurrent goroutines on b-02 during active pacing
	// must all release cleanly in staggered order without livelocking.
	router.chalPaceWindow = 40 * time.Millisecond
	router.chalStaggerStep = 15 * time.Millisecond
	router.noteChallengeRateLimit("b-02", "ds-flash-code", 0)
	errCh := make(chan error, 8)
	stampedeStart := time.Now()
	for i := 0; i < 8; i++ {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			errCh <- router.waitChallengePacing(ctx, "b-02")
		}()
	}
	for i := 0; i < 8; i++ {
		if err := <-errCh; err != nil {
			t.Fatalf("concurrent waiter %d failed (livelock?): %v", i, err)
		}
	}
	if d := time.Since(stampedeStart); d > 1*time.Second {
		t.Fatalf("8 concurrent staggered waiters took too long (%s)", d)
	}

	// 5. Queue drift cap: even if nextRelease drifted past maxChalQueueWait,
	// waitChallengePacing clamps it cleanly without unbounded snowballing.
	router.mu.Lock()
	router.chalStateLocked("b-02").nextRelease = time.Now().Add(5 * time.Minute)
	router.mu.Unlock()
	ctxCap, cancelCap := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancelCap()
	_ = router.waitChallengePacing(ctxCap, "b-02")
	router.mu.Lock()
	rem := time.Until(router.chalStateLocked("b-02").nextRelease)
	router.mu.Unlock()
	if rem > maxChalQueueWait+time.Second {
		t.Fatalf("nextRelease should be clamped to <= %s, got %s", maxChalQueueWait, rem)
	}
}

func containsSubstr(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
