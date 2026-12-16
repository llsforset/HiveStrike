package queen

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/llsforset/HiveStrike/internal/board"
	"github.com/llsforset/HiveStrike/internal/llm"
)

// councilModel is a model that answers the three kinds of question the queen
// asks, and keeps what it was asked. A proposal is asked for with the words
// of the proposal question; the division with the words of the plan question.
type councilModel struct {
	mu        sync.Mutex
	proposals []string // the system prompt and the question of each call that asked for a proposal
	plans     []string // the system prompt and the question of each call that asked for a division
	// division is what the model answers when it is asked to divide the work.
	division string
	// silent are the roles whose proposal does not come back: the call fails.
	silent map[string]bool
	// divisionErr makes the call that divides the work fail.
	divisionErr bool
}

func (m *councilModel) Complete(_ context.Context, req llm.CompletionRequest) (*llm.CompletionResponse, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	// What the model was asked, as it reads it: every message in turn.
	var asked strings.Builder
	system := ""
	for _, msg := range req.Messages {
		asked.WriteString(msg.Content + "\n")
		if msg.Role == "system" && system == "" {
			system = msg.Content
		}
	}
	if strings.Contains(system, proposalMark) {
		m.proposals = append(m.proposals, asked.String())
		if m.silent[roleOfQuestion(system)] {
			return nil, errors.New("no answer from this role")
		}
		return &llm.CompletionResponse{Content: `{"approach":"` + roleOfQuestion(system) + `: get in through the login form and read the approval endpoint as an employee"}`, FinishReason: "stop"}, nil
	}
	m.plans = append(m.plans, asked.String())
	if m.divisionErr {
		return nil, errors.New("503 upstream")
	}
	return &llm.CompletionResponse{Content: m.division, FinishReason: "stop"}, nil
}

// roleOfQuestion is the role a proposal was asked in the name of, read back
// out of the question.
func roleOfQuestion(system string) string {
	for _, role := range []string{RoleExploit, RoleNeuroSym, RolePsychRedTeam, RolePivot} {
		if strings.Contains(system, "Answer as the "+role+" of the swarm") {
			return role
		}
	}
	return "?"
}

// A challenge is planned once its scout has reported, and the plan sends bees
// that then work for many minutes on the directions it names. Before, that
// plan was made by one question to one model, which never heard another
// point of view.
//
// From here on the queen holds a short meeting before the first plan of a
// challenge: the challenge, what the scout found and the leads are put to
// bees of two or three different roles, each of which proposes how to go on
// in a few sentences; the queen then reads the proposals, names where they
// contradict each other, and divides the work in directions of its own.
func TestTheQueenHoldsAMeetingBeforeTheFirstPlanOfAChallenge(t *testing.T) {
	ctx := context.Background()
	b := openQueenBoard(t)
	swarmChallenge(t, b)
	sp := &capturingSpawner{}
	q := New(b, nil, sp, QueenConfig{MaxBeesPerChallenge: 3})
	model := &councilModel{division: `{"rationale":"two ways in","roles":[{"role":"exploit","count":1,"goal":"prove the injection in the login form"},{"role":"neuro_sym","count":1,"goal":"read the approval endpoint for a missing check"}]}`}
	q.SetPlanner(NewModelPlanner(model))
	q.SetCouncil(true)
	if err := q.Tick(ctx, time.Now(), 0); err != nil {
		t.Fatal(err)
	}
	// Bees of different roles were asked what to do, before the division.
	if n := len(model.proposals); n < 2 || n > 3 {
		t.Fatalf("two or three roles propose how to go on; %d were asked", n)
	}
	seen := map[string]bool{}
	for _, p := range model.proposals {
		seen[roleOfQuestion(p)] = true
	}
	if len(seen) != len(model.proposals) {
		t.Fatalf("the proposals come from different roles: %v", seen)
	}
	// Each was told the challenge and what the scout found.
	for _, p := range model.proposals {
		for _, want := range []string{"## CHALLENGE c1", "sqli in /login", "Answer with ONE JSON object"} {
			if !strings.Contains(p, want) {
				t.Fatalf("a proposal is asked without %q:\n%s", want, p)
			}
		}
	}
	// The division was asked for after the proposals, and it was given them.
	if len(model.plans) != 1 {
		t.Fatalf("the work is divided once, after the meeting; it was asked %d times", len(model.plans))
	}
	for _, want := range []string{"PROPOSALS", RoleExploit + ": get in through the login form"} {
		if !strings.Contains(model.plans[0], want) {
			t.Fatalf("the queen divides the work without the proposals; %q is missing:\n%s", want, model.plans[0])
		}
	}
	// The plan is the queen's division, and it says it was made after a meeting.
	plan, roles, err := b.LatestPlan(ctx, "c1")
	if err != nil || plan == nil || len(roles) != 2 {
		t.Fatalf("the plan of the meeting is stored: %v %+v", err, roles)
	}
	if plan.Source != PlanSourceCouncil {
		t.Fatalf("the plan says where it comes from: %q", plan.Source)
	}
}

// councilQueen is a queen on a board with one challenge in the swarm stage,
// whose plans are made by the given model with the meeting switched on or
// off. It answers the queen and the spawner that keeps its decisions.
func councilQueen(t *testing.T, model *councilModel, council bool) (*Queen, *board.Board, *capturingSpawner) {
	t.Helper()
	b := openQueenBoard(t)
	swarmChallenge(t, b)
	sp := &capturingSpawner{}
	q := New(b, nil, sp, QueenConfig{MaxBeesPerChallenge: 3})
	q.SetPlanner(NewModelPlanner(model))
	q.SetCouncil(council)
	return q, b, sp
}

// twoWays is a division of the work in two directions.
const twoWays = `{"rationale":"two ways in","roles":[{"role":"exploit","count":1,"goal":"prove the injection in the login form"},{"role":"neuro_sym","count":1,"goal":"read the approval endpoint for a missing check"}]}`

// With the switch off no meeting is held, and the plan is made as it always
// was: one question, to the queen alone.
func TestNoMeetingIsHeldWithTheSwitchOff(t *testing.T) {
	ctx := context.Background()
	model := &councilModel{division: twoWays}
	q, b, _ := councilQueen(t, model, false)
	if err := q.Tick(ctx, time.Now(), 0); err != nil {
		t.Fatal(err)
	}
	if len(model.proposals) != 0 || len(model.plans) != 1 {
		t.Fatalf("with the switch off one question is put to the queen alone; %d proposals and %d divisions were asked", len(model.proposals), len(model.plans))
	}
	plan, _, err := b.LatestPlan(ctx, "c1")
	if err != nil || plan == nil || plan.Source != PlanSourceModel {
		t.Fatalf("the plan is a model plan like any other: %v %+v", err, plan)
	}
}

// A meeting costs model calls, so it is held once for a challenge. The plan
// made after it, while the challenge goes on, is made as plans were before.
func TestTheMeetingIsHeldOnceForAChallenge(t *testing.T) {
	ctx := context.Background()
	model := &councilModel{division: twoWays}
	q, _, sp := councilQueen(t, model, true)
	if err := q.Tick(ctx, time.Now(), 0); err != nil {
		t.Fatal(err)
	}
	first := len(model.proposals)
	if first == 0 {
		t.Fatal("the first plan of the challenge is made after a meeting")
	}
	// The bees of the plan ended, and the time after which a new plan is due
	// has passed.
	sp.running = 0
	if err := q.Tick(ctx, time.Now().Add(PlanMinInterval+time.Minute), 0); err != nil {
		t.Fatal(err)
	}
	if len(model.plans) != 2 {
		t.Fatalf("a second plan is made after the first; the queen was asked %d times", len(model.plans))
	}
	if len(model.proposals) != first {
		t.Fatalf("the meeting is held once; it was held %d times", len(model.proposals)/first)
	}
	if strings.Contains(model.plans[1], "PROPOSALS OF THE MEETING") {
		t.Fatal("the second plan is asked without the proposals of the meeting")
	}
}

// A plan made by rule, because the model answered nothing, is not a plan
// that came out of a meeting: the meeting is held again when a model is
// there to be asked.
func TestAMeetingWhosePlanFellBackOnTheRulesIsHeldAgain(t *testing.T) {
	ctx := context.Background()
	model := &councilModel{division: twoWays, divisionErr: true}
	q, b, sp := councilQueen(t, model, true)
	if err := q.Tick(ctx, time.Now(), 0); err != nil {
		t.Fatal(err)
	}
	plan, _, err := b.LatestPlan(ctx, "c1")
	if err != nil || plan == nil || plan.Source != PlanSourceRule {
		t.Fatalf("the model did not answer, so the plan is made by rule: %v %+v", err, plan)
	}
	// The model is back.
	model.mu.Lock()
	model.divisionErr = false
	model.mu.Unlock()
	sp.running = 0
	if err := q.Tick(ctx, time.Now().Add(PlanMinInterval+time.Minute), 0); err != nil {
		t.Fatal(err)
	}
	if plan, _, _ = b.LatestPlan(ctx, "c1"); plan == nil || plan.Source != PlanSourceCouncil {
		t.Fatalf("the meeting is held again, and its plan is the model's: %+v", plan)
	}
}

// A proposal that does not come back is left out and the meeting goes on
// with the others. When none comes back the work is divided as it would have
// been without a meeting, and nothing is said to the queen of proposals it
// does not have.
func TestAMeetingGoesOnWithTheProposalsThatCameBack(t *testing.T) {
	ctx := context.Background()
	track := board.TrackWeb
	roles := councilRolesFor(board.Challenge{Track: track})
	// One role is silent: the other two are put to the queen.
	silent := map[string]bool{roles[1]: true}
	model := &councilModel{division: twoWays, silent: silent}
	q, b, _ := councilQueen(t, model, true)
	if err := q.Tick(ctx, time.Now(), 0); err != nil {
		t.Fatal(err)
	}
	if len(model.plans) != 1 {
		t.Fatalf("the work is divided once: %d", len(model.plans))
	}
	for _, want := range []string{roles[0] + ": get in", roles[2] + ": get in"} {
		if !strings.Contains(model.plans[0], want) {
			t.Fatalf("the queen is given the proposal of %s:\n%s", want, model.plans[0])
		}
	}
	if strings.Contains(model.plans[0], roles[1]+": get in") {
		t.Fatalf("the queen is given a proposal that did not come back:\n%s", model.plans[0])
	}
	plan, _, err := b.LatestPlan(ctx, "c1")
	if err != nil || plan == nil || plan.Source != PlanSourceCouncil {
		t.Fatalf("the plan came out of a meeting: %v %+v", err, plan)
	}

	// Every role is silent: the plan is made as it would have been.
	all := &councilModel{division: twoWays, silent: map[string]bool{roles[0]: true, roles[1]: true, roles[2]: true}}
	q2, b2, _ := councilQueen(t, all, true)
	if err := q2.Tick(ctx, time.Now(), 0); err != nil {
		t.Fatal(err)
	}
	if len(all.plans) != 1 {
		t.Fatalf("the work is divided once: %d", len(all.plans))
	}
	if strings.Contains(all.plans[0], "PROPOSALS OF THE MEETING") {
		t.Fatalf("the queen is told of a meeting at which nothing was said:\n%s", all.plans[0])
	}
	plan2, _, err := b2.LatestPlan(ctx, "c1")
	if err != nil || plan2 == nil || plan2.Source != PlanSourceModel {
		t.Fatalf("with no proposal the plan is a model plan like any other: %v %+v", err, plan2)
	}
}

// The question put to a bee for a proposal and the question put to the queen
// for the division are told apart by their first line: a model that knows
// its calls by their opening (the built-in rehearsal model) would otherwise
// answer one with the other's shape.
func TestTheProposalAndThePlanQuestionDoNotOpenAlike(t *testing.T) {
	if strings.Contains(proposalSystemPrompt, planOpening) || strings.Contains(planSystemPrompt, proposalOpening) {
		t.Fatalf("the proposal question opens with its own line and not with the queen's:\n%q", firstLine(proposalSystemPrompt))
	}
	// On a range that takes no flag the proposal question says so and speaks
	// of goals where the other speaks of flags.
	asked := proposalAsked(RoleExploit, true)
	for _, unsaid := range []string{"capture-the-flag", "never write a flag"} {
		if strings.Contains(asked, unsaid) {
			t.Fatalf("on a range that takes no flag the proposal question says nothing of %q: %q", unsaid, firstLine(asked))
		}
	}
	if !strings.Contains(asked, "penetration test") || !strings.Contains(asked, planGoalRule) {
		t.Fatalf("on a range that takes no flag the proposal question speaks of the goals of the target: %q", asked)
	}
	// And on a range that takes flags it is the question it always was.
	plain := proposalAsked(RoleExploit, false)
	if !strings.Contains(plain, proposalOpening) || !strings.Contains(plain, planFlagRule) || strings.Contains(plain, "penetration test") {
		t.Fatalf("on a range that takes flags the proposal question is unchanged: %q", plain)
	}
}

// proposalAsked is the system prompt of the question one role is asked,
// written out as the model reads it.
func proposalAsked(role string, noFlags bool) string {
	return proposalQuestion(role, noFlags)
}
