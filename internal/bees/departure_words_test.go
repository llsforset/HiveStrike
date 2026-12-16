package bees

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/llsforset/HiveStrike/internal/board"
	"github.com/llsforset/HiveStrike/internal/llm"
	"github.com/llsforset/HiveStrike/internal/queen"
)

// handover keeps the decision the queen hands to the swarm.
type handover struct {
	dec queen.StageDecision
}

func (h *handover) SpawnForStage(_ context.Context, _ board.Challenge, dec queen.StageDecision) error {
	h.dec = dec
	return nil
}
func (h *handover) CancelChallenge(string)     {}
func (h *handover) ActiveSolveChallenges() int { return 0 }
func (h *handover) ActiveScoutCount() int      { return 0 }
func (h *handover) RunningBees(string) int     { return 0 }

// refusingCompleter is a model that answers nothing, so the queen's rules make
// the plan.
type refusingCompleter struct{}

func (refusingCompleter) Complete(context.Context, llm.CompletionRequest) (*llm.CompletionResponse, error) {
	return nil, errors.New("no model")
}

// The words that mark a line of a plan as a check of a conclusion are written
// by the queen and read by the swarm. They are kept apart, in two packages,
// so they are held together here: the queen makes a real plan on a board, the
// swarm carries it out on the same board, and the bee it sends to check says
// in the room which conclusion it is checking.
//
// If the queen's words change and the swarm's do not follow, the swarm no
// longer knows that the line sends a bee to check: the bee is handed a lead
// to work instead, and says so.
func TestTheWordsThatMarkACheckAreTheQueens(t *testing.T) {
	sr, b, ch := planRunner(t)
	ctx := context.Background()
	art, err := b.AddArtifact(ctx, board.Artifact{ChallengeID: ch.ID, Kind: "command_output",
		FilePath: t.TempDir() + "/a.log", SHA256: "00", SizeBytes: 1})
	if err != nil {
		t.Fatal(err)
	}
	claim, err := b.AddFact(ctx, board.Fact{ChallengeID: ch.ID, Kind: "vuln", Title: "the login form can be injected", Summary: "a quote breaks it",
		EvidenceArtifactID: art, CreatorBee: "bee_a"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.EmitSignal(ctx, board.Signal{ChallengeID: ch.ID, Kind: board.SigVulnLead, Title: "sqli in /login", PheromoneBase: 4, CreatorBee: "scout"}); err != nil {
		t.Fatal(err)
	}
	// In the swarm stage and past its scout window, as when the queen plans
	// the swarm: the ladder then says swarm, and the plan is made.
	if err := b.SetClassification(ctx, ch.ID, board.TrackWeb, board.DiffHard); err != nil {
		t.Fatal(err)
	}
	if err := b.SetStatus(ctx, ch.ID, board.StatusSwarm); err != nil {
		t.Fatal(err)
	}
	if err := b.AddActiveElapsed(ctx, ch.ID, 600); err != nil {
		t.Fatal(err)
	}
	// The queen plans with no model at hand: its rules add a line that sends a
	// bee to check the oldest conclusion nobody checked.
	h := &handover{}
	q := queen.New(b, nil, h, queen.QueenConfig{MaxBeesPerChallenge: 3})
	q.SetVerification(true)
	q.SetPlanner(queen.NewModelPlanner(refusingCompleter{}))
	if err := q.Tick(ctx, time.Now(), 0); err != nil {
		t.Fatal(err)
	}
	if h.dec.Plan == nil {
		t.Fatalf("the queen planned nothing for the challenge")
	}
	// The line that sends a bee to check is found by what it is, not by its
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
		t.Fatalf("the queen's plan has no line that sends a bee to check the conclusion %s: %+v", claim, h.dec.Plan.Roles)
	}
	// The swarm carries out the queen's decision on the same board.
	if err := sr.SpawnForStage(ctx, ch, h.dec); err != nil {
		t.Fatal(err)
	}
	runs := waitBees(t, sr, len(h.dec.Plan.Roles))
	for _, r := range runs {
		if r.Mission == "" || !strings.Contains(r.Mission, claim) {
			continue
		}
		// The bee sent to check holds no lead and works none: its line says
		// which conclusion it checks.
		if r.Claimed != "" {
			t.Fatalf("the bee sent to check a conclusion was handed a lead: %+v", r)
		}
		line := startLine(t, b, r.ID)
		if !strings.Contains(line, "I am going to check whether the conclusion "+claim+" holds") {
			t.Fatalf("the bee sent to check does not say which conclusion it checks: %q", line)
		}
		return
	}
	t.Fatalf("no bee was sent to check the conclusion %s. The bees ran: %+v", claim, runs)
}
