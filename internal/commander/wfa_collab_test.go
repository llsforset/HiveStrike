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

func TestFixedVisitBudgetAndMaxThreeMilestoneExtensions(t *testing.T) {
	// 1. Fixed VisitBudget always returns the configured base slice (no 4-tier escalation).
	if got := VisitBudget(25 * time.Minute); got != 25*time.Minute {
		t.Fatalf("VisitBudget(25m) = %s, want 25m", got)
	}
	if got := VisitBudget(15 * time.Minute); got != 15*time.Minute {
		t.Fatalf("VisitBudget(15m) = %s, want 15m", got)
	}

	// 2. Commander unfreeze always grants a fixed 25m slice and posts Round-N re-entry note.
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
		MaxTotalOperators:        21,
		MinOperatorsPerChallenge: 1,
		MaxOperatorsPerChallenge: 8,
		ChallengeBudget:          25 * time.Minute,
	})

	elapsed := 25 * time.Minute
	for passIdx := 0; passIdx < 3; passIdx++ {
		_ = b.IncrementParkCount(ctx, "c-rot")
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
		if gotGrant != 25*time.Minute {
			t.Fatalf("round %d (ParkCount=%d): grant = %s, want fixed 25m", passIdx+2, after.ParkCount, gotGrant)
		}
		elapsed += 25 * time.Minute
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

	// 3. L2+ breakthroughs extend +8m at most 3 times per visit (25m -> 33m -> 41m -> 49m),
	// then park to rotate when a waiting peer exists; with no waiting peer, keep-alive extends +25m in-place.
	b2, err := board.Open(filepath.Join(t.TempDir(), "ext.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer b2.Close()
	for _, c := range []board.Challenge{
		{ID: "c-ext", Title: "Breakthrough Target", Track: board.TrackWeb, Difficulty: board.DiffHard, Status: board.StatusSquad, FirstStartedAt: 100, BasePoints: 500, TargetEndpoints: []string{"10.0.0.1:80"}},
		{ID: "c-peer", Title: "Waiting Peer", Track: board.TrackWeb, Difficulty: board.DiffHard, Status: board.StatusParked, FirstStartedAt: 100, ParkCount: 1, BasePoints: 400, TargetEndpoints: []string{"10.0.0.2:80"}},
	} {
		if err := b2.UpsertChallenge(ctx, c); err != nil {
			t.Fatal(err)
		}
	}
	q2 := New(b2, nil, &recordSpawner{}, CommanderConfig{
		MaxConcurrentChallenges:  1,
		MaxTotalOperators:        21,
		MinOperatorsPerChallenge: 1,
		MaxOperatorsPerChallenge: 8,
		ChallengeBudget:          25 * time.Minute,
	})
	_ = b2.SetActiveElapsed(ctx, "c-ext", int64((2 * time.Minute).Seconds()))
	if err := q2.Tick(ctx, time.Unix(1_700_000_010, 0), 0); err != nil {
		t.Fatal(err)
	}
	artID, _ := b2.AddArtifact(ctx, board.Artifact{ChallengeID: "c-ext", Kind: "cmd", FilePath: filepath.Join(t.TempDir(), "a.log"), SHA256: "aa", SizeBytes: 4})
	boundaries := []time.Duration{25 * time.Minute, 33 * time.Minute, 41 * time.Minute}
	for i, at := range boundaries {
		_, _ = b2.AddFact(ctx, board.Fact{
			ChallengeID: "c-ext", Kind: "cred",
			Title:              "breakthrough cred #" + string(rune('1'+i)),
			Summary:            "verified credential",
			EvidenceArtifactID: artID, CreatorOperator: "op1",
		})
		_ = b2.SetActiveElapsed(ctx, "c-ext", int64(at.Seconds()))
		if err := q2.Tick(ctx, time.Unix(1_700_000_100+int64(i*100), 0), 0); err != nil {
			t.Fatalf("extension #%d tick: %v", i+1, err)
		}
		ch, _ := b2.GetChallenge(ctx, "c-ext")
		wantBonus := int64(((i + 1) * 8 * 60))
		if ch.Status != board.StatusSquad || ch.BudgetBonusSec != wantBonus {
			t.Fatalf("extension #%d: got status=%s bonus=%ds, want squad/%ds", i+1, ch.Status, ch.BudgetBonusSec, wantBonus)
		}
	}
	// 4th breakthrough at 49m MUST NOT extend again because a waiting peer exists -> park!
	_, _ = b2.AddFact(ctx, board.Fact{
		ChallengeID: "c-ext", Kind: "cred", Title: "breakthrough cred #4", Summary: "4th cred",
		EvidenceArtifactID: artID, CreatorOperator: "op1",
	})
	_ = b2.SetActiveElapsed(ctx, "c-ext", int64((49 * time.Minute).Seconds()))
	if err := q2.Tick(ctx, time.Unix(1_700_000_500, 0), 0); err != nil {
		t.Fatalf("4th boundary tick: %v", err)
	}
	chFinal, _ := b2.GetChallenge(ctx, "c-ext")
	if chFinal.Status != board.StatusParked || chFinal.BudgetBonusSec != int64((24*time.Minute).Seconds()) {
		t.Fatalf("after 3 extensions with waiting peer, challenge must park at 49m, got status=%s bonus=%ds", chFinal.Status, chFinal.BudgetBonusSec)
	}

	// 4. With zero waiting peers, keep-alive extends a full fixed 25m slice in-place.
	_ = b2.SetStatus(ctx, "c-peer", board.StatusSolved)
	_ = b2.SetStatus(ctx, "c-ext", board.StatusSquad)
	_ = b2.SetActiveElapsed(ctx, "c-ext", int64((49 * time.Minute).Seconds()))
	if err := q2.Tick(ctx, time.Unix(1_700_000_600, 0), 0); err != nil {
		t.Fatalf("zero-peer keep-alive tick: %v", err)
	}
	chSolo, _ := b2.GetChallenge(ctx, "c-ext")
	if chSolo.Status != board.StatusSquad || chSolo.BudgetBonusSec != int64((49*time.Minute).Seconds()) {
		t.Fatalf("with zero waiting peers, expected in-place +25m keep-alive (bonus=49m), got status=%s bonus=%ds", chSolo.Status, chSolo.BudgetBonusSec)
	}
}

func TestDifficultyFirstUntriedThenROIScheduling(t *testing.T) {
	ctx := context.Background()
	b, err := board.Open(filepath.Join(t.TempDir(), "diffprio.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	// Untried easy (200pt) must beat untried medium (600pt), untried hard (1700pt),
	// and already-tried easy; within same difficulty, higher ROI wins.
	for _, c := range []board.Challenge{
		{ID: "hard-high", Title: "Hard High", Track: board.TrackIntranet, Difficulty: board.DiffHard, Status: board.StatusPending, BasePoints: 1700, TargetEndpoints: []string{"10.0.0.1:80"}},
		{ID: "med-high", Title: "Med High", Track: board.TrackWeb, Difficulty: board.DiffMedium, Status: board.StatusPending, BasePoints: 600, TargetEndpoints: []string{"10.0.0.2:80"}},
		{ID: "easy-low", Title: "Easy Low", Track: board.TrackWeb, Difficulty: board.DiffEasy, Status: board.StatusPending, BasePoints: 200, TargetEndpoints: []string{"10.0.0.3:80"}},
		{ID: "easy-high", Title: "Easy High", Track: board.TrackWeb, Difficulty: board.DiffEasy, Status: board.StatusPending, BasePoints: 300, TargetEndpoints: []string{"10.0.0.4:80"}},
		{ID: "tried-easy", Title: "Tried Easy", Track: board.TrackWeb, Difficulty: board.DiffEasy, Status: board.StatusSquad, FirstStartedAt: 10, BasePoints: 500, TargetEndpoints: []string{"10.0.0.5:80"}},
	} {
		if err := b.UpsertChallenge(ctx, c); err != nil {
			t.Fatal(err)
		}
	}
	sp := &documentPool{active: map[string]bool{}}
	q := New(b, nil, sp, CommanderConfig{
		MaxConcurrentChallenges:  1,
		MaxTotalOperators:        21,
		MinOperatorsPerChallenge: 1,
		MaxOperatorsPerChallenge: 8,
		ChallengeBudget:          25 * time.Minute,
	})
	// Tick 1: untried easy-high (300pt) beats easy-low (200pt), med-high (600pt), hard-high (1700pt), and tried-easy.
	if err := q.Tick(ctx, time.Unix(1_700_000_000, 0), 0); err != nil {
		t.Fatal(err)
	}
	if !sp.active["easy-high"] || sp.active["med-high"] || sp.active["hard-high"] {
		t.Fatalf("expected untried easy-high dispatched first, active=%v", sp.active)
	}
	// Mark easy-high and easy-low solved -> next must be med-high (not hard-high).
	sp.active["easy-high"] = false
	_ = b.SetStatus(ctx, "easy-high", board.StatusSolved)
	_ = b.SetStatus(ctx, "easy-low", board.StatusSolved)
	if err := q.Tick(ctx, time.Unix(1_700_000_100, 0), 0); err != nil {
		t.Fatal(err)
	}
	if !sp.active["med-high"] || sp.active["hard-high"] {
		t.Fatalf("expected untried med-high ahead of hard-high, active=%v", sp.active)
	}
	// Mark med-high solved -> hard-high starts directly in Squad (skipping Blitz).
	sp.active["med-high"] = false
	_ = b.SetStatus(ctx, "med-high", board.StatusSolved)
	if err := q.Tick(ctx, time.Unix(1_700_000_200, 0), 0); err != nil {
		t.Fatal(err)
	}
	hh, _ := b.GetChallenge(ctx, "hard-high")
	if hh.Status != board.StatusSquad {
		t.Fatalf("expected hard-high to skip Blitz and enter Squad, got %s", hh.Status)
	}

	// Parked re-entry: same ParkCount prefers easier difficulty (medium over hard) even if hard has higher points.
	sp.active["hard-high"] = false
	_ = b.SetStatus(ctx, "tried-easy", board.StatusSolved)
	_ = b.SetStatus(ctx, "hard-high", board.StatusParked)
	_ = b.IncrementParkCount(ctx, "hard-high")
	_ = b.UpsertChallenge(ctx, board.Challenge{
		ID: "med-parked", Title: "Parked Med", Track: board.TrackWeb, Difficulty: board.DiffMedium,
		Status: board.StatusParked, FirstStartedAt: 50, ParkCount: 1, BasePoints: 400, TargetEndpoints: []string{"10.0.0.6:80"},
	})
	_ = b.IncrementParkCount(ctx, "med-parked")
	if err := q.Tick(ctx, time.Unix(1_700_000_300, 0), 0); err != nil {
		t.Fatal(err)
	}
	mp, _ := b.GetChallenge(ctx, "med-parked")
	hh2, _ := b.GetChallenge(ctx, "hard-high")
	if mp.Status != board.StatusSquad || hh2.Status != board.StatusParked {
		t.Fatalf("expected parked medium to unfreeze ahead of parked hard in same pass, got med=%s hard=%s", mp.Status, hh2.Status)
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
