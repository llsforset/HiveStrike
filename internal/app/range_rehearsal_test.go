package app

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/llsforset/blacklance/internal/arena"
	"github.com/llsforset/blacklance/internal/board"
	"github.com/llsforset/blacklance/internal/commander"
	"github.com/llsforset/blacklance/internal/config"
)

// rehearseOnRange wires the whole engine on the built-in testbed behind a
// range that starts and closes its targets, runs it with the scripted model
// until every challenge is complete on the range, and stops it cleanly.
func rehearseOnRange(t *testing.T, rng *rehearsalTSecBench, change func(*config.Config)) *rehearsal {
	t.Helper()
	cfg := testConfig(t)
	if change != nil {
		change(cfg)
	}
	app, err := Wire(Options{
		Config: cfg, Local: true, Scripted: true, Range: rng,
		TickInterval: 250 * time.Millisecond, CatalogPath: "../../arsenal/catalog.yaml",
		Logf: func(format string, args ...any) { t.Logf(format, args...) },
	})
	if err != nil {
		t.Fatalf("wire: %v", err)
	}
	t.Cleanup(func() { _ = app.Shutdown(context.Background()) })
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- app.Run(ctx) }()
	var once sync.Once
	stop := func() {
		once.Do(func() {
			cancel()
			select {
			case <-done:
			case <-time.After(40 * time.Second):
				t.Error("the run did not stop within 40s")
			}
		})
	}
	defer stop()

	total := len(app.Testbed().Challenges())
	deadline := time.Now().Add(150 * time.Second)
	for {
		if completeOn(rng) == total {
			break
		}
		if time.Now().After(deadline) {
			var states []string
			chals, _ := app.Board().ListChallenges(context.Background())
			for _, c := range chals {
				states = append(states, c.ID+":"+string(c.Status))
			}
			t.Fatalf("only %d of %d challenges were completed on the range in time: %s",
				completeOn(rng), total, strings.Join(states, " "))
		}
		select {
		case err := <-done:
			t.Fatalf("the run ended on its own before every challenge was complete: %v", err)
		case <-time.After(150 * time.Millisecond):
		}
	}
	// The range says a challenge is complete the moment it takes its last
	// flag; the board is written a moment later, by the same call. The run is
	// stopped when the board says so too: a report is made from the board, and
	// one made in between counts a challenge it has solved.
	settled := time.Now().Add(10 * time.Second)
	for {
		chals, _ := app.Board().ListChallenges(context.Background())
		solved, states := 0, []string{}
		for _, c := range chals {
			states = append(states, c.ID+":"+string(c.Status))
			if c.Status == board.StatusSolved {
				solved++
			}
		}
		if solved == total {
			break
		}
		if time.Now().After(settled) {
			t.Fatalf("the range completed every challenge, but the board counts %d of %d solved 10s later: %s", solved, total, strings.Join(states, " "))
		}
		select {
		case err := <-done:
			t.Fatalf("the run ended on its own before the board knew every challenge was solved: %v", err)
		case <-time.After(100 * time.Millisecond):
		}
	}
	res := &rehearsal{app: app, chals: map[string]board.Challenge{}, facts: map[string][]board.Fact{}, plans: map[string]*commander.PlanWithRoles{},
		runs: map[string][]board.OperatorRun{}}
	chals, _ := app.Board().ListChallenges(context.Background())
	for _, c := range chals {
		got, err := app.Board().GetChallenge(context.Background(), c.ID)
		if err != nil {
			t.Fatalf("get %s: %v", c.ID, err)
		}
		res.chals[c.ID] = *got
		res.facts[c.ID], _ = app.Board().ListFacts(context.Background(), c.ID, 50)
		res.runs[c.ID], _ = app.Board().OperatorRunsOf(context.Background(), c.ID)
		if p, roles, err := app.Board().LatestPlan(context.Background(), c.ID); err == nil && p != nil {
			res.plans[c.ID] = &commander.PlanWithRoles{Plan: *p, Roles: roles}
		}
	}
	stop()
	if err := app.Finish(); err != nil {
		t.Fatalf("finish: %v", err)
	}
	if res.report = app.LastReport(); res.report == nil {
		t.Fatal("no report after the run")
	}
	return res
}

// completeOn counts the challenges the range says are complete.
func completeOn(rng *rehearsalTSecBench) int {
	chals, err := rng.List(context.Background())
	if err != nil {
		return -1
	}
	n := 0
	for _, c := range chals {
		if c.Completed {
			n++
		}
	}
	return n
}

// The whole engine against a range that starts its targets: no operator reaches a
// challenge before its target was started, no more targets run at once than
// the range allows, every challenge is completed on the range, and every
// target is closed at the end.
func TestRehearsalOnARangeThatStartsItsTargets(t *testing.T) {
	rng := newRehearsalTSecBench(nil, 3)
	r := rehearseOnRange(t, rng, nil)
	total := len(r.app.Testbed().Challenges())
	if completeOn(rng) != total {
		t.Fatalf("%d of %d challenges complete on the range", completeOn(rng), total)
	}
	// No operator is sent at a challenge before its target is started. On such a
	// range the challenge has no address until then, and a operator sent earlier
	// is told no target: in the first real run the two scouts of the only
	// challenge were sent before its target was started and spent their
	// turns looking for one on the engine's own machine.
	startedAt := rng.startedAt()
	for id, runs := range r.runs {
		started, ok := startedAt[id]
		if !ok {
			t.Fatalf("%d operators were sent at %s, whose target the range never started", len(runs), id)
		}
		for _, run := range runs {
			if run.StartedNS < started {
				t.Fatalf("%s was sent %d ns before the target of %s was started", run.ID, started-run.StartedNS, id)
			}
		}
	}
	if held, over := rng.atMostStarted(3); over {
		t.Fatalf("the range held %d targets at once, and allows 3", held)
	}
	starts, stops, wrong, dupes := rng.counters()
	if starts < total || stops < total {
		t.Fatalf("every challenge needs a start and a close: starts=%d stops=%d of %d", starts, stops, total)
	}
	if wrong != 0 || dupes != 0 {
		t.Fatalf("nothing wrong or repeated must reach the range: wrong=%d duplicate=%d", wrong, dupes)
	}
	// Every target is closed when the run ends: the range's resources are
	// released, as the document asks.
	listed, err := rng.List(context.Background())
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	for _, c := range listed {
		if c.State != arena.ChStopped {
			t.Fatalf("%s is still %s on the range after the run", c.ID, c.State)
		}
	}
	if r.report.Solved != total {
		t.Fatalf("the report must count the completed challenges: solved=%d of %d", r.report.Solved, total)
	}
}

// The report says whether the capture path was on, so that an operator sees
// why a flag that was seen was not sent. On a range where a wrong submission
// costs score the capture path is off unless the YAML chose otherwise. The
// report used to read the YAML alone: left unchosen, it said "on" of a run
// that sent nothing on its own.
func TestTheReportSaysTheCapturePathIsOffOnARangeThatPenalises(t *testing.T) {
	rng := newRehearsalTSecBench(nil, 3)
	r := rehearseOnRange(t, rng, func(cfg *config.Config) { cfg.AutoSubmitFlags = nil })
	if r.report.AutoSubmit {
		t.Fatalf("the report must say the capture path is off: the range penalises a wrong submission and the YAML chose nothing")
	}
	if md := r.report.Markdown(); !strings.Contains(md, "Auto-submit: off") {
		t.Fatalf("the written report says the capture path is off:\n%s", md)
	}
}

// A run that ends while targets are still started must close them: the
// document asks that the range's resources be released, and a target left
// running holds a slot the next run needs. This holds whether the challenge
// was solved or not, and whether the operator stopped the run or the time
// ran out.
func TestARunThatEndsClosesTheTargetsItLeftStarted(t *testing.T) {
	rng := newRehearsalTSecBench(nil, 3)
	cfg := testConfig(t)
	app, err := Wire(Options{
		Config: cfg, Local: true, Scripted: true, Range: rng,
		TickInterval: 250 * time.Millisecond, CatalogPath: "../../arsenal/catalog.yaml",
		Logf: func(format string, args ...any) {},
	})
	if err != nil {
		t.Fatalf("wire: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- app.Run(ctx) }()
	// Wait until the range holds a target, then stop the run at once.
	deadline := time.Now().Add(30 * time.Second)
	for {
		if started, _ := app.Targets(); len(started) > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no target was started in 30s")
		}
		time.Sleep(50 * time.Millisecond)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("the run did not stop within 30s")
	}
	listed, err := rng.List(context.Background())
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	for _, c := range listed {
		if c.State != arena.ChStopped {
			t.Fatalf("%s is still %s on the range after the run ended", c.ID, c.State)
		}
	}
	if starts, stops, _, _ := rng.counters(); stops < 1 {
		t.Fatalf("at least the target that was started must be closed: starts=%d stops=%d", starts, stops)
	}
}

// A task ends at its deadline. The run stops by itself before it, with time
// to close the targets it holds, whatever the duration the configuration
// asks for: a run that outlasts its task spends operators on a task that takes
// no more answers. How long a task lasts is the configuration's to set.
func TestARunStopsBeforeTheTaskEnds(t *testing.T) {
	rng := newRehearsalTSecBench(nil, 3)
	cfg := testConfig(t)
	// The configuration asks for an hour. The task lasts twenty seconds.
	cfg.DailyRunDuration = time.Hour
	cfg.TaskDeadline = 20 * time.Second
	app, err := Wire(Options{
		Config: cfg, Local: true, Scripted: true, Range: rng,
		TickInterval: 250 * time.Millisecond, CatalogPath: "../../arsenal/no-catalog.yaml",
		Logf: func(format string, args ...any) {},
	})
	if err != nil {
		t.Fatalf("wire: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	started := time.Now()
	go func() { done <- app.Run(ctx) }()
	select {
	case <-done:
	case <-time.After(60 * time.Second):
		t.Fatal("the run did not stop by itself before the task ended")
	}
	took := time.Since(started)
	// It stopped around the deadline less the margin, not at the hour the
	// configuration asked for, and not at once.
	if took < 15*time.Second || took > 30*time.Second {
		t.Fatalf("the run must stop a little before the task ends: it took %s", took)
	}
	// What it held was closed with the time that was left.
	listed, err := rng.List(context.Background())
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	for _, c := range listed {
		if c.State != arena.ChStopped {
			t.Fatalf("%s is still %s on the range after the run ended", c.ID, c.State)
		}
	}
}

// The budgets the configuration names are the budgets the run keeps: the
// whole engine is wired with a operator budget scale that is not the default, and
// every operator it sends is sent with it. The scale is read when a operator is sent,
// so what proves that the setting reached the engine is the start line of a
// operator the engine itself sent, on a challenge whose target the range started.
func TestTheConfiguredOperatorBudgetReachesTheOperators(t *testing.T) {
	rng := newRehearsalTSecBench(nil, 3)
	cfg := testConfig(t)
	// Three times the base budget, where the default is twice.
	cfg.OperatorBudgetScale = 3
	app, err := Wire(Options{
		Config: cfg, Local: true, Scripted: true, Range: rng,
		TickInterval: 250 * time.Millisecond, CatalogPath: "../../arsenal/catalog.yaml",
	})
	if err != nil {
		t.Fatalf("wire: %v", err)
	}
	t.Cleanup(func() { _ = app.Shutdown(context.Background()) })
	// The lines of the operators are kept as they are written, from the engine's
	// own goroutines.
	var mu sync.Mutex
	var starts []string
	app.spawner.SetLogf(func(format string, args ...any) {
		mu.Lock()
		defer mu.Unlock()
		starts = append(starts, fmt.Sprintf(format, args...))
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- app.Run(ctx) }()
	// The engine is left to run until a scout and a blitz operator have been sent.
	saw := func(role string) string {
		mu.Lock()
		defer mu.Unlock()
		for _, line := range starts {
			if strings.HasPrefix(line, "[operator] start chal=") && strings.Contains(line, " role="+role+" ") {
				return line
			}
		}
		return ""
	}
	deadline := time.Now().Add(120 * time.Second)
	for saw("scout") == "" || saw("blitz") == "" {
		select {
		case err := <-done:
			t.Fatalf("the run ended before a scout and a blitz operator were sent: %v", err)
		case <-time.After(100 * time.Millisecond):
		}
		if time.Now().After(deadline) {
			t.Fatalf("no scout and blitz operator were sent in 120s; the start lines so far:\n%s", strings.Join(starts, "\n"))
		}
	}
	cancel()
	select {
	case <-done:
	case <-time.After(40 * time.Second):
		t.Fatal("the run did not stop within 40s")
	}
	// At a scale of three a scout has six minutes, where the default gives
	// it four; a blitz operator has 27 minutes, where the default gives it
	// eighteen. A operator is bound by its time alone: its line names no number
	// of turns.
	for role, want := range map[string]string{
		"scout": "budget=6m0s",
		"blitz": "budget=27m0s",
	} {
		if line := saw(role); !strings.Contains(line, want) || strings.Contains(line, "max_turns") {
			t.Errorf("the %s was not sent with the configured budget: its start line does not hold %q:\n%s", role, want, line)
		}
	}
}
