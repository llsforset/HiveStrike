package board

import (
	"context"
	"database/sql"
	"time"
)

// What the board remembers of a challenge's difficulty being corrected while
// the squad works on it.

// NoteDifficultyLowered writes down that the challenge's difficulty was
// lowered for a solve that came fast. A challenge is lowered for that once:
// every tick of the commander sees the same solved challenge and the same short
// time, so nothing in the challenge itself says that it was done.
func (b *Board) NoteDifficultyLowered(ctx context.Context, id string) error {
	_, err := b.db.ExecContext(ctx, `INSERT OR IGNORE INTO difficulty_lowered (challenge_id, at) VALUES (?, ?)`, id, time.Now().Unix())
	return err
}

// DifficultyLowered says whether the challenge's difficulty was lowered
// already for a solve that came fast.
func (b *Board) DifficultyLowered(ctx context.Context, id string) (bool, error) {
	var one int
	err := b.db.QueryRowContext(ctx, `SELECT 1 FROM difficulty_lowered WHERE challenge_id = ?`, id).Scan(&one)
	if err == sql.ErrNoRows {
		return false, nil
	}
	return err == nil, err
}
