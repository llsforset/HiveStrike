package commander

import (
	"bytes"
	"context"
	"errors"
	"log"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/llsforset/blacklance/internal/board"
)

// The commander is told what it divides the work of. On a range that takes no
// flag, a penetration test, its question says that a target is done by its
// goals and says nothing of flags; on a range that takes them it is the
// question it always was.

// askedPrompt is the prompt the planner built for one challenge, under the
// say on whether plans name directions and the range takes flags. The model
// refuses the call: the prompt is kept whatever the call came to.
func askedPrompt(autonomy, takesFlags bool) string {
	model := &planModel{err: errors.New("no model")}
	p := NewModelPlanner(model)
	p.SetAutonomy(autonomy)
	p.SetTakesFlags(takesFlags)
	p.SetVerification(true)
	req := PlanRequest{
		Challenge: board.Challenge{ID: "web-01", Title: "Portal", Track: board.TrackWeb, Difficulty: board.DiffMedium,
			Description: "Goals of the test on this target:\n- goal shell (not reached): Command execution on the web server."},
		Action: ActionSquad, Tier: "code", MaxOperators: 3,
		Signals: []board.RankedSignal{{Signal: board.Signal{ID: "sig_1", ChallengeID: "web-01", Kind: board.SigVulnLead, Title: "a lead", PayloadJSON: `{}`, CreatorOperator: "op_a"}, EffectiveWeight: 3}},
	}
	_, _ = p.Plan(context.Background(), req)
	return p.lastPrompt()
}

func TestTheCommanderIsToldOfARangeThatTakesNoFlag(t *testing.T) {
	for _, autonomy := range []bool{false, true} {
		prompt := askedPrompt(autonomy, false)
		for _, unsaid := range []string{"capture-the-flag", "never write a flag", "the flag", "find the flag"} {
			if strings.Contains(prompt, unsaid) {
				t.Fatalf("autonomy=%v: the commander's question says nothing of %q on a range that takes no flag: %q", autonomy, unsaid, board.FirstLine(prompt))
			}
		}
		for _, said := range []string{"penetration test", "reached"} {
			if !strings.Contains(prompt, said) {
				t.Fatalf("autonomy=%v: the commander's question says %q: %q", autonomy, said, board.FirstLine(prompt))
			}
		}
	}
}

func TestTheCommandersQuestionOnAFlagRangeIsTheOneItWas(t *testing.T) {
	plain, free := askedPrompt(false, true), askedPrompt(true, true)
	for _, prompt := range []string{plain, free} {
		if !strings.Contains(board.FirstLine(prompt), "solve one capture-the-flag challenge together") || !strings.Contains(prompt, "never write a flag in your answer") {
			t.Fatalf("on a range that takes flags the question is the one it always was: %q", board.FirstLine(prompt))
		}
	}
	if strings.Contains(plain, "penetration test") || strings.Contains(free, "penetration test") {
		t.Fatal("a range that takes flags is not called a penetration test")
	}
}

// What counts as a goal reached follows the switch on verification: with it
// on, the commander is asked to send a operator to check a goal that was reported;
// with it off no operator is ever sent to check a conclusion, so the question
// does not ask for one.
func TestHowAGoalCountsInTheCommandersQuestionFollowsVerification(t *testing.T) {
	model := &planModel{err: errors.New("no model")}
	on := NewModelPlanner(model)
	on.SetTakesFlags(false)
	on.SetVerification(true)
	_, _ = on.Plan(context.Background(), planFixture())
	if p := on.lastPrompt(); !strings.Contains(p, "another operator checked the report") || !strings.Contains(p, "send one to check a goal that was reported and not checked") {
		t.Fatalf("with verification on the question asks for a goal to be checked: %q", lastLines(p))
	}
	off := NewModelPlanner(model)
	off.SetTakesFlags(false)
	off.SetVerification(false)
	_, _ = off.Plan(context.Background(), planFixture())
	if p := off.lastPrompt(); !strings.Contains(p, "reported it with evidence") || strings.Contains(p, "send one to check") {
		t.Fatalf("with verification off a reported goal counts and no check is asked for: %q", lastLines(p))
	}
}

func lastLines(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	if len(lines) > 4 {
		lines = lines[len(lines)-4:]
	}
	return strings.Join(lines, " / ")
}

// The says the commander keeps are handed to whichever planner is set, whenever
// it is set: a planner that comes after the switch is told the same as the
// one that was there.
func TestASwitchOnTheCommanderHoldsWhateverPlannerIsSet(t *testing.T) {
	model := &planModel{err: errors.New("no model")}
	q := New(nil, nil, &capturingSpawner{}, CommanderConfig{})
	q.SetPlanner(NewModelPlanner(model))
	q.SetTakesFlags(false)
	late := NewModelPlanner(model)
	q.SetPlanner(late)
	if !late.noFlags {
		t.Fatal("a planner set after the switch was told what the commander keeps")
	}
	q.SetTakesFlags(true)
	if late.noFlags {
		t.Fatal("the switch is told to the planner in place")
	}
}

// A commander told nothing works a range that takes flags: so did every range
// before there was another kind, and nothing is told otherwise.
func TestACommanderToldNothingWorksARangeThatTakesFlags(t *testing.T) {
	model := &planModel{err: errors.New("no model")}
	q := New(nil, nil, &capturingSpawner{}, CommanderConfig{})
	p := NewModelPlanner(model)
	q.SetPlanner(p)
	if p.noFlags {
		t.Fatal("a planner of a commander told nothing works a range that takes flags")
	}
	// And so does a planner told nothing directly.
	if NewModelPlanner(model).noFlags {
		t.Fatal("a planner told nothing works a range that takes flags")
	}
}

// A planner told nothing asks the question it always did, word for word in
// what differs between the ranges: the opening line and the last rule.
func TestAPlannerToldNothingKeepsTheFlagWordsOfItsQuestion(t *testing.T) {
	for _, autonomy := range []bool{false, true} {
		prompt := askedPromptUnset(autonomy)
		if !strings.Contains(board.FirstLine(prompt), planOpening) {
			t.Fatalf("autonomy=%v: the opening line is the one about a capture-the-flag challenge: %q", autonomy, board.FirstLine(prompt))
		}
		if !strings.Contains(prompt, planFlagRule) || strings.Contains(prompt, planGoalRule) {
			t.Fatalf("autonomy=%v: the rule about flags stands and the one about goals does not: %q", autonomy, board.FirstLine(prompt))
		}
		if strings.Contains(prompt, "penetration test") {
			t.Fatalf("autonomy=%v: a range that takes flags is not called a penetration test", autonomy)
		}
	}
}

// askedPromptUnset is askedPrompt with the planner told nothing of the range.
func askedPromptUnset(autonomy bool) string {
	p := NewModelPlanner(&planModel{err: errors.New("no model")})
	p.SetAutonomy(autonomy)
	_, _ = p.Plan(context.Background(), planFixture())
	return p.lastPrompt()
}

// What the commander says in the log of a round that ended without a solve
// follows the range: on one that takes no flag, the round ended without every
// goal of the target reached. The line is for the operator, who would look
// for a flag that is not there otherwise.
func TestTheLogOfARoundThatEndedFollowsTheRange(t *testing.T) {
	for _, takesFlags := range []bool{true, false} {
		ctx := context.Background()
		b := openCommanderBoard(t)
		gradedChallenge(t, b, board.DiffEasy, 0)
		sp := &capturingSpawner{}
		q := New(b, nil, sp, CommanderConfig{MaxOperatorsPerChallenge: 3})
		q.SetAdaptiveDifficulty(true)
		q.SetTakesFlags(takesFlags)
		// The round is sent, then it runs.
		for _, running := range []int{0, 1} {
			sp.running = running
			if err := q.Tick(ctx, time.Now(), 0); err != nil {
				t.Fatal(err)
			}
		}
		// The round ends and the difficulty is raised: the line of it is
		// written on that tick.
		sp.running = 0
		written := logged(t, func() { _ = q.Tick(ctx, time.Now(), 0) })
		want, unsaid := "a round of the squad ended without a flag;", "every goal"
		if !takesFlags {
			want, unsaid = "a round of the squad ended without every goal of the target reached;", "flag"
		}
		if !strings.Contains(written, want) || strings.Contains(written, unsaid) {
			t.Fatalf("takesFlags=%v: the line speaks of what the round ended without:\n%s", takesFlags, written)
		}
		if c, _ := b.GetChallenge(ctx, "c1"); c.Difficulty != board.DiffMedium {
			t.Fatalf("takesFlags=%v: the difficulty is raised on either range: %s", takesFlags, c.Difficulty)
		}
	}
}

// logged runs what and answers what was written to the log meanwhile. The
// logger of the package is the one of the standard log: it is set for the
// run of what and put back whatever came out.
func logged(t *testing.T, what func()) string {
	t.Helper()
	var buf bytes.Buffer
	log.SetOutput(&buf)
	defer log.SetOutput(os.Stderr)
	what()
	return buf.String()
}
