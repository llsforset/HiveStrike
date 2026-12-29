package app

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/llsforset/blacklance/internal/arena"

	"github.com/llsforset/blacklance/internal/config"
	"github.com/llsforset/blacklance/internal/testbed"
)

// What the management page reads of the range. It all comes from what the
// engine holds: the coordinator's last list, the board and the clock. A page
// that polls must not ask the range for anything, and what it shows must be
// what the last list said.

// rangeConfig is a configuration that wires an engine without a model call:
// one profile is named so that the wiring is complete, and no request reaches
// it.
func rangeConfig(t *testing.T, target string) *config.Config {
	t.Helper()
	cfg := testConfig(t)
	cfg.Target = target
	cfg.Models = []config.ModelProfile{{ID: "fast", Tier: "fast", Model: "none", BaseURL: "http://127.0.0.1:1/v1", APIKeyEnv: "BLACKLANCE_TEST_KEY"}}
	return cfg
}

// An engine on the built-in testbed names it as its range, with no deadline:
// the testbed ends when the run does.
func TestThePageIsToldTheTestbedIsTheRange(t *testing.T) {
	app, err := Wire(Options{Config: rangeConfig(t, config.TargetLocal), Local: true, CatalogPath: "../../arsenal/no-catalog.yaml", Logf: func(string, ...any) {}})
	if err != nil {
		t.Fatalf("wire: %v", err)
	}
	t.Cleanup(func() { _ = app.Shutdown(context.Background()) })
	v := app.rangeView(context.Background())
	if v.Name != config.TargetLocal || v.Deadline != 0 || v.Over {
		t.Fatalf("the testbed is the range, with no deadline: %+v", v)
	}
}

// An engine with no range answers an empty view, and its page shows no range.
func TestAnEngineWithoutARangeHasAnEmptyView(t *testing.T) {
	app, err := Wire(Options{Config: rangeConfig(t, ""), CatalogPath: "../../arsenal/no-catalog.yaml", Logf: func(string, ...any) {}})
	if err != nil {
		t.Fatalf("wire: %v", err)
	}
	t.Cleanup(func() { _ = app.Shutdown(context.Background()) })
	v := app.rangeView(context.Background())
	if v.Name != "" || v.Lifecycle || v.Challenges != 0 || len(v.Targets) != 0 {
		t.Fatalf("an engine without a range answers an empty view, got %+v", v)
	}
}

// An engine on a range that starts its targets tells the page what it holds
// of that range: its name, its slots, the progress of its last list, and the
// deadline of the task. Reading the view asks the range for nothing.
func TestThePageReadsTheRangeFromWhatTheEngineHolds(t *testing.T) {
	tb := testbed.New(func(string, ...any) {})
	if err := tb.Start(context.Background()); err != nil {
		t.Fatalf("start testbed: %v", err)
	}
	// This testbed stands for the range; the engine has one of its own, which
	// it closes. This one is closed here, or its targets outlive the test.
	t.Cleanup(tb.Close)
	rng := newRehearsalTSecBench(tb, 3)
	cfg := rangeConfig(t, config.TargetTSecBench)
	cfg.TaskDeadline = 6 * time.Hour
	app, err := Wire(Options{Config: cfg, Local: true, Scripted: true, Range: rng,
		TickInterval: time.Hour, CatalogPath: "../../arsenal/no-catalog.yaml", Logf: func(string, ...any) {}})
	if err != nil {
		t.Fatalf("wire: %v", err)
	}
	t.Cleanup(func() { _ = app.Shutdown(context.Background()) })
	ctx := context.Background()
	if err := app.SyncChallenges(ctx); err != nil {
		t.Fatalf("sync: %v", err)
	}
	total := len(tb.Challenges())
	// The first read asks nothing of the range: it comes after the sync.
	before := rng.listCount()
	v := consoleState{app: app}.Range(ctx)
	if got := rng.listCount(); got != before {
		t.Fatalf("the page asked the range for its list: %d reads before, %d after", before, got)
	}
	if v.Name != config.TargetTSecBench || !v.Lifecycle || v.Slots != 3 {
		t.Fatalf("the range is named with its slots: %+v", v)
	}
	if v.Challenges != total || v.Flags != total || v.FlagsTaken != 0 || v.Completed != 0 {
		t.Fatalf("the progress is that of the last list (%d challenges): %+v", total, v)
	}
	if v.Deadline != 6*60*60 || v.SecondsLeft <= 0 || v.SecondsLeft > 6*60*60 {
		t.Fatalf("the task deadline is on the view: %+v", v)
	}
	if v.Hints != config.HintsLastResort || v.CapturePath || !v.Penalises {
		t.Fatalf("hints as a last resort, no capture path, and a range that penalises: %+v", v)
	}
	if len(v.Targets) != 0 {
		t.Fatalf("nothing is started before the commander sends a operator: %+v", v.Targets)
	}
}

// A rehearsal on a range that was named says so, wherever the engine's mode
// is read: the log, the report and the page. "local testbed" alone told the
// operator that the built-in targets were what was being fought when a range
// with targets of its own was.
func TestTheModeNamesTheRangeThatWasNamed(t *testing.T) {
	tb := testbed.New(func(string, ...any) {})
	if err := tb.Start(context.Background()); err != nil {
		t.Fatalf("start testbed: %v", err)
	}
	t.Cleanup(tb.Close)
	wire := func(t *testing.T, target string, rng arena.Range) string {
		t.Helper()
		app, err := Wire(Options{Config: rangeConfig(t, target), Local: true, Scripted: true, Range: rng,
			TickInterval: time.Hour, CatalogPath: "../../arsenal/no-catalog.yaml", Logf: func(string, ...any) {}})
		if err != nil {
			t.Fatalf("wire: %v", err)
		}
		defer app.Shutdown(context.Background())
		return app.Mode()
	}
	// The built-in testbed as the range: the mode is what it always was.
	if got := wire(t, config.TargetLocal, nil); got != "local testbed, scripted model" {
		t.Fatalf("on the testbed the mode is what it was, got %q", got)
	}
	// A range named in front of the built-in targets: the mode names it.
	got := wire(t, config.TargetTSecBench, newRehearsalTSecBench(tb, 3))
	if !strings.Contains(got, config.TargetTSecBench) {
		t.Fatalf("a rehearsal on the %s range names it in the mode, got %q", config.TargetTSecBench, got)
	}
}

// The number of resets a challenge's target may have is the configuration's,
// on the coordinator that makes the calls and nowhere else: a run never
// resets more often than the operator allowed, and with zero never.
func TestTheEngineResetsATargetOnlyAsOftenAsConfigured(t *testing.T) {
	tb := testbed.New(func(string, ...any) {})
	if err := tb.Start(context.Background()); err != nil {
		t.Fatalf("start testbed: %v", err)
	}
	t.Cleanup(tb.Close)
	for _, tc := range []struct {
		resets int
	}{
		{0}, {1}, {2},
	} {
		cfg := rangeConfig(t, config.TargetTSecBench)
		cfg.TSecBench = config.TSecBenchSettings{Hints: config.HintsLastResort, ResetsPerChallenge: tc.resets}
		app, err := Wire(Options{Config: cfg, Local: true, Scripted: true, Range: newRehearsalTSecBench(tb, 3),
			TickInterval: time.Hour, CatalogPath: "../../arsenal/no-catalog.yaml", Logf: func(string, ...any) {}})
		if err != nil {
			t.Fatalf("wire: %v", err)
		}
		if got := app.coord.ResetsLeft("web-01"); got != tc.resets {
			t.Errorf("resets_per_challenge %d: a challenge may be reset %d times, the engine says %d", tc.resets, tc.resets, got)
		}
		app.Shutdown(context.Background())
	}
}
