package board

import (
	"context"
	"time"
)

// What may be emptied from the disk when it is nearly full: an artifact of
// a challenge that is solved, that nothing on the board rests on any more.

// TrimmableArtifacts lists the artifacts of the solved challenges that
// nothing on the board rests on, oldest first, so that what is emptied first
// is what was written first. An artifact is kept when
//
//   - its challenge is not solved: the flag gate reads the recent artifacts
//     of an open challenge to find the proof of a flag;
//   - a row of the flag ledger names it: it is the proof of a flag that was
//     sent, and must stay readable as such;
//   - a fact, a lead or a dead end names it as its evidence;
//   - fewer than keepRecent artifacts of its challenge are newer than it,
//     that is, it is among the keepRecent latest of its challenge;
//   - it was written after olderThan: a operator may still be reading it.
//
// The rows themselves are not removed: the board keeps saying what was
// written and where. What the caller does with the file is its own affair.
func (b *Board) TrimmableArtifacts(ctx context.Context, keepRecent int, olderThan time.Time) ([]Artifact, error) {
	if keepRecent < 0 {
		keepRecent = 0
	}
	rows, err := b.db.QueryContext(ctx, `
		SELECT a.id, a.challenge_id, a.kind, a.file_path, a.sha256, a.size_bytes, a.created_at
		FROM artifacts a
		JOIN challenges c ON c.id = a.challenge_id
		WHERE c.status = ?
		  AND a.created_at < ?
		  AND NOT EXISTS (SELECT 1 FROM flag_ledger f WHERE f.artifact_id = a.id)
		  AND NOT EXISTS (SELECT 1 FROM facts f WHERE f.evidence_artifact_id = a.id)
		  AND NOT EXISTS (SELECT 1 FROM signals s WHERE s.evidence_artifact_id = a.id)
		  AND (SELECT COUNT(*) FROM artifacts n
		       WHERE n.challenge_id = a.challenge_id
		         AND (n.created_at > a.created_at OR (n.created_at = a.created_at AND n.rowid > a.rowid))) >= ?
		ORDER BY a.created_at, a.rowid`,
		string(StatusSolved), olderThan.Unix(), keepRecent)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Artifact
	for rows.Next() {
		var a Artifact
		var at int64
		if err := rows.Scan(&a.ID, &a.ChallengeID, &a.Kind, &a.FilePath, &a.SHA256, &a.SizeBytes, &at); err != nil {
			return nil, err
		}
		a.CreatedAt = time.Unix(at, 0)
		out = append(out, a)
	}
	return out, rows.Err()
}
