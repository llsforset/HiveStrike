package board

import (
	"context"
	"testing"
	"time"
)

// Each look the observer took at a operator is kept on the board, for the page: a
// person sees what the operator was doing, whether the observer acted on it, and
// whether it changed afterwards. They are kept by operator and in the order they
// were taken, and no operator's looks are read as another's.
func TestTheLooksOfAOperatorAreKeptOnTheBoard(t *testing.T) {
	ctx := context.Background()
	b, err := Open(t.TempDir() + "/lance.db")
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if err := b.UpsertChallenge(ctx, Challenge{ID: "c1", Title: "BookHub", BasePoints: 100}); err != nil {
		t.Fatal(err)
	}
	base := time.Unix(1_800_000_000, 0)
	kept := []OperatorLook{
		{OperatorID: "b1", ChallengeID: "c1", At: base.Unix(), Ran: "0s", By: "rule", Action: "steer", Reason: "the same call was repeated 3 times"},
		{OperatorID: "b1", ChallengeID: "c1", At: base.Add(2 * time.Minute).Unix(), Ran: "2m0s", By: "model", Action: "ok", Working: "reading the source of the login page", Reason: "it is working"},
		{OperatorID: "b1", ChallengeID: "c1", At: base.Add(4 * time.Minute).Unix(), Ran: "4m0s", By: "model", Action: "kill", Working: "guessing names again", Reason: "it did not do as it was told"},
		{OperatorID: "b2", ChallengeID: "c1", At: base.Add(time.Second).Unix(), Ran: "2m0s", By: "model", Action: "ok", Working: "reading the config", Reason: "on course"},
	}
	for _, l := range kept {
		if err := b.KeepOperatorLook(ctx, l); err != nil {
			t.Fatalf("keep: %v", err)
		}
	}
	got, err := b.OperatorLooksOf(ctx, "b1")
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if len(got) != 3 {
		t.Fatalf("three looks of b1 are kept, got %+v", got)
	}
	// They are read back in the order they were taken, whole.
	for i, want := range []string{"steer", "ok", "kill"} {
		if got[i].Action != want {
			t.Fatalf("look %d is %q, want %q", i, got[i].Action, want)
		}
	}
	if got[1].Working != "reading the source of the login page" || got[1].Ran != "2m0s" || got[1].By != "model" {
		t.Fatalf("a look does not say what the operator was doing: %+v", got[1])
	}
	if got[2].At != base.Add(4*time.Minute).Unix() || got[2].ChallengeID != "c1" {
		t.Fatalf("a look does not keep its time and its challenge: %+v", got[2])
	}
	if others, _ := b.OperatorLooksOf(ctx, "b2"); len(others) != 1 || others[0].Working != "reading the config" {
		t.Fatalf("a look of another operator is read as this one's, or not at all: %+v", others)
	}
}
