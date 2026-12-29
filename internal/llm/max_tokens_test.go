package llm

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/llsforset/blacklance/internal/config"
)

func TestFitMaxTokensDynamic1MWindow(t *testing.T) {
	p := config.ModelProfile{
		ID:            "ds-1m",
		ContextWindow: 1048576,
		MaxTokens:     1048576,
	}

	// Short prompt keeps almost the full 1M output window without hitting prompt+max > window.
	shortMsgs := []Message{{Role: "user", Content: "Reply OK."}}
	gotShort := fitMaxTokens(0, p, shortMsgs, nil)
	if gotShort < 1_000_000 || gotShort >= p.ContextWindow {
		t.Fatalf("short prompt max_tokens = %d, want in [1000000, %d)", gotShort, p.ContextWindow)
	}

	// ~140K-token prompt automatically shrinks max_tokens so input+output stays safely <= 1,048,576.
	longMsgs := []Message{{Role: "user", Content: strings.Repeat("alpha beta gamma delta ", 35000)}}
	gotLong := fitMaxTokens(0, p, longMsgs, nil)
	estIn := EstimateTokens(longMsgs, nil)
	if gotLong+estIn >= p.ContextWindow {
		t.Fatalf("long prompt max_tokens=%d + estIn=%d >= context_window=%d", gotLong, estIn, p.ContextWindow)
	}
	if gotLong < 600_000 {
		t.Fatalf("long prompt max_tokens = %d, expected generous remaining budget >= 600000", gotLong)
	}

	// Explicit smaller request cap is preserved.
	if got := fitMaxTokens(16, p, shortMsgs, nil); got != 16 {
		t.Fatalf("explicit small req.MaxTokens = %d, want 16", got)
	}

	// Small mock context windows in tests do not distort small requests.
	smallP := config.ModelProfile{ID: "mock", ContextWindow: 1500, MaxTokens: 4096}
	if got := fitMaxTokens(0, smallP, shortMsgs, nil); got != 4096 {
		t.Fatalf("small mock window max_tokens = %d, want 4096", got)
	}
}

func TestLive1MContextAndDynamicMaxTokens(t *testing.T) {
	if os.Getenv("BLACKLANCE_LIVE_1M_TEST") != "1" {
		t.Skip("set BLACKLANCE_LIVE_1M_TEST=1 to run live gateway verification")
	}
	key := os.Getenv("BLACKLANCE_MODEL_KEY")
	if key == "" {
		t.Fatal("BLACKLANCE_MODEL_KEY is required")
	}
	p := config.ModelProfile{
		ID:            "ds-1m-live",
		Tier:          "code",
		Model:         "jd/deepseek-v4.1-flash-1214",
		BaseURL:       "https://modelservice.jdcloud.com/v1",
		ContextWindow: 1048576,
		MaxTokens:     1048576,
		ThinkingType:  "enabled",
		StreamUsage:   true,
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	// 1. Short prompt with thinking=enabled, 1M context, 1M max_tokens.
	r1, err := CompleteProfile(ctx, nil, p, CompletionRequest{
		Messages: []Message{{Role: "user", Content: "Reply ONLY: OK_SHORT"}},
	}, key)
	if err != nil {
		t.Fatalf("short 1M call failed: %v", err)
	}
	t.Logf("short 1M call OK: finish=%s in=%d out=%d content=%q", r1.FinishReason, r1.PromptTokens, r1.CompletionTokens, strings.TrimSpace(r1.Content))

	// 2. Real 140K-token (>128K) prompt with 1M context + 1M max_tokens -> exercises fitMaxTokens!
	pNoThink := p
	pNoThink.ThinkingType = "disabled"
	pad140k := strings.Repeat("alpha beta gamma delta ", 35000)
	r2, err := CompleteProfile(ctx, nil, pNoThink, CompletionRequest{
		Messages: []Message{{Role: "user", Content: pad140k + "\nIgnore the words above and reply ONLY: OK_140K"}},
	}, key)
	if err != nil {
		t.Fatalf("140K context + 1M max_tokens call failed: %v", err)
	}
	t.Logf("140K context + 1M max_tokens OK: finish=%s in=%d out=%d content=%q",
		r2.FinishReason, r2.PromptTokens, r2.CompletionTokens, strings.TrimSpace(r2.Content))
}
