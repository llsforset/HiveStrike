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

	"github.com/llsforset/HiveStrike/internal/board"
	"github.com/llsforset/HiveStrike/internal/config"
	"github.com/llsforset/HiveStrike/internal/manual"
	"github.com/llsforset/HiveStrike/internal/testbed"
)

// What the engine does on the manual range: the targets of a scope file are
// its challenges, their addresses are reachable and nothing else is, what
// ends a target is its goals, and no flag is taken.

// manualScope is a scope file with one target that has two goals and one
// that has none.
const manualScope = `title: Portal test
client: Example Ltd.
rules:
  - Test only what is listed here.
forbidden:
  - denial of service
targets:
  - id: web-01
    name: Portal
    address: [10.0.0.11:8443]
    role: Public portal with a login.
    goals:
      - id: shell
        text: Command execution on the web server.
      - id: data
        text: An authorization flaw that reads customer data.
  - id: db-01
    address: [10.0.0.21:3306]
`

// manualConfig is a configuration of the manual range whose model profile
// names no endpoint: the tests of this file make no model call. Its tier is
// fast, the tier every request can fall to: a configuration without it is
// refused (TestModelsButNoneOfTheFastTierRefuseTheEngine).
func manualConfig(t *testing.T) *config.Config {
	t.Helper()
	cfg := testConfig(t)
	cfg.Target = config.TargetManual
	cfg.Manual.ScopeFile = filepath.Join(t.TempDir(), "scope.yaml")
	if err := os.WriteFile(cfg.Manual.ScopeFile, []byte(manualScope), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg.Models = []config.ModelProfile{{ID: "test", Model: "test", Tier: "fast"}}
	return cfg
}

// manualEngine wires an engine on the manual range and syncs it once.
func manualEngine(t *testing.T) *App {
	t.Helper()
	app, err := Wire(Options{Config: manualConfig(t), Logf: func(string, ...any) {}})
	if err != nil {
		t.Fatalf("wire: %v", err)
	}
	t.Cleanup(func() { _ = app.Finish() })
	if err := app.SyncChallenges(context.Background()); err != nil {
		t.Fatalf("sync: %v", err)
	}
	return app
}

// The targets of the scope are the challenges on the board, with their
// addresses, and the range is the manual one.
func TestTheManualRangePutsTheTargetsOfTheScopeOnTheBoard(t *testing.T) {
	app := manualEngine(t)
	chals, err := app.Board().ListChallenges(context.Background())
	if err != nil || len(chals) != 2 {
		t.Fatalf("two targets, two challenges: %v %v", chals, err)
	}
	if app.rng == nil {
		t.Fatal("the engine talks to a range")
	}
	mr, ok := app.rng.(*manual.Range)
	if !ok {
		t.Fatalf("the range is the manual one, got %T", app.rng)
	}
	if app.rangeName() != config.TargetManual {
		t.Fatalf("the page names the range %q", app.rangeName())
	}
	web, _ := app.Board().GetChallenge(context.Background(), "web-01")
	if web.Title != "Portal" || len(web.TargetEndpoints) != 1 || web.TargetEndpoints[0] != "10.0.0.11:8443" {
		t.Fatalf("the target is on the board with its address: %+v", web)
	}
	if _, ok := mr.Scope().Target("db-01"); !ok {
		t.Fatal("the range holds the scope")
	}
}

// The addresses of the targets are reachable for the bees, and nothing else
// is: a host the scope does not name stays closed.
func TestTheAddressesOfTheScopeAreReachableAndNothingElseIs(t *testing.T) {
	app := manualEngine(t)
	sc := app.Scope()
	for _, host := range []string{"10.0.0.11", "10.0.0.21"} {
		if !sc.AllowHostPort(host + ":1") {
			t.Fatalf("%s is a target of the scope and must be reachable", host)
		}
	}
	if sc.AllowHostPort("10.0.0.99:80") {
		t.Fatal("a host the scope does not name is closed")
	}
}

// There is no flag on this range: no platform is wired to take one, the
// capture path is off, and the bee is not offered submit_flag.
func TestNoFlagIsTakenOnTheManualRange(t *testing.T) {
	app := manualEngine(t)
	if app.Arena() != nil {
		t.Fatalf("nothing takes a flag on this range, got %T", app.Arena())
	}
	// The swarm is told that the range takes no flag: it then offers no bee
	// submit_flag and tells none to look for a flag (the bees' own tests).
	if app.Runner().TakesFlags() {
		t.Fatal("the swarm is told that this range takes no flag")
	}
	if app.Runner().CapturePath() {
		t.Fatal("with it the capture path is off: a flag seen in a tool output is not sent anywhere")
	}
}

// reachGoal writes on the board that a bee reached goal of web-01; check
// makes another bee check that fact.
func reachGoal(t *testing.T, app *App, goal string, check bool) {
	t.Helper()
	ctx := context.Background()
	fact, err := app.Board().AddFact(ctx, board.Fact{
		ChallengeID: "web-01", Kind: board.FactKindGoalMet, Title: board.GoalFactTitle(goal), EvidenceArtifactID: "art_goal", CreatorBee: "bee_a",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !check {
		return
	}
	verification, err := app.Board().AddFact(ctx, board.Fact{
		ChallengeID: "web-01", Kind: board.FactKindVerification, Title: "holds", EvidenceArtifactID: "art_goal", CreatorBee: "bee_b",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := app.Board().AddLinkRefs(ctx, "web-01", board.RecFact, verification, []board.RecordRef{{Kind: board.RecFact, ID: fact}}); err != nil {
		t.Fatal(err)
	}
}

// With verification on, a goal counts when another bee checked the fact
// that says it was reached. Until then the target stays open, however many
// goals its bees say they reached.
func TestAGoalCountsWhenAnotherBeeCheckedIt(t *testing.T) {
	app := manualEngine(t)
	ctx := context.Background()
	goalProof(t, app)
	reachGoal(t, app, "shell", false)
	reachGoal(t, app, "data", false)
	if err := app.SyncChallenges(ctx); err != nil {
		t.Fatalf("sync: %v", err)
	}
	if web, _ := app.Board().GetChallenge(ctx, "web-01"); web.Status == board.StatusSolved {
		t.Fatalf("a goal nobody checked does not complete the target: %s", web.Status)
	}
	if list, _ := app.rng.List(ctx); list[0].FlagsAccepted != 0 || list[0].Completed {
		t.Fatalf("the range counts no goal reached yet: %+v", list[0])
	}
	// Both checked by another bee: the target is complete on the range, and
	// the sync marks it solved.
	reachGoal(t, app, "shell", true)
	reachGoal(t, app, "data", true)
	list, _ := app.rng.List(ctx)
	if list[0].FlagsAccepted != 2 || !list[0].Completed {
		t.Fatalf("the range says both goals are reached: %+v", list[0])
	}
	if err := app.SyncChallenges(ctx); err != nil {
		t.Fatalf("sync: %v", err)
	}
	if web, _ := app.Board().GetChallenge(ctx, "web-01"); web.Status != board.StatusSolved {
		t.Fatalf("a target whose goals are reached is solved: %s", web.Status)
	}
	if db, _ := app.Board().GetChallenge(ctx, "db-01"); db.Status == board.StatusSolved {
		t.Fatal("a target with no goal is not complete on that ground")
	}
	// And it stays solved through the next sync.
	if err := app.SyncChallenges(ctx); err != nil {
		t.Fatalf("second sync: %v", err)
	}
	if web, _ := app.Board().GetChallenge(ctx, "web-01"); web.Status != board.StatusSolved {
		t.Fatal("the solved target stays solved")
	}
}

// One goal of two reached and checked leaves the target open.
func TestATargetStaysOpenUntilEveryGoalIsReached(t *testing.T) {
	app := manualEngine(t)
	ctx := context.Background()
	goalProof(t, app)
	reachGoal(t, app, "shell", true)
	if err := app.SyncChallenges(ctx); err != nil {
		t.Fatalf("sync: %v", err)
	}
	if web, _ := app.Board().GetChallenge(ctx, "web-01"); web.Status == board.StatusSolved {
		t.Fatal("one goal of two reached does not complete the target")
	}
	if list, _ := app.rng.List(ctx); list[0].FlagsAccepted != 1 || list[0].Completed {
		t.Fatalf("the range counts one goal reached: %+v", list[0])
	}
}

// With verification off no bee is sent to check a conclusion, so a goal
// would wait for ever: a fact that says it was reached then counts by itself.
func TestWithoutVerificationAGoalCountsWhenItIsReported(t *testing.T) {
	cfg := manualConfig(t)
	cfg.Features.Verification = false
	app, err := Wire(Options{Config: cfg, Logf: func(string, ...any) {}})
	if err != nil {
		t.Fatalf("wire: %v", err)
	}
	t.Cleanup(func() { _ = app.Finish() })
	ctx := context.Background()
	if err := app.SyncChallenges(ctx); err != nil {
		t.Fatalf("sync: %v", err)
	}
	goalProof(t, app)
	reachGoal(t, app, "shell", false)
	reachGoal(t, app, "data", false)
	if err := app.SyncChallenges(ctx); err != nil {
		t.Fatalf("sync: %v", err)
	}
	if web, _ := app.Board().GetChallenge(ctx, "web-01"); web.Status != board.StatusSolved {
		t.Fatalf("without verification a reported goal counts: %s", web.Status)
	}
}

// A scope file that cannot be read refuses the engine at start-up, with the
// reason: nothing is discovered hours into a run.
func TestAScopeFileThatCannotBeReadRefusesTheEngine(t *testing.T) {
	cfg := manualConfig(t)
	if err := os.WriteFile(cfg.Manual.ScopeFile, []byte("title: x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Wire(Options{Config: cfg, Logf: func(string, ...any) {}}); err == nil || !strings.Contains(err.Error(), "no target") {
		t.Fatalf("an empty scope refuses the engine and says why: %v", err)
	}
}

// goalProof puts on the board the artifact a goal fact rests on. A fact
// that is not an origin needs one.
func goalProof(t *testing.T, app *App) {
	t.Helper()
	if _, err := app.Board().AddArtifact(context.Background(), board.Artifact{
		ID: "art_goal", ChallengeID: "web-01", Kind: "tool", FilePath: filepath.Join(t.TempDir(), "proof.txt"), SHA256: "x", SizeBytes: 10,
	}); err != nil {
		t.Fatal(err)
	}
}

// The queen is told that the range takes no flag: its question then says
// that a target is done by its goals.
func TestTheQueenIsToldTheManualRangeTakesNoFlag(t *testing.T) {
	app := manualEngine(t)
	if app.Queen().TakesFlags() {
		t.Fatal("the queen is told that this range takes no flag")
	}
}

// What the engine says of itself when it starts follows the range too: on a
// range that takes no flag no line speaks of a flag handed in through
// submit_flag, and the one that says the capture path is off is still there,
// because a run that sends nothing on its own looks like a run that found
// nothing.
func TestTheStartupLogOnARangeWithoutFlagsSpeaksOfNoSubmission(t *testing.T) {
	var mu sync.Mutex
	lines := []string{}
	logf := func(format string, args ...any) {
		mu.Lock()
		defer mu.Unlock()
		lines = append(lines, fmt.Sprintf(format, args...))
	}
	app, err := Wire(Options{Config: manualConfig(t), Logf: logf})
	if err != nil {
		t.Fatalf("wire: %v", err)
	}
	t.Cleanup(func() { _ = app.Finish() })
	said, took := false, false
	for _, line := range lines {
		if strings.Contains(line, "this range takes no flag") {
			said = true
		}
		if strings.Contains(line, "only what a bee hands in through submit_flag") {
			took = true
		}
	}
	if !said || !strings.Contains(strings.Join(lines, "\n"), "the capture path is off") {
		t.Fatalf("the log says the range takes no flag and that the capture path is off:\n%s", strings.Join(lines, "\n"))
	}
	if took {
		t.Fatalf("no line speaks of a flag handed in through submit_flag on a range without one:\n%s", strings.Join(lines, "\n"))
	}
}

// What the scope file forbids is in force from the start: a command that
// uses one of its techniques is refused by the engine's fence.
func TestTheForbiddenTechniquesOfTheScopeAreInForce(t *testing.T) {
	app := manualEngine(t)
	if got := app.Scope().Forbidden(); len(got) != 1 || got[0] != "denial of service" {
		t.Fatalf("the rules of the scope file are the rules of the fence, as written: %q", got)
	}
	if app.Scope().Refusal("nmap --script http-dos 10.0.0.11 # a denial of service") != "denial of service" {
		t.Fatal("a command that names a forbidden technique is refused by it")
	}
	if app.Scope().Refusal("curl -s http://10.0.0.11/login") != "" {
		t.Fatal("a command that uses none of them is not refused")
	}
}

// A rule that is not a valid expression stops the engine before any bee
// leaves: the operator is told which rule, rather than finding out from a
// command that should have been refused.
func TestARuleThatIsNoExpressionRefusesTheEngine(t *testing.T) {
	cfg := manualConfig(t)
	scope := strings.Replace(manualScope, "  - denial of service\n", "  - denial of service\n  - a(b\n", 1)
	if err := os.WriteFile(cfg.Manual.ScopeFile, []byte(scope), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := Wire(Options{Config: cfg, Logf: func(string, ...any) {}})
	if err == nil || !strings.Contains(err.Error(), "a(b") {
		t.Fatalf("the engine refuses to start and names the rule: %v", err)
	}
}

// The start-up log says how many techniques are forbidden, so a run is not
// left wondering whether the rules were read.
func TestTheStartupLogSaysHowManyTechniquesAreForbidden(t *testing.T) {
	var mu sync.Mutex
	lines := []string{}
	logf := func(format string, args ...any) {
		mu.Lock()
		defer mu.Unlock()
		lines = append(lines, fmt.Sprintf(format, args...))
	}
	app, err := Wire(Options{Config: manualConfig(t), Logf: logf})
	if err != nil {
		t.Fatalf("wire: %v", err)
	}
	t.Cleanup(func() { _ = app.Finish() })
	if !strings.Contains(strings.Join(lines, "\n"), "1 technique(s) are forbidden on this test") {
		t.Fatalf("the log says how many techniques are forbidden:\n%s", strings.Join(lines, "\n"))
	}
}

// The page's view of the range says that it counts goals, names what is
// forbidden, and counts how many targets have every goal reached and
// checked; it speaks of no flag, there or on a challenge's row.
func TestThePageIsToldTheManualRangeCountsGoals(t *testing.T) {
	app := manualEngine(t)
	ctx := context.Background()
	goalProof(t, app)
	reachGoal(t, app, "shell", true)
	reachGoal(t, app, "data", true)
	if err := app.SyncChallenges(ctx); err != nil {
		t.Fatalf("sync: %v", err)
	}
	view := consoleState{app: app}.Range(ctx)
	if !view.Goals {
		t.Fatalf("the page is told that this range counts goals: %+v", view)
	}
	if view.Name != config.TargetManual || view.Lifecycle {
		t.Fatalf("the range is named, and starts nothing: %+v", view)
	}
	if view.Challenges != 2 || view.Completed != 1 {
		t.Fatalf("one of two targets has every goal reached and checked: %+v", view)
	}
	if view.Flags != 0 || view.FlagsTaken != 0 {
		t.Fatalf("the view speaks of no flag on this range: %+v", view)
	}
	if len(view.Forbidden) != 1 || view.Forbidden[0] != "denial of service" {
		t.Fatalf("the page is told what is forbidden on this test: %q", view.Forbidden)
	}
	for _, id := range []string{"web-01", "db-01"} {
		taken, total, listed := consoleState{app: app}.FlagProgress(ctx, id)
		if taken != 0 || total != 0 || listed {
			t.Fatalf("%s: the page is told of no flag on a challenge of this range: %d %d %v", id, taken, total, listed)
		}
	}
}

// A range that takes flags is shown as it was: its flags, and no word of
// goals.
func TestThePageIsToldNothingOfGoalsOnARangeThatTakesFlags(t *testing.T) {
	tb := testbed.New(func(string, ...any) {})
	if err := tb.Start(context.Background()); err != nil {
		t.Fatalf("start testbed: %v", err)
	}
	// Closed here: the engine closes the testbed of its own, not this one.
	t.Cleanup(tb.Close)
	app, err := Wire(Options{Config: rangeConfig(t, config.TargetTSecBench), Local: true, Scripted: true,
		Range: newRehearsalTSecBench(tb, 3), TickInterval: time.Hour, CatalogPath: "../../arsenal/no-catalog.yaml", Logf: func(string, ...any) {}})
	if err != nil {
		t.Fatalf("wire: %v", err)
	}
	t.Cleanup(func() { _ = app.Shutdown(context.Background()) })
	ctx := context.Background()
	if err := app.SyncChallenges(ctx); err != nil {
		t.Fatalf("sync: %v", err)
	}
	view := consoleState{app: app}.Range(ctx)
	if view.Goals || len(view.Forbidden) != 0 || view.Flags == 0 {
		t.Fatalf("a range that takes flags is shown as it was: %+v", view)
	}
	first := tb.Challenges()[0].ID
	taken, total, listed := consoleState{app: app}.FlagProgress(ctx, first)
	if !listed || total < 1 || taken != 0 {
		t.Fatalf("the flags of a challenge are told as they were: %d %d %v", taken, total, listed)
	}
}

// -check reads the scope once and says of each target whether every goal of
// it is reached and checked. Nothing is started, and no word is said of a
// flag.
func TestCheckReadsTheTargetsOfAScope(t *testing.T) {
	app := manualEngine(t)
	ctx := context.Background()
	goalProof(t, app)
	reachGoal(t, app, "shell", true)
	reachGoal(t, app, "data", true)
	st, err := app.CheckRange(ctx)
	if err != nil || st == nil {
		t.Fatalf("a range whose list says how far each target is is read: %v %v", st, err)
	}
	line := st.String()
	for _, want := range []string{"2 targets, 1 with every goal reached and checked", "nothing is started",
		"web-01: every goal reached and checked", "db-01: goals not all reached and checked"} {
		if !strings.Contains(line, want) {
			t.Fatalf("the check says %q:\n%s", want, line)
		}
	}
	if strings.Contains(line, "flag") || st.Flags != 0 || st.FlagsTaken != 0 || st.Started != 0 {
		t.Fatalf("nothing is said of a flag or of a started target on this range:\n%s", line)
	}
	// Each target is read on a line of its own, after the first line.
	for _, name := range []string{"web-01: ", "db-01: "} {
		if !strings.Contains(line, "\n  "+name) {
			t.Fatalf("each target starts a line of its own, %q does not:\n%s", name, line)
		}
	}
}
