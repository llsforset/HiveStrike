package board

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// ErrVersionConflict is returned when an optimistic-lock review or commit
// targets an outdated deliverable version or mismatched SHA-256 hash.
var ErrVersionConflict = errors.New("deliverable version conflict: a newer revision exists")

// DeliverableStatus names the lifecycle state of one versioned output file.
const (
	DelivDraft          = "draft"
	DelivChecking       = "checking"
	DelivNeedsRevision  = "needs_revision"
	DelivAwaitingReview = "awaiting_review"
	DelivAccepted       = "accepted"
	DelivSuperseded     = "superseded"
)

// Acceptance check kinds & statuses.
const (
	CheckKindAuto  = "auto"
	CheckKindHuman = "human"

	CheckPass         = "pass"
	CheckFail         = "fail"
	CheckPendingHuman = "pending_human"
	CheckStale        = "stale"
)

// DeliverableRecord is one versioned output file produced for a task.
type DeliverableRecord struct {
	ID                string `json:"id"`
	ChallengeID       string `json:"challenge_id"`
	Version           int    `json:"version"`
	LogicalName       string `json:"logical_name"`
	RelPath           string `json:"rel_path"`
	SHA256            string `json:"sha256"`
	SizeBytes         int64  `json:"size_bytes"`
	ChangeSummary     string `json:"change_summary"`
	CreatedByOperator string `json:"created_by_operator"`
	Status            string `json:"status"`
	CreatedAt         int64  `json:"created_at"`
}

// AcceptanceCheck is one automated or human check tied to a specific version+hash.
type AcceptanceCheck struct {
	ID                 int64  `json:"id"`
	ChallengeID        string `json:"challenge_id"`
	DeliverableVersion int    `json:"deliverable_version"`
	DeliverableSHA256  string `json:"deliverable_sha256"`
	CheckKey           string `json:"check_key"`
	Label              string `json:"label"`
	Kind               string `json:"kind"` // auto | human
	Required           bool   `json:"required"`
	Status             string `json:"status"` // pass | fail | pending_human | stale
	Detail             string `json:"detail"`
	Checker            string `json:"checker"`
	CheckedAt          int64  `json:"checked_at"`
}

// DeliverableVerdict is the single authoritative acceptance summary for a task.
type DeliverableVerdict struct {
	LatestVersion int                 `json:"latest_version"`
	Status        string              `json:"status"` // pending | checking | needs_revision | awaiting_review | accepted
	Reason        string              `json:"reason,omitempty"`
	Files         []DeliverableRecord `json:"files"`
	Checks        []AcceptanceCheck   `json:"checks"`
	PassedAuto    int                 `json:"passed_auto"`
	FailedAuto    int                 `json:"failed_auto"`
	PendingHuman  int                 `json:"pending_human"`
	StaleChecks   int                 `json:"stale_checks"`
}

// CommitDeliverable records a new versioned deliverable file on the board,
// supersedes older active entries for the same logical name, marks prior-hash
// checks stale, and bumps challenges.board_version to invalidate caches.
func (b *Board) CommitDeliverable(ctx context.Context, d DeliverableRecord) (DeliverableRecord, error) {
	if !b.hasTable(ctx, "task_deliverables") {
		return DeliverableRecord{}, errors.New("task_deliverables table unavailable")
	}
	d.ChallengeID = strings.TrimSpace(d.ChallengeID)
	d.LogicalName = strings.TrimSpace(d.LogicalName)
	d.RelPath = strings.TrimSpace(d.RelPath)
	d.SHA256 = strings.TrimSpace(d.SHA256)
	if d.ChallengeID == "" || d.LogicalName == "" || d.RelPath == "" {
		return DeliverableRecord{}, errors.New("challenge_id, logical_name, and rel_path are required")
	}
	if d.ID == "" {
		d.ID = newID("dlv")
	}
	if d.CreatedAt == 0 {
		d.CreatedAt = time.Now().Unix()
	}
	if d.Status == "" {
		d.Status = DelivChecking
	}

	tx, err := b.db.BeginTx(ctx, nil)
	if err != nil {
		return DeliverableRecord{}, err
	}
	defer func() { _ = tx.Rollback() }()

	if d.Version <= 0 {
		var maxVer int
		if err := tx.QueryRowContext(ctx,
			`SELECT COALESCE(MAX(version), 0) FROM task_deliverables WHERE challenge_id = ?`, d.ChallengeID,
		).Scan(&maxVer); err != nil {
			return DeliverableRecord{}, err
		}
		d.Version = maxVer + 1
	}

	// Mark earlier non-superseded versions of the same logical file as superseded.
	if _, err := tx.ExecContext(ctx, `
		UPDATE task_deliverables SET status = ?
		WHERE challenge_id = ? AND logical_name = ? AND version < ? AND status != ?`,
		DelivSuperseded, d.ChallengeID, d.LogicalName, d.Version, DelivSuperseded,
	); err != nil {
		return DeliverableRecord{}, err
	}

	// Invalidate prior acceptance checks whose hash differs from the newly committed file.
	if d.SHA256 != "" {
		_, _ = tx.ExecContext(ctx, `
			UPDATE task_acceptance_checks SET status = ?
			WHERE challenge_id = ? AND deliverable_version < ? AND deliverable_sha256 != ? AND status = ?`,
			CheckStale, d.ChallengeID, d.Version, d.SHA256, CheckPass,
		)
	}

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO task_deliverables (
			id, challenge_id, version, logical_name, rel_path, sha256, size_bytes,
			change_summary, created_by_operator, status, created_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		d.ID, d.ChallengeID, d.Version, d.LogicalName, d.RelPath, d.SHA256, d.SizeBytes,
		d.ChangeSummary, d.CreatedByOperator, d.Status, d.CreatedAt,
	); err != nil {
		return DeliverableRecord{}, err
	}
	if err := tx.Commit(); err != nil {
		return DeliverableRecord{}, err
	}
	b.bumpVersion(ctx, d.ChallengeID)
	return d, nil
}

// NextDeliverableVersion returns the next monotonic integer version for challengeID.
func (b *Board) NextDeliverableVersion(ctx context.Context, challengeID string) (int, error) {
	if !b.hasTable(ctx, "task_deliverables") {
		return 1, nil
	}
	var maxVer int
	err := b.db.QueryRowContext(ctx,
		`SELECT COALESCE(MAX(version), 0) FROM task_deliverables WHERE challenge_id = ?`, challengeID,
	).Scan(&maxVer)
	return maxVer + 1, err
}

// ListDeliverables returns all committed deliverable versions for challengeID (newest first).
func (b *Board) ListDeliverables(ctx context.Context, challengeID string) ([]DeliverableRecord, error) {
	if !b.hasTable(ctx, "task_deliverables") {
		return []DeliverableRecord{}, nil
	}
	rows, err := b.db.QueryContext(ctx, `
		SELECT id, challenge_id, version, logical_name, rel_path, sha256, size_bytes,
		       change_summary, created_by_operator, status, created_at
		FROM task_deliverables
		WHERE challenge_id = ?
		ORDER BY version DESC, id ASC`, challengeID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []DeliverableRecord{}
	for rows.Next() {
		var d DeliverableRecord
		if err := rows.Scan(&d.ID, &d.ChallengeID, &d.Version, &d.LogicalName, &d.RelPath, &d.SHA256,
			&d.SizeBytes, &d.ChangeSummary, &d.CreatedByOperator, &d.Status, &d.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// UpsertAcceptanceCheck records or updates one check result bound to a version + SHA-256.
func (b *Board) UpsertAcceptanceCheck(ctx context.Context, c AcceptanceCheck) (AcceptanceCheck, error) {
	if !b.hasTable(ctx, "task_acceptance_checks") {
		return AcceptanceCheck{}, errors.New("task_acceptance_checks table unavailable")
	}
	c.ChallengeID = strings.TrimSpace(c.ChallengeID)
	c.CheckKey = strings.ToLower(strings.TrimSpace(c.CheckKey))
	c.Label = strings.TrimSpace(c.Label)
	if c.ChallengeID == "" || c.CheckKey == "" || c.DeliverableVersion <= 0 {
		return AcceptanceCheck{}, errors.New("challenge_id, deliverable_version, and check_key are required")
	}
	if c.Label == "" {
		c.Label = c.CheckKey
	}
	if c.Kind != CheckKindHuman {
		c.Kind = CheckKindAuto
	}
	switch c.Status {
	case CheckPass, CheckFail, CheckPendingHuman, CheckStale:
	default:
		if c.Kind == CheckKindHuman {
			c.Status = CheckPendingHuman
		} else {
			c.Status = CheckFail
		}
	}
	if c.CheckedAt == 0 {
		c.CheckedAt = time.Now().Unix()
	}
	_, err := b.db.ExecContext(ctx, `
		INSERT INTO task_acceptance_checks (
			challenge_id, deliverable_version, deliverable_sha256, check_key, label,
			kind, required, status, detail, checker, checked_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(challenge_id, deliverable_version, check_key) DO UPDATE SET
			deliverable_sha256=excluded.deliverable_sha256,
			label=excluded.label,
			kind=excluded.kind,
			required=excluded.required,
			status=excluded.status,
			detail=excluded.detail,
			checker=excluded.checker,
			checked_at=excluded.checked_at`,
		c.ChallengeID, c.DeliverableVersion, c.DeliverableSHA256, c.CheckKey, c.Label,
		c.Kind, boolToInt(c.Required), c.Status, c.Detail, c.Checker, c.CheckedAt,
	)
	if err != nil {
		return AcceptanceCheck{}, err
	}
	b.bumpVersion(ctx, c.ChallengeID)
	return c, nil
}

// ListAcceptanceChecks returns checks for challengeID; if version > 0 filters to that version.
func (b *Board) ListAcceptanceChecks(ctx context.Context, challengeID string, version int) ([]AcceptanceCheck, error) {
	if !b.hasTable(ctx, "task_acceptance_checks") {
		return []AcceptanceCheck{}, nil
	}
	query := `
		SELECT id, challenge_id, deliverable_version, deliverable_sha256, check_key, label,
		       kind, required, status, detail, checker, checked_at
		FROM task_acceptance_checks
		WHERE challenge_id = ?`
	args := []any{challengeID}
	if version > 0 {
		query += ` AND deliverable_version = ?`
		args = append(args, version)
	}
	query += ` ORDER BY deliverable_version DESC, id ASC`
	rows, err := b.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AcceptanceCheck{}
	for rows.Next() {
		var c AcceptanceCheck
		var req int
		if err := rows.Scan(&c.ID, &c.ChallengeID, &c.DeliverableVersion, &c.DeliverableSHA256, &c.CheckKey,
			&c.Label, &c.Kind, &req, &c.Status, &c.Detail, &c.Checker, &c.CheckedAt); err != nil {
			return nil, err
		}
		c.Required = req == 1
		out = append(out, c)
	}
	return out, rows.Err()
}

// EvaluateDeliverableAcceptance computes the single authoritative acceptance
// verdict for the latest committed version of challengeID.
func (b *Board) EvaluateDeliverableAcceptance(ctx context.Context, challengeID string) (DeliverableVerdict, error) {
	all, err := b.ListDeliverables(ctx, challengeID)
	if err != nil {
		return DeliverableVerdict{}, err
	}
	if len(all) == 0 {
		return DeliverableVerdict{Status: "pending", Reason: "尚未生成任何交付版本", Files: []DeliverableRecord{}, Checks: []AcceptanceCheck{}}, nil
	}
	latestVer := all[0].Version
	var latestFiles []DeliverableRecord
	hashByVer := map[string]bool{}
	anyNeedsRev := false
	allAccepted := true
	for _, d := range all {
		if d.Version == latestVer {
			latestFiles = append(latestFiles, d)
			if d.SHA256 != "" {
				hashByVer[d.SHA256] = true
			}
			if d.Status == DelivNeedsRevision {
				anyNeedsRev = true
			}
			if d.Status != DelivAccepted {
				allAccepted = false
			}
		}
	}
	checks, err := b.ListAcceptanceChecks(ctx, challengeID, latestVer)
	if err != nil {
		return DeliverableVerdict{}, err
	}
	v := DeliverableVerdict{
		LatestVersion: latestVer,
		Files:         latestFiles,
		Checks:        checks,
	}
	hasRequiredFail := false
	hasRequiredPendingHuman := false
	hasRequiredStale := false
	for i := range checks {
		c := checks[i]
		// If a check was bound to a hash that no longer matches any file in latestVer, treat it as stale.
		if c.DeliverableSHA256 != "" && len(hashByVer) > 0 && !hashByVer[c.DeliverableSHA256] {
			c.Status = CheckStale
			v.Checks[i].Status = CheckStale
		}
		switch c.Status {
		case CheckPass:
			if c.Kind == CheckKindAuto {
				v.PassedAuto++
			}
		case CheckFail:
			if c.Kind == CheckKindAuto {
				v.FailedAuto++
			}
			if c.Required {
				hasRequiredFail = true
			}
		case CheckPendingHuman:
			v.PendingHuman++
			if c.Required {
				hasRequiredPendingHuman = true
			}
		case CheckStale:
			v.StaleChecks++
			if c.Required {
				hasRequiredStale = true
			}
		}
	}

	switch {
	case anyNeedsRev:
		v.Status = DelivNeedsRevision
		v.Reason = "已退回修订，等待产出新版本"
	case hasRequiredFail:
		v.Status = DelivNeedsRevision
		v.Reason = fmt.Sprintf("存在 %d 项必需校验未通过", v.FailedAuto)
	case hasRequiredStale:
		v.Status = DelivChecking
		v.Reason = "文件或规则已变更，需对当前版本重新核验"
	case hasRequiredPendingHuman:
		v.Status = DelivAwaitingReview
		v.Reason = fmt.Sprintf("自动校验已通过，仍有 %d 项等待人工确认", v.PendingHuman)
	case allAccepted:
		v.Status = DelivAccepted
		v.Reason = "当前版本已通过必需检查并确认交付"
	case len(checks) == 0:
		v.Status = DelivAwaitingReview
		v.Reason = "交付文件已生成，等待人工查看确认"
	default:
		v.Status = DelivAwaitingReview
		v.Reason = "自动校验已通过，等待人工确认交付"
	}
	return v, nil
}

// ReviewDeliverable applies an optimistic-locked human accept or reject decision
// against (version, expectedSHA256). Returns ErrVersionConflict if a newer
// version exists or the SHA-256 does not match the current version on disk.
func (b *Board) ReviewDeliverable(ctx context.Context, challengeID string, version int, expectedSHA256, action, feedback string) (DeliverableVerdict, error) {
	all, err := b.ListDeliverables(ctx, challengeID)
	if err != nil {
		return DeliverableVerdict{}, err
	}
	if len(all) == 0 {
		return DeliverableVerdict{}, sql.ErrNoRows
	}
	latestVer := all[0].Version
	if version != latestVer {
		return DeliverableVerdict{}, fmt.Errorf("%w (requested v%d, current v%d)", ErrVersionConflict, version, latestVer)
	}
	if strings.TrimSpace(expectedSHA256) != "" {
		matched := false
		for _, d := range all {
			if d.Version == version && d.SHA256 == strings.TrimSpace(expectedSHA256) {
				matched = true
				break
			}
		}
		if !matched {
			return DeliverableVerdict{}, fmt.Errorf("%w (sha256 mismatch on v%d)", ErrVersionConflict, version)
		}
	}

	action = strings.ToLower(strings.TrimSpace(action))
	now := time.Now().Unix()
	switch action {
	case "accept":
		verdict, err := b.EvaluateDeliverableAcceptance(ctx, challengeID)
		if err != nil {
			return DeliverableVerdict{}, err
		}
		if verdict.FailedAuto > 0 {
			return DeliverableVerdict{}, fmt.Errorf("当前版本 v%d 仍有 %d 项自动校验未通过，无法确认交付", version, verdict.FailedAuto)
		}
		if verdict.StaleChecks > 0 {
			return DeliverableVerdict{}, fmt.Errorf("当前版本 v%d 的校验已过期，请重新校验后再确认", version)
		}
		// Mark all pending human checks on this version as passed.
		if _, err := b.db.ExecContext(ctx, `
			UPDATE task_acceptance_checks
			SET status = ?, checker = 'human', detail = CASE WHEN ? != '' THEN ? ELSE detail END, checked_at = ?
			WHERE challenge_id = ? AND deliverable_version = ? AND kind = ? AND status = ?`,
			CheckPass, strings.TrimSpace(feedback), strings.TrimSpace(feedback), now,
			challengeID, version, CheckKindHuman, CheckPendingHuman,
		); err != nil {
			return DeliverableVerdict{}, err
		}
		// Ensure at least one explicit human sign-off check exists on this version.
		sha := ""
		if len(verdict.Files) > 0 {
			sha = verdict.Files[0].SHA256
		}
		_, _ = b.UpsertAcceptanceCheck(ctx, AcceptanceCheck{
			ChallengeID:        challengeID,
			DeliverableVersion: version,
			DeliverableSHA256:  sha,
			CheckKey:           "human_signoff",
			Label:              "人工确认交付",
			Kind:               CheckKindHuman,
			Required:           true,
			Status:             CheckPass,
			Detail:             strings.TrimSpace(feedback),
			Checker:            "human",
			CheckedAt:          now,
		})
		if _, err := b.db.ExecContext(ctx, `
			UPDATE task_deliverables SET status = ? WHERE challenge_id = ? AND version = ?`,
			DelivAccepted, challengeID, version,
		); err != nil {
			return DeliverableVerdict{}, err
		}
	case "reject":
		if _, err := b.db.ExecContext(ctx, `
			UPDATE task_deliverables SET status = ? WHERE challenge_id = ? AND version = ?`,
			DelivNeedsRevision, challengeID, version,
		); err != nil {
			return DeliverableVerdict{}, err
		}
		sha := ""
		for _, d := range all {
			if d.Version == version && d.SHA256 != "" {
				sha = d.SHA256
				break
			}
		}
		note := strings.TrimSpace(feedback)
		if note == "" {
			note = "人工退回要求修订"
		}
		_, _ = b.UpsertAcceptanceCheck(ctx, AcceptanceCheck{
			ChallengeID:        challengeID,
			DeliverableVersion: version,
			DeliverableSHA256:  sha,
			CheckKey:           "human_review",
			Label:              "人工复核意见",
			Kind:               CheckKindHuman,
			Required:           true,
			Status:             CheckFail,
			Detail:             note,
			Checker:            "human",
			CheckedAt:          now,
		})
	default:
		return DeliverableVerdict{}, fmt.Errorf("unknown review action %q (expected accept or reject)", action)
	}
	b.bumpVersion(ctx, challengeID)
	return b.EvaluateDeliverableAcceptance(ctx, challengeID)
}
