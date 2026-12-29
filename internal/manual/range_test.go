package manual

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/llsforset/blacklance/internal/arena"
)

func scopeOf(t *testing.T) *Scope {
	t.Helper()
	s, err := Load(write(t, goodScope))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// The range of a scope lists every target as a challenge, with its
// addresses and what the operator said of it. There is nothing to start, no
// flag to take and no hint to read.
func TestTheRangeListsTheTargetsOfTheScope(t *testing.T) {
	s := scopeOf(t)
	r := New(s, func(target, goal string) (bool, error) { return false, nil })
	list, err := r.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || list[0].ID != "web-01" || list[1].ID != "db-01" {
		t.Fatalf("every target is a challenge: %+v", list)
	}
	web := list[0]
	if web.Title != "Portal" || len(web.Endpoints) != 2 || web.Endpoints[1] != "10.0.0.11:80" {
		t.Fatalf("the challenge carries the addresses of the target: %+v", web)
	}
	if !strings.Contains(web.Description, "Command execution on the web server.") || !strings.Contains(web.Description, "Public portal with a login.") {
		t.Fatalf("the description says what the target is and what is to be reached on it: %q", web.Description)
	}
	// The rules of the test and what is forbidden are in it too: every operator
	// reads the description of its challenge before its first step.
	for _, told := range []string{"Rules of the test:", "Test only what is listed here.", "Forbidden on this test", "denial of service", "changing data"} {
		if !strings.Contains(web.Description, told) {
			t.Fatalf("the description tells %q: %q", told, web.Description)
		}
	}
	// The goals of a target are counted where a challenge counts its flags:
	// two here, none reached yet.
	if web.Completed || web.FlagCount != 2 || web.FlagsAccepted != 0 {
		t.Fatalf("nothing is reached yet: %+v", web)
	}
	if web.State != arena.ChRunning {
		t.Fatalf("the addresses are always there: %s", web.State)
	}
	db := list[1]
	if db.Completed || db.FlagCount != 0 {
		t.Fatal("a target with no goal is never complete by its goals")
	}
	// The rules are told for every target, and the one with no goal is told
	// that none is named instead of a list of goals.
	if strings.Contains(db.Description, "(not reached)") || !strings.Contains(db.Description, "No goal is named for this target") || !strings.Contains(db.Description, "Test only what is listed here.") {
		t.Fatalf("a target with no goal names none, and is told the rules: %q", db.Description)
	}
	caps := r.Capabilities()
	if caps.HasLifecycle || caps.HasHints || caps.HasMessages || caps.Timed || caps.MultiFlag {
		t.Fatalf("the range starts nothing, has no hints, no messages and no deadline: %+v", caps)
	}
	// And it says the two things the engine acts on: nothing here takes a
	// flag, and the list says of each target how far it is.
	if !caps.NoFlags || !caps.TracksProgress {
		t.Fatalf("the range takes no flag and tracks the progress of its targets: %+v", caps)
	}
}

// A target with goals is complete when each of its goals is reached; one
// that has no goal is never complete on that ground.
func TestATargetIsCompleteWhenAllItsGoalsAreReached(t *testing.T) {
	s := scopeOf(t)
	reached := map[string]bool{"web-01/shell": true}
	r := New(s, func(target, goal string) (bool, error) { return reached[target+"/"+goal], nil })
	done := func() bool {
		list, err := r.List(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		return list[0].Completed
	}
	if done() {
		t.Fatal("one goal of two reached does not complete the target")
	}
	reached["web-01/data"] = true
	if !done() {
		t.Fatal("both goals reached complete the target")
	}
	// What the next operator reads of it: each goal says whether it is reached,
	// so no operator works on one that is done.
	list, _ := r.List(context.Background())
	if !strings.Contains(list[0].Description, "goal shell (REACHED)") || !strings.Contains(list[0].Description, "goal data (REACHED)") {
		t.Fatalf("a reached goal is named as reached in the description: %q", list[0].Description)
	}
	// A goal id that the scope does not name is not a goal reached: the range
	// asks about the goals of the scope and no other.
	reached["web-01/nope"] = true
	if list, _ := r.List(context.Background()); list[0].FlagCount != 2 {
		t.Fatalf("the range counts the goals of the scope, two: %+v", list[0])
	}
}

// When the board cannot say whether a goal was reached, the range does not
// say the target is complete: nothing that could not be read counts as done.
func TestAGoalTheBoardCouldNotSpeakOfIsNotReached(t *testing.T) {
	s := scopeOf(t)
	s.Targets = s.Targets[:1]
	failing := errors.New("the board is closed")
	answers := map[string]bool{"web-01/shell": true}
	r := New(s, func(target, goal string) (bool, error) {
		if goal == "data" {
			return answers[target+"/"+goal], failing
		}
		return answers[target+"/"+goal], nil
	})
	list, err := r.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if list[0].Completed {
		t.Fatal("a goal the board could not speak of does not complete the target")
	}
	// Even when the answer that came with the error says yes.
	answers["web-01/data"] = true
	if list, _ := r.List(context.Background()); list[0].Completed || list[0].FlagsAccepted != 1 {
		t.Fatalf("an answer the board could not vouch for is not counted: %+v", list[0])
	}
}

// A range told nothing of what was reached lists its targets with nothing
// reached, and does not fail.
func TestARangeThatIsToldNothingSeesNothingReached(t *testing.T) {
	r := New(scopeOf(t), nil)
	list, err := r.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, ci := range list {
		if ci.Completed || ci.FlagsAccepted != 0 {
			t.Fatalf("nothing is reached when the range is told nothing: %+v", ci)
		}
	}
	if !strings.Contains(list[0].Description, "goal shell (not reached)") {
		t.Fatalf("the description says of each goal that it is not reached: %q", list[0].Description)
	}
}

// The range takes no flag: there is none to take, and a flag a operator thinks
// it found is not sent anywhere.
func TestTheRangeTakesNoFlagAndOffersNoHint(t *testing.T) {
	r := New(scopeOf(t), nil)
	if _, err := r.Submit(context.Background(), "web-01", "flag{x}"); !errors.Is(err, arena.ErrUnsupported) {
		t.Fatalf("a flag is not taken on this range: %v", err)
	}
	if _, err := r.UnlockHint(context.Background(), "web-01"); !errors.Is(err, arena.ErrUnsupported) {
		t.Fatalf("there is no hint: %v", err)
	}
	if _, err := r.PollOperatorMessages(context.Background()); !errors.Is(err, arena.ErrUnsupported) {
		t.Fatalf("there are no operator messages: %v", err)
	}
}

// Nothing is started or stopped: the targets are the operator's.
func TestNothingIsStartedOrStopped(t *testing.T) {
	r := New(scopeOf(t), nil)
	addrs, err := r.StartChallenge(context.Background(), "web-01")
	if err != nil || len(addrs) != 2 {
		t.Fatalf("starting answers the addresses and does nothing: %v %v", addrs, err)
	}
	if err := r.StopChallenge(context.Background(), "web-01"); err != nil {
		t.Fatalf("stopping does nothing: %v", err)
	}
	if _, err := r.StartChallenge(context.Background(), "nope"); err == nil || !strings.Contains(err.Error(), "nope") {
		t.Fatalf("a target the scope does not name is an error that names it: %v", err)
	}
	// And the addresses answered are those of the target that was asked for.
	if addrs, _ := r.StartChallenge(context.Background(), "db-01"); len(addrs) != 1 || addrs[0] != "10.0.0.21:3306" {
		t.Fatalf("starting answers the addresses of that target alone: %v", addrs)
	}
}

// A scope whose file is gone when the range is asked again is still the
// scope it was: the file is read once, before the engine runs.
func TestTheScopeFileIsReadOnce(t *testing.T) {
	path := write(t, goodScope)
	s, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	r := New(s, nil)
	if list, err := r.List(context.Background()); err != nil || len(list) != 2 {
		t.Fatalf("the range answers from the scope it was built with: %v %v", list, err)
	}
}

func TestDynamicRangeSupportsWorkspaceAuditTargets(t *testing.T) {
	r := NewEmpty("Dynamic Workspace", nil)
	if list, err := r.List(context.Background()); err != nil || len(list) != 0 {
		t.Fatalf("empty dynamic range should start with 0 targets: %v %v", list, err)
	}
	notified := 0
	r.OnChange(func(_ Target) { notified++ })

	r.AddRules([]string{"Do not modify source files."}, []string{"denial of service"})
	err := r.AddTarget(Target{
		ID:           "audit-01",
		Name:         "Core API Source Audit",
		Kind:         "audit",
		WorkspaceDir: "/tmp/example-repo",
		Role:         "Go HTTP backend",
		Credentials:  []string{"test-user:pass"},
		Deliverables: []string{"audit_findings.md"},
		Goals:        []Goal{{ID: "auth-bypass", Text: "Identify authentication bypasses."}},
	})
	if err != nil {
		t.Fatalf("add workspace-only audit target: %v", err)
	}
	if notified < 1 {
		t.Fatalf("expected OnChange notification on AddTarget, got %d", notified)
	}
	list, err := r.List(context.Background())
	if err != nil || len(list) != 1 {
		t.Fatalf("expected 1 listed target, got %v %v", list, err)
	}
	ch := list[0]
	if ch.TaskKind != "audit" || ch.WorkspaceDir != "/tmp/example-repo" || len(ch.Endpoints) != 0 {
		t.Fatalf("unexpected challenge metadata: %+v", ch)
	}
	for _, want := range []string{"Workspace directory: /tmp/example-repo", "test-user:pass", "audit_findings.md", "Do not modify source files."} {
		if !strings.Contains(ch.Description, want) {
			t.Fatalf("expected %q in description:\n%s", want, ch.Description)
		}
	}
	if !r.RemoveTarget("audit-01") {
		t.Fatal("expected RemoveTarget to return true")
	}
	if list, _ := r.List(context.Background()); len(list) != 0 {
		t.Fatalf("expected 0 targets after removal, got %d", len(list))
	}
}

func TestDeliverablesRequiredBeforeCompletionAndTaskRulesStayIsolated(t *testing.T) {
	dirA := t.TempDir()
	dirB := t.TempDir()

	// P0-1: Even when every goal reports reached=true, a missing deliverable
	// file MUST prevent Completed from becoming true.
	r := NewEmpty("Workbench", func(_, _ string) (bool, error) { return true, nil })
	r.AddRules([]string{"Workspace global rule: never upload external data."}, nil)

	if err := r.AddTarget(Target{
		ID:           "report-a",
		Name:         "Monthly Report A",
		Kind:         "spreadsheet", // custom pack slug preserved!
		WorkspaceDir: dirA,
		Deliverables: []string{"monthly.csv"},
		Rules:        []string{"金额保留两位小数"},
		Forbidden:    []string{"overwrite raw csv"},
		Goals:        []Goal{{ID: "gen", Text: "Generate monthly.csv"}},
	}); err != nil {
		t.Fatalf("add report-a: %v", err)
	}
	if err := r.AddTarget(Target{
		ID:           "report-b",
		Name:         "Monthly Report B",
		Kind:         "workbench",
		WorkspaceDir: dirB,
		Deliverables: []string{"summary.xlsx"},
		Rules:        []string{"金额取整数"},
		Goals:        []Goal{{ID: "gen", Text: "Generate summary.xlsx"}},
	}); err != nil {
		t.Fatalf("add report-b: %v", err)
	}

	list, err := r.List(context.Background())
	if err != nil || len(list) != 2 {
		t.Fatalf("list: %v %v", list, err)
	}
	a, b := list[0], list[1]
	if a.Completed {
		t.Fatal("P0-1 regression: report-a marked completed while monthly.csv is missing")
	}
	if a.TaskKind != "spreadsheet" {
		t.Fatalf("custom kind should be preserved, got %q", a.TaskKind)
	}
	if a.WritePolicy != WritePolicySingleWriter || b.WritePolicy != WritePolicySingleWriter {
		t.Fatalf("expected explicit single-writer write_policy on deliverable tasks, got a=%q b=%q", a.WritePolicy, b.WritePolicy)
	}
	// P0-2: Per-task rules must never leak between Report A and Report B.
	if !strings.Contains(a.Description, "金额保留两位小数") || strings.Contains(a.Description, "金额取整数") {
		t.Fatalf("P0-2 regression in report-a description:\n%s", a.Description)
	}
	if !strings.Contains(b.Description, "金额取整数") || strings.Contains(b.Description, "金额保留两位小数") {
		t.Fatalf("P0-2 regression in report-b description:\n%s", b.Description)
	}
	if !strings.Contains(a.Description, "Workspace global rule") || !strings.Contains(b.Description, "Workspace global rule") {
		t.Fatalf("global rules should still appear on both targets")
	}
	if !strings.Contains(a.Description, "monthly.csv (MISSING)") {
		t.Fatalf("expected MISSING deliverable status in description:\n%s", a.Description)
	}

	// Empty 0-byte file must STILL not count as complete.
	outPath := dirA + "/monthly.csv"
	if err := os.WriteFile(outPath, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if list, _ := r.List(context.Background()); list[0].Completed {
		t.Fatal("0-byte deliverable file must not mark target completed")
	}

	// Non-empty deliverable file satisfies completion.
	if err := os.WriteFile(outPath, []byte("month,total\n2026-12,100.00\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	list, _ = r.List(context.Background())
	if !list[0].Completed || !strings.Contains(list[0].Description, "monthly.csv (PRESENT)") {
		t.Fatalf("expected report-a completed once monthly.csv exists: %+v", list[0])
	}
}
