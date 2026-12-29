package commander

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/llsforset/blacklance/internal/board"
	"github.com/llsforset/blacklance/internal/llm"
)

type documentPool struct {
	active  map[string]bool
	started chan string
}

func (p *documentPool) RunningOperators(id string) int {
	if p.active[id] {
		return 1
	}
	return 0
}
func (p *documentPool) ActiveSolveChallenges() int { return len(p.active) }
func (p *documentPool) ActiveScoutCount() int      { return 0 }
func (p *documentPool) CancelChallenge(id string)  { delete(p.active, id) }
func (p *documentPool) SpawnForStage(_ context.Context, c board.Challenge, _ StageDecision) error {
	if !p.active[c.ID] && p.started != nil {
		p.started <- c.ID
	}
	p.active[c.ID] = true
	return nil
}

func documentQueue(t *testing.T, n, slots, workers int) (*Commander, *documentPool) {
	t.Helper()
	b := openCommanderBoard(t)
	for i := 0; i < n; i++ {
		c := board.Challenge{ID: fmt.Sprintf("sheet%d", i), Title: "Reconcile tables", Track: board.TrackSource, Difficulty: board.DiffHard, Status: board.StatusPending, BasePoints: 100 - i}
		if err := b.UpsertChallenge(t.Context(), c); err != nil {
			t.Fatal(err)
		}
	}
	p := &documentPool{active: map[string]bool{}}
	q := New(b, nil, p, CommanderConfig{MaxConcurrentChallenges: slots, MaxTotalOperators: workers, MinOperatorsPerChallenge: 1, MaxOperatorsPerChallenge: 4, ChallengeBudget: 22 * time.Minute})
	q.SetTakesFlags(false)
	return q, p
}

func TestWorkflowQueueClocksAndReentry(t *testing.T) {
	q, p := documentQueue(t, 4, 3, 1)
	now := time.Unix(1800000000, 0)
	available := false
	q.SetSpawnGate(func(context.Context, string) error {
		if !available {
			return errors.New("workspace busy")
		}
		return nil
	})
	tick := func(d time.Duration) {
		t.Helper()
		now = now.Add(d)
		if err := q.Tick(t.Context(), now, d); err != nil {
			t.Fatal(err)
		}
	}
	sheet := func(id string) board.Challenge {
		t.Helper()
		c, err := q.board.GetChallenge(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		return *c
	}
	tick(0)
	if len(q.visitWallStart) != 0 || sheet("sheet0").FirstStartedAt != 0 {
		t.Fatal("clock started at admission failure")
	}
	available = true
	tick(30 * time.Minute)
	if len(p.active) != 1 || !p.active["sheet0"] || len(q.visitWallStart) != 1 || sheet("sheet1").FirstStartedAt != 0 {
		t.Fatalf("invalid admission %v, clocks %v", p.active, q.visitWallStart)
	}
	tick(500 * time.Millisecond)
	tick(500 * time.Millisecond)
	if c := sheet("sheet0"); c.ActiveElapsedSec != 1 || c.Status == board.StatusParked {
		t.Fatalf("queued time or partial ticks charged: %+v", c)
	}
	if err := q.board.SetActiveElapsed(t.Context(), "sheet0", 360); err != nil {
		t.Fatal(err)
	}
	if err := q.board.SetStatus(t.Context(), "sheet0", board.StatusParked); err != nil {
		t.Fatal(err)
	}
	if got := q.giveBudgetFor(t.Context(), sheet("sheet0")); got != 6*time.Minute {
		t.Fatalf("grant %v, want 6m to restore 22m", got)
	}
}

func TestWorkflowFirstRotationGivesEveryDocumentItsOwnClock(t *testing.T) {
	q, p := documentQueue(t, 8, 3, 12)
	start := time.Unix(1800000000, 0)
	for tick := 0; tick <= 100; tick++ {
		if err := q.Tick(t.Context(), start.Add(time.Duration(tick)*30*time.Second), 30*time.Second); err != nil {
			t.Fatal(err)
		}
		if len(p.active) > 3 {
			t.Fatal("workspace capacity exceeded")
		}
	}
	c, err := q.board.GetChallenge(t.Context(), "sheet6")
	if err != nil {
		t.Fatal(err)
	}
	if !p.active[c.ID] || c.ParkCount != 0 || c.ActiveElapsedSec < 240 || c.FirstStartedAt < start.Add(44*time.Minute).Unix() {
		t.Fatalf("last batch did not get an independent first visit: %+v", c)
	}
}

// The slow planner cannot return until its peer has actually started.
// This tests dispatch order without comparing wall-clock latencies.
type documentPlanner struct{ first chan string }

func (m documentPlanner) Complete(ctx context.Context, r llm.CompletionRequest) (*llm.CompletionResponse, error) {
	if r.ChallengeID == "sheet0" {
		select {
		case id := <-m.first:
			if id != "sheet1" {
				return nil, errors.New("unexpected first worker")
			}
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return &llm.CompletionResponse{FinishReason: "stop", Content: `{"roles":[{"role":"neuro_sym","count":1,"goal":"Read the spreadsheet"}]}`}, nil
}

func TestWorkflowDispatchesReadyPlan(t *testing.T) {
	q, p := documentQueue(t, 2, 2, 4)
	p.started = make(chan string, 2)
	q.SetPlanner(NewModelPlanner(documentPlanner{p.started}))
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	if err := q.Tick(ctx, time.Now(), 0); err != nil {
		t.Fatal(err)
	}
	if ctx.Err() != nil || len(p.active) != 2 {
		t.Fatalf("independent plan was blocked: %v %v", ctx.Err(), p.active)
	}
}

func TestWorkflowDoesNotDispatchUnsavedPlans(t *testing.T) {
	q, p := documentQueue(t, 1, 1, 1)
	if _, err := q.board.DB().Exec(`CREATE TRIGGER storage_failure BEFORE INSERT ON plans BEGIN SELECT RAISE(ABORT,'test write failure'); END`); err != nil {
		t.Fatal(err)
	}
	if err := q.Tick(t.Context(), time.Now(), 0); err == nil {
		t.Fatal("plan storage failure was suppressed")
	}
	if len(p.active) != 0 || len(q.plannedAt) != 0 || len(q.visitWallStart) != 0 {
		t.Fatal("published or launched a plan despite a write error")
	}
}

func TestWorkflowScope(t *testing.T) {
	c := board.Challenge{}
	if !c.LocalWorkflow(true, false) || c.LocalWorkflow(false, false) || c.LocalWorkflow(true, true) {
		t.Fatal("incorrect workflow capability check")
	}
	c.TargetEndpoints = []string{"external"}
	if c.LocalWorkflow(true, false) {
		t.Fatal("addressed tasks are not file workflows")
	}
}

func TestWorkflowSlowPlanDoesNotDebitFirstInterval(t *testing.T) {
	q, _ := documentQueue(t, 1, 1, 1)
	start := time.Unix(1800000000, 0)
	admitted := start.Add(2 * time.Minute)
	if err := q.tick(t.Context(), start, 0, func() time.Time { return admitted }); err != nil {
		t.Fatal(err)
	}
	if err := q.Tick(t.Context(), admitted.Add(3*time.Second), 123*time.Second); err != nil {
		t.Fatal(err)
	}
	c, err := q.board.GetChallenge(t.Context(), "sheet0")
	if err != nil || c.FirstStartedAt != admitted.Unix() || c.ActiveElapsedSec != 3 || !q.visitWallStart[c.ID].Equal(admitted) {
		t.Fatalf("planning time charged to a document: %+v, %v", c, err)
	}
}
