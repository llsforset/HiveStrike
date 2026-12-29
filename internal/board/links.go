package board

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
)

// Record kinds that can be joined by a link, read by a operator or named in a
// report. Each is the table the record lives in.
const (
	RecFact   = "fact"
	RecSignal = "signal"
	RecDead   = "dead_end"
	RecChat   = "chat"
)

// LinkKind says how two records are joined, and so where the relation is
// written down.
const (
	// LinkBasedOn: the author of the destination says it built on the source.
	// A operator writes that in its final report (based_on) or in a chat message;
	// the engine checks that each named record is on the same challenge.
	LinkBasedOn = "based_on"
	// LinkReplies: a chat message answers another chat message.
	LinkReplies = "replies"
	// LinkEvidence: both records carry the same evidence artifact id. The
	// artifact id is a column of each record, so the pair is a fact of the
	// board; the engine derives nothing else.
	LinkEvidence = "same_evidence"
)

// Link is one relation between two records of one challenge.
type Link struct {
	ID          int64  `json:"id"`
	SrcKind     string `json:"src_kind"`
	SrcID       string `json:"src_id"`
	DstKind     string `json:"dst_kind"`
	DstID       string `json:"dst_id"`
	Kind        string `json:"kind"`
	ChallengeID string `json:"challenge_id"`
	Evidence    string `json:"evidence"`
	CreatedAt   int64  `json:"created_at"` // unix seconds
}

// ErrNoSuchRecord is what a operator is told when its report names a record that is
// not on this challenge. The reference is dropped and the rest is kept.
var ErrNoSuchRecord = errors.New("no such record on this challenge")

func (b *Board) countRow(ctx context.Context, query string, args ...any) (int, error) {
	var n int
	err := b.db.QueryRowContext(ctx, query, args...).Scan(&n)
	return n, err
}

// recordExists reports whether a record of this kind sits on this challenge.
// A record of another challenge is refused the same as a missing one: a link
// across challenges would tell a operator to read a challenge it is not on.
func (b *Board) recordExists(ctx context.Context, kind, id, challengeID string) (bool, error) {
	if id == "" {
		return false, nil
	}
	switch kind {
	case RecFact:
		return b.exists(ctx, `SELECT COUNT(*) FROM facts WHERE id = ? AND challenge_id = ?`, id, challengeID)
	case RecSignal:
		return b.exists(ctx, `SELECT COUNT(*) FROM signals WHERE id = ? AND challenge_id = ?`, id, challengeID)
	case RecDead:
		return b.exists(ctx, `SELECT COUNT(*) FROM dead_ends WHERE id = ? AND challenge_id = ?`, id, challengeID)
	case RecChat:
		return b.exists(ctx, `SELECT COUNT(*) FROM chat_messages WHERE id = ? AND challenge_id = ?`, id, challengeID)
	}
	return false, nil
}

func (b *Board) exists(ctx context.Context, query string, args ...any) (bool, error) {
	n, err := b.countRow(ctx, query, args...)
	return n > 0, err
}

// AddLink writes one relation if it is real: both records must be on the
// challenge, and a record cannot be joined to itself. It returns whether the
// row is new; the same link sent twice is not an error and not a second row.
func (b *Board) AddLink(ctx context.Context, l Link) (created bool, err error) {
	if l.SrcKind == l.DstKind && l.SrcID == l.DstID {
		return false, errors.New("a record is not linked to itself")
	}
	for _, end := range []struct{ kind, id string }{{l.SrcKind, l.SrcID}, {l.DstKind, l.DstID}} {
		ok, err := b.recordExists(ctx, end.kind, end.id, l.ChallengeID)
		if err != nil {
			return false, err
		}
		if !ok {
			return false, fmt.Errorf("%w: %s %s -> %s %s", ErrNoSuchRecord, l.SrcKind, l.SrcID, l.DstKind, l.DstID)
		}
	}
	if l.CreatedAt == 0 {
		l.CreatedAt = time.Now().Unix()
	}
	res, err := b.db.ExecContext(ctx, `
		INSERT INTO links (src_kind, src_id, dst_kind, dst_id, kind, challenge_id, evidence, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (src_kind, src_id, dst_kind, dst_id, kind) DO NOTHING`,
		l.SrcKind, l.SrcID, l.DstKind, l.DstID, l.Kind, l.ChallengeID, clipRunes(l.Evidence, 400), l.CreatedAt)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	if n > 0 {
		// A link is part of what the board shows a operator, so a new one ends the
		// life of the cached view like any other write.
		b.bumpVersion(ctx, l.ChallengeID)
	}
	return n > 0, nil
}

// LinkRecords joins two records and returns a link that does not hold as an
// error. Callers that read ids from a model log it and go on.
func (b *Board) LinkRecords(ctx context.Context, challengeID, srcKind, srcID, dstKind, dstID, kind, evidence string) error {
	_, err := b.AddLink(ctx, Link{
		SrcKind: srcKind, SrcID: srcID, DstKind: dstKind, DstID: dstID,
		Kind: kind, ChallengeID: challengeID, Evidence: evidence,
	})
	return err
}

func (b *Board) queryLinks(ctx context.Context, where string, args ...any) ([]Link, error) {
	rows, err := b.db.QueryContext(ctx, `SELECT id, src_kind, src_id, dst_kind, dst_id, kind, challenge_id, evidence, created_at
		FROM links WHERE `+where+` ORDER BY id ASC`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Link
	for rows.Next() {
		var l Link
		if err := rows.Scan(&l.ID, &l.SrcKind, &l.SrcID, &l.DstKind, &l.DstID, &l.Kind, &l.ChallengeID, &l.Evidence, &l.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// ListLinks returns every link of one challenge, oldest first.
func (b *Board) ListLinks(ctx context.Context, challengeID string) ([]Link, error) {
	return b.queryLinks(ctx, `challenge_id = ?`, challengeID)
}

// ListLinksAll is every link of the board, oldest first.
func (b *Board) ListLinksAll(ctx context.Context) ([]Link, error) {
	return b.queryLinks(ctx, `1 = 1`)
}

// RecordRef names one record by its kind and id.
type RecordRef struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
}

// recordText returns what one record says, for the board a operator reads and for
// the graph's labels. Empty when the record is gone or of another challenge.
func (b *Board) recordText(ctx context.Context, kind, id, challengeID string) string {
	var text string
	var err error
	switch kind {
	case RecFact:
		err = b.db.QueryRowContext(ctx, `SELECT title FROM facts WHERE id = ? AND challenge_id = ?`, id, challengeID).Scan(&text)
	case RecSignal:
		err = b.db.QueryRowContext(ctx, `SELECT title FROM signals WHERE id = ? AND challenge_id = ?`, id, challengeID).Scan(&text)
	case RecDead:
		err = b.db.QueryRowContext(ctx, `SELECT fingerprint FROM dead_ends WHERE id = ? AND challenge_id = ?`, id, challengeID).Scan(&text)
	case RecChat:
		err = b.db.QueryRowContext(ctx, `SELECT substr(body, 1, 120) FROM chat_messages WHERE id = ? AND channel = ?`, id, challengeID).Scan(&text)
	}
	if err != nil {
		return ""
	}
	return text
}

// RecordLabel is recordText with the kind in front of it, the way the compact
// board and the chat tools name a record.
func (b *Board) RecordLabel(ctx context.Context, ref RecordRef, challengeID string) string {
	text := b.recordText(ctx, ref.Kind, ref.ID, challengeID)
	if text == "" {
		return ""
	}
	return ref.Kind + " " + ref.ID + " (" + text + ")"
}

// recordName is how a link names a record on the compact board: by kind and
// id, and for a chat message with the start of what it said (a message is not
// on any other list of the board).
func recordName(kind, id string, chatNames map[string]string) string {
	name := kind + " " + id
	if text := chatNames[id]; kind == RecChat && text != "" {
		name += " (" + text + ")"
	}
	return name
}

// AddLinkRefs writes the based_on links of one new record. References to
// records that are not on the challenge are dropped and returned, so the
// caller can say so in its log; the record itself is kept.
func (b *Board) AddLinkRefs(ctx context.Context, challengeID, dstKind, dstID string, refs []RecordRef) (dropped []RecordRef, err error) {
	var firstErr error
	for _, r := range refs {
		_, e := b.AddLink(ctx, Link{
			SrcKind: r.Kind, SrcID: r.ID, DstKind: dstKind, DstID: dstID, Kind: LinkBasedOn,
			ChallengeID: challengeID, Evidence: "based_on of " + dstKind,
		})
		switch {
		case e == nil:
		case errors.Is(e, ErrNoSuchRecord):
			dropped = append(dropped, r)
		case firstErr == nil:
			firstErr = e
		}
	}
	return dropped, firstErr
}

// ------------------------------------------------------------- operator runs

// OperatorRun is what the board knows about one operator run.
type OperatorRun struct {
	ID          string `json:"id"`
	ChallengeID string `json:"challenge_id"`
	Role        string `json:"role"`
	Tier        string `json:"tier"`
	ProfileID   string `json:"profile_id"`
	StartedAt   int64  `json:"started_at"` // unix seconds
	StartedNS   int64  `json:"started_ns"` // nanoseconds; the fine clock of a run
	EndedAt     int64  `json:"ended_at"`
	Mission     string `json:"mission"`
	Claimed     string `json:"claimed_signal_id"`
	Outcome     string `json:"outcome"`
	Turns       int    `json:"turns"`
}

// StartOperatorRun records a operator at the moment it leaves: its role, its mission and
// the signal it claimed. Later rows can then say "the operator wrote this" from
// creator_operator, and "it read this" from operator_reads.
func (b *Board) StartOperatorRun(ctx context.Context, r OperatorRun) error {
	_, err := b.db.ExecContext(ctx, `INSERT INTO operator_runs (id, challenge_id, role, tier, started_at, started_ns, mission, claimed_signal_id, profile_id, run_id)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		r.ID, r.ChallengeID, r.Role, r.Tier, r.StartedAt, r.StartedNS, clipRunes(r.Mission, 2000), r.Claimed, r.ProfileID, b.CurrentRunID())
	return err
}

// EndOperatorRun closes a operator run with how it ended and how many turns it ran.
func (b *Board) EndOperatorRun(ctx context.Context, id, outcome string, turns int) error {
	_, err := b.db.ExecContext(ctx, `UPDATE operator_runs SET ended_at = ?, outcome = ?, turns = ? WHERE id = ?`,
		time.Now().Unix(), outcome, turns, id)
	return err
}

// OperatorLook is one look the observer took at a operator, kept for the page.
type OperatorLook struct {
	OperatorID  string `json:"operator_id"`
	ChallengeID string `json:"challenge_id"`
	At          int64  `json:"at"` // unix seconds
	// Ran is how long the operator had run when it was looked at.
	Ran     string `json:"ran"`
	By      string `json:"by"`     // "rule" or "model"
	Action  string `json:"action"` // ok, steer, ask or kill
	Working string `json:"working"`
	Reason  string `json:"reason"`
}

// KeepOperatorLook keeps one look the observer took at a operator. It is not a record of
// the challenge: it bumps no version and wakes nobody.
func (b *Board) KeepOperatorLook(ctx context.Context, l OperatorLook) error {
	_, err := b.db.ExecContext(ctx, `INSERT INTO operator_looks (operator_id, challenge_id, at, ran, by_who, action, working, reason) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		l.OperatorID, l.ChallengeID, l.At, clipRunes(l.Ran, 40), clipRunes(l.By, 40), clipRunes(l.Action, 40), clipRunes(l.Working, 600), clipRunes(l.Reason, 600))
	return err
}

// OperatorLooksOf returns the looks the observer took at one operator, in the order they
// were taken.
func (b *Board) OperatorLooksOf(ctx context.Context, operatorID string) ([]OperatorLook, error) {
	rows, err := b.db.QueryContext(ctx, `SELECT operator_id, challenge_id, at, ran, by_who, action, working, reason FROM operator_looks WHERE operator_id = ? ORDER BY id ASC`, operatorID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []OperatorLook
	for rows.Next() {
		var l OperatorLook
		if err := rows.Scan(&l.OperatorID, &l.ChallengeID, &l.At, &l.Ran, &l.By, &l.Action, &l.Working, &l.Reason); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// OperatorCall is one tool call of a operator run, as the board keeps it.
type OperatorCall struct {
	Turn      int    `json:"turn"`
	Tool      string `json:"tool"`
	Arguments string `json:"arguments"`
	Result    string `json:"result"`
	At        int64  `json:"at"` // unix nanoseconds
}

// flagRedactor takes a flag out of a text. The board keeps what a operator's tools
// said and what it asked of them, and a page shows it: a flag must not be
// readable there, it is submitted and not shown. It is set once at start-up
// with the flag pattern the engine is configured with (SetFlagRedactor); the
// default is the pattern the engine uses when none is configured.
var flagRedactor = defaultFlagRedactor

var reDefaultFlag = regexp.MustCompile(`(?i)(?:flag|ctf)\{[A-Za-z0-9_\-+=/:.!@#$%^&*()]{4,128}\}`)

func defaultFlagRedactor(text string) string {
	return reDefaultFlag.ReplaceAllString(text, "[flag]")
}

// SetFlagRedactor is how the engine tells the board how to recognise a flag.
// It is called once at start-up, before the board is used by more than one
// goroutine.
func SetFlagRedactor(fn func(string) string) {
	if fn != nil {
		flagRedactor = fn
	}
}

// SwapFlagRedactor sets the gate and returns the one it replaces. It is for
// a test, which puts the old one back when it is done; nothing else calls it
// after the board is in use.
func SwapFlagRedactor(fn func(string) string) (old func(string) string) {
	old, flagRedactor = flagRedactor, fn
	return old
}

// redactFlags takes every flag out of a text.
func redactFlags(text string) string { return flagRedactor(text) }

// RedactFlags takes every flag of the engine's own pattern out of a text. It
// is the same gate the board keeps its records behind, for whatever else shows
// a text of the engine: a log line of the page, for one.
func RedactFlags(text string) string { return flagRedactor(text) }

// SaveOperatorCalls stores every tool call of a operator run, in order, with the flags
// taken out of what was asked and what came back. The rows of the operator are
// replaced, so a run that is written twice is kept once.
func (b *Board) SaveOperatorCalls(ctx context.Context, operatorID string, calls []OperatorCall) error {
	tx, err := b.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `DELETE FROM operator_calls WHERE operator_id = ?`, operatorID); err != nil {
		return err
	}
	for i, c := range calls {
		if _, err := tx.ExecContext(ctx, `INSERT INTO operator_calls (operator_id, idx, turn, tool, arguments, result, at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
			operatorID, i, c.Turn, clipRunes(c.Tool, 80), clipRunes(redactFlags(c.Arguments), 4000), clipRunes(redactFlags(c.Result), 4000), c.At); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// OperatorCallsOf returns the tool calls of one operator run, in order.
func (b *Board) OperatorCallsOf(ctx context.Context, operatorID string) ([]OperatorCall, error) {
	rows, err := b.db.QueryContext(ctx, `SELECT turn, tool, arguments, result, at FROM operator_calls WHERE operator_id = ? ORDER BY idx ASC`, operatorID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []OperatorCall
	for rows.Next() {
		var c OperatorCall
		if err := rows.Scan(&c.Turn, &c.Tool, &c.Arguments, &c.Result, &c.At); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// RecordOperatorReads stores what a operator had read when it left: the records the
// board rendered into its mission message.
func (b *Board) RecordOperatorReads(ctx context.Context, operatorID string, refs []RecordRef) error {
	tx, err := b.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for _, r := range refs {
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO operator_reads (operator_id, rec_kind, rec_id) VALUES (?, ?, ?)`, operatorID, r.Kind, r.ID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// OperatorReads returns what a operator had read when it left.
func (b *Board) OperatorReads(ctx context.Context, operatorID string) ([]RecordRef, error) {
	rows, err := b.db.QueryContext(ctx, `SELECT rec_kind, rec_id FROM operator_reads WHERE operator_id = ? ORDER BY rowid`, operatorID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []RecordRef
	for rows.Next() {
		var r RecordRef
		if err := rows.Scan(&r.Kind, &r.ID); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

const operatorRunSelect = `SELECT id, challenge_id, role, tier, profile_id, started_at, started_ns, ended_at, mission, claimed_signal_id, outcome, turns FROM operator_runs`

func scanOperatorRun(scan func(dest ...any) error) (OperatorRun, error) {
	var r OperatorRun
	err := scan(&r.ID, &r.ChallengeID, &r.Role, &r.Tier, &r.ProfileID, &r.StartedAt, &r.StartedNS, &r.EndedAt, &r.Mission, &r.Claimed, &r.Outcome, &r.Turns)
	return r, err
}

// OperatorRun is one row of the operators table; nil when there is no such run.
func (b *Board) OperatorRun(ctx context.Context, id string) (*OperatorRun, error) {
	r, err := scanOperatorRun(b.db.QueryRowContext(ctx, operatorRunSelect+` WHERE id = ?`, id).Scan)
	if err != nil {
		return nil, err
	}
	return &r, nil
}

// OperatorRunsOf returns the operator runs of one challenge in the order they left.
func (b *Board) OperatorRunsOf(ctx context.Context, challengeID string) ([]OperatorRun, error) {
	rows, err := b.db.QueryContext(ctx, operatorRunSelect+` WHERE challenge_id = ? ORDER BY started_ns ASC, rowid ASC`, challengeID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []OperatorRun
	for rows.Next() {
		r, err := scanOperatorRun(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// ------------------------------------------------------------- plans

// Plan is what the commander decided for one challenge at one stage.
type Plan struct {
	ID        string `json:"id"`
	Challenge string `json:"challenge_id"`
	Action    string `json:"action"`
	Tier      string `json:"tier"`
	// Source is "model" or "rule".
	Source    string   `json:"source"`
	Rationale string   `json:"rationale"`
	Division  []string `json:"division"`
	CreatedAt int64    `json:"created_at"`
}

// PlanRole is one line of a plan: this many operators of this role, with this focus,
// optional acceptance check and explicit prerequisite lane/scope dependencies,
// sent at this signal.
type PlanRole struct {
	Role     string   `json:"role"`
	Count    int      `json:"count"`
	Lane     string   `json:"lane,omitempty"`
	ScopeKey string   `json:"scope_key,omitempty"`
	Focus    string   `json:"focus"`
	Goal     string   `json:"goal"`
	Check    string   `json:"check,omitempty"`
	Deps     []string `json:"deps,omitempty"`
	ReadOnly bool     `json:"read_only,omitempty"`
	Signal   string   `json:"signal_id"`
}

// SavePlan writes a plan and its lines. A plan is never updated: the next
// decision writes a new row, and the old ones stay as the history of what was
// tried. Lines that name a signal of another challenge keep the line and drop
// the signal, so a plan cannot send a operator at a record it must not read.
func (b *Board) SavePlan(ctx context.Context, p Plan, roles []PlanRole) error {
	tx, err := b.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `INSERT INTO plans (id, challenge_id, action, tier, source, rationale, division, created_at, run_id)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`, p.ID, p.Challenge, p.Action, p.Tier, p.Source, clipRunes(p.Rationale, 2000), clipRunes(strings.Join(p.Division, "\n"), 4000), p.CreatedAt, b.CurrentRunID()); err != nil {
		return err
	}
	for i, r := range roles {
		if r.Signal != "" {
			n, err := countTx(ctx, tx, `SELECT COUNT(*) FROM signals WHERE id = ? AND challenge_id = ?`, r.Signal, p.Challenge)
			if err != nil {
				return err
			}
			if n == 0 {
				r.Signal = ""
			}
		}
		depsJSON := "[]"
		if len(r.Deps) > 0 {
			if raw, merr := json.Marshal(r.Deps); merr == nil {
				depsJSON = string(raw)
			}
		}
		roInt := 0
		if r.ReadOnly {
			roInt = 1
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO plan_roles (plan_id, idx, role, count, lane, scope_key, focus, goal, accept_check, deps_json, read_only, signal_id) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			p.ID, i, r.Role, r.Count, clipRunes(r.Lane, 64), clipRunes(r.ScopeKey, 128), clipRunes(r.Focus, 600), clipRunes(r.Goal, 600), clipRunes(r.Check, 300), depsJSON, roInt, r.Signal); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func countTx(ctx context.Context, tx *sql.Tx, query string, args ...any) (int, error) {
	var n int
	err := tx.QueryRowContext(ctx, query, args...).Scan(&n)
	return n, err
}

// LatestPlan is the most recent plan of one challenge, with its lines. Nil
// when the challenge was never planned.
func (b *Board) LatestPlan(ctx context.Context, challengeID string) (*Plan, []PlanRole, error) {
	var p Plan
	var division string
	err := b.db.QueryRowContext(ctx, `SELECT id, challenge_id, action, tier, source, rationale, division, created_at
		FROM plans WHERE challenge_id = ? ORDER BY created_at DESC, rowid DESC LIMIT 1`, challengeID).
		Scan(&p.ID, &p.Challenge, &p.Action, &p.Tier, &p.Source, &p.Rationale, &division, &p.CreatedAt)
	// A challenge that was never planned is not a failed read: the answer is
	// that there is no plan.
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	p.Division = splitLines(division)
	rows, err := b.db.QueryContext(ctx, `SELECT role, count, lane, scope_key, focus, goal, accept_check, deps_json, read_only, signal_id FROM plan_roles WHERE plan_id = ? ORDER BY idx ASC`, p.ID)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	var roles []PlanRole
	for rows.Next() {
		var r PlanRole
		var depsJSON string
		var roInt int
		if err := rows.Scan(&r.Role, &r.Count, &r.Lane, &r.ScopeKey, &r.Focus, &r.Goal, &r.Check, &depsJSON, &roInt, &r.Signal); err != nil {
			return nil, nil, err
		}
		r.ReadOnly = roInt != 0
		if strings.TrimSpace(depsJSON) != "" && depsJSON != "[]" {
			_ = json.Unmarshal([]byte(depsJSON), &r.Deps)
		}
		roles = append(roles, r)
	}
	return &p, roles, rows.Err()
}

// splitLines reads back a text that was stored as a list joined by line breaks.
func splitLines(s string) []string {
	var out []string
	for _, line := range strings.Split(s, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			out = append(out, line)
		}
	}
	return out
}

var (
	reBoardFact   = regexp.MustCompile(`^- \[(fact_[0-9a-f]+)\]\[`)
	reBoardSignal = regexp.MustCompile(`^- \[(sig_[0-9a-f]+)\]\[w=`)
	reBoardDead   = regexp.MustCompile(`^- \[(dead_[0-9a-f]+)\] `)
)

// RecordsInBoardText lists the records a compact board names on its three
// lists. It is how the engine knows what a operator had read when it left, without
// keeping a second copy of the board: the operator's first message is this text.
// Only the list lines count; a record mentioned inside another record's text
// is not something the board told the operator as a record of its own.
func RecordsInBoardText(text string) []RecordRef {
	var out []RecordRef
	seen := map[RecordRef]bool{}
	add := func(r RecordRef) {
		if !seen[r] {
			seen[r] = true
			out = append(out, r)
		}
	}
	for _, line := range strings.Split(text, "\n") {
		if m := reBoardFact.FindStringSubmatch(line); m != nil {
			add(RecordRef{RecFact, m[1]})
		} else if m := reBoardSignal.FindStringSubmatch(line); m != nil {
			add(RecordRef{RecSignal, m[1]})
		} else if m := reBoardDead.FindStringSubmatch(line); m != nil {
			add(RecordRef{RecDead, m[1]})
		}
	}
	return out
}

// SubmittedFlags is the text of every flag the board holds: what was accepted
// for a solved challenge. A page that shows the board takes them out of every
// text it sends, whatever pattern a flag has. It is a reader for that purpose;
// the flags themselves are never shown.
func (b *Board) SubmittedFlags(ctx context.Context) ([]string, error) {
	rows, err := b.db.QueryContext(ctx, `SELECT flag_value FROM flag_ledger UNION SELECT flag_submitted FROM challenges WHERE flag_submitted <> ''`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	var seen = map[string]bool{}
	for rows.Next() {
		var flag string
		if err := rows.Scan(&flag); err != nil {
			return nil, err
		}
		if flag != "" && !seen[flag] {
			seen[flag] = true
			out = append(out, flag)
		}
	}
	return out, rows.Err()
}
