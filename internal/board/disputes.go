package board

import (
	"context"
	"strings"
)

// What the queen is told of a room before it plans: the help requests no bee
// answered, and the disputes nobody settled.

// messagesOfQuery reads messages with the columns messageSelect names, from
// a query that starts after "FROM chat_messages" and names the table m.
func (b *Board) messagesOfQuery(ctx context.Context, fromWhere string, args ...any) ([]ChatMessage, error) {
	// messageSelect is "SELECT <columns> FROM chat_messages": the same
	// columns, each of the table named m, so that a query that joins the
	// messages to themselves is not ambiguous.
	columns := messageSelect[len("SELECT ") : len(messageSelect)-len(" FROM chat_messages")]
	qualified := make([]string, 0, 12)
	for _, c := range strings.Split(columns, ", ") {
		qualified = append(qualified, "m."+c)
	}
	rows, err := b.db.QueryContext(ctx, "SELECT "+strings.Join(qualified, ", ")+" FROM chat_messages m "+fromWhere, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ChatMessage
	for rows.Next() {
		m, err := scanMessage(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// UnansweredHelp lists the help requests of a challenge that no bee answered
// and whose bee is still at work, oldest first. A request is answered the
// moment a bee replies to it (its state on the board is then no longer open),
// and closed when the bee that asked leaves; both are the board's own record
// of the request, so nothing is inferred from the messages here. A request
// for another bee is read apart (OpenBeeRequests) and is not listed here.
func (b *Board) UnansweredHelp(ctx context.Context, challengeID string) ([]ChatMessage, error) {
	return b.messagesOfQuery(ctx, `WHERE m.channel = ? AND m.kind = ? AND m.body NOT LIKE ?
		  AND EXISTS (SELECT 1 FROM help_requests h WHERE h.message_id = m.id AND h.status = ?)
		ORDER BY m.seq`, challengeID, MsgHelp, BeeRequestPrefix+" %", HelpOpen)
}

// MarkRebuttal says that a message of a room is a rebuttal: a reply that
// says another message is wrong.
func (b *Board) MarkRebuttal(ctx context.Context, messageID string) error {
	m, err := b.Message(ctx, messageID)
	if err != nil {
		return err
	}
	_, err = b.db.ExecContext(ctx, `INSERT OR IGNORE INTO rebuttals (message_id, challenge_id) VALUES (?, ?)`, messageID, m.Channel)
	return err
}

// OpenDisputes lists the rebuttals of a challenge whose author of the
// rebutted message never answered, oldest first. A reply of that author to
// the rebuttal settles it, whatever it says.
func (b *Board) OpenDisputes(ctx context.Context, challengeID string) ([]ChatMessage, error) {
	return b.messagesOfQuery(ctx, `JOIN rebuttals rb ON rb.message_id = m.id
		JOIN chat_messages disputed ON disputed.id = m.reply_to
		WHERE rb.challenge_id = ? AND m.channel = ?
		  AND disputed.author_bee != m.author_bee
		  AND NOT EXISTS (SELECT 1 FROM chat_messages a WHERE a.channel = m.channel AND a.reply_to = m.id AND a.author_bee = disputed.author_bee)
		ORDER BY m.seq`, challengeID, challengeID)
}

// Dispute is one rebuttal whose author of the rebutted message never
// answered it: what was said, and whose word it disputes.
type Dispute struct {
	Rebuttal ChatMessage
	// Disputed is the author of the message the rebuttal answers.
	Disputed string
}

// OpenDisputesOf lists the open disputes of a challenge with the author of
// the disputed message, oldest first.
func (b *Board) OpenDisputesOf(ctx context.Context, challengeID string) ([]Dispute, error) {
	rebuttals, err := b.OpenDisputes(ctx, challengeID)
	if err != nil {
		return nil, err
	}
	out := make([]Dispute, 0, len(rebuttals))
	for _, r := range rebuttals {
		disputed, err := b.Message(ctx, r.ReplyTo)
		if err != nil {
			return nil, err
		}
		out = append(out, Dispute{Rebuttal: r, Disputed: disputed.AuthorBee})
	}
	return out, nil
}
