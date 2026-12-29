package app

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/llsforset/blacklance/internal/board"
	"github.com/llsforset/blacklance/internal/commander"
	"github.com/llsforset/blacklance/internal/config"
)

// A challenge the operators cannot solve, on a range that starts its targets:
// before the commander gives it up it has its target reset, as many times as the
// configuration allows, and then it is parked. The whole engine does this:
// the commander asks, the coordinator closes and the range answers, and the next
// operator sent at the challenge starts a new target.

// wornOut brings a challenge to the line where the ladder parks it. The line
// is read from the configuration the engine runs with, so that the challenge
// stands there whatever the challenge budget is.
func wornOut(t *testing.T, app *App, id string) {
	t.Helper()
	if err := app.Board().SetActiveElapsed(context.Background(), id, int64((commander.ChallengeBudget(app.cfg.ChallengeBudget) + time.Minute).Seconds())); err != nil {
		t.Fatalf("set the active time of %s: %v", id, err)
	}
}

// A challenge that refuses every flag has its target reset as often as the
// configuration allows, a close and a new start each time, and is parked
// only after the last of them.
func TestAChallengeTheOperatorsCannotSolveHasItsTargetResetThenIsParked(t *testing.T) {
	rng := newRehearsalTSecBench(nil, 3)
	rng.stubborn["web-01"] = true
	cfg := testConfig(t)
	cfg.TSecBench = config.TSecBenchSettings{Hints: config.HintsNever, ResetsPerChallenge: 2}
	// The engine writes its log from its own goroutines, so the lines the
	// test counts are kept under a lock. Only the engine's own lines come
	// this way (the coordinator's, the runner's); the commander writes to the
	// standard log.
	var logMu sync.Mutex
	var lines []string
	withLines := func(fn func([]string)) {
		logMu.Lock()
		defer logMu.Unlock()
		fn(append([]string(nil), lines...))
	}
	app, err := Wire(Options{
		Config: cfg, Local: true, Scripted: true, Range: rng,
		TickInterval: 250 * time.Millisecond, CatalogPath: "../../arsenal/catalog.yaml",
		Logf: func(format string, args ...any) {
			line := fmt.Sprintf(format, args...)
			t.Log(line)
			logMu.Lock()
			lines = append(lines, line)
			logMu.Unlock()
		},
	})
	if err != nil {
		t.Fatalf("wire: %v", err)
	}
	t.Cleanup(func() { _ = app.Shutdown(context.Background()) })
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- app.Run(ctx) }()
	// A challenge that was parked is unfrozen by the endgame once every other
	// challenge is done, and that unfreezing is written on the board: a budget
	// bonus. It is the mark that the challenge has been parked, and the
	// moment from which no reset may be made for it any more: the resets are
	// what the commander tries before it parks a challenge.
	endgame := func() bool {
		ch, err := app.Board().GetChallenge(context.Background(), "web-01")
		return err == nil && ch.BudgetBonusSec > 0
	}
	saw := func() string {
		ch, _ := app.Board().GetChallenge(context.Background(), "web-01")
		starts, stops := rng.callsFor("web-01")
		_, _, wrong, _ := rng.counters()
		return "status=" + string(ch.Status) + " active=" + fmt.Sprint(time.Duration(ch.ActiveElapsedSec)*time.Second) +
			" starts=" + fmt.Sprint(starts) + " stops=" + fmt.Sprint(stops) + " wrong=" + fmt.Sprint(wrong)
	}
	// The challenge's budget runs out while the others are being solved. The
	// run ends when every challenge is solved or parked, and the commander does
	// not park this one before it has used its resets.
	for i := 0; i < 400 && !endgame(); i++ {
		if ch, err := app.Board().GetChallenge(context.Background(), "web-01"); err == nil && ch.Status != board.StatusPending {
			wornOut(t, app, "web-01")
		}
		select {
		case err := <-done:
			t.Fatalf("the run ended before web-01 was parked: %v; %s", err, saw())
		case <-time.After(250 * time.Millisecond):
		}
	}
	if !endgame() {
		t.Fatalf("web-01 was not parked, so the endgame never unfroze it: %s", saw())
	}
	// The commander reset its target before it parked it, and not after.
	// Every reset the configuration allows was made before the challenge was
	// parked, and none after it: the resets are what stands between a
	// challenge and its parking.
	resetLines := 0
	withLines(func(ls []string) {
		for _, l := range ls {
			if strings.Contains(l, "[range] reset web-01") {
				resetLines++
			}
		}
	})
	if resetLines != 2 {
		t.Fatalf("the target of web-01 is reset exactly as often as configured before the challenge is parked: %d resets in the log", resetLines)
	}
	starts, stops := rng.callsFor("web-01")
	// Two resets close and restart twice; parking releases the slot before
	// endgame starts it again.
	if stops < 2 || starts < 3 {
		t.Fatalf("two resets are at least two closes and three starts: starts=%d stops=%d", starts, stops)
	}
	if resets := app.coord.ResetsLeft("web-01"); resets != 0 {
		t.Fatalf("every reset allowed was used: %d left", resets)
	}
	if rng.hintsRead("web-01") != 0 {
		t.Fatalf("no hint was read for a challenge whose target can be reset")
	}
}

// A challenge that cannot be solved is parked with no reset at all when the
// configuration allows none.
func TestNoTargetIsResetWhenTheConfigurationAllowsNone(t *testing.T) {
	rng := newRehearsalTSecBench(nil, 3)
	rng.stubborn["web-01"] = true
	cfg := testConfig(t)
	cfg.TSecBench = config.TSecBenchSettings{Hints: config.HintsNever, ResetsPerChallenge: 0}
	var logMu sync.Mutex
	var lines []string
	app, err := Wire(Options{
		Config: cfg, Local: true, Scripted: true, Range: rng,
		TickInterval: 250 * time.Millisecond, CatalogPath: "../../arsenal/catalog.yaml",
		Logf: func(format string, args ...any) {
			logMu.Lock()
			lines = append(lines, fmt.Sprintf(format, args...))
			logMu.Unlock()
		},
	})
	if err != nil {
		t.Fatalf("wire: %v", err)
	}
	t.Cleanup(func() { _ = app.Shutdown(context.Background()) })
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- app.Run(ctx) }()
	deadline := time.Now().Add(120 * time.Second)
	for {
		ch, err := app.Board().GetChallenge(context.Background(), "web-01")
		// The endgame's unfreezing marks that the challenge was parked.
		if err == nil && ch.BudgetBonusSec > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("web-01 was not parked in time")
		}
		if err == nil && ch.Status != board.StatusPending {
			wornOut(t, app, "web-01")
		}
		select {
		case err := <-done:
			t.Fatalf("the run ended before web-01 was parked: %v", err)
		case <-time.After(250 * time.Millisecond):
		}
	}
	logMu.Lock()
	resetLines := 0
	for _, l := range lines {
		if strings.Contains(l, "[range] reset web-01") {
			resetLines++
		}
	}
	logMu.Unlock()
	if resetLines != 0 {
		t.Fatalf("no reset is allowed, yet %d reset lines were logged", resetLines)
	}
	if _, stops := rng.callsFor("web-01"); stops < 1 {
		t.Fatalf("parking must release the target slot so waiting challenges can start: stops=%d", stops)
	}
}
