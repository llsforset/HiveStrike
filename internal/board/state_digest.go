package board

import (
	"context"
	"database/sql"
	"strings"
	"time"
)

// StateDigest holds the synthesized living-state summary for one challenge so
// both the Commander and newly launched specialists share a compact global
// memory (< 2.5K chars) instead of losing findings beyond the 15-fact window.
type StateDigest struct {
	ChallengeID string
	Digest      string
	FactCount   int
	UpdatedAt   time.Time
}

func (b *Board) ensureStateDigestTable(ctx context.Context) error {
	_, err := b.db.ExecContext(ctx, `
		CREATE TABLE IF NOT EXISTS state_digests (
			challenge_id TEXT PRIMARY KEY,
			digest TEXT NOT NULL,
			fact_count INTEGER NOT NULL DEFAULT 0,
			updated_at INTEGER NOT NULL
		)`)
	return err
}

// GetStateDigest returns the latest synthesized living state for challengeID.
// Returns an empty StateDigest and nil error when none has been saved yet.
func (b *Board) GetStateDigest(ctx context.Context, challengeID string) (StateDigest, error) {
	if b == nil || b.db == nil || challengeID == "" {
		return StateDigest{}, nil
	}
	if err := b.ensureStateDigestTable(ctx); err != nil {
		return StateDigest{}, err
	}
	var out StateDigest
	var ts int64
	err := b.db.QueryRowContext(ctx,
		`SELECT challenge_id, digest, fact_count, updated_at FROM state_digests WHERE challenge_id = ?`,
		challengeID,
	).Scan(&out.ChallengeID, &out.Digest, &out.FactCount, &ts)
	if err == sql.ErrNoRows {
		return StateDigest{}, nil
	}
	if err != nil {
		return StateDigest{}, err
	}
	out.UpdatedAt = time.Unix(ts, 0)
	return out, nil
}

// SaveStateDigest upserts the synthesized living-state digest for challengeID
// and bumps the challenge board version so RenderCompactBoard refreshes cleanly.
func (b *Board) SaveStateDigest(ctx context.Context, challengeID, digest string, factCount int) error {
	if b == nil || b.db == nil || challengeID == "" {
		return nil
	}
	digest = strings.TrimSpace(digest)
	if digest == "" {
		return nil
	}
	if err := b.ensureStateDigestTable(ctx); err != nil {
		return err
	}
	if _, err := b.db.ExecContext(ctx, `
		INSERT INTO state_digests (challenge_id, digest, fact_count, updated_at)
		VALUES (?, ?, ?, ?)
		ON CONFLICT(challenge_id) DO UPDATE SET
			digest = excluded.digest,
			fact_count = excluded.fact_count,
			updated_at = excluded.updated_at`,
		challengeID, digest, factCount, time.Now().Unix(),
	); err != nil {
		return err
	}
	b.bumpVersion(ctx, challengeID)
	return nil
}
