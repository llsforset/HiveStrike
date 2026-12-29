package board

import (
	"context"
	"time"
)

// AllFacts is ListFacts without a limit, oldest first. It is for what must
// not leave a finding out, such as the report of a penetration test; the
// pages and the prompts read a cut of the board through ListFacts.
func (b *Board) AllFacts(ctx context.Context, challengeID string) ([]Fact, error) {
	rows, err := b.db.QueryContext(ctx, `SELECT id, kind, title, summary, evidence_artifact_id, creator_operator, created_at
		FROM facts WHERE challenge_id = ? ORDER BY created_at ASC, rowid ASC`, challengeID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Fact
	for rows.Next() {
		var f Fact
		var ts int64
		if err := rows.Scan(&f.ID, &f.Kind, &f.Title, &f.Summary, &f.EvidenceArtifactID, &f.CreatorOperator, &ts); err != nil {
			return nil, err
		}
		f.ChallengeID = challengeID
		f.CreatedAt = time.Unix(ts, 0)
		out = append(out, f)
	}
	return out, rows.Err()
}

// AllDeadEnds is ListDeadEnds without its limit of 64, newest first.
func (b *Board) AllDeadEnds(ctx context.Context, challengeID string) ([]DeadEnd, error) {
	rows, err := b.db.QueryContext(ctx, `
		SELECT id, challenge_id, fingerprint, reason, creator_operator, created_at
		FROM dead_ends WHERE challenge_id = ? ORDER BY created_at DESC`, challengeID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []DeadEnd
	for rows.Next() {
		var d DeadEnd
		var ts int64
		if err := rows.Scan(&d.ID, &d.ChallengeID, &d.Fingerprint, &d.Reason, &d.CreatorOperator, &ts); err != nil {
			return nil, err
		}
		d.CreatedAt = time.Unix(ts, 0)
		out = append(out, d)
	}
	return out, rows.Err()
}
