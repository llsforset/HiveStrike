package board

import (
	"context"
	"crypto/rand"
	"database/sql"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"

	_ "modernc.org/sqlite"
)

//go:embed schema.sql
var schemaSQL string

type Board struct {
	db *sql.DB

	cacheMu sync.RWMutex
	cache   map[string]cachedView

	runMu        sync.RWMutex
	currentRunID string

	redactMu sync.RWMutex
	redactor func(string) string
}

type cachedView struct {
	version int64
	minute  int64
	text    string
}

func Open(dbPath string) (*Board, error) {
	dsn := fmt.Sprintf("file:%s?_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)&_pragma=cache_size(-32000)&_pragma=temp_store(MEMORY)", dbPath)
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(schemaSQL); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("apply schema: %w", err)
	}
	if err := migrateSchema(db); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("migrate schema: %w", err)
	}
	_ = os.Chmod(dbPath, 0o600)
	return &Board{
		db:    db,
		cache: make(map[string]cachedView),
	}, nil
}

func migrateSchema(db *sql.DB) error {
	addCol := func(table, col, def string) error {
		rows, err := db.Query(fmt.Sprintf(`PRAGMA table_info(%s)`, table))
		if err != nil {
			return nil
		}
		defer rows.Close()
		for rows.Next() {
			var cid, notnull, pk int
			var name, typ string
			var dflt sql.NullString
			if err := rows.Scan(&cid, &name, &typ, &notnull, &dflt, &pk); err == nil && name == col {
				return nil
			}
		}
		_, err = db.Exec(fmt.Sprintf(`ALTER TABLE %s ADD COLUMN %s %s`, table, col, def))
		return err
	}
	cols := [][3]string{
		{"challenges", "container_starts", "INTEGER NOT NULL DEFAULT 0"},
		{"challenges", "reset_count", "INTEGER NOT NULL DEFAULT 0"},
		{"challenges", "park_count", "INTEGER NOT NULL DEFAULT 0"},
		{"challenges", "task_kind", "TEXT NOT NULL DEFAULT 'ctf'"},
		{"challenges", "workspace_dir", "TEXT NOT NULL DEFAULT ''"},
		{"challenges", "stalled_active_sec", "INTEGER NOT NULL DEFAULT 0"},
		{"challenges", "milestone_mask", "INTEGER NOT NULL DEFAULT 0"},
		{"challenges", "milestone_flags", "INTEGER NOT NULL DEFAULT 0"},
		{"facts", "target", "TEXT NOT NULL DEFAULT ''"},
		{"facts", "vuln_class", "TEXT NOT NULL DEFAULT ''"},
		{"facts", "severity", "TEXT NOT NULL DEFAULT 'info'"},
		{"facts", "repro_steps", "TEXT NOT NULL DEFAULT ''"},
		{"facts", "verification_status", "TEXT NOT NULL DEFAULT 'unverified'"},
		{"facts", "verified_by", "TEXT NOT NULL DEFAULT ''"},
		{"signals", "target", "TEXT NOT NULL DEFAULT ''"},
		{"chat_messages", "run_id", "TEXT NOT NULL DEFAULT ''"},
		{"operator_runs", "run_id", "TEXT NOT NULL DEFAULT ''"},
		{"token_ledger", "run_id", "TEXT NOT NULL DEFAULT ''"},
		{"flag_ledger", "run_id", "TEXT NOT NULL DEFAULT ''"},
		{"guard_events", "run_id", "TEXT NOT NULL DEFAULT ''"},
	}
	for _, c := range cols {
		if err := addCol(c[0], c[1], c[2]); err != nil {
			return err
		}
	}
	return nil
}

func (b *Board) Close() error { return b.db.Close() }
func (b *Board) DB() *sql.DB  { return b.db }

func (b *Board) hasTable(ctx context.Context, table string) bool {
	var name string
	return b.db.QueryRowContext(ctx, `SELECT name FROM sqlite_master WHERE type='table' AND name=?`, table).Scan(&name) == nil && name != ""
}

var (
	globalRedactMu sync.RWMutex
	globalRedactor func(string) string
)

func SetFlagRedactor(fn func(string) string) {
	globalRedactMu.Lock()
	globalRedactor = fn
	globalRedactMu.Unlock()
}

func RedactFlags(s string) string {
	globalRedactMu.RLock()
	fn := globalRedactor
	globalRedactMu.RUnlock()
	if fn != nil {
		return fn(s)
	}
	return s
}

func (b *Board) SetFlagRedactor(fn func(string) string) {
	b.redactMu.Lock()
	b.redactor = fn
	b.redactMu.Unlock()
}

func (b *Board) RedactFlags(s string) string {
	b.redactMu.RLock()
	fn := b.redactor
	b.redactMu.RUnlock()
	if fn != nil {
		return fn(s)
	}
	return RedactFlags(s)
}

func newID(prefix string) string {
	var buf [6]byte
	_, _ = rand.Read(buf[:])
	return prefix + "_" + hex.EncodeToString(buf[:])
}

func (b *Board) bumpVersion(ctx context.Context, challengeID string) {
	_, _ = b.db.ExecContext(ctx, `UPDATE challenges SET board_version = board_version + 1, updated_at = ? WHERE id = ?`, time.Now().Unix(), challengeID)
}

func (b *Board) UpsertChallenge(ctx context.Context, c Challenge) error {
	epJSON, _ := json.Marshal(c.TargetEndpoints)
	cidrJSON, _ := json.Marshal(c.AllowedCIDRs)
	if c.Track == "" {
		c.Track = TrackUnknown
	}
	if c.Difficulty == "" {
		c.Difficulty = DiffUnknown
	}
	if c.Status == "" {
		c.Status = StatusPending
	}
	if c.TaskKind == "" {
		c.TaskKind = TaskCTF
	}
	_, err := b.db.ExecContext(ctx, `
		INSERT INTO challenges (id, title, description, target_endpoints_json, allowed_cidrs_json,
			track, difficulty, status, base_points, hint_cost, hint_unlocked,
			first_started_at, elapsed_sec, active_elapsed_sec, budget_bonus_sec,
			container_starts, reset_count, park_count, flag_submitted, task_kind, workspace_dir,
			stalled_active_sec, milestone_mask, milestone_flags, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			title = excluded.title,
			description = excluded.description,
			target_endpoints_json = CASE WHEN excluded.target_endpoints_json != '[]' AND excluded.target_endpoints_json != 'null' THEN excluded.target_endpoints_json ELSE challenges.target_endpoints_json END,
			allowed_cidrs_json = CASE WHEN excluded.allowed_cidrs_json != '[]' AND excluded.allowed_cidrs_json != 'null' THEN excluded.allowed_cidrs_json ELSE challenges.allowed_cidrs_json END,
			track = CASE WHEN challenges.track = 'unknown' THEN excluded.track ELSE challenges.track END,
			difficulty = CASE WHEN challenges.difficulty = 'unknown' THEN excluded.difficulty ELSE challenges.difficulty END,
			base_points = CASE WHEN excluded.base_points > 0 THEN excluded.base_points ELSE challenges.base_points END,
			hint_cost = CASE WHEN excluded.hint_cost > 0 THEN excluded.hint_cost ELSE challenges.hint_cost END,
			task_kind = CASE WHEN excluded.task_kind != '' THEN excluded.task_kind ELSE challenges.task_kind END,
			workspace_dir = CASE WHEN excluded.workspace_dir != '' THEN excluded.workspace_dir ELSE challenges.workspace_dir END,
			updated_at = excluded.updated_at`,
		c.ID, c.Title, c.Description, string(epJSON), string(cidrJSON),
		string(c.Track), string(c.Difficulty), string(c.Status), c.BasePoints, c.HintCost, boolToInt(c.HintUnlocked),
		c.FirstStartedAt, c.ElapsedSec, c.ActiveElapsedSec, c.BudgetBonusSec,
		c.ContainerStarts, c.ResetCount, c.ParkCount, c.FlagSubmitted, string(c.TaskKind), c.WorkspaceDir,
		c.StalledActiveSec, c.MilestoneMask, c.MilestoneFlags, time.Now().Unix())
	return err
}

const chalSelectSQL = `SELECT id, title, description, target_endpoints_json, allowed_cidrs_json,
	track, difficulty, status, base_points, hint_cost, hint_unlocked,
	first_started_at, elapsed_sec, active_elapsed_sec, budget_bonus_sec,
	container_starts, reset_count, park_count, flag_submitted, board_version,
	task_kind, workspace_dir, stalled_active_sec, milestone_mask, milestone_flags FROM challenges`

func scanChallenge(scan func(dest ...any) error) (Challenge, error) {
	var c Challenge
	var epJSON, cidrJSON, track, diff, status, taskKind string
	var hintUnlocked int
	err := scan(&c.ID, &c.Title, &c.Description, &epJSON, &cidrJSON,
		&track, &diff, &status, &c.BasePoints, &c.HintCost, &hintUnlocked,
		&c.FirstStartedAt, &c.ElapsedSec, &c.ActiveElapsedSec, &c.BudgetBonusSec,
		&c.ContainerStarts, &c.ResetCount, &c.ParkCount, &c.FlagSubmitted, &c.BoardVersion,
		&taskKind, &c.WorkspaceDir, &c.StalledActiveSec, &c.MilestoneMask, &c.MilestoneFlags)
	if err != nil {
		return c, err
	}
	_ = json.Unmarshal([]byte(epJSON), &c.TargetEndpoints)
	_ = json.Unmarshal([]byte(cidrJSON), &c.AllowedCIDRs)
	c.Track = Track(track)
	c.Difficulty = Difficulty(diff)
	c.Status = ChallengeStatus(status)
	c.HintUnlocked = hintUnlocked != 0
	c.TaskKind = NormalizeTaskKind(taskKind, false)
	return c, nil
}

func (b *Board) ListChallenges(ctx context.Context) ([]Challenge, error) {
	rows, err := b.db.QueryContext(ctx, chalSelectSQL+` ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Challenge
	for rows.Next() {
		c, err := scanChallenge(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (b *Board) GetChallenge(ctx context.Context, id string) (*Challenge, error) {
	row := b.db.QueryRowContext(ctx, chalSelectSQL+` WHERE id = ?`, id)
	c, err := scanChallenge(row.Scan)
	if err != nil {
		return nil, err
	}
	return &c, nil
}

func (b *Board) SetStatus(ctx context.Context, id string, status ChallengeStatus) error {
	now := time.Now().Unix()
	if status != StatusPending && status != StatusParked {
		_, err := b.db.ExecContext(ctx, `UPDATE challenges SET status=?, first_started_at=CASE WHEN first_started_at=0 THEN ? ELSE first_started_at END, updated_at=? WHERE id=?`,
			string(status), now, now, id)
		return err
	}
	_, err := b.db.ExecContext(ctx, `UPDATE challenges SET status=?, updated_at=? WHERE id=?`, string(status), now, id)
	return err
}

func (b *Board) SetTargetEndpoints(ctx context.Context, id string, endpoints []string) error {
	if endpoints == nil {
		endpoints = []string{}
	}
	epJSON, _ := json.Marshal(endpoints)
	var cur string
	if err := b.db.QueryRowContext(ctx, `SELECT target_endpoints_json FROM challenges WHERE id=?`, id).Scan(&cur); err == nil && cur == string(epJSON) {
		return nil
	}
	_, err := b.db.ExecContext(ctx, `UPDATE challenges SET target_endpoints_json=?, board_version=board_version+1, updated_at=? WHERE id=?`, string(epJSON), time.Now().Unix(), id)
	return err
}

func (b *Board) SetClassification(ctx context.Context, id string, track Track, diff Difficulty) error {
	_, err := b.db.ExecContext(ctx, `UPDATE challenges SET track=?, difficulty=?, board_version=board_version+1, updated_at=? WHERE id=?`, string(track), string(diff), time.Now().Unix(), id)
	return err
}

func (b *Board) MarkSolved(ctx context.Context, id, flag string) error {
	_, err := b.db.ExecContext(ctx, `UPDATE challenges SET status='solved', flag_submitted=?, board_version=board_version+1, updated_at=? WHERE id=?`, flag, time.Now().Unix(), id)
	return err
}

func (b *Board) MarkHintUnlocked(ctx context.Context, id string) error {
	_, err := b.db.ExecContext(ctx, `UPDATE challenges SET hint_unlocked=1, board_version=board_version+1, updated_at=? WHERE id=?`, time.Now().Unix(), id)
	return err
}

func (b *Board) AddActiveElapsed(ctx context.Context, id string, deltaSec int64) error {
	_, err := b.db.ExecContext(ctx, `UPDATE challenges SET active_elapsed_sec = active_elapsed_sec + ?, elapsed_sec = elapsed_sec + ?, stalled_active_sec = stalled_active_sec + ?, updated_at=? WHERE id=?`, deltaSec, deltaSec, deltaSec, time.Now().Unix(), id)
	return err
}

func (b *Board) SetStalledActive(ctx context.Context, id string, sec int64) error {
	_, err := b.db.ExecContext(ctx, `UPDATE challenges SET stalled_active_sec=?, updated_at=? WHERE id=?`, sec, time.Now().Unix(), id)
	return err
}

func (b *Board) SetActiveElapsed(ctx context.Context, id string, sec int64) error {
	_, err := b.db.ExecContext(ctx, `UPDATE challenges SET active_elapsed_sec=?, updated_at=? WHERE id=?`, sec, time.Now().Unix(), id)
	return err
}

func (b *Board) AddBudgetBonus(ctx context.Context, id string, bonusSec int64) error {
	_, err := b.db.ExecContext(ctx, `UPDATE challenges SET budget_bonus_sec = budget_bonus_sec + ?, updated_at=? WHERE id=?`, bonusSec, time.Now().Unix(), id)
	return err
}

func (b *Board) IncrementContainerStarts(ctx context.Context, challengeID string) error {
	_, err := b.db.ExecContext(ctx, `UPDATE challenges SET container_starts = container_starts + 1, updated_at = ? WHERE id = ?`, time.Now().Unix(), challengeID)
	return err
}

func (b *Board) IncrementResetCount(ctx context.Context, challengeID string) error {
	_, err := b.db.ExecContext(ctx, `UPDATE challenges SET reset_count = reset_count + 1, updated_at = ? WHERE id = ?`, time.Now().Unix(), challengeID)
	return err
}

func (b *Board) IncrementParkCount(ctx context.Context, challengeID string) error {
	_, err := b.db.ExecContext(ctx, `UPDATE challenges SET park_count = park_count + 1, updated_at = ? WHERE id = ?`, time.Now().Unix(), challengeID)
	return err
}

func (b *Board) LoadResetCounts(ctx context.Context) (map[string]int, error) {
	rows, err := b.db.QueryContext(ctx, `SELECT id, reset_count FROM challenges WHERE reset_count > 0`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var id string
		var n int
		if err := rows.Scan(&id, &n); err == nil {
			out[id] = n
		}
	}
	return out, rows.Err()
}

func (b *Board) AddArtifact(ctx context.Context, a Artifact) (string, error) {
	if a.ID == "" {
		a.ID = newID("art")
	}
	if a.CreatedAt.IsZero() {
		a.CreatedAt = time.Now()
	}
	_, err := b.db.ExecContext(ctx, `INSERT INTO artifacts (id, challenge_id, kind, file_path, sha256, size_bytes, created_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		a.ID, a.ChallengeID, a.Kind, a.FilePath, a.SHA256, a.SizeBytes, a.CreatedAt.Unix())
	return a.ID, err
}

func (b *Board) GetArtifact(ctx context.Context, id string) (*Artifact, error) {
	var a Artifact
	var ts int64
	err := b.db.QueryRowContext(ctx, `SELECT id, challenge_id, kind, file_path, sha256, size_bytes, created_at FROM artifacts WHERE id=?`, id).
		Scan(&a.ID, &a.ChallengeID, &a.Kind, &a.FilePath, &a.SHA256, &a.SizeBytes, &ts)
	if err != nil {
		return nil, err
	}
	a.CreatedAt = time.Unix(ts, 0)
	return &a, nil
}

func (b *Board) ListArtifacts(ctx context.Context, challengeID string, limit int) ([]Artifact, error) {
	if limit <= 0 {
		limit = 100
	}
	rows, err := b.db.QueryContext(ctx, `SELECT id, challenge_id, kind, file_path, sha256, size_bytes, created_at FROM artifacts WHERE challenge_id=? ORDER BY created_at DESC LIMIT ?`, challengeID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Artifact
	for rows.Next() {
		var a Artifact
		var ts int64
		if err := rows.Scan(&a.ID, &a.ChallengeID, &a.Kind, &a.FilePath, &a.SHA256, &a.SizeBytes, &ts); err != nil {
			return nil, err
		}
		a.CreatedAt = time.Unix(ts, 0)
		out = append(out, a)
	}
	return out, rows.Err()
}

// AddFact persists a finding with provenance verification, automatically
// mirrors confirmed assets/credentials into Vault, and emits a [KEY ASSET]
// pulse when a verified credential/foothold/token is discovered.
func (b *Board) AddFact(ctx context.Context, f Fact) (string, error) {
	if f.Kind != "origin" && f.Kind != "hint" && strings.TrimSpace(f.EvidenceArtifactID) == "" {
		return "", errors.New("fact requires evidence_artifact_id")
	}
	if f.EvidenceArtifactID != "" {
		var n int
		if err := b.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM artifacts WHERE id=? AND challenge_id=?`, f.EvidenceArtifactID, f.ChallengeID).Scan(&n); err != nil || n == 0 {
			_ = b.RecordGuardEvent(ctx, "invalid_artifact_ref", f.ChallengeID, "fact:"+f.EvidenceArtifactID)
			return "", fmt.Errorf("artifact %s not found on challenge %s", f.EvidenceArtifactID, f.ChallengeID)
		}
	}
	if f.ID == "" {
		f.ID = newID("fact")
	}
	if f.CreatedAt.IsZero() {
		f.CreatedAt = time.Now()
	}
	if f.Severity == "" {
		f.Severity = "info"
	}
	if f.VerificationStatus == "" {
		f.VerificationStatus = "unverified"
	}
	_, err := b.db.ExecContext(ctx, `
		INSERT INTO facts (id, challenge_id, kind, title, summary, target, vuln_class, severity, repro_steps, verification_status, verified_by, evidence_artifact_id, creator_operator, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		f.ID, f.ChallengeID, f.Kind, ClipRunes(f.Title, 200), ClipRunes(f.Summary, 800),
		ClipRunes(f.Target, 160), ClipRunes(f.VulnClass, 80), f.Severity, ClipRunes(f.ReproSteps, 1000),
		f.VerificationStatus, f.VerifiedBy, f.EvidenceArtifactID, f.CreatorOperator, f.CreatedAt.Unix())
	if err != nil {
		return "", err
	}
	b.mirrorFactToVault(ctx, f)
	if IsSubstantiveFact(f) {
		b.BroadcastKeyAsset(ctx, f.ChallengeID, f.CreatorOperator, f.Kind, f.Title, f.EvidenceArtifactID)
	}
	b.bumpVersion(ctx, f.ChallengeID)
	return f.ID, nil
}

func (b *Board) VerifyFact(ctx context.Context, factID, status, verifierID string) error {
	if status != "verified" && status != "refuted" {
		return fmt.Errorf("invalid verification status: %s", status)
	}
	_, err := b.db.ExecContext(ctx, `UPDATE facts SET verification_status=?, verified_by=? WHERE id=?`, status, verifierID, factID)
	return err
}

func (b *Board) ListFacts(ctx context.Context, challengeID string, limit int) ([]Fact, error) {
	if limit <= 0 {
		limit = 64
	}
	rows, err := b.db.QueryContext(ctx, `
		SELECT id, challenge_id, kind, title, summary, target, vuln_class, severity, repro_steps, verification_status, verified_by, evidence_artifact_id, creator_operator, created_at
		FROM facts WHERE challenge_id=? ORDER BY created_at DESC LIMIT ?`, challengeID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Fact
	for rows.Next() {
		var f Fact
		var ts int64
		if err := rows.Scan(&f.ID, &f.ChallengeID, &f.Kind, &f.Title, &f.Summary, &f.Target, &f.VulnClass, &f.Severity, &f.ReproSteps, &f.VerificationStatus, &f.VerifiedBy, &f.EvidenceArtifactID, &f.CreatorOperator, &ts); err != nil {
			return nil, err
		}
		f.CreatedAt = time.Unix(ts, 0)
		out = append(out, f)
	}
	return out, rows.Err()
}

func (b *Board) ListRecentFacts(ctx context.Context, challengeID string, limit int) ([]Fact, error) {
	return b.ListFacts(ctx, challengeID, limit)
}

func (b *Board) CountFacts(ctx context.Context, challengeID string) (int64, error) {
	var n int64
	err := b.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM facts WHERE challenge_id=?`, challengeID).Scan(&n)
	return n, err
}

func (b *Board) EmitSignal(ctx context.Context, s Signal) (string, error) {
	if s.ID == "" {
		s.ID = newID("sig")
	}
	if s.PriorityBase <= 0 {
		s.PriorityBase = 1.0
	}
	if s.HalfLifeSec <= 0 {
		s.HalfLifeSec = DefaultHalfLifeSec(s.Kind)
	}
	if s.PayloadJSON == "" {
		s.PayloadJSON = "{}"
	}
	if s.CreatedAt.IsZero() {
		s.CreatedAt = time.Now()
	}
	// Deduplicate identical open signal titles on the same challenge.
	var existingID string
	if err := b.db.QueryRowContext(ctx, `SELECT id FROM signals WHERE challenge_id=? AND resolved=0 AND lower(title)=lower(?) LIMIT 1`,
		s.ChallengeID, strings.TrimSpace(s.Title)).Scan(&existingID); err == nil && existingID != "" {
		return existingID, nil
	}
	_, err := b.db.ExecContext(ctx, `
		INSERT INTO signals (id, challenge_id, kind, target, title, payload_json, evidence_artifact_id, priority_base, half_life_sec, resolved, creator_operator, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 0, ?, ?)`,
		s.ID, s.ChallengeID, string(s.Kind), ClipRunes(strings.TrimSpace(s.Target), 160), ClipRunes(strings.TrimSpace(s.Title), 200),
		ClipRunes(s.PayloadJSON, 2000), s.EvidenceArtifactID, s.PriorityBase, s.HalfLifeSec, s.CreatorOperator, s.CreatedAt.Unix())
	if err != nil {
		return "", err
	}
	b.bumpVersion(ctx, s.ChallengeID)
	return s.ID, nil
}

func (b *Board) ResolveSignal(ctx context.Context, signalID, challengeID string) error {
	_, err := b.db.ExecContext(ctx, `UPDATE signals SET resolved=1 WHERE id=?`, signalID)
	if err == nil && challengeID != "" {
		b.bumpVersion(ctx, challengeID)
	}
	return err
}

func (b *Board) DecaySignalPriority(ctx context.Context, signalID string, factor float64) error {
	if factor <= 0 || factor >= 1 {
		factor = 0.75
	}
	_, err := b.db.ExecContext(ctx, `UPDATE signals SET priority_base = MAX(0.25, priority_base * ?) WHERE id = ?`, factor, signalID)
	return err
}

func (b *Board) ActiveSignals(ctx context.Context, challengeID string, now time.Time, minWeight float64) ([]RankedSignal, error) {
	rows, err := b.db.QueryContext(ctx, `
		SELECT id, challenge_id, kind, target, title, payload_json, evidence_artifact_id, priority_base, half_life_sec, resolved, creator_operator, created_at
		FROM signals WHERE challenge_id=? AND resolved=0`, challengeID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []RankedSignal
	for rows.Next() {
		var s Signal
		var kind string
		var res int
		var ts int64
		if err := rows.Scan(&s.ID, &s.ChallengeID, &kind, &s.Target, &s.Title, &s.PayloadJSON, &s.EvidenceArtifactID, &s.PriorityBase, &s.HalfLifeSec, &res, &s.CreatorOperator, &ts); err != nil {
			return nil, err
		}
		s.Kind = SignalKind(kind)
		s.Resolved = res != 0
		s.CreatedAt = time.Unix(ts, 0)
		age := now.Sub(s.CreatedAt).Seconds()
		if age < 0 {
			age = 0
		}
		hl := s.HalfLifeSec
		if hl <= 0 {
			hl = 3600
		}
		w := s.PriorityBase * math.Pow(0.5, age/hl)
		if w >= minWeight {
			out = append(out, RankedSignal{Signal: s, EffectiveWeight: w})
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if math.Abs(out[i].EffectiveWeight-out[j].EffectiveWeight) > 1e-6 {
			return out[i].EffectiveWeight > out[j].EffectiveWeight
		}
		return out[i].CreatedAt.After(out[j].CreatedAt)
	})
	return out, rows.Err()
}

func (b *Board) SignalsOf(ctx context.Context, challengeID string, now time.Time) ([]RankedSignal, error) {
	return b.ActiveSignals(ctx, challengeID, now, 0)
}

func (b *Board) ClaimSignalLease(ctx context.Context, signalID, operatorID, angle string, ttl time.Duration, now time.Time) (bool, error) {
	if angle == "" {
		angle = "primary"
	}
	if ttl <= 0 {
		ttl = 10 * time.Minute
	}
	exp := now.Add(ttl).Unix()
	res, err := b.db.ExecContext(ctx, `
		INSERT INTO signal_leases (signal_id, angle, owner_operator, expires_at)
		VALUES (?, ?, ?, ?)
		ON CONFLICT(signal_id, angle) DO UPDATE SET
			owner_operator = excluded.owner_operator,
			expires_at = excluded.expires_at
		WHERE signal_leases.expires_at <= ? OR signal_leases.owner_operator = excluded.owner_operator`,
		signalID, angle, operatorID, exp, now.Unix())
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

func (b *Board) ReleaseLease(ctx context.Context, signalID, angle string) error {
	if angle == "" {
		_, err := b.db.ExecContext(ctx, `DELETE FROM signal_leases WHERE signal_id=?`, signalID)
		return err
	}
	_, err := b.db.ExecContext(ctx, `DELETE FROM signal_leases WHERE signal_id=? AND angle=?`, signalID, angle)
	return err
}

// CountUnclaimedOrthogonalSignals counts distinct high-signal unclaimed targets/
// surfaces in the Intel pool so the elastic concurrency pool scales strictly on
// real orthogonal work (never spawning redundant workers onto the same surface).
func (b *Board) CountUnclaimedOrthogonalSignals(ctx context.Context, challengeID string, now time.Time) int {
	sigs, err := b.ActiveSignals(ctx, challengeID, now, 0.30)
	if err != nil || len(sigs) == 0 {
		return 0
	}
	claims := b.ActiveSignalClaims(ctx, challengeID, now)
	seen := map[string]bool{}
	for _, s := range sigs {
		if claims[s.ID] != "" {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(s.Target))
		if key == "" {
			key = strings.ToLower(string(s.Kind) + ":" + ClipRunes(s.Title, 48))
		}
		seen[key] = true
	}
	return len(seen)
}

// RenderCompactBoard builds the unified compact blackboard snapshot for an
// operator: Challenge metadata + VAULT + VERIFIED FINDINGS + HOT INTEL SIGNALS
// (with live [CLAIMED by op_X] leases). Attempts are omitted by default to save
// tokens and avoid anchoring bias (queryable on demand via board_read).
func (b *Board) RenderCompactBoard(ctx context.Context, challengeID string, now time.Time) (string, error) {
	ch, err := b.GetChallenge(ctx, challengeID)
	if err != nil {
		return "", err
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "## WORKSPACE %s — %s\n", ch.ID, ch.Title)
	if len(ch.TargetEndpoints) > 0 {
		fmt.Fprintf(&sb, "Targets: %s\n", strings.Join(ch.TargetEndpoints, ", "))
	}
	if len(ch.AllowedCIDRs) > 0 {
		fmt.Fprintf(&sb, "Allowed CIDRs: %s\n", strings.Join(ch.AllowedCIDRs, ", "))
	}
	if ch.WorkspaceDir != "" {
		fmt.Fprintf(&sb, "WorkspaceDir: %s\n", ch.WorkspaceDir)
	}
	if strings.TrimSpace(ch.Description) != "" {
		fmt.Fprintf(&sb, "Description: %s\n", ClipRunes(ch.Description, 900))
	}
	sb.WriteString("\n")

	includeTaskVault := ch.TaskKind == TaskPentest
	if vault := b.RenderVaultSection(ctx, "global", challengeID, includeTaskVault); vault != "" {
		sb.WriteString(vault)
	}

	facts, _ := b.ListFacts(ctx, challengeID, 24)
	if len(facts) > 0 {
		sb.WriteString("### FINDINGS (VERIFIED EVIDENCE)\n")
		for _, f := range facts {
			vtag := ""
			if f.VerificationStatus == "verified" || f.VerificationStatus == "refuted" {
				vtag = "[" + f.VerificationStatus + "]"
			}
			fmt.Fprintf(&sb, "- [%s][%s]%s %s — %s (art=%s)\n",
				f.ID, f.Kind, vtag, ClipRunes(f.Title, 110), ClipRunes(f.Summary, 160), f.EvidenceArtifactID)
		}
		sb.WriteString("\n")
	}

	sigs, _ := b.ActiveSignals(ctx, challengeID, now, 0.20)
	if len(sigs) > 0 {
		claims := b.ActiveSignalClaims(ctx, challengeID, now)
		sb.WriteString("### HOT INTEL SIGNALS (CLAIM AN UNCLAIMED HIGH-WEIGHT LEAD)\n")
		limit := len(sigs)
		if limit > 16 {
			limit = 16
		}
		for _, s := range sigs[:limit] {
			claimTag := ""
			if owner := claims[s.ID]; owner != "" {
				claimTag = " [CLAIMED by " + owner + "]"
			}
			tgt := ""
			if s.Target != "" {
				tgt = " @" + s.Target
			}
			fmt.Fprintf(&sb, "- [%s][%s w=%.2f]%s%s %s\n",
				s.ID, s.Kind, s.EffectiveWeight, claimTag, tgt, ClipRunes(s.Title, 120))
		}
		sb.WriteString("\n")
	}
	return sb.String(), nil
}

func (b *Board) RecordTokenUsage(ctx context.Context, e TokenUsageEntry) error {
	_, err := b.db.ExecContext(ctx, `
		INSERT INTO token_ledger (challenge_id, operator_id, model_id, tier, prompt_tokens, completion_tokens, cost_usd, run_id, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		e.ChallengeID, e.OperatorID, e.ModelID, e.Tier, e.PromptTokens, e.CompletionTokens, e.CostUSD, b.CurrentRunID(), time.Now().Unix())
	return err
}

func (b *Board) ChallengeTokenTotals(ctx context.Context, challengeID string) (int64, float64, error) {
	var total int64
	var cost float64
	err := b.db.QueryRowContext(ctx, `SELECT COALESCE(SUM(prompt_tokens+completion_tokens),0), COALESCE(SUM(cost_usd),0) FROM token_ledger WHERE challenge_id=?`, challengeID).Scan(&total, &cost)
	return total, cost, err
}

func (b *Board) TierTokenShare(ctx context.Context, tier string) (float64, error) {
	var tierTok, allTok int64
	_ = b.db.QueryRowContext(ctx, `SELECT COALESCE(SUM(prompt_tokens+completion_tokens),0) FROM token_ledger WHERE tier=?`, tier).Scan(&tierTok)
	err := b.db.QueryRowContext(ctx, `SELECT COALESCE(SUM(prompt_tokens+completion_tokens),0) FROM token_ledger`).Scan(&allTok)
	if allTok <= 0 {
		return 0, err
	}
	return float64(tierTok) / float64(allTok), err
}

func (b *Board) ChallengeTierTokenShare(ctx context.Context, challengeID, tier string) (float64, error) {
	var tierTok, allTok int64
	_ = b.db.QueryRowContext(ctx, `SELECT COALESCE(SUM(prompt_tokens+completion_tokens),0) FROM token_ledger WHERE challenge_id=? AND tier=?`, challengeID, tier).Scan(&tierTok)
	err := b.db.QueryRowContext(ctx, `SELECT COALESCE(SUM(prompt_tokens+completion_tokens),0) FROM token_ledger WHERE challenge_id=?`, challengeID).Scan(&allTok)
	if allTok <= 0 {
		return 0, err
	}
	return float64(tierTok) / float64(allTok), err
}

func (b *Board) LedgerFloor(ctx context.Context) (LedgerFloor, error) {
	var id int64
	err := b.db.QueryRowContext(ctx, `SELECT COALESCE(MAX(id),0) FROM token_ledger`).Scan(&id)
	return LedgerFloor{ID: id, Token: id}, err
}

func (b *Board) TokenTotalsAfter(ctx context.Context, afterID int64) (TierTokens, map[string]TierTokens, error) {
	rows, err := b.db.QueryContext(ctx, `SELECT tier, COUNT(*), COALESCE(SUM(prompt_tokens),0), COALESCE(SUM(completion_tokens),0), COALESCE(SUM(cost_usd),0) FROM token_ledger WHERE id > ? GROUP BY tier`, afterID)
	if err != nil {
		return TierTokens{}, nil, err
	}
	defer rows.Close()
	var total TierTokens
	byTier := map[string]TierTokens{}
	for rows.Next() {
		var tier string
		var tt TierTokens
		if err := rows.Scan(&tier, &tt.Calls, &tt.Prompt, &tt.Completion, &tt.CostUSD); err != nil {
			return total, byTier, err
		}
		tt.Total = tt.Prompt + tt.Completion
		tt.Tokens = tt.Total
		byTier[tier] = tt
		total.Calls += tt.Calls
		total.Prompt += tt.Prompt
		total.Completion += tt.Completion
		total.Total += tt.Total
		total.Tokens = total.Total
		total.CostUSD += tt.CostUSD
	}
	return total, byTier, rows.Err()
}

func (b *Board) ChallengeTokensAfter(ctx context.Context, challengeID string, afterID int64) (TierTokens, error) {
	var tt TierTokens
	err := b.db.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(SUM(prompt_tokens),0), COALESCE(SUM(completion_tokens),0), COALESCE(SUM(cost_usd),0) FROM token_ledger WHERE challenge_id=? AND id > ?`, challengeID, afterID).
		Scan(&tt.Calls, &tt.Prompt, &tt.Completion, &tt.CostUSD)
	tt.Total = tt.Prompt + tt.Completion
	tt.Tokens = tt.Total
	return tt, err
}

func (b *Board) OperatorTokenTotal(ctx context.Context, operatorID string) (int64, error) {
	var n int64
	err := b.db.QueryRowContext(ctx, `SELECT COALESCE(SUM(prompt_tokens+completion_tokens),0) FROM token_ledger WHERE operator_id=?`, operatorID).Scan(&n)
	return n, err
}

func (b *Board) RecordGuardEvent(ctx context.Context, kind, challengeID, detail string) error {
	_, err := b.db.ExecContext(ctx, `INSERT INTO guard_events (created_at, kind, challenge_id, detail, run_id) VALUES (?, ?, ?, ?, ?)`,
		time.Now().Unix(), kind, challengeID, ClipRunes(detail, 500), b.CurrentRunID())
	return err
}

func (b *Board) CountFlagLedger(ctx context.Context, status string) (int64, error) {
	var n int64
	err := b.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM flag_ledger WHERE status=?`, status).Scan(&n)
	return n, err
}

func (b *Board) AcceptedFlagCount(ctx context.Context, challengeID string) (int, error) {
	var n int
	err := b.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM flag_ledger WHERE challenge_id=? AND status='accepted' AND lower(last_response) != 'duplicate'`, challengeID).Scan(&n)
	return n, err
}

func (b *Board) HasDuplicateFlag(ctx context.Context, challengeID string) (bool, error) {
	var n int
	err := b.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM flag_ledger WHERE challenge_id=? AND status='duplicate'`, challengeID).Scan(&n)
	return n > 0, err
}

func (b *Board) SubmittedFlags(ctx context.Context) ([]string, error) {
	rows, err := b.db.QueryContext(ctx, `SELECT flag_value FROM flag_ledger`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var f string
		if err := rows.Scan(&f); err == nil && f != "" {
			out = append(out, f)
		}
	}
	return out, rows.Err()
}

func (b *Board) Counts(ctx context.Context) (map[string]int64, error) {
	out := map[string]int64{}
	for _, tbl := range []string{"challenges", "vault_items", "facts", "signals", "attempts", "artifacts", "flag_ledger", "guard_events"} {
		var n int64
		_ = b.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM `+tbl).Scan(&n)
		out[tbl] = n
	}
	return out, nil
}

func (b *Board) ProgressSnapshot(ctx context.Context, challengeID string) ProgressSnapshot {
	var ps ProgressSnapshot
	ps.Flags, _ = b.AcceptedFlagCount(ctx, challengeID)
	facts, _ := b.ListFacts(ctx, challengeID, 200)
	ps.TotalFacts = len(facts)
	for _, f := range facts {
		if IsSubstantiveFact(f) {
			ps.Substantive++
		}
	}
	sigs, _ := b.ActiveSignals(ctx, challengeID, time.Now(), 0)
	ps.Signals = len(sigs)
	return ps
}

func (b *Board) SyncMilestoneProgress(ctx context.Context, challengeID string) (advanced bool, stalledSec int64, mask int64, flags int) {
	ch, err := b.GetChallenge(ctx, challengeID)
	if err != nil {
		return false, 0, 0, 0
	}
	flags, _ = b.AcceptedFlagCount(ctx, challengeID)
	facts, _ := b.ListFacts(ctx, challengeID, 200)
	for _, f := range facts {
		if IsSubstantiveFact(f) {
			switch strings.ToLower(f.Kind) {
			case "cred", "credential":
				mask |= 1 << 0
			case "foothold", "pivot":
				mask |= 1 << 1
			case "vuln":
				mask |= 1 << 2
			default:
				mask |= 1 << 3
			}
		}
	}
	newMask := ch.MilestoneMask | mask
	advanced = flags > ch.MilestoneFlags || newMask != ch.MilestoneMask
	stalledSec = ch.StalledActiveSec
	if advanced {
		stalledSec = 0
		_, _ = b.db.ExecContext(ctx, `UPDATE challenges SET milestone_mask=?, milestone_flags=?, stalled_active_sec=0, updated_at=? WHERE id=?`,
			newMask, flags, time.Now().Unix(), challengeID)
	}
	return advanced, stalledSec, newMask, flags
}

func (b *Board) LatestAcceptedFlagAt(ctx context.Context, challengeID string) time.Time {
	var ts int64
	if err := b.db.QueryRowContext(ctx, `SELECT COALESCE(MAX(updated_at),0) FROM flag_ledger WHERE challenge_id=? AND status='accepted'`, challengeID).Scan(&ts); err == nil && ts > 0 {
		return time.Unix(ts, 0)
	}
	return time.Time{}
}

func (b *Board) LatestSubstantiveAt(ctx context.Context, challengeID string) time.Time {
	latest := b.LatestAcceptedFlagAt(ctx, challengeID)
	facts, _ := b.ListFacts(ctx, challengeID, 100)
	for _, f := range facts {
		if IsSubstantiveFact(f) && f.CreatedAt.After(latest) {
			latest = f.CreatedAt
		}
	}
	return latest
}

func (b *Board) HasProvenPrimitive(ctx context.Context, challengeID string) bool {
	facts, _ := b.ListFacts(ctx, challengeID, 100)
	for _, f := range facts {
		if IsSubstantiveFact(f) {
			return true
		}
	}
	return false
}

func (b *Board) MarkTopologyStale(ctx context.Context, challengeID string) (int64, error) {
	res, err := b.db.ExecContext(ctx, `UPDATE vault_items SET status='expired' WHERE workspace_id=? AND kind IN ('foothold','token')`, challengeID)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return n, nil
}

func (b *Board) MarkRuntimeStateStale(ctx context.Context, challengeID string, _ int) (int64, error) {
	return b.MarkTopologyStale(ctx, challengeID)
}

func (b *Board) AbortOrphanOperatorRuns(ctx context.Context) (int64, error) {
	res, err := b.db.ExecContext(ctx, `UPDATE operator_runs SET ended_at=?, outcome='interrupted' WHERE ended_at=0`, time.Now().Unix())
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return n, nil
}

// Quality gates: block negative or speculative titles from entering Vault or
// resetting stall timers.
func IsNegativeOrSpeculativeTitle(title string) bool {
	t := strings.ToLower(strings.TrimSpace(title))
	if t == "" {
		return true
	}
	for _, p := range []string{
		"if ", "once ", "when ", "unless ", "suppose ", "assuming ",
		"could ", "might ", "would ", "potential ", "possible ", "hypothetical",
		"remaining ", "try ", "check ",
	} {
		if strings.HasPrefix(t, p) {
			return true
		}
	}
	for _, kw := range []string{
		"dead handler", "no rce", "no vuln", "not vulnerable", "does not execute", "unreachable",
		"0 hits", "zero hits", "0 escapes", "0 new ", "0 anomalies", "0 valid", "0 cred", "0 match",
		"anom=0", "no hits", "no match", "no valid", "no cred",
		"zero deviation", "yields zero", "all 500", "all 404", "all 302",
		"if found", "once obtained", "still untested", "untouched", "not yet obtained", "not yet verified",
	} {
		if strings.Contains(t, kw) {
			return true
		}
	}
	return false
}

func IsSubstantiveFact(f Fact) bool {
	switch strings.ToLower(strings.TrimSpace(f.Kind)) {
	case "cred", "credential", "foothold", "pivot", "loot", "flag":
		return !IsNegativeOrSpeculativeTitle(f.Title)
	case "vuln":
		if IsNegativeOrSpeculativeTitle(f.Title) {
			return false
		}
		t := strings.ToLower(f.Title)
		for _, kw := range []string{"uid=0", "root shell", "rce", "code execution", "command execution", "arbitrary file read", "arbitrary file write", "admin session", "admin token", "auth bypass", "sql injection", "confirmed "} {
			if strings.Contains(t, kw) {
				return true
			}
		}
	}
	return false
}

func IsSubstantiveSignal(s Signal) bool {
	if IsNegativeOrSpeculativeTitle(s.Title) {
		return false
	}
	return s.Kind == SigCredential || s.Kind == SigShellSession || s.Kind == SigInternalNet
}

func ClipRunes(s string, n int) string {
	r := []rune(strings.TrimSpace(s))
	if n <= 0 || len(r) <= n {
		return string(r)
	}
	return string(r[:n]) + "..."
}

func clipRunes(s string, n int) string { return ClipRunes(s, n) }

func FirstLine(s string) string {
	s = strings.TrimSpace(s)
	if idx := strings.IndexAny(s, "\r\n"); idx >= 0 {
		s = s[:idx]
	}
	return strings.TrimFunc(s, unicode.IsSpace)
}

func boolToInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

var _ = regexp.MustCompile
