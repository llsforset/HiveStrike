package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// Close is how an engine that was built and never run is put down: the
// command's check of a configuration ends with it. What it must not do is
// what the end of a run does.

// lines is the log of an engine, kept under a lock.
type lines struct {
	mu sync.Mutex
	s  []string
}

func (l *lines) logf(format string, args ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.s = append(l.s, strings.TrimSpace(fmt.Sprintf(format, args...)))
}

func (l *lines) all() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.Join(l.s, "\n")
}

// wireForClose builds an engine on the built-in testbed and never runs it.
func wireForClose(t *testing.T, log *lines) *App {
	t.Helper()
	app, err := Wire(Options{Config: testConfig(t), Local: true, Scripted: true, TickInterval: 250 * time.Millisecond,
		CatalogPath: "../../arsenal/no-catalog.yaml", Logf: log.logf})
	if err != nil {
		t.Fatalf("wire: %v", err)
	}
	return app
}

// An engine that was never run has no report to take, and closing it writes
// none: the log of the end of a run is not written, and on a penetration
// test no report is written over the one of the run before.
func TestClosingAnEngineThatNeverRanEndsNoRun(t *testing.T) {
	log := &lines{}
	app := wireForClose(t, log)
	app.Close()
	for _, word := range []string{"stopped:", "report written", "penetration report written"} {
		if strings.Contains(log.all(), word) {
			t.Fatalf("closing an engine that never ran writes the log of a run's end (%q):\n%s", word, log.all())
		}
	}
	if app.LastReport() != nil {
		t.Fatal("closing an engine that never ran takes no report")
	}
}

// Close may be called more than once, and after a run ended: nothing in it
// fails the second time.
func TestCloseIsHarmlessTwiceAndAfterARun(t *testing.T) {
	app := wireForClose(t, &lines{})
	app.Close()
	app.Close()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- app.Run(ctx) }()
	time.Sleep(300 * time.Millisecond)
	cancel()
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("the run did not stop")
	}
	if err := app.Finish(); err != nil {
		t.Fatalf("finish: %v", err)
	}
	app.Close()
}

// A report that an earlier run left is where it was after a check of the
// configuration: on the penetration-test range the end of a run writes the
// report, and Close does not.
func TestClosingAnEngineLeavesTheReportOfAnEarlierRunWhereItWas(t *testing.T) {
	cfg := manualConfig(t)
	report := filepath.Join(cfg.DataDir, "pentest-report.md")
	const earlier = "# The test of yesterday\n\nA finding that was checked.\n"
	if err := os.MkdirAll(cfg.DataDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(report, []byte(earlier), 0o600); err != nil {
		t.Fatal(err)
	}
	app, err := Wire(Options{Config: cfg, Logf: func(string, ...any) {}})
	if err != nil {
		t.Fatalf("wire: %v", err)
	}
	app.Close()
	got, err := os.ReadFile(report)
	if err != nil {
		t.Fatalf("the report of the earlier run is gone: %v", err)
	}
	if string(got) != earlier {
		t.Fatalf("closing the engine replaced the report of the earlier run:\n%s", got)
	}
}
