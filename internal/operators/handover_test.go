package operators

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/llsforset/blacklance/internal/board"
	"github.com/llsforset/blacklance/internal/commander"
	"github.com/llsforset/blacklance/internal/llm"
)

// A operator that ends says where it is stuck and what it advises as the next
// step, so that the operator that takes its place does not begin again.
//
// Before, a operator that ran out of time left facts, leads and dead ends, and
// nothing of what it was in the middle of: the next operator read that a way was
// tried and not how far it got, nor what the operator that tried it thought
// should come next.

// handoverReport is the final report of a operator that is stuck on its lead.
const handoverReport = `{"facts":[],"signals":[],"dead_ends":[],"flags":[],"stuck":"the upload answers 200 but the file never lands in /uploads","next_step":"look where the importer writes the jar: it names the directory in the error page"}`

// TestAStuckOperatorSaysWhereItIsStuckAndWhatToTryNext is that a operator's handover
// reaches the room under its own name.
func TestAStuckOperatorSaysWhereItIsStuckAndWhatToTryNext(t *testing.T) {
	w := newLeadFixture(t, func(string) string { return handoverReport })
	ctx := context.Background()
	w.sr.postHandover(ctx, w.ch, "op_stuck", "exploit", "", handoverReport)
	msgs, err := w.b.MessagesOf(ctx, "c1", 0)
	if err != nil {
		t.Fatal(err)
	}
	var said []board.ChatMessage
	for _, m := range msgs {
		if m.AuthorOperator == "op_stuck" {
			said = append(said, m)
		}
	}
	if len(said) != 1 {
		t.Fatalf("the operator says in the room where it is stuck, once. It said %d things:\n%s", len(said), roomText(msgs))
	}
	for _, want := range []string{"the upload answers 200", "look where the importer writes the jar"} {
		if !strings.Contains(said[0].Body, want) {
			t.Fatalf("the handover does not say %q:\n%s", want, said[0].Body)
		}
	}
	// A report with no handover says nothing.
	w.sr.postHandover(ctx, w.ch, "op_quiet", "exploit", "", `{"facts":[],"signals":[],"dead_ends":[],"flags":[]}`)
	msgs, _ = w.b.MessagesOf(ctx, "c1", 0)
	for _, m := range msgs {
		if m.AuthorOperator == "op_quiet" {
			t.Fatalf("a operator whose report holds no handover says nothing in the room:\n%s", m.Body)
		}
	}
}

// Every operator is told how to hand its work over: the contract of its final
// answer names the two fields and what each is for.
func TestTheContractTellsAOperatorHowToHandItsWorkOver(t *testing.T) {
	for _, takesFlags := range []bool{true, false} {
		prompt := BuildPromptFor(RoleExploit, takesFlags)
		for _, want := range []string{`"stuck"`, `"next_step"`, "takes your place"} {
			if !strings.Contains(prompt, want) {
				t.Errorf("the prompt of a operator names %q (flags=%v)", want, takesFlags)
			}
		}
	}
}

// A operator that ends with a handover in its report says it in the room, as the
// engine runs it: not only when the function is called by hand.
func TestAOperatorThatEndsStuckSaysItInTheRoomAsItEnds(t *testing.T) {
	w := newChoosingFixture(t, func(w *choosingFixture) (string, map[string]any) {
		return "claim_lead", map[string]any{"signal_id": w.aimed}
	}, handoverReport)
	w.sendPlan(t, directionPlan())
	ctx := context.Background()
	msgs, err := w.b.MessagesOf(ctx, "c1", 0)
	if err != nil {
		t.Fatal(err)
	}
	runs, _ := w.b.OperatorRunsOf(ctx, "c1")
	var hand *board.ChatMessage
	for i := range msgs {
		if msgs[i].AuthorOperator == runs[0].ID && strings.Contains(msgs[i].Body, "I am stopping here, stuck") {
			hand = &msgs[i]
		}
	}
	if hand == nil {
		t.Fatalf("the operator that ended stuck says nothing of it in the room:\n%s", roomText(msgs))
	}
	if len(hand.BasedOn) != 1 || hand.BasedOn[0].ID != w.aimed {
		t.Fatalf("the handover rests on the lead the operator held: %+v", hand.BasedOn)
	}
}

// A operator that runs out of time is asked for its last report with the rest:
// where it is stuck and what it advises as the next step. Before, that
// request asked for the facts, the leads, the dead ends and the flag, and a
// operator that was stopped in the middle of its work said nothing of it. The
// runtime carries the sentence (TestTheLastWordsAskedOfAOperatorAreThoseTheRunnerAsks);
// this is that the squad gives it one, as the operator is run.
func TestAOperatorOutOfTimeIsAskedForItsHandover(t *testing.T) {
	var conclude string
	model := httptest.NewServer(http.HandlerFunc(func(wr http.ResponseWriter, r *http.Request) {
		var req struct{ Messages []llm.Message }
		_ = json.NewDecoder(r.Body).Decode(&req)
		wr.Header().Set("Content-Type", "application/json")
		last := req.Messages[len(req.Messages)-1].Content
		if strings.Contains(last, "BUDGET EXHAUSTED") {
			conclude = last
			_ = json.NewEncoder(wr).Encode(reply{Choices: []replyChoice{{Finish: "stop", Msg: replyMsg{Role: "assistant",
				Content: `{"facts":[],"signals":[],"dead_ends":[],"flags":[]}`}}}, Usage: replyUsage{P: 1, C: 1}})
			return
		}
		// The operator spends its time in a command that outlasts it.
		_ = json.NewEncoder(wr).Encode(reply{Choices: []replyChoice{{Finish: "tool_calls", Msg: replyMsg{Role: "assistant", Calls: []replyCall{{
			ID: "c0", Type: "function", Fn: replyFn{Name: "bash", Args: mustJSON(t, map[string]any{"command": "sleep 6"})},
		}}}}}, Usage: replyUsage{P: 1, C: 1}})
	}))
	t.Cleanup(model.Close)
	sr, _, ch := roomRunner(t, model.URL)
	// A small fraction of a operator's time: seconds.
	sr.SetBudgetScale(0.002)
	if err := sr.SpawnForStage(context.Background(), ch, commander.StageDecision{Action: commander.ActionSquad, Tier: "fast"}); err != nil {
		t.Fatal(err)
	}
	idle, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := sr.WaitIdle(idle); err != nil {
		t.Fatalf("the operator did not end: %v", err)
	}
	if conclude == "" {
		t.Fatal("the operator was never asked for its last report")
	}
	for _, want := range []string{`"stuck"`, `"next_step"`, "takes your place"} {
		if !strings.Contains(conclude, want) {
			t.Errorf("the request for the last report does not name %s:\n%s", want, conclude)
		}
	}
}
