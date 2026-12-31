package board

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const GlobalChannel = "global"

const (
	MsgNote      = "note"
	MsgKeyAsset  = "key_asset"
	MsgPeer      = "peer"
	MsgCommander = "commander"
	MsgCouncil   = "council"
	MsgReply     = "reply"
)

type ChatMessage struct {
	Channel        string `json:"channel"`
	Seq            int64  `json:"seq"`
	ID             string `json:"id"`
	AuthorOperator string `json:"author_operator"`
	AuthorRole     string `json:"author_role"`
	Kind           string `json:"kind"`
	Body           string `json:"body"`
	ReplyTo        string `json:"reply_to"`
	ArtifactID     string `json:"artifact_id"`
	CreatedAt      int64  `json:"created_at"`
}

func (m ChatMessage) Ref() string { return m.Channel + "#" + strconv.FormatInt(m.Seq, 10) }

var ErrDuplicateMessage = errors.New("duplicate message")

var reBlank = regexp.MustCompile(`[^0-9A-Za-z\p{L}]+`)

func DedupKey(body string) string {
	return strings.ToLower(strings.TrimSpace(reBlank.ReplaceAllString(body, " ")))
}

// PostMessage appends one lightweight peer pulse or [KEY ASSET] notification.
func (b *Board) PostMessage(ctx context.Context, m ChatMessage) (ChatMessage, error) {
	m.Channel = strings.TrimSpace(m.Channel)
	m.Body = strings.TrimSpace(m.Body)
	if m.Channel == "" || m.Body == "" {
		return ChatMessage{}, errors.New("chat: channel and body are required")
	}
	if m.Kind == "" {
		m.Kind = MsgNote
	}
	if m.ID == "" {
		m.ID = newID("msg")
	}
	if m.CreatedAt == 0 {
		m.CreatedAt = time.Now().Unix()
	}
	dkey := DedupKey(m.Body)
	runID := b.CurrentRunID()

	tx, err := b.db.BeginTx(ctx, nil)
	if err != nil {
		return ChatMessage{}, err
	}
	defer func() { _ = tx.Rollback() }()

	if dkey != "" {
		var existing int
		_ = tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM chat_messages WHERE channel=? AND dedup_key=?`, m.Channel, dkey).Scan(&existing)
		if existing > 0 {
			return ChatMessage{}, ErrDuplicateMessage
		}
	}
	var maxSeq int64
	_ = tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(seq), 0) FROM chat_messages WHERE channel=?`, m.Channel).Scan(&maxSeq)
	m.Seq = maxSeq + 1

	_, err = tx.ExecContext(ctx, `
		INSERT INTO chat_messages (channel, seq, id, author_operator, author_role, kind, body, reply_to, artifact_id, dedup_key, run_id, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		m.Channel, m.Seq, m.ID, m.AuthorOperator, m.AuthorRole, m.Kind,
		clipRunes(m.Body, 1200), m.ReplyTo, m.ArtifactID, dkey, runID, m.CreatedAt)
	if err != nil {
		return ChatMessage{}, err
	}
	if err := tx.Commit(); err != nil {
		return ChatMessage{}, err
	}
	return m, nil
}

// BroadcastKeyAsset emits a concise [KEY ASSET] pulse into a challenge channel
// so sibling operators immediately learn about new credentials, footholds, or
// verified pivots without polling full chat history.
func (b *Board) BroadcastKeyAsset(ctx context.Context, challengeID, operatorID, kind, title, artifactID string) {
	body := fmt.Sprintf("[KEY ASSET][%s] %s", kind, clipRunes(title, 180))
	if artifactID != "" {
		body += " (art=" + artifactID + ")"
	}
	_, _ = b.PostMessage(ctx, ChatMessage{
		Channel:        challengeID,
		AuthorOperator: operatorID,
		Kind:           MsgKeyAsset,
		Body:           body,
		ArtifactID:     artifactID,
	})
}

const chatSelect = `SELECT channel, seq, id, author_operator, author_role, kind, body, reply_to, artifact_id, created_at FROM chat_messages`

func scanChat(scan func(dest ...any) error) (ChatMessage, error) {
	var m ChatMessage
	err := scan(&m.Channel, &m.Seq, &m.ID, &m.AuthorOperator, &m.AuthorRole, &m.Kind, &m.Body, &m.ReplyTo, &m.ArtifactID, &m.CreatedAt)
	return m, err
}

func (b *Board) MessagesOf(ctx context.Context, channel string, after int64) ([]ChatMessage, error) {
	rows, err := b.db.QueryContext(ctx, chatSelect+` WHERE channel=? AND seq>? ORDER BY seq ASC LIMIT 200`, channel, after)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ChatMessage
	for rows.Next() {
		m, err := scanChat(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// UnreadFor returns only recent unread peer pulses and [KEY ASSET] broadcasts
// for operatorID on challengeID (capped to 6 latest items to prevent flood).
func (b *Board) UnreadFor(ctx context.Context, operatorID, challengeID string) ([]ChatMessage, error) {
	rows, err := b.db.QueryContext(ctx, chatSelect+`
		WHERE channel IN (?, ?)
		  AND author_operator != ?
		  AND id NOT IN (SELECT message_id FROM chat_reads WHERE operator_id = ?)
		ORDER BY created_at DESC, seq DESC LIMIT 6`,
		challengeID, GlobalChannel, operatorID, operatorID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ChatMessage
	for rows.Next() {
		m, err := scanChat(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	// Reverse to chronological order.
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out, rows.Err()
}

func (b *Board) MarkOperatorReadBatch(ctx context.Context, operatorID string, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	tx, err := b.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for _, id := range ids {
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO chat_reads (operator_id, message_id) VALUES (?, ?)`, operatorID, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (b *Board) MarkAllReadFor(ctx context.Context, operatorID, challengeID string) error {
	_, err := b.db.ExecContext(ctx, `
		INSERT OR IGNORE INTO chat_reads (operator_id, message_id)
		SELECT ?, id FROM chat_messages WHERE channel IN (?, ?)`,
		operatorID, challengeID, GlobalChannel)
	return err
}

func (b *Board) Channels(ctx context.Context) (map[string]int, error) {
	rows, err := b.db.QueryContext(ctx, `SELECT channel, COUNT(*) FROM chat_messages GROUP BY channel`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var ch string
		var n int
		if err := rows.Scan(&ch, &n); err == nil {
			out[ch] = n
		}
	}
	return out, rows.Err()
}

func (b *Board) SolvedChallenges(ctx context.Context) ([]string, error) {
	rows, err := b.db.QueryContext(ctx, `SELECT id FROM challenges WHERE status='solved' ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err == nil {
			out = append(out, id)
		}
	}
	return out, rows.Err()
}
