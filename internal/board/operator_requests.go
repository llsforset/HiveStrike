package board

import (
	"context"
	"regexp"
	"strings"
)

// An operator may ask the Commander for another operator: which role, and why.
// The request is a help request in the room of the challenge, and the Commander
// answers it there with a reply.

// OperatorRequestPrefix starts the body of an operator's request for another operator.
const OperatorRequestPrefix = "OPERATOR REQUEST"

// reOperatorRequest reads the role out of an operator request body.
var reOperatorRequest = regexp.MustCompile(`(?s)^` + OperatorRequestPrefix + ` \(([^)]*)\): (.*)`)

// splitOperatorRequest parses the body of a request for an operator, or returns false.
func splitOperatorRequest(body string) (role, reason string, ok bool) {
	m := reOperatorRequest.FindStringSubmatch(strings.TrimSpace(body))
	if m == nil {
		return "", "", false
	}
	return strings.TrimSpace(m[1]), strings.TrimSpace(m[2]), true
}

// OperatorRequest is an operator's request for another operator, as the Commander reads it.
type OperatorRequest struct {
	ID         string
	OperatorID string
	Role       string
	Reason     string
}

// OpenOperatorRequests lists the requests for an operator in the room of a challenge
// that the Commander has not answered yet, oldest first.
func (b *Board) OpenOperatorRequests(ctx context.Context, challengeID string) ([]OperatorRequest, error) {
	rows, err := b.db.QueryContext(ctx, `
		SELECT m.id, m.author_operator, m.body FROM chat_messages m
		WHERE m.channel = ? AND m.kind = ? AND m.body LIKE ?
		  AND NOT EXISTS (SELECT 1 FROM chat_messages a
		                  WHERE a.channel = m.channel AND a.kind = ? AND a.reply_to = m.id AND a.author_operator = 'commander')
		ORDER BY m.seq`, challengeID, MsgHelp, OperatorRequestPrefix+" %", MsgReply)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []OperatorRequest
	for rows.Next() {
		var id, opID, body string
		if err := rows.Scan(&id, &opID, &body); err != nil {
			return nil, err
		}
		role, reason, ok := splitOperatorRequest(body)
		if !ok {
			continue
		}
		out = append(out, OperatorRequest{ID: id, OperatorID: opID, Role: role, Reason: reason})
	}
	return out, rows.Err()
}
