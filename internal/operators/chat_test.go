package operators

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/llsforset/blacklance/internal/board"
	"github.com/llsforset/blacklance/internal/commander"
	"github.com/llsforset/blacklance/internal/config"
	"github.com/llsforset/blacklance/internal/llm"
	"github.com/llsforset/blacklance/internal/observer"
	"github.com/llsforset/blacklance/internal/rtk"
	"github.com/llsforset/blacklance/internal/runtime"
)

// roomRunner is a squad runner on a board with one classified challenge, the
// way the lifecycle tests build one.
func roomRunner(t *testing.T, llmURL string) (*SquadRunner, *board.Board, board.Challenge) {
	t.Helper()
	ctx := context.Background()
	root := t.TempDir()
	b, err := board.Open(filepath.Join(root, "lance.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = b.Close() })
	profiles := []config.ModelProfile{{ID: "fast", Tier: "fast", Model: "m", BaseURL: llmURL}}
	router := llm.NewRouter(profiles, nil)
	runner := NewSquadRunner(b, router, rtk.NewFilter(b, filepath.Join(root, "artifacts"), 4000), nil, nil, nil, nil, filepath.Join(root, "work"), "", "", 2)
	runner.SetLogf(func(string, ...any) {})
	ch := board.Challenge{ID: "c1", Title: "c1", TargetEndpoints: []string{"http://127.0.0.1:1/"}, Status: board.StatusBlitz,
		Track: board.TrackWeb, Difficulty: board.DiffEasy, BasePoints: 100}
	if err := b.UpsertChallenge(ctx, ch); err != nil {
		t.Fatal(err)
	}
	return runner, b, ch
}

// call runs one tool the way the kernel would.
func call(t *testing.T, tool interface {
	Execute(context.Context, string) (string, error)
}, args map[string]any) string {
	t.Helper()
	raw, _ := json.Marshal(args)
	out, err := tool.Execute(context.Background(), string(raw))
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	return out
}

// A operator posts a finding with the record it rests on, reads the room back, and
// the same line is refused a second time.
func TestRoomToolsPostReadAndRefuseDuplicates(t *testing.T) {
	_, b, _ := roomRunner(t, "")
	ctx := context.Background()
	art, err := b.AddArtifact(ctx, board.Artifact{ChallengeID: "c1", Kind: "command_output", FilePath: filepath.Join(t.TempDir(), "a.log"), SHA256: "00", SizeBytes: 1})
	if err != nil {
		t.Fatal(err)
	}
	fact, err := b.AddFact(ctx, board.Fact{ChallengeID: "c1", Kind: "endpoint", Title: "/admin", Summary: "s", EvidenceArtifactID: art, CreatorOperator: "op_a"})
	if err != nil {
		t.Fatal(err)
	}
	send := &chatSendTool{board: b, challenge: "c1", operatorID: "op_a", role: "exploit"}
	read := &chatReadTool{board: b, challenge: "c1", operatorID: "op_b"}

	first := call(t, send, map[string]any{"kind": "finding", "body": "The login form builds SQL from the username.", "based_on": []string{fact}})
	if !strings.Contains(first, "c1#1") {
		t.Fatalf("the first message of a room is #1, got %q", first)
	}
	again := call(t, send, map[string]any{"kind": "finding", "body": "the  LOGIN form builds sql from the username"})
	if !strings.Contains(again, "already posted") {
		t.Fatalf("the same words must be refused as a duplicate, got %q", again)
	}
	// An id that is not a record of this challenge is dropped and said so.
	other := call(t, send, map[string]any{"kind": "note", "body": "Trying the header next.", "based_on": []string{"fact_made_up"}})
	if !strings.Contains(other, "Not linked") || !strings.Contains(other, "fact_made_up") {
		t.Fatalf("a reference to a record that is not there must be said, got %q", other)
	}
	if out := call(t, read, map[string]any{}); !strings.Contains(out, "c1#1") || !strings.Contains(out, "/admin") || !strings.Contains(out, "exploit op_a") {
		t.Fatalf("chat_read must show the message and the record it rests on:\n%s", out)
	}
	links, _ := b.ListLinks(ctx, "c1")
	var linked bool
	for _, l := range links {
		if l.Kind == board.LinkBasedOn && l.SrcID == fact && l.DstKind == board.RecChat {
			linked = true
		}
	}
	if !linked {
		t.Fatalf("the message must be linked to the record it rests on: %+v", links)
	}
}

// The global room is read by every operator on every challenge, so it keeps one
// kind of message: a tip that is true wherever a operator works. A finding, a dead
// end, a help request or an answer belongs to one challenge and is refused
// there. The same tip is refused a second time, whoever posts it.
func TestTheGlobalRoomKeepsOnlyAGeneralTip(t *testing.T) {
	_, b, _ := roomRunner(t, "")
	ctx := context.Background()
	a := &chatSendTool{board: b, challenge: "c1", operatorID: "op_a", role: "scout"}
	tip := "The platform closes every shell after five minutes: keep each payload short."
	out := call(t, a, map[string]any{"kind": "note", "body": tip, "channel": "global"})
	if !strings.Contains(out, "global#1") {
		t.Fatalf("a general tip goes to the global room as its first line, got %q", out)
	}
	msgs, _ := b.MessagesOf(ctx, board.GlobalChannel, 0)
	if len(msgs) != 1 || msgs[0].AuthorOperator != "op_a" || msgs[0].Kind != board.MsgNote {
		t.Fatalf("the global room holds the operator's tip under its own name: %+v", msgs)
	}
	// The same words from another operator are refused: a operator reads a tip once.
	other := &chatSendTool{board: b, challenge: "c1", operatorID: "op_b", role: "exploit"}
	if out := call(t, other, map[string]any{"kind": "note", "body": "the platform closes every SHELL after five minutes keep each payload short", "channel": "global"}); !strings.Contains(out, "already posted") {
		t.Fatalf("the same tip is refused whoever posts it, got %q", out)
	}
	for name, args := range map[string]map[string]any{
		"a finding":      {"kind": "finding", "body": "The login form builds SQL from the username.", "channel": "global"},
		"a help request": {"kind": "help", "body": "How do I get past the WAF?", "channel": "global"},
		"an answer":      {"kind": "reply", "body": "Try the header.", "channel": "global", "reply_to": "msg_x"},
	} {
		if out := call(t, a, args); !strings.Contains(out, "belongs to this challenge") && !strings.Contains(out, "belongs to the room") {
			t.Errorf("%s must be refused in the global room, got %q", name, out)
		}
	}
	if out := call(t, a, map[string]any{"kind": "note", "body": "A tip.", "channel": "elsewhere"}); !strings.Contains(out, "unknown channel") {
		t.Errorf("a channel that is no room must be refused, got %q", out)
	}
	if msgs, _ := b.MessagesOf(ctx, board.GlobalChannel, 0); len(msgs) != 1 {
		t.Fatalf("only the tip reached the global room: %+v", msgs)
	}
	// A challenge room is untouched by a global line, and the other way round.
	if msgs, _ := b.MessagesOf(ctx, "c1", 0); len(msgs) != 0 {
		t.Fatalf("a global tip is not a line of a challenge's room: %+v", msgs)
	}
	// A operator of another challenge reads the tip in its inbox.
	inbox := testInbox(&SquadRunner{board: b}, "op_far", "c2", "", "")
	if out := inbox(); !strings.Contains(out, "global#1") || !strings.Contains(out, tip) {
		t.Fatalf("a operator on any challenge is handed a tip of the global room, got:\n%s", out)
	}
}

// A operator that is going in circles is asked for in the room under its own name,
// so an answer is handed to it; the request carries what it kept doing and no
// flag, and the same request is not posted twice.
func testInbox(sr *SquadRunner, operatorID, challengeID, role, lane string) func() string {
	fn := sr.inboxForWithAck(operatorID, challengeID, role, lane)
	return func() string {
		text, ack := fn()
		if ack != nil {
			ack()
		}
		return text
	}
}

func TestARoomIsAskedForALoopingOperator(t *testing.T) {
	runner, b, _ := roomRunner(t, "")
	ctx := context.Background()
	runner.askRoomFor(ctx, "c1", "op_loop", RoleExploit, `the same call was repeated 4 times without progress`)
	msgs, err := b.MessagesOf(ctx, "c1", 0)
	if err != nil || len(msgs) != 1 {
		t.Fatalf("one help request must be in the room: %v %+v", err, msgs)
	}
	m := msgs[0]
	if m.AuthorOperator != "op_loop" || m.AuthorRole != "exploit" || m.Kind != board.MsgHelp || !strings.Contains(m.Body, "repeated 4 times") || !strings.Contains(m.Body, "posted by the observer") {
		t.Fatalf("the request is the looping operator's own and says why it was posted: %+v", m)
	}
	open, _ := b.HelpRequests(ctx, board.HelpOpen)
	if len(open) != 1 || open[0].OperatorID != "op_loop" {
		t.Fatalf("the request stands open under the operator that asked: %+v", open)
	}
	// An answer reaches the looping operator, and nobody else, as an answer.
	helper := &chatSendTool{board: b, challenge: "c1", operatorID: "op_help", role: "scout"}
	call(t, helper, map[string]any{"kind": "reply", "body": "That path needs the cookie set first.", "reply_to": m.ID})
	inbox := testInbox(runner, "op_loop", "c1", "", "")
	if out := inbox(); !strings.Contains(out, "ANSWER TO YOUR REQUEST") || !strings.Contains(out, "cookie set first") {
		t.Fatalf("the looping operator is handed the answer first, got:\n%s", out)
	}
	// The same request again is not posted twice.
	runner.askRoomFor(ctx, "c1", "op_loop", RoleExploit, `the same call was repeated 4 times without progress`)
	if msgs, _ := b.MessagesOf(ctx, "c1", 0); len(msgs) != 2 {
		t.Fatalf("the same request is not posted twice: %+v", msgs)
	}
	// A reason that carries a flag is not posted: the room never carries one.
	runner.askRoomFor(ctx, "c1", "op_loop2", RoleExploit, `repeated flag{loop_tip_never_shown_9}`)
	if msgs, _ := b.MessagesOf(ctx, "c1", 0); len(msgs) != 2 {
		t.Fatalf("a request with a flag in it is not posted: %+v", msgs)
	}
}

// A operator that talks a lot does not fill the rooms: past maxNotes findings and
// notes in one run, the next is refused and pointed at the final report. A help
// request and an answer are not counted, whatever came before them.
func TestATalkativeOperatorIsCutOffAfterAFewNotes(t *testing.T) {
	_, b, _ := roomRunner(t, "")
	said := new(int)
	send := &chatSendTool{board: b, challenge: "c1", operatorID: "op_a", role: "exploit", said: said}
	// Ten notes are allowed, and the eleventh is not.
	const allowed = 10
	for i := 0; i < allowed; i++ {
		if out := call(t, send, map[string]any{"kind": "finding", "body": fmt.Sprintf("Finding number %d of the run.", i)}); !strings.Contains(out, "posted as") {
			t.Fatalf("note %d must be posted, got %q", i, out)
		}
	}
	oneMore := call(t, send, map[string]any{"kind": "note", "body": "And another thing about the endpoint."})
	if !strings.Contains(oneMore, "already said") || !strings.Contains(oneMore, "final report") {
		t.Fatalf("a note past the limit must be refused and point at the final report, got %q", oneMore)
	}
	if out := call(t, send, map[string]any{"kind": "help", "body": "Stuck on the upload: how do I get past the size check?"}); !strings.Contains(out, "posted as") {
		t.Fatalf("a help request is never cut off, got %q", out)
	}
	var last string
	msgs, _ := b.MessagesOf(context.Background(), "c1", 0)
	for _, m := range msgs {
		if m.Kind == board.MsgHelp {
			last = m.ID
		}
	}
	if out := call(t, send, map[string]any{"kind": "reply", "body": "Try a smaller file first.", "reply_to": last}); !strings.Contains(out, "posted as") {
		t.Fatalf("an answer is never cut off, got %q", out)
	}
	if msgs, _ := b.MessagesOf(context.Background(), "c1", 0); len(msgs) != allowed+2 {
		t.Fatalf("the room holds the notes that were allowed, the request and the answer: %+v", msgs)
	}
	// A tool built without the counter, as the tests build one, is not cut off.
	free := &chatSendTool{board: b, challenge: "c1", operatorID: "op_b", role: "scout"}
	for i := 0; i < allowed+2; i++ {
		if out := call(t, free, map[string]any{"kind": "note", "body": fmt.Sprintf("Note %d of a operator with no counter.", i)}); !strings.Contains(out, "posted as") {
			t.Fatalf("a tool without a counter is not cut off, note %d: %q", i, out)
		}
	}
}

// A flag never reaches the room: the room is handed to every operator on the
// challenge, so a flag in it would be submitted from an artifact that is not
// the finder's.
func TestRoomRefusesAFlag(t *testing.T) {
	_, b, _ := roomRunner(t, "")
	send := &chatSendTool{board: b, challenge: "c1", operatorID: "op_a", role: "exploit"}
	out := call(t, send, map[string]any{"kind": "finding", "body": "got it: flag{room_must_not_carry_1}"})
	if !strings.Contains(out, "submit_flag") {
		t.Fatalf("a message that carries a flag must be refused and point at submit_flag, got %q", out)
	}
	if msgs, _ := b.MessagesOf(context.Background(), "c1", 0); len(msgs) != 0 {
		t.Fatalf("nothing may reach the room: %+v", msgs)
	}
	// The word alone is not a flag.
	if out := call(t, send, map[string]any{"kind": "finding", "body": "The flag is probably in the admin panel."}); strings.Contains(out, "carries a flag") {
		t.Fatalf("a sentence about flags is not a flag: %q", out)
	}
}

// A help request and its answer: the request is open, the answer closes it and
// is handed to the operator that asked by its inbox, and nobody else gets it as an
// answer.
func TestHelpRequestIsAnsweredIntoTheAskingOperatorsInbox(t *testing.T) {
	runner, b, _ := roomRunner(t, "")
	ctx := context.Background()
	asker := &chatSendTool{board: b, challenge: "c1", operatorID: "op_ask", role: "exploit"}
	helper := &chatSendTool{board: b, challenge: "c1", operatorID: "op_help", role: "scout"}
	inbox := testInbox(runner, "op_ask", "c1", "", "")

	asked := call(t, asker, map[string]any{"kind": "help", "body": "The payload is blocked at /login. What else should I try?"})
	if !strings.Contains(asked, "posted as") {
		t.Fatalf("the help request must be posted: %q", asked)
	}
	// The operator that asked does not get its own line back.
	if inbox() != "" {
		t.Fatal("a operator is not handed its own message")
	}
	open, _ := b.HelpRequests(ctx, board.HelpOpen)
	if len(open) != 1 {
		t.Fatalf("the request must be open: %+v", open)
	}
	// Another operator is handed the request.
	other := testInbox(runner, "op_other", "c1", "", "")
	if out := other(); !strings.Contains(out, "(help request)") || !strings.Contains(out, "exploit op_ask") {
		t.Fatalf("another operator must be handed the help request: %q", out)
	}
	msgs, _ := b.MessagesOf(ctx, "c1", 0)
	answered := call(t, helper, map[string]any{"kind": "reply", "body": "Try the username field with a quote.", "reply_to": msgs[0].ID})
	if !strings.Contains(answered, "posted as") {
		t.Fatalf("the reply must be posted: %q", answered)
	}
	// The reply is the one thing the asking operator is waiting for: it comes first
	// and is marked out.
	out := inbox()
	if !strings.HasPrefix(out, "[DISCUSSION ROOM.") || !strings.Contains(out, "ANSWER TO YOUR REQUEST") || !strings.Contains(out, "scout op_help") {
		t.Fatalf("the answer must be handed to the operator that asked, marked out: %q", out)
	}
	if inbox() != "" {
		t.Fatal("a message is handed over once")
	}
	answeredList, _ := b.HelpRequests(ctx, board.HelpAnswered)
	if len(answeredList) != 1 {
		t.Fatalf("the request must be answered: %+v", answeredList)
	}
	// When the asking operator leaves, its request is closed.
	if err := b.CloseHelpOf(ctx, "op_ask"); err != nil {
		t.Fatal(err)
	}
	if open, _ = b.HelpRequests(ctx, board.HelpOpen); len(open) != 0 {
		t.Fatalf("the request must be closed: %+v", open)
	}
}

// A working operator is handed what the room said while it works. The line arrives
// before its next model call, the operator is not interrupted in what it was doing,
// and the line is handed over once.
func TestRoomReachesAWorkingOperatorWithoutStoppingIt(t *testing.T) {
	// The model keeps every request it is asked, in order. Its first answer
	// waits until the test has had a chance to post into the room, so the
	// line lands between two model calls of a operator that is still working.
	var mu sync.Mutex
	var requests [][]llm.Message
	firstCall := make(chan struct{})
	release := make(chan struct{})
	var released sync.Once
	defer releaseOnce(&released, release)
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Messages []llm.Message }
		_ = json.NewDecoder(r.Body).Decode(&req)
		mu.Lock()
		n := len(requests)
		requests = append(requests, req.Messages)
		mu.Unlock()
		if n == 0 {
			close(firstCall)
			<-release
		}
		w.Header().Set("Content-Type", "application/json")
		if n < 3 {
			_ = json.NewEncoder(w).Encode(reply{
				Choices: []replyChoice{{Finish: "tool_calls", Msg: replyMsg{Role: "assistant", Calls: []replyCall{{
					ID: fmt.Sprintf("c%d", n), Type: "function",
					Fn: replyFn{Name: "read_file", Args: mustJSON(t, map[string]any{"path": "note.txt"})},
				}}}}},
				Usage: replyUsage{P: 10, C: 5},
			})
			return
		}
		_ = json.NewEncoder(w).Encode(reply{
			Choices: []replyChoice{{Finish: "stop", Msg: replyMsg{Role: "assistant", Content: `{"facts":[],"signals":[],"dead_ends":[],"flags":[]}`}}},
			Usage:   replyUsage{P: 10, C: 5},
		})
	}))
	defer model.Close()
	runner, b, ch := roomRunner(t, model.URL)
	ctx := context.Background()
	if err := runner.SpawnForStage(ctx, ch, commander.StageDecision{Action: commander.ActionBlitz, Tier: "fast"}); err != nil {
		t.Fatal(err)
	}
	// The operator is inside its first model call. Another operator speaks now; the line
	// must reach this operator before its second call.
	select {
	case <-firstCall:
	case <-time.After(5 * time.Second):
		t.Fatal("the operator never asked the model")
	}
	helper := &chatSendTool{board: b, challenge: "c1", operatorID: "op_helper", role: "scout"}
	if out := call(t, helper, map[string]any{"kind": "finding", "body": "The admin panel is at /admin, not /panel."}); !strings.Contains(out, "posted as") {
		t.Fatalf("the helper's line must be posted: %q", out)
	}
	// The operator is still working, and nothing interrupted it: no steer, no cancel.
	if runner.Stats().Active != 1 {
		t.Fatalf("the operator must still be working while the line waits for it")
	}
	releaseOnce(&released, release)
	idle, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := runner.WaitIdle(idle); err != nil {
		t.Fatalf("the operator did not end: %v", err)
	}
	// How the operator ended, from the row the engine wrote for it.
	runs, _ := b.OperatorRunsOf(ctx, "c1")
	// The operator made four model calls: three with a tool call, then the report.
	if len(requests) != 4 {
		t.Fatalf("four model calls expected, got %d (runs %+v)", len(requests), runs)
	}
	mu.Lock()
	defer mu.Unlock()
	// The line was not in the first request, which was already on its way.
	for _, m := range requests[0] {
		if strings.Contains(m.Content, "The admin panel is at /admin") {
			t.Fatal("the line cannot be in a request that was sent before it was posted")
		}
	}
	// It is in the second request, after the tool result of the call that was
	// in flight and as the last user message: the operator finishes what it was
	// doing, then reads what the room said, and goes on.
	var where = -1
	for i, m := range requests[1] {
		if m.Role == "user" && strings.Contains(m.Content, "The admin panel is at /admin") {
			where = i
		}
	}
	if where < 0 {
		t.Fatalf("the line must reach the operator before its second model call:\n%s", texts(requests[1]))
	}
	var lastTool = -1
	for i, m := range requests[1] {
		if m.Role == "tool" {
			lastTool = i
		}
	}
	if lastTool < 0 || where <= lastTool {
		t.Fatalf("the inbox text must stand after the tool result of the call that was in flight, and before the model is asked again:\n%s", texts(requests[1]))
	}
	if n := countRole(requests[1], "user") - countRole(requests[0], "user"); n != 1 {
		t.Fatalf("exactly one user message must have been added to the history, %d were", n)
	}
	// And it stays in the history, once.
	for n := 2; n < 4; n++ {
		if count := strings.Count(texts(requests[n]), "The admin panel is at /admin"); count != 1 {
			t.Fatalf("request %d must carry the line exactly once, it carries it %d times", n+1, count)
		}
	}
}

// The whole of it, as a run goes: a operator loops, the observer has the room asked
// for it under its name, and another operator that is working on the challenge is
// handed the request before its next step. Nobody waits for anybody: the
// working operator finishes the call it had in flight, then reads the request.
func TestALoopingOperatorIsAskedForAndAWorkingOperatorReadsIt(t *testing.T) {
	var mu sync.Mutex
	var requests [][]llm.Message
	firstCall := make(chan struct{})
	release := make(chan struct{})
	var released sync.Once
	defer releaseOnce(&released, release)
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Messages []llm.Message }
		_ = json.NewDecoder(r.Body).Decode(&req)
		mu.Lock()
		n := len(requests)
		requests = append(requests, req.Messages)
		mu.Unlock()
		if n == 0 {
			close(firstCall)
			<-release
		}
		w.Header().Set("Content-Type", "application/json")
		if n < 2 {
			_ = json.NewEncoder(w).Encode(reply{
				Choices: []replyChoice{{Finish: "tool_calls", Msg: replyMsg{Role: "assistant", Calls: []replyCall{{
					ID: fmt.Sprintf("c%d", n), Type: "function",
					Fn: replyFn{Name: "read_file", Args: mustJSON(t, map[string]any{"path": "note.txt"})},
				}}}}},
				Usage: replyUsage{P: 10, C: 5},
			})
			return
		}
		_ = json.NewEncoder(w).Encode(reply{
			Choices: []replyChoice{{Finish: "stop", Msg: replyMsg{Role: "assistant", Content: `{"facts":[],"signals":[],"dead_ends":[],"flags":[]}`}}},
			Usage:   replyUsage{P: 10, C: 5},
		})
	}))
	defer model.Close()
	runner, b, ch := roomRunner(t, model.URL)
	ctx := context.Background()
	// The working operator, with the observer off: this test is about the room.
	if err := runner.SpawnForStage(ctx, ch, commander.StageDecision{Action: commander.ActionBlitz, Tier: "fast"}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-firstCall:
	case <-time.After(5 * time.Second):
		t.Fatal("the working operator never asked the model")
	}
	// Another operator of the same challenge is going in circles: the observer's
	// second strike asks the room for it.
	obs := observer.New(nil, b)
	loop := make([]runtime.TraceEvent, 0, 4)
	for i := 0; i < 4; i++ {
		loop = append(loop, runtime.TraceEvent{Turn: i + 1, ToolName: "bash", Arguments: `{"command":"curl -s http://127.0.0.1:1/?id=1"}`})
	}
	if d := obs.Inspect(ctx, ch.ID, "op_loop", observer.OperatorView{Ran: time.Minute, Trace: loop}); d.Action != "steer" {
		t.Fatalf("the first strike steers, got %+v", d)
	}
	dec := obs.Inspect(ctx, ch.ID, "op_loop", observer.OperatorView{Ran: time.Minute, Trace: loop})
	if dec.Action != "ask" {
		t.Fatalf("the second strike asks the room, got %+v", dec)
	}
	runner.askRoomFor(ctx, ch.ID, "op_loop", RoleExploit, dec.Reason)

	releaseOnce(&released, release)
	idle, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := runner.WaitIdle(idle); err != nil {
		t.Fatalf("the working operator did not end: %v", err)
	}
	// The room holds the request, open, under the name of the looping operator.
	open, _ := b.HelpRequests(ctx, board.HelpOpen)
	if len(open) != 1 || open[0].OperatorID != "op_loop" || open[0].Channel != ch.ID {
		t.Fatalf("one request stands open for the looping operator: %+v", open)
	}
	mu.Lock()
	defer mu.Unlock()
	// The working operator reads it before its second model call, marked as a request.
	if len(requests) < 2 {
		t.Fatalf("the working operator made too few model calls: %d", len(requests))
	}
	if !strings.Contains(texts(requests[1]), "help request") || !strings.Contains(texts(requests[1]), "HELP REQUEST (posted by the observer for op_loop)") {
		t.Fatalf("the working operator must be handed the request before its next step:\n%s", texts(requests[1]))
	}
	// It was handed once.
	if n := strings.Count(texts(requests[len(requests)-1]), "posted by the observer for op_loop"); n != 1 {
		t.Fatalf("the request reaches the working operator exactly once, it reached it %d times", n)
	}
}

// The runner's own hand: a operator that repeats one call is steered as soon as
// the window of the rules about repeats holds three of it, asked for in the
// room the next time it repeats, under its own name, and told to work on
// something else meanwhile. The observer never asks a model here, so what it
// decides comes from the repetition alone.
//
// The observer is asked after each turn now, and not every fourth, so a operator
// that repeats itself is dealt with in its first turns: it used to be steered
// at its fourth turn and asked for at its eighth.
func TestTheRunnerAsksTheRoomForAOperatorThatLoops(t *testing.T) {
	var mu sync.Mutex
	var requests [][]llm.Message
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Messages []llm.Message }
		_ = json.NewDecoder(r.Body).Decode(&req)
		mu.Lock()
		n := len(requests)
		requests = append(requests, req.Messages)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		// The same call, every turn, until the observer steps in.
		if n < 4 {
			_ = json.NewEncoder(w).Encode(reply{
				Choices: []replyChoice{{Finish: "tool_calls", Msg: replyMsg{Role: "assistant", Calls: []replyCall{{
					ID: fmt.Sprintf("c%d", n), Type: "function",
					Fn: replyFn{Name: "bash", Args: mustJSON(t, map[string]any{"command": "true"})},
				}}}}},
				Usage: replyUsage{P: 10, C: 5},
			})
			return
		}
		// It was told to change course, and does: a different call from here.
		if n < 9 {
			_ = json.NewEncoder(w).Encode(reply{
				Choices: []replyChoice{{Finish: "tool_calls", Msg: replyMsg{Role: "assistant", Calls: []replyCall{{
					ID: fmt.Sprintf("c%d", n), Type: "function",
					Fn: replyFn{Name: "bash", Args: mustJSON(t, map[string]any{"command": fmt.Sprintf("echo changed-%d", n)})},
				}}}}},
				Usage: replyUsage{P: 10, C: 5},
			})
			return
		}
		_ = json.NewEncoder(w).Encode(reply{
			Choices: []replyChoice{{Finish: "stop", Msg: replyMsg{Role: "assistant", Content: `{"facts":[],"signals":[],"dead_ends":[],"flags":[]}`}}},
			Usage:   replyUsage{P: 10, C: 5},
		})
	}))
	defer model.Close()
	root := t.TempDir()
	b, err := board.Open(filepath.Join(root, "lance.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = b.Close() })
	profiles := []config.ModelProfile{{ID: "fast", Tier: "fast", Model: "m", BaseURL: model.URL}}
	router := llm.NewRouter(profiles, nil)
	obs := observer.New(nil, b)
	runner := NewSquadRunner(b, router, rtk.NewFilter(b, filepath.Join(root, "artifacts"), 4000), obs, nil, nil, nil, filepath.Join(root, "work"), "", "", 2)
	runner.SetLogf(func(string, ...any) {})
	ch := board.Challenge{ID: "c1", Title: "c1", TargetEndpoints: []string{"http://127.0.0.1:1/"}, Status: board.StatusBlitz,
		Track: board.TrackWeb, Difficulty: board.DiffEasy, BasePoints: 100}
	if err := b.UpsertChallenge(context.Background(), ch); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := runner.SpawnForStage(ctx, ch, commander.StageDecision{Action: commander.ActionBlitz, Tier: "fast"}); err != nil {
		t.Fatal(err)
	}
	if err := runner.WaitIdle(ctx); err != nil {
		t.Fatalf("the operator did not end: %v", err)
	}
	// The room was asked for this operator, once, and nobody killed it before that.
	runs, _ := b.OperatorRunsOf(ctx, "c1")
	if len(runs) != 1 {
		t.Fatalf("one operator ran: %+v", runs)
	}
	msgs, _ := b.MessagesOf(ctx, "c1", 0)
	var asks int
	for _, m := range msgs {
		if m.Kind == board.MsgHelp && m.AuthorOperator == runs[0].ID && strings.Contains(m.Body, "posted by the observer") {
			asks++
		}
	}
	if asks != 1 {
		t.Fatalf("the runner must ask the room for the looping operator exactly once, it asked %d times (room %+v)", asks, msgs)
	}
	if steers, kills := obs.Stats(); steers != 1 || obs.Asks() != 1 || kills != 0 {
		t.Fatalf("one steer, one ask and no kill are expected: steers %d asks %d kills %d", steers, obs.Asks(), kills)
	}
	// The operator was told what happened to its request, as a steer, and went on
	// working: it was not stopped.
	mu.Lock()
	defer mu.Unlock()
	if len(requests) < 10 {
		t.Fatalf("the operator must go on working after the room was asked for it, it made %d model calls", len(requests))
	}
	// The steer reached the operator: at least one request carries the words of
	// the steer alone, which the help request does not carry.
	var told int
	for _, ms := range requests {
		if strings.Contains(texts(ms), "Read the result you already have, change the approach") {
			told++
		}
	}
	if told == 0 {
		t.Fatalf("the looping operator was never told to change course:\n%s", texts(requests[len(requests)-1]))
	}
}

// reply and what follows are the chat completion protocol as a test model
// speaks it: small named structs, so the encoder does the escaping.
type reply struct {
	Choices []replyChoice `json:"choices"`
	Usage   replyUsage    `json:"usage"`
}

type replyChoice struct {
	Finish string   `json:"finish_reason"`
	Msg    replyMsg `json:"message"`
}

type replyMsg struct {
	Role    string      `json:"role"`
	Content string      `json:"content,omitempty"`
	Calls   []replyCall `json:"tool_calls,omitempty"`
}

type replyCall struct {
	ID   string  `json:"id"`
	Type string  `json:"type"`
	Fn   replyFn `json:"function"`
}

type replyFn struct {
	Name string `json:"name"`
	Args string `json:"arguments"`
}

type replyUsage struct {
	P int `json:"prompt_tokens"`
	C int `json:"completion_tokens"`
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func countRole(msgs []llm.Message, role string) int {
	n := 0
	for _, m := range msgs {
		if m.Role == role {
			n++
		}
	}
	return n
}

// texts is every message of a request, one per line, for a failure message.
func texts(msgs []llm.Message) string {
	var sb strings.Builder
	for _, m := range msgs {
		fmt.Fprintf(&sb, "%s: %s\n", m.Role, m.Content)
	}
	return sb.String()
}

func releaseOnce(once *sync.Once, ch chan struct{}) { once.Do(func() { close(ch) }) }

// planRunner is a squad runner whose model answers at once with an empty
// report, so every operator ends without putting anything on the board. It keeps
// the mission of each operator it is asked for.
func planRunner(t *testing.T) (*SquadRunner, *board.Board, board.Challenge) {
	t.Helper()
	llmSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"{\"facts\":[],\"signals\":[],\"dead_ends\":[],\"flags\":[]}"},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":5}}`))
	}))
	t.Cleanup(llmSrv.Close)
	return roomRunner(t, llmSrv.URL)
}

func waitOperators(t *testing.T, sr *SquadRunner, n int) []board.OperatorRun {
	t.Helper()
	ctx := context.Background()
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		if sr.Stats().Done >= n && sr.RunningOperators("c1") == 0 {
			runs, _ := sr.board.OperatorRunsOf(ctx, "c1")
			if len(runs) >= n {
				return runs
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	runs, _ := sr.board.OperatorRunsOf(ctx, "c1")
	t.Fatalf("%d operators should have ended, %d did: %+v", n, sr.Stats().Done, runs)
	return nil
}

// A squad stage launches the operators of the plan in force: each one with the role
// of its line, holding the signal of its line, told what the plan asks of it.
// The claim is written in the run, and it outlives the lease.
func TestASquadStageLaunchesTheOperatorsOfThePlan(t *testing.T) {
	sr, b, ch := planRunner(t)
	ctx := context.Background()
	s1, err := b.EmitSignal(ctx, board.Signal{ChallengeID: "c1", Kind: board.SigVulnLead, Title: "sqli in /login", PriorityBase: 4, CreatorOperator: "scout"})
	if err != nil {
		t.Fatal(err)
	}
	s2, err := b.EmitSignal(ctx, board.Signal{ChallengeID: "c1", Kind: board.SigCredential, Title: "ssh key in the repo", PriorityBase: 3, CreatorOperator: "scout"})
	if err != nil {
		t.Fatal(err)
	}
	// The plan the commander stored for this challenge: an exploit operator at the
	// injection and a pivot operator at the credential.
	if err := b.SavePlan(ctx, board.Plan{ID: "plan_1", Challenge: "c1", Action: "squad", Tier: "code", Source: "model", Rationale: "two leads", CreatedAt: 1},
		[]board.PlanRole{
			{Role: "exploit", Count: 1, Goal: "prove the injection in the username field", Signal: s1},
			{Role: "pivot", Count: 1, Goal: "use the key on the internal host", Signal: s2},
		}); err != nil {
		t.Fatal(err)
	}
	// The decision carries no plan of its own: the stage follows the latest one.
	if err := sr.SpawnForStage(ctx, ch, commander.StageDecision{Action: commander.ActionSquad, Tier: "code"}); err != nil {
		t.Fatal(err)
	}
	runs := waitOperators(t, sr, 2)
	byRole := map[string]board.OperatorRun{}
	for _, r := range runs {
		byRole[r.Role] = r
	}
	if len(runs) != 2 || byRole["exploit"].Claimed != s1 || byRole["pivot"].Claimed != s2 {
		t.Fatalf("one operator per line, each holding the signal of its line: %+v", runs)
	}
	if m := byRole["exploit"].Mission; !strings.Contains(m, "prove the injection") || !strings.Contains(m, "sends you at this signal") {
		t.Fatalf("the operator must be told what the plan asks of it: %q", m)
	}
	if m := byRole["pivot"].Mission; !strings.Contains(m, "internal host") {
		t.Fatalf("the pivot operator must be told its goal: %q", m)
	}
	// The lease is gone once the operators ended; the claim on the run stays.
	for _, id := range []string{s1, s2} {
		var n int
		_ = b.DB().QueryRowContext(ctx, `SELECT COUNT(*) FROM signal_leases WHERE signal_id = ?`, id).Scan(&n)
		if n != 0 {
			t.Fatalf("no lease may outlive its operator: signal %s has %d", id, n)
		}
	}
}

// The signal a plan names may be held by a operator of an earlier plan. The new
// operator then holds the strongest lead that is free and is told both: which
// signal it holds, and what it was sent for.
func TestAPlanOperatorWhoseSignalIsTakenHoldsAFreeOne(t *testing.T) {
	sr, b, ch := planRunner(t)
	ctx := context.Background()
	s1, _ := b.EmitSignal(ctx, board.Signal{ChallengeID: "c1", Kind: board.SigVulnLead, Title: "sqli in /login", PriorityBase: 4, CreatorOperator: "scout"})
	s2, _ := b.EmitSignal(ctx, board.Signal{ChallengeID: "c1", Kind: board.SigVulnLead, Title: "upload takes a jar", PriorityBase: 3, CreatorOperator: "scout"})
	// A operator of the plan before still holds the named signal under the same angle.
	if ok, err := b.ClaimSignalLease(ctx, s1, "older_op", "plan0", time.Minute, time.Now()); err != nil || !ok {
		t.Fatalf("claim: ok=%v err=%v", ok, err)
	}
	if err := b.SavePlan(ctx, board.Plan{ID: "plan_1", Challenge: "c1", Action: "squad", Tier: "code", Source: "model", Rationale: "one lead", CreatedAt: 1},
		[]board.PlanRole{{Role: "exploit", Count: 1, Goal: "prove the injection", Signal: s1}}); err != nil {
		t.Fatal(err)
	}
	if err := sr.SpawnForStage(ctx, ch, commander.StageDecision{Action: commander.ActionSquad, Tier: "code"}); err != nil {
		t.Fatal(err)
	}
	runs := waitOperators(t, sr, 1)
	if runs[0].Claimed != s2 {
		t.Fatalf("the operator must hold the free lead, not the taken one: claimed=%s want=%s", runs[0].Claimed, s2)
	}
	m := runs[0].Mission
	if !strings.Contains(m, s1) || !strings.Contains(m, s2) || !strings.Contains(m, "prove the injection") {
		t.Fatalf("the operator must be told which signal it holds and what it was sent for: %q", m)
	}
	// The lease of the older operator is not touched.
	var n int
	_ = b.DB().QueryRowContext(ctx, `SELECT COUNT(*) FROM signal_leases WHERE signal_id = ? AND owner_operator = 'older_op'`, s1).Scan(&n)
	if n != 1 {
		t.Fatalf("the lease of the working operator must stay: %d", n)
	}
}

// A line of a plan is sent as often as its count says and never again. A operator
// that ended does not open its line a second time: the next tick sends what
// is left of the plan, and a plan that was all sent sends nothing until the
// commander writes a new one.
func TestALineOfAPlanIsSentOnce(t *testing.T) {
	// The model of this runner answers at once with an empty report, so every
	// operator is an empty operator: the hold that follows one is kept short.
	old := emptyOperatorPause
	emptyOperatorPause = 150 * time.Millisecond
	defer func() { emptyOperatorPause = old }()
	sr, b, ch := planRunner(t)
	ctx := context.Background()
	s1, _ := b.EmitSignal(ctx, board.Signal{ChallengeID: "c1", Kind: board.SigVulnLead, Title: "one", PriorityBase: 4, CreatorOperator: "scout"})
	s2, _ := b.EmitSignal(ctx, board.Signal{ChallengeID: "c1", Kind: board.SigVulnLead, Title: "two", PriorityBase: 3, CreatorOperator: "scout"})
	s3, _ := b.EmitSignal(ctx, board.Signal{ChallengeID: "c1", Kind: board.SigVulnLead, Title: "three", PriorityBase: 2, CreatorOperator: "scout"})
	// Three operators in the plan; the challenge runs two at a time.
	plan := &commander.PlanWithRoles{Plan: board.Plan{ID: "plan_1", Challenge: "c1", Action: "squad", Tier: "code", Source: "model", CreatedAt: 1}, Roles: []board.PlanRole{
		{Role: "exploit", Count: 1, Goal: "one", Signal: s1},
		{Role: "exploit", Count: 1, Goal: "two", Signal: s2},
		{Role: "exploit", Count: 1, Goal: "three", Signal: s3},
	}}
	dec := commander.StageDecision{Action: commander.ActionSquad, Tier: "code", Plan: plan}
	if err := sr.SpawnForStage(ctx, ch, dec); err != nil {
		t.Fatal(err)
	}
	// Two lines went out; they differ from the third.
	first := waitOperators(t, sr, 2)
	held := map[string]bool{}
	for _, r := range first {
		held[r.Claimed] = true
	}
	if len(held) != 2 || held[s1] && held[s2] && held[s3] {
		t.Fatalf("two different lines go out first: %+v", first)
	}
	// The operators that ended left nothing behind, so the rest of the plan waits
	// like any other operator would: a model that answers nothing is not sent more
	// work at once.
	if err := sr.SpawnForStage(ctx, ch, dec); err != nil {
		t.Fatal(err)
	}
	if n := sr.Stats().Done; n != 2 {
		t.Fatalf("the rest of a plan waits out the hold after an empty operator: done=%d", n)
	}
	deadline := time.Now().Add(5 * time.Second)
	for sr.holdingAfterEmptyOperator("c1") && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	// The same plan, next tick: the third line goes out, and no line twice.
	if err := sr.SpawnForStage(ctx, ch, dec); err != nil {
		t.Fatal(err)
	}
	runs := waitOperators(t, sr, 3)
	count := map[string]int{}
	for _, r := range runs {
		count[r.Claimed]++
	}
	if len(runs) != 3 || count[s1] != 1 || count[s2] != 1 || count[s3] != 1 {
		t.Fatalf("each line once: %+v", runs)
	}
	// The plan is all sent: the ticks that follow send nothing.
	for i := 0; i < 3; i++ {
		if err := sr.SpawnForStage(ctx, ch, dec); err != nil {
			t.Fatal(err)
		}
	}
	time.Sleep(100 * time.Millisecond)
	if done := sr.Stats().Done; done != 3 {
		t.Fatalf("a plan that was all sent must not send more operators: done=%d", done)
	}
	// A new plan of the commander starts from its first line.
	next := &commander.PlanWithRoles{Plan: board.Plan{ID: "plan_2", Challenge: "c1", Action: "squad", Tier: "code", Source: "model", CreatedAt: 2}, Roles: []board.PlanRole{
		{Role: "exploit", Count: 1, Goal: "one again", Signal: s1},
	}}
	waitOut := func() {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for sr.holdingAfterEmptyOperator("c1") && time.Now().Before(deadline) {
			time.Sleep(10 * time.Millisecond)
		}
	}
	waitOut()
	if err := sr.SpawnForStage(ctx, ch, commander.StageDecision{Action: commander.ActionSquad, Tier: "code", Plan: next}); err != nil {
		t.Fatal(err)
	}
	runs = waitOperators(t, sr, 4)
	if runs[3].Claimed != s1 || !strings.Contains(runs[3].Mission, "one again") {
		t.Fatalf("a new plan is sent from its first line: %+v", runs[3])
	}
}

// How many notes a operator may post in one run is generous. The limit is there
// for a operator that talks through its work instead of working; it is not to
// keep a operator that finds much from telling the others. Four was too few for
// a operator that works for many minutes: it ran out of things it was allowed to
// say while it still had findings. The number is written here as it is
// meant, not read from the code, so that a change to it is seen.
func TestANoteLimitIsGenerousAndTheSameWhereverItIsNamed(t *testing.T) {
	const meant = 10
	if maxNotes != meant {
		t.Errorf("a operator may post %d notes in one run by default, it is meant to post %d", maxNotes, meant)
	}
	if config.DefaultMaxNotes != meant {
		t.Errorf("the configuration's default is %d notes, it is meant to be %d", config.DefaultMaxNotes, meant)
	}
}
