package arena

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/llsforset/blacklance/internal/board"
)

// ErrNoArena is returned when a flag is found but no platform client is wired.
var ErrNoArena = errors.New("no arena client is configured")

// MaxSubmitAttempts bounds how often one flag is sent to the platform.
const MaxSubmitAttempts = 8

// submitStale is how long a row may sit in "submitting" before the process that
// claimed it is assumed to be gone.
const submitStale = 60 * time.Second

// retryBackoff is how long a failed submission waits before the commander sends it
// again. Without it a platform outage spent the whole retry budget of every
// found flag in under a minute.
const retryBackoff = 20 * time.Second

type FlagLedger struct {
	board  *board.Board
	client Client
}

func NewFlagLedger(b *board.Board, c Client) *FlagLedger {
	return &FlagLedger{board: b, client: c}
}

// RecordAndSubmit writes the flag down before it is sent anywhere, and sends it
// once. The row is claimed in a transaction, so two operators that capture the same
// flag at the same moment produce one submission instead of two.
func (l *FlagLedger) RecordAndSubmit(ctx context.Context, challengeID, flag, artifactID string) (bool, error) {
	flag = strings.TrimSpace(flag)
	if flag == "" {
		return false, nil
	}
	if l.client == nil {
		return false, ErrNoArena
	}
	claimed, status, err := l.claim(ctx, challengeID, flag, artifactID)
	if err != nil {
		return false, err
	}
	if !claimed {
		return status == "accepted", nil
	}
	accepted, msg, err := l.client.SubmitFlag(ctx, challengeID, flag)
	now := time.Now().Unix()
	if err != nil {
		// The flag stays pending on disk and the commander retries it on later ticks.
		_, _ = l.board.DB().ExecContext(ctx, `UPDATE flag_ledger SET status = 'pending', last_response = ?, updated_at = ? WHERE flag_value = ?`,
			"submit error: "+err.Error(), now, flag)
		return false, err
	}
	next := "rejected"
	if accepted {
		next = "accepted"
	}
	_, _ = l.board.DB().ExecContext(ctx, `UPDATE flag_ledger SET status = ?, last_response = ?, updated_at = ? WHERE flag_value = ?`,
		next, msg, now, flag)
	return accepted, nil
}

// claim moves a flag into "submitting" for this caller, or reports that someone
// else already settled it.
func (l *FlagLedger) claim(ctx context.Context, challengeID, flag, artifactID string) (claimed bool, status string, err error) {
	now := time.Now().Unix()
	tx, err := l.board.DB().BeginTx(ctx, nil)
	if err != nil {
		return false, "", err
	}
	defer func() { _ = tx.Rollback() }()

	var updatedAt int64
	err = tx.QueryRowContext(ctx, `SELECT status, updated_at FROM flag_ledger WHERE flag_value = ?`, flag).Scan(&status, &updatedAt)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		if _, err := tx.ExecContext(ctx, `INSERT INTO flag_ledger (flag_value, challenge_id, artifact_id, status, attempts, created_at, updated_at, run_id)
			VALUES (?, ?, ?, 'submitting', 1, ?, ?, ?)`, flag, challengeID, artifactID, now, now, l.board.CurrentRunID()); err != nil {
			return false, "", err
		}
	case err != nil:
		return false, "", err
	default:
		// A pending row is tried again whatever its attempt count: this is a operator
		// that holds the flag right now. Only the background retry loop gives up.
		stale := status == "submitting" && now-updatedAt > int64(submitStale.Seconds())
		if status != "pending" && !stale {
			return false, status, nil
		}
		res, err := tx.ExecContext(ctx, `UPDATE flag_ledger SET status = 'submitting', attempts = attempts + 1, updated_at = ? WHERE flag_value = ? AND status = ?`,
			now, flag, status)
		if err != nil {
			return false, "", err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return false, status, nil
		}
	}
	if err := tx.Commit(); err != nil {
		return false, "", err
	}
	return true, "submitting", nil
}

// RetryPending resends flags whose submission never completed, at most limit
// per call. A failed flag waits retryBackoff before it is sent again, and the
// loop stops after MaxSubmitAttempts. The flag then stays pending on disk: a
// later capture or the next run picks it up, so a good flag is never thrown
// away because the platform was down.
func (l *FlagLedger) RetryPending(ctx context.Context, limit int) error {
	if limit <= 0 {
		limit = 16
	}
	if l.client == nil {
		return nil
	}
	now := time.Now()
	staleBefore := now.Add(-submitStale).Unix()
	retryBefore := now.Add(-retryBackoff).Unix()
	rows, err := l.board.DB().QueryContext(ctx, `
		SELECT flag_value, challenge_id, artifact_id FROM flag_ledger
		WHERE (status = 'pending' AND attempts < ? AND updated_at < ?)
		   OR (status = 'submitting' AND updated_at < ?)
		ORDER BY updated_at ASC LIMIT ?`, MaxSubmitAttempts, retryBefore, staleBefore, limit)
	if err != nil {
		return err
	}
	type row struct{ flag, chal, art string }
	var pending []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.flag, &r.chal, &r.art); err != nil {
			_ = rows.Close()
			return err
		}
		pending = append(pending, r)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	_ = rows.Close()
	for _, r := range pending {
		_, _ = l.RecordAndSubmit(ctx, r.chal, r.flag, r.art)
	}
	return nil
}

// Recover is called once at start-up. A row left in "submitting" belongs to a
// process that is gone, and a flag that used up its retries yesterday gets a
// new budget today. Both are eligible for the first retry at once.
func (l *FlagLedger) Recover(ctx context.Context) error {
	eligible := time.Now().Add(-retryBackoff - time.Second).Unix()
	_, err := l.board.DB().ExecContext(ctx, `
		UPDATE flag_ledger SET status = 'pending', attempts = 0, updated_at = ?
		WHERE status = 'submitting' OR (status = 'pending' AND attempts >= ?)`, eligible, MaxSubmitAttempts)
	return err
}
