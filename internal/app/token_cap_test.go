package app

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/llsforset/blacklance/internal/board"
	"github.com/llsforset/blacklance/internal/commander"
)

// waitFor polls what until it holds, and fails the test naming what when it
// does not in time.
func waitFor(t *testing.T, limit time.Duration, what string, holds func() bool) {
	t.Helper()
	deadline := time.Now().Add(limit)
	for !holds() {
		if time.Now().After(deadline) {
			t.Fatalf("gave up waiting for %s", what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// cappedEngine is an engine whose token caps are small enough for a test. Its
// log is kept, so that a test reads what the engine said.
func cappedEngine(t *testing.T, challengeCap, runCap int64) (*App, *board.Board, *logLines) {
	t.Helper()
	cfg := testConfig(t)
	cfg.ChallengeTokenCap, cfg.RunTokenCap = challengeCap, runCap
	// Behind a lock: the engine logs from the goroutines of its operators while
	// the test reads the log from its own.
	logged := newLogLines()
	app, err := Wire(Options{Config: cfg, Scripted: true, Local: true, Logf: logged.logf})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = app.Finish() })
	return app, app.board, logged
}

// The token caps are insurance. When a challenge has spent what it is allowed
// in a run, its operators are stopped and it is parked, and the log says why: the
// squad was sent at it with nothing left to learn in the second real run, and
// spent one and a half million tokens on each of three operators that did the same
// thing.
func TestAChallengeIsParkedWhenItSpentItsTokens(t *testing.T) {
	app, b, logged := cappedEngine(t, 1_000_000, 10_000_000)
	ctx := context.Background()
	for _, id := range []string{"c-spent", "c-quiet"} {
		if err := b.UpsertChallenge(ctx, board.Challenge{ID: id, Title: id, Status: board.StatusSquad, BasePoints: 100}); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 6; i++ {
		if err := b.RecordTokenUsage(ctx, board.TokenUsageEntry{ChallengeID: "c-spent", OperatorID: "operator", ModelID: "m", Tier: "fast", PromptTokens: 200_000, CompletionTokens: 0}); err != nil {
			t.Fatal(err)
		}
	}
	if err := app.holdTokenCaps(ctx); err != nil {
		t.Fatalf("caps: %v", err)
	}
	spent, err := b.GetChallenge(ctx, "c-spent")
	if err != nil || spent.Status != board.StatusParked {
		t.Fatalf("a challenge that spent its tokens is parked: %+v %v", spent, err)
	}
	quiet, err := b.GetChallenge(ctx, "c-quiet")
	if err != nil || quiet.Status == board.StatusParked {
		t.Fatalf("a challenge that spent nothing is left alone: %+v %v", quiet, err)
	}
	if !strings.Contains(logged.text(), "c-spent") || !strings.Contains(logged.text(), "challenge_token_cap") {
		t.Fatalf("the log does not say which challenge was parked and why:\n%s", logged.text())
	}
}

// When the whole run has spent what it is allowed, the engine says that the
// run is over for that reason.
func TestTheRunEndsWhenItSpentItsTokens(t *testing.T) {
	app, b, logged := cappedEngine(t, 10_000_000, 10_000_000)
	ctx := context.Background()
	if err := b.UpsertChallenge(ctx, board.Challenge{ID: "c", Title: "c", Status: board.StatusSquad, BasePoints: 100}); err != nil {
		t.Fatal(err)
	}
	// 60 requests reach the least run cap there is.
	for i := 0; i < 60; i++ {
		if err := b.RecordTokenUsage(ctx, board.TokenUsageEntry{ChallengeID: "c", OperatorID: "operator", ModelID: "m", Tier: "fast", PromptTokens: 200_000, CompletionTokens: 0}); err != nil {
			t.Fatal(err)
		}
	}
	if err := app.holdTokenCaps(ctx); err != nil {
		t.Fatalf("caps: %v", err)
	}
	if !app.runCapped() {
		t.Fatal("a run that spent its tokens is not marked as ended for that reason")
	}
	if !strings.Contains(logged.text(), "run_token_cap") {
		t.Fatalf("the log does not say the run ended on its token cap:\n%s", logged.text())
	}
	if c, _ := b.GetChallenge(ctx, "c"); c.Status != board.StatusSquad {
		t.Fatalf("a challenge is parked when the run is capped, not before the run ends: %+v", c)
	}
}

// Parking a challenge that spent its tokens also stops the operator that is at
// work on it. The first version of the check only changed the status: the operator
// went on asking the model until its time was up, which is what the cap is
// there to prevent.
func TestTheOperatorOnAChallengeIsStoppedWhenTheChallengeSpentItsTokens(t *testing.T) {
	app, b, logged := cappedEngine(t, 1_000_000, 10_000_000)
	ctx := context.Background()
	// A challenge the scripted model works on step by step, and the one with
	// the longest solution, five commands: its operator is still at work when the
	// cap is reached. A challenge the model has no solution for ends its operator at
	// once, and the shortest solution takes two commands in under a second.
	if err := app.SyncChallenges(ctx); err != nil {
		t.Fatal(err)
	}
	c, err := b.GetChallenge(ctx, "social-01")
	if err != nil {
		t.Fatal(err)
	}
	// The model takes its time, as a real one does.
	app.gateway.SetDelay(300 * time.Millisecond)
	if err := app.spawner.SpawnForStage(ctx, *c, commander.StageDecision{Action: commander.ActionBlitz, Tier: "fast"}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 20*time.Second, "a operator to be at work on "+c.ID, func() bool { return app.spawner.RunningOperators(c.ID) == 1 })
	// The operator is stopped while it works, and not as it leaves: it is waited
	// for until it has run two commands of the solution.
	turns := func() int {
		n := 0
		for _, id := range app.spawner.RunningOperatorIDs() {
			n += len(app.spawner.OperatorCalls(id))
		}
		return n
	}
	waitFor(t, 30*time.Second, "the operator to have run two commands", func() bool { return turns() >= 2 })
	// The model now takes long on every reply, so that the operator is still at
	// work when the cap stops it. Otherwise the scripted solution takes five
	// commands in under two seconds, the flag is taken, and the operator ends
	// "cancelled" because its challenge is solved, which is not the cap.
	app.gateway.SetDelay(20 * time.Second)
	for i := 0; i < 6; i++ {
		if err := b.RecordTokenUsage(ctx, board.TokenUsageEntry{ChallengeID: c.ID, OperatorID: "operator", ModelID: "m", Tier: "fast", PromptTokens: 200_000, CompletionTokens: 0}); err != nil {
			t.Fatal(err)
		}
	}
	if err := app.holdTokenCaps(ctx); err != nil {
		t.Fatalf("caps: %v", err)
	}
	waitFor(t, 20*time.Second, "the operator on "+c.ID+" to be stopped", func() bool { return app.spawner.RunningOperators(c.ID) == 0 })
	// The outcome says who ended the operator: "cancelled" is the engine's word,
	// and a operator that gave up on its own ends another way.
	runs, err := b.OperatorRunsOf(ctx, c.ID)
	if err != nil || len(runs) != 1 {
		t.Fatalf("one operator ran on %s: %+v %v", c.ID, runs, err)
	}
	if runs[0].Outcome != "cancelled" || runs[0].Turns >= 5 || strings.Contains(logged.text(), "[flag] accepted") {
		t.Fatalf("the operator was not stopped by the engine while at work: it ended as %q after %d turns. Log:\n%s", runs[0].Outcome, runs[0].Turns, logged.text())
	}
}

// Under the caps nothing happens: the run goes on, and no challenge is touched.
func TestUnderTheCapsNothingIsTouched(t *testing.T) {
	app, b, logged := cappedEngine(t, 50_000_000, 300_000_000)
	ctx := context.Background()
	if err := b.UpsertChallenge(ctx, board.Challenge{ID: "c", Title: "c", Status: board.StatusSquad, BasePoints: 100}); err != nil {
		t.Fatal(err)
	}
	if err := b.RecordTokenUsage(ctx, board.TokenUsageEntry{ChallengeID: "c", OperatorID: "operator", ModelID: "m", Tier: "fast", PromptTokens: 200_000, CompletionTokens: 0}); err != nil {
		t.Fatal(err)
	}
	if err := app.holdTokenCaps(ctx); err != nil {
		t.Fatalf("caps: %v", err)
	}
	if app.runCapped() {
		t.Fatal("a run under its caps is marked as ended")
	}
	if c, _ := b.GetChallenge(ctx, "c"); c.Status != board.StatusSquad {
		t.Fatalf("a challenge under its cap was touched: %+v", c)
	}
	// The start-up line names the caps; under them nothing is said to have
	// reached one.
	if strings.Contains(logged.text(), "reached ") {
		t.Fatalf("under the caps nothing is said to have reached one:\n%s", logged.text())
	}
}

// The report shows what each operator was asked to carry: its requests, what they
// carried in all, and the largest of them. A total of 1,739,999 tokens in 57
// requests, the most a operator asked for in the second real run, reads as work;
// that no request was above 47,437 says it was the same history sent again.
func TestTheReportShowsWhatEachOperatorCarried(t *testing.T) {
	app, b, _ := cappedEngine(t, 1_000_000, 10_000_000)
	ctx := context.Background()
	if err := b.UpsertChallenge(ctx, board.Challenge{ID: "c", Title: "c", Status: board.StatusSquad, BasePoints: 100}); err != nil {
		t.Fatal(err)
	}
	if err := b.StartOperatorRun(ctx, board.OperatorRun{ID: "b-heavy", ChallengeID: "c", Role: "blitz", StartedAt: 1, StartedNS: 1}); err != nil {
		t.Fatal(err)
	}
	if err := b.StartOperatorRun(ctx, board.OperatorRun{ID: "b-light", ChallengeID: "c", Role: "exploit", StartedAt: 2, StartedNS: 2}); err != nil {
		t.Fatal(err)
	}
	for _, n := range []int{10_000, 30_000, 20_000} {
		if err := b.RecordTokenUsage(ctx, board.TokenUsageEntry{ChallengeID: "c", OperatorID: "b-heavy", ModelID: "m", Tier: "fast", PromptTokens: n, CompletionTokens: 0}); err != nil {
			t.Fatal(err)
		}
	}
	if err := b.RecordTokenUsage(ctx, board.TokenUsageEntry{ChallengeID: "c", OperatorID: "b-light", ModelID: "m", Tier: "fast", PromptTokens: 900, CompletionTokens: 0}); err != nil {
		t.Fatal(err)
	}
	r := app.Report()
	if r == nil || len(r.Challenges) != 1 {
		t.Fatalf("report: %+v", r)
	}
	// Under the caps the report says what they are and that nothing reached them.
	for _, want := range []string{"challenge_token_cap 1,000,000", "run_token_cap 10,000,000"} {
		if !strings.Contains(r.Markdown(), want) {
			t.Fatalf("the report does not say %q:\n%s", want, r.Markdown())
		}
	}
	md := r.Markdown()
	for _, want := range []string{
		"| b-heavy | blitz | 3 | 60,000 | 30,000 |",
		"| b-light | exploit | 1 | 900 | 900 |",
	} {
		if !strings.Contains(md, want) {
			t.Fatalf("the report does not show what each operator carried, missing %q:\n%s", want, md)
		}
	}
}

// When a cap was reached the report says which, and what it stopped.
func TestTheReportSaysWhenACapWasReached(t *testing.T) {
	app, b, _ := cappedEngine(t, 1_000_000, 10_000_000)
	ctx := context.Background()
	for _, id := range []string{"c-spent", "c-quiet"} {
		if err := b.UpsertChallenge(ctx, board.Challenge{ID: id, Title: id, Status: board.StatusSquad, BasePoints: 100}); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 6; i++ {
		if err := b.RecordTokenUsage(ctx, board.TokenUsageEntry{ChallengeID: "c-spent", OperatorID: "operator", ModelID: "m", Tier: "fast", PromptTokens: 200_000, CompletionTokens: 0}); err != nil {
			t.Fatal(err)
		}
	}
	if err := app.holdTokenCaps(ctx); err != nil {
		t.Fatalf("caps: %v", err)
	}
	md := app.Report().Markdown()
	// The challenge that reached its cap is named, with what it spent; the
	// other one is not said to have reached anything.
	for _, want := range []string{"c-spent reached challenge_token_cap: 1,200,000 tokens of 1,000,000"} {
		if !strings.Contains(md, want) {
			t.Fatalf("the report does not say %q:\n%s", want, md)
		}
	}
	if strings.Contains(md, "c-quiet reached") {
		t.Fatalf("a challenge under its cap is not said to have reached it:\n%s", md)
	}
}

// When the run itself reached its cap the report says the run ended there.
func TestTheReportSaysWhenTheRunEndedOnItsCap(t *testing.T) {
	app, b, _ := cappedEngine(t, 10_000_000, 10_000_000)
	ctx := context.Background()
	if err := b.UpsertChallenge(ctx, board.Challenge{ID: "c", Title: "c", Status: board.StatusSquad, BasePoints: 100}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 60; i++ {
		if err := b.RecordTokenUsage(ctx, board.TokenUsageEntry{ChallengeID: "c", OperatorID: "operator", ModelID: "m", Tier: "fast", PromptTokens: 200_000, CompletionTokens: 0}); err != nil {
			t.Fatal(err)
		}
	}
	if err := app.holdTokenCaps(ctx); err != nil {
		t.Fatalf("caps: %v", err)
	}
	md := app.Report().Markdown()
	if !strings.Contains(md, "The run ended on run_token_cap: 12,000,000 tokens of 10,000,000.") {
		t.Fatalf("the report does not say the run ended on its cap:\n%s", md)
	}
}

// A configuration that says nothing of the caps has none. Load fills the
// defaults, but a configuration built without it holds zeros, and a zero read
// as a cap ended every rehearsal on its first tick: "the run reached
// run_token_cap: 0 tokens of 0".
func TestACapLeftOutIsNoCap(t *testing.T) {
	app, b, logged := cappedEngine(t, 0, 0)
	ctx := context.Background()
	if err := b.UpsertChallenge(ctx, board.Challenge{ID: "c", Title: "c", Status: board.StatusSquad, BasePoints: 100}); err != nil {
		t.Fatal(err)
	}
	if err := b.RecordTokenUsage(ctx, board.TokenUsageEntry{ChallengeID: "c", OperatorID: "operator", ModelID: "m", Tier: "fast", PromptTokens: 200_000, CompletionTokens: 0}); err != nil {
		t.Fatal(err)
	}
	if err := app.holdTokenCaps(ctx); err != nil {
		t.Fatalf("caps: %v", err)
	}
	if app.runCapped() {
		t.Fatalf("a run with no cap set is ended:\n%s", logged.text())
	}
	if c, _ := b.GetChallenge(ctx, "c"); c.Status != board.StatusSquad {
		t.Fatalf("a challenge with no cap set is parked: %+v", c)
	}
}

// The start-up line of the engine says every budget it runs with. The token
// caps belong to it: a setting that was written and not read looks the same
// as one that was never written, unless the engine repeats what it read.
func TestTheStartUpLineSaysTheTokenCaps(t *testing.T) {
	app, _, logged := cappedEngine(t, 2_000_000, 40_000_000)
	_ = app
	for _, want := range []string{"challenge_token_cap 2,000,000", "run_token_cap 40,000,000"} {
		if !strings.Contains(logged.text(), want) {
			t.Fatalf("the engine does not say %q when it starts:\n%s", want, logged.text())
		}
	}
}
