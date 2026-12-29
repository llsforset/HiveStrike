package board

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

// A lead that failed three times is worth less of a operator's time than one that
// was never tried; one that other records rest on is worth more. The order a
// operator is sent at the leads follows that, and with a cap, so that a lead
// everybody cites does not shut out the rest.

// A lead that failed before ranks lower than it does by its priority alone,
// and one that worked ranks higher.
func TestALeadThatFailedBeforeRanksLower(t *testing.T) {
	b, _, ids := openKnowledgeBoard(t)
	ctx := context.Background()
	s1 := ids[2]
	// Written a moment after the first, so that of two leads of one strength
	// the newer one is known to be this one.
	later := time.Now().Add(2 * time.Second)
	s2, err := b.EmitSignal(ctx, Signal{ChallengeID: "k1", Kind: SigVulnLead, Title: "the upload form", PriorityBase: 3, CreatorOperator: "op_a", CreatedAt: later})
	if err != nil {
		t.Fatal(err)
	}
	// Both leads are at their full strength: the priority of the first has
	// not had time to fade.
	now := later
	before, _ := b.RankedForClaim(ctx, "k1", now)
	if len(before) != 2 || before[0].ID != s2 {
		t.Fatalf("two leads of one strength: the newer is first: %+v", before)
	}
	// One operator tried the new lead and nothing came of it.
	id, err := b.OpenAttempt(ctx, Attempt{ChallengeID: "k1", SignalID: s2, OperatorID: "op_b", Approach: "upload a web shell", StartedAt: now})
	if err != nil {
		t.Fatal(err)
	}
	if err := b.CloseAttempt(ctx, id, OutcomeFailed, "the upload is outside the web root"); err != nil {
		t.Fatal(err)
	}
	after, _ := b.RankedForClaim(ctx, "k1", now)
	if len(after) != 2 || after[0].ID != s1 {
		t.Fatalf("a lead that failed once ranks below one that was never tried: %+v", after)
	}
	// A lead that was tried and worked ranks above one that was never tried.
	id, err = b.OpenAttempt(ctx, Attempt{ChallengeID: "k1", SignalID: s1, OperatorID: "op_c", Approach: "union injection", StartedAt: now})
	if err != nil {
		t.Fatal(err)
	}
	if err := b.CloseAttempt(ctx, id, OutcomeProgress, "a table name was read"); err != nil {
		t.Fatal(err)
	}
	after, _ = b.RankedForClaim(ctx, "k1", now)
	if len(after) != 2 || after[0].ID != s1 {
		t.Fatalf("a lead that worked ranks above one that failed: %+v", after)
	}
}

// A lead that other records rest on ranks higher, but with a cap: the boost is
// capped, so that a lead everybody cites does not shut out the rest.
func TestALeadThatOthersRestOnRanksHigherWithACap(t *testing.T) {
	b, _, ids := openKnowledgeBoard(t)
	ctx := context.Background()
	// Every fact rests on an evidence artifact, as the board requires.
	art, err := b.AddArtifact(ctx, Artifact{ChallengeID: "k1", Kind: "command_output", FilePath: filepath.Join(t.TempDir(), "r.log"), SHA256: "00", SizeBytes: 1})
	if err != nil {
		t.Fatal(err)
	}
	s1 := ids[2]
	now := time.Now()
	// The lead's weight as the claim order sees it.
	weight := func() float64 {
		r, err := b.RankedForClaim(ctx, "k1", now)
		if err != nil || len(r) == 0 {
			t.Fatalf("the leads of the challenge: %v %+v", err, r)
		}
		for _, s := range r {
			if s.ID == s1 {
				return s.ClaimWeight
			}
		}
		t.Fatalf("the lead %s is not among the active ones: %+v", s1, r)
		return 0
	}
	alone := weight()
	// Records that rest on the lead, each in its own table.
	var refs []RecordRef
	for i := 0; i < 6; i++ {
		f, err := b.AddFact(ctx, Fact{ChallengeID: "k1", Kind: "endpoint", Title: "fact on the lead", Summary: "s", EvidenceArtifactID: art, CreatorOperator: "op_a"})
		if err != nil {
			t.Fatal(err)
		}
		refs = append(refs, RecordRef{Kind: RecFact, ID: f})
	}
	for _, f := range refs {
		if err := b.LinkRecords(ctx, "k1", RecSignal, s1, RecFact, f.ID, LinkBasedOn, "based_on of fact"); err != nil {
			t.Fatal(err)
		}
	}
	withSix := weight()
	if withSix <= alone {
		t.Fatalf("a lead six records rest on ranks higher than one none rests on: %v then %v", alone, withSix)
	}
	if withSix > alone*2 {
		t.Fatalf("the boost of being referenced is capped at twice the strength: %v then %v", alone, withSix)
	}
}
