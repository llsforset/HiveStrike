package operators

import (
	"testing"
	"time"

	"github.com/llsforset/blacklance/internal/config"
)

// What a operator may spend is the time of its role times the budget scale. The
// default scale is two: on a real target a blitz operator ended on its
// twenty-eighth turn while it was still working through what it had found,
// and a operator that thinks before it acts spends several turns on one step.
// A operator is bound by its time alone: in the second real run every operator of the
// challenge ended on its number of turns, none on its time, and none had
// reached the step the challenge was about.
// The numbers here are written out, so that a change to the default or to a
// base value is seen and not followed.
func TestAOperatorsBudgetIsItsRolesBaseTimesTheScale(t *testing.T) {
	cases := []struct {
		role         OperatorRole
		scale        float64
		wantRun      time.Duration
		wantConclude time.Duration
	}{
		// The default scale: twice the base (conclude has a 45s floor for scales >= 0.1).
		{RoleScout, 0, 4 * time.Minute, 45 * time.Second},
		{RoleScout, 2, 4 * time.Minute, 45 * time.Second},
		{RoleBlitz, 0, 18 * time.Minute, 90 * time.Second},
		{RoleExploit, 0, 24 * time.Minute, 90 * time.Second},
		{RoleNeuroSym, 0, 30 * time.Minute, 2 * time.Minute},
		{RolePsychRedTeam, 0, 24 * time.Minute, 90 * time.Second},
		{RolePivot, 0, 24 * time.Minute, 90 * time.Second},
		// The scale the squad had at first, when the budget was not a setting.
		{RoleScout, 1, 2 * time.Minute, 45 * time.Second},
		{RoleBlitz, 1, 9 * time.Minute, 45 * time.Second},
		{RoleExploit, 1, 12 * time.Minute, 45 * time.Second},
		// Smaller, for a model that is fast and cheap: half the base (conclude floored at 45s).
		{RoleExploit, 0.5, 6 * time.Minute, 45 * time.Second},
		// A scale so small that a time is rounded to what the scale makes of
		// it, and is never less than a second.
		{RoleScout, 0.01, 1200 * time.Millisecond, time.Second},
		{RoleScout, 0.001, time.Second, time.Second},
	}
	for _, c := range cases {
		got := BudgetFor(c.role, c.scale)
		if got.RunBudget != c.wantRun || got.ConcludeBudget != c.wantConclude {
			t.Errorf("%s at scale %v: run=%s conclude=%s, want run=%s conclude=%s",
				c.role, c.scale, got.RunBudget, got.ConcludeBudget, c.wantRun, c.wantConclude)
		}
	}
	// The tier and the MCP servers of a role are not part of the budget, and
	// stay as the registry holds them.
	got := BudgetFor(RoleNeuroSym, 0)
	if got.DefaultTier != "code" || len(got.MCPServers) != len(RoleRegistry[RoleNeuroSym].MCPServers) {
		t.Fatalf("the tier and the servers of a role are not scaled: %+v", got)
	}
	// A role the squad does not have is given the budget of an exploit operator.
	if unknown := BudgetFor(OperatorRole("no-such-role"), 1); unknown.RunBudget != 12*time.Minute {
		t.Fatalf("an unknown role is given the budget of an exploit operator, got %+v", unknown)
	}
}

// A lease on a lead is taken for longer than any operator may work, its last word
// included, so that it does not run out under a operator still at work.
func TestALeaseOutlivesTheLongestOperator(t *testing.T) {
	if got := LongestBudget(1); got != 16*time.Minute {
		t.Fatalf("at a scale of one the longest a operator may take is 16m, got %s", got)
	}
	if got := LongestBudget(0); got != 32*time.Minute {
		t.Fatalf("at the default scale the longest a operator may take is 32m, got %s", got)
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

// The squad tells its scale to whoever asks, and the default when it was told
// nothing or given nothing.
func TestTheSquadReportsItsBudgetScale(t *testing.T) {
	sr := &SquadRunner{}
	if got := sr.BudgetScale(); got != 2 {
		t.Fatalf("a squad told nothing runs at the default scale of 2, got %v", got)
	}
	sr.SetBudgetScale(3)
	if got := sr.BudgetScale(); got != 3 {
		t.Fatalf("a squad told 3 runs at 3, got %v", got)
	}
	if got := (&SquadRunner{}).leaseTTL(); got != 33*time.Minute {
		t.Fatalf("at the default scale a lease is taken for the longest operator and a minute, 33m, got %s", got)
	}
}

// The squad's default budget scale is the one the configuration names. It is
// written in two packages because the operators keep a default of their own for a
// runner built in code; this holds the two to one number.
func TestTheSquadsDefaultScaleIsTheConfigurations(t *testing.T) {
	if DefaultBudgetScale != config.DefaultOperatorBudgetScale {
		t.Fatalf("a operator spends %v times its base budget by default, the configuration says %v", DefaultBudgetScale, config.DefaultOperatorBudgetScale)
	}
}
