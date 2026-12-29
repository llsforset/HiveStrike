package commander

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/llsforset/blacklance/internal/board"
	"github.com/llsforset/blacklance/internal/llm"
)

type gatedPlanModel struct {
	started chan struct{}
	release chan struct{}
	calls   atomic.Int32
	text    string
}

func (m *gatedPlanModel) Complete(ctx context.Context, _ llm.CompletionRequest) (*llm.CompletionResponse, error) {
	m.calls.Add(1)
	select {
	case m.started <- struct{}{}:
	default:
	}
	select {
	case <-m.release:
		return &llm.CompletionResponse{Content: m.text}, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

type asyncTestSpawner struct {
	mu      sync.Mutex
	running map[string]int
	spawns  []struct {
		id  string
		dec StageDecision
	}
}

func (s *asyncTestSpawner) SpawnForStage(_ context.Context, ch board.Challenge, dec StageDecision) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.running == nil {
		s.running = make(map[string]int)
	}
	s.spawns = append(s.spawns, struct {
		id  string
		dec StageDecision
	}{id: ch.ID, dec: dec})
	if dec.Action != ActionPark {
		s.running[ch.ID]++
	}
	return nil
}

func (s *asyncTestSpawner) RunningOperators(id string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.running[id]
}

func (s *asyncTestSpawner) ActiveSolveChallenges() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, c := range s.running {
		if c > 0 {
			n++
		}
	}
	return n
}

func (s *asyncTestSpawner) ActiveScoutCount() int { return 0 }

func (s *asyncTestSpawner) CancelChallenge(id string) {
	s.mu.Lock()
	delete(s.running, id)
	s.mu.Unlock()
}

func (s *asyncTestSpawner) spawnedFor(id string) []StageDecision {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []StageDecision
	for _, sp := range s.spawns {
		if sp.id == id {
			out = append(out, sp.dec)
		}
	}
	return out
}

func TestAsyncPlanningDoesNotBlockSiblingChallenges(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	b := openCommanderBoard(t)
	// c-plan enters squad immediately and triggers a slow ModelPlanner call.
	_ = b.UpsertChallenge(ctx, board.Challenge{
		ID: "c-plan", Title: "Slow Plan Target", Track: board.TrackWeb, Difficulty: board.DiffHard,
		Status: board.StatusSquad, BasePoints: 500, TargetEndpoints: []string{"http://10.0.1.2:8080/"},
	})
	// c-blitz is a sibling fast-path challenge that must dispatch and tick without waiting on c-plan.
	_ = b.UpsertChallenge(ctx, board.Challenge{
		ID: "c-blitz", Title: "Fast Blitz Target", Track: board.TrackWeb, Difficulty: board.DiffEasy,
		Status: board.StatusBlitz, BasePoints: 100, TargetEndpoints: []string{"http://10.0.1.3:8080/"},
	})
	// c-wait sits behind MaxConcurrentChallenges=2 (lower points in DiffHard)
	// and must NOT steal c-plan's reserved slot.
	_ = b.UpsertChallenge(ctx, board.Challenge{
		ID: "c-wait", Title: "Queued Third Target", Track: board.TrackWeb, Difficulty: board.DiffHard,
		Status: board.StatusSquad, BasePoints: 50, TargetEndpoints: []string{"http://10.0.1.4:8080/"},
	})

	model := &gatedPlanModel{
		started: make(chan struct{}, 4),
		release: make(chan struct{}),
		text:    `{"rationale":"async plan ready","roles":[{"role":"striker","count":1,"lane":"auth-session","scope_key":"10.0.1.2:8080/login","focus":"auth","goal":"get flag"}]}`,
	}
	sp := &asyncTestSpawner{}
	q := New(b, nil, sp, CommanderConfig{
		MaxConcurrentChallenges:  2,
		MaxTotalOperators:        8,
		MaxOperatorsPerChallenge: 4,
	})
	q.SetPlanner(NewModelPlanner(model))
	q.SetAsyncPlanning(true)
	defer func() {
		q.CancelPlans()
		_ = q.WaitPlans(context.Background())
	}()

	now := time.Unix(1_700_050_000, 0)
	t0 := time.Now()
	if err := q.Tick(ctx, now, 0); err != nil {
		t.Fatalf("tick 1: %v", err)
	}
	if elapsed := time.Since(t0); elapsed > 500*time.Millisecond {
		t.Fatalf("async tick 1 blocked for %s waiting on slow planner", elapsed)
	}

	// Wait briefly until the background planner goroutine reaches Complete().
	select {
	case <-model.started:
	case <-time.After(2 * time.Second):
		t.Fatal("background planner never started")
	}

	if !q.PlanningInFlight("c-plan") {
		t.Fatal("expected c-plan to report PlanningInFlight=true")
	}
	if got := sp.spawnedFor("c-blitz"); len(got) != 1 || got[0].Action != ActionBlitz {
		t.Fatalf("sibling c-blitz should dispatch immediately on tick 1 without waiting on c-plan, got %+v", got)
	}
	if got := sp.spawnedFor("c-wait"); len(got) != 0 {
		t.Fatalf("c-wait must not steal c-plan's reserved concurrency slot, got %+v", got)
	}

	// Tick 2 while c-plan is still blocked: must stay non-blocking, advance c-blitz's
	// clock, and avoid launching a duplicate planner call for c-plan.
	t1 := time.Now()
	if err := q.Tick(ctx, now.Add(5*time.Second), 5*time.Second); err != nil {
		t.Fatalf("tick 2: %v", err)
	}
	if elapsed := time.Since(t1); elapsed > 500*time.Millisecond {
		t.Fatalf("async tick 2 blocked for %s", elapsed)
	}
	if calls := model.calls.Load(); calls != 1 {
		t.Fatalf("expected exactly 1 planner call while in-flight, got %d", calls)
	}
	chBlitz, _ := b.GetChallenge(ctx, "c-blitz")
	if chBlitz.ActiveElapsedSec < 5 {
		t.Fatalf("expected c-blitz active clock to advance while c-plan is planning, got %ds", chBlitz.ActiveElapsedSec)
	}

	// Release the slow planner and expect immediate PlanReady() wakeup.
	close(model.release)
	select {
	case <-q.PlanReady():
	case <-time.After(2 * time.Second):
		t.Fatal("expected PlanReady() wakeup once async plan finished")
	}

	// Tick 3 pops the ready plan and dispatches c-plan immediately.
	if err := q.Tick(ctx, now.Add(6*time.Second), time.Second); err != nil {
		t.Fatalf("tick 3: %v", err)
	}
	gotPlan := sp.spawnedFor("c-plan")
	if len(gotPlan) != 1 || gotPlan[0].Plan == nil || gotPlan[0].Plan.Plan.Source != PlanSourceModel {
		t.Fatalf("expected tick 3 to dispatch ready model plan for c-plan, got %+v", gotPlan)
	}
	if q.PlanningInFlight("c-plan") {
		t.Fatal("expected PlanningInFlight=false after dispatch")
	}
}

func TestAsyncPlanCancelledWhenChallengeSolvedMidPlan(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	b := openCommanderBoard(t)
	_ = b.UpsertChallenge(ctx, board.Challenge{
		ID: "c-solve", Title: "Solved Mid-Plan", Track: board.TrackWeb, Difficulty: board.DiffHard,
		Status: board.StatusSquad, BasePoints: 400, TargetEndpoints: []string{"http://10.0.1.9:8080/"},
	})
	model := &gatedPlanModel{
		started: make(chan struct{}, 2),
		release: make(chan struct{}),
		text:    `{"rationale":"late","roles":[{"role":"striker","count":1,"focus":"late","goal":"late"}]}`,
	}
	sp := &asyncTestSpawner{}
	q := New(b, nil, sp, CommanderConfig{MaxConcurrentChallenges: 2})
	q.SetPlanner(NewModelPlanner(model))
	q.SetAsyncPlanning(true)

	now := time.Unix(1_700_060_000, 0)
	if err := q.Tick(ctx, now, 0); err != nil {
		t.Fatalf("tick 1: %v", err)
	}
	select {
	case <-model.started:
	case <-time.After(2 * time.Second):
		t.Fatal("planner did not start")
	}

	// Challenge is solved before the planner finishes.
	_ = b.SetStatus(ctx, "c-solve", board.StatusSolved)
	if err := q.Tick(ctx, now.Add(2*time.Second), 2*time.Second); err != nil {
		t.Fatalf("tick 2: %v", err)
	}
	waitCtx, waitCancel := context.WithTimeout(ctx, 2*time.Second)
	defer waitCancel()
	if err := q.WaitPlans(waitCtx); err != nil {
		t.Fatalf("in-flight plan was not cancelled promptly when challenge solved: %v", err)
	}
	if q.PlanningInFlight("c-solve") {
		t.Fatal("expected PlanningInFlight=false after solve cancellation")
	}
	if got := sp.spawnedFor("c-solve"); len(got) != 0 {
		t.Fatalf("solved challenge must never dispatch a cancelled plan, got %+v", got)
	}
	var planCount int
	_ = b.DB().QueryRowContext(ctx, `SELECT COUNT(*) FROM plans WHERE challenge_id = 'c-solve'`).Scan(&planCount)
	if planCount != 0 {
		t.Fatalf("cancelled plan must not be persisted to board, got %d plan(s)", planCount)
	}
}
