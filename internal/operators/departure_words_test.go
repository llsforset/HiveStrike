package operators

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/llsforset/blacklance/internal/board"
	"github.com/llsforset/blacklance/internal/commander"
	"github.com/llsforset/blacklance/internal/llm"
)

// handover keeps the decision the commander hands to the squad.
type handover struct {
	dec commander.StageDecision
}

func (h *handover) SpawnForStage(_ context.Context, _ board.Challenge, dec commander.StageDecision) error {
	h.dec = dec
	return nil
}
func (h *handover) CancelChallenge(string)      {}
func (h *handover) ActiveSolveChallenges() int  { return 0 }
func (h *handover) ActiveScoutCount() int       { return 0 }
func (h *handover) RunningOperators(string) int { return 0 }

// refusingCompleter is a model that answers nothing, so the commander's rules make
// the plan.
type refusingCompleter struct{}

func (refusingCompleter) Complete(context.Context, llm.CompletionRequest) (*llm.CompletionResponse, error) {
	return nil, errors.New("no model")
}

// The words that mark a line of a plan as a check of a conclusion are written
// by the commander and read by the squad. They are kept apart, in two packages,
// so they are held together here: the commander makes a real plan on a board, the
// squad carries it out on the same board, and the operator it sends to check says
// in the room which conclusion it is checking.
//
// If the commander's words change and the squad's do not follow, the squad no
// longer knows that the line sends a operator to check: the operator is handed a lead
// to work instead, and says so.
func TestTheWordsThatMarkACheckAreTheCommanders(t *testing.T) {
	sr, b, ch := planRunner(t)
	ctx := context.Background()
	art, err := b.AddArtifact(ctx, board.Artifact{ChallengeID: ch.ID, Kind: "command_output",
		FilePath: t.TempDir() + "/a.log", SHA256: "00", SizeBytes: 1})
	if err != nil {
		t.Fatal(err)
	}
	claim, err := b.AddFact(ctx, board.Fact{ChallengeID: ch.ID, Kind: "vuln", Title: "the login form can be injected", Summary: "a quote breaks it",
		EvidenceArtifactID: art, CreatorOperator: "op_a"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.EmitSignal(ctx, board.Signal{ChallengeID: ch.ID, Kind: board.SigVulnLead, Title: "sqli in /login", PriorityBase: 4, CreatorOperator: "scout"}); err != nil {
		t.Fatal(err)
	}
	// In the squad stage and past its scout window, as when the commander plans
	// the squad: the ladder then says squad, and the plan is made.
	if err := b.SetClassification(ctx, ch.ID, board.TrackWeb, board.DiffHard); err != nil {
		t.Fatal(err)
	}
	if err := b.SetStatus(ctx, ch.ID, board.StatusSquad); err != nil {
		t.Fatal(err)
	}
	if err := b.AddActiveElapsed(ctx, ch.ID, 600); err != nil {
		t.Fatal(err)
	}
	// The commander plans with no model at hand: its rules add a line that sends a
	// operator to check the oldest conclusion nobody checked.
	h := &handover{}
	q := commander.New(b, nil, h, commander.CommanderConfig{MaxOperatorsPerChallenge: 3})
	q.SetVerification(true)
	q.SetPlanner(commander.NewModelPlanner(refusingCompleter{}))
	if err := q.Tick(ctx, time.Now(), 0); err != nil {
		t.Fatal(err)
	}
	if h.dec.Plan == nil {
		t.Fatalf("the commander planned nothing for the challenge")
	}
	// The line that sends a operator to check is found by what it is, not by its
	// words: it names the conclusion and no lead. The words are what is under
	// test, on both sides.
	var check *board.PlanRole
	for i := range h.dec.Plan.Roles {
		r := &h.dec.Plan.Roles[i]
		if r.Signal == "" && strings.Contains(r.Goal, claim) {
			check = r
		}
	}
	if check == nil {
		t.Fatalf("the commander's plan has no line that sends a operator to check the conclusion %s: %+v", claim, h.dec.Plan.Roles)
	}
	// The squad carries out the commander's decision on the same board.
	if err := sr.SpawnForStage(ctx, ch, h.dec); err != nil {
		t.Fatal(err)
	}
	runs := waitOperators(t, sr, len(h.dec.Plan.Roles))
	for _, r := range runs {
		if r.Mission == "" || !strings.Contains(r.Mission, claim) {
			continue
		}
		// The operator sent to check holds no lead and works none: its line says
		// which conclusion it checks.
		if r.Claimed != "" {
			t.Fatalf("the operator sent to check a conclusion was handed a lead: %+v", r)
		}
		line := startLine(t, b, r.ID)
		if !strings.Contains(line, "I am going to check whether the conclusion "+claim+" holds") {
			t.Fatalf("the operator sent to check does not say which conclusion it checks: %q", line)
		}
		return
	}
	t.Fatalf("no operator was sent to check the conclusion %s. The operators ran: %+v", claim, runs)
}
