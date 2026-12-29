package commander

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/llsforset/blacklance/internal/board"
)

func TestPlanDedupAndDepsAndBlindVerification(t *testing.T) {
	req := PlanRequest{
		Challenge:    board.Challenge{ID: "c1", Track: board.TrackWeb},
		Action:       ActionSquad,
		Tier:         "code",
		MaxOperators: 8,
		Unverified: []board.Fact{{
			ID: "fact_disputed", Kind: "vuln", Title: "SQLi on /login",
			Summary: "SHOULD_NOT_APPEAR_IN_BLIND_PLAN_LINE",
		}},
		Votes: []board.VoteCount{{
			Record: board.RecordRef{Kind: board.RecFact, ID: "fact_disputed"}, Questions: 1,
		}},
	}
	raw := `{"rationale":"split by orthogonal modules","roles":[
		{"role":"striker","count":1,"lane":"static-audit","scope_key":"mod-a","focus":"audit A","goal":"Audit module A","check":"Unit tests pass"},
		{"role":"striker","count":1,"lane":"","scope_key":"mod-a","focus":"dup A","goal":"Audit module A!","check":"dup"},
		{"role":"striker","count":1,"lane":"cross-branch-synth","scope_key":"merge","focus":"merge","goal":"Write final output","check":"All rows covered","deps":["mod-a"]}
	]}`
	plan, why := planFromAnswer(req, raw, true)
	if plan == nil {
		t.Fatalf("planFromAnswer failed: %s", why)
	}
	if plan.DedupDropped != 1 || len(plan.Roles) != 2 {
		t.Fatalf("expected 1 dedup drop and 2 roles, got dropped=%d roles=%+v", plan.DedupDropped, plan.Roles)
	}
	if plan.Roles[1].Check != "All rows covered" || len(plan.Roles[1].Deps) != 1 || plan.Roles[1].Deps[0] != "mod-a" {
		t.Fatalf("expected structured check+deps preserved, got %+v", plan.Roles[1])
	}
	withV := withVerification(plan, req)
	if len(withV.Roles) != 3 {
		t.Fatalf("expected contested claim to add blind verifier, got %+v", withV.Roles)
	}
	vLine := withV.Roles[2]
	if vLine.Role != RoleVerifier || !strings.Contains(vLine.Goal, checkBlindPrefix) || strings.Contains(vLine.Goal, "SHOULD_NOT_APPEAR_IN_BLIND_PLAN_LINE") {
		t.Fatalf("expected blind verifier line hiding summary, got %+v", vLine)
	}

	// Already having a RoleVerifier in the plan must NOT append a duplicate checker.
	again := withVerification(withV, req)
	if len(again.Roles) != 3 {
		t.Fatalf("expected existing RoleVerifier to suppress duplicate checker, got %+v", again.Roles)
	}

	// Uncontested routine Scout inventory notes on a local workspace must NOT
	// trigger an automatic extra checker on a model plan.
	routineReq := PlanRequest{
		Challenge:    board.Challenge{ID: "c-local", Track: board.TrackSource},
		MaxOperators: 8,
		Unverified: []board.Fact{{
			ID: "fact_layout", Kind: "service", Title: "Workspace layout: 4 stub modules",
			Summary: "4 files present", CreatorOperator: "c-local_scout_primary_1",
		}},
	}
	basePlan := &PlanWithRoles{
		Plan:  board.Plan{ID: "p1", Source: PlanSourceModel},
		Roles: []board.PlanRole{{Role: RoleStriker, Count: 1, Goal: "Implement module A"}},
	}
	if got := withVerification(basePlan, routineReq); len(got.Roles) != 1 {
		t.Fatalf("expected routine uncontested local scout note to skip redundant checker, got %+v", got.Roles)
	}
}

func TestOrthogonalPartitionScalingUpTo1Plus7(t *testing.T) {
	req := PlanRequest{
		Challenge: board.Challenge{
			ID: "c-wide",
			Description: "Implement independent modules: pkg/alpha.py, pkg/beta.py, pkg/gamma.py, pkg/delta.py, pkg/epsilon.py, pkg/zeta.py.",
		},
		MaxOperators: 8,
		FlagTotal:    3,
		Operators:    []board.OperatorRun{{ID: "op0", Role: "scout", Outcome: "completed"}},
		Facts:        []board.Fact{{ID: "f1", Kind: "note", Title: "mapped"}},
	}
	if got := EffectivePlanQuota(req, 0); got != 6 {
		t.Fatalf("expected 6 orthogonal modules to scale to 6 (within 1+7 cap), got %d", got)
	}
}

func TestLargeCorpusCoupledWorkspaceWaveQuota(t *testing.T) {
	req := PlanRequest{
		Challenge: board.Challenge{
			ID: "wfa-ops-sample",
			Description: "Local transactional workspace with state.db, ./bin/erp CLI, submission/output.csv, and policies/ (84 files total — enumerate all via search_files or ls).",
		},
		MaxOperators: 8,
		Operators:    []board.OperatorRun{{ID: "op0", Role: "scout", Outcome: "completed"}},
		Facts:        []board.Fact{{ID: "f1", Kind: "note", Title: "mapped"}},
	}
	if !IsLargeCorpusCoupledWorkspace(req) {
		t.Fatalf("expected large-corpus coupled workspace to be detected")
	}
	if got := EffectivePlanQuota(req, 0); got != 4 {
		t.Fatalf("expected Wave-1 quota=4 (3 read-only analysts + 1 writer), got %d", got)
	}
	req.Operators = append(req.Operators, board.OperatorRun{ID: "op1", Role: "striker", Outcome: "completed"})
	if got := EffectivePlanQuota(req, 0); got != 1 {
		t.Fatalf("expected Wave-2+ quota=1 (single exclusive Auditor/Repairer), got %d", got)
	}
}

func TestMarkRuntimeStateStalePreservesStaticFacts(t *testing.T) {
	b, err := board.Open(filepath.Join(t.TempDir(), "b.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	ctx := context.Background()
	if err := b.UpsertChallenge(ctx, board.Challenge{ID: "c1", Title: "t", Description: "d"}); err != nil {
		t.Fatal(err)
	}
	if _, err := b.AddFact(ctx, board.Fact{ChallengeID: "c1", Kind: "cred", Title: "admin cookie", Summary: "PHPSESSID=abc", EvidenceArtifactID: "art_1", CreatorOperator: "op1", CreatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if _, err := b.AddFact(ctx, board.Fact{ChallengeID: "c1", Kind: "vuln", Title: "static source bug", Summary: "buffer overflow in parse()", EvidenceArtifactID: "art_2", CreatorOperator: "op1", CreatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	n, err := b.MarkRuntimeStateStale(ctx, "c1", 2)
	if err != nil || n != 1 {
		t.Fatalf("expected 1 ephemeral runtime fact marked stale, got n=%d err=%v", n, err)
	}
	facts, _ := b.ListRecentFacts(ctx, "c1", 10)
	for _, f := range facts {
		if f.Title == "admin cookie" && !strings.Contains(f.Summary, "[stale-before-reset-gen2:") {
			t.Fatalf("ephemeral cookie fact not tagged stale: %+v", f)
		}
		if f.Title == "static source bug" && strings.Contains(f.Summary, "stale") {
			t.Fatalf("static source fact should NOT be tagged stale: %+v", f)
		}
	}
}

func TestFourTierEscalatingRotationBudgetsAndScaling(t *testing.T) {
	// 1. Standard 15m base -> 15m -> 30m -> 60m -> 20m -> 20m (no lifetime cap).
	want15 := []struct {
		round int
		want  time.Duration
	}{
		{1, 15 * time.Minute},
		{2, 30 * time.Minute},
		{3, 60 * time.Minute},
		{4, 20 * time.Minute},
		{5, 20 * time.Minute},
	}
	for _, tc := range want15 {
		if got := RoundVisitBudget(tc.round, 15*time.Minute); got != tc.want {
			t.Fatalf("RoundVisitBudget(%d, 15m) = %s, want %s", tc.round, got, tc.want)
		}
	}

	// 2. Short 8m base scales proportionally (1 : 2 : 4 : 4/3).
	if got := RoundVisitBudget(1, 8*time.Minute); got != 8*time.Minute {
		t.Fatalf("short R1 = %s, want 8m", got)
	}
	if got := RoundVisitBudget(2, 8*time.Minute); got != 16*time.Minute {
		t.Fatalf("short R2 = %s, want 16m", got)
	}
	if got := RoundVisitBudget(3, 8*time.Minute); got != 32*time.Minute {
		t.Fatalf("short R3 = %s, want 32m", got)
	}
	if got := RoundVisitBudget(4, 8*time.Minute); got != 10*time.Minute+40*time.Second {
		t.Fatalf("short R4 = %s, want 10m40s", got)
	}

	// 3. Commander unfreeze follows 30m -> 60m -> 20m -> 20m and posts Round-N re-entry note.
	ctx := context.Background()
	b, err := board.Open(filepath.Join(t.TempDir(), "rot.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if err := b.UpsertChallenge(ctx, board.Challenge{
		ID: "c-rot", Title: "Hard Target", Track: board.TrackWeb, Difficulty: board.DiffHard,
		Status: board.StatusParked, FirstStartedAt: 100, BasePoints: 500, TargetEndpoints: []string{"10.0.0.1:80"},
	}); err != nil {
		t.Fatal(err)
	}
	q := New(b, nil, &recordSpawner{}, CommanderConfig{
		MaxConcurrentChallenges:  1,
		MaxTotalOperators:        8,
		MinOperatorsPerChallenge: 1,
		MaxOperatorsPerChallenge: 6,
		ChallengeBudget:          15 * time.Minute,
	})

	elapsed := 15 * time.Minute
	expectedGrants := []time.Duration{30 * time.Minute, 60 * time.Minute, 20 * time.Minute, 20 * time.Minute}
	for passIdx, wantGrant := range expectedGrants {
		_ = b.IncrementParkCount(ctx, "c-rot") // ParkCount becomes 1, 2, 3, 4
		_ = b.SetStatus(ctx, "c-rot", board.StatusParked)
		_ = b.SetActiveElapsed(ctx, "c-rot", int64(elapsed.Seconds()))
		before, _ := b.GetChallenge(ctx, "c-rot")
		if err := q.Tick(ctx, time.Unix(1_700_000_000+int64(passIdx*1000), 0), 0); err != nil {
			t.Fatalf("tick round %d: %v", passIdx+2, err)
		}
		after, _ := b.GetChallenge(ctx, "c-rot")
		if after.Status != board.StatusSquad {
			t.Fatalf("round %d: expected status=squad, got %s", passIdx+2, after.Status)
		}
		gotGrant := time.Duration(after.BudgetBonusSec-before.BudgetBonusSec) * time.Second
		if gotGrant != wantGrant {
			t.Fatalf("round %d (ParkCount=%d): grant = %s, want %s", passIdx+2, after.ParkCount, gotGrant, wantGrant)
		}
		elapsed += wantGrant
	}
	msgs, _ := b.MessagesOf(ctx, "c-rot", 0)
	reentryNotes := 0
	for _, m := range msgs {
		if strings.Contains(m.Body, "[COORDINATOR ROUND") {
			reentryNotes++
		}
	}
	if reentryNotes < 3 {
		t.Fatalf("expected passive Round-N re-entry verification notes, got %d", reentryNotes)
	}

	// 4. In-place keep-alive (zero waiting peers) walks 30m -> 60m -> 20m without parking.
	if err := b.UpsertChallenge(ctx, board.Challenge{
		ID: "c-solo", Title: "Solo Target", Track: board.TrackWeb, Difficulty: board.DiffHard,
		Status: board.StatusSquad, FirstStartedAt: 100, BasePoints: 500, TargetEndpoints: []string{"10.0.0.2:80"},
	}); err != nil {
		t.Fatal(err)
	}
	chSolo, _ := b.GetChallenge(ctx, "c-solo")
	if g := q.giveBudgetFor(ctx, *chSolo); g != 30*time.Minute {
		t.Fatalf("keep-alive step 1 (R1->R2) = %s, want 30m", g)
	}
	if g := q.giveBudgetFor(ctx, *chSolo); g != 60*time.Minute {
		t.Fatalf("keep-alive step 2 (R2->R3) = %s, want 60m", g)
	}
	if g := q.giveBudgetFor(ctx, *chSolo); g != 20*time.Minute {
		t.Fatalf("keep-alive step 3 (R3->R4) = %s, want 20m", g)
	}
}

func TestRound4ConsecutiveNoProgressDeprioritizationAndFairnessGuard(t *testing.T) {
	ctx := context.Background()
	b, err := board.Open(filepath.Join(t.TempDir(), "r4stale.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	for _, c := range []board.Challenge{
		{ID: "stale-r4", Title: "Stagnant R4", Track: board.TrackWeb, Difficulty: board.DiffHard, Status: board.StatusParked, FirstStartedAt: 100, BasePoints: 900, TargetEndpoints: []string{"10.0.0.1:80"}},
		{ID: "healthy-r4", Title: "Healthy R4", Track: board.TrackWeb, Difficulty: board.DiffHard, Status: board.StatusParked, FirstStartedAt: 100, BasePoints: 100, TargetEndpoints: []string{"10.0.0.2:80"}},
	} {
		if err := b.UpsertChallenge(ctx, c); err != nil {
			t.Fatal(err)
		}
		for i := 0; i < 3; i++ {
			_ = b.IncrementParkCount(ctx, c.ID) // Enter Round 4 (ParkCount=3)
		}
		_ = b.SetActiveElapsed(ctx, c.ID, int64((105 * time.Minute).Seconds()))
	}
	// Make healthy-r4 have ParkCount=5 (2 ahead of stale-r4's ParkCount=3) to verify
	// a deprioritized peer NEVER blocks healthy peers via the minParkCount+1 fairness guard.
	_ = b.IncrementParkCount(ctx, "healthy-r4")
	_ = b.IncrementParkCount(ctx, "healthy-r4")

	q := New(b, nil, &recordSpawner{}, CommanderConfig{
		MaxConcurrentChallenges:  1,
		MaxTotalOperators:        6,
		MinOperatorsPerChallenge: 1,
		MaxOperatorsPerChallenge: 6,
		ChallengeBudget:          15 * time.Minute,
	})
	staleCh, _ := b.GetChallenge(ctx, "stale-r4")

	// Simulate 2 consecutive Round-4 visits with zero new substantive breakthroughs.
	q.resetVisitOnUnfreeze(ctx, *staleCh, time.Unix(1_700_000_000, 0))
	q.noteParkOutcome(ctx, *staleCh)
	if q.isDeprioritized(ctx, *staleCh) {
		t.Fatal("1 stagnant Round-4 visit must NOT deprioritize yet")
	}
	q.resetVisitOnUnfreeze(ctx, *staleCh, time.Unix(1_700_000_600, 0))
	q.noteParkOutcome(ctx, *staleCh)
	if !q.isDeprioritized(ctx, *staleCh) {
		t.Fatal("2 consecutive zero-progress Round-4 visits must deprioritize the challenge")
	}

	// Tick with 1 slot: despite stale-r4 having 9x higher points AND lower ParkCount (3 vs 5),
	// healthy-r4 MUST unfreeze instead of being blocked by deprioritized stale-r4!
	if err := q.Tick(ctx, time.Unix(1_700_001_000, 0), 0); err != nil {
		t.Fatalf("tick: %v", err)
	}
	hAfter, _ := b.GetChallenge(ctx, "healthy-r4")
	sAfter, _ := b.GetChallenge(ctx, "stale-r4")
	if hAfter.Status != board.StatusSquad || sAfter.Status != board.StatusParked {
		t.Fatalf("expected healthy-r4 to unfreeze ahead of Round-4-stagnant stale-r4, got healthy=%s stale=%s", hAfter.Status, sAfter.Status)
	}

	// Receiving a hint immediately clears Round-4 stagnation deprioritization.
	q.NotifyHintReceived("stale-r4")
	if q.isDeprioritized(ctx, *staleCh) {
		t.Fatal("NotifyHintReceived must clear Round-4 stagnation deprioritization")
	}
}

type windDownCaptureSpawner struct {
	recordSpawner
	woundDown []string
	cancelled []string
}

func (s *windDownCaptureSpawner) WindDownChallenge(id string) {
	s.woundDown = append(s.woundDown, id)
}

func (s *windDownCaptureSpawner) CancelChallenge(id string) {
	s.cancelled = append(s.cancelled, id)
}

func TestParkUsesWindDownBeforeReleaseAndCorrectsBinaryToWebAndPartialPriority(t *testing.T) {
	ctx := context.Background()
	b, err := board.Open(filepath.Join(t.TempDir(), "p0fixes.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()

	// 1. Park calls WindDownChallenge even when a target releaser is installed.
	if err := b.UpsertChallenge(ctx, board.Challenge{
		ID: "park-me", Title: "CMS App", Track: board.TrackBinary, Difficulty: board.DiffHard,
		Status: board.StatusSquad, FirstStartedAt: 100, BasePoints: 400, TargetEndpoints: []string{"http://10.0.0.10:8080/"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := b.UpsertChallenge(ctx, board.Challenge{
		ID: "waiting-peer", Title: "Peer", Track: board.TrackWeb, Difficulty: board.DiffHard,
		Status: board.StatusPending, BasePoints: 400, TargetEndpoints: []string{"http://10.0.0.11:80/"},
	}); err != nil {
		t.Fatal(err)
	}
	_ = b.SetActiveElapsed(ctx, "park-me", int64((15 * time.Minute).Seconds()))
	sp := &windDownCaptureSpawner{}
	var released []string
	q := New(b, nil, sp, CommanderConfig{
		MaxConcurrentChallenges:  1,
		MaxTotalOperators:        8,
		MinOperatorsPerChallenge: 1,
		MaxOperatorsPerChallenge: 6,
		ChallengeBudget:          15 * time.Minute,
	})
	q.SetReleaser(func(_ context.Context, id string) error {
		released = append(released, id)
		return nil
	})
	if err := q.Tick(ctx, time.Unix(1_700_005_000, 0), 0); err != nil {
		t.Fatalf("tick: %v", err)
	}
	// Bidirectional track correction: HTTP-only CMS misclassified as binary_pwn -> web!
	pm, _ := b.GetChallenge(ctx, "park-me")
	if pm.Track != board.TrackWeb {
		t.Fatalf("expected HTTP-only misclassified binary_pwn to auto-correct to web, got %s", pm.Track)
	}
	if len(sp.woundDown) != 1 || sp.woundDown[0] != "park-me" || len(sp.cancelled) != 0 {
		t.Fatalf("expected Park to invoke WindDownChallenge (not hard CancelChallenge) before release, got woundDown=%v cancelled=%v", sp.woundDown, sp.cancelled)
	}
	if len(released) != 1 || released[0] != "park-me" {
		t.Fatalf("expected target releaser called after wind-down, got %v", released)
	}

	// 2. Pass-1 priority: partially-solved multi-flag (4/6) ranks ahead of 0-flag hard single-flag.
	b2, err := board.Open(filepath.Join(t.TempDir(), "pass1.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer b2.Close()
	for _, c := range []board.Challenge{
		{ID: "single-zero", Title: "Hard Single", Track: board.TrackWeb, Difficulty: board.DiffHard, Status: board.StatusPending, BasePoints: 500, TargetEndpoints: []string{"http://10.0.0.1:80/"}},
		{ID: "multi-partial", Title: "Partial Multi", Track: board.TrackIntranet, Difficulty: board.DiffHard, Status: board.StatusPending, BasePoints: 1800, TargetEndpoints: []string{"http://10.0.0.2:80/"}},
	} {
		_ = b2.UpsertChallenge(ctx, c)
	}
	sp2 := &documentPool{active: map[string]bool{}}
	q2 := New(b2, nil, sp2, CommanderConfig{
		MaxConcurrentChallenges:  1,
		MaxTotalOperators:        8,
		MinOperatorsPerChallenge: 1,
		MaxOperatorsPerChallenge: 6,
		ChallengeBudget:          15 * time.Minute,
	})
	q2.SetFlagCount(func(id string) int {
		if id == "multi-partial" {
			return 6
		}
		return 1
	})
	q2.SetFlagProgress(func(id string) (int, int) {
		if id == "multi-partial" {
			return 4, 6
		}
		return 0, 1
	})
	if err := q2.Tick(ctx, time.Unix(1_700_006_000, 0), 0); err != nil {
		t.Fatalf("pass1 tick: %v", err)
	}
	mp, _ := b2.GetChallenge(ctx, "multi-partial")
	sz, _ := b2.GetChallenge(ctx, "single-zero")
	if mp.FirstStartedAt == 0 || sz.FirstStartedAt != 0 {
		t.Fatalf("expected partially-solved multi-flag (4/6) dispatched ahead of 0-flag single, got multi=%+v single=%+v", mp, sz)
	}
}
