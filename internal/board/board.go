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
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"

	_ "modernc.org/sqlite"
)

//go:embed schema.sql
var schemaSQL string

//go:embed schema_knowledge.sql
var schemaKnowledgeSQL string

//go:embed schema_attempts.sql
var schemaAttemptsSQL string

//go:embed schema_votes.sql
var schemaVotesSQL string

type Board struct {
	db *sql.DB

	cacheMu       sync.RWMutex
	cache         map[string]cachedView
	focusedCache  map[string]cachedView
	deadWaysCache map[string]cachedDeadWays

	runMu        sync.RWMutex
	currentRunID string
	legacySchema     bool
	noTaskCols       bool
	noWritePolicyCol bool
}

type cachedDeadWays struct {
	version int64
	ways    []DeadWay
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
	// Single connection: callers must close Rows before starting another query.
	db.SetMaxOpenConns(1)
	// The later files only add tables and indexes, so an older blackboard is
	// brought up to date by the same statements.
	applied := schemaSQL + "\n" + schemaKnowledgeSQL + "\n" + schemaAttemptsSQL + "\n" + schemaVotesSQL
	if _, err := db.Exec(applied); err != nil && strings.Contains(strings.ToLower(err.Error()), "trigram") {
		applied = strings.ReplaceAll(schemaSQL, "tokenize='trigram'", "tokenize='unicode61'") + "\n" + schemaKnowledgeSQL + "\n" + schemaAttemptsSQL + "\n" + schemaVotesSQL
		if _, err2 := db.Exec(applied); err2 != nil {
			_ = db.Close()
			return nil, fmt.Errorf("apply schema: %w", err2)
		}
	} else if err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("apply schema: %w", err)
	}
	if err := migrateSchema(db); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("migrate schema: %w", err)
	}
	// The ledger holds every accepted flag. Only the engine user needs to read it.
	_ = os.Chmod(dbPath, 0o600)
	return &Board{
		db:            db,
		cache:         make(map[string]cachedView),
		focusedCache:  make(map[string]cachedView),
		deadWaysCache: make(map[string]cachedDeadWays),
	}, nil
}

func (b *Board) Close() error { return b.db.Close() }

func (b *Board) DB() *sql.DB { return b.db }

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
	// Only metadata moves on conflict, and only when it actually changed: a periodic
	// re-sync must not bump the board version and invalidate every operator's cached view.
	_, err := b.db.ExecContext(ctx, `
		INSERT INTO challenges (id, title, description, target_endpoints_json, allowed_cidrs_json, track, difficulty, status, base_points, hint_cost, hint_unlocked, first_started_at, elapsed_sec, flag_submitted, task_kind, write_policy, workspace_dir, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			title=excluded.title, description=excluded.description,
			target_endpoints_json=excluded.target_endpoints_json,
			allowed_cidrs_json=excluded.allowed_cidrs_json,
			base_points=excluded.base_points, hint_cost=excluded.hint_cost,
			task_kind=CASE WHEN excluded.task_kind != '' THEN excluded.task_kind ELSE challenges.task_kind END,
			write_policy=CASE WHEN excluded.write_policy != '' THEN excluded.write_policy ELSE challenges.write_policy END,
			workspace_dir=CASE WHEN excluded.workspace_dir != '' THEN excluded.workspace_dir ELSE challenges.workspace_dir END,
			board_version=challenges.board_version+1, updated_at=excluded.updated_at
		WHERE challenges.title IS NOT excluded.title
		   OR challenges.description IS NOT excluded.description
		   OR challenges.target_endpoints_json IS NOT excluded.target_endpoints_json
		   OR challenges.allowed_cidrs_json IS NOT excluded.allowed_cidrs_json
		   OR challenges.base_points IS NOT excluded.base_points
		   OR challenges.hint_cost IS NOT excluded.hint_cost
		   OR (excluded.task_kind != '' AND challenges.task_kind IS NOT excluded.task_kind)
		   OR (excluded.write_policy != '' AND challenges.write_policy IS NOT excluded.write_policy)
		   OR (excluded.workspace_dir != '' AND challenges.workspace_dir IS NOT excluded.workspace_dir)
	`, c.ID, c.Title, c.Description, string(epJSON), string(cidrJSON), string(c.Track), string(c.Difficulty),
		string(c.Status), c.BasePoints, c.HintCost, boolToInt(c.HintUnlocked), c.FirstStartedAt, c.ElapsedSec, c.FlagSubmitted, string(c.TaskKind), c.WritePolicy, c.WorkspaceDir, time.Now().Unix())
	return err
}

const challengeSelect = `
	SELECT id, title, description, target_endpoints_json, allowed_cidrs_json, track, difficulty, status,
	       base_points, hint_cost, hint_unlocked, first_started_at, elapsed_sec, active_elapsed_sec, budget_bonus_sec,
	       container_starts, reset_count, park_count, flag_submitted, board_version, task_kind, write_policy, workspace_dir
	FROM challenges`

const challengeSelectNoWritePolicy = `
	SELECT id, title, description, target_endpoints_json, allowed_cidrs_json, track, difficulty, status,
	       base_points, hint_cost, hint_unlocked, first_started_at, elapsed_sec, active_elapsed_sec, budget_bonus_sec,
	       container_starts, reset_count, park_count, flag_submitted, board_version, task_kind, '', workspace_dir
	FROM challenges`

const challengeSelectNoTaskCols = `
	SELECT id, title, description, target_endpoints_json, allowed_cidrs_json, track, difficulty, status,
	       base_points, hint_cost, hint_unlocked, first_started_at, elapsed_sec, active_elapsed_sec, budget_bonus_sec,
	       container_starts, reset_count, park_count, flag_submitted, board_version, '', '', ''
	FROM challenges`

const challengeSelectLegacy = `
	SELECT id, title, description, target_endpoints_json, allowed_cidrs_json, track, difficulty, status,
	       base_points, hint_cost, hint_unlocked, first_started_at, elapsed_sec, active_elapsed_sec, budget_bonus_sec,
	       0, 0, 0, flag_submitted, board_version, '', '', ''
	FROM challenges`

func (b *Board) challengeSelectSQL() string {
	if b.legacySchema {
		return challengeSelectLegacy
	}
	if b.noTaskCols {
		return challengeSelectNoTaskCols
	}
	if b.noWritePolicyCol {
		return challengeSelectNoWritePolicy
	}
	return challengeSelect
}

func scanChallenge(scan func(dest ...any) error) (Challenge, error) {
	var c Challenge
	var epJSON, cidrJSON string
	var hintUnlocked int
	err := scan(&c.ID, &c.Title, &c.Description, &epJSON, &cidrJSON, &c.Track, &c.Difficulty, &c.Status,
		&c.BasePoints, &c.HintCost, &hintUnlocked, &c.FirstStartedAt, &c.ElapsedSec, &c.ActiveElapsedSec, &c.BudgetBonusSec,
		&c.ContainerStarts, &c.ResetCount, &c.ParkCount, &c.FlagSubmitted, &c.BoardVersion, &c.TaskKind, &c.WritePolicy, &c.WorkspaceDir)
	if err != nil {
		return Challenge{}, err
	}
	_ = json.Unmarshal([]byte(epJSON), &c.TargetEndpoints)
	_ = json.Unmarshal([]byte(cidrJSON), &c.AllowedCIDRs)
	c.HintUnlocked = hintUnlocked == 1
	return c, nil
}

func (b *Board) ListChallenges(ctx context.Context) ([]Challenge, error) {
	rows, err := b.db.QueryContext(ctx, b.challengeSelectSQL()+` ORDER BY base_points DESC, id ASC`)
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
	row := b.db.QueryRowContext(ctx, b.challengeSelectSQL()+` WHERE id = ?`, id)
	c, err := scanChallenge(row.Scan)
	if err != nil {
		return nil, err
	}
	return &c, nil
}

func (b *Board) SetStatus(ctx context.Context, id string, status ChallengeStatus) error {
	res, err := b.db.ExecContext(ctx, `UPDATE challenges SET status = ?, updated_at = ? WHERE id = ?`, string(status), time.Now().Unix(), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	b.bumpVersion(ctx, id)
	return nil
}

// SetTargetEndpoints writes the addresses of a challenge's target: what a
// range answered when it started the target, and nothing when the target
// was closed. Only that column is written, and only when it changed, so a
// target that stays where it was does not bump the board version under the
// operators that read it.
func (b *Board) SetTargetEndpoints(ctx context.Context, id string, endpoints []string) error {
	if endpoints == nil {
		endpoints = []string{}
	}
	raw, err := json.Marshal(endpoints)
	if err != nil {
		return err
	}
	res, err := b.db.ExecContext(ctx, `UPDATE challenges SET target_endpoints_json = ?, updated_at = ? WHERE id = ? AND target_endpoints_json IS NOT ?`,
		string(raw), time.Now().Unix(), id, string(raw))
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil
	}
	b.bumpVersion(ctx, id)
	return nil
}

func (b *Board) SetClassification(ctx context.Context, id string, track Track, diff Difficulty) error {
	_, err := b.db.ExecContext(ctx, `UPDATE challenges SET track = ?, difficulty = ?, updated_at = ? WHERE id = ?`, string(track), string(diff), time.Now().Unix(), id)
	if err == nil {
		b.bumpVersion(ctx, id)
	}
	return err
}

func (b *Board) MarkSolved(ctx context.Context, id, flag string) error {
	_, err := b.db.ExecContext(ctx, `UPDATE challenges SET status = ?, flag_submitted = ?, updated_at = ? WHERE id = ?`, string(StatusSolved), flag, time.Now().Unix(), id)
	if err == nil {
		b.bumpVersion(ctx, id)
	}
	return err
}

func (b *Board) MarkHintUnlocked(ctx context.Context, id string) error {
	_, err := b.db.ExecContext(ctx, `UPDATE challenges SET hint_unlocked = 1, updated_at = ? WHERE id = ?`, time.Now().Unix(), id)
	if err == nil {
		b.bumpVersion(ctx, id)
	}
	return err
}

func (b *Board) AddActiveElapsed(ctx context.Context, id string, deltaSec int64) error {
	if deltaSec <= 0 {
		return nil
	}
	_, err := b.db.ExecContext(ctx, `UPDATE challenges SET active_elapsed_sec = active_elapsed_sec + ?, elapsed_sec = elapsed_sec + ?, updated_at = ? WHERE id = ?`, deltaSec, deltaSec, time.Now().Unix(), id)
	return err
}

func (b *Board) SetActiveElapsed(ctx context.Context, id string, sec int64) error {
	_, err := b.db.ExecContext(ctx, `UPDATE challenges SET active_elapsed_sec = ?, updated_at = ? WHERE id = ?`, sec, time.Now().Unix(), id)
	if err == nil {
		b.bumpVersion(ctx, id)
	}
	return err
}

func (b *Board) AddBudgetBonus(ctx context.Context, id string, bonusSec int64) error {
	_, err := b.db.ExecContext(ctx, `UPDATE challenges SET budget_bonus_sec = budget_bonus_sec + ?, status = ?, updated_at = ? WHERE id = ?`, bonusSec, string(StatusSquad), time.Now().Unix(), id)
	if err == nil {
		b.bumpVersion(ctx, id)
	}
	return err
}

func (b *Board) DecaySignalPriority(ctx context.Context, signalID string, factor float64) error {
	if factor <= 0 || factor >= 1 {
		factor = 0.4
	}
	_, err := b.db.ExecContext(ctx, `UPDATE signals SET priority_base = priority_base * ? WHERE id = ? AND resolved = 0`, factor, signalID)
	return err
}

func (b *Board) AddArtifact(ctx context.Context, a Artifact) (string, error) {
	if a.ID == "" {
		a.ID = newID("art")
	}
	ts := a.CreatedAt
	if ts.IsZero() {
		ts = time.Now()
	}
	_, err := b.db.ExecContext(ctx, `
		INSERT INTO artifacts (id, challenge_id, kind, file_path, sha256, size_bytes, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)`,
		a.ID, a.ChallengeID, a.Kind, a.FilePath, a.SHA256, a.SizeBytes, ts.Unix())
	return a.ID, err
}

func (b *Board) GetArtifact(ctx context.Context, id string) (*Artifact, error) {
	var a Artifact
	var ts int64
	err := b.db.QueryRowContext(ctx, `SELECT id, challenge_id, kind, file_path, sha256, size_bytes, created_at FROM artifacts WHERE id = ?`, id).
		Scan(&a.ID, &a.ChallengeID, &a.Kind, &a.FilePath, &a.SHA256, &a.SizeBytes, &ts)
	if err != nil {
		return nil, err
	}
	a.CreatedAt = time.Unix(ts, 0)
	return &a, nil
}

// ListArtifacts returns a challenge's artifacts, newest first.
func (b *Board) ListArtifacts(ctx context.Context, challengeID string, limit int) ([]Artifact, error) {
	if limit <= 0 {
		limit = 40
	}
	rows, err := b.db.QueryContext(ctx, `SELECT id, challenge_id, kind, file_path, sha256, size_bytes, created_at
		FROM artifacts WHERE challenge_id = ? ORDER BY created_at DESC, rowid DESC LIMIT ?`, challengeID, limit)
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

func (b *Board) AddFact(ctx context.Context, f Fact) (string, error) {
	isEngineFact := f.Kind == "origin" || (f.Kind == "hint" && (f.CreatorOperator == "commander" || f.CreatorOperator == "operator"))
	if !isEngineFact && strings.TrimSpace(f.EvidenceArtifactID) == "" {
		return "", errors.New("provenance violation: non-origin Fact requires non-empty EvidenceArtifactID")
	}
	if f.ID == "" {
		f.ID = newID("fact")
	}
	ts := f.CreatedAt
	if ts.IsZero() {
		ts = time.Now()
	}
	_, err := b.db.ExecContext(ctx, `
		INSERT INTO facts (id, challenge_id, kind, title, summary, evidence_artifact_id, creator_operator, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		f.ID, f.ChallengeID, f.Kind, f.Title, f.Summary, f.EvidenceArtifactID, f.CreatorOperator, ts.Unix())
	if err == nil {
		b.bumpVersion(ctx, f.ChallengeID)
	}
	return f.ID, err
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
	ts := s.CreatedAt
	if ts.IsZero() {
		ts = time.Now()
	}
	_, err := b.db.ExecContext(ctx, `
		INSERT INTO signals (id, challenge_id, kind, title, payload_json, evidence_artifact_id, priority_base, half_life_sec, resolved, creator_operator, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		s.ID, s.ChallengeID, string(s.Kind), s.Title, s.PayloadJSON, s.EvidenceArtifactID,
		s.PriorityBase, s.HalfLifeSec, boolToInt(s.Resolved), s.CreatorOperator, ts.Unix())
	if err == nil {
		b.bumpVersion(ctx, s.ChallengeID)
	}
	return s.ID, err
}

func (b *Board) ResolveSignal(ctx context.Context, signalID, challengeID string) error {
	_, err := b.db.ExecContext(ctx, `UPDATE signals SET resolved = 1 WHERE id = ?`, signalID)
	if err == nil {
		b.bumpVersion(ctx, challengeID)
	}
	return err
}

func (b *Board) ActiveSignals(ctx context.Context, challengeID string, now time.Time, minWeight float64) ([]RankedSignal, error) {
	rows, err := b.db.QueryContext(ctx, `
		SELECT id, challenge_id, kind, title, payload_json, evidence_artifact_id, priority_base, half_life_sec, resolved, creator_operator, created_at
		FROM signals WHERE challenge_id = ? AND resolved = 0`, challengeID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []RankedSignal
	for rows.Next() {
		var s Signal
		var res int
		var ts int64
		if err := rows.Scan(&s.ID, &s.ChallengeID, &s.Kind, &s.Title, &s.PayloadJSON, &s.EvidenceArtifactID,
			&s.PriorityBase, &s.HalfLifeSec, &res, &s.CreatorOperator, &ts); err != nil {
			return nil, err
		}
		s.Resolved = res == 1
		s.CreatedAt = time.Unix(ts, 0)
		elapsed := now.Sub(s.CreatedAt).Seconds()
		if elapsed < 0 {
			elapsed = 0
		}
		eff := s.PriorityBase * math.Pow(2.0, -elapsed/s.HalfLifeSec)
		if eff >= minWeight {
			out = append(out, RankedSignal{Signal: s, EffectiveWeight: eff})
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].EffectiveWeight != out[j].EffectiveWeight {
			return out[i].EffectiveWeight > out[j].EffectiveWeight
		}
		return out[i].CreatedAt.After(out[j].CreatedAt)
	})
	return out, nil
}

func (b *Board) ClaimSignalLease(ctx context.Context, signalID, operatorID, angle string, ttl time.Duration, now time.Time) (bool, error) {
	if angle == "" {
		angle = "primary"
	}
	nowUnix := now.Unix()
	expUnix := now.Add(ttl).Unix()
	tx, err := b.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()

	_, _ = tx.ExecContext(ctx, `DELETE FROM signal_leases WHERE signal_id = ? AND angle = ? AND expires_at <= ?`, signalID, angle, nowUnix)
	res, err := tx.ExecContext(ctx, `
		INSERT OR IGNORE INTO signal_leases (signal_id, angle, owner_operator, expires_at)
		VALUES (?, ?, ?, ?)`, signalID, angle, operatorID, expUnix)
	if err != nil {
		return false, err
	}
	aff, _ := res.RowsAffected()
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return aff == 1, nil
}

func (b *Board) ReleaseLease(ctx context.Context, signalID, angle string) error {
	if angle == "" {
		angle = "primary"
	}
	_, err := b.db.ExecContext(ctx, `DELETE FROM signal_leases WHERE signal_id = ? AND angle = ?`, signalID, angle)
	return err
}

func (b *Board) RecordDeadEnd(ctx context.Context, d DeadEnd) (string, error) {
	if d.ID == "" {
		d.ID = newID("dead")
	}
	ts := d.CreatedAt
	if ts.IsZero() {
		ts = time.Now()
	}
	_, err := b.db.ExecContext(ctx, `
		INSERT INTO dead_ends (id, challenge_id, fingerprint, reason, creator_operator, created_at)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(challenge_id, fingerprint) DO UPDATE SET
			reason=excluded.reason,
			created_at=excluded.created_at,
			creator_operator=CASE
				WHEN dead_ends.creator_operator = '' THEN excluded.creator_operator
				WHEN excluded.creator_operator = '' THEN dead_ends.creator_operator
				WHEN instr(',' || dead_ends.creator_operator || ',', ',' || excluded.creator_operator || ',') > 0 THEN dead_ends.creator_operator
				ELSE dead_ends.creator_operator || ',' || excluded.creator_operator
			END`,
		d.ID, d.ChallengeID, strings.ToLower(strings.TrimSpace(d.Fingerprint)), d.Reason, d.CreatorOperator, ts.Unix())
	if err != nil {
		return d.ID, err
	}
	// A dead end recorded again under the same name is the row that was
	// already there. Its id is the one answered: the id made for the row
	// that was never written belongs to nothing, and a link that named it
	// pointed at nothing.
	var id string
	if err := b.db.QueryRowContext(ctx, `SELECT id FROM dead_ends WHERE challenge_id = ? AND fingerprint = ?`,
		d.ChallengeID, strings.ToLower(strings.TrimSpace(d.Fingerprint))).Scan(&id); err == nil && id != "" {
		d.ID = id
	}
	b.bumpVersion(ctx, d.ChallengeID)
	return d.ID, nil
}

func (b *Board) ListDeadEnds(ctx context.Context, challengeID string) ([]DeadEnd, error) {
	rows, err := b.db.QueryContext(ctx, `
		SELECT id, challenge_id, fingerprint, reason, creator_operator, created_at
		FROM dead_ends WHERE challenge_id = ? ORDER BY created_at DESC, rowid DESC LIMIT 64`, challengeID)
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

const (
	maxCompactFacts    = 15
	maxCompactDeadEnds = 14
	maxCompactLinks    = 8
	maxCompactRunes    = 11500
)

func (b *Board) RenderCompactBoard(ctx context.Context, challengeID string, now time.Time) (string, error) {
	ch, err := b.GetChallenge(ctx, challengeID)
	if err != nil {
		return "", err
	}
	minute := now.Unix() / 60
	b.cacheMu.RLock()
	cv, ok := b.cache[challengeID]
	b.cacheMu.RUnlock()
	if ok && cv.version == ch.BoardVersion && cv.minute == minute {
		return cv.text, nil
	}
	rendered, err := b.RenderCompactBoardUntrimmed(ctx, challengeID, now)
	if err != nil {
		return "", err
	}
	if r := []rune(rendered); len(r) > maxCompactRunes {
		head := maxCompactRunes * 2 / 3
		tail := maxCompactRunes - head
		rendered = string(r[:head]) + "\n... [middle of board snapshot trimmed to stay within prompt budget; call board_read(section=...) for a specific section] ...\n" + string(r[len(r)-tail:])
	}
	b.cacheMu.Lock()
	b.cache[challengeID] = cachedView{version: ch.BoardVersion, minute: minute, text: rendered}
	b.cacheMu.Unlock()
	return rendered, nil
}

// RenderCompactBoardUntrimmed renders the full compact board without slicing
// the middle at maxCompactRunes, so section-scoped board_read queries never
// lose ### FACTS or ### HOT SIGNALS when a challenge has a long description.
func (b *Board) RenderCompactBoardUntrimmed(ctx context.Context, challengeID string, now time.Time) (string, error) {
	ch, err := b.GetChallenge(ctx, challengeID)
	if err != nil {
		return "", err
	}

	var sb strings.Builder
	fmt.Fprintf(&sb, "## CHALLENGE %s (%s | track=%s | diff=%s | active=%ds)\nTargets: %s\nDescription:\n%s\n\n",
		ch.ID, ch.Title, ch.Track, ch.Difficulty, ch.ActiveElapsedSec, strings.Join(ch.TargetEndpoints, ", "), ClipDescriptionRunes(ch.Description, 4000))

	if sd, err := b.GetStateDigest(ctx, challengeID); err == nil && sd.Digest != "" {
		fmt.Fprintf(&sb, "### LIVING STATE DIGEST (synthesized at %d facts — authoritative summary; do not redo verified work)\n%s\n\n",
			sd.FactCount, clipRunes(sd.Digest, 2600))
	}

	mems, err := b.SearchCampaignMemory(ctx, ch.Title, 3)
	if err != nil {
		return "", err
	}
	if len(mems) > 0 {
		sb.WriteString("### SIBLING PLAYBOOKS\n")
		for _, m := range mems {
			fmt.Fprintf(&sb, "- [%s] %s :: %s\n", m.FamilyTag, m.Fingerprint, clipRunes(m.WinningChain, 400))
		}
		sb.WriteString("\n")
	}

	// The facts are listed with how each stands with the squad: whether another
	// operator checked it and what the check found. A refuted conclusion is no basis
	// for the next step, and the operators read that here.
	facts, err := b.factsOfView(ctx, challengeID)
	if err != nil {
		return "", err
	}
	states, err := b.ChecksOf(ctx, challengeID, factIDsOf(facts))
	if err != nil {
		return "", err
	}
	// Pin captured multi-flag entries at the top so operators never waste turns or
	// re-submit an already-captured flag after a container restart rotates its UUID.
	var captured []Fact
	for _, f := range facts {
		if f.Kind == "loot" && strings.HasPrefix(f.Title, "flag captured") {
			captured = append(captured, f)
		}
	}
	if len(captured) > 0 {
		sb.WriteString("### CAPTURED FLAGS (ALREADY SCORED — DO NOT RE-SUBMIT THESE SOURCES)\n")
		for i, f := range captured {
			fmt.Fprintf(&sb, "- #%d [%s] %s (art=%s)\n", i+1, f.ID, clipRunes(f.Summary, 240), f.EvidenceArtifactID)
		}
		sb.WriteString("\n")
	}

	var proven []Fact
	for _, f := range facts {
		if states[f.ID] == CheckRefutedState {
			continue
		}
		if f.Kind == "loot" && strings.HasPrefix(f.Title, "flag captured") {
			continue
		}
		if isBreakthroughFact(f) {
			proven = append(proven, f)
		}
	}
	if len(proven) > 0 {
		if len(proven) > 4 {
			proven = proven[len(proven)-4:]
		}
		sb.WriteString("### PROVEN PRIMITIVES (REPLAY FIRST AFTER ANY TARGET RESET)\n")
		for _, f := range proven {
			fmt.Fprintf(&sb, "- [%s][%s] %s — %s (art=%s)\n", f.ID, f.Kind, clipRunes(f.Title, 110), clipRunes(f.Summary, 160), f.EvidenceArtifactID)
		}
		sb.WriteString("\n")
	}

	selectedFacts, omittedFacts := selectCompactFacts(facts, states, maxCompactFacts)
	sb.WriteString("### FACTS (Title / Summary / EvidenceID / how it stands: unchecked means no other operator checked it)\n")
	if omittedFacts > 0 {
		fmt.Fprintf(&sb, "- ... (%d older facts omitted to keep prompt bounded; use board_read(section=\"facts\") or workspace files for details)\n", omittedFacts)
	}
	for _, f := range selectedFacts {
		mark := "unchecked"
		switch states[f.ID] {
		case CheckHoldsState:
			mark = "confirmed"
		case CheckRefutedState:
			mark = "refuted (do not build on it)"
		case CheckUnknownState:
			mark = "checked, finding unclear"
		}
		fmt.Fprintf(&sb, "- [%s][%s] %s — %s (art=%s) [%s]\n", f.ID, f.Kind, clipRunes(f.Title, 110), clipRunes(f.Summary, 180), f.EvidenceArtifactID, mark)
	}
	if len(facts) == 0 {
		sb.WriteString("(none)\n")
	}

	sb.WriteString("\n### HOT SIGNALS (Priority Ranked)\n")
	sigs, err := b.ActiveSignals(ctx, challengeID, now, 0.05)
	if err != nil {
		return "", err
	}
	// The leads that grew out of a conclusion another operator refuted are marked:
	// they are no direction for a operator.
	leadIDs := make([]string, len(sigs))
	for i, s := range sigs {
		leadIDs[i] = s.ID
	}
	undermined, err := b.LeadsRestingOnRefuted(ctx, challengeID, leadIDs)
	if err != nil {
		return "", err
	}
	for i, s := range sigs {
		if i >= 10 {
			break
		}
		payloadCap := 220
		if i < 2 {
			payloadCap = 750
		}
		if s.Kind == SigBounty {
			// A bounty says what role could prove it, in words a operator reads
			// at once; the payload stays for whoever wants it.
			fmt.Fprintf(&sb, "- [%s][w=%.2f][bounty] %s takes a %s operator payload=%s\n", s.ID, s.EffectiveWeight, clipRunes(s.Title, 110), bountyRoleName(s.PayloadJSON), clipRunes(s.PayloadJSON, payloadCap))
		} else {
			fmt.Fprintf(&sb, "- [%s][w=%.2f][%s] %s payload=%s\n", s.ID, s.EffectiveWeight, s.Kind, clipRunes(s.Title, 110), clipRunes(s.PayloadJSON, payloadCap))
		}
		if undermined[s.ID] {
			sb.WriteString("  [rests on a refuted conclusion: no basis for work]\n")
		}
		sb.WriteString(b.triesLine(ctx, s.ID))
		sb.WriteString(b.votesLine(ctx, challengeID, signalRef(s.ID)))
	}

	sb.WriteString("\n### DEAD_ENDS (DO NOT REPEAT THESE EXACT TRIED PATHS; single-operator entries are unverified outside their exact input)\n")
	deads, err := b.ListDeadEnds(ctx, challengeID)
	if err != nil {
		return "", err
	}
	// Count distinct operators confirming the same fingerprint (P2-3 anti-lock-in).
	fpOperators := map[string]map[string]struct{}{}
	for _, d := range deads {
		key := strings.ToLower(strings.TrimSpace(d.Fingerprint))
		if fpOperators[key] == nil {
			fpOperators[key] = map[string]struct{}{}
		}
		for _, part := range strings.Split(d.CreatorOperator, ",") {
			if p := strings.TrimSpace(part); p != "" {
				fpOperators[key][p] = struct{}{}
			}
		}
	}
	// ListDeadEnds returns newest first (ORDER BY created_at DESC). Keep the
	// most recent maxCompactDeadEnds entries and drop the oldest tail.
	shownDeads := deads
	if len(deads) > maxCompactDeadEnds {
		fmt.Fprintf(&sb, "- ... (%d older dead ends omitted to keep prompt bounded)\n", len(deads)-maxCompactDeadEnds)
		shownDeads = deads[:maxCompactDeadEnds]
	}
	for _, d := range shownDeads {
		tag := "unverified — scoped to exact tried input"
		if len(fpOperators[strings.ToLower(strings.TrimSpace(d.Fingerprint))]) >= 2 {
			tag = "confirmed dead"
		}
		fmt.Fprintf(&sb, "- [%s] %s :: %s [%s]\n", d.ID, clipRunes(d.Fingerprint, 100), clipRunes(d.Reason, 140), tag)
	}

	// Which record grew out of which. Only links the board holds are listed:
	// a operator said "based_on" in its report, or a message in the room rests on a
	// record. The engine infers none.
	sb.WriteString("\n### HOW THE RECORDS ARE LINKED (what grew out of what; build on these, do not redo them)\n")
	links, err := b.ListLinks(ctx, challengeID)
	if err != nil {
		return "", err
	}
	startLink := 0
	if len(links) > maxCompactLinks {
		startLink = len(links) - maxCompactLinks
		fmt.Fprintf(&sb, "- ... (%d older links omitted to keep prompt bounded; inspect recent entries or board_read)\n", startLink)
	}
	// A chat message is not on the lists above, so one that is named has to say
	// what it is.
	names := map[string]string{}
	for _, l := range links[startLink:] {
		for _, end := range [][2]string{{l.SrcKind, l.SrcID}, {l.DstKind, l.DstID}} {
			if end[0] == RecChat && names[end[1]] == "" {
				names[end[1]] = clipRunes(b.recordText(ctx, RecChat, end[1], challengeID), 80)
			}
		}
	}
	for _, l := range links[startLink:] {
		src, dst := recordName(l.SrcKind, l.SrcID, names), recordName(l.DstKind, l.DstID, names)
		fmt.Fprintf(&sb, "- %s --(%s)--> %s\n", src, l.Kind, dst)
	}
	if len(links) == 0 {
		sb.WriteString("(none recorded yet)\n")
	}

	// What was said in this challenge's room. Exclude STARTING:/system noise and
	// render only top-level messages chronologically with nested replies so
	// replies are never duplicated and cannot crowd out the 12-item tail.
	sb.WriteString("\n### DISCUSSION ROOM (this challenge; chat_read has the whole room, chat_send posts/replies using [ref])\n")
	room, err := b.MessagesOf(ctx, challengeID, 0)
	if err != nil {
		return "", err
	}
	repliesByParent := make(map[string][]ChatMessage)
	var roots []ChatMessage
	for _, m := range room {
		if m.Kind == MsgSystem || strings.HasPrefix(m.Body, "STARTING:") {
			continue
		}
		if m.ReplyTo != "" {
			repliesByParent[m.ReplyTo] = append(repliesByParent[m.ReplyTo], m)
			continue
		}
		roots = append(roots, m)
	}
	if len(roots) > 6 {
		roots = roots[len(roots)-6:]
	}
	for _, m := range roots {
		author := m.AuthorOperator
		if m.AuthorRole != "" {
			author = m.AuthorRole + " " + m.AuthorOperator
		}
		bodyCap := 240
		if strings.HasPrefix(m.Body, "I am stopping here, stuck:") || strings.Contains(m.Body, "What I advise as the next step:") {
			bodyCap = 1400
		}
		fmt.Fprintf(&sb, "- [%s][%s] %s: %s\n", m.Ref(), m.Kind, author, clipRunes(m.Body, bodyCap))
		for _, r := range repliesByParent[m.ID] {
			rAuthor := r.AuthorOperator
			if r.AuthorRole != "" && r.AuthorRole != r.AuthorOperator {
				rAuthor = r.AuthorRole + " " + r.AuthorOperator
			} else if r.AuthorRole != "" {
				rAuthor = r.AuthorRole
			}
			fmt.Fprintf(&sb, "  -> [%s][%s] %s: %s\n", r.Ref(), r.Kind, rAuthor, clipRunes(r.Body, 200))
		}
	}
	if len(roots) == 0 {
		sb.WriteString("(nothing said yet)\n")
	}

	// What the operators are working on now, by lead: a operator that chooses a lead
	// sees who is on it already and how.
	working := b.workingOn(ctx, challengeID)
	if working != "" {
		sb.WriteString("\n### OPERATORS WORKING NOW (who is on which lead)\n")
		sb.WriteString(working)
	}
	b.appendNonCTFBoardSections(ctx, &sb, ch)

	return sb.String(), nil
}

func (b *Board) SaveCampaignMemory(ctx context.Context, m CampaignMemory) error {
	if m.ID == "" {
		m.ID = newID("mem")
	}
	if m.SuccessCount <= 0 {
		m.SuccessCount = 1
	}
	_, err := b.db.ExecContext(ctx, `
		INSERT INTO campaign_memory (id, track, family_tag, fingerprint, winning_chain, pitfalls, success_count, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			winning_chain=excluded.winning_chain, pitfalls=excluded.pitfalls,
			success_count=campaign_memory.success_count+1, updated_at=excluded.updated_at`,
		m.ID, string(m.Track), m.FamilyTag, m.Fingerprint, m.WinningChain, m.Pitfalls, m.SuccessCount, time.Now().Unix())
	return err
}

func (b *Board) SearchCampaignMemory(ctx context.Context, query string, limit int) ([]CampaignMemory, error) {
	if limit <= 0 {
		limit = 5
	}
	cleaned := sanitizeFTSQuery(query)
	if cleaned == "" {
		return nil, nil
	}
	rows, err := b.db.QueryContext(ctx, `
		SELECT m.id, m.track, m.family_tag, m.fingerprint, m.winning_chain, m.pitfalls, m.success_count, m.updated_at
		FROM campaign_memory_fts f
		JOIN campaign_memory m ON m.rowid = f.rowid
		WHERE campaign_memory_fts MATCH ?
		ORDER BY m.success_count DESC, bm25(campaign_memory_fts) ASC
		LIMIT ?`, cleaned, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CampaignMemory
	for rows.Next() {
		var m CampaignMemory
		var ts int64
		if err := rows.Scan(&m.ID, &m.Track, &m.FamilyTag, &m.Fingerprint, &m.WinningChain, &m.Pitfalls, &m.SuccessCount, &ts); err != nil {
			return nil, err
		}
		m.UpdatedAt = time.Unix(ts, 0)
		out = append(out, m)
	}
	return out, rows.Err()
}

func (b *Board) RecordTokenUsage(ctx context.Context, e TokenUsageEntry) error {
	_, err := b.db.ExecContext(ctx, `
		INSERT INTO token_ledger (challenge_id, operator_id, model_id, tier, prompt_tokens, completion_tokens, cost_usd, created_at, run_id)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		e.ChallengeID, e.OperatorID, e.ModelID, e.Tier, e.PromptTokens, e.CompletionTokens, e.CostUSD, time.Now().Unix(), b.CurrentRunID())
	return err
}

func (b *Board) ChallengeTokenTotals(ctx context.Context, challengeID string) (tokens int64, costUSD float64, err error) {
	err = b.db.QueryRowContext(ctx, `
		SELECT COALESCE(SUM(prompt_tokens + completion_tokens), 0), COALESCE(SUM(cost_usd), 0.0)
		FROM token_ledger WHERE challenge_id = ?`, challengeID).Scan(&tokens, &costUSD)
	return
}

func (b *Board) TierTokenShare(ctx context.Context, tier string) (ratio float64, err error) {
	var tierSum, allSum int64
	if err = b.db.QueryRowContext(ctx, `SELECT COALESCE(SUM(prompt_tokens + completion_tokens), 0) FROM token_ledger WHERE tier = ?`, tier).Scan(&tierSum); err != nil {
		return 0, err
	}
	if err = b.db.QueryRowContext(ctx, `SELECT COALESCE(SUM(prompt_tokens + completion_tokens), 0) FROM token_ledger`).Scan(&allSum); err != nil {
		return 0, err
	}
	if allSum == 0 {
		return 0, nil
	}
	return float64(tierSum) / float64(allSum), nil
}

// ChallengeTierTokenShare returns the fraction of a single challenge's tokens
// spent on the given tier. Used by the commander to guarantee a per-challenge floor
// on the reason tier so one heavy challenge cannot starve another.
func (b *Board) ChallengeTierTokenShare(ctx context.Context, challengeID, tier string) (float64, error) {
	var tierSum, allSum int64
	if err := b.db.QueryRowContext(ctx, `SELECT COALESCE(SUM(prompt_tokens + completion_tokens), 0) FROM token_ledger WHERE challenge_id = ? AND tier = ?`, challengeID, tier).Scan(&tierSum); err != nil {
		return 0, err
	}
	if err := b.db.QueryRowContext(ctx, `SELECT COALESCE(SUM(prompt_tokens + completion_tokens), 0) FROM token_ledger WHERE challenge_id = ?`, challengeID).Scan(&allSum); err != nil {
		return 0, err
	}
	if allSum == 0 {
		return 0, nil
	}
	return float64(tierSum) / float64(allSum), nil
}

// sanitizeFTSQuery turns a title into an AND of its words. Every word has to be
// present, so a memory only counts as a sibling when the whole title family matches.
// Terms shorter than 3 runes are dropped: the trigram tokenizer cannot match them.
func sanitizeFTSQuery(raw string) string {
	fields := strings.Fields(raw)
	var terms []string
	for _, f := range fields {
		clean := strings.Map(func(r rune) rune {
			if r == '_' || r == '-' || r == '.' || unicode.IsLetter(r) || unicode.IsDigit(r) {
				return r
			}
			return -1
		}, f)
		if len([]rune(clean)) >= 3 && len([]rune(clean)) <= 40 {
			terms = append(terms, `"`+clean+`"`)
		}
	}
	return strings.Join(terms, " AND ")
}

// TierTokens is what one tier, or everyone together, has spent.
// TierTokens sums the token ledger. CostUSD is named after the ledger column
// and holds whatever currency the configured prices are in.
type TierTokens struct {
	Tokens  int64   `json:"tokens"`
	CostUSD float64 `json:"cost"`
	Calls   int64   `json:"calls"`
}

// LedgerFloor is where a run starts inside the append-only tables of the
// blackboard. Those tables carry over between days and their timestamps have
// one second of resolution, so a run is measured by row id and not by clock.
type LedgerFloor struct {
	Token      int64
	GuardEvent int64
}

func (b *Board) LedgerFloor(ctx context.Context) (LedgerFloor, error) {
	var f LedgerFloor
	if err := b.db.QueryRowContext(ctx, `SELECT COALESCE(MAX(id), 0) FROM token_ledger`).Scan(&f.Token); err != nil {
		return f, err
	}
	err := b.db.QueryRowContext(ctx, `SELECT COALESCE(MAX(id), 0) FROM guard_events`).Scan(&f.GuardEvent)
	return f, err
}

// TokenTotalsAfter sums the token ledger past a row id, in total and per tier.
func (b *Board) TokenTotalsAfter(ctx context.Context, afterID int64) (TierTokens, map[string]TierTokens, error) {
	rows, err := b.db.QueryContext(ctx, `SELECT tier, COALESCE(SUM(prompt_tokens + completion_tokens), 0), COALESCE(SUM(cost_usd), 0.0), COUNT(*)
		FROM token_ledger WHERE id > ? GROUP BY tier`, afterID)
	if err != nil {
		return TierTokens{}, nil, err
	}
	defer rows.Close()
	total := TierTokens{}
	byTier := map[string]TierTokens{}
	for rows.Next() {
		var tier string
		var t TierTokens
		if err := rows.Scan(&tier, &t.Tokens, &t.CostUSD, &t.Calls); err != nil {
			return TierTokens{}, nil, err
		}
		byTier[tier] = t
		total.Tokens += t.Tokens
		total.CostUSD += t.CostUSD
		total.Calls += t.Calls
	}
	return total, byTier, rows.Err()
}

// ChallengeTokensAfter is TokenTotalsAfter for the operators of one challenge.
func (b *Board) ChallengeTokensAfter(ctx context.Context, challengeID string, afterID int64) (TierTokens, error) {
	var t TierTokens
	err := b.db.QueryRowContext(ctx, `SELECT COALESCE(SUM(prompt_tokens + completion_tokens), 0), COALESCE(SUM(cost_usd), 0.0), COUNT(*)
		FROM token_ledger WHERE challenge_id = ? AND id > ?`, challengeID, afterID).Scan(&t.Tokens, &t.CostUSD, &t.Calls)
	return t, err
}

// Counts is the size of the blackboard, for a run report.
func (b *Board) Counts(ctx context.Context) (map[string]int64, error) {
	out := map[string]int64{}
	for _, table := range []string{"challenges", "artifacts", "facts", "signals", "dead_ends", "campaign_memory", "flag_ledger", "token_ledger", "guard_events"} {
		var n int64
		if err := b.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM `+table).Scan(&n); err != nil {
			return nil, err
		}
		out[table] = n
	}
	return out, nil
}

func (b *Board) CountDeadEnds(ctx context.Context, challengeID string) (int64, error) {
	var n int64
	err := b.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM dead_ends WHERE challenge_id = ?`, challengeID).Scan(&n)
	return n, err
}

func (b *Board) CountFacts(ctx context.Context, challengeID string) (int64, error) {
	var n int64
	err := b.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM facts WHERE challenge_id = ?`, challengeID).Scan(&n)
	return n, err
}

// MaxOperatorRunSeq returns the highest numeric suffix seen in operator_runs.id (or the
// total row count, whichever is larger) so a restarted SquadRunner never
// collides with persisted operator_runs primary keys.
func (b *Board) MaxOperatorRunSeq(ctx context.Context) int64 {
	if b == nil || b.db == nil {
		return 0
	}
	var maxSeq int64
	_ = b.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM operator_runs`).Scan(&maxSeq)
	rows, err := b.db.QueryContext(ctx, `SELECT id FROM operator_runs`)
	if err != nil {
		return maxSeq
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			continue
		}
		if idx := strings.LastIndexByte(id, '_'); idx >= 0 && idx+1 < len(id) {
			var n int64
			ok := true
			for _, ch := range id[idx+1:] {
				if ch < '0' || ch > '9' {
					ok = false
					break
				}
				n = n*10 + int64(ch-'0')
			}
			if ok && n > maxSeq {
				maxSeq = n
			}
		}
	}
	return maxSeq
}

// OperatorCountsByChallenge returns per-challenge counts of active (ended_at = 0)
// and completed (ended_at > 0) operator runs so the console UI can display
// live active worker counts on each challenge card and detail header.
func (b *Board) OperatorCountsByChallenge(ctx context.Context) (active, done map[string]int, err error) {
	active, done = map[string]int{}, map[string]int{}
	if b == nil || b.db == nil {
		return active, done, nil
	}
	rows, err := b.db.QueryContext(ctx, `SELECT challenge_id,
		COALESCE(SUM(CASE WHEN ended_at = 0 THEN 1 ELSE 0 END), 0),
		COALESCE(SUM(CASE WHEN ended_at > 0 THEN 1 ELSE 0 END), 0)
		FROM operator_runs GROUP BY challenge_id`)
	if err != nil {
		return active, done, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var a, d int
		if err := rows.Scan(&id, &a, &d); err != nil {
			return active, done, err
		}
		active[id], done[id] = a, d
	}
	return active, done, rows.Err()
}

// ListRecentFacts returns all loot facts plus the newest `limit` facts for a
// challenge, deduplicated and ordered chronologically (oldest first) so the
// planner, compact board, and UI never go blind after a challenge passes 40–80
// facts.
func (b *Board) ListRecentFacts(ctx context.Context, challengeID string, limit int) ([]Fact, error) {
	if limit <= 0 {
		limit = 50
	}
	query := `
		SELECT id, kind, title, summary, evidence_artifact_id, creator_operator, created_at, rowid
		FROM (
			SELECT id, kind, title, summary, evidence_artifact_id, creator_operator, created_at, rowid
			FROM facts
			WHERE challenge_id = ? AND kind = 'loot'
			UNION
			SELECT id, kind, title, summary, evidence_artifact_id, creator_operator, created_at, rowid
			FROM (
				SELECT id, kind, title, summary, evidence_artifact_id, creator_operator, created_at, rowid
				FROM facts
				WHERE challenge_id = ?
				ORDER BY created_at DESC, rowid DESC
				LIMIT ?
			)
		)
		ORDER BY created_at ASC, rowid ASC`
	rows, err := b.db.QueryContext(ctx, query, challengeID, challengeID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Fact
	for rows.Next() {
		var f Fact
		var ts, rid int64
		if err := rows.Scan(&f.ID, &f.Kind, &f.Title, &f.Summary, &f.EvidenceArtifactID, &f.CreatorOperator, &ts, &rid); err != nil {
			return nil, err
		}
		f.ChallengeID = challengeID
		f.CreatedAt = time.Unix(ts, 0)
		out = append(out, f)
	}
	return out, rows.Err()
}

func (b *Board) ListFacts(ctx context.Context, challengeID string, limit int) ([]Fact, error) {
	if limit <= 0 {
		limit = 40
	}
	rows, err := b.db.QueryContext(ctx, `SELECT id, kind, title, summary, evidence_artifact_id, creator_operator, created_at
		FROM facts WHERE challenge_id = ? ORDER BY created_at ASC, rowid ASC LIMIT ?`, challengeID, limit)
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

func (b *Board) OperatorTokenTotal(ctx context.Context, operatorID string) (int64, error) {
	var n int64
	err := b.db.QueryRowContext(ctx, `SELECT COALESCE(SUM(prompt_tokens + completion_tokens), 0) FROM token_ledger WHERE operator_id = ?`, operatorID).Scan(&n)
	return n, err
}

// Carried is what the requests of one operator were made of.
type Carried struct {
	// Requests is how many times the operator asked its model.
	Requests int64 `json:"requests"`
	// Input is what the requests carried in all, tokens of history and prompt.
	Input int64 `json:"input"`
	// Largest is what the biggest of the requests carried.
	Largest int64 `json:"largest"`
}

// OperatorCarried counts the requests of one operator, what they carried in all and in
// the largest of them. Almost all of what a operator asks for is the history its
// requests carry back, so this is where its tokens go.
func (b *Board) OperatorCarried(ctx context.Context, operatorID string) (Carried, error) {
	var c Carried
	err := b.db.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(SUM(prompt_tokens), 0), COALESCE(MAX(prompt_tokens), 0) FROM token_ledger WHERE operator_id = ?`, operatorID).Scan(&c.Requests, &c.Input, &c.Largest)
	return c, err
}

// RecordGuardEvent stores one refusal by the command or network fence so a run
// can answer "did anything try to leave the scope" after the fact.
func (b *Board) RecordGuardEvent(ctx context.Context, kind, challengeID, detail string) error {
	_, err := b.db.ExecContext(ctx, `INSERT INTO guard_events (created_at, kind, challenge_id, detail, run_id) VALUES (?, ?, ?, ?, ?)`,
		time.Now().Unix(), kind, challengeID, clipRunes(detail, 400), b.CurrentRunID())
	return err
}

// GuardEventCounts counts refusals past a row id. Pass the LedgerFloor of the
// run to get this run's refusals rather than all time.
func (b *Board) GuardEventCounts(ctx context.Context, afterID int64) (map[string]int64, error) {
	rows, err := b.db.QueryContext(ctx, `SELECT kind, COUNT(*) FROM guard_events WHERE id > ? GROUP BY kind`, afterID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int64{}
	for rows.Next() {
		var kind string
		var n int64
		if err := rows.Scan(&kind, &n); err != nil {
			return nil, err
		}
		out[kind] = n
	}
	return out, rows.Err()
}

func (b *Board) CountFlagLedger(ctx context.Context, status string) (int64, error) {
	var n int64
	err := b.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM flag_ledger WHERE status = ?`, status).Scan(&n)
	return n, err
}

// AcceptedFlagCount is how many distinct (non-duplicate) flags of a challenge
// the platform took. Rows whose last_response is "duplicate" are excluded so a
// rotated dynamic flag from an already-captured slot after a container restart
// cannot inflate a multi-flag challenge's count and falsely mark it solved.
func (b *Board) AcceptedFlagCount(ctx context.Context, challengeID string) (int, error) {
	var n int
	err := b.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM flag_ledger WHERE challenge_id = ? AND status = 'accepted' AND LOWER(TRIM(COALESCE(last_response, ''))) <> 'duplicate'`, challengeID).Scan(&n)
	return n, err
}

// HasDuplicateFlag reports whether the platform returned "duplicate" for at
// least one flag of this challenge (used for single-flag restart fallback).
func (b *Board) HasDuplicateFlag(ctx context.Context, challengeID string) (bool, error) {
	var n int
	err := b.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM flag_ledger WHERE challenge_id = ? AND status = 'accepted' AND LOWER(TRIM(COALESCE(last_response, ''))) = 'duplicate'`, challengeID).Scan(&n)
	return n > 0, err
}

// selectCompactFacts keeps up to limit facts, prioritizing loot, confirmed,
// refuted, and the newest entries while preserving original order.
func isNegativeFindingTitle(title string) bool {
	t := strings.ToLower(strings.TrimSpace(title))
	if t == "" {
		return true
	}
	for _, p := range []string{"refuted", "rejected_flag", "no ", "blocked", "failed"} {
		if strings.HasPrefix(t, p) {
			return true
		}
	}
	for _, kw := range []string{"dead handler", "no rce", "no vuln", "not vulnerable", "does not execute", "unreachable"} {
		if strings.Contains(t, kw) {
			return true
		}
	}
	return false
}

func isBreakthroughFact(f Fact) bool {
	switch strings.ToLower(strings.TrimSpace(f.Kind)) {
	case "verification", "origin", "hint", "note", "service":
		return false
	}
	if isNegativeFindingTitle(f.Title) {
		return false
	}
	t := strings.ToLower(f.Title)
	for _, kw := range []string{
		"uid=0", "root shell", " rce", "rce ", "rce:", "code execution", "command execution",
		"arbitrary file read", "arbitrary file write", "admin session", "admin token",
		"auth bypass", "authentication bypass", "sql injection", "confirmed ",
		"source archive", "backup dump",
	} {
		if strings.Contains(t, kw) {
			return true
		}
	}
	return false
}

// IsSubstantiveFact reports whether f represents a verified L2 milestone output
// (credentials, footholds, pivots, loot, confirmed vulnerabilities, or proven
// primitives) rather than routine L0/L1 recon notes, service banners, or hints.
func IsSubstantiveFact(f Fact) bool {
	kind := strings.ToLower(strings.TrimSpace(f.Kind))
	switch kind {
	case "", "origin", "hint", "note", "service", "verification", "endpoint":
		return false
	case "cred", "credential", "foothold", "pivot", "loot", "flag", "goal_met":
		return !isNegativeFindingTitle(f.Title)
	case "vuln":
		// Unexploited banner/version/suspected vulnerability notes are L1 leads,
		// not L2 breakthroughs; require a proven primitive (RCE, arbitrary file
		// read, SQLi, auth bypass, or confirmed exploit) to earn +15m.
		return isBreakthroughFact(f)
	default:
		return isBreakthroughFact(f)
	}
}

// IsSubstantiveSignal reports whether s represents a concrete unlocked asset or
// deeper attack layer (e.g. real credential, shell session, internal subnet,
// leaked source repo, or extracted binary) rather than a speculative lead or
// synthetic engine helper signal (such as afterScout's "contextual wordlist").
func IsSubstantiveSignal(s Signal) bool {
	if isNegativeFindingTitle(s.Title) || strings.EqualFold(strings.TrimSpace(s.CreatorOperator), "commander") {
		return false
	}
	low := strings.ToLower(strings.TrimSpace(s.Title))
	if strings.HasPrefix(low, "contextual wordlist") ||
		strings.HasPrefix(low, "sibling playbook") ||
		strings.HasPrefix(low, "target_reset:") ||
		strings.HasPrefix(low, "official_hint") {
		return false
	}
	switch s.Kind {
	case SigCredential, SigShellSession, SigInternalNet, SigSourceRepo, SigBinarySample:
		return true
	default:
		return false
	}
}

func selectCompactFacts(facts []Fact, states map[string]CheckState, limit int) ([]Fact, int) {
	if limit <= 0 || len(facts) <= limit {
		return facts, 0
	}
	keep := make([]bool, len(facts))
	kept := 0
	// Pass 1: always keep loot facts (newest first).
	for i := len(facts) - 1; i >= 0 && kept < limit; i-- {
		if facts[i].Kind == "loot" {
			keep[i] = true
			kept++
		}
	}
	// Pass 2: always keep the most recent third of the budget.
	recentQuota := limit / 3
	if recentQuota < 6 {
		recentQuota = 6
	}
	recent := 0
	for i := len(facts) - 1; i >= 0 && kept < limit && recent < recentQuota; i-- {
		if !keep[i] {
			keep[i] = true
			kept++
			recent++
		}
	}
	// Pass 3: prioritize confirmed and refuted facts (newest first).
	for i := len(facts) - 1; i >= 0 && kept < limit; i-- {
		if keep[i] {
			continue
		}
		if st := states[facts[i].ID]; st == CheckHoldsState || st == CheckRefutedState {
			keep[i] = true
			kept++
		}
	}
	// Pass 4: fill remaining slots with newest facts.
	for i := len(facts) - 1; i >= 0 && kept < limit; i-- {
		if !keep[i] {
			keep[i] = true
			kept++
		}
	}
	out := make([]Fact, 0, kept)
	for i, f := range facts {
		if keep[i] {
			out = append(out, f)
		}
	}
	return out, len(facts) - len(out)
}

func clipRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

func boolToInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

// SignalsOf is every signal of a challenge, open and resolved alike, oldest
// first, with what each is worth now. A page shows a lead after it is taken
// too: the line of it on the graph is what grew out of what.
func (b *Board) SignalsOf(ctx context.Context, challengeID string, now time.Time) ([]RankedSignal, error) {
	rows, err := b.db.QueryContext(ctx, `
		SELECT id, challenge_id, kind, title, payload_json, evidence_artifact_id, priority_base, half_life_sec, resolved, creator_operator, created_at
		FROM signals WHERE challenge_id = ? ORDER BY created_at ASC, rowid ASC`, challengeID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []RankedSignal
	for rows.Next() {
		var s Signal
		var res int
		var ts int64
		if err := rows.Scan(&s.ID, &s.ChallengeID, &s.Kind, &s.Title, &s.PayloadJSON, &s.EvidenceArtifactID,
			&s.PriorityBase, &s.HalfLifeSec, &res, &s.CreatorOperator, &ts); err != nil {
			return nil, err
		}
		s.Resolved = res == 1
		s.CreatedAt = time.Unix(ts, 0)
		elapsed := now.Sub(s.CreatedAt).Seconds()
		if elapsed < 0 {
			elapsed = 0
		}
		weight := s.PriorityBase
		if s.HalfLifeSec > 0 {
			weight *= math.Pow(2, -elapsed/s.HalfLifeSec)
		}
		out = append(out, RankedSignal{Signal: s, EffectiveWeight: weight})
	}
	return out, rows.Err()
}
