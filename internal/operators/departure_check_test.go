package operators

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/llsforset/blacklance/internal/board"
	"github.com/llsforset/blacklance/internal/commander"
)

// A operator sent to check a conclusion of another operator says in the room which
// conclusion it checks, in words that stand on their own.
//
// The line of the plan that sends it is written by the commander, and the runner
// puts its own sentence in front of it (planGoal): "The commander's plan for this
// challenge asks this of you: CHECK THE CONCLUSION fact_... (title —
// summary). Do what the operator did again ...". The aim was read from the start
// of the mission alone, so it did not find the words that mark a check behind
// the runner's, and the room read: "STARTING: ... I am going to the commander's
// plan for this challenge asks this of you: CHECK THE CONCLUSION fact_...".
func TestAOperatorSentToCheckAConclusionSaysWhichOneItChecks(t *testing.T) {
	sr, b, ch := planRunner(t)
	ctx := context.Background()
	// The mission is the one the engine writes for a check: the commander's line,
	// as the runner hands it to the operator.
	id := "fact_" + strings.Repeat("a", 12)
	plan := &commander.PlanWithRoles{Plan: board.Plan{ID: "plan_1", Challenge: "c1", Action: "squad", Tier: "code", Source: "model", CreatedAt: 1},
		Roles: []board.PlanRole{{Role: "exploit", Count: 1, Focus: "check a conclusion", Goal: "CHECK THE CONCLUSION " + id +
			" (a vendor account guards a reachability tool). Do what the operator did again from its evidence and report whether it holds."}}}
	if err := sr.SpawnForStage(ctx, ch, commander.StageDecision{Action: commander.ActionSquad, Tier: "code", Plan: plan}); err != nil {
		t.Fatal(err)
	}
	runs := waitOperators(t, sr, 1)
	if len(runs) != 1 {
		t.Fatalf("one operator ran: %+v", runs)
	}
	line := startLine(t, b, runs[0].ID)
	if !strings.Contains(line, "I am going to check whether the conclusion "+id+" holds") {
		t.Fatalf("the operator does not say which conclusion it checks: %q", line)
	}
	// It does not read the plan's wording again.
	if strings.Contains(line, "the commander's plan") || strings.Contains(line, "CHECK THE CONCLUSION") {
		t.Fatalf("the start line reads the plan's wording again: %q", line)
	}
}

// A operator sent to check a conclusion of another operator verifies and does nothing
// else. Its mission holds what a check needs and nothing more: the
// conclusion as it stands (its title and its summary) and the evidence it
// rests on, which the operator reads and does over itself. It is not told how the
// other operator reasoned, and it is told to make up its own mind from the
// evidence and not from what the other operator wrote.
//
// It is told how to say what it found, so that the engine can read it: a
// check that confirms the conclusion is a fact of kind "verification" whose
// title starts with HOLDS:, one that does not confirm it starts with REFUTED:
// and says why in its summary.
//
// Before, the mission was one sentence from the commander: "Do what the operator did
// again from its evidence and report whether it holds, as a fact of kind
// "verification" that rests on the conclusion". It named no evidence, and
// said nothing of how to tell a check that confirms from one that does not.
func TestAOperatorSentToCheckAConclusionIsToldToVerifyItselfAndHowToSayTheResult(t *testing.T) {
	sr, b, ch := planRunner(t)
	ctx := context.Background()
	// The conclusion is on the board, resting on an artifact that holds its
	// evidence.
	art, err := b.AddArtifact(ctx, board.Artifact{ChallengeID: ch.ID, Kind: "command_output",
		FilePath: filepath.Join(t.TempDir(), "evidence.log"), SHA256: "00", SizeBytes: 1})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.AddFact(ctx, board.Fact{ChallengeID: ch.ID, Kind: "vuln", Title: "the login form can be injected", Summary: "a quote breaks it",
		EvidenceArtifactID: art, CreatorOperator: "op_a"}); err != nil {
		t.Fatal(err)
	}
	claim, err := b.AddFact(ctx, board.Fact{ChallengeID: ch.ID, Kind: "vuln", Title: "the approval endpoint takes any employee's session",
		Summary: "/api/approve answered 200 with the intern's cookie", EvidenceArtifactID: art, CreatorOperator: "op_a"})
	if err != nil {
		t.Fatal(err)
	}
	// The line of the plan is the commander's.
	line := board.PlanRole{Role: "exploit", Count: 1, Focus: "check a conclusion",
		Goal: "CHECK THE CONCLUSION " + claim + " (the approval endpoint takes any employee's session — /api/approve answered 200 with the intern's cookie). Do what the operator did again from its evidence and report whether it holds, as a fact of kind \"verification\" that rests on the conclusion (based_on)."}
	plan := &commander.PlanWithRoles{Plan: board.Plan{ID: "plan_1", Challenge: ch.ID, Action: "squad", Tier: "code", Source: "model", CreatedAt: 1},
		Roles: []board.PlanRole{line}}
	if err := sr.SpawnForStage(ctx, ch, commander.StageDecision{Action: commander.ActionSquad, Tier: "code", Plan: plan}); err != nil {
		t.Fatal(err)
	}
	runs := waitOperators(t, sr, 1)
	mission := runs[0].Mission
	// What a check needs: the conclusion and the evidence it rests on.
	for _, want := range []string{claim, "the approval endpoint takes any employee's session", "/api/approve answered 200 with the intern's cookie", art} {
		if !strings.Contains(mission, want) {
			t.Fatalf("the mission of a check does not hold %q:\n%s", want, mission)
		}
	}
	// It is told to do the check itself and how to say what it found.
	for _, want := range []string{"Make up your own mind", checkHolds, checkRefuted} {
		if !strings.Contains(mission, want) {
			t.Fatalf("the mission of a check does not say %q:\n%s", want, mission)
		}
	}
	// It holds no lead and works none.
	if runs[0].Claimed != "" {
		t.Fatalf("the operator sent to check a conclusion was handed a lead: %+v", runs[0])
	}
}
