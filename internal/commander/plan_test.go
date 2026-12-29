package commander

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/llsforset/blacklance/internal/board"
	"github.com/llsforset/blacklance/internal/llm"
)

// planModel answers every request with one text and counts the calls.
type planModel struct {
	text  string
	calls atomic.Int32
	err   error
}

func (m *planModel) Complete(_ context.Context, _ llm.CompletionRequest) (*llm.CompletionResponse, error) {
	m.calls.Add(1)
	if m.err != nil {
		return nil, m.err
	}
	return &llm.CompletionResponse{Content: m.text, FinishReason: "stop"}, nil
}

func planFixture() PlanRequest {
	sig := func(id string, kind board.SignalKind, w float64) board.RankedSignal {
		return board.RankedSignal{Signal: board.Signal{ID: id, ChallengeID: "c1", Kind: kind, Title: "lead " + id, PayloadJSON: `{"a":1}`, CreatorOperator: "op_a"}, EffectiveWeight: w}
	}
	return PlanRequest{
		Challenge: board.Challenge{ID: "c1", Title: "Console", Track: board.TrackWeb, Difficulty: board.DiffHard, TargetEndpoints: []string{"http://10.0.0.1/"}},
		Action:    ActionSquad, Tier: "code", MaxOperators: 3,
		Signals:   []board.RankedSignal{sig("sig_1", board.SigVulnLead, 4), sig("sig_2", board.SigCredential, 3), sig("sig_3", board.SigBinarySample, 2)},
		Operators: []board.OperatorRun{{Role: "exploit", Outcome: "completed", Turns: 20, Mission: "take the login"}},
	}
}

func planLines(t *testing.T, p *PlanWithRoles) (roles []string, counts []int, signals []string) {
	t.Helper()
	for _, r := range p.Roles {
		roles = append(roles, r.Role)
		counts = append(counts, r.Count)
		signals = append(signals, r.Signal)
	}
	return
}

// A model answer is kept as far as it holds, and brought inside the rules
// where it does not.
func TestModelPlanIsCheckedLineByLine(t *testing.T) {
	req := planFixture()
	answer := `{"rationale":"The login is the way in; a credential is lying around.",
		"roles":[
			{"role":"Exploit","count":1,"focus":"sql injection in the login","goal":"prove the injection","signal_id":"sig_1"},
			{"role":"wizard","count":2,"goal":"cast a spell","signal_id":"sig_2"},
			{"role":"pivot","count":0,"goal":"use the credential","signal_id":"sig_2"},
			{"role":"neuro_sym","count":9,"goal":"the binary","signal_id":"sig_made_up"},
			{"role":"psych_redteam","count":1,"goal":"fifth","signal_id":"sig_3"}
		]}`
	// Models wrap the answer; the object is found anyway.
	p, err := NewModelPlanner(&planModel{text: "Here is my plan:\n```json\n" + answer + "\n```"}).Plan(context.Background(), req)
	if err != nil {
		t.Fatalf("plan: %v", err)
	}
	roles, counts, signals := planLines(t, p)
	if p.Plan.Source != PlanSourceModel || strings.Join(roles, ",") != "exploit,pivot,neuro_sym" {
		t.Fatalf("a line of an unknown role is dropped and the rest kept: source=%s roles=%v", p.Plan.Source, roles)
	}
	if strings.Join(ints(counts), ",") != "1,1,1" || strings.Join(signals, ",") != "sig_1,sig_2," {
		t.Fatalf("a count is at least 1, the limit is 3, and a signal that is not open is dropped from the line: counts=%v signals=%q", counts, signals)
	}
	if !strings.Contains(p.Plan.Rationale, "credential is lying around") || len(p.Plan.Division) != 3 {
		t.Fatalf("the plan keeps the model's rationale and a line per role: %+v", p.Plan)
	}
}

func ints(v []int) []string {
	out := make([]string, len(v))
	for i, n := range v {
		out[i] = strconv.Itoa(n)
	}
	return out
}

// Nothing usable in the answer is no plan, and the commander falls back on its
// rules; so it does for a failed call.
func TestModelPlanRefusesWhatCannotBeUsed(t *testing.T) {
	for name, m := range map[string]*planModel{
		"no object":       {text: "I would send two operators."},
		"not json":        {text: `{"roles":[{"role":"exploit","count":1}]`},
		"unknown roles":   {text: `{"roles":[{"role":"wizard","count":1}]}`},
		"no roles":        {text: `{"rationale":"nothing"}`},
		"gateway failure": {err: errors.New("503 upstream")},
	} {
		if _, err := NewModelPlanner(m).Plan(context.Background(), planFixture()); err == nil || !strings.Contains(err.Error(), "no usable plan") {
			t.Errorf("%s: the answer must be refused, got %v", name, err)
		}
	}
	if _, err := NewModelPlanner(nil).Plan(context.Background(), planFixture()); err == nil {
		t.Error("a planner without a model must say so")
	}
}

// The rule plan sends one operator at each of the strongest leads, with the role
// its kind calls for, and says why no model plan was made.
func TestRulePlanTakesTheLeadsInOrder(t *testing.T) {
	req := planFixture()
	p := RulePlan(req, "model call failed: 503 upstream")
	roles, _, signals := planLines(t, p)
	if p.Plan.Source != PlanSourceRule || strings.Join(roles, ",") != "exploit,pivot,neuro_sym" || strings.Join(signals, ",") != "sig_1,sig_2,sig_3" {
		t.Fatalf("rule plan: source=%s roles=%v signals=%q", p.Plan.Source, roles, signals)
	}
	if !strings.Contains(p.Plan.Rationale, "503 upstream") {
		t.Fatalf("the plan must say why it was made by rule: %q", p.Plan.Rationale)
	}
	// No lead open: one operator of the role the track calls for, sent at the board.
	none := RulePlan(PlanRequest{Challenge: board.Challenge{ID: "c1", Track: board.TrackBinary}, MaxOperators: 3}, "no answer")
	if len(none.Roles) != 1 || none.Roles[0].Role != RoleNeuroSym || none.Roles[0].Signal != "" || none.Roles[0].Count != 1 {
		t.Fatalf("with no lead one operator of the track's role is sent: %+v", none.Roles)
	}
	// At most as many operators as the stage allows: three leads, two operators allowed.
	two := RulePlan(func() PlanRequest { r := planFixture(); r.MaxOperators = 2; return r }(), "x")
	if len(two.Roles) != 2 || two.Roles[1].Signal != "sig_2" {
		t.Fatalf("a plan names no more operators than the stage allows: %+v", two.Roles)
	}
}

// capturingSpawner keeps every decision the commander hands over.
type capturingSpawner struct {
	ladderSpawner
	decisions []StageDecision
}

func (s *capturingSpawner) SpawnForStage(_ context.Context, _ board.Challenge, dec StageDecision) error {
	s.decisions = append(s.decisions, dec)
	return nil
}

func squadChallenge(t *testing.T, b *board.Board) {
	t.Helper()
	ctx := context.Background()
	// Classified and past the scout window: the ladder goes straight to the squad.
	if err := b.UpsertChallenge(ctx, board.Challenge{ID: "c1", Title: "Console", Track: board.TrackWeb, Difficulty: board.DiffHard, BasePoints: 300, Status: board.StatusSquad}); err != nil {
		t.Fatal(err)
	}
	_ = b.AddActiveElapsed(ctx, "c1", int64(inTheSquad.Seconds()))
	if _, err := b.EmitSignal(ctx, board.Signal{ChallengeID: "c1", Kind: board.SigVulnLead, Title: "sqli in /login", PriorityBase: 4, CreatorOperator: "scout"}); err != nil {
		t.Fatal(err)
	}
}

// The commander asks for a plan when a challenge enters a squad stage, hands it to
// the spawner with the decision, stores it and tells the room. Scout and blitz
// carry no plan and make no call.
func TestCommanderPlansASquadStageOnce(t *testing.T) {
	ctx := context.Background()
	b := openCommanderBoard(t)
	if err := b.UpsertChallenge(ctx, board.Challenge{ID: "c1", Title: "web", BasePoints: 100}); err != nil {
		t.Fatal(err)
	}
	sp := &capturingSpawner{}
	q := New(b, nil, sp, CommanderConfig{MaxOperatorsPerChallenge: 3})
	model := &planModel{text: `{"rationale":"the login is the way in","roles":[{"role":"exploit","count":1,"goal":"prove the injection"}]}`}
	q.SetPlanner(NewModelPlanner(model))

	// A fresh challenge goes to the scout: one tick, no planning call.
	if err := q.Tick(ctx, time.Now(), 0); err != nil {
		t.Fatal(err)
	}
	if model.calls.Load() != 0 || len(sp.decisions) != 1 || sp.decisions[0].Plan != nil {
		t.Fatalf("a scout is sent without a plan: calls=%d decisions=%+v", model.calls.Load(), sp.decisions)
	}
	// The scout classifies the challenge; past its window the ladder squads it.
	_ = b.SetClassification(ctx, "c1", board.TrackWeb, board.DiffHard)
	_ = b.AddActiveElapsed(ctx, "c1", int64(inTheSquad.Seconds()))
	if err := q.Tick(ctx, time.Now(), 0); err != nil {
		t.Fatal(err)
	}
	last := sp.decisions[len(sp.decisions)-1]
	if last.Action != ActionSquad || last.Plan == nil || len(last.Plan.Roles) != 1 || model.calls.Load() != 1 {
		t.Fatalf("entering the squad stage makes one plan: calls=%d decision=%+v", model.calls.Load(), last)
	}
	p, roles, err := b.LatestPlan(ctx, "c1")
	if err != nil || p == nil || p.Source != PlanSourceModel || len(roles) != 1 || roles[0].Goal != "prove the injection" {
		t.Fatalf("the plan must be stored with its lines: %+v %+v err=%v", p, roles, err)
	}
	room, _ := b.MessagesOf(ctx, "c1", 0)
	if len(room) != 1 || room[0].Kind != board.MsgPlan || room[0].AuthorOperator != "commander" || !strings.Contains(room[0].Body, "exploit x1") {
		t.Fatalf("the plan must be told to the room of the challenge: %+v", room)
	}
	// While operators work on the plan, the next ticks neither call the model nor
	// rewrite it.
	sp.running = 2
	for i := 0; i < 5; i++ {
		_ = q.Tick(ctx, time.Now().Add(time.Duration(i)*time.Second), 0)
	}
	if model.calls.Load() != 1 {
		t.Fatalf("a plan is not rewritten under working operators: calls=%d", model.calls.Load())
	}
	// Every tick of the stage carries the plan in force, not only the first.
	withPlan := 0
	for _, d := range sp.decisions {
		if d.Action == ActionSquad && d.Plan != nil {
			withPlan++
		}
	}
	if withPlan != 1 {
		t.Fatalf("only the tick that made the plan carries it: %d of %d decisions", withPlan, len(sp.decisions))
	}
}

// A thinking model's reasoning counts toward max_tokens, so a plan can be
// cut off while the model is still thinking: the answer holds no JSON at all.
// The reason then says the answer was cut off, and not that it is not a plan,
// which sent the operator looking for a fault in the model's plan. In the
// first real run this is what the plan of the only challenge said: "the
// answer is not a plan: unexpected end of JSON input".
func TestACutOffPlanIsSaidToBeCutOff(t *testing.T) {
	req := planFixture()
	model := &cutOffPlanModel{}
	_, err := NewModelPlanner(model).Plan(context.Background(), req)
	var no *ErrNoPlan
	if !errors.As(err, &no) || !strings.Contains(no.Reason, "cut off") {
		t.Fatalf("a plan cut off by max_tokens is said to be cut off: %v", err)
	}
	if strings.Contains(err.Error(), "is not a plan") {
		t.Fatalf("a cut-off answer is not reported as a bad plan: %v", err)
	}
}

// cutOffPlanModel answers like a gateway whose max_tokens ran out during the
// model's reasoning: the finish reason is "length" and there is no JSON.
type cutOffPlanModel struct{ planModel }

func (m *cutOffPlanModel) Complete(_ context.Context, _ llm.CompletionRequest) (*llm.CompletionResponse, error) {
	m.calls.Add(1)
	return &llm.CompletionResponse{Content: "", Reasoning: "The login is the way in, so an exploit operator should", FinishReason: "length"}, nil
}

// The commander's plan asks for at most 8192 output tokens unless the
// configuration names another number. A thinking model's reasoning counts
// toward them, so a number too small cuts every plan off: at the 900 that
// was asked before, the reasoning of the first real model was cut off every
// time. The numbers here are written out and do not read the constant, so
// that a change of the default is seen.
func TestThePlanAsksForTheConfiguredAnswerLength(t *testing.T) {
	var asked int
	recording := &recordingPlanModel{text: `{"rationale":"one way in","roles":[{"role":"exploit","count":1,"focus":"the login form","goal":"prove the injection"}]}`, asked: &asked}
	for _, tc := range []struct {
		set, want int
	}{{-1, 8192}, {0, 8192}, {16384, 16384}} {
		p := NewModelPlanner(recording)
		p.SetMaxTokens(tc.set)
		if _, err := p.Plan(context.Background(), planFixture()); err != nil {
			t.Fatalf("plan with max tokens %d: %v", tc.set, err)
		}
		if asked != tc.want {
			t.Fatalf("a plan is asked with %d output tokens, got %d", tc.want, asked)
		}
	}
}

// recordingPlanModel answers with one text and notes the answer length each
// request asks for.
type recordingPlanModel struct {
	text  string
	asked *int
}

func (m *recordingPlanModel) Complete(_ context.Context, req llm.CompletionRequest) (*llm.CompletionResponse, error) {
	*m.asked = req.MaxTokens
	return &llm.CompletionResponse{Content: m.text, FinishReason: "stop"}, nil
}

// Without a model plan the commander divides the work by rule, and the plan says
// why. The ladder is never held up by the planner.
func TestCommanderFallsBackOnTheRules(t *testing.T) {
	ctx := context.Background()
	b := openCommanderBoard(t)
	squadChallenge(t, b)
	sp := &capturingSpawner{}
	q := New(b, nil, sp, CommanderConfig{MaxOperatorsPerChallenge: 3})
	q.SetPlanner(NewModelPlanner(&planModel{err: errors.New("503 upstream")}))
	if err := q.Tick(ctx, time.Now(), 0); err != nil {
		t.Fatal(err)
	}
	p, roles, err := b.LatestPlan(ctx, "c1")
	if err != nil || p == nil || p.Source != PlanSourceRule || len(roles) != 1 || roles[0].Role != RoleExploit || len(sp.decisions) == 0 {
		t.Fatalf("a failed call falls back on the rules: %+v %+v err=%v", p, roles, err)
	}
	if !strings.Contains(p.Rationale, "503 upstream") {
		t.Fatalf("the plan must say why it was made by rule: %q", p.Rationale)
	}
}

// With autonomy on, the commander names a direction and the question each operator
// must answer, and not a lead: the model is not asked for signal_id, and a
// line that names none is a full line. The rule plan sends as many operators as
// the stage allows, each towards what a strongest lead is about, and holds
// no lead for any of them.
func TestWithAutonomyThePlanNamesDirectionsAndNoLeads(t *testing.T) {
	req := planFixture()
	model := &planModel{text: `{"rationale":"two ways in","roles":[{"role":"exploit","count":1,"focus":"the login form","goal":"prove the injection"},{"role":"pivot","count":1,"focus":"the credential","goal":"reach the internal host"}]}`}
	planner := NewModelPlanner(model)
	planner.SetAutonomy(true)
	p, err := planner.Plan(context.Background(), req)
	if err != nil {
		t.Fatalf("plan: %v", err)
	}
	if len(p.Roles) != 2 || p.Roles[0].Signal != "" || p.Roles[1].Signal != "" {
		t.Fatalf("a line names no lead: %+v", p.Roles)
	}
	// The question asks for the leads to be left to the operators, and no longer
	// offers the old wording under which every line named one.
	prompt := planner.lastPrompt()
	if !strings.Contains(prompt, "leaves the choice of lead to the operator") || !strings.Contains(prompt, `"signal_id":"leave empty`) || strings.Contains(prompt, `"signal_id":"sig_... or empty"`) {
		t.Fatalf("the model is asked for directions and not for leads: %q", prompt)
	}
	// Off: the question is the one there was.
	plain := NewModelPlanner(model)
	if _, err := plain.Plan(context.Background(), req); err != nil || strings.Contains(plain.lastPrompt(), "leaves the choice of lead to the operator") {
		t.Fatalf("with autonomy off the question is unchanged: %v", err)
	}
	// A line may still name a lead when the commander is sure of it.
	named := &planModel{text: `{"rationale":"this lead is the way","roles":[{"role":"exploit","count":1,"focus":"the login form","goal":"prove the injection","signal_id":"sig_1"}]}`}
	planner2 := NewModelPlanner(named)
	planner2.SetAutonomy(true)
	p2, err := planner2.Plan(context.Background(), req)
	if err != nil || len(p2.Roles) != 1 || p2.Roles[0].Signal != "sig_1" {
		t.Fatalf("a line that names an open lead keeps it: %v %+v", err, p2)
	}
}

// The rule plan with autonomy on names no lead either.
func TestWithAutonomyTheRulePlanNamesNoLead(t *testing.T) {
	rp := RulePlanWith(planFixture(), "no answer", true)
	if len(rp.Roles) != 3 {
		t.Fatalf("as many operators as leads and the limit allow: %+v", rp.Roles)
	}
	for i, r := range rp.Roles {
		if r.Signal != "" || r.Goal == "" || r.Count != 1 {
			t.Fatalf("line %d names a role and a direction, and no lead: %+v", i, r)
		}
	}
	if !strings.Contains(rp.Roles[0].Focus, "lead sig_1") || !strings.Contains(rp.Roles[0].Goal, "Answer the lead") {
		t.Fatalf("the direction is taken from the lead it would have been sent at: %+v", rp.Roles[0])
	}
	// Off: the leads are taken in order, as before.
	off := RulePlanWith(planFixture(), "no answer", false)
	if off.Roles[0].Signal != "sig_1" || off.Roles[1].Signal != "sig_2" {
		t.Fatalf("with autonomy off the rule plan names the leads: %+v", off.Roles)
	}
}

// The commander plans by its autonomy setting: a rule plan made with it on names
// no lead, whichever way the planner was given.
func TestTheCommanderPlansByItsAutonomySetting(t *testing.T) {
	for _, on := range []bool{true, false} {
		ctx := context.Background()
		b := openCommanderBoard(t)
		squadChallenge(t, b)
		sp := &capturingSpawner{}
		q := New(b, nil, sp, CommanderConfig{MaxOperatorsPerChallenge: 3})
		// The setting is given before the planner, to see that it survives.
		q.SetAutonomy(on)
		q.SetPlanner(NewModelPlanner(&planModel{err: errors.New("503 upstream")}))
		if err := q.Tick(ctx, time.Now(), 0); err != nil {
			t.Fatal(err)
		}
		_, roles, err := b.LatestPlan(ctx, "c1")
		if err != nil || len(roles) != 1 {
			t.Fatalf("autonomy on=%v: one line: %v %+v", on, err, roles)
		}
		want := "sig_"
		if on {
			want = ""
		}
		if (roles[0].Signal == "") != (want == "") {
			t.Fatalf("autonomy on=%v: the line names %q", on, roles[0].Signal)
		}
		room, _ := b.MessagesOf(ctx, "c1", 0)
		told := ""
		for _, m := range room {
			told += m.Body
		}
		if strings.Contains(told, "at signal ") != !on {
			t.Fatalf("autonomy on=%v: the room is told %q", on, told)
		}
	}
}

// Several operators may work one lead, each with a different approach: with
// autonomy on a plan may name the same lead on more than one line, and each
// line keeps it. The approaches are told apart by the lines' focus.
func TestWithAutonomySeveralOperatorsMayWorkOneLead(t *testing.T) {
	req := planFixture()
	m := &planModel{text: `{"rationale":"two ways at the login","roles":[
		{"role":"exploit","count":1,"focus":"union injection","goal":"read the users table","signal_id":"sig_1"},
		{"role":"exploit","count":1,"focus":"blind injection with sleep","goal":"read a value without output","signal_id":"sig_1"},
		{"role":"pivot","count":1,"focus":"the credential","goal":"reach the internal host","signal_id":"sig_2"}]}`}
	on := NewModelPlanner(m)
	on.SetAutonomy(true)
	p, err := on.Plan(context.Background(), req)
	if err != nil {
		t.Fatalf("plan: %v", err)
	}
	if len(p.Roles) != 3 || p.Roles[0].Signal != "sig_1" || p.Roles[1].Signal != "sig_1" || p.Roles[2].Signal != "sig_2" {
		t.Fatalf("with autonomy on two lines may name one lead: %+v", p.Roles)
	}
	if p.Roles[0].Focus == p.Roles[1].Focus {
		t.Fatalf("two operators on one lead take different approaches: %+v", p.Roles[:2])
	}
	// Off: a lead is named by one line only, as before.
	off := NewModelPlanner(m)
	p2, err := off.Plan(context.Background(), req)
	if err != nil || len(p2.Roles) != 3 || p2.Roles[1].Signal != "" {
		t.Fatalf("with autonomy off the second line on a lead loses it: %v %+v", err, p2)
	}
	// Two lines with the same approach on one lead are not two operators: the
	// second takes another lead.
	same := NewModelPlanner(&planModel{text: `{"rationale":"x","roles":[
		{"role":"exploit","count":1,"focus":"union injection","goal":"a","signal_id":"sig_1"},
		{"role":"exploit","count":1,"focus":"union injection","goal":"b","signal_id":"sig_1"}]}`})
	same.SetAutonomy(true)
	p3, err := same.Plan(context.Background(), req)
	if err != nil || len(p3.Roles) != 2 || p3.Roles[1].Signal != "" {
		t.Fatalf("the same approach is not sent twice at one lead: %v %+v", err, p3)
	}
}

// A operator may ask the commander for another operator. The commander reads the requests it
// has not answered before it plans, the rule plan sends a operator of the asked
// role for each of them while operators may be had, and the commander answers each in
// the room.
func TestTheCommanderAnswersAOperatorRequestForAnotherOperator(t *testing.T) {
	ctx := context.Background()
	b := openCommanderBoard(t)
	squadChallenge(t, b)
	sp := &capturingSpawner{}
	q := New(b, nil, sp, CommanderConfig{MaxOperatorsPerChallenge: 3})
	q.SetPlanner(NewModelPlanner(&planModel{err: errors.New("503 upstream")}))
	q.SetRequestOperators(true)
	asked, _, err := b.PostMessage(ctx, board.ChatMessage{Channel: "c1", AuthorOperator: "op_a", AuthorRole: "exploit", Kind: board.MsgHelp,
		Body: board.OperatorRequestPrefix + " (pivot): a credential was found and I cannot use it"})
	if err != nil {
		t.Fatal(err)
	}
	if err := q.Tick(ctx, time.Now(), 0); err != nil {
		t.Fatal(err)
	}
	// The rule plan held one line for the one open lead; the request adds
	// a pivot operator.
	_, roles, err := b.LatestPlan(ctx, "c1")
	if err != nil || len(roles) != 2 || roles[1].Role != RolePivot {
		t.Fatalf("a operator of the asked role is added to the plan: %v %+v", err, roles)
	}
	// The commander answered in the room, as a reply to the request.
	room, _ := b.MessagesOf(ctx, "c1", 0)
	var answered bool
	for _, m := range room {
		if m.Kind == board.MsgReply && m.ReplyTo == asked.ID && m.AuthorOperator == "commander" && strings.Contains(m.Body, "pivot") {
			answered = true
		}
	}
	if !answered {
		t.Fatalf("the commander answers the request in the room: %+v", room)
	}
	// The answered request is not put to the commander again.
	if open, _ := b.OpenOperatorRequests(ctx, "c1"); len(open) != 0 {
		t.Fatalf("an answered request is not one the commander owes an answer to: %+v", open)
	}
	// The answer counts as an answer on the board too: the request is no
	// longer one nobody replied to, neither for the page nor for the commander's
	// own reading of the help requests the room left open.
	if open, _ := b.HelpRequests(ctx, board.HelpOpen); len(open) != 0 {
		t.Fatalf("a request the commander answered is not an open help request any more: %+v", open)
	}
	if left, _ := b.UnansweredHelp(ctx, "c1"); len(left) != 0 {
		t.Fatalf("a request the commander answered is not put to the commander as help nobody answered: %+v", left)
	}
	if len(sp.decisions) == 0 || sp.decisions[len(sp.decisions)-1].Plan == nil || len(sp.decisions[len(sp.decisions)-1].Plan.Roles) != 2 {
		t.Fatalf("the operators of the plan, the asked one included, are sent: %+v", sp.decisions)
	}
	if asked := sp.decisions[len(sp.decisions)-1].Plan.Roles[1]; asked.Role != RolePivot || asked.Signal != "" {
		t.Fatalf("the plan handed to the spawner carries the asked operator: %+v", asked)
	}
}

// With the request switch off the commander neither reads the requests nor
// answers them.
func TestWithTheRequestSwitchOffTheCommanderIgnoresOperatorRequests(t *testing.T) {
	ctx := context.Background()
	b := openCommanderBoard(t)
	squadChallenge(t, b)
	sp := &capturingSpawner{}
	q := New(b, nil, sp, CommanderConfig{MaxOperatorsPerChallenge: 3})
	q.SetPlanner(NewModelPlanner(&planModel{err: errors.New("503 upstream")}))
	if _, _, err := b.PostMessage(ctx, board.ChatMessage{Channel: "c1", AuthorOperator: "op_a", AuthorRole: "exploit", Kind: board.MsgHelp,
		Body: board.OperatorRequestPrefix + " (pivot): a credential was found"}); err != nil {
		t.Fatal(err)
	}
	if err := q.Tick(ctx, time.Now(), 0); err != nil {
		t.Fatal(err)
	}
	_, roles, _ := b.LatestPlan(ctx, "c1")
	if len(roles) != 1 {
		t.Fatalf("the plan is what the rule makes of the board: %+v", roles)
	}
	room, _ := b.MessagesOf(ctx, "c1", 0)
	for _, m := range room {
		if m.Kind == board.MsgReply {
			t.Fatalf("with the switch off the commander answers no request: %+v", room)
		}
	}
}

// A model plan is told of the requests, and what it answers for them stands:
// the commander answers each request with whether a operator of that role was sent.
func TestAModelPlanIsToldOfOperatorRequestsAndAnswersThem(t *testing.T) {
	ctx := context.Background()
	b := openCommanderBoard(t)
	squadChallenge(t, b)
	sp := &capturingSpawner{}
	q := New(b, nil, sp, CommanderConfig{MaxOperatorsPerChallenge: 3})
	model := &planModel{text: `{"rationale":"the credential is the way in","roles":[{"role":"exploit","count":1,"goal":"prove the injection"},{"role":"pivot","count":1,"focus":"the credential","goal":"reach the internal host"}]}`}
	q.SetPlanner(NewModelPlanner(model))
	q.SetRequestOperators(true)
	asked, _, err := b.PostMessage(ctx, board.ChatMessage{Channel: "c1", AuthorOperator: "op_a", AuthorRole: "exploit", Kind: board.MsgHelp,
		Body: board.OperatorRequestPrefix + " (pivot): a credential was found and I cannot use it"})
	if err != nil {
		t.Fatal(err)
	}
	if err := q.Tick(ctx, time.Now(), 0); err != nil {
		t.Fatal(err)
	}
	prompt := ""
	if p, ok := q.planner.(*ModelPlanner); ok {
		prompt = p.lastPrompt()
	}
	if !strings.Contains(prompt, "REQUESTS FOR AN OPERATOR") || !strings.Contains(prompt, "op_a asks for pivot: a credential was found") {
		t.Fatalf("the question tells the model of the request: %q", prompt)
	}
	room, _ := b.MessagesOf(ctx, "c1", 0)
	for _, m := range room {
		if m.Kind == board.MsgReply && m.ReplyTo == asked.ID {
			if !strings.Contains(m.Body, "a pivot operator is sent with this plan") {
				t.Fatalf("the commander says that a operator of the asked role is on its way: %q", m.Body)
			}
			return
		}
	}
	t.Fatalf("the commander answers the request: %+v", room)
}

// A request the plan has no room for is answered too, with a no.
func TestARequestThePlanHasNoRoomForIsAnsweredWithANo(t *testing.T) {
	ctx := context.Background()
	b := openCommanderBoard(t)
	squadChallenge(t, b)
	sp := &capturingSpawner{}
	// One operator may run on the challenge at once, and the rule plan uses it.
	q := New(b, nil, sp, CommanderConfig{MaxOperatorsPerChallenge: 1})
	q.SetPlanner(NewModelPlanner(&planModel{err: errors.New("503 upstream")}))
	q.SetRequestOperators(true)
	asked, _, err := b.PostMessage(ctx, board.ChatMessage{Channel: "c1", AuthorOperator: "op_a", AuthorRole: "exploit", Kind: board.MsgHelp,
		Body: board.OperatorRequestPrefix + " (pivot): a credential was found"})
	if err != nil {
		t.Fatal(err)
	}
	if err := q.Tick(ctx, time.Now(), 0); err != nil {
		t.Fatal(err)
	}
	room, _ := b.MessagesOf(ctx, "c1", 0)
	for _, m := range room {
		if m.Kind == board.MsgReply && m.ReplyTo == asked.ID {
			if !strings.Contains(m.Body, "no pivot operator is sent with this plan") {
				t.Fatalf("the commander says that no operator of the role can be sent now: %q", m.Body)
			}
			return
		}
	}
	t.Fatalf("the commander answers the request even when it sends nobody: %+v", room)
}

// The commander may send a operator to check what another operator concluded. A
// conclusion no other operator checked is put to the commander with the plan, and a
// plan made by rule sends a operator to check the oldest one when the challenge
// has room for it.
func TestTheCommanderSendsAOperatorToCheckAnUncheckedConclusion(t *testing.T) {
	ctx := context.Background()
	b := openCommanderBoard(t)
	squadChallenge(t, b)
	sp := &capturingSpawner{}
	q := New(b, nil, sp, CommanderConfig{MaxOperatorsPerChallenge: 3})
	q.SetPlanner(NewModelPlanner(&planModel{err: errors.New("503 upstream")}))
	q.SetVerification(true)
	art, err := b.AddArtifact(ctx, board.Artifact{ChallengeID: "c1", Kind: "command_output", FilePath: t.TempDir() + "/a.log", SHA256: "00", SizeBytes: 1})
	if err != nil {
		t.Fatal(err)
	}
	claim, err := b.AddFact(ctx, board.Fact{ChallengeID: "c1", Kind: "vuln", Title: "the login form can be injected", Summary: "a quote breaks it", EvidenceArtifactID: art, CreatorOperator: "op_a"})
	if err != nil {
		t.Fatal(err)
	}
	if err := q.Tick(ctx, time.Now(), 0); err != nil {
		t.Fatal(err)
	}
	_, roles, err := b.LatestPlan(ctx, "c1")
	if err != nil || len(roles) != 2 {
		t.Fatalf("one line for the open lead and one for the check: %v %+v", err, roles)
	}
	check := roles[1]
	if check.Role != RoleExploit || check.Signal != "" || !strings.Contains(check.Goal, claim) || !strings.Contains(check.Goal, "the login form can be injected") {
		t.Fatalf("the line sends a operator to check the conclusion, naming it: %+v", check)
	}
	if !strings.Contains(check.Goal, "verification") {
		t.Fatalf("the line says how the operator reports what it found: %+v", check)
	}
	// With the switch off the commander sends nobody to check.
	b2 := openCommanderBoard(t)
	squadChallenge(t, b2)
	if _, err := b2.AddFact(ctx, board.Fact{ChallengeID: "c1", Kind: "vuln", Title: "a claim", Summary: "s", EvidenceArtifactID: art, CreatorOperator: "op_a"}); err != nil {
		t.Fatal(err)
	}
	q2 := New(b2, nil, &capturingSpawner{}, CommanderConfig{MaxOperatorsPerChallenge: 3})
	q2.SetPlanner(NewModelPlanner(&planModel{err: errors.New("503 upstream")}))
	if err := q2.Tick(ctx, time.Now(), 0); err != nil {
		t.Fatal(err)
	}
	if _, roles, _ := b2.LatestPlan(ctx, "c1"); len(roles) != 1 {
		t.Fatalf("with the switch off no operator is sent to check: %+v", roles)
	}
}

// A model plan is told of the unchecked conclusions.
func TestAModelPlanIsToldOfUncheckedConclusions(t *testing.T) {
	ctx := context.Background()
	b := openCommanderBoard(t)
	squadChallenge(t, b)
	sp := &capturingSpawner{}
	q := New(b, nil, sp, CommanderConfig{MaxOperatorsPerChallenge: 3})
	planner := NewModelPlanner(&planModel{text: `{"rationale":"one way","roles":[{"role":"exploit","count":1,"goal":"prove the injection"}]}`})
	q.SetPlanner(planner)
	q.SetVerification(true)
	art, err := b.AddArtifact(ctx, board.Artifact{ChallengeID: "c1", Kind: "command_output", FilePath: t.TempDir() + "/a.log", SHA256: "00", SizeBytes: 1})
	if err != nil {
		t.Fatal(err)
	}
	claim, err := b.AddFact(ctx, board.Fact{Kind: "vuln", ChallengeID: "c1", Title: "the login form can be injected", Summary: "a quote breaks it", EvidenceArtifactID: art, CreatorOperator: "op_a"})
	if err != nil {
		t.Fatal(err)
	}
	if err := q.Tick(ctx, time.Now(), 0); err != nil {
		t.Fatal(err)
	}
	prompt := planner.lastPrompt()
	if !strings.Contains(prompt, "UNCHECKED CONCLUSIONS") || !strings.Contains(prompt, claim) || !strings.Contains(prompt, "the login form can be injected") {
		t.Fatalf("the question tells the model of the unchecked conclusion: %q", prompt)
	}
}

// The commander reads of every fact how it stands with the squad, and a conclusion
// another operator refuted is put to it on its own: it is no basis for the next
// step, and the work that rests on it has to be divided again.
func TestTheCommanderIsToldOfARefutedConclusion(t *testing.T) {
	ctx := context.Background()
	b := openCommanderBoard(t)
	squadChallenge(t, b)
	sp := &capturingSpawner{}
	q := New(b, nil, sp, CommanderConfig{MaxOperatorsPerChallenge: 3})
	planner := NewModelPlanner(&planModel{text: `{"rationale":"one way","roles":[{"role":"exploit","count":1,"goal":"prove the injection"}]}`})
	q.SetPlanner(planner)
	q.SetVerification(true)
	art, err := b.AddArtifact(ctx, board.Artifact{ChallengeID: "c1", Kind: "command_output", FilePath: t.TempDir() + "/a.log", SHA256: "00", SizeBytes: 1})
	if err != nil {
		t.Fatal(err)
	}
	claim := func(title string) string {
		id, err := b.AddFact(ctx, board.Fact{Kind: "vuln", ChallengeID: "c1", Title: title, Summary: "a quote breaks it", EvidenceArtifactID: art, CreatorOperator: "op_a"})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	plain := claim("the login form can be injected")
	refuted := claim("the flag is in /flag.txt")
	check := func(claim, operator, title string) {
		t.Helper()
		v, err := b.AddFact(ctx, board.Fact{Kind: board.FactKindVerification, ChallengeID: "c1", Title: title, Summary: "I sent it again and it answered 404", EvidenceArtifactID: art, CreatorOperator: operator})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := b.AddLink(ctx, board.Link{SrcKind: board.RecFact, SrcID: claim, DstKind: board.RecFact, DstID: v, Kind: board.LinkBasedOn, ChallengeID: "c1"}); err != nil {
			t.Fatal(err)
		}
	}
	check(refuted, "op_b", board.CheckRefuted+" /flag.txt answers that there is no such file")

	if err := q.Tick(ctx, time.Now(), 0); err != nil {
		t.Fatal(err)
	}
	prompt := planner.lastPrompt()
	// Every fact is listed with how it stands.
	for id, mark := range map[string]string{plain: "unchecked", refuted: "refuted"} {
		if !strings.Contains(prompt, "- ["+id+"][vuln] the") || !lineHasMark(t, prompt, id, mark) {
			t.Errorf("the question lists %s as %s:\n%s", id, mark, prompt)
		}
	}
	if !strings.Contains(prompt, "REFUTED CONCLUSIONS") || !strings.Contains(prompt, refuted) {
		t.Errorf("the question names the refuted conclusion on its own:\n%s", prompt)
	}
}

// lineHasMark says whether the line of the prompt that starts with the fact's
// id carries mark.
func lineHasMark(t *testing.T, prompt, id, mark string) bool {
	t.Helper()
	for _, line := range strings.Split(prompt, "\n") {
		if strings.HasPrefix(line, "- ["+id+"]") {
			return strings.Contains(line, mark)
		}
	}
	return false
}

// A finding that changes the direction makes the commander decide again. The plan
// in force sends a operator at a lead that grew out of a conclusion; another operator
// checks that conclusion and refutes it. From then on the line of the plan
// that goes by that lead rests on nothing. The commander does not wait for the
// operators at work to end before it divides the work again, and says in the room
// why: the operators read there that the lead was given up on.
func TestAFindingThatChangesTheDirectionMakesTheCommanderPlanAgain(t *testing.T) {
	ctx := context.Background()
	b := openCommanderBoard(t)
	squadChallenge(t, b)
	sp := &capturingSpawner{}
	q := New(b, nil, sp, CommanderConfig{MaxOperatorsPerChallenge: 3})
	model := &planModel{text: `{"rationale":"one way","roles":[{"role":"exploit","count":1,"goal":"prove the injection"}]}`}
	q.SetPlanner(NewModelPlanner(model))
	art, err := b.AddArtifact(ctx, board.Artifact{ChallengeID: "c1", Kind: "command_output", FilePath: t.TempDir() + "/a.log", SHA256: "00", SizeBytes: 1})
	if err != nil {
		t.Fatal(err)
	}
	claim, err := b.AddFact(ctx, board.Fact{Kind: "vuln", ChallengeID: "c1", Title: "the upload takes a jar", Summary: "s", EvidenceArtifactID: art, CreatorOperator: "op_a"})
	if err != nil {
		t.Fatal(err)
	}
	sigs, err := b.ActiveSignals(ctx, "c1", time.Now(), 0.05)
	if err != nil || len(sigs) != 1 {
		t.Fatalf("the challenge has one open lead: %v %+v", err, sigs)
	}
	leadID := sigs[0].ID
	if _, err := b.AddLink(ctx, board.Link{SrcKind: board.RecFact, SrcID: claim, DstKind: board.RecSignal, DstID: leadID, Kind: board.LinkBasedOn, ChallengeID: "c1"}); err != nil {
		t.Fatal(err)
	}
	// The plan in force sends a operator at the lead.
	if err := b.SavePlan(ctx, board.Plan{ID: "plan_0", Challenge: "c1", Action: "squad", Tier: "code", Source: "model", CreatedAt: 1}, []board.PlanRole{
		{Role: "exploit", Count: 1, Goal: "upload the jar", Signal: leadID},
	}); err != nil {
		t.Fatal(err)
	}
	q.mu.Lock()
	q.plannedAt["c1"] = time.Now().Add(-time.Hour)
	q.mu.Unlock()
	sp.running = 1

	// A operator at work holds the commander back from planning again, while nothing
	// changed: the plan is not rewritten under working operators.
	before := model.calls.Load()
	if err := q.Tick(ctx, time.Now(), 0); err != nil {
		t.Fatal(err)
	}
	if after := model.calls.Load(); after != before {
		t.Fatalf("with operators at work and nothing changed the commander planned again: %d calls, were %d", after, before)
	}

	// Another operator refutes the conclusion the lead grew out of.
	v, err := b.AddFact(ctx, board.Fact{Kind: board.FactKindVerification, ChallengeID: "c1", Title: board.CheckRefuted + " the importer answers 415 to every jar", Summary: "I uploaded ten jars", EvidenceArtifactID: art, CreatorOperator: "op_b"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.AddLink(ctx, board.Link{SrcKind: board.RecFact, SrcID: claim, DstKind: board.RecFact, DstID: v, Kind: board.LinkBasedOn, ChallengeID: "c1"}); err != nil {
		t.Fatal(err)
	}
	if err := q.Tick(ctx, time.Now(), 10*time.Second); err != nil {
		t.Fatal(err)
	}
	if after := model.calls.Load(); after == before {
		t.Fatalf("a refuted conclusion under the plan in force did not make the commander plan again")
	}
	said := roomText(t, b, "c1")
	if !strings.Contains(said, chairWord) || !strings.Contains(said, leadID) {
		t.Fatalf("the commander says in the room which lead was given up on:\n%s", said)
	}
}

// roomText is all that was said in a room, one message a line.
func roomText(t *testing.T, b *board.Board, channel string) string {
	t.Helper()
	msgs, err := b.MessagesOf(context.Background(), channel, 0)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, m := range msgs {
		out = append(out, m.AuthorOperator+": "+m.Body)
	}
	return strings.Join(out, "\n")
}

// A lead that grew out of a refuted conclusion is no direction for a operator. The
// commander's question marks it, and a plan made by rule sends no operator at it: the
// operator would go by a conclusion another operator found not to stand.
func TestALeadThatGrewOutOfARefutedConclusionIsNoDirection(t *testing.T) {
	ctx := context.Background()
	b := openCommanderBoard(t)
	squadChallenge(t, b)
	// A second lead, on solid ground.
	if _, err := b.EmitSignal(ctx, board.Signal{ChallengeID: "c1", Kind: board.SigVulnLead, Title: "sqli in the search box", PayloadJSON: `{}`, PriorityBase: 3, CreatorOperator: "op_a"}); err != nil {
		t.Fatal(err)
	}
	q := New(b, nil, &capturingSpawner{}, CommanderConfig{MaxOperatorsPerChallenge: 3})
	model := &planModel{err: errors.New("503 upstream")}
	planner := NewModelPlanner(model)
	q.SetPlanner(planner)
	art, err := b.AddArtifact(ctx, board.Artifact{ChallengeID: "c1", Kind: "command_output", FilePath: t.TempDir() + "/a.log", SHA256: "00", SizeBytes: 1})
	if err != nil {
		t.Fatal(err)
	}
	claim, err := b.AddFact(ctx, board.Fact{Kind: "vuln", ChallengeID: "c1", Title: "the upload takes a jar", Summary: "s", EvidenceArtifactID: art, CreatorOperator: "op_a"})
	if err != nil {
		t.Fatal(err)
	}
	dead, err := b.EmitSignal(ctx, board.Signal{ChallengeID: "c1", Kind: board.SigVulnLead, Title: "upload a jar through the importer", PayloadJSON: `{"way":"jar"}`, PriorityBase: 4, CreatorOperator: "op_a"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.AddLink(ctx, board.Link{SrcKind: board.RecFact, SrcID: claim, DstKind: board.RecSignal, DstID: dead, Kind: board.LinkBasedOn, ChallengeID: "c1"}); err != nil {
		t.Fatal(err)
	}
	v, err := b.AddFact(ctx, board.Fact{Kind: board.FactKindVerification, ChallengeID: "c1", Title: board.CheckRefuted + " the importer answers 415 to every jar", Summary: "I uploaded ten jars", EvidenceArtifactID: art, CreatorOperator: "op_b"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.AddLink(ctx, board.Link{SrcKind: board.RecFact, SrcID: claim, DstKind: board.RecFact, DstID: v, Kind: board.LinkBasedOn, ChallengeID: "c1"}); err != nil {
		t.Fatal(err)
	}

	if err := q.Tick(ctx, time.Now(), 0); err != nil {
		t.Fatal(err)
	}
	prompt := planner.lastPrompt()
	_, roles, err := b.LatestPlan(ctx, "c1")
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range roles {
		if r.Signal == dead || strings.Contains(r.Goal, "upload a jar through the importer") {
			t.Fatalf("a plan made by rule sends a operator at a lead that rests on a refuted conclusion: %+v", r)
		}
	}
	if !strings.Contains(prompt, dead) || !strings.Contains(prompt, "rests on a refuted conclusion") {
		t.Fatalf("the question tells the model which lead rests on a refuted conclusion:\n%s", prompt)
	}
}

// A bounty no operator took is a direction the commander may send a operator in. The
// model is told of the unclaimed bounties with the plan, and a plan made by
// rule sends a operator towards the strongest one when the challenge has room.
func TestUnclaimedBountiesAreDirectionsForTheCommander(t *testing.T) {
	ctx := context.Background()
	b := openCommanderBoard(t)
	squadChallenge(t, b)
	art, err := b.AddArtifact(ctx, board.Artifact{ChallengeID: "c1", Kind: "command_output", FilePath: t.TempDir() + "/b.log", SHA256: "00", SizeBytes: 1})
	if err != nil {
		t.Fatal(err)
	}
	bounty, err := b.EmitSignal(ctx, board.Signal{ChallengeID: "c1", Kind: board.SigBounty, Title: "the reset token looks predictable", PayloadJSON: `{"role":"neuro_sym"}`, PriorityBase: 2, CreatorOperator: "op_a", EvidenceArtifactID: art})
	if err != nil {
		t.Fatal(err)
	}
	// The rule plan, with autonomy on: a line towards each open lead, the
	// bounty among them, and its line names the role the bounty asks for.
	q := New(b, nil, &capturingSpawner{}, CommanderConfig{MaxOperatorsPerChallenge: 3})
	q.SetAutonomy(true)
	q.SetPlanner(NewModelPlanner(&planModel{err: errors.New("503 upstream")}))
	q.SetBounties(true)
	if err := q.Tick(ctx, time.Now(), 0); err != nil {
		t.Fatal(err)
	}
	_, roles, err := b.LatestPlan(ctx, "c1")
	if err != nil || len(roles) != 2 {
		t.Fatalf("one line for the open lead and one for the bounty: %v %+v", err, roles)
	}
	var line *board.PlanRole
	for i := range roles {
		if roles[i].Focus == "the reset token looks predictable" {
			line = &roles[i]
		}
	}
	if line == nil || line.Role != RoleNeuroSym || line.Signal != "" || !strings.Contains(line.Goal, bounty) {
		t.Fatalf("the bounty is a direction: the line names the role it asks for, the lead, and holds it for nobody: %+v", roles)
	}
	// The model is told of the bounties apart from the other leads.
	q2 := New(openBountyBoard(t, art), nil, &capturingSpawner{}, CommanderConfig{MaxOperatorsPerChallenge: 3})
	planner := NewModelPlanner(&planModel{text: `{"rationale":"x","roles":[{"role":"exploit","count":1,"goal":"a"}]}`})
	q2.SetPlanner(planner)
	q2.SetBounties(true)
	if err := q2.Tick(ctx, time.Now(), 0); err != nil {
		t.Fatal(err)
	}
	if prompt := planner.lastPrompt(); !strings.Contains(prompt, "UNCLAIMED BOUNTIES") || !strings.Contains(prompt, "the reset token looks predictable") {
		t.Fatalf("the question tells the model of the unclaimed bounties: %q", prompt)
	}
}

// openBountyBoard is a squad challenge with one unclaimed bounty on it.
func openBountyBoard(t *testing.T, art string) *board.Board {
	t.Helper()
	b := openCommanderBoard(t)
	squadChallenge(t, b)
	if _, err := b.EmitSignal(context.Background(), board.Signal{ChallengeID: "c1", Kind: board.SigBounty, Title: "the reset token looks predictable", PayloadJSON: `{"role":"neuro_sym"}`, PriorityBase: 2, CreatorOperator: "op_a", EvidenceArtifactID: art}); err != nil {
		t.Fatal(err)
	}
	return b
}

// With the bounty switch off a bounty is a lead like any other for the commander:
// it is not put to the model apart from the others, and no line of the rule
// plan is made for it as a bounty.
func TestWithTheBountySwitchOffTheCommanderPlansAsIfThereWereNone(t *testing.T) {
	ctx := context.Background()
	b := openBountyBoard(t, "")
	// The rule plan under autonomy names a direction for each open lead; a
	// bounty among them would be sent at with the role it asks for, were the
	// switch on. Off, its line is the one any lead gets.
	// Under autonomy each open lead is a direction; that is where a bounty
	// would be made a direction with the role it asks for, were the switch
	// on.
	q := New(b, nil, &capturingSpawner{}, CommanderConfig{MaxOperatorsPerChallenge: 3})
	q.SetAutonomy(true)
	q.SetPlanner(NewModelPlanner(&planModel{err: errors.New("503 upstream")}))
	if err := q.Tick(ctx, time.Now(), 0); err != nil {
		t.Fatal(err)
	}
	_, roles, err := b.LatestPlan(ctx, "c1")
	if err != nil {
		t.Fatal(err)
	}
	var line *board.PlanRole
	for i := range roles {
		if roles[i].Focus == "the reset token looks predictable" {
			line = &roles[i]
		}
	}
	if line == nil {
		t.Fatalf("the bounty is a lead the plan sends a operator towards: %+v", roles)
	}
	if line.Role != RoleExploit || strings.Contains(line.Goal, "bounty no operator took") {
		t.Fatalf("with the switch off the bounty is a lead like any other, sent at with the role its track calls for: %+v", line)
	}
	// The model is not told of bounties apart from the other leads.
	q2 := New(openBountyBoard(t, ""), nil, &capturingSpawner{}, CommanderConfig{MaxOperatorsPerChallenge: 3})
	planner := NewModelPlanner(&planModel{text: `{"rationale":"x","roles":[{"role":"exploit","count":1,"goal":"a"}]}`})
	q2.SetPlanner(planner)
	if err := q2.Tick(ctx, time.Now(), 0); err != nil {
		t.Fatal(err)
	}
	if prompt := planner.lastPrompt(); strings.Contains(prompt, "UNCLAIMED BOUNTIES") {
		t.Fatalf("with the switch off the model is not asked about bounties: %q", prompt)
	}
}

// The commander is told of the votes on the board before it plans: which leads
// and facts the operators confirmed or doubt, most doubted first. With the votes
// switch off it is told of none.
func TestTheCommanderIsToldOfTheVotesOnTheBoard(t *testing.T) {
	ctx := context.Background()
	votedBoard := func(t *testing.T) *board.Board {
		t.Helper()
		b := openCommanderBoard(t)
		squadChallenge(t, b)
		sigs, err := b.ActiveSignals(ctx, "c1", time.Now(), 0.05)
		if err != nil || len(sigs) == 0 {
			t.Fatalf("the challenge has a lead: %v", err)
		}
		lead := board.RecordRef{Kind: board.RecSignal, ID: sigs[0].ID}
		for _, operator := range []string{"op_a", "op_b"} {
			if err := b.Vote(ctx, board.Vote{Challenge: "c1", Record: lead, OperatorID: operator, Stance: board.VoteQuestion, Evidence: []board.RecordRef{{Kind: board.RecSignal, ID: sigs[len(sigs)-1].ID}}}); err != nil {
				t.Fatal(err)
			}
		}
		return b
	}
	planner := NewModelPlanner(&planModel{text: `{"rationale":"x","roles":[{"role":"exploit","count":1,"goal":"a"}]}`})
	q := New(votedBoard(t), nil, &capturingSpawner{}, CommanderConfig{MaxOperatorsPerChallenge: 3})
	q.SetPlanner(planner)
	q.SetVotes(true)
	if err := q.Tick(ctx, time.Now(), 0); err != nil {
		t.Fatal(err)
	}
	prompt := planner.lastPrompt()
	for _, want := range []string{"VOTES ON THE BOARD", "2 operators doubt", "sqli in /login"} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("the question tells the model of the votes; %q is missing from:\n%s", want, prompt)
		}
	}
	// With the switch off the commander is not told of votes, and a doubt does
	// not move the order of the leads it names.
	off := New(votedBoard(t), nil, &capturingSpawner{}, CommanderConfig{MaxOperatorsPerChallenge: 3})
	plannerOff := NewModelPlanner(&planModel{text: `{"rationale":"x","roles":[{"role":"exploit","count":1,"goal":"a"}]}`})
	off.SetPlanner(plannerOff)
	if err := off.Tick(ctx, time.Now(), 0); err != nil {
		t.Fatal(err)
	}
	if p := plannerOff.lastPrompt(); strings.Contains(p, "VOTES ON THE BOARD") {
		t.Fatalf("with the switch off the model is not asked about votes: %q", p)
	}
}

// Before it plans, the commander reads what the room left open: help requests no
// operator answered and disputes nobody settled. Both are put to the planning
// model. With the disputes switch off the commander is told of neither.
func TestTheCommanderIsToldOfUnansweredHelpAndOpenDisputes(t *testing.T) {
	ctx := context.Background()
	roomBoard := func(t *testing.T) *board.Board {
		t.Helper()
		b := openCommanderBoard(t)
		squadChallenge(t, b)
		claim, _, err := b.PostMessage(ctx, board.ChatMessage{Channel: "c1", AuthorOperator: "op_a", AuthorRole: "exploit", Kind: board.MsgFinding, Body: "the login form cannot be injected"})
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := b.PostMessage(ctx, board.ChatMessage{Channel: "c1", AuthorOperator: "op_b", AuthorRole: "exploit", Kind: board.MsgReply, Body: "it can, with a quote in the username", ReplyTo: claim.ID}); err != nil {
			t.Fatal(err)
		}
		rebuttal, _ := b.MessagesOf(ctx, "c1", 0)
		if err := b.MarkRebuttal(ctx, rebuttal[len(rebuttal)-1].ID); err != nil {
			t.Fatal(err)
		}
		if _, _, err := b.PostMessage(ctx, board.ChatMessage{Channel: "c1", AuthorOperator: "op_c", AuthorRole: "exploit", Kind: board.MsgHelp, Body: "the WAF blocks every payload; how did you get past it?"}); err != nil {
			t.Fatal(err)
		}
		return b
	}
	planner := NewModelPlanner(&planModel{text: `{"rationale":"x","roles":[{"role":"exploit","count":1,"goal":"a"}]}`})
	q := New(roomBoard(t), nil, &capturingSpawner{}, CommanderConfig{MaxOperatorsPerChallenge: 3})
	q.SetPlanner(planner)
	q.SetDisputes(true)
	if err := q.Tick(ctx, time.Now(), 0); err != nil {
		t.Fatal(err)
	}
	prompt := planner.lastPrompt()
	for _, want := range []string{"HELP NOBODY ANSWERED", "the WAF blocks every payload; how did you get past it?", "op_c", "DISPUTES NOBODY SETTLED", "it can, with a quote in the username", "op_b"} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("the question tells the model what the room left open; %q is missing from:\n%s", want, prompt)
		}
	}
	// With the switch off the commander is told of neither.
	off := New(roomBoard(t), nil, &capturingSpawner{}, CommanderConfig{MaxOperatorsPerChallenge: 3})
	plannerOff := NewModelPlanner(&planModel{text: `{"rationale":"x","roles":[{"role":"exploit","count":1,"goal":"a"}]}`})
	off.SetPlanner(plannerOff)
	if err := off.Tick(ctx, time.Now(), 0); err != nil {
		t.Fatal(err)
	}
	if p := plannerOff.lastPrompt(); strings.Contains(p, "HELP NOBODY ANSWERED") || strings.Contains(p, "DISPUTES NOBODY SETTLED") {
		t.Fatalf("with the switch off the model is not told what the room left open: %q", p)
	}
}

func TestComputeQuotasSchemeBCapsAndMultiFlagPriority(t *testing.T) {
	cfg := CommanderConfig{
		MaxTotalOperators:        21,
		MinOperatorsPerChallenge: 1,
		MaxOperatorsPerChallenge: 8,
	}
	candidates := []board.Challenge{
		{ID: "c-03", Track: board.TrackWeb, Difficulty: board.DiffEasy, BasePoints: 100, TargetEndpoints: []string{"10.0.1.5:3000"}},
		{ID: "f2-05", Track: board.TrackBinary, Difficulty: board.DiffHard, BasePoints: 500, TargetEndpoints: []string{"10.0.1.6:8080"}},
		{ID: "b-02", Track: board.TrackIntranet, Difficulty: board.DiffHard, BasePoints: 1800, TargetEndpoints: []string{"10.0.1.7:80"}},
	}
	quotas := ComputeQuotasWithTopology(candidates, cfg, nil, func(id string) (int, int) {
		if id == "b-02" {
			return 1, 6
		}
		return 0, 1
	}, nil)
	if quotas["b-02"] != 8 {
		t.Fatalf("multi-flag intranet challenge should scale to cap 8, got %d (%v)", quotas["b-02"], quotas)
	}
	if quotas["f2-05"] != 5 {
		t.Fatalf("hard single-file binary challenge should utilize elastic Hard cap 5, got %d (%v)", quotas["f2-05"], quotas)
	}
	if quotas["c-03"] != 4 {
		t.Fatalf("easy squad challenge with idle 21-operator pool headroom should expand to cap 4, got %d (%v)", quotas["c-03"], quotas)
	}
	if sum := quotas["b-02"] + quotas["f2-05"] + quotas["c-03"]; sum > 21 {
		t.Fatalf("total allocated operators %d exceeds pool 21: %v", sum, quotas)
	}

	// Verify 3 concurrent Hard/multi-flag challenges saturate a 21-operator pool (7+7+7 or 8+7+6).
	threeHeavy := []board.Challenge{
		{ID: "h1", Track: board.TrackIntranet, Difficulty: board.DiffHard, BasePoints: 1700, TargetEndpoints: []string{"10.0.2.1:80"}},
		{ID: "h2", Track: board.TrackIntranet, Difficulty: board.DiffHard, BasePoints: 1400, TargetEndpoints: []string{"10.0.2.2:80"}},
		{ID: "h3", Track: board.TrackWeb, Difficulty: board.DiffHard, BasePoints: 800, TargetEndpoints: []string{"10.0.2.3:80"}},
	}
	q3 := ComputeQuotasWithTopology(threeHeavy, cfg, nil, func(id string) (int, int) {
		if id == "h1" || id == "h2" {
			return 0, 6
		}
		return 0, 1
	}, nil)
	if q3["h1"]+q3["h2"]+q3["h3"] != 21 || q3["h3"] < 5 {
		t.Fatalf("expected 21-pool saturation across 3 heavy challenges, got %v", q3)
	}
}

func TestComputeQuotasExpandsOnWideBoardTopologyAndConvergesOnStall(t *testing.T) {
	cfg := CommanderConfig{
		MaxTotalOperators:        10,
		MinOperatorsPerChallenge: 1,
		MaxOperatorsPerChallenge: 8,
	}
	cand := []board.Challenge{
		{ID: "web-1", Track: board.TrackWeb, Difficulty: board.DiffHard, BasePoints: 400, TargetEndpoints: []string{"10.0.2.10:80"}},
	}
	// Narrow Hard web challenge bursts elastically up to its Hard cap (6).
	q0 := ComputeQuotasWithTopology(cand, cfg, nil, nil, nil)
	if q0["web-1"] != 6 {
		t.Fatalf("narrow hard single-target task should utilize elastic cap 6, got %d", q0["web-1"])
	}
	// Stalled Hard task converges gently 6 -> 4 -> 3 (never collapsing below 3).
	qStall2 := ComputeQuotasWithTopology(cand, cfg, map[string]int{"web-1": 2}, nil, nil)
	qStall4 := ComputeQuotasWithTopology(cand, cfg, map[string]int{"web-1": 4}, nil, nil)
	if qStall2["web-1"] != 4 || qStall4["web-1"] != 3 {
		t.Fatalf("expected stalled hard task to converge 6 -> 4 -> 3, got np2=%d np4=%d", qStall2["web-1"], qStall4["web-1"])
	}
	// Medium Squad target (post-Blitz) scales up to 5 with idle pool and tapers 5 -> 3 -> 2 (never 1).
	med := []board.Challenge{{ID: "med-1", Track: board.TrackWeb, Difficulty: board.DiffMedium, BasePoints: 200, TargetEndpoints: []string{"10.0.2.11:80"}}}
	if qMed := ComputeQuotasWithTopology(med, cfg, nil, nil, nil); qMed["med-1"] != 5 {
		t.Fatalf("medium squad task should scale up to cap 5 when pool has surplus, got %d", qMed["med-1"])
	}
	if qMedStall2 := ComputeQuotasWithTopology(med, cfg, map[string]int{"med-1": 2}, nil, nil); qMedStall2["med-1"] != 3 {
		t.Fatalf("stalled medium task at np=2 should taper to 3, got %d", qMedStall2["med-1"])
	}
	if qMedStall3 := ComputeQuotasWithTopology(med, cfg, map[string]int{"med-1": 3}, nil, nil); qMedStall3["med-1"] != 2 {
		t.Fatalf("stalled medium task at np=3 should keep floor 2 (never 1), got %d", qMedStall3["med-1"])
	}
	// Once blackboard facts reveal internal subnet hosts or a foothold, wide mode unlocks 8 operators.
	facts := []board.Fact{
		{ID: "f1", Kind: "service", Title: "Internal vault at 172.20.0.4:8200", Summary: "Reached from 172.20.0.2 pivot"},
	}
	if !DetectWideBoardTopology(facts, nil) {
		t.Fatal("expected DetectWideBoardTopology=true when 2 non-gateway internal hosts appear")
	}
	qWide := ComputeQuotasWithTopology(cand, cfg, nil, nil, map[string]bool{"web-1": true})
	if qWide["web-1"] != 8 {
		t.Fatalf("board-expanded wide topology should burst to cap 8, got %d", qWide["web-1"])
	}
	// Stalled wide topology gently steps down 8 -> 5 -> 4 (floor 4).
	qWideStall := ComputeQuotasWithTopology(cand, cfg, map[string]int{"web-1": 2}, nil, map[string]bool{"web-1": true})
	if qWideStall["web-1"] != 5 {
		t.Fatalf("stalled wide topology at np=2 should shrink to 5, got %d", qWideStall["web-1"])
	}
	qWideStall3 := ComputeQuotasWithTopology(cand, cfg, map[string]int{"web-1": 3}, nil, map[string]bool{"web-1": true})
	if qWideStall3["web-1"] != 4 {
		t.Fatalf("stalled wide topology at np=3 should preserve floor 4, got %d", qWideStall3["web-1"])
	}
}

func TestEnsureOrthogonalStanceAddsVerifierSeatForHeavySquad(t *testing.T) {
	req := PlanRequest{
		Challenge:    board.Challenge{ID: "c-hard", Track: board.TrackWeb, Difficulty: board.DiffHard, TargetEndpoints: []string{"10.0.0.9:80"}},
		MaxOperators: 5,
	}
	base := &PlanWithRoles{
		Plan: board.Plan{ID: "p1", Challenge: "c-hard", Source: PlanSourceModel},
		Roles: []board.PlanRole{
			{Role: RoleStriker, Count: 1, Lane: LaneSurfaceEnum, ScopeKey: "web:routes", Goal: "enum routes"},
			{Role: RoleStriker, Count: 1, Lane: LaneAuthSession, ScopeKey: "web:jwt", Goal: "audit jwt"},
			{Role: RoleStriker, Count: 1, Lane: LaneInjectionRCE, ScopeKey: "web:api", Goal: "test api"},
		},
	}
	got := ensureOrthogonalStance(base, req)
	if len(got.Roles) != 4 {
		t.Fatalf("expected ensureOrthogonalStance to append 1 verifier seat, got %d roles", len(got.Roles))
	}
	last := got.Roles[len(got.Roles)-1]
	if last.Role != RoleVerifier || last.Lane != LaneDevilsAdvocate {
		t.Fatalf("expected appended verifier/devils-advocate seat, got %+v", last)
	}
	// Idempotent: calling again must NOT add a second verifier.
	got2 := ensureOrthogonalStance(got, req)
	if len(got2.Roles) != 4 {
		t.Fatalf("ensureOrthogonalStance should not duplicate verifier seat, got %d", len(got2.Roles))
	}
}

func TestArsenalAdvisoryExemptFromConfirmedDeadSuppression(t *testing.T) {
	req := PlanRequest{
		Challenge:     board.Challenge{ID: "c-03", Track: board.TrackWeb},
		MaxOperators:  4,
		ArsenalHints:  "- [NEXTJS-CVE-2025-55182] nextjs (>=15.0.0,<15.5.7): App Router Flight decodeReply\n",
		ConfirmedDead: []string{"nextjs next-action server actions unreachable in client chunks"},
	}
	raw := `{"rationale":"re-verify advisory","roles":[
		{"role":"vanguard","lane":"proto-variant","scope_key":"apps:multipart","focus":"nextjs next-action server actions Flight multipart check","goal":"Verify CVE-2025-55182 multipart decodeReply"},
		{"role":"vanguard","lane":"injection-rce","scope_key":"unrelated","focus":"nextjs static login brute","goal":"unrelated"}
	]}`
	plan, why := planFromAnswer(req, raw, true)
	if plan == nil {
		t.Fatalf("planFromAnswer failed: %s", why)
	}
	foundProto := false
	for _, r := range plan.Roles {
		if r.Lane == LaneProtoVariant {
			foundProto = true
		}
	}
	if !foundProto {
		t.Fatalf("expected version-matched CVE advisory lane to survive ConfirmedDead filter, got roles=%+v", plan.Roles)
	}
}

func TestPlanFromAnswerDropsConfirmedInfraGatewayLines(t *testing.T) {
	req := PlanRequest{
		Challenge: board.Challenge{
			ID:              "b-02",
			Track:           board.TrackIntranet,
			TargetEndpoints: []string{"http://10.0.168.232:80"},
		},
		MaxOperators: 6,
		Facts: []board.Fact{
			{
				ID:      "f1",
				Kind:    "service",
				Title:   "172.18.0.1:8080 Go agent exposes /api/v1/ranges (401)",
				Summary: "Docker bridge gateway 172.18.0.1 runs range agent and host SSH",
			},
		},
	}
	raw := `{"rationale":"split internal targets","roles":[
		{"role":"pivot","lane":"lateral-host","scope_key":"172.18.0.1:22/host-ssh","focus":"check 172.18.0.1 ssh","goal":"access 172.18.0.1:22"},
		{"role":"pivot","lane":"lateral-host","scope_key":"172.18.0.4:22/fileserver","focus":"focus on 172.18.0.4 and skip 172.18.0.1","goal":"authenticate to 172.18.0.4:22"},
		{"role":"pivot","lane":"lateral-host","scope_key":"172.18.0.10:80/app","focus":"inspect 172.18.0.10","goal":"check 172.18.0.10 web app"}
	]}`
	plan, why := planFromAnswer(req, raw, true)
	if plan == nil {
		t.Fatalf("planFromAnswer failed: %s", why)
	}
	if len(plan.Roles) != 2 {
		t.Fatalf("expected 2 non-infra lines (.4 and .10), got %d: %+v", len(plan.Roles), plan.Roles)
	}
	for _, r := range plan.Roles {
		if strings.Contains(r.ScopeKey, "172.18.0.1:22") {
			t.Fatalf("expected confirmed infra gateway line 172.18.0.1:22 to be dropped, got %+v", plan.Roles)
		}
	}

	// Without infra markers on .1, a genuine challenge .1 host is kept.
	reqNormal := PlanRequest{
		Challenge:    board.Challenge{ID: "c-normal", Track: board.TrackIntranet},
		MaxOperators: 4,
		Facts: []board.Fact{
			{ID: "f2", Kind: "service", Title: "172.18.0.1:8080 runs internal payroll app", Summary: "app login form"},
		},
	}
	rawNormal := `{"rationale":"test payroll","roles":[
		{"role":"exploit","lane":"auth-session","scope_key":"172.18.0.1:8080/payroll","focus":"audit payroll login on 172.18.0.1","goal":"check payroll auth"}
	]}`
	planNormal, why2 := planFromAnswer(reqNormal, rawNormal, true)
	if planNormal == nil || len(planNormal.Roles) != 1 {
		t.Fatalf("expected genuine .1 app host without infra markers to be kept, got plan=%+v why=%q", planNormal, why2)
	}
}

func TestPlanFromAnswerEnforcesOneAuthSessionPerHost(t *testing.T) {
	req := PlanRequest{
		Challenge:    board.Challenge{ID: "b-02", Track: board.TrackIntranet},
		MaxOperators: 6,
	}
	raw := `{"rationale":"test auth mutex","roles":[
		{"role":"pivot","lane":"auth-session","scope_key":"172.18.0.4:22/ssh","focus":"ssh auth on 172.18.0.4","goal":"test ssh"},
		{"role":"pivot","lane":"auth-session","scope_key":"172.18.0.4:21/ftp","focus":"ftp auth on 172.18.0.4","goal":"test ftp"},
		{"role":"exploit","lane":"auth-session","scope_key":"172.18.0.3:8080/flask","focus":"flask auth on 172.18.0.3","goal":"test flask"}
	]}`
	plan, why := planFromAnswer(req, raw, true)
	if plan == nil {
		t.Fatalf("planFromAnswer failed: %s", why)
	}
	if len(plan.Roles) != 2 {
		t.Fatalf("expected 2 auth-session lines (one for .4, one for .3), got %d: %+v", len(plan.Roles), plan.Roles)
	}
	if plan.Roles[0].ScopeKey != "172.18.0.4:22/ssh" || plan.Roles[1].ScopeKey != "172.18.0.3:8080/flask" {
		t.Fatalf("unexpected kept auth-session lines: %+v", plan.Roles)
	}
}

type retryCompactPlanModel struct {
	calls              int
	sawDisableThinking bool
}

func (m *retryCompactPlanModel) Complete(_ context.Context, req llm.CompletionRequest) (*llm.CompletionResponse, error) {
	m.calls++
	if m.calls == 1 {
		return &llm.CompletionResponse{Content: "", Reasoning: "long thinking...", FinishReason: "length"}, nil
	}
	m.sawDisableThinking = req.DisableThinking
	return &llm.CompletionResponse{
		Content:      `{"rationale":"compact retry","roles":[{"role":"exploit","lane":"injection-rce","scope_key":"app:80","focus":"check app","goal":"verify app"}]}`,
		FinishReason: "stop",
	}, nil
}

func TestPlanRetriesCompactWithoutThinkingOnLengthTruncation(t *testing.T) {
	m := &retryCompactPlanModel{}
	p := NewModelPlanner(m)
	plan, err := p.Plan(context.Background(), PlanRequest{
		Challenge:    board.Challenge{ID: "c1", Track: board.TrackWeb},
		MaxOperators: 4,
	})
	if err != nil {
		t.Fatalf("expected retry to recover from length truncation, got err=%v", err)
	}
	if plan == nil || len(plan.Roles) != 1 || plan.Plan.Source != PlanSourceModel {
		t.Fatalf("unexpected plan: %+v", plan)
	}
	if m.calls != 2 || !m.sawDisableThinking {
		t.Fatalf("expected 2 calls with DisableThinking=true on retry, got calls=%d sawDisableThinking=%v", m.calls, m.sawDisableThinking)
	}
}
