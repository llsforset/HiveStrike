package bees

import (
	"context"
	"testing"

	"github.com/llsforset/HiveStrike/internal/queen"
)

// A challenge is sent one scout. The runner used to look whether a bee was
// running on the challenge and then start the scout in a goroutine of its own:
// between the look and the start nothing was running there, and a second
// request in that moment (the queen's next tick, which comes a second later)
// sent a second scout. On a run of the whole engine one challenge had two
// scouts at once, the one beside the other.
//
// The test asks for the scout twice in a row, as two ticks do, and counts the
// bees that ran.
func TestAChallengeIsSentOneScoutHoweverCloseTwoRequestsFollow(t *testing.T) {
	f := newLeadFixture(t, func(string) string { return `{"facts":[],"signals":[],"dead_ends":[],"flags":[]}` })
	dec := queen.StageDecision{Action: queen.ActionScout, Tier: "fast"}
	for i := 0; i < 2; i++ {
		if err := f.sr.SpawnForStage(context.Background(), f.ch, dec); err != nil {
			t.Fatal(err)
		}
	}
	waitBee(t, f.sr)
	runs, err := f.b.BeeRunsOf(context.Background(), f.ch.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 1 {
		names := make([]string, 0, len(runs))
		for _, r := range runs {
			names = append(names, r.ID)
		}
		t.Fatalf("a challenge is sent one scout; %d bees ran on it: %v", len(runs), names)
	}
}
