package app

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/llsforset/blacklance/internal/board"
	"github.com/llsforset/blacklance/internal/config"
	"github.com/llsforset/blacklance/internal/llm"
)

func TestLoadTranslateConfigFromEnv(t *testing.T) {
	t.Setenv(EnvTranslateBaseURL, "")
	t.Setenv(EnvTranslateAPIKey, "")
	t.Setenv(EnvTranslateModel, "")
	if _, ok, err := LoadTranslateConfigFromEnv(); err != nil || ok {
		t.Fatalf("empty env: ok=%v err=%v", ok, err)
	}

	// Partial config must fail rather than silently falling back.
	t.Setenv(EnvTranslateAPIKey, "sk-only")
	if _, _, err := LoadTranslateConfigFromEnv(); err == nil {
		t.Fatal("expected error for partial standalone config")
	}

	// Invalid URL scheme must fail.
	t.Setenv(EnvTranslateBaseURL, "ftp://example.com/v1")
	t.Setenv(EnvTranslateModel, "qwen-flash")
	if _, _, err := LoadTranslateConfigFromEnv(); err == nil {
		t.Fatal("expected error for invalid base URL scheme")
	}

	// Valid config without API key (e.g. local Ollama).
	t.Setenv(EnvTranslateBaseURL, "http://127.0.0.1:11434/v1")
	t.Setenv(EnvTranslateAPIKey, "")
	cfg, ok, err := LoadTranslateConfigFromEnv()
	if err != nil || !ok || cfg.Model != "qwen-flash" {
		t.Fatalf("expected valid keyless config, got cfg=%+v ok=%v err=%v", cfg, ok, err)
	}
}

func TestBuildTranslatorPriorityShortKeysAndIsolation(t *testing.T) {
	var mainHits atomic.Int32
	mainSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		mainHits.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer mainSrv.Close()

	var mu sync.Mutex
	var gotAuth string
	var gotUserPayload string
	var gotMaxTokens int
	standaloneSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var req struct {
			MaxTokens int `json:"max_tokens"`
			Messages  []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		_ = json.Unmarshal(raw, &req)
		mu.Lock()
		gotAuth = r.Header.Get("Authorization")
		gotMaxTokens = req.MaxTokens
		if len(req.Messages) >= 2 {
			gotUserPayload = req.Messages[1].Content
		}
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"finish_reason":"stop","message":{"content":"{\"0\":\"第一条\",\"1\":\"第二条\"}"}}]}`))
	}))
	defer standaloneSrv.Close()

	router := llm.NewRouter([]config.ModelProfile{{ID: "fast-1", Tier: "fast", Model: "m", BaseURL: mainSrv.URL}}, nil)

	// 1. Default off -> nil translator.
	tr, _, err := buildTranslator(false, StandaloneTranslateConfig{}, router)
	if err != nil || tr != nil {
		t.Fatalf("expected disabled translator, got tr=%v err=%v", tr, err)
	}

	// 2. Standalone takes priority over enableFast and never touches main router.
	tr, desc, err := buildTranslator(true, StandaloneTranslateConfig{
		BaseURL: standaloneSrv.URL,
		APIKey:  "sk-private",
		Model:   "my-flash",
	}, router)
	if err != nil || tr == nil || !strings.Contains(desc, "standalone") {
		t.Fatalf("expected standalone translator, got tr=%v desc=%q err=%v", tr, desc, err)
	}
	res, err := tr.TranslateBatch(context.Background(), map[string]string{
		"aaaa1111bbbb2222cccc3333dddd4444": "First message",
		"eeee5555ffff66667777888899990000": "Second message",
	}, "zh")
	if err != nil {
		t.Fatalf("TranslateBatch: %v", err)
	}
	if mainHits.Load() != 0 {
		t.Fatalf("main router must not be called when standalone is configured, got %d hits", mainHits.Load())
	}
	mu.Lock()
	auth, payload, maxTok := gotAuth, gotUserPayload, gotMaxTokens
	mu.Unlock()
	if auth != "Bearer sk-private" {
		t.Fatalf("expected standalone auth header, got %q", auth)
	}
	if maxTok != defaultTranslateMaxTokens {
		t.Fatalf("expected max_tokens=%d, got %d", defaultTranslateMaxTokens, maxTok)
	}
	if strings.Contains(payload, "aaaa1111") || !strings.Contains(payload, `"0":"First message"`) || !strings.Contains(payload, `"1":"Second message"`) {
		t.Fatalf("expected short numeric keys in payload, got %s", payload)
	}
	if res["aaaa1111bbbb2222cccc3333dddd4444"] != "第一条" || res["eeee5555ffff66667777888899990000"] != "第二条" {
		t.Fatalf("unexpected mapped translations: %+v", res)
	}

	// 3. Truncated JSON returns a clear max_tokens error.
	truncSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"finish_reason":"length","message":{"content":"{\"0\":\"半截"}}]}`))
	}))
	defer truncSrv.Close()
	truncTr, _, err := buildTranslator(false, StandaloneTranslateConfig{BaseURL: truncSrv.URL, Model: "m"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := truncTr.TranslateBatch(context.Background(), map[string]string{"k": "hello"}, "zh"); err == nil || !strings.Contains(err.Error(), "truncated") {
		t.Fatalf("expected truncation error, got %v", err)
	}

	// 4. Fast-tier mode sets SkipCircuit so failures do not trip cooldown.
	failSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusPaymentRequired)
		_, _ = w.Write([]byte(`{"error":{"message":"insufficient_quota"}}`))
	}))
	defer failSrv.Close()
	failRouter := llm.NewRouter([]config.ModelProfile{{ID: "fast-1", Tier: "fast", Model: "m", BaseURL: failSrv.URL}}, nil)
	fastTr, _, err := buildTranslator(true, StandaloneTranslateConfig{}, failRouter)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = fastTr.TranslateBatch(context.Background(), map[string]string{"k": "hello"}, "zh")
	if !failRouter.Available() {
		t.Fatal("fast-tier translation failure must not trip router circuit breaker")
	}
}

func TestServeViewIsReadOnlyAndPreservesRuns(t *testing.T) {
	dir := t.TempDir()
	// Seed a DB containing an existing "running" run row; ServeView must neither
	// mark it interrupted nor insert a new run row.
	b, err := board.Open(filepath.Join(dir, "blacklance.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.StartRun(context.Background(), board.RunRecord{ID: "run_seed", Mode: "arena", Status: "running"}); err != nil {
		t.Fatal(err)
	}
	_ = b.Close()

	// Seed an archived DB under history/.
	histDir := filepath.Join(dir, "history")
	if err := os.MkdirAll(histDir, 0o755); err != nil {
		t.Fatal(err)
	}
	ab, err := board.Open(filepath.Join(histDir, "run3.db"))
	if err != nil {
		t.Fatal(err)
	}
	_, _ = ab.PostMessage(context.Background(), board.ChatMessage{Channel: board.GlobalChannel, AuthorOperator: "operator", Body: "hello archive"})
	_ = ab.Close()

	// Standalone mock translator.
	trSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"finish_reason":"stop","message":{"content":"{\"0\":\"你好归档\"}"}}]}`))
	}))
	defer trSrv.Close()

	cfg, err := config.Load("")
	if err != nil {
		t.Fatal(err)
	}
	cfg.DataDir = dir

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	addrCh := make(chan string, 1)
	errCh := make(chan error, 1)
	go func() {
		errCh <- ServeView(ctx, ViewOptions{
			Config:              cfg,
			ConsoleAddr:         "127.0.0.1:0",
			TranslateStandalone: StandaloneTranslateConfig{BaseURL: trSrv.URL, Model: "local-flash"},
			Logf:                func(string, ...any) {},
			OnListen:            func(addr string) { addrCh <- addr },
		})
	}()

	var addr string
	select {
	case addr = <-addrCh:
	case err := <-errCh:
		t.Fatalf("ServeView exited early: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for ServeView")
	}

	resp, err := http.Get("http://" + addr + "/api/overview")
	if err != nil {
		t.Fatal(err)
	}
	var ov struct {
		Mode         string `json:"mode"`
		CanControl   bool   `json:"can_control"`
		CanTranslate bool   `json:"can_translate"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&ov)
	resp.Body.Close()
	if ov.CanControl || !ov.CanTranslate || !strings.Contains(ov.Mode, "view") {
		t.Fatalf("unexpected overview in view mode: %+v", ov)
	}

	runsResp, err := http.Get("http://" + addr + "/api/runs")
	if err != nil {
		t.Fatal(err)
	}
	runsBody, _ := io.ReadAll(runsResp.Body)
	runsResp.Body.Close()
	if !strings.Contains(string(runsBody), "archive:run3.db") {
		t.Fatalf("expected archive:run3.db in /api/runs, got %s", runsBody)
	}

	// Shut down and verify runs table was not altered.
	cancel()
	if err := <-errCh; err != nil {
		t.Fatalf("ServeView shutdown error: %v", err)
	}
	b2, err := board.Open(filepath.Join(dir, "blacklance.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer b2.Close()
	runs, err := b2.ListRuns(context.Background())
	if err != nil || len(runs) != 1 || runs[0].ID != "run_seed" || runs[0].Status != "running" {
		t.Fatalf("ServeView must not mutate or add runs, got %+v err=%v", runs, err)
	}
}
