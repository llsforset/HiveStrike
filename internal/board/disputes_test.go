package board

import (
	"context"
	"testing"
)

// What the commander is told of the room before it plans: the help requests no
// operator answered, and the disputes nobody settled. A operator that asked for help
// and got none is a operator going in circles; a rebuttal its author never
// answered is a question the squad left open.

// openRoom is a challenge with a room. It gives the board, the channel and
// two operators' ids.
func openRoom(t *testing.T) (*Board, string) {
	t.Helper()
	b, _, _ := openKnowledgeBoard(t)
	return b, "k1"
}

// An unanswered help request is one nobody replied to. One that was answered
// is not, and the request of a operator for another operator is not a request for help.
func TestAnUnansweredHelpRequestIsOneNobodyRepliedTo(t *testing.T) {
	b, ch := openRoom(t)
	ctx := context.Background()
	post := func(operator, kind, body, replyTo string) ChatMessage {
		m, _, err := b.PostMessage(ctx, ChatMessage{Channel: ch, AuthorOperator: operator, AuthorRole: "exploit", Kind: kind, Body: body, ReplyTo: replyTo})
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	unanswered := post("op_a", MsgHelp, "the WAF blocks every payload I send; how did you get past it?", "")
	answered := post("op_b", MsgHelp, "is the admin panel on another port?", "")
	post("op_c", MsgReply, "yes, 8443, behind the login at /admin", answered.ID)
	_ = b.NoteHelpReply(ctx, answered.ID)
	post("op_d", MsgHelp, OperatorRequestPrefix+" (pivot): a credential for 10.0.0.5", "")
	// A finding is no request for help.
	post("op_e", MsgFinding, "the API answers without a token", "")

	open, err := b.UnansweredHelp(ctx, ch)
	if err != nil || len(open) != 1 || open[0].ID != unanswered.ID {
		t.Fatalf("only the request nobody replied to is unanswered: %v %+v", err, open)
	}
	if open[0].AuthorOperator != "op_a" || open[0].Body != "the WAF blocks every payload I send; how did you get past it?" {
		t.Fatalf("the commander reads who asked and what: %+v", open[0])
	}
	// When the asking operator leaves, its request is closed and is no longer
	// one the commander must answer.
	if err := b.CloseHelpOf(ctx, "op_a"); err != nil {
		t.Fatal(err)
	}
	if open, err := b.UnansweredHelp(ctx, ch); err != nil || len(open) != 0 {
		t.Fatalf("a request of a operator that left is not put to the commander: %v %+v", err, open)
	}
}

// A dispute is a rebuttal its author never answered. One that was answered is
// settled.
func TestADisputeIsARebuttalItsAuthorNeverAnswered(t *testing.T) {
	b, ch := openRoom(t)
	ctx := context.Background()
	post := func(operator, kind, body, replyTo string) ChatMessage {
		m, _, err := b.PostMessage(ctx, ChatMessage{Channel: ch, AuthorOperator: operator, AuthorRole: "exploit", Kind: kind, Body: body, ReplyTo: replyTo})
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	claim := post("op_a", MsgFinding, "the login form cannot be injected: I tried five payloads", "")
	rebuttal := post("op_b", MsgReply, "it can, with a quote in the username: see fact_x", claim.ID)
	if err := b.MarkRebuttal(ctx, rebuttal.ID); err != nil {
		t.Fatal(err)
	}
	other := post("op_c", MsgFinding, "the API is on /api/v2", "")
	settled := post("op_d", MsgReply, "it is on /api/v3 since the last commit", other.ID)
	if err := b.MarkRebuttal(ctx, settled.ID); err != nil {
		t.Fatal(err)
	}
	post("op_c", MsgReply, "you are right, /api/v3 it is", settled.ID)
	// An ordinary answer is no dispute.
	post("op_e", MsgReply, "noted", claim.ID)

	open, err := b.OpenDisputes(ctx, ch)
	if err != nil || len(open) != 1 || open[0].ID != rebuttal.ID {
		t.Fatalf("only the rebuttal its author never answered is an open dispute: %v %+v", err, open)
	}
	if open[0].AuthorOperator != "op_b" || open[0].ReplyTo != claim.ID {
		t.Fatalf("the commander reads who rebutted and what: %+v", open[0])
	}
	post("op_a", MsgReply, "tried the quote; it works. I stand corrected.", rebuttal.ID)
	if open, err := b.OpenDisputes(ctx, ch); err != nil || len(open) != 0 {
		t.Fatalf("a rebuttal its author answered is settled: %v %+v", err, open)
	}
	// A rebuttal by the author of the message itself settles nothing and
	// is no dispute.
	self := post("op_a", MsgReply, "adding: it also works in the search box", claim.ID)
	_ = b.MarkRebuttal(ctx, self.ID)
	if open, err := b.OpenDisputes(ctx, ch); err != nil || len(open) != 0 {
		t.Fatalf("a message that answers its own author is no dispute: %v %+v", err, open)
	}
}

// A ruling is the commander's word on a dispute. Once the commander ruled on a
// rebuttal, it is not put to the commander again on every tick; the dispute
// itself stays open until the author of the rebutted message answers, which
// is what the operators read.
func TestADisputeTheCommanderRuledOnIsNotPutToTheCommanderAgain(t *testing.T) {
	b, ch := openRoom(t)
	ctx := context.Background()
	post := func(operator, kind, body, replyTo string) ChatMessage {
		m, _, err := b.PostMessage(ctx, ChatMessage{Channel: ch, AuthorOperator: operator, AuthorRole: "exploit", Kind: kind, Body: body, ReplyTo: replyTo})
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	claim := post("op_a", MsgFinding, "the login form cannot be injected: I tried five payloads", "")
	first := post("op_b", MsgReply, "it can, with a quote in the username: see fact_x", claim.ID)
	second := post("op_c", MsgReply, "it also takes a union in the password field", claim.ID)
	for _, m := range []ChatMessage{first, second} {
		if err := b.MarkRebuttal(ctx, m.ID); err != nil {
			t.Fatal(err)
		}
	}
	unruled, err := b.UnruledDisputes(ctx, ch)
	if err != nil || len(unruled) != 2 {
		t.Fatalf("both disputes wait for the commander: %v %+v", err, unruled)
	}
	// The commander's line in the room, which the ruling names.
	commanderLine, _, err := b.PostMessage(ctx, ChatMessage{Channel: ch, AuthorOperator: "commander", AuthorRole: "commander", Kind: MsgReply, Body: "COMMANDER: the claim is disputed until a operator checks it", ReplyTo: first.ID})
	if err != nil {
		t.Fatal(err)
	}
	if err := b.SaveRuling(ctx, Ruling{ChallengeID: ch, MessageID: first.ID, LineID: commanderLine.ID, Body: "the claim is disputed until a operator checks it"}); err != nil {
		t.Fatal(err)
	}
	unruled, err = b.UnruledDisputes(ctx, ch)
	if err != nil || len(unruled) != 1 || unruled[0].Rebuttal.ID != second.ID {
		t.Fatalf("only the dispute the commander said nothing of waits still: %v %+v", err, unruled)
	}
	// The dispute is open as before: its author has not answered.
	if open, err := b.OpenDisputes(ctx, ch); err != nil || len(open) != 2 {
		t.Fatalf("a ruling does not settle a dispute in the author's place: %v %+v", err, open)
	}
	// What the commander said can be read back, with the ruling's own line in the
	// room.
	ruling, err := b.RulingOf(ctx, first.ID)
	if err != nil || ruling == nil || ruling.Body != "the claim is disputed until a operator checks it" || ruling.LineID == "" {
		t.Fatalf("the ruling is kept with the line the commander wrote: %v %+v", err, ruling)
	}
	// A ruling is written once for a message.
	if err := b.SaveRuling(ctx, Ruling{ChallengeID: ch, MessageID: first.ID, Body: "said again"}); err != nil {
		t.Fatal(err)
	}
	if rulings, err := b.RulingsOf(ctx, ch); err != nil || len(rulings) != 1 {
		t.Fatalf("a message is ruled on once: %v %+v", err, rulings)
	}
}
