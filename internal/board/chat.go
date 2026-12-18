package board

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// The global discussion channel is named by this; a challenge channel by the
// challenge id.
const GlobalChannel = "global"

// Message kinds.
const (
	// MsgFinding: a milestone worth telling the others about.
	MsgFinding = "finding"
	// MsgHelp: a bee asks the room for help and keeps working until an answer
	// reaches it.
	MsgHelp = "help"
	// MsgReply: an answer to a help request or to a message.
	MsgReply = "reply"
	// MsgPlan: the queen's division of labour, written at the opening of a stage.
	MsgPlan = "plan"
	// MsgNote: an operator's own words.
	MsgNote = "note"
	// MsgSystem: the engine's own line (a flag accepted, a bee stopped).
	MsgSystem = "system"
)

// Help request states.
const (
	HelpOpen     = "open"
	HelpAnswered = "answered"
	HelpClosed   = "closed"
)

// ChatMessage is one line of a discussion room.
type ChatMessage struct {
	Channel    string      `json:"channel"`
	Seq        int64       `json:"seq"`
	ID         string      `json:"id"`
	AuthorBee  string      `json:"author_bee"`
	AuthorRole string      `json:"author_role"`
	Kind       string      `json:"kind"`
	Body       string      `json:"body"`
	ReplyTo    string      `json:"reply_to"`
	BasedOn    []RecordRef `json:"based_on"`
	ArtifactID string      `json:"artifact_id"`
	RelayOf    string      `json:"relay_of"`
	CreatedAt  int64       `json:"created_at"`
}

// Ref is the name of a message inside its channel: "<channel>#<seq>".
func (m ChatMessage) Ref() string { return m.Channel + "#" + strconv.FormatInt(m.Seq, 10) }

// ErrInvalidReplyTarget is returned when reply_to does not match any message
// in the same channel (by msg_... id, channel#seq ref, or #seq shorthand).
var ErrInvalidReplyTarget = errors.New("reply_to does not match any message in this channel")

// Errors a sender can be told.
var (
	ErrDuplicateMessage = errors.New("the same message was already posted in this room")
	ErrEmptyMessage     = errors.New("the message is empty")
)

var reBlank = regexp.MustCompile(`[^0-9A-Za-z\p{L}]+`)

// DedupKey reduces a body to the letters and digits that carry its meaning, in
// lower case. Two messages with one key say the same thing, whatever their
// spacing and punctuation.
func DedupKey(body string) string {
	key := reBlank.ReplaceAllString(strings.ToLower(body), "")
	return clipRunes(key, 500)
}

// PostMessage writes one message into a channel. It refuses an empty body and
// one that was already posted in the same channel (ErrDuplicateMessage), so a
// room never says the same thing twice whoever sends it.
//
// based_on are records the message says it rests on. Those that exist on the
// challenge become links from the message to the record (the message builds on
// the record); those that do not are dropped and returned. A reply is joined to
// the message it answers when that is a message of the same channel, and to
// nothing otherwise. The global channel is no challenge's own: a message there
// rests on no record and every reference is returned as dropped.
func (b *Board) PostMessage(ctx context.Context, m ChatMessage) (posted ChatMessage, dropped []RecordRef, err error) {
	body := strings.TrimSpace(m.Body)
	if body == "" {
		return m, nil, ErrEmptyMessage
	}
	if m.Channel == "" {
		m.Channel = GlobalChannel
	}
	// A channel is named after a challenge. A name that is no challenge has no
	// room, and a line posted there would be read by nobody.
	if m.Channel != GlobalChannel {
		if _, err := b.GetChallenge(ctx, m.Channel); err != nil {
			return m, nil, fmt.Errorf("no room %q: %w", m.Channel, err)
		}
	}
	key := DedupKey(body)
	tx, err := b.db.BeginTx(ctx, nil)
	if err != nil {
		return m, nil, err
	}
	defer func() { _ = tx.Rollback() }()
	var seq int64
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(seq), 0) FROM chat_messages WHERE channel = ?`, m.Channel).Scan(&seq); err != nil {
		return m, nil, err
	}
	// The check and the insert sit in one transaction on one connection, so two
	// bees posting one line at the same moment cannot both pass it.
	var n int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM chat_messages WHERE channel = ? AND dedup_key = ?`, m.Channel, key).Scan(&n); err != nil {
		return m, nil, err
	}
	if n > 0 {
		return m, nil, ErrDuplicateMessage
	}
	challengeID := m.Channel
	refs := m.BasedOn
	if m.Channel == GlobalChannel {
		// The global channel joins no records: what is said there is for every
		// challenge, and a record belongs to one.
		challengeID = ""
		dropped = append(dropped, refs...)
		refs = nil
	}
	for _, r := range refs {
		ok, err := recordExistsTx(ctx, tx, r.Kind, r.ID, challengeID)
		if err != nil {
			return m, nil, err
		}
		if !ok {
			dropped = append(dropped, r)
			continue
		}
	}
	kept := refs[:0:0]
	for _, r := range refs {
		if !containsRef(dropped, r) {
			kept = append(kept, r)
		}
	}
	m.BasedOn = kept
	refsJSON, _ := json.Marshal(kept)
	if m.ID == "" {
		m.ID = newID("msg")
	}
	m.ReplyTo = strings.TrimSpace(m.ReplyTo)
	if m.CreatedAt == 0 {
		m.CreatedAt = time.Now().Unix()
	}
	m.Seq = seq + 1
	m.Body = clipRunes(body, 4000)
	// Resolve reply_to: accept msg_... id, "<channel>#<seq>" ref, or "#<seq>"
	// shorthand (also plain integer seq). Return an explicit error if the caller
	// passed a non-empty reply_to that cannot be resolved, instead of silently
	// clearing it into an orphaned reply.
	if m.ReplyTo != "" {
		raw := m.ReplyTo
		var resolved string
		err := tx.QueryRowContext(ctx, `SELECT id FROM chat_messages WHERE id = ? AND channel = ?`, raw, m.Channel).Scan(&resolved)
		if errors.Is(err, sql.ErrNoRows) {
			seqStr := ""
			if strings.HasPrefix(raw, m.Channel+"#") {
				seqStr = strings.TrimPrefix(raw, m.Channel+"#")
			} else if strings.HasPrefix(raw, "#") {
				seqStr = strings.TrimPrefix(raw, "#")
			}
			if seqNum, perr := strconv.ParseInt(seqStr, 10, 64); perr == nil && seqNum > 0 {
				err = tx.QueryRowContext(ctx, `SELECT id FROM chat_messages WHERE channel = ? AND seq = ?`, m.Channel, seqNum).Scan(&resolved)
			}
		}
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return m, nil, err
		}
		if resolved == "" {
			return m, nil, fmt.Errorf("%w: %q", ErrInvalidReplyTarget, raw)
		}
		m.ReplyTo = resolved
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO chat_messages (channel, seq, id, author_bee, author_role, kind, body, reply_to, based_on_json, artifact_id, relay_of, dedup_key, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		m.Channel, m.Seq, m.ID, clipRunes(m.AuthorBee, 80), m.AuthorRole, m.Kind, m.Body, m.ReplyTo, string(refsJSON), m.ArtifactID, m.RelayOf, key, m.CreatedAt); err != nil {
		return m, nil, err
	}
	for _, r := range kept {
		if _, err := tx.ExecContext(ctx, `INSERT INTO links (src_kind, src_id, dst_kind, dst_id, kind, challenge_id, evidence, created_at)
			VALUES (?, ?, 'chat', ?, 'based_on', ?, 'based_on in a chat message', ?)`, r.Kind, r.ID, m.ID, challengeID, m.CreatedAt); err != nil {
			return m, nil, err
		}
	}
	if m.ReplyTo != "" && challengeID != "" {
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO links (src_kind, src_id, dst_kind, dst_id, kind, challenge_id, evidence, created_at)
			VALUES ('chat', ?, 'chat', ?, 'replies', ?, 'reply_to in a chat message', ?)`, m.ReplyTo, m.ID, challengeID, m.CreatedAt); err != nil {
			return m, nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return m, nil, err
	}
	// The room is part of what the board shows a bee, so a new line ends the
	// life of the cached view like any other write.
	if challengeID != "" {
		b.bumpVersion(ctx, challengeID)
	}
	if m.Kind == MsgHelp {
		_ = b.OpenHelp(ctx, m)
	}
	return m, dropped, nil
}

func recordExistsTx(ctx context.Context, tx *sql.Tx, kind, id, challengeID string) (bool, error) {
	if id == "" || challengeID == "" {
		return false, nil
	}
	var n int
	var err error
	switch kind {
	case RecFact:
		err = tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM facts WHERE id = ? AND challenge_id = ?`, id, challengeID).Scan(&n)
	case RecSignal:
		err = tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM signals WHERE id = ? AND challenge_id = ?`, id, challengeID).Scan(&n)
	case RecDead:
		err = tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM dead_ends WHERE id = ? AND challenge_id = ?`, id, challengeID).Scan(&n)
	case RecChat:
		err = tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM chat_messages WHERE id = ? AND channel = ?`, id, challengeID).Scan(&n)
	}
	return n > 0, err
}

func containsRef(list []RecordRef, r RecordRef) bool {
	for _, x := range list {
		if x == r {
			return true
		}
	}
	return false
}

// OpenHelp opens a help request for a message that asks for help.
func (b *Board) OpenHelp(ctx context.Context, m ChatMessage) error {
	_, err := b.db.ExecContext(ctx, `INSERT OR IGNORE INTO help_requests (message_id, channel, bee_id, status, reply_count, created_at, updated_at)
		VALUES (?, ?, ?, 'open', 0, ?, ?)`, m.ID, m.Channel, m.AuthorBee, m.CreatedAt, time.Now().Unix())
	return err
}

// NoteHelpReply counts a reply under its request and marks it answered.
func (b *Board) NoteHelpReply(ctx context.Context, messageID string) error {
	_, err := b.db.ExecContext(ctx, `UPDATE help_requests SET reply_count = reply_count + 1,
		status = CASE WHEN status = 'open' THEN 'answered' ELSE status END, updated_at = ? WHERE message_id = ?`,
		time.Now().Unix(), messageID)
	return err
}

// CloseHelp closes a help request: the bee that asked says it is done, or it
// left without saying so.
func (b *Board) CloseHelp(ctx context.Context, messageID, status string) error {
	if status != HelpClosed && status != HelpAnswered {
		status = HelpClosed
	}
	_, err := b.db.ExecContext(ctx, `UPDATE help_requests SET status = ?, updated_at = ? WHERE message_id = ?`, status, time.Now().Unix(), messageID)
	return err
}

// CloseHelpOf closes every open request of one bee, when the bee leaves.
func (b *Board) CloseHelpOf(ctx context.Context, beeID string) error {
	_, err := b.db.ExecContext(ctx, `UPDATE help_requests SET status = 'closed', updated_at = ? WHERE bee_id = ? AND status IN ('open', 'answered')`, time.Now().Unix(), beeID)
	return err
}

// MarkBeeRead records that a bee has been handed a message, so it is not told
// the same line twice.
func (b *Board) MarkBeeRead(ctx context.Context, beeID, messageID string) error {
	_, err := b.db.ExecContext(ctx, `INSERT OR IGNORE INTO chat_reads (bee_id, message_id) VALUES (?, ?)`, beeID, messageID)
	return err
}

// MarkAllReadFor seeds a newly spawned operator's read cursor to cover every
// existing message in its challenge room (already summarized in RenderCompactBoard)
// and older global broadcasts, while leaving the latest 10 HQ Broadcast (global)
// messages unread so newly launched operators still see recent cross-challenge tips.
func (b *Board) MarkAllReadFor(ctx context.Context, beeID, challengeID string) error {
	if _, err := b.db.ExecContext(ctx, `INSERT OR IGNORE INTO chat_reads (bee_id, message_id)
		SELECT ?, id FROM chat_messages WHERE channel = ?`, beeID, challengeID); err != nil {
		return err
	}
	_, err := b.db.ExecContext(ctx, `INSERT OR IGNORE INTO chat_reads (bee_id, message_id)
		SELECT ?, id FROM chat_messages
		WHERE channel = ?
		  AND id NOT IN (SELECT id FROM chat_messages WHERE channel = ? ORDER BY seq DESC LIMIT 10)`,
		beeID, GlobalChannel, GlobalChannel)
	return err
}

// Message is one message by id.
func (b *Board) Message(ctx context.Context, id string) (*ChatMessage, error) {
	m, err := scanMessage(b.db.QueryRowContext(ctx, messageSelect+` WHERE id = ?`, id).Scan)
	if err != nil {
		return nil, err
	}
	return &m, nil
}

// MessagesOf returns a channel's messages from seq after onwards, oldest first.
// after 0 is the whole channel.
func (b *Board) MessagesOf(ctx context.Context, channel string, after int64) ([]ChatMessage, error) {
	rows, err := b.db.QueryContext(ctx, messageSelect+` WHERE channel = ? AND seq > ? ORDER BY seq ASC`, channel, after)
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

const messageSelect = `SELECT channel, seq, id, author_bee, author_role, kind, body, reply_to, based_on_json, artifact_id, relay_of, created_at FROM chat_messages`

func scanMessage(scan func(dest ...any) error) (ChatMessage, error) {
	var m ChatMessage
	var refs string
	err := scan(&m.Channel, &m.Seq, &m.ID, &m.AuthorBee, &m.AuthorRole, &m.Kind, &m.Body, &m.ReplyTo, &refs, &m.ArtifactID, &m.RelayOf, &m.CreatedAt)
	if err != nil {
		return m, err
	}
	_ = json.Unmarshal([]byte(refs), &m.BasedOn)
	return m, nil
}

// UnreadFor returns the messages of two channels that a bee has not been
// handed yet: its challenge's and the global one. A reply to its own help
// request comes first, whatever channel it is in.
func (b *Board) UnreadFor(ctx context.Context, beeID, challengeID string) ([]ChatMessage, error) {
	rows, err := b.db.QueryContext(ctx, `SELECT m.channel, m.seq, m.id, m.author_bee, m.author_role, m.kind, m.body, m.reply_to, m.based_on_json, m.artifact_id, m.relay_of, m.created_at
		FROM chat_messages m
		WHERE m.channel IN (?, ?)
		  AND NOT EXISTS (SELECT 1 FROM chat_reads r WHERE r.bee_id = ? AND r.message_id = m.id)
		  AND m.author_bee <> ?
		ORDER BY m.seq ASC`, challengeID, GlobalChannel, beeID, beeID)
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

// Channels is the list of channels that hold at least one message, with how
// many each holds.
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
		if err := rows.Scan(&ch, &n); err != nil {
			return nil, err
		}
		out[ch] = n
	}
	return out, rows.Err()
}

// HelpRequests lists help requests by state.
func (b *Board) HelpRequests(ctx context.Context, status string) ([]HelpRequest, error) {
	rows, err := b.db.QueryContext(ctx, helpSelect+` WHERE status = ? ORDER BY created_at ASC`, status)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []HelpRequest
	for rows.Next() {
		h, err := scanHelp(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

// AllHelpRequests is every help request of the board, whatever its state,
// oldest first. HelpRequests asks for one state; this is what a page lists.
func (b *Board) AllHelpRequests(ctx context.Context) ([]HelpRequest, error) {
	rows, err := b.db.QueryContext(ctx, helpSelect+` ORDER BY created_at ASC, rowid ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []HelpRequest
	for rows.Next() {
		h, err := scanHelp(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

// HelpRequest is one help request and how it stands.
type HelpRequest struct {
	MessageID  string `json:"message_id"`
	Channel    string `json:"channel"`
	BeeID      string `json:"bee_id"`
	Status     string `json:"status"`
	ReplyCount int    `json:"reply_count"`
	CreatedAt  int64  `json:"created_at"`
}

const helpSelect = `SELECT message_id, channel, bee_id, status, reply_count, created_at FROM help_requests`

func scanHelp(scan func(dest ...any) error) (HelpRequest, error) {
	var h HelpRequest
	err := scan(&h.MessageID, &h.Channel, &h.BeeID, &h.Status, &h.ReplyCount, &h.CreatedAt)
	return h, err
}

// SolvedChallenges is the list of challenges that carry an accepted flag.
func (b *Board) SolvedChallenges(ctx context.Context) ([]string, error) {
	rows, err := b.db.QueryContext(ctx, `SELECT id FROM challenges WHERE status = 'solved' ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}
