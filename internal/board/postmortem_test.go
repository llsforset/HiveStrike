package board

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func openPMBoard(t *testing.T) *Board {
	t.Helper()
	b, err := Open(filepath.Join(t.TempDir(), "lance.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = b.Close() })
	return b
}

func TestAcceptedFlagCountExcludesDuplicates(t *testing.T) {
	ctx := context.Background()
	b := openPMBoard(t)
	ins := `INSERT INTO flag_ledger (flag_value, challenge_id, artifact_id, status, attempts, last_response, created_at, updated_at) VALUES (?, 'b-03', '', ?, 1, ?, 1, 1)`
	_, _ = b.DB().ExecContext(ctx, ins, "flag{real1}", "accepted", "correct_flag_count=1 total_flag_count=4 cumulative_score=300")
	_, _ = b.DB().ExecContext(ctx, ins, "flag{real2}", "accepted", "correct_flag_count=2 total_flag_count=4 cumulative_score=600")
	_, _ = b.DB().ExecContext(ctx, ins, "flag{rotated_dup1}", "accepted", "duplicate")
	_, _ = b.DB().ExecContext(ctx, ins, "flag{rotated_dup2}", "accepted", "duplicate")
	_, _ = b.DB().ExecContext(ctx, ins, "flag1", "rejected", "correct=false")

	got, err := b.AcceptedFlagCount(ctx, "b-03")
	if err != nil || got != 2 {
		t.Fatalf("AcceptedFlagCount = %d err=%v, want 2", got, err)
	}
	dup, err := b.HasDuplicateFlag(ctx, "b-03")
	if err != nil || !dup {
		t.Fatalf("HasDuplicateFlag = %v err=%v, want true", dup, err)
	}
	noneDup, err := b.HasDuplicateFlag(ctx, "other")
	if err != nil || noneDup {
		t.Fatalf("HasDuplicateFlag(other) = %v err=%v, want false", noneDup, err)
	}
}

func TestRenderCompactBoardIsBoundedAndPinsCapturedFlags(t *testing.T) {
	ctx := context.Background()
	b := openPMBoard(t)
	_ = b.UpsertChallenge(ctx, Challenge{ID: "e3-04", Title: "test", Description: "desc"})
	_, _ = b.AddFact(ctx, Fact{ChallengeID: "e3-04", Kind: "loot", Title: "flag captured", Summary: "steps: read /challenge/flag1.txt", EvidenceArtifactID: "art_1", CreatorOperator: "op_1"})
	for i := 0; i < 120; i++ {
		fid, _ := b.AddFact(ctx, Fact{ChallengeID: "e3-04", Kind: "note", Title: fmt.Sprintf("fact-%d", i), Summary: strings.Repeat("x", 300), EvidenceArtifactID: "art_1", CreatorOperator: "op_1"})
		if i > 0 {
			_, _ = b.AddLink(ctx, Link{ChallengeID: "e3-04", SrcKind: RecFact, SrcID: fid, DstKind: RecFact, DstID: fid, Kind: LinkBasedOn})
		}
	}
	for i := 0; i < 60; i++ {
		_, _ = b.RecordDeadEnd(ctx, DeadEnd{ChallengeID: "e3-04", Fingerprint: fmt.Sprintf("fp-%d", i), Reason: strings.Repeat("r", 200), CreatorOperator: "op_1"})
	}
	_, _ = b.RecordDeadEnd(ctx, DeadEnd{ChallengeID: "e3-04", Fingerprint: "fp-59", Reason: "confirmed again", CreatorOperator: "op_2"})

	text, err := b.RenderCompactBoard(ctx, "e3-04", time.Now())
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	if len([]rune(text)) > maxCompactRunes+300 {
		t.Fatalf("rendered board too large: %d runes (cap %d)", len([]rune(text)), maxCompactRunes)
	}
	if !strings.Contains(text, "### CAPTURED FLAGS") || !strings.Contains(text, "/challenge/flag1.txt") {
		t.Fatalf("captured flag must be pinned at top")
	}
	if !strings.Contains(text, "older facts omitted") {
		t.Fatalf("expected omitted facts notice")
	}
	if !strings.Contains(text, "confirmed dead") {
		t.Fatalf("expected two-operator dead end to be marked confirmed dead")
	}
	if !strings.Contains(text, "unverified — scoped to exact tried input") {
		t.Fatalf("expected single-operator dead end to be marked unverified")
	}
}

func TestMarkAllReadForSeedsChatCursor(t *testing.T) {
	ctx := context.Background()
	b := openPMBoard(t)
	_ = b.UpsertChallenge(ctx, Challenge{ID: "c1", Title: "t"})
	for i := 0; i < 20; i++ {
		_, _, _ = b.PostMessage(ctx, ChatMessage{Channel: "c1", AuthorOperator: "old", Kind: MsgNote, Body: fmt.Sprintf("old msg %d", i)})
	}
	_, _, _ = b.PostMessage(ctx, ChatMessage{Channel: GlobalChannel, AuthorOperator: "old", Kind: MsgNote, Body: "old global"})
	if err := b.MarkAllReadFor(ctx, "new_op", "c1"); err != nil {
		t.Fatalf("MarkAllReadFor: %v", err)
	}
	unread, err := b.UnreadFor(ctx, "new_op", "c1")
	if err != nil || len(unread) != 1 || unread[0].Channel != GlobalChannel {
		t.Fatalf("expected 1 recent global message unread after seeding (challenge room cleared), got %d (%+v) err=%v", len(unread), unread, err)
	}
	_ = b.MarkOperatorRead(ctx, "new_op", unread[0].ID)
	_, _, _ = b.PostMessage(ctx, ChatMessage{Channel: "c1", AuthorOperator: "peer", Kind: MsgNote, Body: "fresh msg"})
	unread, err = b.UnreadFor(ctx, "new_op", "c1")
	if err != nil || len(unread) != 1 || unread[0].Body != "fresh msg" {
		t.Fatalf("expected 1 fresh unread message, got %+v err=%v", unread, err)
	}
}

func TestChallengeTierTokenShare(t *testing.T) {
	ctx := context.Background()
	b := openPMBoard(t)
	_ = b.RecordTokenUsage(ctx, TokenUsageEntry{ChallengeID: "a-18", OperatorID: "b1", Tier: "code", PromptTokens: 900, CompletionTokens: 100})
	_ = b.RecordTokenUsage(ctx, TokenUsageEntry{ChallengeID: "a-18", OperatorID: "b2", Tier: "reason", PromptTokens: 50, CompletionTokens: 50})
	_ = b.RecordTokenUsage(ctx, TokenUsageEntry{ChallengeID: "c-03", OperatorID: "b3", Tier: "reason", PromptTokens: 9000, CompletionTokens: 0})
	share, err := b.ChallengeTierTokenShare(ctx, "a-18", "reason")
	if err != nil || share < 0.08 || share > 0.10 {
		t.Fatalf("expected ~0.0909 share for a-18, got %f err=%v", share, err)
	}
}
