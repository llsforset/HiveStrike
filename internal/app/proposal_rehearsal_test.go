package app

import (
	"strings"
	"testing"

	"github.com/llsforset/blacklance/internal/config"
)

// Each switch of the worker-operator proposal comes with a run without it: with the
// switch on and with it off, the rehearsal solves every challenge of the
// built-in testbed through a range that starts its targets.
func TestARehearsalSolvesEveryChallengeWithTheSwitchesOfTheProposalOnAndOff(t *testing.T) {
	cases := []struct {
		name   string
		change func(*config.Config)
	}{
		{"on", nil},
		{"off", func(c *config.Config) {
			c.Features.BoardRead = false
			c.Features.ClaimOrder = false
			c.Features.Rebuttals = false
			c.Features.Autonomy = false
			c.Features.RequestOperators = false
			c.Features.Verification = false
			c.Features.Bounties = false
			c.Features.Votes = false
			c.Features.Disputes = false
			c.Features.Difficulty = false
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rng := newRehearsalTSecBench(nil, 3)
			r := rehearseOnRange(t, rng, c.change)
			total := len(r.app.Testbed().Challenges())
			if completeOn(rng) != total {
				t.Fatalf("%d of %d challenges were completed on the range", completeOn(rng), total)
			}
			if r.report.Solved != total {
				t.Fatalf("the report must count every challenge: solved=%d of %d", r.report.Solved, total)
			}
			if starts, stops, wrong, dupes := rng.counters(); wrong != 0 || dupes != 0 {
				t.Fatalf("nothing wrong or repeated must reach the range: starts=%d stops=%d wrong=%d duplicate=%d", starts, stops, wrong, dupes)
			}
			// With autonomy on the rehearsal walks the new path: plans name
			// directions, and operators take their lead themselves. With it off
			// none does, and the plans name the leads.
			choosing, named := 0, 0
			for _, runs := range r.runs {
				for _, run := range runs {
					if strings.Contains(run.Mission, "The plan names no lead: choose the one you work on.") {
						choosing++
					}
				}
			}
			for _, p := range r.plans {
				for _, line := range p.Roles {
					if line.Signal != "" {
						named++
					}
				}
			}
			if c.name == "on" && (choosing == 0 || named != 0) {
				t.Fatalf("with autonomy on operators are sent in directions and choose their leads: %d operators chose, %d plan lines name a lead", choosing, named)
			}
			if c.name == "off" && (choosing != 0 || named == 0) {
				t.Fatalf("with autonomy off plans name leads and no operator chooses: %d operators chose, %d plan lines name a lead", choosing, named)
			}
		})
	}
}
