package operators

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/llsforset/blacklance/internal/board"
	"github.com/llsforset/blacklance/internal/commander"
)

// startLine is the line a operator left in the room when it started, "" when it
// left none.
func startLine(t *testing.T, b *board.Board, operatorID string) string {
	t.Helper()
	msgs, err := b.MessagesOf(context.Background(), "c1", 0)
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	for _, m := range msgs {
		if m.AuthorOperator == operatorID && strings.HasPrefix(m.Body, startNotePrefix) {
			lines = append(lines, m.Body)
		}
	}
	if len(lines) != 1 {
		t.Fatalf("%s left %d start lines in the room, it leaves one:\n%s", operatorID, len(lines), roomText(msgs))
	}
	return lines[0]
}

// What each kind of operator says is read in one place, so that a line that does
// not say what the operator is at is seen here and nowhere else.
func TestWhatEachKindOfOperatorSaysWhenItStarts(t *testing.T) {
	// The model of this runner answers at once with an empty report, so every
	// operator is an empty operator: the hold that follows one is kept short, or no
	// scout is sent after the first two.
	old := emptyOperatorPause
	emptyOperatorPause = 150 * time.Millisecond
	defer func() { emptyOperatorPause = old }()
	sr, b, ch := planRunner(t)
	ctx := context.Background()
	s1, _ := b.EmitSignal(ctx, board.Signal{ChallengeID: "c1", Kind: board.SigVulnLead, Title: "sqli in /login", PriorityBase: 4, CreatorOperator: "scout"})
	s2, _ := b.EmitSignal(ctx, board.Signal{ChallengeID: "c1", Kind: board.SigVulnLead, Title: "upload takes a jar", PriorityBase: 3, CreatorOperator: "scout"})
	// A operator of a plan before holds s1: the operator sent at it takes the free lead.
	if ok, err := b.ClaimSignalLease(ctx, s1, "older_op", "plan0", time.Minute, time.Now()); err != nil || !ok {
		t.Fatalf("claim: ok=%v err=%v", ok, err)
	}
	plan := &commander.PlanWithRoles{Plan: board.Plan{ID: "plan_1", Challenge: "c1", Action: "squad", Tier: "code", Source: "model", CreatedAt: 1}, Roles: []board.PlanRole{
		{Role: "exploit", Count: 1, Goal: "prove the injection in the username field", Signal: s1},
		{Role: "neuro_sym", Count: 1, Goal: "Read the source of the approval endpoint for a missing check"},
	}}
	if err := sr.SpawnForStage(ctx, ch, commander.StageDecision{Action: commander.ActionSquad, Tier: "code", Plan: plan}); err != nil {
		t.Fatal(err)
	}
	runs := waitOperators(t, sr, 2)
	if len(runs) != 2 {
		t.Fatalf("two operators ran: %+v", runs)
	}
	want := map[string]string{
		// Sent at a lead another operator holds: it says the lead it does hold and
		// what it was sent at.
		"exploit":   "I am going to work the lead " + s2 + " (sent at " + s1 + ", which another operator holds, prove the injection in the username field)",
		"neuro_sym": "I am going to read the source of the approval endpoint for a missing check",
	}
	for _, r := range runs {
		line := startLine(t, b, r.ID)
		if want[r.Role] == "" || !strings.Contains(line, want[r.Role]) {
			t.Fatalf("the %s operator says %q in the room, it should say it is going to %q", r.Role, line, want[r.Role])
		}
	}
	// A scout and a blitz operator are sent with a mission of the engine's own,
	// and say what that mission has them do. The two operators before them ended
	// with an empty report, so the challenge waits a moment first.
	deadline := time.Now().Add(5 * time.Second)
	for sr.holdingAfterEmptyOperator("c1") && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if err := sr.SpawnForStage(ctx, ch, commander.StageDecision{Action: commander.ActionScout, Tier: "fast"}); err != nil {
		t.Fatal(err)
	}
	before := len(runs)
	scouts := waitOperators(t, sr, before+1)
	scout := scouts[before]
	if line := startLine(t, b, scout.ID); !strings.Contains(line, "I am going to look the target over, classify the challenge and find leads") {
		t.Fatalf("the scout says %q in the room", line)
	}
	deadline = time.Now().Add(5 * time.Second)
	for sr.holdingAfterEmptyOperator("c1") && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if err := sr.SpawnForStage(ctx, ch, commander.StageDecision{Action: commander.ActionBlitz, Tier: "fast"}); err != nil {
		t.Fatal(err)
	}
	all := waitOperators(t, sr, before+2)
	blitz := all[before+1]
	if line := startLine(t, b, blitz.ID); !strings.Contains(line, "I am going to solve the challenge directly") {
		t.Fatalf("the blitz operator says %q in the room", line)
	}
	// The scout says nothing of dead methods (there are none and it is the
	// first to look), and a line never carries the whole mission.
	for _, r := range []board.OperatorRun{scout, blitz} {
		if line := startLine(t, b, r.ID); strings.Contains(line, "WORKSPACE") || len([]rune(line)) > maxStartNoteRunes {
			t.Fatalf("the start line of %s carries more than what the operator is at: %q", r.ID, line)
		}
	}
}
