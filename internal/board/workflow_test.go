package board

import (
	"testing"
	"time"
)

func TestWorkflowAdmissionCannotReopenFinishedWork(t *testing.T) {
	b := goalsBoard(t)
	for _, status := range []ChallengeStatus{StatusParked, StatusSolved} {
		if err := b.SetStatus(t.Context(), "web-01", status); err != nil {
			t.Fatal(err)
		}
		if err := b.StartWorkflow(t.Context(), "web-01", StatusSquad, time.Now()); err == nil {
			t.Fatal("stale dispatch was accepted")
		}
		if c, err := b.GetChallenge(t.Context(), "web-01"); err != nil || c.Status != status {
			t.Fatal(c, err)
		}
	}
}

func TestIndependentVerdictRequiredForGoal(t *testing.T) {
	b := goalsBoard(t)
	fact := goalFact(t, b, "author", "report")
	for _, tc := range []struct {
		title string
		want  bool
	}{
		{"inconclusive", false}, {"HOLDS: independently verified", true}, {"REFUTED: missing column", false}, {"HOLDS: second opinion", false},
	} {
		id, err := b.AddFact(t.Context(), Fact{ChallengeID: "web-01", Kind: FactKindVerification, Title: tc.title, CreatorOperator: "reviewer", EvidenceArtifactID: "art_check"})
		if err != nil {
			t.Fatal(err)
		}
		if _, err = b.AddLinkRefs(t.Context(), "web-01", RecFact, id, []RecordRef{{Kind: RecFact, ID: fact}}); err != nil {
			t.Fatal(err)
		}
		goals, err := b.GoalsReached(t.Context(), "web-01")
		if err != nil || len(goals) != 1 || goals[0].Checked != tc.want {
			t.Fatalf("verdict %q: %+v, %v", tc.title, goals, err)
		}
	}
}

func TestWorkflowReadSnapshotPreservesMentions(t *testing.T) {
	b := goalsBoard(t)
	ctx := t.Context()
	for _, body := range []string{"@Editor please check totals", "routine update"} {
		if _, _, err := b.PostMessage(ctx, ChatMessage{Channel: "web-01", AuthorOperator: "writer", Kind: MsgNote, Body: body}); err != nil {
			t.Fatal(err)
		}
	}
	if err := b.MarkAllReadFor(ctx, "editor", "web-01"); err != nil {
		t.Fatal(err)
	}
	msgs, err := b.UnreadFor(ctx, "editor", "web-01")
	if err != nil || len(msgs) != 1 || msgs[0].Body != "@Editor please check totals" {
		t.Fatalf("lost a directed request: %+v, %v", msgs, err)
	}
}
