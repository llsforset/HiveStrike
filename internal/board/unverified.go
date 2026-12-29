package board

import (
	"context"
	"time"
)

// FactKindVerification is the kind of a fact that says whether a conclusion
// of another record holds. It rests on the record it checks.
const FactKindVerification = "verification"

// UnverifiedConclusions lists the conclusions of a challenge that no other
// operator checked yet, oldest first.
//
// A conclusion is a fact with evidence, other than a verification: something
// a operator says it found and can show. It is checked when another operator wrote a
// verification that rests on it. A check by the operator that wrote the
// conclusion is no check, and a verification that rests on nothing checks
// nothing.
func (b *Board) UnverifiedConclusions(ctx context.Context, challengeID string) ([]Fact, error) {
	rows, err := b.db.QueryContext(ctx, `
		SELECT f.id, f.kind, f.title, f.summary, f.evidence_artifact_id, f.creator_operator, f.created_at
		FROM facts f
		WHERE f.challenge_id = ? AND f.kind != ?
		  AND NOT EXISTS (
			SELECT 1 FROM links l JOIN facts v ON v.id = l.dst_id
			WHERE l.challenge_id = ? AND l.kind = ? AND l.src_kind = ? AND l.src_id = f.id
			  AND l.dst_kind = ? AND v.kind = ? AND v.creator_operator != f.creator_operator)
		ORDER BY f.created_at, f.rowid`, challengeID, FactKindVerification, challengeID, LinkBasedOn, RecFact, RecFact, FactKindVerification)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Fact
	for rows.Next() {
		var f Fact
		var at int64
		if err := rows.Scan(&f.ID, &f.Kind, &f.Title, &f.Summary, &f.EvidenceArtifactID, &f.CreatorOperator, &at); err != nil {
			return nil, err
		}
		f.ChallengeID = challengeID
		f.CreatedAt = time.Unix(at, 0)
		out = append(out, f)
	}
	return out, rows.Err()
}

// How a check says what it found. A check is a fact of kind
// FactKindVerification that rests on the conclusion it checks; what it found
// is the first word of its title, so that the engine can read it without
// asking a model:
//
//   - CheckHolds: the operator that checked did the work over itself and found the
//     conclusion to stand;
//   - CheckRefuted: it did the work over and the conclusion does not stand.
//     The summary says why, with what it saw.
//
// A verification whose title starts with neither says nothing the engine can
// read: the conclusion it rests on counts as checked by nobody.
const (
	CheckHolds   = "HOLDS:"
	CheckRefuted = "REFUTED:"
)
