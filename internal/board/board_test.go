package board

import (
	"context"
	"math"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestBoardPriorityDecayAndDeadEndsAndCASLease(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "lance.db")
	b, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer b.Close()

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
		ChallengeID: "c01", Kind: "vuln", Title: "SQLi", Summary: "unbacked", CreatorOperator: "blitz-1",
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
		EvidenceArtifactID: artID, CreatorOperator: "blitz-1",
	}); err != nil {
		t.Fatalf("AddFact backed: %v", err)
	}

	t0 := time.Unix(1700000000, 0)
	sigFast, err := b.EmitSignal(ctx, Signal{
		ChallengeID: "c01", Kind: SigShellSession, Title: "ephemeral shell", PayloadJSON: `{}`,
		EvidenceArtifactID: artID, PriorityBase: 4.0, HalfLifeSec: 1800, CreatorOperator: "blitz-1", CreatedAt: t0,
	})
	if err != nil {
		t.Fatalf("EmitSignal fast: %v", err)
	}
	sigSlow, err := b.EmitSignal(ctx, Signal{
		ChallengeID: "c01", Kind: SigCredential, Title: "db root cred", PayloadJSON: `{"user":"root"}`,
		EvidenceArtifactID: artID, PriorityBase: 3.0, HalfLifeSec: 5400, CreatorOperator: "blitz-1", CreatedAt: t0,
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

	ok1, err := b.ClaimSignalLease(ctx, sigSlow, "operator-ds", "angle_a", 5*time.Minute, t0)
	if err != nil || !ok1 {
		t.Fatalf("first claim angle_a failed: ok=%v err=%v", ok1, err)
	}
	ok2, err := b.ClaimSignalLease(ctx, sigSlow, "operator-qwen", "angle_a", 5*time.Minute, t0.Add(time.Minute))
	if err != nil || ok2 {
		t.Fatalf("duplicate claim angle_a must fail: ok=%v err=%v", ok2, err)
	}
	ok3, err := b.ClaimSignalLease(ctx, sigSlow, "operator-qwen", "angle_b", 5*time.Minute, t0.Add(time.Minute))
	if err != nil || !ok3 {
		t.Fatalf("orthogonal angle_b claim must succeed: ok=%v err=%v", ok3, err)
	}

	if _, err := b.RecordDeadEnd(ctx, DeadEnd{
		ChallengeID: "c01", Fingerprint: "web:xss:/login", Reason: "CSP strict + HttpOnly", CreatorOperator: "exploit-1",
	}); err != nil {
		t.Fatalf("RecordDeadEnd: %v", err)
	}
	view, err := b.RenderCompactBoard(ctx, "c01", t0.Add(3600*time.Second))
	if err != nil {
		t.Fatalf("RenderCompactBoard: %v", err)
	}
	if !strings.Contains(view, "DEAD_ENDS") || !strings.Contains(view, "web:xss:/login") || !strings.Contains(view, "SQLi in /login") {
		t.Fatalf("compact board missing expected sections:\n%s", view)
	}
	if !strings.Contains(view, "Capture flag on 10.0.1.5:8080") {
		t.Fatalf("compact board missing description:\n%s", view)
	}

	if err := b.SaveCampaignMemory(ctx, CampaignMemory{
		ID: "mem-1", Track: TrackWeb, FamilyTag: "spring-actuator",
		Fingerprint: "Spring Boot 2.7 actuator env", WinningChain: "jolokia -> logback JNDI",
	}); err != nil {
		t.Fatalf("SaveCampaignMemory: %v", err)
	}
	mems, err := b.SearchCampaignMemory(ctx, "spring actuator", 5)
	if err != nil || len(mems) != 1 || mems[0].FamilyTag != "spring-actuator" {
		t.Fatalf("SearchCampaignMemory failed: %+v err=%v", mems, err)
	}
}

func TestUpsertDoesNotClobberRuntimeState(t *testing.T) {
	ctx := context.Background()
	b, err := Open(filepath.Join(t.TempDir(), "lance.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer b.Close()

	if err := b.UpsertChallenge(ctx, Challenge{
		ID: "c02", Title: "old", Description: "d", Track: TrackWeb, Difficulty: DiffEasy, Status: StatusPending, BasePoints: 100,
	}); err != nil {
		t.Fatalf("insert: %v", err)
	}
	if err := b.SetStatus(ctx, "c02", StatusSquad); err != nil {
		t.Fatalf("status: %v", err)
	}
	if err := b.MarkSolved(ctx, "c02", "flag{x}"); err != nil {
		t.Fatalf("solved: %v", err)
	}
	if err := b.AddActiveElapsed(ctx, "c02", 90); err != nil {
		t.Fatalf("elapsed: %v", err)
	}
	if err := b.UpsertChallenge(ctx, Challenge{
		ID: "c02", Title: "new title", Description: "new desc", Status: StatusPending, Track: TrackUnknown, Difficulty: DiffUnknown, BasePoints: 50,
	}); err != nil {
		t.Fatalf("resync: %v", err)
	}
	got, err := b.GetChallenge(ctx, "c02")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if got.Title != "new title" || got.BasePoints != 50 {
		t.Fatalf("metadata not updated: %+v", got)
	}
	if got.Status != StatusSolved || got.FlagSubmitted != "flag{x}" || got.Track != TrackWeb || got.ActiveElapsedSec != 90 {
		t.Fatalf("runtime state clobbered: %+v", got)
	}
}

// A range answers a challenge's addresses when it starts the target, and
// takes them back when the target is closed. Only that column moves: the
// status, the clocks and the version are the engine's.
func TestSetTargetEndpointsMovesOnlyThatColumn(t *testing.T) {
	ctx := context.Background()
	b := openEmptyBoard(t)
	if err := b.UpsertChallenge(ctx, Challenge{ID: "c01", Title: "t", Status: StatusSquad}); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	_ = b.SetActiveElapsed(ctx, "c01", 77)
	before, _ := b.GetChallenge(ctx, "c01")

	if err := b.SetTargetEndpoints(ctx, "c01", []string{"10.0.1.5:8080"}); err != nil {
		t.Fatalf("set: %v", err)
	}
	got, _ := b.GetChallenge(ctx, "c01")
	if len(got.TargetEndpoints) != 1 || got.TargetEndpoints[0] != "10.0.1.5:8080" {
		t.Fatalf("endpoints not written: %+v", got.TargetEndpoints)
	}
	if got.Status != StatusSquad || got.ActiveElapsedSec != 77 || got.BoardVersion != before.BoardVersion+1 {
		t.Fatalf("status=%s active=%d version=%d (was %d): only the endpoints and the version may move",
			got.Status, got.ActiveElapsedSec, got.BoardVersion, before.BoardVersion)
	}

	// Writing the same addresses again is not a change.
	if err := b.SetTargetEndpoints(ctx, "c01", []string{"10.0.1.5:8080"}); err != nil {
		t.Fatalf("set again: %v", err)
	}
	again, _ := b.GetChallenge(ctx, "c01")
	if again.BoardVersion != got.BoardVersion {
		t.Fatalf("the same addresses must not bump the version: %d then %d", got.BoardVersion, again.BoardVersion)
	}

	// A closed target has no address. A nil list is an empty one.
	if err := b.SetTargetEndpoints(ctx, "c01", nil); err != nil {
		t.Fatalf("clear: %v", err)
	}
	closed, _ := b.GetChallenge(ctx, "c01")
	if closed.TargetEndpoints == nil || len(closed.TargetEndpoints) != 0 {
		t.Fatalf("a closed target must hold an empty list, not nil: %+v", closed.TargetEndpoints)
	}
}

// A range may give a challenge several flags. How many of them the ledger
// holds as accepted is what tells the engine whether the challenge has
// anything left to take. Only accepted flags count: a refused one was never
// a flag of the challenge, and a pending one is not taken yet.
func TestAcceptedFlagCountCountsOnlyWhatThePlatformTook(t *testing.T) {
	b := openEmptyBoard(t)
	ctx := context.Background()
	const ins = `INSERT INTO flag_ledger (flag_value, challenge_id, artifact_id, status, attempts, created_at, updated_at) VALUES (?, ?, '', ?, 1, 1, 1)`
	rows := []struct{ flag, chal, status string }{
		{"flag{a}", "c1", "accepted"}, {"flag{b}", "c1", "accepted"}, {"flag{wrong}", "c1", "rejected"},
		{"flag{later}", "c1", "pending"}, {"flag{other}", "c2", "accepted"},
	}
	for _, r := range rows {
		if _, err := b.DB().ExecContext(ctx, ins, r.flag, r.chal, r.status); err != nil {
			t.Fatal(err)
		}
	}
	n, err := b.AcceptedFlagCount(ctx, "c1")
	if err != nil || n != 2 {
		t.Fatalf("c1 has two accepted flags, got %d err %v", n, err)
	}
	if n, _ := b.AcceptedFlagCount(ctx, "c2"); n != 1 {
		t.Fatalf("c2 has one accepted flag, got %d", n)
	}
	if n, _ := b.AcceptedFlagCount(ctx, "c9"); n != 0 {
		t.Fatalf("a challenge with no flag in the ledger has none, got %d", n)
	}
}
