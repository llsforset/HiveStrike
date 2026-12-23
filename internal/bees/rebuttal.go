package bees

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/llsforset/HiveStrike/internal/board"
)

// How a bee rebuts what another bee said, from its final report.

// rebuttalIn is one rebuttal of a bee's final report.
type rebuttalIn struct {
	// To is the id of the message disputed (msg_...).
	To string `json:"to"`
	// Body is why the bee holds the message to be wrong, in its own words.
	Body string `json:"body"`
}

// postRebuttals posts the rebuttals of a bee's final report to the room, each
// as an answer to the message it disputes and under the bee's own name, so
// that the bee which wrote the message is handed it before its next step.
//
// A rebuttal is posted only when it names a message of the challenge's room
// and carries no flag. It is not one of the notes a bee is limited to: this
// is the bee's last word, and the limit is there for its work. With the
// rebuttal switch off nothing is posted.
func (sr *SwarmRunner) postRebuttals(ctx context.Context, ch board.Challenge, beeID, role, report string) {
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
		sr.postRebuttal(ctx, ch.ID, beeID, role, r)
	}
}

// postRebuttal posts one rebuttal.
func (sr *SwarmRunner) postRebuttal(ctx context.Context, challengeID, beeID, role string, r rebuttalIn) {
	to, body := strings.TrimSpace(r.To), strings.TrimSpace(r.Body)
	if to == "" || body == "" {
		return
	}
	// The message disputed must be one of this challenge's room: resolve by
	// msg_... id, "<channel>#<seq>", "#<seq>", or bare seq.
	disputed, err := sr.board.ResolveMessage(ctx, challengeID, to)
	if err != nil || disputed == nil || disputed.Channel != challengeID {
		sr.logf("[chat] %s rebuttal dropped: target %q not found in %s (%v)", beeID, to, challengeID, err)
		return
	}
	if len([]rune(body)) > 1000 {
		body = string([]rune(body)[:1000])
	}
	if flagIn(body) {
		sr.logf("[chat] %s rebutted %s with a flag in the words: not posted", beeID, to)
		return
	}
	msg, _, err := sr.board.PostMessage(ctx, board.ChatMessage{
		Channel: challengeID, AuthorBee: beeID, AuthorRole: role, Kind: board.MsgReply, Body: body, ReplyTo: disputed.ID,
	})
	if err != nil {
		sr.logf("[chat] the rebuttal of %s to %s was not posted: %v", beeID, to, err)
		return
	}
	// The board is told that this reply is a rebuttal, so that a dispute
	// is told from any other reply.
	if err := sr.board.MarkRebuttal(ctx, msg.ID); err != nil {
		sr.logf("[chat] the rebuttal of %s to %s was posted but not marked: %v", beeID, to, err)
	}
	sr.logf("[chat] %s rebutted %s: %s", beeID, to, clip(firstLine(body), 160))
}
