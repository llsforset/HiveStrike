package bees

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/llsforset/HiveStrike/internal/board"
)

// How a bee that ends hands its work over.

// Stuck and NextStep are what a bee says in its final report of where it is
// stuck and what it advises as the next step. A bee that ends leaves them so
// that the bee that takes its place does not begin again: what it was in the
// middle of is not among the facts, the leads and the dead ends.
type beeHandover struct {
	Stuck    string `json:"stuck"`
	NextStep string `json:"next_step"`
}

// maxHandoverRunes is how much of each of the two is said in the room.
const maxHandoverRunes = 600

// postHandover says in the room where a bee that ended was stuck and what it
// advises as the next step. It is said under the bee's own name and rests on
// the lead the bee held, so that the bees that go by that lead read it, and
// the queen sees it with the lead. A report that says neither says nothing.
func (sr *SwarmRunner) postHandover(ctx context.Context, ch board.Challenge, beeID, role, lead, report string) {
	var h beeHandover
	jsonStr := extractJSON(report)
	if jsonStr == "" {
		return
	}
	if err := json.Unmarshal([]byte(jsonStr), &h); err != nil {
		return
	}
	stuck, next := strings.TrimSpace(h.Stuck), strings.TrimSpace(h.NextStep)
	if stuck == "" && next == "" {
		return
	}
	body := handoverText(stuck, next)
	if flagIn(body) {
		sr.logf("[chat] %s does not say in the room where it is stuck: the words carry a flag", beeID)
		return
	}
	msg := board.ChatMessage{
		Channel: ch.ID, AuthorBee: beeID, AuthorRole: role, Kind: board.MsgFinding, Body: body,
	}
	if lead != "" {
		msg.BasedOn = []board.RecordRef{{Kind: board.RecSignal, ID: lead}}
	}
	if _, _, err := sr.board.PostMessage(ctx, msg); err != nil {
		if err != board.ErrDuplicateMessage {
			sr.logf("[chat] the handover of %s was not said in the room: %v", beeID, err)
		}
		return
	}
	sr.logf("[chat] %s handed its work over: %s", beeID, clip(firstLine(body), 160))
}

// concludeNoteOfBee is what the swarm adds to the request for a bee's last
// report when its time runs out: the handover, which the runtime knows
// nothing of.
func concludeNoteOfBee() string {
	return "Say too, in \"stuck\", where you are stuck, and in \"next_step\", what you advise the bee that takes your place to try."
}

// handoverText is what one handover says.
func handoverText(stuck, next string) string {
	var sb strings.Builder
	if stuck != "" {
		sb.WriteString("I am stopping here, stuck: " + clip(stuck, maxHandoverRunes) + ".")
	}
	if next != "" {
		if sb.Len() > 0 {
			sb.WriteString(" ")
		}
		sb.WriteString("What I advise as the next step: " + clip(next, maxHandoverRunes) + ".")
	}
	return sb.String()
}
