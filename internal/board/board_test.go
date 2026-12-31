package board

import (
	"context"
	"math"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func openEmptyBoard(t *testing.T) *Board {
	t.Helper()
	b, err := Open(filepath.Join(t.TempDir(), "lance.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = b.Close() })
	return b
}

func TestBoardSignalsDecayLeaseAndAttempts(t *testing.T) {
	ctx := context.Background()
	b := openEmptyBoard(t)

	if err := b.UpsertChallenge(ctx, Challenge{
		ID:              "c01",
		Title:           "Web Login",
		Description:     "Capture flag on 10.0.1.5:8080",
		TargetEndpoints: []string{"http://10.0.1.5:8080"},
		AllowedCIDRs:    []string{"10.0.1.5/32"},
		Track:           TrackWeb,
		Difficulty:      DiffMedium,
		Status:          StatusSquad,
		BasePoints:      200,
	}); err != nil {
		t.Fatalf("UpsertChallenge: %v", err)
	}

	if _, err := b.AddFact(ctx, Fact{
		ChallengeID: "c01", Kind: "vuln", Title: "SQLi", Summary: "unbacked", CreatorOperator: "op-1",
	}); err == nil {
		t.Fatalf("expected AddFact without EvidenceArtifactID to fail")
	}

	artID, err := b.AddArtifact(ctx, Artifact{
		ChallengeID: "c01", Kind: "command_output", FilePath: "/tmp/a.txt", SHA256: "abc", SizeBytes: 12,
	})
	if err != nil {
		t.Fatalf("AddArtifact: %v", err)
	}
	if _, err := b.AddFact(ctx, Fact{
		ChallengeID: "c01", Kind: "vuln", Title: "SQLi in /login", Summary: "Time-based verified",
		EvidenceArtifactID: artID, CreatorOperator: "op-1",
	}); err != nil {
		t.Fatalf("AddFact backed: %v", err)
	}

	t0 := time.Unix(1700000000, 0)
	sigFast, err := b.EmitSignal(ctx, Signal{
		ChallengeID: "c01", Kind: SigShellSession, Target: "10.0.1.5:8080/shell", Title: "ephemeral shell", PayloadJSON: `{}`,
		EvidenceArtifactID: artID, PriorityBase: 4.0, HalfLifeSec: 1800, CreatorOperator: "op-1", CreatedAt: t0,
	})
	if err != nil {
		t.Fatalf("EmitSignal fast: %v", err)
	}
	sigSlow, err := b.EmitSignal(ctx, Signal{
		ChallengeID: "c01", Kind: SigCredential, Target: "10.0.1.5:3306", Title: "db root cred", PayloadJSON: `{"user":"root"}`,
		EvidenceArtifactID: artID, PriorityBase: 3.0, HalfLifeSec: 5400, CreatorOperator: "op-1", CreatedAt: t0,
	})
	if err != nil {
		t.Fatalf("EmitSignal slow: %v", err)
	}

	ranked, err := b.ActiveSignals(ctx, "c01", t0.Add(3600*time.Second), 0.1)
	if err != nil {
		t.Fatalf("ActiveSignals: %v", err)
	}
	if len(ranked) != 2 || ranked[0].ID != sigSlow || ranked[1].ID != sigFast {
		t.Fatalf("unexpected decay ordering: %+v", ranked)
	}
	if math.Abs(ranked[1].EffectiveWeight-1.0) > 0.01 {
		t.Fatalf("want effective weight ~1.0, got %f", ranked[1].EffectiveWeight)
	}
	if n := b.CountUnclaimedOrthogonalSignals(ctx, "c01", t0); n != 2 {
		t.Fatalf("want 2 unclaimed orthogonal signals, got %d", n)
	}

	ok1, err := b.ClaimSignalLease(ctx, sigSlow, "op-ds", "primary", 5*time.Minute, t0)
	if err != nil || !ok1 {
		t.Fatalf("first claim failed: ok=%v err=%v", ok1, err)
	}
	ok2, err := b.ClaimSignalLease(ctx, sigSlow, "op-other", "primary", 5*time.Minute, t0.Add(time.Minute))
	if err != nil || ok2 {
		t.Fatalf("duplicate claim must fail: ok=%v err=%v", ok2, err)
	}
	if n := b.CountUnclaimedOrthogonalSignals(ctx, "c01", t0.Add(time.Minute)); n != 1 {
		t.Fatalf("want 1 unclaimed signal after claim, got %d", n)
	}
	peers := b.ActivePeerTargets(ctx, "c01", "op-other", t0.Add(time.Minute))
	if peers["10.0.1.5:3306"] != "op-ds" {
		t.Fatalf("expected peer target 10.0.1.5:3306->op-ds, got %+v", peers)
	}

	view, err := b.RenderCompactBoard(ctx, "c01", t0.Add(time.Minute))
	if err != nil {
		t.Fatalf("RenderCompactBoard: %v", err)
	}
	if !strings.Contains(view, "SQLi in /login") || !strings.Contains(view, "[CLAIMED by op-ds]") || !strings.Contains(view, "Capture flag on 10.0.1.5:8080") {
		t.Fatalf("compact board missing expected sections:\n%s", view)
	}
}

func TestUpsertDoesNotClobberRuntimeState(t *testing.T) {
	ctx := context.Background()
	b := openEmptyBoard(t)
	_ = b.UpsertChallenge(ctx, Challenge{ID: "c02", Title: "old", Description: "d", Track: TrackWeb, Difficulty: DiffEasy, Status: StatusPending, BasePoints: 100})
	_ = b.SetStatus(ctx, "c02", StatusSquad)
	_ = b.MarkSolved(ctx, "c02", "flag{x}")
	_ = b.AddActiveElapsed(ctx, "c02", 90)
	_ = b.UpsertChallenge(ctx, Challenge{ID: "c02", Title: "new title", Description: "new desc", Status: StatusPending, Track: TrackUnknown, Difficulty: DiffUnknown, BasePoints: 50})

	got, err := b.GetChallenge(ctx, "c02")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if got.Title != "new title" || got.BasePoints != 50 || got.Status != StatusSolved || got.FlagSubmitted != "flag{x}" || got.Track != TrackWeb || got.ActiveElapsedSec != 90 {
		t.Fatalf("unexpected state: %+v", got)
	}
}

func TestSetTargetEndpointsAndAcceptedFlags(t *testing.T) {
	ctx := context.Background()
	b := openEmptyBoard(t)
	_ = b.UpsertChallenge(ctx, Challenge{ID: "c01", Title: "t", Status: StatusSquad})
	_ = b.SetActiveElapsed(ctx, "c01", 77)
	before, _ := b.GetChallenge(ctx, "c01")

	if err := b.SetTargetEndpoints(ctx, "c01", []string{"10.0.1.5:8080"}); err != nil {
		t.Fatalf("set: %v", err)
	}
	got, _ := b.GetChallenge(ctx, "c01")
	if len(got.TargetEndpoints) != 1 || got.BoardVersion != before.BoardVersion+1 {
		t.Fatalf("unexpected endpoints/version: %+v", got)
	}
	_ = b.SetTargetEndpoints(ctx, "c01", []string{"10.0.1.5:8080"})
	again, _ := b.GetChallenge(ctx, "c01")
	if again.BoardVersion != got.BoardVersion {
		t.Fatalf("unchanged endpoints bumped version")
	}
	_ = b.SetTargetEndpoints(ctx, "c01", nil)
	closed, _ := b.GetChallenge(ctx, "c01")
	if closed.TargetEndpoints == nil || len(closed.TargetEndpoints) != 0 {
		t.Fatalf("closed target endpoints = %#v", closed.TargetEndpoints)
	}

	const ins = `INSERT INTO flag_ledger (flag_value, challenge_id, artifact_id, status, attempts, created_at, updated_at) VALUES (?, ?, '', ?, 1, 1, 1)`
	_, _ = b.DB().ExecContext(ctx, ins, "flag{a}", "c01", "accepted")
	_, _ = b.DB().ExecContext(ctx, ins, "flag{b}", "c01", "rejected")
	if n, err := b.AcceptedFlagCount(ctx, "c01"); err != nil || n != 1 {
		t.Fatalf("want 1 accepted flag, got %d err %v", n, err)
	}
}
