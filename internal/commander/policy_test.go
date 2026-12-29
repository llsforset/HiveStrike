package commander

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/llsforset/blacklance/internal/board"
	"github.com/llsforset/blacklance/internal/mission"
)

func openCommanderTestBoard(t *testing.T) *board.Board {
	t.Helper()
	b, err := board.Open(filepath.Join(t.TempDir(), "cmd.db"))
	if err != nil {
		t.Fatalf("board.Open: %v", err)
	}
	t.Cleanup(func() { _ = b.Close() })
	return b
}

func TestWorkbenchPolicyPhasesAwaitReviewAndNoAutoUnfreeze(t *testing.T) {
	ctx := context.Background()
	b := openCommanderTestBoard(t)
	sp := &capturingSpawner{}

	reg := mission.NewBuiltinRegistry()
	q := New(b, nil, sp, CommanderConfig{
		MaxConcurrentChallenges:  2,
		MaxTotalOperators:        8,
		MaxOperatorsPerChallenge: 8,
		ChallengeBudget:          15 * time.Minute,
	})
	q.SetTakesFlags(false)
	q.SetMissions(reg)

	if err := b.UpsertChallenge(ctx, board.Challenge{
		ID: "wb-1", Title: "Monthly Report", Status: board.StatusPending,
		TaskKind: board.TaskWorkbench, WritePolicy: board.WritePolicySingleWriter,
	}); err != nil {
		t.Fatalf("UpsertChallenge: %v", err)
	}

	// Commit v1 with passing auto check -> EvaluateDeliverableAcceptance == awaiting_review.
	if _, err := b.CommitDeliverable(ctx, board.DeliverableRecord{
		ChallengeID: "wb-1", Version: 1, LogicalName: "monthly.csv",
		RelPath: "deliverables/v1/monthly.csv", SHA256: "abc123", SizeBytes: 120,
	}); err != nil {
		t.Fatalf("CommitDeliverable: %v", err)
	}
	if _, err := b.UpsertAcceptanceCheck(ctx, board.AcceptanceCheck{
		ChallengeID: "wb-1", DeliverableVersion: 1, DeliverableSHA256: "abc123",
		CheckKey: "file_non_empty", Label: "非空", Kind: board.CheckKindAuto, Required: true, Status: board.CheckPass,
	}); err != nil {
		t.Fatalf("UpsertAcceptanceCheck: %v", err)
	}

	// Tick 1: WorkbenchPolicy pauses task into awaiting_review (StatusParked) without spawning.
	now := time.Now()
	if err := q.Tick(ctx, now, 5*time.Second); err != nil {
		t.Fatalf("Tick 1: %v", err)
	}
	ch, _ := b.GetChallenge(ctx, "wb-1")
	if ch.Status != board.StatusParked {
		t.Fatalf("expected StatusParked while awaiting_review, got %s", ch.Status)
	}
	st, _ := b.GetTaskPhase(ctx, "wb-1")
	if st.Phase != "awaiting_review" {
		t.Fatalf("expected phase=awaiting_review, got %+v", st)
	}
	if len(sp.decisions) != 0 {
		t.Fatalf("expected zero operators spawned when awaiting_review, got %d", len(sp.decisions))
	}

	// Tick 2: endgame unfreeze MUST NOT auto-resume an awaiting_review task.
	if err := q.Tick(ctx, now.Add(10*time.Second), 5*time.Second); err != nil {
		t.Fatalf("Tick 2: %v", err)
	}
	ch, _ = b.GetChallenge(ctx, "wb-1")
	if ch.Status != board.StatusParked || len(sp.decisions) != 0 {
		t.Fatalf("endgame loop must not unfreeze awaiting_review task: status=%s spawned=%d", ch.Status, len(sp.decisions))
	}

	// Human accepts -> next Tick closes cleanly as StatusSolved.
	if _, err := b.ReviewDeliverable(ctx, "wb-1", 1, "abc123", "accept", "ok"); err != nil {
		t.Fatalf("ReviewDeliverable accept: %v", err)
	}
	_ = b.SetStatus(ctx, "wb-1", board.StatusSquad)
	if err := q.Tick(ctx, now.Add(20*time.Second), 5*time.Second); err != nil {
		t.Fatalf("Tick 3: %v", err)
	}
	ch, _ = b.GetChallenge(ctx, "wb-1")
	if ch.Status != board.StatusSolved {
		t.Fatalf("expected StatusSolved after deliverable accepted, got %s", ch.Status)
	}
}

func TestEngagementPolicyFourPhasesLongSessionAndQuotaScaling(t *testing.T) {
	ctx := context.Background()
	pol := EngagementPolicy{}
	pack := mission.BuiltinPentestPack()
	conc := pack.DefaultConcurrency

	// Phase 1: mapping (fresh task, no checklist items).
	s1 := TaskSnapshot{
		Challenge:   board.Challenge{ID: "pt-1", TaskKind: board.TaskPentest},
		Pack:        pack,
		Concurrency: conc,
		Elapsed:     2 * time.Minute,
	}
	d1 := pol.DecideStage(ctx, s1)
	if d1.Phase != "mapping" || d1.Action != ActionSquad {
		t.Fatalf("expected mapping+ActionSquad (no Blitz), got %+v", d1)
	}
	if q1 := pol.ComputeQuota(ctx, s1, CommanderConfig{}); q1 != 2 {
		t.Fatalf("expected mapping quota=2, got %d", q1)
	}

	// Phase 2: wide_hunt scales up to MaxOperatorsPerTask (6) on single-URL target.
	s2 := s1
	s2.CompletedOps = 1
	s2.Elapsed = 25 * time.Minute // past old 15m CTF slice!
	s2.Checklist = board.ChecklistStats{Total: 10, Pending: 7, Testing: 1, Clean: 2}
	d2 := pol.DecideStage(ctx, s2)
	if d2.Phase != "wide_hunt" {
		t.Fatalf("expected wide_hunt, got %+v", d2)
	}
	if q2 := pol.ComputeQuota(ctx, s2, CommanderConfig{}); q2 != 6 {
		t.Fatalf("expected wide_hunt quota=6 (pack cap), got %d", q2)
	}
	if act, _ := pol.EvaluateSlice(ctx, s2); act != SliceContinue {
		t.Fatalf("long_session pentest must not park at 25m, got %v", act)
	}

	// Phase 3: verify_chain forces reason tier for Verifier when unverified findings remain.
	s3 := s2
	s3.Checklist = board.ChecklistStats{Total: 10, Clean: 8, Finding: 2}
	s3.UnverifiedCnt = 2
	d3 := pol.DecideStage(ctx, s3)
	if d3.Phase != "verify_chain" || !pol.RequireVerification(s3) {
		t.Fatalf("expected verify_chain + mandatory verification, got %+v", d3)
	}
	if tier := pol.SelectTier(RoleVerifier, s3, d3); tier != "reason" {
		t.Fatalf("expected verifier tier=reason, got %q", tier)
	}
	if tier := pol.SelectTier("scout", s3, d3); tier != "fast" {
		t.Fatalf("expected scout tier=fast, got %q", tier)
	}

	// Phase 4: closure completes cleanly once checklist & verification converge.
	s4 := s3
	s4.UnverifiedCnt = 0
	s4.RunningOps = 0
	d4 := pol.DecideStage(ctx, s4)
	act4, _ := pol.EvaluateSlice(ctx, s4)
	if d4.Phase != "closure" || act4 != SliceComplete {
		t.Fatalf("expected closure + SliceComplete, got phase=%s act=%v", d4.Phase, act4)
	}
}

func TestCTFIsolationBypassInCommander(t *testing.T) {
	b := openCommanderTestBoard(t)
	sp := &capturingSpawner{}

	// 1. Standard CTF mode (takesFlags == true) always bypasses nonCTFPolicy.
	qCTF := New(b, nil, sp, CommanderConfig{})
	qCTF.SetTakesFlags(true)
	if _, _, ok := qCTF.nonCTFPolicy(board.Challenge{ID: "c1", TaskKind: board.TaskCTF}); ok {
		t.Fatalf("CTF mode must never enter nonCTFPolicy")
	}
	if _, _, ok := qCTF.nonCTFPolicy(board.Challenge{ID: "c2", TaskKind: board.TaskWorkbench}); ok {
		t.Fatalf("takesFlags=true mode must never enter nonCTFPolicy")
	}

	// 2. Legacy WFA / unnamed challenges (TaskKind == "") also bypass nonCTFPolicy.
	qNoFlags := New(b, nil, sp, CommanderConfig{})
	qNoFlags.SetTakesFlags(false)
	if _, _, ok := qNoFlags.nonCTFPolicy(board.Challenge{ID: "wfa-1", TaskKind: ""}); ok {
		t.Fatalf("empty TaskKind (legacy WFA/collab) must preserve original path")
	}
	if _, _, ok := qNoFlags.nonCTFPolicy(board.Challenge{ID: "wb-1", TaskKind: board.TaskWorkbench}); !ok {
		t.Fatalf("explicit workbench TaskKind in no-flags mode must resolve WorkbenchPolicy")
	}
}
