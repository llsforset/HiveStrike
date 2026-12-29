package board

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func openTestBoardForPlatform(t *testing.T) *Board {
	t.Helper()
	b, err := Open(filepath.Join(t.TempDir(), "board.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = b.Close() })
	return b
}

func TestDeliverableVersioningChecksAndOptimisticLock(t *testing.T) {
	ctx := context.Background()
	b := openTestBoardForPlatform(t)

	if err := b.UpsertChallenge(ctx, Challenge{
		ID: "wb-report", Title: "Monthly Report", Status: StatusSquad, TaskKind: TaskWorkbench,
		WritePolicy: WritePolicySingleWriter,
	}); err != nil {
		t.Fatalf("UpsertChallenge: %v", err)
	}

	var v0, v1 int64
	_ = b.DB().QueryRowContext(ctx, `SELECT board_version FROM challenges WHERE id = ?`, "wb-report").Scan(&v0)
	d1, err := b.CommitDeliverable(ctx, DeliverableRecord{
		ChallengeID:       "wb-report",
		Version:           1,
		LogicalName:       "monthly.csv",
		RelPath:           "deliverables/v1/monthly.csv",
		SHA256:            "sha1_v1",
		SizeBytes:         256,
		ChangeSummary:     "initial draft",
		CreatedByOperator: "op_1",
	})
	if err != nil {
		t.Fatalf("CommitDeliverable v1: %v", err)
	}
	_ = b.DB().QueryRowContext(ctx, `SELECT board_version FROM challenges WHERE id = ?`, "wb-report").Scan(&v1)
	if v1 <= v0 {
		t.Fatalf("expected board_version bump after CommitDeliverable (%d -> %d)", v0, v1)
	}
	if d1.Version != 1 {
		t.Fatalf("expected v1, got v%d", d1.Version)
	}

	// Required auto check failure -> needs_revision.
	if _, err := b.UpsertAcceptanceCheck(ctx, AcceptanceCheck{
		ChallengeID: "wb-report", DeliverableVersion: 1, DeliverableSHA256: "sha1_v1",
		CheckKey: "total_reconcile", Label: "金额勾稽", Kind: CheckKindAuto, Required: true,
		Status: CheckFail, Detail: "差额 120 元", Checker: "verifier_1",
	}); err != nil {
		t.Fatalf("UpsertAcceptanceCheck fail: %v", err)
	}
	verdict, err := b.EvaluateDeliverableAcceptance(ctx, "wb-report")
	if err != nil {
		t.Fatalf("EvaluateDeliverableAcceptance: %v", err)
	}
	if verdict.Status != DelivNeedsRevision || verdict.FailedAuto != 1 {
		t.Fatalf("expected needs_revision with 1 failed auto check, got %+v", verdict)
	}
	if _, err := b.ReviewDeliverable(ctx, "wb-report", 1, "sha1_v1", "accept", ""); err == nil {
		t.Fatalf("accept must be rejected while required auto checks fail")
	}

	// Commit v2 with passing auto check -> awaiting_review (not auto-solved until human confirms!).
	if _, err := b.CommitDeliverable(ctx, DeliverableRecord{
		ChallengeID: "wb-report", Version: 2, LogicalName: "monthly.csv",
		RelPath: "deliverables/v2/monthly.csv", SHA256: "sha2_v2", SizeBytes: 280,
		ChangeSummary: "fixed 120 diff", CreatedByOperator: "op_2",
	}); err != nil {
		t.Fatalf("CommitDeliverable v2: %v", err)
	}
	if _, err := b.UpsertAcceptanceCheck(ctx, AcceptanceCheck{
		ChallengeID: "wb-report", DeliverableVersion: 2, DeliverableSHA256: "sha2_v2",
		CheckKey: "total_reconcile", Label: "金额勾稽", Kind: CheckKindAuto, Required: true,
		Status: CheckPass, Detail: "总额完全一致", Checker: "verifier_2",
	}); err != nil {
		t.Fatalf("UpsertAcceptanceCheck pass: %v", err)
	}
	verdict, err = b.EvaluateDeliverableAcceptance(ctx, "wb-report")
	if err != nil {
		t.Fatalf("EvaluateDeliverableAcceptance v2: %v", err)
	}
	if verdict.Status != DelivAwaitingReview || verdict.LatestVersion != 2 {
		t.Fatalf("expected awaiting_review on v2, got %+v", verdict)
	}

	// Optimistic lock: stale v1 or wrong SHA-256 must return ErrVersionConflict.
	if _, err := b.ReviewDeliverable(ctx, "wb-report", 1, "sha1_v1", "accept", ""); !errors.Is(err, ErrVersionConflict) {
		t.Fatalf("expected ErrVersionConflict on stale v1, got %v", err)
	}
	if _, err := b.ReviewDeliverable(ctx, "wb-report", 2, "wrong_sha", "accept", ""); !errors.Is(err, ErrVersionConflict) {
		t.Fatalf("expected ErrVersionConflict on wrong SHA-256, got %v", err)
	}

	// Valid accept on v2 succeeds -> DelivAccepted.
	accepted, err := b.ReviewDeliverable(ctx, "wb-report", 2, "sha2_v2", "accept", "确认无误")
	if err != nil {
		t.Fatalf("ReviewDeliverable accept v2: %v", err)
	}
	if accepted.Status != DelivAccepted {
		t.Fatalf("expected DelivAccepted, got %+v", accepted)
	}
}

func TestChecklistEvidenceGateStaleResetAndCTFFocusedBoardIsolation(t *testing.T) {
	ctx := context.Background()
	b := openTestBoardForPlatform(t)

	for _, ch := range []Challenge{
		{ID: "pt-01", Title: "Pentest Target", Status: StatusSquad, TaskKind: TaskPentest},
		{ID: "ctf-01", Title: "CTF Web", Status: StatusSquad, TaskKind: TaskCTF},
	} {
		if err := b.UpsertChallenge(ctx, ch); err != nil {
			t.Fatalf("UpsertChallenge %s: %v", ch.ID, err)
		}
	}

	// Register real artifact for pt-01.
	artID, err := b.AddArtifact(ctx, Artifact{
		ChallengeID: "pt-01", Kind: "http_probe", FilePath: "probe.txt",
	})
	if err != nil {
		t.Fatalf("AddArtifact: %v", err)
	}

	// Clean / finding without evidence_artifact_id MUST be rejected.
	if _, err := b.UpsertChecklistItem(ctx, ChecklistItem{
		ChallengeID: "pt-01", ItemKey: "GET /api/users::idor", Category: "idor", Status: ChecklistClean,
	}); err == nil {
		t.Fatalf("expected clean checklist item without evidence_artifact_id to fail")
	}

	// Valid pending, testing, and clean with evidence succeed.
	if _, err := b.UpsertChecklistItem(ctx, ChecklistItem{
		ChallengeID: "pt-01", ItemKey: "GET /api/users::idor", Category: "idor", Title: "Users IDOR",
		Status: ChecklistClean, EvidenceArtifactID: artID, OwnerOperator: "op_1",
	}); err != nil {
		t.Fatalf("UpsertChecklistItem clean: %v", err)
	}
	if _, err := b.UpsertChecklistItem(ctx, ChecklistItem{
		ChallengeID: "pt-01", ItemKey: "POST /api/upload::rce", Category: "upload", Title: "File Upload",
		Status: ChecklistTesting, OwnerOperator: "op_dead",
	}); err != nil {
		t.Fatalf("UpsertChecklistItem testing: %v", err)
	}

	// Orphaned testing item is reset to pending.
	resetN, err := b.ResetStaleTestingChecklist(ctx, "pt-01", map[string]bool{"op_live": true})
	if err != nil || resetN != 1 {
		t.Fatalf("expected 1 stale testing item reset, got %d err=%v", resetN, err)
	}
	stats, _ := b.ChecklistSummary(ctx, "pt-01")
	if stats.Total != 2 || stats.Clean != 1 || stats.Pending != 1 {
		t.Fatalf("unexpected checklist stats: %+v", stats)
	}

	// RenderFocusedBoard shows checklist for pentest, never for CTF.
	now := time.Now()
	ptView, err := b.RenderFocusedBoard(ctx, "pt-01", "", "", now)
	if err != nil {
		t.Fatalf("RenderFocusedBoard pt-01: %v", err)
	}
	if !strings.Contains(ptView, "COVERAGE CHECKLIST") || !strings.Contains(ptView, "File Upload") {
		t.Fatalf("expected pentest RenderFocusedBoard to include checklist section, got:\n%s", ptView)
	}
	ctfView, err := b.RenderFocusedBoard(ctx, "ctf-01", "", "", now)
	if err != nil {
		t.Fatalf("RenderFocusedBoard ctf-01: %v", err)
	}
	if strings.Contains(ctfView, "COVERAGE CHECKLIST") || strings.Contains(ctfView, "DELIVERABLE STATUS") {
		t.Fatalf("CTF RenderFocusedBoard must stay clean of non-CTF sections, got:\n%s", ctfView)
	}
}
