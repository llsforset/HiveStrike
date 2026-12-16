package bees

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/llsforset/HiveStrike/internal/board"
	"github.com/llsforset/HiveStrike/internal/queen"
)

// startLine is the line a bee left in the room when it started, "" when it
// left none.
func startLine(t *testing.T, b *board.Board, beeID string) string {
	t.Helper()
	msgs, err := b.MessagesOf(context.Background(), "c1", 0)
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	for _, m := range msgs {
		if m.AuthorBee == beeID && strings.HasPrefix(m.Body, startNotePrefix) {
			lines = append(lines, m.Body)
		}
	}
	if len(lines) != 1 {
		t.Fatalf("%s left %d start lines in the room, it leaves one:\n%s", beeID, len(lines), roomText(msgs))
	}
	return lines[0]
}

// What each kind of bee says is read in one place, so that a line that does
// not say what the bee is at is seen here and nowhere else.
func TestWhatEachKindOfBeeSaysWhenItStarts(t *testing.T) {
	// The model of this runner answers at once with an empty report, so every
	// bee is an empty bee: the hold that follows one is kept short, or no
	// scout is sent after the first two.
	old := emptyBeePause
	emptyBeePause = 150 * time.Millisecond
	defer func() { emptyBeePause = old }()
	sr, b, ch := planRunner(t)
	ctx := context.Background()
	s1, _ := b.EmitSignal(ctx, board.Signal{ChallengeID: "c1", Kind: board.SigVulnLead, Title: "sqli in /login", PheromoneBase: 4, CreatorBee: "scout"})
	s2, _ := b.EmitSignal(ctx, board.Signal{ChallengeID: "c1", Kind: board.SigVulnLead, Title: "upload takes a jar", PheromoneBase: 3, CreatorBee: "scout"})
	// A bee of a plan before holds s1: the bee sent at it takes the free lead.
	if ok, err := b.ClaimSignalLease(ctx, s1, "older_bee", "plan0", time.Minute, time.Now()); err != nil || !ok {
		t.Fatalf("claim: ok=%v err=%v", ok, err)
	}
	plan := &queen.PlanWithRoles{Plan: board.Plan{ID: "plan_1", Challenge: "c1", Action: "swarm", Tier: "code", Source: "model", CreatedAt: 1}, Roles: []board.PlanRole{
		{Role: "exploit", Count: 1, Goal: "prove the injection in the username field", Signal: s1},
		{Role: "neuro_sym", Count: 1, Goal: "Read the source of the approval endpoint for a missing check"},
	}}
	if err := sr.SpawnForStage(ctx, ch, queen.StageDecision{Action: queen.ActionSwarm, Tier: "code", Plan: plan}); err != nil {
		t.Fatal(err)
	}
	runs := waitBees(t, sr, 2)
	if len(runs) != 2 {
		t.Fatalf("two bees ran: %+v", runs)
	}
	want := map[string]string{
		// Sent at a lead another bee holds: it says the lead it does hold and
		// what it was sent at.
		"exploit":   "I am going to work the lead " + s2 + " (sent at " + s1 + ", which another bee holds, prove the injection in the username field)",
		"neuro_sym": "I am going to read the source of the approval endpoint for a missing check",
	}
	for _, r := range runs {
		line := startLine(t, b, r.ID)
		if want[r.Role] == "" || !strings.Contains(line, want[r.Role]) {
			t.Fatalf("the %s bee says %q in the room, it should say it is going to %q", r.Role, line, want[r.Role])
		}
	}
	// A scout and a blitz bee are sent with a mission of the engine's own,
	// and say what that mission has them do. The two bees before them ended
	// with an empty report, so the challenge waits a moment first.
	deadline := time.Now().Add(5 * time.Second)
	for sr.holdingAfterEmptyBee("c1") && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if err := sr.SpawnForStage(ctx, ch, queen.StageDecision{Action: queen.ActionScout, Tier: "fast"}); err != nil {
		t.Fatal(err)
	}
	before := len(runs)
	scouts := waitBees(t, sr, before+1)
	scout := scouts[before]
	if line := startLine(t, b, scout.ID); !strings.Contains(line, "I am going to look the target over, classify the challenge and find leads") {
		t.Fatalf("the scout says %q in the room", line)
	}
	deadline = time.Now().Add(5 * time.Second)
	for sr.holdingAfterEmptyBee("c1") && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if err := sr.SpawnForStage(ctx, ch, queen.StageDecision{Action: queen.ActionBlitz, Tier: "fast"}); err != nil {
		t.Fatal(err)
	}
	all := waitBees(t, sr, before+2)
	blitz := all[before+1]
	if line := startLine(t, b, blitz.ID); !strings.Contains(line, "I am going to solve the challenge directly") {
		t.Fatalf("the blitz bee says %q in the room", line)
	}
	// The scout says nothing of dead methods (there are none and it is the
	// first to look), and a line never carries the whole mission.
	for _, r := range []board.BeeRun{scout, blitz} {
		if line := startLine(t, b, r.ID); strings.Contains(line, "WORKSPACE") || len([]rune(line)) > maxStartNoteRunes {
			t.Fatalf("the start line of %s carries more than what the bee is at: %q", r.ID, line)
		}
	}
}
