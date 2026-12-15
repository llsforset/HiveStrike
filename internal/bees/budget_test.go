package bees

import (
	"testing"
	"time"

	"github.com/llsforset/HiveStrike/internal/config"
)

// What a bee may spend is the base budget of its role times the budget
// scale. The default scale is two: on a real target a blitz bee ended on its
// twenty-eighth turn while it was still working through what it had found,
// and a bee that thinks before it acts spends several turns on one step.
// The numbers here are written out, so that a change to the default or to a
// base value is seen and not followed.
func TestABeesBudgetIsItsRolesBaseTimesTheScale(t *testing.T) {
	cases := []struct {
		role         BeeRole
		scale        float64
		wantTurns    int
		wantRun      time.Duration
		wantConclude time.Duration
	}{
		// The default scale: twice the base.
		{RoleScout, 0, 16, 4 * time.Minute, 40 * time.Second},
		{RoleScout, 2, 16, 4 * time.Minute, 40 * time.Second},
		{RoleBlitz, 0, 56, 18 * time.Minute, 90 * time.Second},
		{RoleExploit, 0, 72, 24 * time.Minute, 90 * time.Second},
		{RoleNeuroSym, 0, 80, 30 * time.Minute, 2 * time.Minute},
		{RolePsychRedTeam, 0, 70, 24 * time.Minute, 90 * time.Second},
		{RolePivot, 0, 64, 24 * time.Minute, 90 * time.Second},
		// The scale the swarm had at first, when the budget was not a setting.
		{RoleScout, 1, 8, 2 * time.Minute, 20 * time.Second},
		{RoleBlitz, 1, 28, 9 * time.Minute, 45 * time.Second},
		{RoleExploit, 1, 36, 12 * time.Minute, 45 * time.Second},
		// Smaller, for a model that is fast and cheap: half the base.
		{RoleExploit, 0.5, 18, 6 * time.Minute, 22500 * time.Millisecond},
		// A scale so small that a turn would be rounded away still leaves
		// the bee one turn; a time is rounded to what the scale makes of
		// it, and is never less than a second.
		{RoleScout, 0.01, 1, 1200 * time.Millisecond, time.Second},
		{RoleScout, 0.001, 1, time.Second, time.Second},
	}
	for _, c := range cases {
		got := BudgetFor(c.role, c.scale)
		if got.MaxTurns != c.wantTurns || got.RunBudget != c.wantRun || got.ConcludeBudget != c.wantConclude {
			t.Errorf("%s at scale %v: turns=%d run=%s conclude=%s, want turns=%d run=%s conclude=%s",
				c.role, c.scale, got.MaxTurns, got.RunBudget, got.ConcludeBudget, c.wantTurns, c.wantRun, c.wantConclude)
		}
	}
	// The tier and the MCP servers of a role are not part of the budget, and
	// stay as the registry holds them.
	got := BudgetFor(RoleNeuroSym, 0)
	if got.DefaultTier != "code" || len(got.MCPServers) != 2 {
		t.Fatalf("the tier and the servers of a role are not scaled: %+v", got)
	}
	// A role the swarm does not have is given the budget of an exploit bee.
	if unknown := BudgetFor(BeeRole("no-such-role"), 1); unknown.MaxTurns != 36 || unknown.RunBudget != 12*time.Minute {
		t.Fatalf("an unknown role is given the budget of an exploit bee, got %+v", unknown)
	}
}

// A lease on a lead is taken for longer than any bee may work, its last word
// included, so that it does not run out under a bee still at work.
func TestALeaseOutlivesTheLongestBee(t *testing.T) {
	if got := LongestBudget(1); got != 16*time.Minute {
		t.Fatalf("at a scale of one the longest a bee may take is 16m, got %s", got)
	}
	if got := LongestBudget(0); got != 32*time.Minute {
		t.Fatalf("at the default scale the longest a bee may take is 32m, got %s", got)
	}
	for scale := range []float64{0.5, 1, 2, 3.5} {
		for role := range RoleRegistry {
			spec := BudgetFor(role, float64(scale))
			if took := spec.RunBudget + spec.ConcludeBudget; took > LongestBudget(float64(scale)) {
				t.Fatalf("%s at scale %v may take %s, longer than the longest budget %s", role, scale, took, LongestBudget(float64(scale)))
			}
		}
	}
}

// The swarm tells its scale to whoever asks, and the default when it was told
// nothing or given nothing.
func TestTheSwarmReportsItsBudgetScale(t *testing.T) {
	sr := &SwarmRunner{}
	if got := sr.BudgetScale(); got != 2 {
		t.Fatalf("a swarm told nothing runs at the default scale of 2, got %v", got)
	}
	sr.SetBudgetScale(3)
	if got := sr.BudgetScale(); got != 3 {
		t.Fatalf("a swarm told 3 runs at 3, got %v", got)
	}
	if got := (&SwarmRunner{}).leaseTTL(); got != 33*time.Minute {
		t.Fatalf("at the default scale a lease is taken for the longest bee and a minute, 33m, got %s", got)
	}
}

// The swarm's default budget scale is the one the configuration names. It is
// written in two packages because the bees keep a default of their own for a
// runner built in code; this holds the two to one number.
func TestTheSwarmsDefaultScaleIsTheConfigurations(t *testing.T) {
	if DefaultBudgetScale != config.DefaultBeeBudgetScale {
		t.Fatalf("a bee spends %v times its base budget by default, the configuration says %v", DefaultBudgetScale, config.DefaultBeeBudgetScale)
	}
}
