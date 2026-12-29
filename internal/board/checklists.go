package board

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

const MaxChecklistItemsPerTask = 120

// Checklist item lifecycle states.
const (
	ChecklistPending = "pending"
	ChecklistTesting = "testing"
	ChecklistFinding = "finding"
	ChecklistClean   = "clean"
	ChecklistSkipped = "skipped"
)

// ChecklistItem represents one coverage target or sub-task on a non-CTF board.
type ChecklistItem struct {
	ID                 int64  `json:"id"`
	ChallengeID        string `json:"challenge_id"`
	ItemKey            string `json:"item_key"`
	Category           string `json:"category"`
	Title              string `json:"title"`
	Status             string `json:"status"` // pending | testing | finding | clean | skipped
	OwnerOperator      string `json:"owner_operator"`
	EvidenceArtifactID string `json:"evidence_artifact_id"`
	FindingFactID      string `json:"finding_fact_id"`
	Notes              string `json:"notes"`
	CreatedAt          int64  `json:"created_at"`
	UpdatedAt          int64  `json:"updated_at"`
}

// ChecklistStats aggregates checklist coverage counts for scheduling and UI.
type ChecklistStats struct {
	Total     int   `json:"total"`
	Pending   int   `json:"pending"`
	Testing   int   `json:"testing"`
	Finding   int   `json:"finding"`
	Clean     int   `json:"clean"`
	Skipped   int   `json:"skipped"`
	UpdatedAt int64 `json:"updated_at"`
}

// TaskRuntimeState stores the current orthogonal (Phase, Round) for a task.
type TaskRuntimeState struct {
	ChallengeID string `json:"challenge_id"`
	Phase       string `json:"phase"`
	Round       int    `json:"round"`
	UpdatedAt   int64  `json:"updated_at"`
}

// UpsertChecklistItem inserts or updates one coverage checklist item.
// Marking an item "clean" or "finding" requires a valid evidence_artifact_id
// belonging to challengeID so operators cannot rubber-stamp coverage without proof.
func (b *Board) UpsertChecklistItem(ctx context.Context, it ChecklistItem) (ChecklistItem, error) {
	if !b.hasTable(ctx, "task_checklists") {
		return ChecklistItem{}, errors.New("task_checklists table unavailable")
	}
	it.ChallengeID = strings.TrimSpace(it.ChallengeID)
	it.ItemKey = strings.ToLower(strings.TrimSpace(it.ItemKey))
	it.Category = strings.ToLower(strings.TrimSpace(it.Category))
	it.Title = strings.TrimSpace(it.Title)
	it.Status = strings.ToLower(strings.TrimSpace(it.Status))
	it.OwnerOperator = strings.TrimSpace(it.OwnerOperator)
	it.EvidenceArtifactID = strings.TrimSpace(it.EvidenceArtifactID)
	it.FindingFactID = strings.TrimSpace(it.FindingFactID)
	it.Notes = strings.TrimSpace(it.Notes)
	if it.ChallengeID == "" || it.ItemKey == "" {
		return ChecklistItem{}, errors.New("challenge_id and item_key are required")
	}
	if it.Title == "" {
		it.Title = it.ItemKey
	}
	if it.Status == "" {
		it.Status = ChecklistPending
	}
	switch it.Status {
	case ChecklistPending, ChecklistTesting, ChecklistFinding, ChecklistClean, ChecklistSkipped:
	default:
		return ChecklistItem{}, fmt.Errorf("invalid checklist status %q", it.Status)
	}
	if it.Status == ChecklistClean || it.Status == ChecklistFinding {
		if it.EvidenceArtifactID == "" {
			return ChecklistItem{}, fmt.Errorf("checklist item %q status=%s requires non-empty evidence_artifact_id", it.ItemKey, it.Status)
		}
		var cnt int
		if err := b.db.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM artifacts WHERE id = ? AND challenge_id = ?`,
			it.EvidenceArtifactID, it.ChallengeID,
		).Scan(&cnt); err != nil || cnt == 0 {
			return ChecklistItem{}, fmt.Errorf("evidence_artifact_id %q does not belong to task %q", it.EvidenceArtifactID, it.ChallengeID)
		}
	}

	var exists int
	_ = b.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM task_checklists WHERE challenge_id = ? AND item_key = ?`,
		it.ChallengeID, it.ItemKey,
	).Scan(&exists)
	if exists == 0 {
		var total int
		_ = b.db.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM task_checklists WHERE challenge_id = ?`, it.ChallengeID,
		).Scan(&total)
		if total >= MaxChecklistItemsPerTask {
			return ChecklistItem{}, fmt.Errorf("checklist item cap (%d) reached for %s; consolidate granularity", MaxChecklistItemsPerTask, it.ChallengeID)
		}
	}

	now := time.Now().Unix()
	if it.CreatedAt == 0 {
		it.CreatedAt = now
	}
	it.UpdatedAt = now
	_, err := b.db.ExecContext(ctx, `
		INSERT INTO task_checklists (
			challenge_id, item_key, category, title, status, owner_operator,
			evidence_artifact_id, finding_fact_id, notes, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(challenge_id, item_key) DO UPDATE SET
			category=CASE WHEN excluded.category != '' THEN excluded.category ELSE task_checklists.category END,
			title=CASE WHEN excluded.title != '' THEN excluded.title ELSE task_checklists.title END,
			status=excluded.status,
			owner_operator=CASE WHEN excluded.owner_operator != '' THEN excluded.owner_operator ELSE task_checklists.owner_operator END,
			evidence_artifact_id=CASE WHEN excluded.evidence_artifact_id != '' THEN excluded.evidence_artifact_id ELSE task_checklists.evidence_artifact_id END,
			finding_fact_id=CASE WHEN excluded.finding_fact_id != '' THEN excluded.finding_fact_id ELSE task_checklists.finding_fact_id END,
			notes=CASE WHEN excluded.notes != '' THEN excluded.notes ELSE task_checklists.notes END,
			updated_at=excluded.updated_at`,
		it.ChallengeID, it.ItemKey, it.Category, it.Title, it.Status, it.OwnerOperator,
		it.EvidenceArtifactID, it.FindingFactID, it.Notes, it.CreatedAt, it.UpdatedAt,
	)
	if err != nil {
		return ChecklistItem{}, err
	}
	b.bumpVersion(ctx, it.ChallengeID)
	return it, nil
}

// ListChecklist returns all coverage checklist items for challengeID.
func (b *Board) ListChecklist(ctx context.Context, challengeID string) ([]ChecklistItem, error) {
	if !b.hasTable(ctx, "task_checklists") {
		return []ChecklistItem{}, nil
	}
	rows, err := b.db.QueryContext(ctx, `
		SELECT id, challenge_id, item_key, category, title, status, owner_operator,
		       evidence_artifact_id, finding_fact_id, notes, created_at, updated_at
		FROM task_checklists
		WHERE challenge_id = ?
		ORDER BY id ASC`, challengeID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ChecklistItem{}
	for rows.Next() {
		var it ChecklistItem
		if err := rows.Scan(&it.ID, &it.ChallengeID, &it.ItemKey, &it.Category, &it.Title, &it.Status,
			&it.OwnerOperator, &it.EvidenceArtifactID, &it.FindingFactID, &it.Notes, &it.CreatedAt, &it.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

// ChecklistSummary aggregates checklist item counts for challengeID.
func (b *Board) ChecklistSummary(ctx context.Context, challengeID string) (ChecklistStats, error) {
	if !b.hasTable(ctx, "task_checklists") {
		return ChecklistStats{}, nil
	}
	rows, err := b.db.QueryContext(ctx, `
		SELECT status, COUNT(*), COALESCE(MAX(updated_at), 0)
		FROM task_checklists
		WHERE challenge_id = ?
		GROUP BY status`, challengeID)
	if err != nil {
		return ChecklistStats{}, err
	}
	defer rows.Close()
	var st ChecklistStats
	for rows.Next() {
		var status string
		var cnt int
		var upd int64
		if err := rows.Scan(&status, &cnt, &upd); err != nil {
			return ChecklistStats{}, err
		}
		st.Total += cnt
		if upd > st.UpdatedAt {
			st.UpdatedAt = upd
		}
		switch status {
		case ChecklistPending:
			st.Pending = cnt
		case ChecklistTesting:
			st.Testing = cnt
		case ChecklistFinding:
			st.Finding = cnt
		case ChecklistClean:
			st.Clean = cnt
		case ChecklistSkipped:
			st.Skipped = cnt
		}
	}
	return st, rows.Err()
}

// ResetStaleTestingChecklist reverts items stuck in "testing" whose owner is
// no longer an active running operator back to "pending".
func (b *Board) ResetStaleTestingChecklist(ctx context.Context, challengeID string, activeOperators map[string]bool) (int, error) {
	if !b.hasTable(ctx, "task_checklists") {
		return 0, nil
	}
	rows, err := b.db.QueryContext(ctx, `
		SELECT item_key, owner_operator FROM task_checklists
		WHERE challenge_id = ? AND status = ?`, challengeID, ChecklistTesting)
	if err != nil {
		return 0, err
	}
	var stale []string
	for rows.Next() {
		var key, owner string
		if err := rows.Scan(&key, &owner); err != nil {
			_ = rows.Close()
			return 0, err
		}
		if owner == "" || !activeOperators[owner] {
			stale = append(stale, key)
		}
	}
	_ = rows.Close()
	if len(stale) == 0 {
		return 0, nil
	}
	now := time.Now().Unix()
	reverted := 0
	for _, key := range stale {
		res, err := b.db.ExecContext(ctx, `
			UPDATE task_checklists SET status = ?, owner_operator = '', updated_at = ?
			WHERE challenge_id = ? AND item_key = ? AND status = ?`,
			ChecklistPending, now, challengeID, key, ChecklistTesting,
		)
		if err == nil {
			if n, _ := res.RowsAffected(); n > 0 {
				reverted += int(n)
			}
		}
	}
	if reverted > 0 {
		b.bumpVersion(ctx, challengeID)
	}
	return reverted, nil
}

// SetTaskPhase persists the current orthogonal (phase, round) for a non-CTF task.
func (b *Board) SetTaskPhase(ctx context.Context, challengeID, phase string, round int) error {
	if !b.hasTable(ctx, "task_runtime_state") {
		return nil
	}
	if round <= 0 {
		round = 1
	}
	_, err := b.db.ExecContext(ctx, `
		INSERT INTO task_runtime_state (challenge_id, phase, round_num, updated_at)
		VALUES (?, ?, ?, ?)
		ON CONFLICT(challenge_id) DO UPDATE SET
			phase=excluded.phase,
			round_num=excluded.round_num,
			updated_at=excluded.updated_at`,
		challengeID, strings.TrimSpace(phase), round, time.Now().Unix(),
	)
	return err
}

// GetTaskPhase returns the current persisted (phase, round) for challengeID.
func (b *Board) GetTaskPhase(ctx context.Context, challengeID string) (TaskRuntimeState, error) {
	if !b.hasTable(ctx, "task_runtime_state") {
		return TaskRuntimeState{ChallengeID: challengeID, Round: 1}, nil
	}
	var st TaskRuntimeState
	st.ChallengeID = challengeID
	err := b.db.QueryRowContext(ctx,
		`SELECT phase, round_num, updated_at FROM task_runtime_state WHERE challenge_id = ?`, challengeID,
	).Scan(&st.Phase, &st.Round, &st.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return TaskRuntimeState{ChallengeID: challengeID, Round: 1}, nil
	}
	if err != nil {
		return TaskRuntimeState{}, err
	}
	if st.Round <= 0 {
		st.Round = 1
	}
	return st, nil
}
