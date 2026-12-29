package operators

import (
	"context"
	"encoding/json"
	"fmt"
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

// What the board says while a operator is working. A operator that read a lead is told,
// before its next step and without being stopped in what it was doing, when
// something grows out of that lead: another operator gave up on it, or got
// somewhere from it. Each is handed over once.

// A dead end that rests on the lead a working operator holds reaches it before its
// next model call, while the call it had in hand is not interrupted.
// operatorAtWork is a operator inside its first model call on the lead it holds, with
// what the model was asked since. end lets it go and returns its requests.
type operatorAtWork struct {
	sr       *SquadRunner
	b        *board.Board
	ch       board.Challenge
	lead     string
	requests [][]llm.Message
	mu       sync.Mutex
	release  chan struct{}
	once     sync.Once
}

// startOperatorAtWork launches a operator whose first model call waits until the test
// lets it go. It works two steps, then reports.
func startOperatorAtWork(t *testing.T, change func(*SquadRunner)) *operatorAtWork {
	t.Helper()
	w := &operatorAtWork{release: make(chan struct{})}
	firstCall := make(chan struct{})
	model := httptest.NewServer(http.HandlerFunc(func(wr http.ResponseWriter, r *http.Request) {
		var req struct{ Messages []llm.Message }
		_ = json.NewDecoder(r.Body).Decode(&req)
		w.mu.Lock()
		n := len(w.requests)
		w.requests = append(w.requests, req.Messages)
		w.mu.Unlock()
		if n == 0 {
			close(firstCall)
			<-w.release
		}
		wr.Header().Set("Content-Type", "application/json")
		if n < 2 {
			_ = json.NewEncoder(wr).Encode(reply{
				Choices: []replyChoice{{Finish: "tool_calls", Msg: replyMsg{Role: "assistant", Calls: []replyCall{{
					ID: fmt.Sprintf("c%d", n), Type: "function",
					Fn: replyFn{Name: "read_file", Args: mustJSON(t, map[string]any{"path": "note.txt"})},
				}}}}},
				Usage: replyUsage{P: 10, C: 5},
			})
			return
		}
		_ = json.NewEncoder(wr).Encode(reply{
			Choices: []replyChoice{{Finish: "stop", Msg: replyMsg{Role: "assistant", Content: `{"facts":[],"signals":[],"dead_ends":[],"flags":[]}`}}},
			Usage:   replyUsage{P: 10, C: 5},
		})
	}))
	t.Cleanup(model.Close)
	w.sr, w.b, w.ch = roomRunner(t, model.URL)
	if change != nil {
		change(w.sr)
	}
	ctx := context.Background()
	lead, err := w.b.EmitSignal(ctx, board.Signal{ChallengeID: "c1", Kind: board.SigVulnLead, Title: "sqli in the login form", PriorityBase: 3, CreatorOperator: "scout"})
	if err != nil {
		t.Fatal(err)
	}
	w.lead = lead
	if err := w.sr.SpawnForStage(ctx, w.ch, commander.StageDecision{Action: commander.ActionSquad, Tier: "fast"}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-firstCall:
	case <-time.After(5 * time.Second):
		t.Fatal("the operator never asked the model")
	}
	t.Cleanup(w.letGo)
	return w
}

// giveUpOnTheLead writes a dead end that rests on the lead the operator holds.
func (w *operatorAtWork) giveUpOnTheLead(t *testing.T, reason string) {
	t.Helper()
	dead, err := w.b.RecordDeadEnd(context.Background(), board.DeadEnd{ChallengeID: "c1", Fingerprint: "given-up", Reason: reason, CreatorOperator: "op_other"})
	if err != nil {
		t.Fatal(err)
	}
	if err := w.b.LinkRecords(context.Background(), "c1", board.RecSignal, w.lead, board.RecDead, dead, board.LinkBasedOn, "based_on of dead_end"); err != nil {
		t.Fatal(err)
	}
}

// end lets the operator go on, waits for it to end, and returns what the model was
// asked, in order.
func (w *operatorAtWork) end(t *testing.T) [][]llm.Message {
	t.Helper()
	w.letGo()
	idle, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := w.sr.WaitIdle(idle); err != nil {
		t.Fatalf("the operator did not end: %v", err)
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([][]llm.Message(nil), w.requests...)
}

func (w *operatorAtWork) letGo() { w.once.Do(func() { close(w.release) }) }

// A dead end that rests on the lead a working operator holds reaches it before its
// next model call, while the call it had in hand is not interrupted, and each
// is handed over once.
func TestADeadEndOnTheLeadAWorkingOperatorHoldsReachesItWithoutStoppingIt(t *testing.T) {
	w := startOperatorAtWork(t, nil)
	w.giveUpOnTheLead(t, "WAF blocks the closing comment")
	// The operator is still working, and nothing interrupted it.
	if w.sr.Stats().Active != 1 {
		t.Fatalf("the operator must still be working while the news waits for it")
	}
	requests := w.end(t)
	if len(requests) != 3 {
		t.Fatalf("the operator made three model calls, got %d", len(requests))
	}
	// The news is in the second request, after the tool result of the call that
	// was in flight, as the last user message: the operator finishes what it was
	// doing, reads what the board said, and goes on.
	var where, lastTool = -1, -1
	for i, m := range requests[1] {
		switch {
		case m.Role == "tool":
			lastTool = i
		case m.Role == "user" && strings.Contains(m.Content, "WAF blocks the closing comment"):
			where = i
		}
	}
	if where < 0 {
		t.Fatalf("the dead end on the lead the operator holds must reach it before its next model call:\n%s", texts(requests[1]))
	}
	if lastTool < 0 || where <= lastTool {
		t.Fatalf("the news must stand after the tool result of the call that was in flight, and before the model is asked again:\n%s", texts(requests[1]))
	}
	// The first request, already on its way, cannot hold it.
	for _, m := range requests[0] {
		if strings.Contains(m.Content, "WAF blocks the closing comment") {
			t.Fatal("the news cannot be in a request that was sent before it was written")
		}
	}
	// And it stays in the history, once.
	if n := strings.Count(texts(requests[2]), "WAF blocks the closing comment"); n != 1 {
		t.Fatalf("the third request must carry the news exactly once, it carries it %d times:\n%s", n, texts(requests[2]))
	}
}

// The news carries no flag. What the board holds was written by operators and by
// targets, and a flag that reached a record would be handed from there to
// every operator that read it: it is taken out, as out of everything the board
// renders.
func TestWhatAWorkingOperatorIsToldOfTheBoardCarriesNoFlag(t *testing.T) {
	w := startOperatorAtWork(t, nil)
	w.giveUpOnTheLead(t, "the flag flag{in_a_dead_end_reason_7f3a} is not in this branch")
	requests := w.end(t)
	// A flag in the reason is the one thing that makes the news say it: the
	// rest of the reason must still reach the operator, and the flag must not.
	joined := texts(requests[len(requests)-1])
	if !strings.Contains(joined, "is not in this branch") {
		t.Fatalf("the reason of the dead end reaches the operator:\n%s", joined)
	}
	if strings.Contains(joined, "flag{in_a_dead_end_reason_7f3a}") {
		t.Fatalf("a flag must not reach a operator through the board's news:\n%s", joined)
	}
	if !strings.Contains(joined, "[flag]") {
		t.Fatalf("the flag is taken out and marked as such:\n%s", joined)
	}
}

// With the board-read switch off a working operator is told nothing of the board,
// as it was before.
func TestWithTheBoardReadSwitchOffAWorkingOperatorIsToldNothingOfTheBoard(t *testing.T) {
	w := startOperatorAtWork(t, func(sr *SquadRunner) {
		features := config.DefaultFeatures()
		features.BoardRead = false
		sr.SetFeatures(features)
	})
	w.giveUpOnTheLead(t, "WAF blocks the closing comment")
	requests := w.end(t)
	if texts(requests[len(requests)-1]) == "" || strings.Contains(texts(requests[len(requests)-1]), "[BLACKBOARD.") {
		t.Fatalf("with the switch off no news of the board reaches the operator:\n%s", texts(requests[len(requests)-1]))
	}
}

// What the board says of a operator's own work reaches it before its next step.
// A operator works on a lead that grew out of a conclusion; another operator checks
// that conclusion and refutes it. The working operator is told before its next
// model call, and is told how it concerns its own work: that the lead it
// holds grew out of the conclusion that was refuted. Before, it was told only
// that something rests on something, when anything at all, and went on
// following a lead that rests on nothing.
func TestAWorkingOperatorIsToldWhenTheConclusionUnderItsOwnLeadIsRefuted(t *testing.T) {
	w := startOperatorAtWork(t, nil)
	ctx := context.Background()
	art, err := w.b.AddArtifact(ctx, board.Artifact{ChallengeID: "c1", Kind: "command_output", FilePath: t.TempDir() + "/r.log", SHA256: "00", SizeBytes: 1})
	if err != nil {
		t.Fatal(err)
	}
	claim, err := w.b.AddFact(ctx, board.Fact{ChallengeID: "c1", Kind: "vuln", Title: "the login form can be injected", Summary: "a quote breaks it", EvidenceArtifactID: art, CreatorOperator: "op_a"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.b.AddLink(ctx, board.Link{SrcKind: board.RecFact, SrcID: claim, DstKind: board.RecSignal, DstID: w.lead, Kind: board.LinkBasedOn, ChallengeID: "c1"}); err != nil {
		t.Fatal(err)
	}
	v, err := w.b.AddFact(ctx, board.Fact{ChallengeID: "c1", Kind: board.FactKindVerification, Title: board.CheckRefuted + " a quote is escaped by the WAF", Summary: "I sent fifty payloads", EvidenceArtifactID: art, CreatorOperator: "op_b"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.b.AddLink(ctx, board.Link{SrcKind: board.RecFact, SrcID: claim, DstKind: board.RecFact, DstID: v, Kind: board.LinkBasedOn, ChallengeID: "c1"}); err != nil {
		t.Fatal(err)
	}

	requests := w.end(t)
	if len(requests) != 3 {
		t.Fatalf("the operator made three model calls, got %d", len(requests))
	}
	second := texts(requests[1])
	for _, want := range []string{w.lead, "refuted", "The lead you hold"} {
		if !strings.Contains(second, want) {
			t.Errorf("before its next step the operator is not told %q:\n%s", want, second)
		}
	}
	// It is told once.
	if n := strings.Count(texts(requests[2]), "The lead you hold"); n != 1 {
		t.Errorf("the third request carries the news %d times, it carries it once:\n%s", n, texts(requests[2]))
	}
}
