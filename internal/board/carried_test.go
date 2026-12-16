package board

import (
	"context"
	"path/filepath"
	"testing"
)

// What a bee was asked to carry is what its requests were made of. In the
// second real run almost all of the tokens of the swarm were the history each
// request carried back to the model: one bee asked for 1,739,999 tokens in 57
// requests and never more than 47,437 in one of them. A total alone does not
// show that. So each bee's requests are counted, with what they carried in all
// and in the largest of them.
func TestWhatABeeCarriedIsCountedByBee(t *testing.T) {
	ctx := context.Background()
	b, err := Open(filepath.Join(t.TempDir(), "hive.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	// Three requests of one bee, of 1000, 3000 and 2000 tokens of input.
	for _, n := range []int{1000, 3000, 2000} {
		if err := b.RecordTokenUsage(ctx, TokenUsageEntry{ChallengeID: "c1", BeeID: "b1", ModelID: "m", Tier: "fast", PromptTokens: n, CompletionTokens: 10}); err != nil {
			t.Fatal(err)
		}
	}
	// One request of another bee at the same challenge.
	if err := b.RecordTokenUsage(ctx, TokenUsageEntry{ChallengeID: "c1", BeeID: "b2", ModelID: "m", Tier: "fast", PromptTokens: 900, CompletionTokens: 10}); err != nil {
		t.Fatal(err)
	}
	got, err := b.BeeCarried(ctx, "b1")
	if err != nil {
		t.Fatal(err)
	}
	if got.Requests != 3 || got.Input != 6000 || got.Largest != 3000 {
		t.Fatalf("what b1 carried is not counted: %+v", got)
	}
	other, err := b.BeeCarried(ctx, "b2")
	if err != nil {
		t.Fatal(err)
	}
	if other.Requests != 1 || other.Input != 900 || other.Largest != 900 {
		t.Fatalf("what b2 carried is not counted on its own: %+v", other)
	}
	// A bee that asked nothing carried nothing.
	none, err := b.BeeCarried(ctx, "nobody")
	if err != nil || none.Requests != 0 || none.Input != 0 || none.Largest != 0 {
		t.Fatalf("a bee with no requests carried nothing: %+v %v", none, err)
	}
}

// What a challenge spent since the start of a run is counted from the run's
// own starting line in the ledger, and not from everything ever written for
// it: the blackboard is shared by every run, and a cap on a challenge is on
// this run.
func TestWhatAChallengeSpentIsCountedSinceTheRunBegan(t *testing.T) {
	ctx := context.Background()
	b, err := Open(filepath.Join(t.TempDir(), "hive.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if err := b.RecordTokenUsage(ctx, TokenUsageEntry{ChallengeID: "c1", BeeID: "old", ModelID: "m", Tier: "fast", PromptTokens: 700, CompletionTokens: 300}); err != nil {
		t.Fatal(err)
	}
	floor, err := b.LedgerFloor(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []int{1000, 2000, 3000} {
		if err := b.RecordTokenUsage(ctx, TokenUsageEntry{ChallengeID: "c1", BeeID: "new", ModelID: "m", Tier: "fast", PromptTokens: n, CompletionTokens: 0}); err != nil {
			t.Fatal(err)
		}
	}
	if err := b.RecordTokenUsage(ctx, TokenUsageEntry{ChallengeID: "c2", BeeID: "other", ModelID: "m", Tier: "fast", PromptTokens: 50, CompletionTokens: 0}); err != nil {
		t.Fatal(err)
	}
	got, err := b.ChallengeTokensAfter(ctx, "c1", floor.Token)
	if err != nil || got.Tokens != 6000 || got.Calls != 3 {
		t.Fatalf("c1 spent 6000 in 3 requests since the run began, got %+v %v", got, err)
	}
	if got, _ := b.ChallengeTokensAfter(ctx, "c2", floor.Token); got.Tokens != 50 {
		t.Fatalf("c2 spent 50 since the run began, got %+v", got)
	}
}
