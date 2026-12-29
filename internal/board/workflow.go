package board

import (
	"context"
	"database/sql"
	"time"
)

// StartWorkflow records admission and stage together. A late dispatch must
// never reopen a document that was parked or accepted while planning.
func (b *Board) StartWorkflow(ctx context.Context, id string, status ChallengeStatus, now time.Time) error {
	result, err := b.db.ExecContext(ctx, `UPDATE challenges
 SET status=?, first_started_at=CASE WHEN first_started_at=0 THEN ? ELSE first_started_at END, updated_at=?
 WHERE id=? AND status NOT IN (?,?)`, status, now.Unix(), now.Unix(), id, StatusParked, StatusSolved)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return sql.ErrNoRows
	}
	b.bumpVersion(ctx, id)
	return nil
}
