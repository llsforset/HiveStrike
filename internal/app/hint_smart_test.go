package app

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/llsforset/blacklance/internal/board"
	"github.com/llsforset/blacklance/internal/config"
)

func TestSmartHintRequires60mCumulativeStallAndPass1(t *testing.T) {
	if got := SmartHintStallBudget(25 * time.Minute); got != 60*time.Minute {
		t.Fatalf("SmartHintStallBudget(25m) = %s, want 60m", got)
	}
	if got := SmartHintStallBudget(15 * time.Minute); got != 60*time.Minute {
		t.Fatalf("SmartHintStallBudget(15m) = %s, want 60m", got)
	}
	if got := SmartHintStallBudget(5 * time.Minute); got != 15*time.Minute {
		t.Fatalf("SmartHintStallBudget(5m) = %s, want 15m scaled", got)
	}

	// Below 60m cumulative stalled active time -> held.
	under := SmartHintNeed{
		ChallengeBudget: 25 * time.Minute,
		ActiveElapsed:   90 * time.Minute,
		StalledActive:   59*time.Minute + 59*time.Second,
	}
	if ok, reason := SmartHintDecision(under); ok || reason != "below_stalled_active_budget" {
		t.Fatalf("under-60m decision = (%v, %q), want (false, below_stalled_active_budget)", ok, reason)
	}

	// Pass-1 zero-hint sweep still blocks even at >=60m stalled.
	pass1 := under
	pass1.StalledActive = 65 * time.Minute
	pass1.HasUntouchedPending = true
	if ok, reason := SmartHintDecision(pass1); ok || reason != "pass1_untouched_pending" {
		t.Fatalf("pass1 decision = (%v, %q), want (false, pass1_untouched_pending)", ok, reason)
	}

	// Exactly 60m cumulative stalled active time after Pass 1 -> approved.
	ready := under
	ready.StalledActive = 60 * time.Minute
	if ok, reason := SmartHintDecision(ready); !ok || reason != "ready_stalled_60m" {
		t.Fatalf("60m stalled decision = (%v, %q), want (true, ready_stalled_60m)", ok, reason)
	}

	// Already unlocked or complete -> refused.
	taken := ready
	taken.Taken = true
	if ok, reason := SmartHintDecision(taken); ok || reason != "already_unlocked" {
		t.Fatalf("taken decision = (%v, %q), want (false, already_unlocked)", ok, reason)
	}
	done := ready
	done.Complete = true
	if ok, reason := SmartHintDecision(done); ok || reason != "already_complete" {
		t.Fatalf("complete decision = (%v, %q), want (false, already_complete)", ok, reason)
	}
}

func TestSmartHintStalledClockAcrossParkResumeAndDeduplicatedMilestones(t *testing.T) {
	ctx := context.Background()
	b, err := board.Open(filepath.Join(t.TempDir(), "lance.db"))
	if err != nil {
		t.Fatalf("open board: %v", err)
	}
	t.Cleanup(func() { _ = b.Close() })

	if err := b.UpsertChallenge(ctx, board.Challenge{
		ID: "b-02", Title: "multi-flag intranet", Track: board.TrackIntranet, Difficulty: board.DiffHard,
		Status: board.StatusSquad, BasePoints: 1200,
	}); err != nil {
		t.Fatal(err)
	}
	for _, aid := range []string{"art_1", "art_2", "art_3"} {
		_, _ = b.AddArtifact(ctx, board.Artifact{ID: aid, ChallengeID: "b-02", Kind: "command_output", FilePath: "/tmp/" + aid})
	}

	a := &App{
		board: b,
		cfg:   &config.Config{ChallengeBudget: 25 * time.Minute},
	}

	// Round 1: 20m active, then valid credential milestone resets stalled clock to 0.
	_ = b.AddActiveElapsed(ctx, "b-02", int64((20 * time.Minute).Seconds()))
	if _, err := b.AddFact(ctx, board.Fact{
		ChallengeID: "b-02", Kind: "cred", Title: "Valid admin login on portal",
		Summary: "verified access", EvidenceArtifactID: "art_1", CreatorOperator: "op1",
	}); err != nil {
		t.Fatal(err)
	}
	need := a.smartHintNeedOf("b-02")
	if need.StalledActive != 0 || need.MilestoneMask&board.MilestoneAuthAccess == 0 {
		t.Fatalf("first AuthAccess milestone must reset stalled clock: %+v", need)
	}

	// Next 35m active (e.g. 25m Round 1 remainder + parked while peers run + 10m Round 2):
	// posting repeated same-stage creds & routine notes MUST NOT reset stalled clock.
	_ = b.AddActiveElapsed(ctx, "b-02", int64((35 * time.Minute).Seconds()))
	if _, err := b.AddFact(ctx, board.Fact{
		ChallengeID: "b-02", Kind: "cred", Title: "Another user credential found",
		Summary: "same auth stage", EvidenceArtifactID: "art_2", CreatorOperator: "op2",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := b.AddFact(ctx, board.Fact{
		ChallengeID: "b-02", Kind: "note", Title: "Sweep status update",
		Summary: "still scanning", EvidenceArtifactID: "art_3", CreatorOperator: "op2",
	}); err != nil {
		t.Fatal(err)
	}
	need = a.smartHintNeedOf("b-02")
	if need.StalledActive != 35*time.Minute {
		t.Fatalf("repeated same-stage cred/note must not reset stalled clock: got %s, want 35m", need.StalledActive)
	}
	if ok, _ := SmartHintDecision(need); ok {
		t.Fatalf("35m stalled must stay held")
	}

	// Capturing a real distinct accepted flag resets stalled clock to 0.
	_, _ = b.DB().ExecContext(ctx,
		`INSERT INTO flag_ledger (flag_value, challenge_id, artifact_id, status, attempts, last_response, created_at, updated_at) VALUES ('flag{real1}', 'b-02', '', 'accepted', 1, 'correct', 100, 100)`)
	need = a.smartHintNeedOf("b-02")
	if need.StalledActive != 0 || need.FlagsTaken != 1 {
		t.Fatalf("accepted flag must reset stalled clock: %+v", need)
	}

	// Accumulate 60m across two slices (25m + park + 35m) with duplicate flag & chatter -> unlocks!
	_ = b.AddActiveElapsed(ctx, "b-02", int64((25 * time.Minute).Seconds()))
	_, _ = b.DB().ExecContext(ctx,
		`INSERT INTO flag_ledger (flag_value, challenge_id, artifact_id, status, attempts, last_response, created_at, updated_at) VALUES ('flag{dup1}', 'b-02', '', 'accepted', 1, 'duplicate', 200, 200)`)
	_ = b.AddActiveElapsed(ctx, "b-02", int64((35 * time.Minute).Seconds()))
	need = a.smartHintNeedOf("b-02")
	if need.StalledActive != 60*time.Minute {
		t.Fatalf("duplicate flag must not reset stalled clock: got %s, want 60m", need.StalledActive)
	}
	if ok, reason := SmartHintDecision(need); !ok || reason != "ready_stalled_60m" {
		t.Fatalf("60m cumulative stall across slices = (%v, %q), want (true, ready_stalled_60m)", ok, reason)
	}
}
