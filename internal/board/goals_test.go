package board

import (
	"context"
	"path/filepath"
	"testing"
)

// A penetration test ends a target by its goals. A operator says a goal was
// reached with a fact of kind goal_met whose title is "goal <id>", resting
// on the artifact that proves it; the board says which goals hold such a
// fact, and which of them another operator checked.

// goalsBoard is a board with one challenge.
func goalsBoard(t *testing.T) *Board {
	t.Helper()
	b, err := Open(filepath.Join(t.TempDir(), "lance.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = b.Close() })
	if err := b.UpsertChallenge(context.Background(), Challenge{ID: "web-01", Title: "portal", BasePoints: 100}); err != nil {
		t.Fatal(err)
	}
	return b
}

// goalFact writes a fact that says goal id was reached, by operator.
func goalFact(t *testing.T, b *Board, operator, id string) string {
	t.Helper()
	factID, err := b.AddFact(context.Background(), Fact{
		ChallengeID: "web-01", Kind: FactKindGoalMet, Title: GoalFactTitle(id), Summary: "how it was reached",
		EvidenceArtifactID: "art_" + id, CreatorOperator: operator,
	})
	if err != nil {
		t.Fatal(err)
	}
	return factID
}

// checked writes a verification by operator that rests on fact.
func checked(t *testing.T, b *Board, operator, fact string) {
	t.Helper()
	id, err := b.AddFact(context.Background(), Fact{
		ChallengeID: "web-01", Kind: FactKindVerification, Title: "holds", Summary: "done again from its evidence",
		EvidenceArtifactID: "art_check", CreatorOperator: operator,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.AddLinkRefs(context.Background(), "web-01", RecFact, id, []RecordRef{{Kind: RecFact, ID: fact}}); err != nil {
		t.Fatal(err)
	}
}

// Every goal a fact was written for is listed, each once, whatever how many
// operators wrote one; and each says whether another operator checked it.
func TestTheGoalsReachedOnAChallengeAreListedWithWhetherTheyWereChecked(t *testing.T) {
	b := goalsBoard(t)
	ctx := context.Background()
	// A fact that is not about a goal, and one on another challenge, are
	// not goals.
	if err := b.UpsertChallenge(ctx, Challenge{ID: "other", Title: "other", BasePoints: 100}); err != nil {
		t.Fatal(err)
	}
	if _, err := b.AddFact(ctx, Fact{ChallengeID: "web-01", Kind: "vuln", Title: "goal shell", EvidenceArtifactID: "art_v"}); err != nil {
		t.Fatal(err)
	}
	if _, err := b.AddFact(ctx, Fact{ChallengeID: "other", Kind: FactKindGoalMet, Title: GoalFactTitle("elsewhere"), EvidenceArtifactID: "art_o"}); err != nil {
		t.Fatal(err)
	}
	goalFact(t, b, "op_a", "shell")
	goalFact(t, b, "op_b", "shell")
	data := goalFact(t, b, "op_a", "data")
	goalFact(t, b, "op_a", "access")
	goalFact(t, b, "op_a", "shell.host") // an id with a dot in it
	checked(t, b, "op_b", data)

	goals, err := b.GoalsReached(ctx, "web-01")
	if err != nil {
		t.Fatal(err)
	}
	if len(goals) != 4 {
		t.Fatalf("four goals were reached: %+v", goals)
	}
	byID := map[string]GoalReached{}
	for _, g := range goals {
		byID[g.ID] = g
	}
	for id, want := range map[string]bool{"shell": false, "data": true, "access": false, "shell.host": false} {
		if g, ok := byID[id]; !ok || g.Checked != want {
			t.Fatalf("goal %s: checked=%v wanted, got %+v (present %v)", id, want, g, ok)
		}
	}
	// A challenge that holds no goal fact answers nothing.
	if goals, err := b.GoalsReached(ctx, "other"); err != nil || len(goals) != 1 || goals[0].ID != "elsewhere" {
		t.Fatalf("the goals of the other challenge are its own: %+v %v", goals, err)
	}
	if goals, err := b.GoalsReached(ctx, "nope"); err != nil || len(goals) != 0 {
		t.Fatalf("a challenge the board does not hold has no goal reached: %+v %v", goals, err)
	}
}

// A check by the operator that wrote the goal fact is no check.
func TestAGoalCheckedByItsOwnAuthorIsNotChecked(t *testing.T) {
	b := goalsBoard(t)
	ctx := context.Background()
	fact := goalFact(t, b, "op_a", "shell")
	checked(t, b, "op_a", fact)
	goals, err := b.GoalsReached(ctx, "web-01")
	if err != nil || len(goals) != 1 || goals[0].Checked {
		t.Fatalf("a goal checked by its own author is not checked: %+v %v", goals, err)
	}
	checked(t, b, "op_b", fact)
	if goals, _ := b.GoalsReached(ctx, "web-01"); !goals[0].Checked {
		t.Fatalf("checked by another operator: %+v", goals)
	}
}

// A goal that holds several facts is checked when a fact of it is checked by
// another operator than its author, whichever fact that is.
func TestAGoalIsCheckedWhenAnyFactOfItIsChecked(t *testing.T) {
	b := goalsBoard(t)
	ctx := context.Background()
	goalFact(t, b, "op_a", "shell")
	second := goalFact(t, b, "op_b", "shell")
	checked(t, b, "op_c", second)
	goalFact(t, b, "op_a", "data")
	goalFact(t, b, "op_b", "data")
	checked(t, b, "op_b", second) // the author of the fact checking it: no check
	goals, err := b.GoalsReached(ctx, "web-01")
	if err != nil || len(goals) != 2 || !goals[0].Checked || goals[1].Checked {
		t.Fatalf("a goal is checked when a fact of it is checked by another operator, and only then: %+v %v", goals, err)
	}
}

// Only a verification counts as a check: another fact that rests on the goal
// fact says nothing about whether it holds.
func TestOnlyAVerificationChecksAGoal(t *testing.T) {
	b := goalsBoard(t)
	ctx := context.Background()
	fact := goalFact(t, b, "op_a", "shell")
	other, err := b.AddFact(ctx, Fact{ChallengeID: "web-01", Kind: "vuln", Title: "built on it", EvidenceArtifactID: "art_v", CreatorOperator: "op_b"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.AddLinkRefs(ctx, "web-01", RecFact, other, []RecordRef{{Kind: RecFact, ID: fact}}); err != nil {
		t.Fatal(err)
	}
	if goals, err := b.GoalsReached(ctx, "web-01"); err != nil || len(goals) != 1 || goals[0].Checked {
		t.Fatalf("a fact of another kind that rests on the goal fact is no check: %+v %v", goals, err)
	}
	// A verification that rests on nothing of the goal checks it not, even
	// when the board joins the two by another kind of link: here the two
	// carry the same evidence.
	verification, err := b.AddFact(ctx, Fact{ChallengeID: "web-01", Kind: FactKindVerification, Title: "holds", EvidenceArtifactID: "art_" + "shell", CreatorOperator: "op_b"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.AddLink(ctx, Link{SrcKind: RecFact, SrcID: fact, DstKind: RecFact, DstID: verification, Kind: LinkEvidence, ChallengeID: "web-01"}); err != nil {
		t.Fatal(err)
	}
	if goals, _ := b.GoalsReached(ctx, "web-01"); goals[0].Checked {
		t.Fatalf("a verification that rests on nothing checks nothing, whatever other link joins it to the goal: %+v", goals)
	}
	// Resting on the goal, it checks it.
	checked(t, b, "op_b", fact)
	if goals, _ := b.GoalsReached(ctx, "web-01"); !goals[0].Checked {
		t.Fatalf("checked by another operator: %+v", goals)
	}
}

// A goal fact whose title names no goal is not a goal reached: the title has
// to say "goal <id>".
func TestAFactThatNamesNoGoalIsNotAGoalReached(t *testing.T) {
	b := goalsBoard(t)
	ctx := context.Background()
	for _, title := range []string{"shell", "goals shell", "goal ", "goal  shell", "Goal shell", "goal shell: done", "goal shell extra"} {
		if _, err := b.AddFact(ctx, Fact{ChallengeID: "web-01", Kind: FactKindGoalMet, Title: title, EvidenceArtifactID: "art_x"}); err != nil {
			t.Fatal(err)
		}
	}
	if goals, err := b.GoalsReached(ctx, "web-01"); err != nil || len(goals) != 0 {
		t.Fatalf("a title that does not name a goal is not a goal reached: %+v %v", goals, err)
	}
}

// A fact of another kind whose title names a goal is not a goal reached.
func TestAFactOfAnotherKindIsNotAGoalReached(t *testing.T) {
	b := goalsBoard(t)
	if _, err := b.AddFact(context.Background(), Fact{ChallengeID: "web-01", Kind: "vuln", Title: GoalFactTitle("shell"), EvidenceArtifactID: "art_x"}); err != nil {
		t.Fatal(err)
	}
	if goals, err := b.GoalsReached(context.Background(), "web-01"); err != nil || len(goals) != 0 {
		t.Fatalf("a fact of another kind is not a goal reached: %+v %v", goals, err)
	}
}
