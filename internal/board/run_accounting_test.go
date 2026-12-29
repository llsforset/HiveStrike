package board

import (
	"context"
	"path/filepath"
	"testing"
)

// The blackboard is shared by every run of a campaign. What a run reports is
// what was written after its own starting line, not everything ever written.
func TestRunAccountingIsSeparatedByRowID(t *testing.T) {
	ctx := context.Background()
	b, err := Open(filepath.Join(t.TempDir(), "lance.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if err := b.RecordTokenUsage(ctx, TokenUsageEntry{ChallengeID: "c1", OperatorID: "b1", ModelID: "m", Tier: "fast", PromptTokens: 10, CompletionTokens: 5, CostUSD: 0.001}); err != nil {
		t.Fatal(err)
	}
	if err := b.RecordGuardEvent(ctx, "cmd_guard", "", "day one"); err != nil {
		t.Fatal(err)
	}

	floor, err := b.LedgerFloor(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// The next day: the same rows are there, and new ones arrive within the
	// same wall-clock second as far as the timestamps can tell.
	if err := b.RecordTokenUsage(ctx, TokenUsageEntry{ChallengeID: "c1", OperatorID: "b2", ModelID: "m", Tier: "code", PromptTokens: 100, CompletionTokens: 50, CostUSD: 0.002}); err != nil {
		t.Fatal(err)
	}
	if err := b.RecordGuardEvent(ctx, "scope_dial", "", "day two"); err != nil {
		t.Fatal(err)
	}
	total, byTier, err := b.TokenTotalsAfter(ctx, floor.Token)
	if err != nil {
		t.Fatal(err)
	}
	if total.Tokens != 150 || total.Calls != 1 {
		t.Fatalf("only this run's tokens: %+v", total)
	}
	if _, old := byTier["fast"]; old || byTier["code"].Tokens != 150 {
		t.Fatalf("by tier: %+v", byTier)
	}
	ch, err := b.ChallengeTokensAfter(ctx, "c1", floor.Token)
	if err != nil || ch.Tokens != 150 {
		t.Fatalf("challenge tokens of this run: %+v %v", ch, err)
	}
	guard, err := b.GuardEventCounts(ctx, floor.GuardEvent)
	if err != nil || guard["scope_dial"] != 1 || len(guard) != 1 {
		t.Fatalf("only this run's refusals: %v %v", guard, err)
	}
	counts, err := b.Counts(ctx)
	if err != nil || counts["token_ledger"] != 2 || counts["guard_events"] != 2 {
		t.Fatalf("the board itself keeps both days: %v %v", counts, err)
	}
	if all, _, _ := b.TokenTotalsAfter(ctx, 0); all.Tokens != 165 {
		t.Fatalf("everything ever written: %+v", all)
	}
}
