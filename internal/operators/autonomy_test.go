package operators

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/llsforset/blacklance/internal/board"
	"github.com/llsforset/blacklance/internal/commander"
	"github.com/llsforset/blacklance/internal/config"
	"github.com/llsforset/blacklance/internal/llm"
)

// The autonomy of a operator under a plan. The commander names a direction (which
// role, towards what, and what to come back with) and no lead; the operator takes
// the lead it chooses out of the open ones, or opens one of its own.

// choosingFixture is a board with two leads and a runner whose model, on its
// first call, calls one tool, and on its second call answers with one text.
// What the model was asked is kept, so a test can read what the tool said.
type choosingFixture struct {
	sr     *SquadRunner
	b      *board.Board
	ch     board.Challenge
	strong string
	aimed  string
	mu     sync.Mutex
	asked  [][]llm.Message
	// firstCall gives the tool call of the first model call. It is asked
	// after the board is written, so it can name a lead.
	firstCall func(w *choosingFixture) (name string, args map[string]any)
	report    string
}

// newChoosingFixture builds the fixture. The strong lead "sqli in the login
// form" is the stronger by priority; aimed is weaker and is the one in the
// direction the plan names.
func newChoosingFixture(t *testing.T, firstCall func(w *choosingFixture) (string, map[string]any), report string) *choosingFixture {
	t.Helper()
	w := &choosingFixture{firstCall: firstCall, report: report}
	model := httptest.NewServer(http.HandlerFunc(func(wr http.ResponseWriter, r *http.Request) {
		var req struct{ Messages []llm.Message }
		_ = json.NewDecoder(r.Body).Decode(&req)
		w.mu.Lock()
		n := len(w.asked)
		w.asked = append(w.asked, req.Messages)
		w.mu.Unlock()
		wr.Header().Set("Content-Type", "application/json")
		if n == 0 && w.firstCall != nil {
			name, args := w.firstCall(w)
			_ = json.NewEncoder(wr).Encode(reply{
				Choices: []replyChoice{{Finish: "tool_calls", Msg: replyMsg{Role: "assistant", Calls: []replyCall{{
					ID: "c0", Type: "function", Fn: replyFn{Name: name, Args: mustJSON(t, args)},
				}}}}},
				Usage: replyUsage{P: 10, C: 5},
			})
			return
		}
		_ = json.NewEncoder(wr).Encode(reply{
			Choices: []replyChoice{{Finish: "stop", Msg: replyMsg{Role: "assistant", Content: w.report}}},
			Usage:   replyUsage{P: 10, C: 5},
		})
	}))
	t.Cleanup(model.Close)
	w.sr, w.b, w.ch = roomRunner(t, model.URL)
	w.sr.SetFeatures(config.DefaultFeatures())
	ctx := context.Background()
	art, err := w.b.AddArtifact(ctx, board.Artifact{ChallengeID: "c1", Kind: "command_output", FilePath: t.TempDir() + "/a.log", SHA256: "00", SizeBytes: 1})
	if err != nil {
		t.Fatal(err)
	}
	w.strong, err = w.b.EmitSignal(ctx, board.Signal{ChallengeID: "c1", Kind: board.SigVulnLead, Title: "sqli in the login form", PriorityBase: 5, CreatorOperator: "scout", EvidenceArtifactID: art})
	if err != nil {
		t.Fatal(err)
	}
	w.aimed, err = w.b.EmitSignal(ctx, board.Signal{ChallengeID: "c1", Kind: board.SigVulnLead, Title: "XSS through the error parameter of the login form", PriorityBase: 2, CreatorOperator: "scout"})
	if err != nil {
		t.Fatal(err)
	}
	return w
}

// directionPlan is a plan whose one line names a role and a direction, and
// no lead.
func directionPlan() *commander.PlanWithRoles {
	return &commander.PlanWithRoles{Plan: board.Plan{ID: "plan_c1_1", Challenge: "c1"}, Roles: []board.PlanRole{
		{Role: "exploit", Count: 1, Focus: "the login form: cross-site scripting", Goal: "prove that the error parameter of the login form can be made to run script"},
	}}
}

// sendPlan sends the plan and waits for the operators to end.
func (w *choosingFixture) sendPlan(t *testing.T, plan *commander.PlanWithRoles) {
	t.Helper()
	if err := w.sr.SpawnForStage(context.Background(), w.ch, commander.StageDecision{Action: commander.ActionSquad, Tier: "fast", Plan: plan}); err != nil {
		t.Fatal(err)
	}
	idle, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	err := w.sr.WaitIdle(idle)
	cancel()
	if err != nil {
		t.Fatalf("the operator did not end: %v", err)
	}
}

// answered is what the tools answered between the first and the second model
// call, joined.
func (w *choosingFixture) answered() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.asked) < 2 {
		return ""
	}
	var parts []string
	for _, m := range w.asked[1] {
		if m.Role == "tool" {
			parts = append(parts, m.Content)
		}
	}
	return strings.Join(parts, "\n")
}

// firstPrompt is the first user message the model was asked.
func (w *choosingFixture) firstPrompt() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, m := range w.asked[0] {
		if m.Role == "user" {
			return m.Content
		}
	}
	return ""
}

var emptyReport = `{"facts":[],"signals":[],"dead_ends":[],"flags":[]}`

// A operator of a line that names no lead holds no lead when it leaves and is
// told that it chooses one; the lead it takes with claim_lead is held from
// then on, and its try at it is written down.
func TestAOperatorSentInADirectionChoosesItsLead(t *testing.T) {
	w := newChoosingFixture(t, func(w *choosingFixture) (string, map[string]any) {
		return "claim_lead", map[string]any{"signal_id": w.aimed}
	}, emptyReport)
	w.sendPlan(t, directionPlan())
	ctx := context.Background()
	// It chose the weaker lead, which lies in its direction, and not the
	// strongest one.
	runs, err := w.b.OperatorRunsOf(ctx, "c1")
	if err != nil || len(runs) != 1 {
		t.Fatalf("one operator, one run: %v %+v", err, runs)
	}
	if runs[0].Claimed != w.aimed {
		t.Fatalf("the operator holds the lead it chose: held %q, chose %q", runs[0].Claimed, w.aimed)
	}
	attempts, err := w.b.AttemptsOf(ctx, w.aimed)
	if err != nil || len(attempts) != 1 || attempts[0].OperatorID != runs[0].ID {
		t.Fatalf("the try at the chosen lead is written down for this operator: %v %+v", err, attempts)
	}
	if others, _ := w.b.AttemptsOf(ctx, w.strong); len(others) != 0 {
		t.Fatalf("nothing is written on the lead the operator did not choose: %+v", others)
	}
	// The lead is released when the operator ends: another operator can take it.
	if ok, err := w.b.ClaimSignalLease(ctx, w.aimed, "op_next", "plan1", time.Minute, time.Now()); err != nil || !ok {
		t.Fatalf("the lead must be free once the operator that chose it has ended: ok=%v err=%v", ok, err)
	}
	if !strings.Contains(w.answered(), "you hold lead "+w.aimed) {
		t.Fatalf("the tool says the operator holds the lead: %q", w.answered())
	}
	if !strings.Contains(w.firstPrompt(), "choose the one you work on") || !strings.Contains(w.firstPrompt(), "prove that the error parameter") {
		t.Fatalf("the mission keeps what the operator was sent for and says it chooses its lead: %q", w.firstPrompt())
	}
}

// claim_lead without a lead shows the open leads and who is on them, so a
// operator chooses with the board as it is now and not as it was when it left.
func TestAOperatorThatChoosesSeesTheOpenLeadsAndWhoIsOnThem(t *testing.T) {
	w := newChoosingFixture(t, func(w *choosingFixture) (string, map[string]any) {
		return "claim_lead", nil
	}, emptyReport)
	// Another operator is at work on the strong lead, in its own angle.
	ctx := context.Background()
	if ok, err := w.b.ClaimSignalLease(ctx, w.strong, "op_other", "plan0", time.Minute, time.Now()); err != nil || !ok {
		t.Fatalf("the other operator takes the strong lead: %v", err)
	}
	id, err := w.b.OpenAttempt(ctx, board.Attempt{ChallengeID: "c1", SignalID: w.strong, OperatorID: "op_other", Role: "exploit", Approach: "exploit: union injection", StartedAt: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	_ = id
	w.sendPlan(t, directionPlan())
	answer := w.answered()
	for _, want := range []string{w.strong, w.aimed, "sqli in the login form", "XSS through the error parameter", "op_other", "union injection"} {
		if !strings.Contains(answer, want) {
			t.Fatalf("the open leads and who is on them are shown; %q is missing from:\n%s", want, answer)
		}
	}
	// Listing the leads takes none.
	runs, _ := w.b.OperatorRunsOf(ctx, "c1")
	if len(runs) != 1 || runs[0].Claimed != "" {
		t.Fatalf("a operator that only looked holds no lead: %+v", runs)
	}
}

// A operator that names a lead that is not open on the challenge is told so, and
// holds nothing.
func TestAOperatorThatNamesALeadThatIsNotOpenHoldsNothing(t *testing.T) {
	w := newChoosingFixture(t, func(w *choosingFixture) (string, map[string]any) {
		return "claim_lead", map[string]any{"signal_id": "sig_made_up"}
	}, emptyReport)
	w.sendPlan(t, directionPlan())
	if answer := w.answered(); !strings.Contains(answer, "not an open lead") {
		t.Fatalf("the operator is told the lead is not open: %q", answer)
	}
	runs, _ := w.b.OperatorRunsOf(context.Background(), "c1")
	if len(runs) != 1 || runs[0].Claimed != "" {
		t.Fatalf("the operator holds nothing: %+v", runs)
	}
}

// A lead held by another operator under the same angle cannot be taken: the operator
// is told who works on the leads now, and goes on with another or its own.
func TestALeadHeldByAnotherOperatorIsNotTaken(t *testing.T) {
	w := newChoosingFixture(t, func(w *choosingFixture) (string, map[string]any) {
		return "claim_lead", map[string]any{"signal_id": w.aimed}
	}, emptyReport)
	ctx := context.Background()
	// The plan gives its one operator the angle plan0.
	if ok, err := w.b.ClaimSignalLease(ctx, w.aimed, "op_other", "plan0", time.Minute, time.Now()); err != nil || !ok {
		t.Fatalf("the other operator takes the lead: %v", err)
	}
	w.sendPlan(t, directionPlan())
	if answer := w.answered(); !strings.Contains(answer, "held by another operator") {
		t.Fatalf("the operator is told the lead is taken: %q", answer)
	}
	runs, _ := w.b.OperatorRunsOf(ctx, "c1")
	if len(runs) != 1 || runs[0].Claimed != "" {
		t.Fatalf("the operator holds no lead: %+v", runs)
	}
	// The other operator's lease stands.
	if ok, _ := w.b.ClaimSignalLease(ctx, w.aimed, "op_third", "plan0", time.Minute, time.Now()); ok {
		t.Fatalf("the other operator still holds the lead")
	}
}

// A operator that chooses may open a lead of its own instead of taking one: the
// lead is on the board under its name, and the operator wrote no try at any lead.
func TestAOperatorThatChoosesMayOpenALeadOfItsOwn(t *testing.T) {
	w := newChoosingFixture(t, nil, `{"facts":[],"signals":[{"kind":"vuln_lead","title":"the reset token is predictable","payload":{"where":"/reset"},"priority":4}],"dead_ends":[],"flags":[]}`)
	w.sendPlan(t, directionPlan())
	ctx := context.Background()
	sigs, _ := w.b.ActiveSignals(ctx, "c1", time.Now(), 0.05)
	runs, _ := w.b.OperatorRunsOf(ctx, "c1")
	if len(sigs) != 3 || len(runs) != 1 {
		t.Fatalf("the board holds the two leads and the one opened: %d leads, %d runs", len(sigs), len(runs))
	}
	found := false
	for _, s := range sigs {
		if s.Title == "the reset token is predictable" && s.CreatorOperator == runs[0].ID {
			found = true
		}
	}
	if !found {
		t.Fatalf("the lead the operator opened is on the board under its name: %+v", sigs)
	}
	for _, id := range []string{w.strong, w.aimed} {
		if attempts, _ := w.b.AttemptsOf(ctx, id); len(attempts) != 0 {
			t.Fatalf("the operator tried no lead it did not take: %+v", attempts)
		}
	}
}

// With the autonomy switch off a line that names no lead sends the operator at
// the strongest lead that is free when it leaves, as before, and the operator has
// no tool to choose with.
func TestWithTheAutonomySwitchOffTheOperatorTakesTheStrongestLeadWhenItLeaves(t *testing.T) {
	w := newChoosingFixture(t, func(w *choosingFixture) (string, map[string]any) {
		return "claim_lead", map[string]any{"signal_id": w.aimed}
	}, emptyReport)
	w.sr.SetFeatures(config.Features{})
	w.sendPlan(t, directionPlan())
	runs, _ := w.b.OperatorRunsOf(context.Background(), "c1")
	if len(runs) != 1 || runs[0].Claimed != w.strong {
		t.Fatalf("with the switch off the strongest lead is taken when the operator leaves: %+v", runs)
	}
	if answer := w.answered(); !strings.Contains(answer, "unknown tool") {
		t.Fatalf("with the switch off the operator has no tool to choose with: %q", answer)
	}
}

// A line that names a lead is not changed by the switch: the operator holds that
// lead when it leaves.
func TestALineThatNamesALeadIsSentAtItWhicheverWayTheSwitchStands(t *testing.T) {
	for _, on := range []bool{true, false} {
		w := newChoosingFixture(t, nil, emptyReport)
		if !on {
			w.sr.SetFeatures(config.Features{})
		}
		plan := directionPlan()
		plan.Roles[0].Signal = w.strong
		w.sendPlan(t, plan)
		runs, _ := w.b.OperatorRunsOf(context.Background(), "c1")
		if len(runs) != 1 || runs[0].Claimed != w.strong {
			t.Fatalf("autonomy on=%v: the operator holds the lead the line names: %+v", on, runs)
		}
	}
}

// Several operators work one lead: two lines of a plan may name the same lead,
// and the operators hold it at once, each under its own angle. The board a operator
// leaves with says who is on the lead already and with what approach.
func TestTwoOperatorsOfAPlanHoldOneLeadAtOnce(t *testing.T) {
	// The first operator is held inside its first model call, so it is at work on
	// the lead when the second leaves.
	w := newChoosingFixture(t, nil, emptyReport)
	ctx := context.Background()
	// Another operator is at work on the lead, as the engine writes it down: it
	// holds the lease and its try at the lead is open.
	if ok, err := w.b.ClaimSignalLease(ctx, w.strong, "op_first", "old0", time.Minute, time.Now()); err != nil || !ok {
		t.Fatalf("the other operator takes the lead: %v", err)
	}
	if _, err := w.b.OpenAttempt(ctx, board.Attempt{ChallengeID: "c1", SignalID: w.strong, OperatorID: "op_first", Role: "exploit", Approach: "exploit: union injection", StartedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	// The plan names the same lead on both lines, with two approaches.
	plan := &commander.PlanWithRoles{Plan: board.Plan{ID: "plan_c1_2", Challenge: "c1"}, Roles: []board.PlanRole{
		{Role: "exploit", Count: 1, Focus: "union injection", Goal: "read the users table", Signal: w.strong},
		{Role: "exploit", Count: 1, Focus: "blind injection with sleep", Goal: "read a value without output", Signal: w.strong},
	}}
	w.sendPlan(t, plan)
	// Both operators hold the lead at once, each under its own angle.
	runs, _ := w.b.OperatorRunsOf(ctx, "c1")
	if len(runs) != 2 {
		t.Fatalf("two operators were sent: %+v", runs)
	}
	for _, r := range runs {
		if r.Claimed != w.strong {
			t.Fatalf("both hold the lead the lines name: %+v", runs)
		}
	}
	prompt := w.firstPrompt()
	if !strings.Contains(prompt, "op_first") || !strings.Contains(prompt, "union injection") {
		t.Fatalf("the board the second operator leaves with says who is on the lead and how: %q", prompt)
	}
}

// A operator that holds a lead another operator works on is told, in its mission, who
// that is and with what approach. It holds the lead either because its line
// named it, or because it chose it.
func TestAOperatorOnALeadOthersWorkIsToldTheirApproaches(t *testing.T) {
	w := newChoosingFixture(t, func(w *choosingFixture) (string, map[string]any) {
		return "claim_lead", map[string]any{"signal_id": w.aimed}
	}, emptyReport)
	ctx := context.Background()
	if ok, err := w.b.ClaimSignalLease(ctx, w.aimed, "op_first", "old0", time.Minute, time.Now()); err != nil || !ok {
		t.Fatalf("the other operator takes the lead: %v", err)
	}
	if _, err := w.b.OpenAttempt(ctx, board.Attempt{ChallengeID: "c1", SignalID: w.aimed, OperatorID: "op_first", Role: "exploit", Approach: "exploit: a reflected script in the error parameter", StartedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	w.sendPlan(t, directionPlan())
	runs, _ := w.b.OperatorRunsOf(ctx, "c1")
	if len(runs) != 1 || runs[0].Claimed != w.aimed {
		t.Fatalf("the operator chose the lead the other operator works on: %+v", runs)
	}
	// The operator chose the lead while it worked, so it was not told in its
	// mission; it is told by the tool, and the line of it is in the answer.
	answer := w.answered()
	if !strings.Contains(answer, "op_first") || !strings.Contains(answer, "a reflected script in the error parameter") || !strings.Contains(answer, "differs") {
		t.Fatalf("the operator is told who is on the lead it took and how: %q", answer)
	}
}

// A operator sent to check a conclusion is not sent in a direction to choose a
// lead in: it holds no lead when it leaves, and it is not asked to take one.
// Its mission names the conclusion and says how to report what it finds.
func TestAOperatorSentToCheckAConclusionIsNotAskedToChooseALead(t *testing.T) {
	w := newChoosingFixture(t, func(w *choosingFixture) (string, map[string]any) {
		// The scripted operator would choose a lead if it were asked to.
		return "claim_lead", map[string]any{"signal_id": w.strong}
	}, emptyReport)
	plan := &commander.PlanWithRoles{Plan: board.Plan{ID: "plan_c1_3", Challenge: "c1"}, Roles: []board.PlanRole{
		{Role: "exploit", Count: 1, Focus: "check a conclusion", Goal: `CHECK THE CONCLUSION fact_1 (the login form can be injected — a quote breaks it). Report whether it holds.`},
	}}
	w.sendPlan(t, plan)
	runs, _ := w.b.OperatorRunsOf(context.Background(), "c1")
	if len(runs) != 1 {
		t.Fatalf("one operator, one run: %+v", runs)
	}
	prompt := w.firstPrompt()
	if strings.Contains(prompt, "The plan names no lead: choose the one you work on.") {
		t.Fatalf("a operator sent to check a conclusion is not asked to choose a lead: %q", runs[0].Mission)
	}
	if !strings.Contains(prompt, "CHECK THE CONCLUSION fact_1") {
		t.Fatalf("the mission names the conclusion to check: %q", runs[0].Mission)
	}
	// It checks a conclusion and works no lead: none is held for it.
	if runs[0].Claimed != "" {
		t.Fatalf("a operator sent to check a conclusion holds no lead: %+v", runs[0])
	}
}

// A lead that grew out of a conclusion another operator refuted is no lead to
// work on. A operator that tries to take it is refused and told why, so that it
// takes another; and the list of open leads marks it, so that few operators try.
// Before, such a lead stood on the board like any other, and a operator that chose
// it went by a conclusion that was found not to stand.
func TestALeadThatRestsOnARefutedConclusionIsNotTaken(t *testing.T) {
	w := newChoosingFixture(t, func(w *choosingFixture) (string, map[string]any) {
		return "claim_lead", map[string]any{"signal_id": w.strong}
	}, emptyReport)
	ctx := context.Background()
	// The strong lead grew out of a conclusion, and another operator refuted it.
	art, err := w.b.AddArtifact(ctx, board.Artifact{ChallengeID: "c1", Kind: "command_output", FilePath: t.TempDir() + "/b.log", SHA256: "00", SizeBytes: 1})
	if err != nil {
		t.Fatal(err)
	}
	claim, err := w.b.AddFact(ctx, board.Fact{ChallengeID: "c1", Kind: "vuln", Title: "the login form can be injected", Summary: "a quote breaks it", EvidenceArtifactID: art, CreatorOperator: "op_a"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.b.AddLink(ctx, board.Link{SrcKind: board.RecFact, SrcID: claim, DstKind: board.RecSignal, DstID: w.strong, Kind: board.LinkBasedOn, ChallengeID: "c1"}); err != nil {
		t.Fatal(err)
	}
	v, err := w.b.AddFact(ctx, board.Fact{ChallengeID: "c1", Kind: board.FactKindVerification, Title: board.CheckRefuted + " a quote is escaped by the WAF", Summary: "I sent fifty payloads", EvidenceArtifactID: art, CreatorOperator: "op_b"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.b.AddLink(ctx, board.Link{SrcKind: board.RecFact, SrcID: claim, DstKind: board.RecFact, DstID: v, Kind: board.LinkBasedOn, ChallengeID: "c1"}); err != nil {
		t.Fatal(err)
	}
	w.sendPlan(t, directionPlan())
	answer := w.answered()
	if !strings.Contains(answer, "refuted") || !strings.Contains(answer, w.strong) {
		t.Fatalf("the operator is told that the lead rests on a refuted conclusion:\n%s", answer)
	}
	runs, _ := w.b.OperatorRunsOf(ctx, "c1")
	if len(runs) != 1 || runs[0].Claimed != "" {
		t.Fatalf("the operator holds a lead that rests on a refuted conclusion: %+v", runs)
	}
	// The list of open leads marks it.
	view, err := w.b.RenderCompactBoard(ctx, "c1", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(view, "\n")
	for i, line := range lines {
		if strings.Contains(line, w.strong) && strings.Contains(line, "vuln_lead") {
			if i+1 < len(lines) && strings.Contains(lines[i+1], "rests on a refuted conclusion") {
				return
			}
		}
	}
	t.Fatalf("the board does not mark the lead that rests on a refuted conclusion:\n%s", view)
}
