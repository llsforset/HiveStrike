package operators

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/llsforset/blacklance/internal/board"
)

// How a operator rebuts what another operator said, from its final report.

// rebuttalIn is one rebuttal of a operator's final report.
type rebuttalIn struct {
	// To is the id of the message disputed (msg_...).
	To string `json:"to"`
	// Body is why the operator holds the message to be wrong, in its own words.
	Body string `json:"body"`
}

// postRebuttals posts the rebuttals of a operator's final report to the room, each
// as an answer to the message it disputes and under the operator's own name, so
// that the operator which wrote the message is handed it before its next step.
//
// A rebuttal is posted only when it names a message of the challenge's room
// and carries no flag. It is not one of the notes a operator is limited to: this
// is the operator's last word, and the limit is there for its work. With the
// rebuttal switch off nothing is posted.
func (sr *SquadRunner) postRebuttals(ctx context.Context, ch board.Challenge, operatorID, role, report string) {
	if !sr.features.Rebuttals || report == "" {
		return
	}
	jsonStr := extractJSON(report)
	if jsonStr == "" {
		return
	}
	var out struct {
		Rebuttals []rebuttalIn `json:"rebuttals"`
	}
	if err := json.Unmarshal([]byte(jsonStr), &out); err != nil {
		return
	}
	for _, r := range out.Rebuttals {
		sr.postRebuttal(ctx, ch.ID, operatorID, role, r)
	}
}

// postRebuttal posts one rebuttal.
func (sr *SquadRunner) postRebuttal(ctx context.Context, challengeID, operatorID, role string, r rebuttalIn) {
	to, body := strings.TrimSpace(r.To), strings.TrimSpace(r.Body)
	if to == "" || body == "" {
		return
	}
	// The message disputed must be one of this challenge's room: resolve by
	// msg_... id, "<channel>#<seq>", "#<seq>", or bare seq.
	disputed, err := sr.board.ResolveMessage(ctx, challengeID, to)
	if err != nil || disputed == nil || disputed.Channel != challengeID {
		sr.logf("[chat] %s rebuttal dropped: target %q not found in %s (%v)", operatorID, to, challengeID, err)
		return
	}
	if len([]rune(body)) > 1000 {
		body = string([]rune(body)[:1000])
	}
	if flagIn(body) {
		sr.logf("[chat] %s rebutted %s with a flag in the words: not posted", operatorID, to)
		return
	}
	msg, _, err := sr.board.PostMessage(ctx, board.ChatMessage{
		Channel: challengeID, AuthorOperator: operatorID, AuthorRole: role, Kind: board.MsgReply, Body: body, ReplyTo: disputed.ID,
	})
	if err != nil {
		sr.logf("[chat] the rebuttal of %s to %s was not posted: %v", operatorID, to, err)
		return
	}
	// The board is told that this reply is a rebuttal, so that a dispute
	// is told from any other reply.
	if err := sr.board.MarkRebuttal(ctx, msg.ID); err != nil {
		sr.logf("[chat] the rebuttal of %s to %s was posted but not marked: %v", operatorID, to, err)
	}
	sr.logf("[chat] %s rebutted %s: %s", operatorID, to, clip(board.FirstLine(body), 160))
}
