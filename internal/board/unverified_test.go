package board

import (
	"context"
	"path/filepath"
	"testing"
)

// A conclusion a operator wrote with evidence is checked by another operator before
// the squad builds on it. The check is a fact of its own kind that rests on
// the conclusion; until one is written the conclusion is unverified.

// UnverifiedConclusions lists the conclusions of a challenge that no other
// operator checked yet, oldest first.
func TestUnverifiedConclusionsAreThoseNoOtherOperatorChecked(t *testing.T) {
	b, _, ids := openKnowledgeBoard(t)
	ctx := context.Background()
	// The fixture holds two facts of k1 with evidence, both by op_a, and
	// one fact of k2.
	art, err := b.AddArtifact(ctx, Artifact{ChallengeID: "k1", Kind: "command_output", FilePath: filepath.Join(t.TempDir(), "v.log"), SHA256: "00", SizeBytes: 1})
	if err != nil {
		t.Fatal(err)
	}
	open, err := b.UnverifiedConclusions(ctx, "k1")
	if err != nil || len(open) != 2 || open[0].ID != ids[0] || open[1].ID != ids[1] {
		t.Fatalf("the two conclusions of k1 with evidence, oldest first: %v %+v", err, open)
	}
	// A check by the operator that wrote the conclusion is no check.
	own, err := b.AddFact(ctx, Fact{ChallengeID: "k1", Kind: FactKindVerification, Title: "CONFIRMED", Summary: "I checked my own work", EvidenceArtifactID: art, CreatorOperator: "op_a"})
	if err != nil {
		t.Fatal(err)
	}
	if err := b.LinkRecords(ctx, "k1", RecFact, ids[0], RecFact, own, LinkBasedOn, "based_on of fact"); err != nil {
		t.Fatal(err)
	}
	if open, _ := b.UnverifiedConclusions(ctx, "k1"); len(open) != 2 {
		t.Fatalf("a check by the operator that wrote the conclusion does not count: %+v", open)
	}
	// A verification that rests on nothing checks nothing.
	if _, err := b.AddFact(ctx, Fact{ChallengeID: "k1", Kind: FactKindVerification, Title: "CONFIRMED", Summary: "checked something", EvidenceArtifactID: art, CreatorOperator: "op_b"}); err != nil {
		t.Fatal(err)
	}
	if open, _ := b.UnverifiedConclusions(ctx, "k1"); len(open) != 2 {
		t.Fatalf("a verification that rests on no record checks nothing: %+v", open)
	}
	// Another operator checks the first conclusion: it is left out from now on.
	check, err := b.AddFact(ctx, Fact{ChallengeID: "k1", Kind: FactKindVerification, Title: "CONFIRMED", Summary: "the same output again", EvidenceArtifactID: art, CreatorOperator: "op_b"})
	if err != nil {
		t.Fatal(err)
	}
	if err := b.LinkRecords(ctx, "k1", RecFact, ids[0], RecFact, check, LinkBasedOn, "based_on of fact"); err != nil {
		t.Fatal(err)
	}
	open, err = b.UnverifiedConclusions(ctx, "k1")
	if err != nil || len(open) != 1 || open[0].ID != ids[1] {
		t.Fatalf("the checked conclusion is left out: %v %+v", err, open)
	}
	// A conclusion of another challenge is not one of this one's.
	if open, _ := b.UnverifiedConclusions(ctx, "k2"); len(open) != 1 {
		t.Fatalf("the one conclusion of k2 is unverified: %+v", open)
	}
}
