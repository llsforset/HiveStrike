package app

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// hintFile writes a hint for a challenge as the real run's hint file is
// written: a JSON object with the challenge and the text.
func hintFile(t *testing.T, dir, challengeID, text string) string {
	t.Helper()
	path := filepath.Join(dir, "hint-"+challengeID+".json")
	raw, err := json.Marshal(map[string]string{"challenge": challengeID, "text": text})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// An operator who knows something about a challenge gives it to the operators
// before the run starts. The hint is on the board by the time the first operator
// leaves, and so in the first request of every operator, the scout included. In
// the second real run the hint was written from the management page, one
// minute after the start: the scout had already left, and it was the only operator
// that did not read it.
func TestAnOperatorsHintGivenBeforeTheRunIsOnTheBoardBeforeTheFirstOperatorLeaves(t *testing.T) {
	cfg := testConfig(t)
	dir := t.TempDir()
	words := "操作员提示：先读 dashboard.php 的源码，找到审批接口的名字，再以员工的身份调用它。"
	hint := hintFile(t, dir, "social-01", words)
	// A file of plain words is a hint too.
	plain := filepath.Join(dir, "plain.txt")
	if err := os.WriteFile(plain, []byte("一句话的提示。\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg.OperatorHints = map[string]string{"social-01": hint, "pwn-01": plain}
	var logged strings.Builder
	app, err := Wire(Options{Config: cfg, Scripted: true, Local: true,
		Logf: func(f string, a ...any) { fmt.Fprintf(&logged, f+"\n", a...) }})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = app.Finish() })
	ctx := context.Background()
	if err := app.SyncChallenges(ctx); err != nil {
		t.Fatal(err)
	}
	if err := app.giveOperatorHints(ctx); err != nil {
		t.Fatalf("hints: %v", err)
	}
	// What a operator is shown in its first request is the board's compact view.
	view, err := app.board.RenderCompactBoard(ctx, "social-01", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(view, words) {
		t.Fatalf("the first operator of social-01 leaves without the operator's hint:\n%s", view)
	}
	view, err = app.board.RenderCompactBoard(ctx, "pwn-01", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(view, "一句话的提示") {
		t.Fatalf("the first operator of pwn-01 leaves without the plain hint:\n%s", view)
	}
	// A challenge the operator said nothing of has no hint, and a hint is
	// given once: the second call adds nothing and is refused by nothing.
	if n, _ := app.board.ActiveSignals(ctx, "web-01", time.Now(), 0.05); len(n) != 0 {
		t.Fatalf("web-01 was given a hint the operator did not write: %d signals", len(n))
	}
	before := countSignals(t, app, "social-01")
	if err := app.giveOperatorHints(ctx); err != nil {
		t.Fatalf("hints a second time: %v", err)
	}
	if after := countSignals(t, app, "social-01"); after != before {
		t.Fatalf("the hint is on the board twice: %d signals, then %d", before, after)
	}
}

func countSignals(t *testing.T, app *App, challengeID string) int {
	t.Helper()
	n, err := app.board.ActiveSignals(context.Background(), challengeID, time.Now(), 0.05)
	if err != nil {
		t.Fatal(err)
	}
	return len(n)
}

// The run gives the hints before its first tick. Proven on the whole engine:
// in the engine's own log the line that says the hint was written comes
// before the first line that says a operator left.
func TestTheRunPutsTheHintsOnTheBoardBeforeTheFirstOperatorLeaves(t *testing.T) {
	cfg := testConfig(t)
	words := "操作员提示：先读 dashboard.php 的源码，找到审批接口的名字，再以员工的身份调用它。"
	cfg.OperatorHints = map[string]string{"social-01": hintFile(t, t.TempDir(), "social-01", words)}
	// The engine logs from the goroutines of its operators while this test reads
	// the log from its own; the log is kept behind a lock (logLines).
	logged := newLogLines()
	app, err := Wire(Options{Config: cfg, Scripted: true, Local: true, TickInterval: 250 * time.Millisecond,
		Logf: logged.logf})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = app.Shutdown(context.Background()) })
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- app.Run(ctx) }()
	waitFor(t, 60*time.Second, "a operator to leave", func() bool {
		return logged.has("[operator] start")
	})
	cancel()
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("the run did not stop")
	}
	// Where each was said, counted from the first line of the log.
	at := logged.at("a hint for social-01 was written")
	first := logged.at("[operator] start")
	if at < 0 {
		t.Fatalf("the run never wrote the hint to the board:\n%s", logged.text())
	}
	if first < 0 || at > first {
		t.Fatalf("the hint was written after the first operator left (hint at line %d, first operator at line %d):\n%s", at, first, logged.text())
	}
}
