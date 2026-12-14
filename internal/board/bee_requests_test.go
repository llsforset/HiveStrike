package board

import (
	"context"
	"strings"
	"testing"
)

// A bee may ask the queen for another bee, with a role and a reason. The
// request is a line of the challenge's room; the queen answers it there.

// The queen finds the requests it has not answered yet, and only those: the
// one it answered is left out, whatever became of the help request's state
// when the asking bee ended.
func TestTheQueenFindsTheBeeRequestsItHasNotAnswered(t *testing.T) {
	b, _, _ := openKnowledgeBoard(t)
	ctx := context.Background()
	ask := func(bee, role, reason string) ChatMessage {
		m, _, err := b.PostMessage(ctx, ChatMessage{Channel: "k1", AuthorBee: bee, AuthorRole: "exploit", Kind: MsgHelp,
			Body: BeeRequestPrefix + " (" + role + "): " + reason})
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	first := ask("bee_a", "pivot", "a credential was found and I cannot use it")
	second := ask("bee_b", "neuro_sym", "the binary is the way in")
	// An ordinary help request is not a request for a bee.
	if _, _, err := b.PostMessage(ctx, ChatMessage{Channel: "k1", AuthorBee: "bee_c", AuthorRole: "exploit", Kind: MsgHelp, Body: "how do I get past the WAF?"}); err != nil {
		t.Fatal(err)
	}
	// A request of another challenge's room is not one of this one's.
	if err := b.UpsertChallenge(ctx, Challenge{ID: "k2", Title: "k2"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := b.PostMessage(ctx, ChatMessage{Channel: "k2", AuthorBee: "bee_d", AuthorRole: "exploit", Kind: MsgHelp, Body: BeeRequestPrefix + " (pivot): elsewhere"}); err != nil {
		t.Fatal(err)
	}
	open, err := b.OpenBeeRequests(ctx, "k1")
	if err != nil || len(open) != 2 || open[0].ID != first.ID || open[1].ID != second.ID {
		t.Fatalf("the two requests of the challenge, oldest first: %v %+v", err, open)
	}
	if open[0].Role != "pivot" || open[1].Role != "neuro_sym" || !strings.Contains(open[1].Reason, "binary is the way in") || open[1].BeeID != "bee_b" {
		t.Fatalf("a request says who asked, for which role, and why: %+v", open)
	}
	// The queen answers the first. The asking bee has ended by then, which
	// closed its help request; the answer still counts.
	_ = b.CloseHelpOf(ctx, "bee_a")
	if _, _, err := b.PostMessage(ctx, ChatMessage{Channel: "k1", AuthorBee: "queen", AuthorRole: "queen", Kind: MsgReply, Body: "a pivot bee is sent.", ReplyTo: first.ID}); err != nil {
		t.Fatal(err)
	}
	open, err = b.OpenBeeRequests(ctx, "k1")
	if err != nil || len(open) != 1 || open[0].ID != second.ID {
		t.Fatalf("the answered request is left out, whatever its help state: %v %+v", err, open)
	}
}
