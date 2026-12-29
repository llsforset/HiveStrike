package board

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// RunRecord describes one engine execution (either stored in the local `runs`
// table, synthesized as the all-time scope, or discovered from a read-only
// archived SQLite database under DataDir/history/).
type RunRecord struct {
	ID            string `json:"id"`
	Label         string `json:"label"`
	Mode          string `json:"mode"`
	Source        string `json:"source"` // "live" | "history" | "archive" | "all"
	ArchiveFile   string `json:"archive_file,omitempty"`
	StartedAt     int64  `json:"started_at"`
	EndedAt       int64  `json:"ended_at"`
	Status        string `json:"status"` // "running" | "completed" | "interrupted" | "archived"
	AllowlistJSON string `json:"allowlist_json,omitempty"`
	ModelsJSON    string `json:"models_json,omitempty"`
	SummaryJSON   string `json:"summary_json,omitempty"`
	Current       bool   `json:"current"`
	ReadOnly      bool   `json:"read_only"`
}

func migrateRunsSchema(db *sql.DB, addCol func(table, col, def string) error) error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS runs (
			id TEXT PRIMARY KEY,
			label TEXT NOT NULL DEFAULT '',
			mode TEXT NOT NULL DEFAULT '',
			started_at INTEGER NOT NULL,
			ended_at INTEGER NOT NULL DEFAULT 0,
			status TEXT NOT NULL DEFAULT 'running',
			allowlist_json TEXT NOT NULL DEFAULT '[]',
			models_json TEXT NOT NULL DEFAULT '[]',
			summary_json TEXT NOT NULL DEFAULT '{}'
		)`,
		`CREATE INDEX IF NOT EXISTS idx_runs_started ON runs(started_at DESC)`,
		`CREATE TABLE IF NOT EXISTS message_translations (
			cache_key TEXT NOT NULL,
			lang TEXT NOT NULL,
			body TEXT NOT NULL,
			created_at INTEGER NOT NULL,
			PRIMARY KEY (cache_key, lang)
		)`,
	}
	for _, s := range stmts {
		if _, err := db.Exec(s); err != nil {
			return err
		}
	}
	tables := []string{"chat_messages", "operator_runs", "token_ledger", "flag_ledger", "guard_events", "plans"}
	for _, t := range tables {
		if err := addCol(t, "run_id", "TEXT NOT NULL DEFAULT ''"); err != nil {
			return err
		}
	}
	idxs := []string{
		`CREATE INDEX IF NOT EXISTS idx_chat_messages_run ON chat_messages(run_id, channel, seq)`,
		`CREATE INDEX IF NOT EXISTS idx_operator_runs_run ON operator_runs(run_id, challenge_id)`,
		`CREATE INDEX IF NOT EXISTS idx_token_ledger_run ON token_ledger(run_id, challenge_id, created_at)`,
		`CREATE INDEX IF NOT EXISTS idx_flag_ledger_run ON flag_ledger(run_id, challenge_id, created_at)`,
		`CREATE INDEX IF NOT EXISTS idx_guard_events_run ON guard_events(run_id, challenge_id)`,
		`CREATE INDEX IF NOT EXISTS idx_plans_run ON plans(run_id, challenge_id)`,
	}
	for _, s := range idxs {
		if _, err := db.Exec(s); err != nil {
			return err
		}
	}
	return nil
}

// OpenReadOnly opens an existing SQLite blackboard in strict read-only mode
// without running migrations or touching file permissions. Suitable for legacy
// archived databases (e.g. run3.db) stored under DataDir/history/.
func OpenReadOnly(dbPath string) (*Board, error) {
	openWith := func(immutable bool) (*sql.DB, error) {
		u := url.URL{Scheme: "file", Path: dbPath}
		q := u.Query()
		q.Set("mode", "ro")
		if immutable {
			q.Set("immutable", "1")
		}
		q.Add("_pragma", "query_only(1)")
		q.Add("_pragma", "busy_timeout(3000)")
		u.RawQuery = q.Encode()
		db, err := sql.Open("sqlite", u.String())
		if err != nil {
			return nil, err
		}
		db.SetMaxOpenConns(1)
		if err := db.Ping(); err != nil {
			_ = db.Close()
			return nil, err
		}
		return db, nil
	}
	_, walErr := os.Stat(dbPath + "-wal")
	hasWAL := walErr == nil
	db, err := openWith(!hasWAL)
	if err != nil && hasWAL {
		db, err = openWith(true)
	}
	if err != nil {
		return nil, fmt.Errorf("open readonly sqlite: %w", err)
	}
	b := &Board{
		db:            db,
		cache:         make(map[string]cachedView),
		deadWaysCache: make(map[string]cachedDeadWays),
	}
	b.legacySchema = !b.hasColumn(context.Background(), "challenges", "container_starts")
	b.noTaskCols = !b.hasColumn(context.Background(), "challenges", "task_kind")
	b.noWritePolicyCol = !b.hasColumn(context.Background(), "challenges", "write_policy")
	return b, nil
}

func (b *Board) SetCurrentRunID(id string) {
	b.runMu.Lock()
	b.currentRunID = strings.TrimSpace(id)
	b.runMu.Unlock()
}

func (b *Board) CurrentRunID() string {
	if b == nil {
		return ""
	}
	b.runMu.RLock()
	id := b.currentRunID
	b.runMu.RUnlock()
	return id
}

func (b *Board) hasTable(ctx context.Context, table string) bool {
	var name string
	err := b.db.QueryRowContext(ctx, `SELECT name FROM (
		SELECT name, type FROM sqlite_master
		UNION ALL
		SELECT name, type FROM sqlite_temp_master
	) WHERE type IN ('table','view') AND name=? LIMIT 1`, table).Scan(&name)
	return err == nil && name == table
}

func (b *Board) hasColumn(ctx context.Context, table, col string) bool {
	rows, err := b.db.QueryContext(ctx, fmt.Sprintf(`PRAGMA table_info(%s)`, table))
	if err != nil {
		return false
	}
	defer rows.Close()
	for rows.Next() {
		var cid int
		var name, typ string
		var notnull, pk int
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &typ, &notnull, &dflt, &pk); err == nil && name == col {
			return true
		}
	}
	return false
}

// StartRun inserts a new run row and sets it as the board's active run_id.
func (b *Board) StartRun(ctx context.Context, r RunRecord) (RunRecord, error) {
	if strings.TrimSpace(r.ID) == "" {
		r.ID = "run_" + time.Now().Format("20060102_150405") + "_" + strings.TrimPrefix(newID("r"), "r_")[:4]
	}
	if r.StartedAt == 0 {
		r.StartedAt = time.Now().Unix()
	}
	if r.Status == "" {
		r.Status = "running"
	}
	if r.Label == "" {
		r.Label = time.Unix(r.StartedAt, 0).Format("2006-01-02 15:04:05")
		if r.Mode != "" {
			r.Label += " · " + r.Mode
		}
	}
	if r.AllowlistJSON == "" {
		r.AllowlistJSON = "[]"
	}
	if r.ModelsJSON == "" {
		r.ModelsJSON = "[]"
	}
	if r.SummaryJSON == "" {
		r.SummaryJSON = "{}"
	}
	if _, err := b.db.ExecContext(ctx, `
		INSERT INTO runs (id, label, mode, started_at, ended_at, status, allowlist_json, models_json, summary_json)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		r.ID, clipRunes(r.Label, 160), clipRunes(r.Mode, 80), r.StartedAt, r.EndedAt, r.Status, r.AllowlistJSON, r.ModelsJSON, r.SummaryJSON); err != nil {
		return r, err
	}
	b.SetCurrentRunID(r.ID)
	r.Source = "live"
	r.Current = true
	return r, nil
}

// EndRun closes a run row with its final status and serialized summary JSON.
func (b *Board) EndRun(ctx context.Context, id, status, summaryJSON string) error {
	if strings.TrimSpace(id) == "" {
		return nil
	}
	if status == "" {
		status = "completed"
	}
	if summaryJSON == "" {
		summaryJSON = "{}"
	}
	_, err := b.db.ExecContext(ctx, `UPDATE runs SET ended_at = ?, status = ?, summary_json = ? WHERE id = ?`,
		time.Now().Unix(), status, summaryJSON, id)
	return err
}

// CloseStaleRuns marks any previously unfinished runs as interrupted on startup.
func (b *Board) CloseStaleRuns(ctx context.Context) (int64, error) {
	if !b.hasTable(ctx, "runs") {
		return 0, nil
	}
	now := time.Now().Unix()
	res, err := b.db.ExecContext(ctx, `UPDATE runs SET status = 'interrupted', ended_at = CASE WHEN ended_at = 0 THEN ? ELSE ended_at END WHERE status = 'running'`, now)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// ListRuns returns recorded runs ordered newest-first. Safe on legacy DBs
// without a runs table (returns an empty non-nil slice).
func (b *Board) ListRuns(ctx context.Context) ([]RunRecord, error) {
	out := []RunRecord{}
	if !b.hasTable(ctx, "runs") {
		return out, nil
	}
	cur := b.CurrentRunID()
	rows, err := b.db.QueryContext(ctx, `SELECT id, label, mode, started_at, ended_at, status, allowlist_json, models_json, summary_json FROM runs ORDER BY started_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var r RunRecord
		if err := rows.Scan(&r.ID, &r.Label, &r.Mode, &r.StartedAt, &r.EndedAt, &r.Status, &r.AllowlistJSON, &r.ModelsJSON, &r.SummaryJSON); err != nil {
			return nil, err
		}
		if cur != "" && r.ID == cur && r.Status == "running" {
			r.Source = "live"
			r.Current = true
		} else {
			r.Source = "history"
			r.ReadOnly = true
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// GetRun fetches one run record by id.
func (b *Board) GetRun(ctx context.Context, id string) (*RunRecord, error) {
	if !b.hasTable(ctx, "runs") {
		return nil, sql.ErrNoRows
	}
	var r RunRecord
	err := b.db.QueryRowContext(ctx, `SELECT id, label, mode, started_at, ended_at, status, allowlist_json, models_json, summary_json FROM runs WHERE id = ?`, id).
		Scan(&r.ID, &r.Label, &r.Mode, &r.StartedAt, &r.EndedAt, &r.Status, &r.AllowlistJSON, &r.ModelsJSON, &r.SummaryJSON)
	if err != nil {
		return nil, err
	}
	cur := b.CurrentRunID()
	if cur != "" && r.ID == cur && r.Status == "running" {
		r.Source = "live"
		r.Current = true
	} else {
		r.Source = "history"
		r.ReadOnly = true
	}
	return &r, nil
}

func runScopeClause(run *RunRecord, alias, tsCol string, hasRunID bool) (string, []any) {
	if run == nil || run.ID == "" || run.ID == "all" {
		return "1=1", nil
	}
	pfx := ""
	if alias != "" {
		pfx = alias + "."
	}
	if hasRunID {
		return fmt.Sprintf("(%srun_id = ? OR (%srun_id = '' AND %s%s >= ? AND (? = 0 OR %s%s <= ?)))", pfx, pfx, pfx, tsCol, pfx, tsCol),
			[]any{run.ID, run.StartedAt, run.EndedAt, run.EndedAt}
	}
	return fmt.Sprintf("(%s%s >= ? AND (? = 0 OR %s%s <= ?))", pfx, tsCol, pfx, tsCol),
		[]any{run.StartedAt, run.EndedAt, run.EndedAt}
}

func (b *Board) resolveRun(ctx context.Context, runID string) (*RunRecord, error) {
	runID = strings.TrimSpace(runID)
	if runID == "" || runID == "all" {
		return nil, nil
	}
	r, err := b.GetRun(ctx, runID)
	if err != nil {
		return nil, err
	}
	return r, nil
}

// MessagesOfRun returns messages in channel belonging to runID (with legacy
// timestamp fallback when run_id is empty). Pass runID="" for all rows.
func (b *Board) MessagesOfRun(ctx context.Context, runID, channel string, after int64) ([]ChatMessage, error) {
	run, err := b.resolveRun(ctx, runID)
	if err != nil {
		return nil, err
	}
	if run == nil {
		return b.MessagesOf(ctx, channel, after)
	}
	where, args := runScopeClause(run, "", "created_at", b.hasColumn(ctx, "chat_messages", "run_id"))
	q := messageSelect + ` WHERE channel = ? AND seq > ? AND ` + where + ` ORDER BY seq ASC`
	qArgs := append([]any{channel, after}, args...)
	rows, err := b.db.QueryContext(ctx, q, qArgs...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ChatMessage{}
	for rows.Next() {
		m, err := scanMessage(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// ChannelsOfRun lists channels and message counts for runID.
func (b *Board) ChannelsOfRun(ctx context.Context, runID string) (map[string]int, error) {
	run, err := b.resolveRun(ctx, runID)
	if err != nil {
		return nil, err
	}
	if run == nil {
		return b.Channels(ctx)
	}
	where, args := runScopeClause(run, "", "created_at", b.hasColumn(ctx, "chat_messages", "run_id"))
	rows, err := b.db.QueryContext(ctx, `SELECT channel, COUNT(*) FROM chat_messages WHERE `+where+` GROUP BY channel`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var ch string
		var n int
		if err := rows.Scan(&ch, &n); err != nil {
			return nil, err
		}
		out[ch] = n
	}
	return out, rows.Err()
}

// ArchivePrefix marks synthetic run IDs backed by read-only files in DataDir/history/.
const ArchivePrefix = "archive:"

// DiscoverArchiveDBs scans dir for read-only archived *.db SQLite snapshots.
func DiscoverArchiveDBs(ctx context.Context, dir string) ([]RunRecord, error) {
	out := []RunRecord{}
	if strings.TrimSpace(dir) == "" {
		return out, nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return out, nil
		}
		return out, err
	}
	for _, ent := range entries {
		if ent.IsDir() || ent.Type()&os.ModeSymlink != 0 {
			continue
		}
		name := ent.Name()
		if !strings.HasSuffix(strings.ToLower(name), ".db") || strings.Contains(name, "..") {
			continue
		}
		full := filepath.Join(dir, name)
		ab, err := OpenReadOnly(full)
		if err != nil {
			continue
		}
		var started, ended sql.NullInt64
		_ = ab.db.QueryRowContext(ctx, `SELECT MIN(ts), MAX(ts) FROM (
			SELECT created_at AS ts FROM token_ledger WHERE created_at > 0
			UNION ALL SELECT created_at AS ts FROM chat_messages WHERE created_at > 0
			UNION ALL SELECT started_at AS ts FROM operator_runs WHERE started_at > 0
		)`).Scan(&started, &ended)
		_ = ab.Close()
		label := strings.TrimSuffix(name, filepath.Ext(name))
		rec := RunRecord{
			ID:          ArchivePrefix + name,
			Label:       label + " (archive)",
			Mode:        "archive",
			Source:      "archive",
			ArchiveFile: name,
			StartedAt:   started.Int64,
			EndedAt:     ended.Int64,
			Status:      "archived",
			ReadOnly:    true,
		}
		if rec.StartedAt == 0 {
			if fi, err := ent.Info(); err == nil {
				rec.StartedAt = fi.ModTime().Unix()
				rec.EndedAt = fi.ModTime().Unix()
			}
		}
		out = append(out, rec)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].StartedAt != out[j].StartedAt {
			return out[i].StartedAt > out[j].StartedAt
		}
		return out[i].ArchiveFile > out[j].ArchiveFile
	})
	return out, nil
}

// OpenArchiveDB safely opens an archived SQLite DB referenced by "archive:<basename>".
func OpenArchiveDB(dir, archiveID string) (*Board, string, error) {
	if strings.TrimSpace(dir) == "" || !strings.HasPrefix(archiveID, ArchivePrefix) {
		return nil, "", os.ErrNotExist
	}
	name := strings.TrimPrefix(archiveID, ArchivePrefix)
	if name == "" || filepath.Base(name) != name || strings.Contains(name, "..") || strings.ContainsAny(name, `/\`) {
		return nil, "", os.ErrNotExist
	}
	if !strings.HasSuffix(strings.ToLower(name), ".db") {
		return nil, "", os.ErrNotExist
	}
	full := filepath.Join(dir, name)
	fi, err := os.Lstat(full)
	if err != nil || fi.IsDir() || fi.Mode()&os.ModeSymlink != 0 {
		return nil, "", os.ErrNotExist
	}
	b, err := OpenReadOnly(full)
	if err != nil {
		return nil, "", err
	}
	return b, name, nil
}
