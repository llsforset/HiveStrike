package operators

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/llsforset/blacklance/internal/board"
)

// How a operator that ends hands its work over.

// Stuck and NextStep are what a operator says in its final report of where it is
// stuck and what it advises as the next step. A operator that ends leaves them so
// that the operator that takes its place does not begin again: what it was in the
// middle of is not among the facts, the leads and the dead ends.
type operatorHandover struct {
	Stuck    string `json:"stuck"`
	NextStep string `json:"next_step"`
}

// maxHandoverRunes is how much of each of the two is said in the room.
const maxHandoverRunes = 600

// postHandover says in the room where a operator that ended was stuck and what it
// advises as the next step. It is said under the operator's own name and rests on
// the lead the operator held, so that the operators that go by that lead read it, and
// the commander sees it with the lead. A report that says neither says nothing.
func (sr *SquadRunner) postHandover(ctx context.Context, ch board.Challenge, operatorID, role, lead, report string) {
	var h operatorHandover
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
		sr.logf("[chat] %s does not say in the room where it is stuck: the words carry a flag", operatorID)
		return
	}
	msg := board.ChatMessage{
		Channel: ch.ID, AuthorOperator: operatorID, AuthorRole: role, Kind: board.MsgFinding, Body: body,
	}
	if lead != "" {
		msg.BasedOn = []board.RecordRef{{Kind: board.RecSignal, ID: lead}}
	}
	if _, _, err := sr.board.PostMessage(ctx, msg); err != nil {
		if err != board.ErrDuplicateMessage {
			sr.logf("[chat] the handover of %s was not said in the room: %v", operatorID, err)
		}
		return
	}
	sr.logf("[chat] %s handed its work over: %s", operatorID, clip(board.FirstLine(body), 160))
}

// concludeNoteOfOperator is what the squad adds to the request for a operator's last
// report when its time runs out: the handover, which the runtime knows
// nothing of.
func concludeNoteOfOperator() string {
	return "Say too, in \"stuck\", where you are stuck, and in \"next_step\", what you advise the operator that takes your place to try."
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
