package commander

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/llsforset/blacklance/internal/board"
)

// chairBoard is a commander on a board with one challenge in the squad stage, whose
// spawner answers that no operator is at work.
func chairBoard(t *testing.T) (*Commander, *board.Board, *ladderSpawner, board.Challenge) {
	t.Helper()
	ctx := context.Background()
	b := openCommanderBoard(t)
	ch := board.Challenge{ID: "c1", Title: "web", Track: board.TrackWeb, Difficulty: board.DiffHard,
		Status: board.StatusSquad, BasePoints: 100, ActiveElapsedSec: 240}
	if err := b.UpsertChallenge(ctx, ch); err != nil {
		t.Fatal(err)
	}
	sp := &ladderSpawner{}
	q := New(b, nil, sp, CommanderConfig{})
	return q, b, sp, ch
}

// linesOfTheCommander is what the commander wrote in the room of a challenge, oldest
// first.
func linesOfTheCommander(t *testing.T, b *board.Board, challengeID string) []board.ChatMessage {
	t.Helper()
	msgs, err := b.MessagesOf(context.Background(), challengeID, 0)
	if err != nil {
		t.Fatal(err)
	}
	var out []board.ChatMessage
	for _, m := range msgs {
		if m.AuthorOperator == "commander" {
			out = append(out, m)
		}
	}
	return out
}

// repliesTo is the messages that answer the message of the id, oldest first.
func repliesTo(msgs []board.ChatMessage, id string) []board.ChatMessage {
	var out []board.ChatMessage
	for _, m := range msgs {
		if m.ReplyTo == id {
			out = append(out, m)
		}
	}
	return out
}

// A operator that is stuck asks the room. When no other operator answers, the commander
// does: it reads the room on every tick, and answers each request nobody
// replied to, as a reply to the request, saying what it does about it. The
// operator that asked reads it before its next step.
//
// Before this the commander only put the unanswered requests into its next plan
// and never said a word in the room about them: a operator that asked, and got no
// answer from another operator, waited for the rest of its time.
func TestTheCommanderAnswersARequestNoOperatorRepliedTo(t *testing.T) {
	ctx := context.Background()
	q, b, sp, ch := chairBoard(t)
	ask, _, err := b.PostMessage(ctx, board.ChatMessage{
		Channel: ch.ID, AuthorOperator: "op_stuck", AuthorRole: "exploit", Kind: board.MsgHelp,
		Body: "I cannot list /api/admin: it answers 403 to every request. Does anyone hold a session?",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := q.Tick(ctx, time.Now(), 0); err != nil {
		t.Fatal(err)
	}
	// The request is answered on the board: no longer one nobody replied to.
	if open, _ := b.HelpRequests(ctx, board.HelpOpen); len(open) != 0 {
		t.Fatalf("the request is still open after the commander's tick: %+v", open)
	}
	lines := linesOfTheCommander(t, b, ch.ID)
	var answer *board.ChatMessage
	for i := range lines {
		if lines[i].ReplyTo == ask.ID {
			answer = &lines[i]
		}
	}
	if answer == nil {
		t.Fatalf("the commander does not answer the request in the room. It wrote: %+v", lines)
	}
	// It says what it does about it, in words a operator can go by.
	if !strings.Contains(answer.Body, "op_stuck") || !strings.Contains(answer.Body, "/api/admin") {
		t.Fatalf("the commander's answer does not say whose request it is and what it is about: %q", answer.Body)
	}
	// The same request is answered once, not on every tick. What the commander
	// writes in the room on the second tick is its plan, which is no answer.
	if err := q.Tick(ctx, time.Now(), 30*time.Second); err != nil {
		t.Fatal(err)
	}
	if n := len(repliesTo(linesOfTheCommander(t, b, ch.ID), ask.ID)); n != 1 {
		t.Fatalf("the commander answered the same request %d times", n)
	}
	if open, _ := b.HelpRequests(ctx, board.HelpOpen); len(open) != 0 {
		t.Fatalf("the request is open again on the board: %+v", open)
	}
	// Reading the room holds up no operator: the ladder went on as it would.
	if len(sp.actions) == 0 {
		t.Fatal("the commander read the room and sent no operator at the challenge")
	}
}

// Two operators disagree and neither gives way: one says a claim, another rebuts
// it, and the first never answers. The commander rules on it in the room: the
// claim is disputed until another operator checks it, and no operator is to build on it
// meanwhile. The ruling is written as an answer to the claim, so the operator that
// made it reads it before its next step.
func TestTheCommanderRulesOnADisputeNobodySettled(t *testing.T) {
	ctx := context.Background()
	q, b, _, ch := chairBoard(t)
	claim, _, err := b.PostMessage(ctx, board.ChatMessage{
		Channel: ch.ID, AuthorOperator: "op_a", AuthorRole: "exploit", Kind: board.MsgFinding,
		Body: "The approval endpoint takes any employee's session: /api/approve answered 200 with the intern's cookie.",
	})
	if err != nil {
		t.Fatal(err)
	}
	rebuttal, _, err := b.PostMessage(ctx, board.ChatMessage{
		Channel: ch.ID, AuthorOperator: "op_b", AuthorRole: "exploit", Kind: board.MsgReply,
		Body: "It does not: with the intern's cookie /api/approve answers 403 nine times out of ten; the 200 came from the cache.", ReplyTo: claim.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := b.MarkRebuttal(ctx, rebuttal.ID); err != nil {
		t.Fatal(err)
	}
	if err := q.Tick(ctx, time.Now(), 0); err != nil {
		t.Fatal(err)
	}
	rulings := repliesTo(linesOfTheCommander(t, b, ch.ID), claim.ID)
	if len(rulings) != 1 {
		t.Fatalf("the commander rules once on the disputed claim, as an answer to it. It wrote: %+v", linesOfTheCommander(t, b, ch.ID))
	}
	ruling := rulings[0].Body
	for _, want := range []string{chairWord, "op_b", "DISPUTED", "do not build on it"} {
		if !strings.Contains(ruling, want) {
			t.Fatalf("the commander's ruling does not say %q: %q", want, ruling)
		}
	}
	// The ruling is kept with the line that says it, and the dispute is not
	// put to the commander again.
	kept, err := b.RulingOf(ctx, rebuttal.ID)
	if err != nil || kept == nil || kept.LineID != rulings[0].ID {
		t.Fatalf("the ruling is not kept with its line: %v %+v", err, kept)
	}
	if unruled, _ := b.UnruledDisputes(ctx, ch.ID); len(unruled) != 0 {
		t.Fatalf("the dispute is put to the commander again: %+v", unruled)
	}
	if err := q.Tick(ctx, time.Now(), 30*time.Second); err != nil {
		t.Fatal(err)
	}
	if n := len(repliesTo(linesOfTheCommander(t, b, ch.ID), claim.ID)); n != 1 {
		t.Fatalf("the commander ruled on the same dispute %d times", n)
	}
	// The dispute itself stays open until the author of the claim answers.
	if open, _ := b.OpenDisputes(ctx, ch.ID); len(open) != 1 {
		t.Fatalf("a ruling does not settle a dispute in the author's place: %+v", open)
	}
}

// The commander answering a request in the room is not the request being seen
// to. What it answered and what it ruled on is still put into the plan made
// in the same tick: the answer says that a operator is sent, and the plan is what
// sends it.
func TestWhatTheCommanderAnsweredInTheRoomStillGoesIntoThePlan(t *testing.T) {
	ctx := context.Background()
	q, b, _, ch := chairBoard(t)
	ask, _, err := b.PostMessage(ctx, board.ChatMessage{
		Channel: ch.ID, AuthorOperator: "op_stuck", AuthorRole: "exploit", Kind: board.MsgHelp,
		Body: "the WAF blocks every payload I send to /login; how did you get past it?",
	})
	if err != nil {
		t.Fatal(err)
	}
	claim, _, err := b.PostMessage(ctx, board.ChatMessage{
		Channel: ch.ID, AuthorOperator: "op_a", AuthorRole: "exploit", Kind: board.MsgFinding, Body: "the login form cannot be injected",
	})
	if err != nil {
		t.Fatal(err)
	}
	rebuttal, _, err := b.PostMessage(ctx, board.ChatMessage{
		Channel: ch.ID, AuthorOperator: "op_b", AuthorRole: "exploit", Kind: board.MsgReply, Body: "it can, with a quote in the username", ReplyTo: claim.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := b.MarkRebuttal(ctx, rebuttal.ID); err != nil {
		t.Fatal(err)
	}
	planner := NewModelPlanner(&planModel{text: `{"rationale":"x","roles":[{"role":"exploit","count":1,"goal":"a"}]}`})
	q.SetPlanner(planner)
	q.SetDisputes(true)
	if err := q.Tick(ctx, time.Now(), 0); err != nil {
		t.Fatal(err)
	}
	// The commander answered both in the room...
	if n := len(repliesTo(linesOfTheCommander(t, b, ch.ID), ask.ID)); n != 1 {
		t.Fatalf("the commander answers the request in the room, it wrote %d answers", n)
	}
	if n := len(repliesTo(linesOfTheCommander(t, b, ch.ID), claim.ID)); n != 1 {
		t.Fatalf("the commander rules on the dispute in the room, it wrote %d rulings", n)
	}
	// ...and the planner is told of both, as open matters.
	prompt := planner.lastPrompt()
	for _, want := range []string{"HELP NOBODY ANSWERED", "the WAF blocks every payload", "DISPUTES NOBODY SETTLED", "it can, with a quote in the username"} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("the question no longer tells the model what the commander answered in the room; %q is missing from:\n%s", want, prompt)
		}
	}
}

// The commander takes a side where the board says which side is right. A claim
// made in the room may rest on a fact of the board, and another operator may have
// checked that fact: when the check refuted it, the commander rules for the operator
// that rebutted the claim; when the check confirmed it, the commander rules for
// the operator that made it. Where nothing was checked, the commander takes no side:
// the claim is disputed until a operator checks it.
func TestTheCommanderTakesASideWhereTheBoardSaysWhichIsRight(t *testing.T) {
	for _, tc := range []struct {
		name, checkTitle, side, notSide string
	}{
		{"refuted", board.CheckRefuted + " the intern's cookie is refused", "op_b", "op_a"},
		{"confirmed", board.CheckHolds + " the intern's cookie is accepted", "op_a", "op_b"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			q, b, _, ch := chairBoard(t)
			art, err := b.AddArtifact(ctx, board.Artifact{ChallengeID: ch.ID, Kind: "command_output", FilePath: t.TempDir() + "/c.log", SHA256: "00", SizeBytes: 1})
			if err != nil {
				t.Fatal(err)
			}
			claimFact, err := b.AddFact(ctx, board.Fact{ChallengeID: ch.ID, Kind: "vuln", Title: "the approval endpoint takes any employee's session", Summary: "/api/approve answered 200 with the intern's cookie",
				EvidenceArtifactID: art, CreatorOperator: "op_a"})
			if err != nil {
				t.Fatal(err)
			}
			v, err := b.AddFact(ctx, board.Fact{ChallengeID: ch.ID, Kind: board.FactKindVerification, Title: tc.checkTitle, Summary: "I did it over", EvidenceArtifactID: art, CreatorOperator: "op_c"})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := b.AddLink(ctx, board.Link{SrcKind: board.RecFact, SrcID: claimFact, DstKind: board.RecFact, DstID: v, Kind: board.LinkBasedOn, ChallengeID: ch.ID}); err != nil {
				t.Fatal(err)
			}
			claim, _, err := b.PostMessage(ctx, board.ChatMessage{
				Channel: ch.ID, AuthorOperator: "op_a", AuthorRole: "exploit", Kind: board.MsgFinding,
				Body:    "The approval endpoint takes any employee's session: /api/approve answered 200 with the intern's cookie.",
				BasedOn: []board.RecordRef{{Kind: board.RecFact, ID: claimFact}},
			})
			if err != nil {
				t.Fatal(err)
			}
			rebuttal, _, err := b.PostMessage(ctx, board.ChatMessage{
				Channel: ch.ID, AuthorOperator: "op_b", AuthorRole: "exploit", Kind: board.MsgReply,
				Body: "It does not: with the intern's cookie /api/approve answers 403 nine times out of ten.", ReplyTo: claim.ID,
			})
			if err != nil {
				t.Fatal(err)
			}
			if err := b.MarkRebuttal(ctx, rebuttal.ID); err != nil {
				t.Fatal(err)
			}
			if err := q.Tick(ctx, time.Now(), 0); err != nil {
				t.Fatal(err)
			}
			rulings := repliesTo(linesOfTheCommander(t, b, ch.ID), claim.ID)
			if len(rulings) != 1 {
				t.Fatalf("the commander rules once on the disputed claim. It wrote: %+v", linesOfTheCommander(t, b, ch.ID))
			}
			ruling := rulings[0].Body
			if !strings.Contains(ruling, chairWord) || !strings.Contains(ruling, tc.side) || !strings.Contains(ruling, "I side with") {
				t.Fatalf("the commander does not side with %s, as the board's check says: %q", tc.side, ruling)
			}
			if strings.Contains(ruling, "DISPUTED") {
				t.Fatalf("where the board says which side is right the claim is not left disputed: %q", ruling)
			}
		})
	}
}
