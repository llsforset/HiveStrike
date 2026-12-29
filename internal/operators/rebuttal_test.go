package operators

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/llsforset/blacklance/internal/board"
	"github.com/llsforset/blacklance/internal/config"
)

// A operator may rebut before it ends. What it disputes is in its final report,
// and reaches the room as an answer to the message it disputes, under the
// operator's own name. The operator that wrote the disputed message is handed it
// before its next step. A rebuttal is not one of the notes a operator is limited
// to: the limit is there to keep a operator from talking all through its work, and
// this is its last word.

// postSaid puts one message of another operator in the room of the lead fixture,
// and returns its id.
func (f *leadFixture) postSaid(t *testing.T, operatorID, kind, body string) string {
	t.Helper()
	author := &chatSendTool{board: f.b, challenge: "c1", operatorID: operatorID, role: "scout"}
	if out := call(t, author, map[string]any{"kind": kind, "body": body}); !strings.Contains(out, "posted as") {
		t.Fatalf("the message must be posted, got %q", out)
	}
	msgs, _ := f.b.MessagesOf(context.Background(), "c1", 0)
	return msgs[len(msgs)-1].ID
}

// A rebuttal in a operator's report reaches the room as an answer to the message
// it disputes, under the operator's own name, and the operator that wrote that message
// is handed it first.
func TestARebuttalInAReportAnswersTheMessageItDisputes(t *testing.T) {
	f := newLeadFixture(t, func(string) string {
		return `{"facts":[],"signals":[],"dead_ends":[],"flags":[]}`
	})
	ctx := context.Background()
	disputed := f.postSaid(t, "operator_author", "finding", "The upload form accepts a web shell.")
	text := `{"facts":[],"signals":[],"dead_ends":[],"flags":[],"rebuttals":[{"to":"` + disputed + `","body":"It does not: the server strips the extension."}]}`
	f.sr.postRebuttals(ctx, f.ch, "op_rebutting", "exploit", text)
	msgs, _ := f.b.MessagesOf(ctx, "c1", 0)
	if len(msgs) != 2 {
		t.Fatalf("the rebuttal is a second message of the room: %+v", msgs)
	}
	r := msgs[1]
	if r.Kind != board.MsgReply || r.ReplyTo != disputed || r.AuthorOperator != "op_rebutting" || !strings.Contains(r.Body, "the server strips the extension") {
		t.Fatalf("the rebuttal answers the disputed message under the rebutting operator's name: %+v", r)
	}
	inbox := testInbox(f.sr, "operator_author", "c1", "", "")
	if out := inbox(); !strings.Contains(out, "YOUR MESSAGE") || !strings.Contains(out, "the server strips the extension") {
		t.Fatalf("the author of the disputed message is handed the rebuttal first, got:\n%s", out)
	}
}

// A rebuttal is not one of the notes a operator is limited to: the tool refuses a
// fifth note, and the operator may still rebut in its report.
func TestARebuttalIsNotOneOfTheNotesAOperatorIsLimitedTo(t *testing.T) {
	said := new(int)
	f := newLeadFixture(t, func(string) string {
		return `{"facts":[],"signals":[],"dead_ends":[],"flags":[]}`
	})
	disputed := f.postSaid(t, "operator_author", "finding", "The login form has no injection.")
	talkative := &chatSendTool{board: f.b, challenge: "c1", operatorID: "op_full", role: "exploit", said: said}
	for i := 0; i < maxNotes; i++ {
		call(t, talkative, map[string]any{"kind": "note", "body": fmt.Sprintf("Working note %d of the run.", i)})
	}
	if out := call(t, talkative, map[string]any{"kind": "finding", "body": "One more finding, past the limit."}); !strings.Contains(out, "already said") {
		t.Fatalf("a note past the limit is refused, got %q", out)
	}
	text := `{"facts":[],"signals":[],"dead_ends":[],"flags":[],"rebuttals":[{"to":"` + disputed + `","body":"It has one in the username field."}]}`
	f.sr.postRebuttals(context.Background(), f.ch, "op_full", "exploit", text)
	msgs, _ := f.b.MessagesOf(context.Background(), "c1", 0)
	var found bool
	for _, m := range msgs {
		if m.Kind == board.MsgReply && m.AuthorOperator == "op_full" {
			found = true
		}
	}
	if !found {
		t.Fatalf("a operator that used its notes may still rebut in its report: %+v", msgs)
	}
}

// A rebuttal that carries a flag is not posted: the room never carries one.
// Neither is one that names no message of this challenge's room.
func TestARebuttalCarriesNoFlagAndNamesAMessageOfTheRoom(t *testing.T) {
	f := newLeadFixture(t, func(string) string {
		return `{"facts":[],"signals":[],"dead_ends":[],"flags":[]}`
	})
	ctx := context.Background()
	disputed := f.postSaid(t, "operator_author", "finding", "The upload form accepts a web shell.")
	if _, _, err := f.b.PostMessage(ctx, board.ChatMessage{Channel: board.GlobalChannel, AuthorOperator: "op_far", Kind: board.MsgNote, Body: "a tip for every challenge"}); err != nil {
		t.Fatal(err)
	}
	text := `{"facts":[],"signals":[],"dead_ends":[],"flags":[],"rebuttals":[` +
		`{"to":"` + disputed + `","body":"wrong, the flag is flag{never_posted_in_a_rebuttal_5c}"},` +
		`{"to":"msg_made_up","body":"this names no message"},` +
		`{"to":"","body":"this names nothing"},` +
		`{"to":"` + disputed + `","body":"wrong, the extension is stripped, tried on upload.php"}]}`
	f.sr.postRebuttals(ctx, f.ch, "op_rebutting", "exploit", text)
	msgs, _ := f.b.MessagesOf(ctx, "c1", 0)
	if len(msgs) != 2 {
		t.Fatalf("of four rebuttals one is posted: %+v", msgs)
	}
	if msgs[1].Kind != board.MsgReply || !strings.Contains(msgs[1].Body, "the extension is stripped") {
		t.Fatalf("the one that is posted is the one that names a message of the room and carries no flag: %+v", msgs[1])
	}
}

// With the rebuttal switch off a rebuttal in a report is not posted, as it
// was before.
func TestWithTheRebuttalSwitchOffARebuttalIsNotPosted(t *testing.T) {
	f := newLeadFixture(t, func(string) string {
		return `{"facts":[],"signals":[],"dead_ends":[],"flags":[]}`
	})
	features := config.DefaultFeatures()
	features.Rebuttals = false
	f.sr.SetFeatures(features)
	disputed := f.postSaid(t, "operator_author", "finding", "The upload form accepts a web shell.")
	text := `{"facts":[],"signals":[],"dead_ends":[],"flags":[],"rebuttals":[{"to":"` + disputed + `","body":"It does not."}]}`
	f.sr.postRebuttals(context.Background(), f.ch, "op_rebutting", "exploit", text)
	msgs, _ := f.b.MessagesOf(context.Background(), "c1", 0)
	if len(msgs) != 1 {
		t.Fatalf("with the switch off no rebuttal reaches the room: %+v", msgs)
	}
}

// How many notes a operator may post is the configuration's to set: a runner told
// two refuses the third.
func TestHowManyNotesAOperatorMayPostIsSettable(t *testing.T) {
	_, b, _ := roomRunner(t, "")
	// The room's tool as the runner gives it to a operator.
	sr := &SquadRunner{board: b, maxNotes: 2}
	var send *chatSendTool
	for _, tool := range sr.sharedToolsWithFocus(board.Challenge{ID: "c1"}, "op_a", RoleExploit, nil) {
		if s, ok := tool.(*chatSendTool); ok {
			send = s
		}
	}
	if send == nil {
		t.Fatal("the room's tool was not given to the operator")
	}
	for i := 0; i < 2; i++ {
		if out := call(t, send, map[string]any{"kind": "note", "body": fmt.Sprintf("Note number %d.", i)}); !strings.Contains(out, "posted as") {
			t.Fatalf("note %d must be posted, got %q", i, out)
		}
	}
	if out := call(t, send, map[string]any{"kind": "note", "body": "Note number 2."}); !strings.Contains(out, "already said 2 things") {
		t.Fatalf("a note past the set limit is refused, got %q", out)
	}
}

// A posted rebuttal is marked on the board as one, so that a dispute — a
// rebuttal its author never answered — is told from any other reply.
func TestAPostedRebuttalIsMarkedOnTheBoard(t *testing.T) {
	f := newLeadFixture(t, func(string) string {
		return `{"facts":[],"signals":[],"dead_ends":[],"flags":[]}`
	})
	ctx := context.Background()
	disputed := f.postSaid(t, "operator_author", "finding", "The upload form accepts a web shell.")
	f.sr.postRebuttals(ctx, f.ch, "op_rebutting", "exploit", `{"facts":[],"signals":[],"dead_ends":[],"flags":[],"rebuttals":[{"to":"`+disputed+`","body":"It does not: the server strips the extension."}]}`)
	open, err := f.b.OpenDisputes(ctx, "c1")
	if err != nil || len(open) != 1 || open[0].AuthorOperator != "op_rebutting" || open[0].ReplyTo != disputed {
		t.Fatalf("the rebuttal is an open dispute until its author answers: %v %+v", err, open)
	}
	// An answer of the author settles it.
	author := &chatSendTool{board: f.b, challenge: "c1", operatorID: "operator_author", role: "scout"}
	if out := call(t, author, map[string]any{"kind": "reply", "body": "you are right", "reply_to": open[0].ID}); !strings.Contains(out, "posted as") {
		t.Fatalf("the answer must be posted, got %q", out)
	}
	if open, err := f.b.OpenDisputes(ctx, "c1"); err != nil || len(open) != 0 {
		t.Fatalf("once the author answers, the dispute is settled: %v %+v", err, open)
	}
}
