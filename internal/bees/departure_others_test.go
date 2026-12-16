package bees

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/llsforset/HiveStrike/internal/board"
	"github.com/llsforset/HiveStrike/internal/queen"
)

// A bee that leaves while others are at work is told in its first request
// what they are at, whether or not they hold a lead. The board lists the
// bees at work by the lead they hold; a bee sent in a direction, or a blitz
// bee, holds none, and was not to be seen there. In the second real run
// three bees held no lead on one challenge and none of them knew of the
// others.
func TestABeeIsToldInTheFirstRequestWhatTheOthersAreAt(t *testing.T) {
	d := newDeparture()
	model := d.server(t)
	t.Cleanup(model.Close)
	sr, _, ch := roomRunner(t, model.URL)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	send := func(id, role, goal string) {
		t.Helper()
		// Each plan has its own id: a plan is sent once, line by line, and
		// two plans with no id are one plan to the runner.
		plan := &queen.PlanWithRoles{Plan: board.Plan{ID: id, Challenge: ch.ID, Action: "swarm", Tier: "code", Source: "model", CreatedAt: 1},
			Roles: []board.PlanRole{{Role: role, Count: 1, Goal: goal}}}
		if err := sr.SpawnForStage(ctx, ch, queen.StageDecision{Action: queen.ActionSwarm, Tier: "code", Plan: plan}); err != nil {
			t.Fatal(err)
		}
	}
	// A first bee sent in a direction: it holds no lead.
	send("plan_a", "exploit", "Find out whether the upload endpoint accepts a web shell")
	// The first bee is at its first request, and waits there.
	select {
	case <-d.held:
	case <-ctx.Done():
		t.Fatal("the first bee never asked the model")
	}
	// A second bee leaves meanwhile.
	send("plan_b", "neuro_sym", "Read the source of the approval endpoint for a missing check")
	// The second bee asked the model while the first still waits.
	deadline := time.Now().Add(10 * time.Second)
	for len(d.firstRequests()) < 2 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	d.letGo()
	runs := waitBees(t, sr, 2)
	requests := d.firstRequests()
	if len(requests) != 2 {
		t.Fatalf("two first requests were made: %d", len(requests))
	}
	// The first bee's request says nothing of the others: it was alone.
	if strings.Contains(requests[0], "BEES AT WORK NOW") {
		t.Fatalf("the first bee was told of bees at work while it was alone:\n%s", requests[0])
	}
	byRole := map[string]board.BeeRun{}
	for _, r := range runs {
		byRole[r.Role] = r
	}
	// The second is told what the first is at: its name, its role and its
	// aim.
	second := requests[1]
	for _, want := range []string{"BEES AT WORK NOW", byRole["exploit"].ID, "exploit", "find out whether the upload endpoint accepts a web shell"} {
		if !strings.Contains(second, want) {
			t.Fatalf("the second bee is not told %q in its first request:\n%s", want, second)
		}
	}
	// It is not told of itself: it is the one reading.
	if strings.Contains(second, byRole["neuro_sym"].ID) {
		t.Fatalf("the second bee is listed among the bees at work it is told of:\n%s", second)
	}
}
