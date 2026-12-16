package queen

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/llsforset/HiveStrike/internal/board"
)

// chairBoard is a queen on a board with one challenge in the swarm stage, whose
// spawner answers that no bee is at work.
func chairBoard(t *testing.T) (*Queen, *board.Board, *ladderSpawner, board.Challenge) {
	t.Helper()
	ctx := context.Background()
	b := openQueenBoard(t)
	ch := board.Challenge{ID: "c1", Title: "web", Track: board.TrackWeb, Difficulty: board.DiffHard,
		Status: board.StatusSwarm, BasePoints: 100, ActiveElapsedSec: 240}
	if err := b.UpsertChallenge(ctx, ch); err != nil {
		t.Fatal(err)
	}
	sp := &ladderSpawner{}
	q := New(b, nil, sp, QueenConfig{})
	return q, b, sp, ch
}

// linesOfTheQueen is what the queen wrote in the room of a challenge, oldest
// first.
func linesOfTheQueen(t *testing.T, b *board.Board, challengeID string) []board.ChatMessage {
	t.Helper()
	msgs, err := b.MessagesOf(context.Background(), challengeID, 0)
	if err != nil {
		t.Fatal(err)
	}
	var out []board.ChatMessage
	for _, m := range msgs {
		if m.AuthorBee == "queen" {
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

// A bee that is stuck asks the room. When no other bee answers, the queen
// does: it reads the room on every tick, and answers each request nobody
// replied to, as a reply to the request, saying what it does about it. The
// bee that asked reads it before its next step.
//
// Before this the queen only put the unanswered requests into its next plan
// and never said a word in the room about them: a bee that asked, and got no
// answer from another bee, waited for the rest of its time.
func TestTheQueenAnswersARequestNoBeeRepliedTo(t *testing.T) {
	ctx := context.Background()
	q, b, sp, ch := chairBoard(t)
	ask, _, err := b.PostMessage(ctx, board.ChatMessage{
		Channel: ch.ID, AuthorBee: "bee_stuck", AuthorRole: "exploit", Kind: board.MsgHelp,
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
		t.Fatalf("the request is still open after the queen's tick: %+v", open)
	}
	lines := linesOfTheQueen(t, b, ch.ID)
	var answer *board.ChatMessage
	for i := range lines {
		if lines[i].ReplyTo == ask.ID {
			answer = &lines[i]
		}
	}
	if answer == nil {
		t.Fatalf("the queen does not answer the request in the room. It wrote: %+v", lines)
	}
	// It says what it does about it, in words a bee can go by.
	if !strings.Contains(answer.Body, "bee_stuck") || !strings.Contains(answer.Body, "/api/admin") {
		t.Fatalf("the queen's answer does not say whose request it is and what it is about: %q", answer.Body)
	}
	// The same request is answered once, not on every tick. What the queen
	// writes in the room on the second tick is its plan, which is no answer.
	if err := q.Tick(ctx, time.Now(), 30*time.Second); err != nil {
		t.Fatal(err)
	}
	if n := len(repliesTo(linesOfTheQueen(t, b, ch.ID), ask.ID)); n != 1 {
		t.Fatalf("the queen answered the same request %d times", n)
	}
	if open, _ := b.HelpRequests(ctx, board.HelpOpen); len(open) != 0 {
		t.Fatalf("the request is open again on the board: %+v", open)
	}
	// Reading the room holds up no bee: the ladder went on as it would.
	if len(sp.actions) == 0 {
		t.Fatal("the queen read the room and sent no bee at the challenge")
	}
}

// Two bees disagree and neither gives way: one says a claim, another rebuts
// it, and the first never answers. The queen rules on it in the room: the
// claim is disputed until another bee checks it, and no bee is to build on it
// meanwhile. The ruling is written as an answer to the claim, so the bee that
// made it reads it before its next step.
func TestTheQueenRulesOnADisputeNobodySettled(t *testing.T) {
	ctx := context.Background()
	q, b, _, ch := chairBoard(t)
	claim, _, err := b.PostMessage(ctx, board.ChatMessage{
		Channel: ch.ID, AuthorBee: "bee_a", AuthorRole: "exploit", Kind: board.MsgFinding,
		Body: "The approval endpoint takes any employee's session: /api/approve answered 200 with the intern's cookie.",
	})
	if err != nil {
		t.Fatal(err)
	}
	rebuttal, _, err := b.PostMessage(ctx, board.ChatMessage{
		Channel: ch.ID, AuthorBee: "bee_b", AuthorRole: "exploit", Kind: board.MsgReply,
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
	rulings := repliesTo(linesOfTheQueen(t, b, ch.ID), claim.ID)
	if len(rulings) != 1 {
		t.Fatalf("the queen rules once on the disputed claim, as an answer to it. It wrote: %+v", linesOfTheQueen(t, b, ch.ID))
	}
	ruling := rulings[0].Body
	for _, want := range []string{chairWord, "bee_b", "DISPUTED", "do not build on it"} {
		if !strings.Contains(ruling, want) {
			t.Fatalf("the queen's ruling does not say %q: %q", want, ruling)
		}
	}
	// The ruling is kept with the line that says it, and the dispute is not
	// put to the queen again.
	kept, err := b.RulingOf(ctx, rebuttal.ID)
	if err != nil || kept == nil || kept.LineID != rulings[0].ID {
		t.Fatalf("the ruling is not kept with its line: %v %+v", err, kept)
	}
	if unruled, _ := b.UnruledDisputes(ctx, ch.ID); len(unruled) != 0 {
		t.Fatalf("the dispute is put to the queen again: %+v", unruled)
	}
	if err := q.Tick(ctx, time.Now(), 30*time.Second); err != nil {
		t.Fatal(err)
	}
	if n := len(repliesTo(linesOfTheQueen(t, b, ch.ID), claim.ID)); n != 1 {
		t.Fatalf("the queen ruled on the same dispute %d times", n)
	}
	// The dispute itself stays open until the author of the claim answers.
	if open, _ := b.OpenDisputes(ctx, ch.ID); len(open) != 1 {
		t.Fatalf("a ruling does not settle a dispute in the author's place: %+v", open)
	}
}

// The queen answering a request in the room is not the request being seen
// to. What it answered and what it ruled on is still put into the plan made
// in the same tick: the answer says that a bee is sent, and the plan is what
// sends it.
func TestWhatTheQueenAnsweredInTheRoomStillGoesIntoThePlan(t *testing.T) {
	ctx := context.Background()
	q, b, _, ch := chairBoard(t)
	ask, _, err := b.PostMessage(ctx, board.ChatMessage{
		Channel: ch.ID, AuthorBee: "bee_stuck", AuthorRole: "exploit", Kind: board.MsgHelp,
		Body: "the WAF blocks every payload I send to /login; how did you get past it?",
	})
	if err != nil {
		t.Fatal(err)
	}
	claim, _, err := b.PostMessage(ctx, board.ChatMessage{
		Channel: ch.ID, AuthorBee: "bee_a", AuthorRole: "exploit", Kind: board.MsgFinding, Body: "the login form cannot be injected",
	})
	if err != nil {
		t.Fatal(err)
	}
	rebuttal, _, err := b.PostMessage(ctx, board.ChatMessage{
		Channel: ch.ID, AuthorBee: "bee_b", AuthorRole: "exploit", Kind: board.MsgReply, Body: "it can, with a quote in the username", ReplyTo: claim.ID,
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
	// The queen answered both in the room...
	if n := len(repliesTo(linesOfTheQueen(t, b, ch.ID), ask.ID)); n != 1 {
		t.Fatalf("the queen answers the request in the room, it wrote %d answers", n)
	}
	if n := len(repliesTo(linesOfTheQueen(t, b, ch.ID), claim.ID)); n != 1 {
		t.Fatalf("the queen rules on the dispute in the room, it wrote %d rulings", n)
	}
	// ...and the planner is told of both, as open matters.
	prompt := planner.lastPrompt()
	for _, want := range []string{"HELP NOBODY ANSWERED", "the WAF blocks every payload", "DISPUTES NOBODY SETTLED", "it can, with a quote in the username"} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("the question no longer tells the model what the queen answered in the room; %q is missing from:\n%s", want, prompt)
		}
	}
}

// The queen takes a side where the board says which side is right. A claim
// made in the room may rest on a fact of the board, and another bee may have
// checked that fact: when the check refuted it, the queen rules for the bee
// that rebutted the claim; when the check confirmed it, the queen rules for
// the bee that made it. Where nothing was checked, the queen takes no side:
// the claim is disputed until a bee checks it.
func TestTheQueenTakesASideWhereTheBoardSaysWhichIsRight(t *testing.T) {
	for _, tc := range []struct {
		name, checkTitle, side, notSide string
	}{
		{"refuted", board.CheckRefuted + " the intern's cookie is refused", "bee_b", "bee_a"},
		{"confirmed", board.CheckHolds + " the intern's cookie is accepted", "bee_a", "bee_b"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			q, b, _, ch := chairBoard(t)
			art, err := b.AddArtifact(ctx, board.Artifact{ChallengeID: ch.ID, Kind: "command_output", FilePath: t.TempDir() + "/c.log", SHA256: "00", SizeBytes: 1})
			if err != nil {
				t.Fatal(err)
			}
			claimFact, err := b.AddFact(ctx, board.Fact{ChallengeID: ch.ID, Kind: "vuln", Title: "the approval endpoint takes any employee's session", Summary: "/api/approve answered 200 with the intern's cookie",
				EvidenceArtifactID: art, CreatorBee: "bee_a"})
			if err != nil {
				t.Fatal(err)
			}
			v, err := b.AddFact(ctx, board.Fact{ChallengeID: ch.ID, Kind: board.FactKindVerification, Title: tc.checkTitle, Summary: "I did it over", EvidenceArtifactID: art, CreatorBee: "bee_c"})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := b.AddLink(ctx, board.Link{SrcKind: board.RecFact, SrcID: claimFact, DstKind: board.RecFact, DstID: v, Kind: board.LinkBasedOn, ChallengeID: ch.ID}); err != nil {
				t.Fatal(err)
			}
			claim, _, err := b.PostMessage(ctx, board.ChatMessage{
				Channel: ch.ID, AuthorBee: "bee_a", AuthorRole: "exploit", Kind: board.MsgFinding,
				Body:    "The approval endpoint takes any employee's session: /api/approve answered 200 with the intern's cookie.",
				BasedOn: []board.RecordRef{{Kind: board.RecFact, ID: claimFact}},
			})
			if err != nil {
				t.Fatal(err)
			}
			rebuttal, _, err := b.PostMessage(ctx, board.ChatMessage{
				Channel: ch.ID, AuthorBee: "bee_b", AuthorRole: "exploit", Kind: board.MsgReply,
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
			rulings := repliesTo(linesOfTheQueen(t, b, ch.ID), claim.ID)
			if len(rulings) != 1 {
				t.Fatalf("the queen rules once on the disputed claim. It wrote: %+v", linesOfTheQueen(t, b, ch.ID))
			}
			ruling := rulings[0].Body
			if !strings.Contains(ruling, chairWord) || !strings.Contains(ruling, tc.side) || !strings.Contains(ruling, "I side with") {
				t.Fatalf("the queen does not side with %s, as the board's check says: %q", tc.side, ruling)
			}
			if strings.Contains(ruling, "DISPUTED") {
				t.Fatalf("where the board says which side is right the claim is not left disputed: %q", ruling)
			}
		})
	}
}
