package commander

import (
	"context"
	"time"

	"github.com/llsforset/blacklance/internal/board"
)

type inFlightPlan struct {
	cancel    context.CancelFunc
	startedAt time.Time
}

type readyPlan struct {
	plan *PlanWithRoles
	err  error
}

type planNeed struct {
	needed        bool
	handoff       bool
	refilling     bool
	underminedDue bool
	running       int
	local         bool
}

// SetAsyncPlanning enables or disables non-blocking background execution of
// ModelPlanner calls inside Tick. When enabled, Tick launches LLM planning
// (including Council deliberation and state synthesis) in a background
// goroutine and returns immediately so sibling challenges' active clocks,
// flag retries, straggler reaping, and container releases never stall behind
// a slow planning call. Completed plans signal PlanReady() and dispatch on
// the immediately following Tick.
func (q *Commander) SetAsyncPlanning(on bool) {
	q.mu.Lock()
	q.asyncPlanning = on
	if q.planReady == nil {
		q.planReady = make(chan struct{}, 1)
	}
	if q.planInFlight == nil {
		q.planInFlight = make(map[string]*inFlightPlan)
	}
	if q.readyPlans == nil {
		q.readyPlans = make(map[string]readyPlan)
	}
	q.mu.Unlock()
}

func (q *Commander) isAsyncPlanning() bool {
	q.mu.Lock()
	on := q.asyncPlanning
	q.mu.Unlock()
	return on
}

// PlanReady returns a channel that receives a non-blocking wakeup signal
// whenever a background async plan completes and is ready for dispatch.
func (q *Commander) PlanReady() <-chan struct{} {
	q.mu.Lock()
	if q.planReady == nil {
		q.planReady = make(chan struct{}, 1)
	}
	ch := q.planReady
	q.mu.Unlock()
	return ch
}

// PlanningInFlight reports whether an async planning call is currently running
// for challengeID.
func (q *Commander) PlanningInFlight(challengeID string) bool {
	q.mu.Lock()
	_, ok := q.planInFlight[challengeID]
	q.mu.Unlock()
	return ok
}

func (q *Commander) hasActivePlan(challengeID string) bool {
	q.mu.Lock()
	_, inFlight := q.planInFlight[challengeID]
	_, ready := q.readyPlans[challengeID]
	q.mu.Unlock()
	return inFlight || ready
}

func (q *Commander) takeReadyPlan(challengeID string) (readyPlan, bool) {
	q.mu.Lock()
	rp, ok := q.readyPlans[challengeID]
	if ok {
		delete(q.readyPlans, challengeID)
	}
	q.mu.Unlock()
	return rp, ok
}

// CancelPlan aborts any in-flight async plan and discards any unconsumed ready
// plan for challengeID (called on solve, park, reset, cap, hint, or redispatch).
func (q *Commander) CancelPlan(challengeID string) {
	q.mu.Lock()
	var cancel context.CancelFunc
	if ip, ok := q.planInFlight[challengeID]; ok {
		cancel = ip.cancel
		delete(q.planInFlight, challengeID)
	}
	delete(q.readyPlans, challengeID)
	q.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// CancelPlans aborts every in-flight async plan and clears all ready plans.
func (q *Commander) CancelPlans() {
	q.mu.Lock()
	cancels := make([]context.CancelFunc, 0, len(q.planInFlight))
	for id, ip := range q.planInFlight {
		cancels = append(cancels, ip.cancel)
		delete(q.planInFlight, id)
	}
	for id := range q.readyPlans {
		delete(q.readyPlans, id)
	}
	q.mu.Unlock()
	for _, c := range cancels {
		c()
	}
}

// WaitPlans waits for all in-flight async planning goroutines to exit or until
// ctx expires. Call after CancelPlans during shutdown before closing the board.
func (q *Commander) WaitPlans(ctx context.Context) error {
	done := make(chan struct{})
	go func() {
		q.planWG.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (q *Commander) signalPlanReady() {
	q.mu.Lock()
	ch := q.planReady
	q.mu.Unlock()
	if ch == nil {
		return
	}
	select {
	case ch <- struct{}{}:
	default:
	}
}

// launchAsyncPlan starts a single background planning goroutine for c if one is
// not already in flight. Returns true when a plan is running or newly launched.
func (q *Commander) launchAsyncPlan(
	parentCtx context.Context,
	c board.Challenge,
	dec StageDecision,
	elapsed time.Duration,
	now time.Time,
	easyQueueEmpty bool,
	room chaired,
	need planNeed,
) bool {
	planCtx, cancel := context.WithCancel(parentCtx)
	ip := &inFlightPlan{cancel: cancel, startedAt: now}

	q.mu.Lock()
	if q.planInFlight == nil {
		q.planInFlight = make(map[string]*inFlightPlan)
	}
	if _, exists := q.planInFlight[c.ID]; exists {
		q.mu.Unlock()
		cancel()
		return true
	}
	q.planInFlight[c.ID] = ip
	q.mu.Unlock()

	q.planWG.Add(1)
	go func() {
		defer q.planWG.Done()
		defer cancel()

		plan, err := q.executePlan(planCtx, c, dec, elapsed, now, easyQueueEmpty, room, need)

		q.mu.Lock()
		stillCurrent := q.planInFlight[c.ID] == ip
		if stillCurrent {
			delete(q.planInFlight, c.ID)
		}
		if stillCurrent && planCtx.Err() == nil {
			if q.readyPlans == nil {
				q.readyPlans = make(map[string]readyPlan)
			}
			q.readyPlans[c.ID] = readyPlan{plan: plan, err: err}
		}
		q.mu.Unlock()

		if stillCurrent && planCtx.Err() == nil {
			q.signalPlanReady()
		}
	}()
	return true
}
