package board

import (
	"context"
	"regexp"
	"strings"
)

// A bee may ask the queen for another bee: which role, and why. The request
// is a help request in the room of the challenge, and the queen answers it
// there with a reply.

// BeeRequestPrefix starts the body of a bee's request for another bee.
const BeeRequestPrefix = "BEE REQUEST"

// reBeeRequest reads the role out of such a body.
var reBeeRequest = regexp.MustCompile(`(?s)^` + BeeRequestPrefix + ` \(([^)]*)\): (.*)`)

// beeRequest is the body of a request for a bee, or false when the message is
// not one.
func splitBeeRequest(body string) (role, reason string, ok bool) {
	m := reBeeRequest.FindStringSubmatch(strings.TrimSpace(body))
	if m == nil {
		return "", "", false
	}
	return strings.TrimSpace(m[1]), strings.TrimSpace(m[2]), true
}

// BeeRequest is a bee's request for another bee, as the queen reads it.
type BeeRequest struct {
	ID     string
	BeeID  string
	Role   string
	Reason string
}

// OpenBeeRequests lists the requests for a bee in the room of a challenge
// that the queen has not answered yet, oldest first.
//
// A request is answered when the queen wrote a reply to it in the same room.
// The state of the help request is not what decides: the bee that asked may
// have ended, which closes its help requests, and its request is still one
// the queen owes an answer to.
func (b *Board) OpenBeeRequests(ctx context.Context, challengeID string) ([]BeeRequest, error) {
	rows, err := b.db.QueryContext(ctx, `
		SELECT m.id, m.author_bee, m.body FROM chat_messages m
		WHERE m.channel = ? AND m.kind = ? AND m.body LIKE ?
		  AND NOT EXISTS (SELECT 1 FROM chat_messages a
		                  WHERE a.channel = m.channel AND a.kind = ? AND a.reply_to = m.id AND a.author_bee = 'queen')
		ORDER BY m.seq`, challengeID, MsgHelp, BeeRequestPrefix+" %", MsgReply)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []BeeRequest
	for rows.Next() {
		var id, bee, body string
		if err := rows.Scan(&id, &bee, &body); err != nil {
			return nil, err
		}
		role, reason, ok := splitBeeRequest(body)
		if !ok {
			continue
		}
		out = append(out, BeeRequest{ID: id, BeeID: bee, Role: role, Reason: reason})
	}
	return out, rows.Err()
}
