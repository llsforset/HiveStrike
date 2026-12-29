package operators

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/llsforset/blacklance/internal/board"
	"github.com/llsforset/blacklance/internal/commander"
)

// A scout too is told in its mission what was found dead on its challenge
// already. The scout was left out: it is the first operator of a challenge, and
// there is nothing dead before it. But a challenge is scouted again when its
// target was reset and when the challenge is taken out of the park, and then
// the board holds what every operator before found dead.
func TestAScoutTooIsToldTheMethodsFoundDeadOnItsChallenge(t *testing.T) {
	d := newDeparture()
	model := d.server(t)
	t.Cleanup(model.Close)
	sr, b, ch := roomRunner(t, model.URL)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if _, err := b.RecordDeadWay(ctx, board.DeadWay{
		ChallengeID: "c1", CreatorOperator: "op_before", Method: "look for a file named flag",
		Scope: "/, /static, /uploads", Why: "no such file in any of them", Matches: []string{"flag"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := sr.SpawnForStage(ctx, ch, commander.StageDecision{Action: commander.ActionScout, Tier: "fast"}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-d.held:
	case <-ctx.Done():
		t.Fatal("the scout never asked the model")
	}
	d.letGo()
	waitOperators(t, sr, 1)
	request := d.firstRequests()[0]
	// The board of the first request holds the dead method; what is wanted is
	// that the mission holds it too, where the methods not to take again are
	// said to be dead.
	mission := request[indexOfString(request, "### MISSION"):]
	for _, want := range []string{"found dead on this challenge", "look for a file named flag", "tried: /, /static, /uploads"} {
		if !strings.Contains(mission, want) {
			t.Fatalf("the scout's mission does not say %q:\n%s", want, mission)
		}
	}
}

func indexOfString(s, part string) int {
	return strings.Index(s, part)
}
