package commander

import (
	"context"
	"fmt"
	"log"
	"sort"
	"strings"
	"time"

	"github.com/llsforset/blacklance/internal/board"
)

// How the commander chairs the discussion room of a challenge.
//
// The commander used to read the room once, before it made a plan, and to hand
// what it found there to the planner without a word of its own. In the second
// real run the room of the challenge held five lines for six operators: the commander
// posted its plan and took no part in anything else.
//
// From here on the commander reads the room on every tick, before it decides
// anything about the challenge, and says of each open matter what it does
// about it, in the room, where the operators read it:
//
//   - a request for help that no operator replied to is answered, and is put into
//     the next plan as it was before;
//   - a dispute nobody settled is ruled on: the claim is held to be disputed
//     until a operator checks it, and is put into the next plan to be checked.

// chairWord starts every line the commander writes when it chairs the room, so
// that a operator and a page tell a ruling from any other reply.
const chairWord = "COMMANDER:"

// maxChaired is how many open matters of one kind the commander rules on for one
// challenge in one tick. The rest wait for the next tick: the ladder must
// not be held up by a long room.
const maxChaired = 5

// chaired is what the commander found in the room and what it did about it. The
// matters it found are kept for the plan made in the same tick: the commander
// answering a request in the room is not the request being seen to, and a
// dispute it ruled on still has to be checked. The plan is told of them as it
// was before, whether or not they are still open on the board.
type chaired struct {
	// Requests are the requests for help no operator replied to.
	Requests []board.ChatMessage
	// Disputes are the open disputes nobody ruled on before.
	Disputes []board.Dispute
	// Answers and Rulings are how many of each the commander wrote.
	Answers, Rulings int
}

// chairTheRoom reads the room of a challenge and answers what is open in it.
// A challenge that is solved or parked has no work left for a ruling to
// guide: its room is left as it is.
func (q *Commander) chairTheRoom(ctx context.Context, c board.Challenge) chaired {
	var found chaired
	if c.Status == board.StatusSolved || c.Status == board.StatusParked {
		return found
	}
	requests, err := q.board.UnansweredHelp(ctx, c.ID)
	if err != nil {
		log.Printf("[commander] the requests for help in the room of %s could not be read: %v", c.ID, err)
	}
	runningPeers := 0
	if q.spawner != nil {
		runningPeers = q.spawner.RunningOperators(c.ID)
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
		log.Printf("[commander] the disputes in the room of %s could not be read: %v", c.ID, err)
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
	// tick is told of, whatever the commander just did about it.
	if q.disputes {
		found.Requests = requests
		if open, err := q.board.OpenDisputesOf(ctx, c.ID); err == nil {
			found.Disputes = open
		}
	}
	return found
}

// answerRequest answers a request for help no operator replied to, as a reply to
// the request, and marks it answered on the board. It says what the commander
// does about it: the request goes into the next division of work, and the operator
// that asked is told to work on something else meanwhile, so that it does not
// wait for the rest of its time.
//
// A request that was answered by a operator in between the reading and this moment
// is left to that answer. The line is the commander's own: no model is asked.
func (q *Commander) answerRequest(ctx context.Context, challengeID string, ask board.ChatMessage) bool {
	body := fmt.Sprintf("%s %s, I read your request (%s). It goes into the next division of work on this challenge: an operator that can answer it is sent, or the next plan names what to try. Keep working on something else until then; do not wait for it.",
		chairWord, ask.AuthorOperator, clipRunes(firstLine(ask.Body), 200))
	_, _, err := q.board.PostMessage(ctx, board.ChatMessage{
		Channel: challengeID, AuthorOperator: "commander", AuthorRole: "commander", Kind: board.MsgReply, Body: body, ReplyTo: ask.ID,
	})
	if err != nil {
		if err == board.ErrDuplicateMessage {
			return false
		}
		log.Printf("[commander] the request %s in the room of %s was not answered: %v", ask.ID, challengeID, err)
		return false
	}
	// Mark as commander_noted (not answered by a peer) so the commander does not
	// repeat this boilerplate ack while preserving peer-answer semantics.
	if err := q.board.NoteCommanderAck(ctx, ask.ID); err != nil {
		log.Printf("[commander] the request %s of %s was answered but not marked so: %v", ask.ID, challengeID, err)
	}
	log.Printf("[commander] answered the request %s of %s in the room", ask.ID, ask.AuthorOperator)
	return true
}

// ruleDispute rules on a dispute nobody settled. The commander takes a side only
// where the board says which side is right: the disputed message rests on a
// fact of the board, and another operator checked that fact. When the check
// refuted the fact, the commander sides with the operator that rebutted the message;
// when it confirmed the fact, with the operator that wrote it. Where no check says
// — nothing was checked, or the message rests on no fact — the commander takes no
// side: it holds the claim to be disputed until a operator checks it, and says so
// in the room. A claim that is disputed is not to be built on, and it goes
// into the next plan to be checked.
//
// The ruling is written as an answer to the message that was disputed, not to
// the rebuttal: an answer reaches the author of the message it answers before
// its next step, and the author of the disputed claim is the one who has to
// know how the commander ruled.
func (q *Commander) ruleDispute(ctx context.Context, challengeID string, d board.Dispute) bool {
	disputed, err := q.board.Message(ctx, d.Rebuttal.ReplyTo)
	if err != nil {
		log.Printf("[commander] the disputed message %s of %s could not be read: %v", d.Rebuttal.ReplyTo, challengeID, err)
		return false
	}
	body := q.rulingBody(ctx, challengeID, d, disputed)
	line, _, err := q.board.PostMessage(ctx, board.ChatMessage{
		Channel: challengeID, AuthorOperator: "commander", AuthorRole: "commander", Kind: board.MsgReply,
		Body: body, ReplyTo: disputed.ID,
	})
	if err != nil {
		if err == board.ErrDuplicateMessage {
			return false
		}
		log.Printf("[commander] the dispute %s in the room of %s was not ruled on: %v", d.Rebuttal.ID, challengeID, err)
		return false
	}
	if err := q.board.SaveRuling(ctx, board.Ruling{
		ChallengeID: challengeID, MessageID: d.Rebuttal.ID, LineID: line.ID, Body: body,
	}); err != nil {
		log.Printf("[commander] the ruling on %s of %s was not kept: %v", d.Rebuttal.ID, challengeID, err)
	}
	log.Printf("[commander] ruled on the dispute %s in the room of %s: disputed until checked", d.Rebuttal.ID, challengeID)
	return true
}

// rulingBody is what the commander says of a dispute nobody settled.
// Follows a bounded 3-phase conflict convergence protocol: once a dispute is
// raised, the claim is held DISPUTED until a single blind/independent check
// settles it and records a closing DECISION fact — preventing endless debate.
func (q *Commander) rulingBody(ctx context.Context, challengeID string, d board.Dispute, disputed *board.ChatMessage) string {
	why := clipRunes(firstLine(d.Rebuttal.Body), 300)
	switch q.sideOf(ctx, challengeID, disputed) {
	case sideRebuts:
		return fmt.Sprintf("%s %s disputes this (%s). The board says %s is right: the fact it rests on was checked and does not stand. I side with %s: do not build on this claim. [DECISION: REFUTED]",
			chairWord, d.Rebuttal.AuthorOperator, why, d.Rebuttal.AuthorOperator, d.Rebuttal.AuthorOperator)
	case sideAuthor:
		return fmt.Sprintf("%s %s disputes this (%s). The board says %s is right: the fact it rests on was checked by another operator and stands. I side with %s. [DECISION: CONFIRMED]",
			chairWord, d.Rebuttal.AuthorOperator, why, disputed.AuthorOperator, disputed.AuthorOperator)
	}
	return fmt.Sprintf("%s %s disputes this (%s). Until another operator checks it, this claim is DISPUTED: do not build on it. An operator is sent for one bounded blind check with the next plan (reply once with artifact-backed evidence; no open-ended debate).",
		chairWord, d.Rebuttal.AuthorOperator, why)
}

// sideNone, sideAuthor and sideRebuts say whose side the commander takes in a
// dispute: none, the author of the disputed message, or the operator that rebutted
// it.
type side int

const (
	sideNone side = iota
	sideAuthor
	sideRebuts
)

// sideOf says which side of a dispute the board supports. The disputed message
// may rest on facts of the board (based_on); a check of one of those facts by
// another operator says which operator is right. A refutation is the stronger finding,
// as on the board.
func (q *Commander) sideOf(ctx context.Context, challengeID string, disputed *board.ChatMessage) side {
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
// commander divides the work again because lines of the plan in force rest on
// conclusions another operator refuted. A operator at work on such a lead reads it
// before its next step, and goes by that lead no more.
func (q *Commander) announceUndermined(ctx context.Context, c board.Challenge, lines []board.PlanRole) {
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
	body := fmt.Sprintf("%s a conclusion these leads grew out of was checked and refuted: %s. The plan that sent operators at them no longer stands; I am dividing the work again. Do not go by those leads.",
		chairWord, strings.Join(leads, ", "))
	if _, _, err := q.board.PostMessage(ctx, board.ChatMessage{
		Channel: c.ID, AuthorOperator: "commander", AuthorRole: "commander", Kind: board.MsgPlan, Body: body,
		BasedOn: []board.RecordRef{{Kind: board.RecSignal, ID: leads[0]}},
	}); err != nil && err != board.ErrDuplicateMessage {
		log.Printf("[commander] the room of %s was not told that the plan no longer stands: %v", c.ID, err)
	}
}

// underminedLeads is the ids of the leads named that grew out of a conclusion
// another operator refuted. Such a lead is no direction for a operator.
func (q *Commander) underminedLeads(ctx context.Context, challengeID string, signals []board.RankedSignal) map[string]bool {
	ids := make([]string, len(signals))
	for i, s := range signals {
		ids[i] = s.ID
	}
	lines, err := q.board.LeadsRestingOnRefuted(ctx, challengeID, ids)
	if err != nil {
		log.Printf("[commander] the leads of %s could not be read for those that rest on a refuted conclusion: %v", challengeID, err)
		return nil
	}
	if len(lines) == 0 {
		return nil
	}
	return lines
}
