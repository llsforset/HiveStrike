package app

import (
	"testing"

	"github.com/llsforset/HiveStrike/internal/config"
)

// Each switch of the worker-bee proposal comes with a run without it: with the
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
		})
	}
}
