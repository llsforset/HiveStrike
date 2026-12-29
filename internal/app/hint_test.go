package app

import (
	"context"
	"testing"
	"time"

	"github.com/llsforset/blacklance/internal/board"
	"github.com/llsforset/blacklance/internal/config"
)

// The hint gate is the engine's: it is built over the board and the clock
// of a wired engine, and set on the commander for the TSecBench range, whose
// hints cost score. These are the gate on a wired engine; the rule it
// follows is tried on its own in hint_rule_test.go.

// Reading hints can be switched off altogether. Whatever the board holds,
// the gate then says no.
func TestHintsCanBeSwitchedOff(t *testing.T) {
	off := testConfig(t)
	off.Target, off.BenchmarkBaseURL, off.BenchmarkToken = config.TargetTSecBench, "http://127.0.0.1:1", "TOKEN"
	off.TSecBench = config.TSecBenchSettings{Hints: config.HintsNever}
	off.TaskDeadline = time.Hour
	// A profile is named so that the wiring is complete; no request reaches it.
	off.Models = []config.ModelProfile{{ID: "fast", Tier: "fast", Model: "none", BaseURL: "http://127.0.0.1:1/v1", APIKeyEnv: "BLACKLANCE_TEST_KEY"}}
	app, err := Wire(Options{Config: off, CatalogPath: "../../arsenal/no-catalog.yaml", Logf: func(string, ...any) {}})
	if err != nil {
		t.Fatalf("wire: %v", err)
	}
	t.Cleanup(func() { _ = app.Shutdown(context.Background()) })
	if app.hintGate(off)("c1") {
		t.Fatal("with hints switched off, no hint is a last resort, whatever the board says")
	}
}

// The gate is the TSecBench range's: it is set on the commander for an engine on
// that range, and for no other. On the competition platform the commander still
// weighs a hint against the challenge's points, which that platform names
// with the challenge.
func TestTheHintGateIsSetOnTheTSecBenchRangeOnly(t *testing.T) {
	wire := func(t *testing.T, target string) *App {
		t.Helper()
		cfg := testConfig(t)
		cfg.Target = target
		cfg.ArenaBaseURL, cfg.ArenaToken = "http://127.0.0.1:1", "TOKEN"
		cfg.BenchmarkBaseURL, cfg.BenchmarkToken = "http://127.0.0.1:1", "TOKEN"
		cfg.Models = []config.ModelProfile{{ID: "fast", Tier: "fast", Model: "none", BaseURL: "http://127.0.0.1:1/v1", APIKeyEnv: "BLACKLANCE_TEST_KEY"}}
		app, err := Wire(Options{Config: cfg, CatalogPath: "../../arsenal/no-catalog.yaml", Logf: func(string, ...any) {}})
		if err != nil {
			t.Fatalf("wire: %v", err)
		}
		t.Cleanup(func() { _ = app.Shutdown(context.Background()) })
		return app
	}
	if !wire(t, config.TargetTSecBench).Commander().GatedHints() {
		t.Fatal("on the TSecBench range the commander asks before a hint is read")
	}
	if wire(t, config.TargetAliCTF).Commander().GatedHints() {
		t.Fatal("on the competition platform the commander decides as it always did")
	}
}

// A hint that is a last resort is read late in the task for a challenge
// with nothing taken on it. The gate is tried on a wired engine, with what
// the board holds set by hand: one challenge solved, one with no flag.
func TestTheGateSaysYesForAChallengeWithNothingLateInTheTask(t *testing.T) {
	cfg := testConfig(t)
	cfg.Target, cfg.BenchmarkBaseURL, cfg.BenchmarkToken = config.TargetTSecBench, "http://127.0.0.1:1", "TOKEN"
	cfg.TaskDeadline = time.Nanosecond
	cfg.Models = []config.ModelProfile{{ID: "fast", Tier: "fast", Model: "none", BaseURL: "http://127.0.0.1:1/v1", APIKeyEnv: "BLACKLANCE_TEST_KEY"}}
	app, err := Wire(Options{Config: cfg, CatalogPath: "../../arsenal/no-catalog.yaml", Logf: func(string, ...any) {}})
	if err != nil {
		t.Fatalf("wire: %v", err)
	}
	t.Cleanup(func() { _ = app.Shutdown(context.Background()) })
	ctx := context.Background()
	_ = app.Board().UpsertChallenge(ctx, board.Challenge{ID: "done", Title: "t", Status: board.StatusSolved})
	_ = app.Board().UpsertChallenge(ctx, board.Challenge{ID: "stuck", Title: "t", Status: board.StatusSquad})
	// A deadline of a nanosecond is over before the question is asked, so
	// the task is as late as it can be.
	if !app.hintGate(cfg)("stuck") {
		t.Fatal("a challenge with no flag, late in a task where something was solved, may have its hint")
	}
	if app.hintGate(cfg)("done") {
		t.Fatal("a challenge the board holds as solved has no use for a hint")
	}
}
