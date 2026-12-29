package commander

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/llsforset/blacklance/internal/board"
	"github.com/llsforset/blacklance/internal/llm"
)

// councilModel is a model that answers the three kinds of question the commander
// asks, and keeps what it was asked. A proposal is asked for with the words
// of the proposal question; the division with the words of the plan question.
type councilModel struct {
	mu             sync.Mutex
	proposals      []string // the system prompt and the question of each call that asked for a proposal
	pinnedProfiles []string // PinnedProfileID observed on each proposal call
	plans          []string // the system prompt and the question of each call that asked for a division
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
		m.pinnedProfiles = append(m.pinnedProfiles, req.PinnedProfileID)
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
	for _, role := range []string{RoleExploit, RoleNeuroSym, RolePsychRedTeam, RolePivot, SeatThesis, SeatAntithesis} {
		if strings.Contains(system, "Answer as the "+role+" of BLACKLANCE") {
			return role
		}
	}
	return "?"
}

// A challenge is planned once its scout has reported, and the plan sends operators
// that then work for many minutes on the directions it names. Before, that
// plan was made by one question to one model, which never heard another
// point of view.
//
// From here on the commander holds a short meeting before the first plan of a
// challenge: the challenge, what the scout found and the leads are put to
// operators of two or three different roles, each of which proposes how to go on
// in a few sentences; the commander then reads the proposals, names where they
// contradict each other, and divides the work in directions of its own.
func TestTheCommanderHoldsAMeetingBeforeTheFirstPlanOfAChallenge(t *testing.T) {
	ctx := context.Background()
	b := openCommanderBoard(t)
	squadChallenge(t, b)
	sp := &capturingSpawner{}
	q := New(b, nil, sp, CommanderConfig{MaxOperatorsPerChallenge: 3})
	model := &councilModel{division: `{"rationale":"two ways in","roles":[{"role":"exploit","count":1,"goal":"prove the injection in the login form"},{"role":"neuro_sym","count":1,"goal":"read the approval endpoint for a missing check"}]}`}
	q.SetPlanner(NewModelPlanner(model))
	q.SetCouncilPolicy(CouncilFirst, nil)
	if err := q.Tick(ctx, time.Now(), 0); err != nil {
		t.Fatal(err)
	}
	// Operators of different roles were asked what to do, before the division.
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
			t.Fatalf("the commander divides the work without the proposals; %q is missing:\n%s", want, model.plans[0])
		}
	}
	// The plan is the commander's division, and it says it was made after a meeting.
	plan, roles, err := b.LatestPlan(ctx, "c1")
	if err != nil || plan == nil || len(roles) != 2 {
		t.Fatalf("the plan of the meeting is stored: %v %+v", err, roles)
	}
	if plan.Source != PlanSourceCouncil {
		t.Fatalf("the plan says where it comes from: %q", plan.Source)
	}
}

// councilCommander is a commander on a board with one challenge in the squad stage,
// whose plans are made by the given model with the meeting switched on or
// off. It answers the commander and the spawner that keeps its decisions.
func councilCommander(t *testing.T, model *councilModel, council bool) (*Commander, *board.Board, *capturingSpawner) {
	t.Helper()
	b := openCommanderBoard(t)
	squadChallenge(t, b)
	sp := &capturingSpawner{}
	q := New(b, nil, sp, CommanderConfig{MaxOperatorsPerChallenge: 3})
	q.SetPlanner(NewModelPlanner(model))
	mode := CouncilOff
	if council {
		mode = CouncilFirst
	}
	q.SetCouncilPolicy(mode, nil)
	return q, b, sp
}

// twoWays is a division of the work in two directions.
const twoWays = `{"rationale":"two ways in","roles":[{"role":"exploit","count":1,"goal":"prove the injection in the login form"},{"role":"neuro_sym","count":1,"goal":"read the approval endpoint for a missing check"}]}`

// With the switch off no meeting is held, and the plan is made as it always
// was: one question, to the commander alone.
func TestNoMeetingIsHeldWithTheSwitchOff(t *testing.T) {
	ctx := context.Background()
	model := &councilModel{division: twoWays}
	q, b, _ := councilCommander(t, model, false)
	if err := q.Tick(ctx, time.Now(), 0); err != nil {
		t.Fatal(err)
	}
	if len(model.proposals) != 0 || len(model.plans) != 1 {
		t.Fatalf("with the switch off one question is put to the commander alone; %d proposals and %d divisions were asked", len(model.proposals), len(model.plans))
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
	q, _, sp := councilCommander(t, model, true)
	if err := q.Tick(ctx, time.Now(), 0); err != nil {
		t.Fatal(err)
	}
	first := len(model.proposals)
	if first == 0 {
		t.Fatal("the first plan of the challenge is made after a meeting")
	}
	// The operators of the plan ended, and the time after which a new plan is due
	// has passed.
	sp.running = 0
	if err := q.Tick(ctx, time.Now().Add(PlanMinInterval+time.Minute), 0); err != nil {
		t.Fatal(err)
	}
	if len(model.plans) != 2 {
		t.Fatalf("a second plan is made after the first; the commander was asked %d times", len(model.plans))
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
	q, b, sp := councilCommander(t, model, true)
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
// been without a meeting, and nothing is said to the commander of proposals it
// does not have.
func TestAMeetingGoesOnWithTheProposalsThatCameBack(t *testing.T) {
	ctx := context.Background()
	track := board.TrackIntranet
	roles := councilRolesFor(board.Challenge{Track: track})
	// One role is silent: the other two are put to the commander.
	silent := map[string]bool{roles[1]: true}
	model := &councilModel{division: twoWays, silent: silent}
	q, b, _ := councilCommander(t, model, true)
	_ = b.SetClassification(ctx, "c1", track, board.DiffHard)
	if err := q.Tick(ctx, time.Now(), 0); err != nil {
		t.Fatal(err)
	}
	if len(model.plans) != 1 {
		t.Fatalf("the work is divided once: %d", len(model.plans))
	}
	for i, r := range roles {
		if i == 1 {
			if strings.Contains(model.plans[0], r+": get in") {
				t.Fatalf("the commander is given a proposal that did not come back:\n%s", model.plans[0])
			}
			continue
		}
		if !strings.Contains(model.plans[0], r+": get in") {
			t.Fatalf("the commander is given the proposal of %s:\n%s", r, model.plans[0])
		}
	}
	plan, _, err := b.LatestPlan(ctx, "c1")
	if err != nil || plan == nil || plan.Source != PlanSourceCouncil {
		t.Fatalf("the plan came out of a meeting: %v %+v", err, plan)
	}

	// Every role is silent: the plan is made as it would have been.
	silentAll := map[string]bool{}
	for _, r := range roles {
		silentAll[r] = true
	}
	all := &councilModel{division: twoWays, silent: silentAll}
	q2, b2, _ := councilCommander(t, all, true)
	_ = b2.SetClassification(ctx, "c1", track, board.DiffHard)
	if err := q2.Tick(ctx, time.Now(), 0); err != nil {
		t.Fatal(err)
	}
	if len(all.plans) != 1 {
		t.Fatalf("the work is divided once: %d", len(all.plans))
	}
	if strings.Contains(all.plans[0], "PROPOSALS OF THE MEETING") {
		t.Fatalf("the commander is told of a meeting at which nothing was said:\n%s", all.plans[0])
	}
	plan2, _, err := b2.LatestPlan(ctx, "c1")
	if err != nil || plan2 == nil || plan2.Source != PlanSourceModel {
		t.Fatalf("with no proposal the plan is a model plan like any other: %v %+v", err, plan2)
	}
}

// The question put to a operator for a proposal and the question put to the commander
// for the division are told apart by their first line: a model that knows
// its calls by their opening (the built-in rehearsal model) would otherwise
// answer one with the other's shape.
func TestTheProposalAndThePlanQuestionDoNotOpenAlike(t *testing.T) {
	if strings.Contains(proposalSystemPrompt, planOpening) || strings.Contains(planSystemPrompt, proposalOpening) {
		t.Fatalf("the proposal question opens with its own line and not with the commander's:\n%q", board.FirstLine(proposalSystemPrompt))
	}
	// On a range that takes no flag the proposal question says so and speaks
	// of goals where the other speaks of flags.
	asked := proposalAsked(RoleExploit, true)
	for _, unsaid := range []string{"capture-the-flag", "never write a flag"} {
		if strings.Contains(asked, unsaid) {
			t.Fatalf("on a range that takes no flag the proposal question says nothing of %q: %q", unsaid, board.FirstLine(asked))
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

func TestAutoCouncilBypassesSingleModel(t *testing.T) {
	ctx := context.Background()
	b := openCommanderBoard(t)
	squadChallenge(t, b)
	sp := &capturingSpawner{}
	q := New(b, nil, sp, CommanderConfig{MaxOperatorsPerChallenge: 3})
	model := &councilModel{division: `{"rationale":"direct division","roles":[{"role":"exploit","count":1,"goal":"test login endpoint"}]}`}
	q.SetPlanner(NewModelPlanner(model))
	q.SetCouncilPolicy(CouncilAuto, func() []string { return []string{"ds-flash-code"} })

	now := time.Unix(1_700_000_000, 0)
	if err := q.Tick(ctx, now, 0); err != nil {
		t.Fatal(err)
	}
	// Wave 1 runs, then ends with 0 flags (stalled); replan after PlanMinInterval.
	sp.running = 1
	if err := q.Tick(ctx, now.Add(10*time.Second), 0); err != nil {
		t.Fatal(err)
	}
	sp.running = 0
	if err := q.Tick(ctx, now.Add(PlanMinInterval+20*time.Second), 0); err != nil {
		t.Fatal(err)
	}
	if len(model.proposals) != 0 {
		t.Fatalf("single planning model must auto-bypass council, got %d proposal calls", len(model.proposals))
	}
}

func TestAutoCouncilTriggersOnStallAndPinsDistinctProfiles(t *testing.T) {
	ctx := context.Background()
	b := openCommanderBoard(t)
	squadChallenge(t, b)
	sp := &capturingSpawner{}
	q := New(b, nil, sp, CommanderConfig{MaxOperatorsPerChallenge: 3})
	model := &councilModel{division: `{"rationale":"heterogeneous split","roles":[{"role":"exploit","count":1,"goal":"check login handler"},{"role":"neuro_sym","count":1,"goal":"audit token verification"}]}`}
	q.SetPlanner(NewModelPlanner(model))
	q.SetCouncilPolicy(CouncilAuto, func() []string { return []string{"profile-deepseek", "profile-qwen"} })

	now := time.Unix(1_700_000_000, 0)
	// Plan 1: fresh challenge -> straight through with 0 council overhead.
	if err := q.Tick(ctx, now, 0); err != nil {
		t.Fatal(err)
	}
	if len(model.proposals) != 0 {
		t.Fatalf("Plan 1 in CouncilAuto must bypass meeting, got %d proposals", len(model.proposals))
	}
	plan1, _, _ := b.LatestPlan(ctx, "c1")
	if plan1 == nil || plan1.Source != PlanSourceModel {
		t.Fatalf("Plan 1 want source=%s, got %+v", PlanSourceModel, plan1)
	}

	// Wave 1 runs, then ends with 0 captured flags -> Plan 2 convenes heterogeneous council once!
	sp.running = 1
	if err := q.Tick(ctx, now.Add(10*time.Second), 0); err != nil {
		t.Fatal(err)
	}
	sp.running = 0
	t2 := now.Add(PlanMinInterval + 20*time.Second)
	if err := q.Tick(ctx, t2, 0); err != nil {
		t.Fatal(err)
	}
	if len(model.proposals) != 2 {
		t.Fatalf("web track stalled Plan 2 should ask 2 distinct roles, got %d", len(model.proposals))
	}
	pinnedSet := map[string]bool{}
	for _, pid := range model.pinnedProfiles {
		pinnedSet[pid] = true
	}
	if !pinnedSet["profile-deepseek"] || !pinnedSet["profile-qwen"] {
		t.Fatalf("expected each proposal seat pinned to a distinct profile, got %v", model.pinnedProfiles)
	}
	plan2, _, _ := b.LatestPlan(ctx, "c1")
	if plan2 == nil || plan2.Source != PlanSourceCouncil {
		t.Fatalf("stalled Plan 2 want source=%s, got %+v", PlanSourceCouncil, plan2)
	}

	// Wave 2 runs and ends -> Plan 3 must NOT hold a second council meeting.
	sp.running = 1
	if err := q.Tick(ctx, t2.Add(10*time.Second), 0); err != nil {
		t.Fatal(err)
	}
	sp.running = 0
	t3 := t2.Add(PlanMinInterval + 20*time.Second)
	if err := q.Tick(ctx, t3, 0); err != nil {
		t.Fatal(err)
	}
	if len(model.proposals) != 2 {
		t.Fatalf("council must convene at most once per challenge, total proposals=%d", len(model.proposals))
	}
}

func TestSingleModelDialecticTriggersOnDeepStallAndCrossBranchPuzzleSynthesis(t *testing.T) {
	ctx := context.Background()
	b := openCommanderBoard(t)
	squadChallenge(t, b)

	// Seed two cross-branch facts discovered by distinct operators.
	artID, err := b.AddArtifact(ctx, board.Artifact{ID: "art_cb1", ChallengeID: "c1", Kind: "command_output", FilePath: "/tmp/cb", SHA256: "11", SizeBytes: 4})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = b.AddFact(ctx, board.Fact{
		ChallengeID: "c1", Kind: "cred", Title: "Leaked internal JWT signing secret",
		Summary: "JWT_SECRET found in .env backup", EvidenceArtifactID: artID, CreatorOperator: "c1_exploit_lane1_1",
	})
	_, _ = b.AddFact(ctx, board.Fact{
		ChallengeID: "c1", Kind: "endpoint", Title: "Protected /api/admin/export endpoint",
		Summary: "requires Bearer JWT with role=staff", EvidenceArtifactID: artID, CreatorOperator: "c1_neuro_sym_lane2_2",
	})

	sp := &capturingSpawner{}
	q := New(b, nil, sp, CommanderConfig{MaxOperatorsPerChallenge: 3})
	model := &councilModel{division: `{"rationale":"dialectic synthesis","roles":[{"role":"exploit","count":1,"goal":"sign staff JWT and call /api/admin/export"},{"role":"neuro_sym","count":1,"goal":"audit export handler parameters"}]}`}
	q.SetPlanner(NewModelPlanner(model))
	q.SetCouncilPolicy(CouncilAuto, func() []string { return []string{"ds-flash-code"} })

	now := time.Unix(1_700_000_000, 0)
	// Plan 1 (stalled=0): single-model CouncilAuto bypasses council.
	if err := q.Tick(ctx, now, 0); err != nil {
		t.Fatal(err)
	}
	// Verify cross-branch puzzle synthesis appeared in the planner prompt!
	if len(model.plans) != 1 || !strings.Contains(model.plans[0], "CROSS-BRANCH PUZZLE CANDIDATES") {
		t.Fatalf("expected CROSS-BRANCH PUZZLE CANDIDATES in planner prompt:\n%s", model.plans[0])
	}

	// Wave 1 ends without flags (stalled=1) -> Plan 2 still bypasses single-model council.
	sp.running = 1
	_ = q.Tick(ctx, now.Add(10*time.Second), 0)
	sp.running = 0
	t2 := now.Add(PlanMinInterval + 20*time.Second)
	if err := q.Tick(ctx, t2, 0); err != nil {
		t.Fatal(err)
	}
	if len(model.proposals) != 0 {
		t.Fatalf("ordinary Plan 2 (stalled=1) on single model must bypass council, got %d", len(model.proposals))
	}

	// Wave 2 ALSO ends without flags (stalled=2) -> Plan 3 convenes 2-seat Dialectical Debate!
	sp.running = 1
	_ = q.Tick(ctx, t2.Add(10*time.Second), 0)
	sp.running = 0
	t3 := t2.Add(PlanMinInterval + 20*time.Second)
	if err := q.Tick(ctx, t3, 0); err != nil {
		t.Fatal(err)
	}
	if len(model.proposals) != 2 {
		t.Fatalf("deep stall (stalled=2) on single model must convene 2-seat dialectic council, got %d", len(model.proposals))
	}
	seats := map[string]bool{}
	for _, p := range model.proposals {
		seats[roleOfQuestion(p)] = true
	}
	if !seats[SeatThesis] || !seats[SeatAntithesis] {
		t.Fatalf("expected thesis_deepener and antithesis_challenger seats, got %v", seats)
	}
	plan3, _, _ := b.LatestPlan(ctx, "c1")
	if plan3 == nil || plan3.Source != PlanSourceCouncil {
		t.Fatalf("expected Plan 3 source=%s, got %+v", PlanSourceCouncil, plan3)
	}
}
