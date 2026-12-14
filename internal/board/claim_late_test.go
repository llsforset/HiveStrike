package board

import (
	"context"
	"testing"
)

// A bee that was sent in a direction, and not at a lead, takes its lead
// while it works. The row of its run says which, so the page and the queen
// see it without reading the transcript.

func TestABeeRunSaysWhichLeadTheBeeTookWhileItWorked(t *testing.T) {
	b, _, _ := openKnowledgeBoard(t)
	ctx := context.Background()
	run := BeeRun{ID: "bee_late", ChallengeID: "k1", Role: "exploit", Tier: "code", StartedAt: 1_700_000_010, StartedNS: 1_700_000_010_000000000, Mission: "the login form"}
	if err := b.StartBeeRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	runs, _ := b.BeeRunsOf(ctx, "k1")
	if len(runs) != 1 || runs[len(runs)-1].Claimed != "" {
		t.Fatalf("the bee holds no lead when it leaves: %+v", runs)
	}
	if err := b.BeeClaimed(ctx, run.ID, "sig_x"); err != nil {
		t.Fatal(err)
	}
	runs, _ = b.BeeRunsOf(ctx, "k1")
	var mine *BeeRun
	for i := range runs {
		if runs[i].ID == run.ID {
			mine = &runs[i]
		}
	}
	if mine == nil || mine.Claimed != "sig_x" {
		t.Fatalf("the run says the bee took the lead: %+v", mine)
	}
	// A run of another challenge is not found by the id, and nothing moves.
	if err := b.BeeClaimed(ctx, "bee_of_k2", "sig_y"); err != nil {
		t.Fatalf("an unknown run is not an error: %v", err)
	}
}
