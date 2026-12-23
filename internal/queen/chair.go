package queen

import (
	"context"
	"fmt"
	"log"
	"sort"
	"strings"
	"time"

	"github.com/llsforset/HiveStrike/internal/board"
)

// How the queen chairs the discussion room of a challenge.
//
// The queen used to read the room once, before it made a plan, and to hand
// what it found there to the planner without a word of its own. In the second
// real run the room of the challenge held five lines for six bees: the queen
// posted its plan and took no part in anything else.
//
// From here on the queen reads the room on every tick, before it decides
// anything about the challenge, and says of each open matter what it does
// about it, in the room, where the bees read it:
//
//   - a request for help that no bee replied to is answered, and is put into
//     the next plan as it was before;
//   - a dispute nobody settled is ruled on: the claim is held to be disputed
//     until a bee checks it, and is put into the next plan to be checked.

// chairWord starts every line the queen writes when it chairs the room, so
// that a bee and a page tell a ruling from any other reply.
const chairWord = "QUEEN:"

// maxChaired is how many open matters of one kind the queen rules on for one
// challenge in one tick. The rest wait for the next tick: the ladder must
// not be held up by a long room.
const maxChaired = 5

// chaired is what the queen found in the room and what it did about it. The
// matters it found are kept for the plan made in the same tick: the queen
// answering a request in the room is not the request being seen to, and a
// dispute it ruled on still has to be checked. The plan is told of them as it
// was before, whether or not they are still open on the board.
type chaired struct {
	// Requests are the requests for help no bee replied to.
	Requests []board.ChatMessage
	// Disputes are the open disputes nobody ruled on before.
	Disputes []board.Dispute
	// Answers and Rulings are how many of each the queen wrote.
	Answers, Rulings int
}

// chairTheRoom reads the room of a challenge and answers what is open in it.
// A challenge that is solved or parked has no work left for a ruling to
// guide: its room is left as it is.
func (q *Queen) chairTheRoom(ctx context.Context, c board.Challenge) chaired {
	var found chaired
	if c.Status == board.StatusSolved || c.Status == board.StatusParked {
		return found
	}
	requests, err := q.board.UnansweredHelp(ctx, c.ID)
	if err != nil {
		log.Printf("[queen] the requests for help in the room of %s could not be read: %v", c.ID, err)
	}
	runningPeers := 0
	if q.spawner != nil {
		runningPeers = q.spawner.RunningBees(c.ID)
	}
	grace := q.peerGrace
	nowUnix := time.Now().Unix()
	for _, ask := range requests {
		if found.Answers >= maxChaired {
			break
		}
		// Give fellow active operators a grace window (default 150s when >=2
		// operators are active) to answer before Commander steps in.
		if runningPeers >= 2 && grace > 0 && ask.CreatedAt > 0 && nowUnix-ask.CreatedAt < int64(grace.Seconds()) {
			continue
		}
		if q.answerRequest(ctx, c.ID, ask) {
			found.Answers++
		}
	}
	disputes, err := q.board.UnruledDisputes(ctx, c.ID)
	if err != nil {
		log.Printf("[queen] the disputes in the room of %s could not be read: %v", c.ID, err)
	}
	for _, d := range disputes {
		if found.Rulings >= maxChaired {
			break
		}
		if runningPeers >= 2 && grace > 0 && d.Rebuttal.CreatedAt > 0 && nowUnix-d.Rebuttal.CreatedAt < int64(grace.Seconds()) {
			continue
		}
		if q.ruleDispute(ctx, c.ID, d) {
			found.Rulings++
		}
	}
	// What was open in the room when it was read is what the plan of this
	// tick is told of, whatever the queen just did about it.
	if q.disputes {
		found.Requests = requests
		if open, err := q.board.OpenDisputesOf(ctx, c.ID); err == nil {
			found.Disputes = open
		}
	}
	return found
}

// answerRequest answers a request for help no bee replied to, as a reply to
// the request, and marks it answered on the board. It says what the queen
// does about it: the request goes into the next division of work, and the bee
// that asked is told to work on something else meanwhile, so that it does not
// wait for the rest of its time.
//
// A request that was answered by a bee in between the reading and this moment
// is left to that answer. The line is the queen's own: no model is asked.
func (q *Queen) answerRequest(ctx context.Context, challengeID string, ask board.ChatMessage) bool {
	body := fmt.Sprintf("%s %s, I read your request (%s). It goes into the next division of work on this challenge: a bee that can answer it is sent, or the next plan names what to try. Keep working on something else until then; do not wait for it.",
		chairWord, ask.AuthorBee, clipRunes(firstLine(ask.Body), 200))
	_, _, err := q.board.PostMessage(ctx, board.ChatMessage{
		Channel: challengeID, AuthorBee: "queen", AuthorRole: "queen", Kind: board.MsgReply, Body: body, ReplyTo: ask.ID,
	})
	if err != nil {
		if err == board.ErrDuplicateMessage {
			return false
		}
		log.Printf("[queen] the request %s in the room of %s was not answered: %v", ask.ID, challengeID, err)
		return false
	}
	// Mark as queen_noted (not answered by a peer) so the commander does not
	// repeat this boilerplate ack while preserving peer-answer semantics.
	if err := q.board.NoteQueenAck(ctx, ask.ID); err != nil {
		log.Printf("[queen] the request %s of %s was answered but not marked so: %v", ask.ID, challengeID, err)
	}
	log.Printf("[queen] answered the request %s of %s in the room", ask.ID, ask.AuthorBee)
	return true
}

// ruleDispute rules on a dispute nobody settled. The queen takes a side only
// where the board says which side is right: the disputed message rests on a
// fact of the board, and another bee checked that fact. When the check
// refuted the fact, the queen sides with the bee that rebutted the message;
// when it confirmed the fact, with the bee that wrote it. Where no check says
// — nothing was checked, or the message rests on no fact — the queen takes no
// side: it holds the claim to be disputed until a bee checks it, and says so
// in the room. A claim that is disputed is not to be built on, and it goes
// into the next plan to be checked.
//
// The ruling is written as an answer to the message that was disputed, not to
// the rebuttal: an answer reaches the author of the message it answers before
// its next step, and the author of the disputed claim is the one who has to
// know how the queen ruled.
func (q *Queen) ruleDispute(ctx context.Context, challengeID string, d board.Dispute) bool {
	disputed, err := q.board.Message(ctx, d.Rebuttal.ReplyTo)
	if err != nil {
		log.Printf("[queen] the disputed message %s of %s could not be read: %v", d.Rebuttal.ReplyTo, challengeID, err)
		return false
	}
	body := q.rulingBody(ctx, challengeID, d, disputed)
	line, _, err := q.board.PostMessage(ctx, board.ChatMessage{
		Channel: challengeID, AuthorBee: "queen", AuthorRole: "queen", Kind: board.MsgReply,
		Body: body, ReplyTo: disputed.ID,
	})
	if err != nil {
		if err == board.ErrDuplicateMessage {
			return false
		}
		log.Printf("[queen] the dispute %s in the room of %s was not ruled on: %v", d.Rebuttal.ID, challengeID, err)
		return false
	}
	if err := q.board.SaveRuling(ctx, board.Ruling{
		ChallengeID: challengeID, MessageID: d.Rebuttal.ID, LineID: line.ID, Body: body,
	}); err != nil {
		log.Printf("[queen] the ruling on %s of %s was not kept: %v", d.Rebuttal.ID, challengeID, err)
	}
	log.Printf("[queen] ruled on the dispute %s in the room of %s: disputed until checked", d.Rebuttal.ID, challengeID)
	return true
}

// rulingBody is what the queen says of a dispute nobody settled.
func (q *Queen) rulingBody(ctx context.Context, challengeID string, d board.Dispute, disputed *board.ChatMessage) string {
	why := clipRunes(firstLine(d.Rebuttal.Body), 300)
	switch q.sideOf(ctx, challengeID, disputed) {
	case sideRebuts:
		return fmt.Sprintf("%s %s disputes this (%s). The board says %s is right: the fact it rests on was checked and does not stand. I side with %s: do not build on this claim.",
			chairWord, d.Rebuttal.AuthorBee, why, d.Rebuttal.AuthorBee, d.Rebuttal.AuthorBee)
	case sideAuthor:
		return fmt.Sprintf("%s %s disputes this (%s). The board says %s is right: the fact it rests on was checked by another bee and stands. I side with %s.",
			chairWord, d.Rebuttal.AuthorBee, why, disputed.AuthorBee, disputed.AuthorBee)
	}
	return fmt.Sprintf("%s %s disputes this (%s). Until another bee checks it, this claim is DISPUTED: do not build on it. A bee is sent to check it with the next plan.",
		chairWord, d.Rebuttal.AuthorBee, why)
}

// sideNone, sideAuthor and sideRebuts say whose side the queen takes in a
// dispute: none, the author of the disputed message, or the bee that rebutted
// it.
type side int

const (
	sideNone side = iota
	sideAuthor
	sideRebuts
)

// sideOf says which side of a dispute the board supports. The disputed message
// may rest on facts of the board (based_on); a check of one of those facts by
// another bee says which bee is right. A refutation is the stronger finding,
// as on the board.
func (q *Queen) sideOf(ctx context.Context, challengeID string, disputed *board.ChatMessage) side {
	var ids []string
	for _, r := range disputed.BasedOn {
		if r.Kind == board.RecFact {
			ids = append(ids, r.ID)
		}
	}
	if len(ids) == 0 {
		return sideNone
	}
	states, err := q.board.ChecksOf(ctx, challengeID, ids)
	if err != nil {
		return sideNone
	}
	taken := sideNone
	for _, id := range ids {
		switch states[id] {
		case board.CheckRefutedState:
			// A refutation is the stronger finding, whatever else was found.
			return sideRebuts
		case board.CheckHoldsState:
			taken = sideAuthor
		}
	}
	return taken
}

// firstLine is a text up to its first line break.
func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

// announceUndermined says in the room, once for one set of leads, that the
// queen divides the work again because lines of the plan in force rest on
// conclusions another bee refuted. A bee at work on such a lead reads it
// before its next step, and goes by that lead no more.
func (q *Queen) announceUndermined(ctx context.Context, c board.Challenge, lines []board.PlanRole) {
	var leads []string
	for _, l := range lines {
		if l.Signal != "" {
			leads = append(leads, l.Signal)
		}
	}
	if len(leads) == 0 {
		return
	}
	sort.Strings(leads)
	key := strings.Join(leads, " ")
	q.mu.Lock()
	said := q.toldUndermined[c.ID] == key
	q.toldUndermined[c.ID] = key
	q.mu.Unlock()
	if said {
		return
	}
	body := fmt.Sprintf("%s a conclusion these leads grew out of was checked and refuted: %s. The plan that sent bees at them no longer stands; I am dividing the work again. Do not go by those leads.",
		chairWord, strings.Join(leads, ", "))
	if _, _, err := q.board.PostMessage(ctx, board.ChatMessage{
		Channel: c.ID, AuthorBee: "queen", AuthorRole: "queen", Kind: board.MsgPlan, Body: body,
		BasedOn: []board.RecordRef{{Kind: board.RecSignal, ID: leads[0]}},
	}); err != nil && err != board.ErrDuplicateMessage {
		log.Printf("[queen] the room of %s was not told that the plan no longer stands: %v", c.ID, err)
	}
}

// underminedLeads is the ids of the leads named that grew out of a conclusion
// another bee refuted. Such a lead is no direction for a bee.
func (q *Queen) underminedLeads(ctx context.Context, challengeID string, signals []board.RankedSignal) map[string]bool {
	ids := make([]string, len(signals))
	for i, s := range signals {
		ids[i] = s.ID
	}
	lines, err := q.board.LeadsRestingOnRefuted(ctx, challengeID, ids)
	if err != nil {
		log.Printf("[queen] the leads of %s could not be read for those that rest on a refuted conclusion: %v", challengeID, err)
		return nil
	}
	if len(lines) == 0 {
		return nil
	}
	return lines
}
