package board

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const ArchivePrefix = "archive:"

type RunRecord struct {
	ID            string `json:"id"`
	Label         string `json:"label"`
	Mode          string `json:"mode"`
	Source        string `json:"source"`
	ArchiveFile   string `json:"archive_file,omitempty"`
	StartedAt     int64  `json:"started_at"`
	EndedAt       int64  `json:"ended_at"`
	Status        string `json:"status"`
	AllowlistJSON string `json:"allowlist_json,omitempty"`
	ModelsJSON    string `json:"models_json,omitempty"`
	SummaryJSON   string `json:"summary_json,omitempty"`
	Current       bool   `json:"current"`
	ReadOnly      bool   `json:"read_only"`
}

type TelemetryFlag struct {
	FlagMask     string `json:"flag_mask"`
	Status       string `json:"status"`
	LastResponse string `json:"last_response"`
	UpdatedAt    int64  `json:"updated_at"`
}

type TelemetryChallenge struct {
	ID            string          `json:"id"`
	Title         string          `json:"title"`
	Status        string          `json:"status"`
	BasePoints    int             `json:"base_points"`
	AcceptedFlags int             `json:"accepted_flags"`
	TokensTotal   int64           `json:"tokens_total"`
	CostUSD       float64         `json:"cost_usd"`
	Flags         []TelemetryFlag `json:"flags"`
}

type TelemetryReport struct {
	RunID       string               `json:"run_id"`
	TokensTotal int64                `json:"tokens_total"`
	CostUSD     float64              `json:"cost_usd"`
	DedupHits   int64                `json:"dedup_hits"`
	Challenges  []TelemetryChallenge `json:"challenges"`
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
	defer b.runMu.RUnlock()
	return b.currentRunID
}

func (b *Board) StartRun(ctx context.Context, r RunRecord) (RunRecord, error) {
	if r.ID == "" {
		r.ID = newID("run")
	}
	if r.StartedAt == 0 {
		r.StartedAt = time.Now().Unix()
	}
	if r.Status == "" {
		r.Status = "running"
	}
	_, err := b.db.ExecContext(ctx, `
		INSERT INTO runs (id, label, mode, started_at, ended_at, status, allowlist_json, models_json, summary_json)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		r.ID, r.Label, r.Mode, r.StartedAt, r.EndedAt, r.Status, r.AllowlistJSON, r.ModelsJSON, r.SummaryJSON)
	if err == nil {
		b.SetCurrentRunID(r.ID)
	}
	return r, err
}

func (b *Board) EndRun(ctx context.Context, id, status, summaryJSON string) error {
	if status == "" {
		status = "completed"
	}
	_, err := b.db.ExecContext(ctx, `UPDATE runs SET ended_at=?, status=?, summary_json=? WHERE id=?`,
		time.Now().Unix(), status, summaryJSON, id)
	return err
}

func (b *Board) CloseStaleRuns(ctx context.Context) (int64, error) {
	res, err := b.db.ExecContext(ctx, `UPDATE runs SET ended_at=?, status='interrupted' WHERE ended_at=0 AND status='running'`, time.Now().Unix())
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return n, nil
}

func (b *Board) ListRuns(ctx context.Context) ([]RunRecord, error) {
	rows, err := b.db.QueryContext(ctx, `SELECT id, label, mode, started_at, ended_at, status, allowlist_json, models_json, summary_json FROM runs ORDER BY started_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	cur := b.CurrentRunID()
	var out []RunRecord
	for rows.Next() {
		var r RunRecord
		if err := rows.Scan(&r.ID, &r.Label, &r.Mode, &r.StartedAt, &r.EndedAt, &r.Status, &r.AllowlistJSON, &r.ModelsJSON, &r.SummaryJSON); err != nil {
			return nil, err
		}
		r.Source = "history"
		r.Current = r.ID == cur
		if r.Current {
			r.Source = "live"
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (b *Board) GetRun(ctx context.Context, id string) (*RunRecord, error) {
	var r RunRecord
	err := b.db.QueryRowContext(ctx, `SELECT id, label, mode, started_at, ended_at, status, allowlist_json, models_json, summary_json FROM runs WHERE id=?`, id).
		Scan(&r.ID, &r.Label, &r.Mode, &r.StartedAt, &r.EndedAt, &r.Status, &r.AllowlistJSON, &r.ModelsJSON, &r.SummaryJSON)
	if err != nil {
		return nil, err
	}
	r.Source = "history"
	r.Current = r.ID == b.CurrentRunID()
	return &r, nil
}

func OpenReadOnly(dbPath string) (*Board, error) {
	u := url.URL{Scheme: "file", Path: dbPath}
	q := u.Query()
	q.Set("mode", "ro")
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
	return &Board{db: db, cache: make(map[string]cachedView)}, nil
}

func DiscoverArchiveDBs(_ context.Context, historyDir string) ([]RunRecord, error) {
	if strings.TrimSpace(historyDir) == "" {
		return nil, nil
	}
	entries, err := os.ReadDir(historyDir)
	if err != nil {
		return nil, nil
	}
	var out []RunRecord
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".db") {
			continue
		}
		info, _ := e.Info()
		var ts int64
		if info != nil {
			ts = info.ModTime().Unix()
		}
		out = append(out, RunRecord{
			ID: ArchivePrefix + e.Name(), Label: e.Name(), Source: "archive",
			ArchiveFile: e.Name(), StartedAt: ts, Status: "archived", ReadOnly: true,
		})
	}
	return out, nil
}

func OpenArchiveDB(historyDir, runID string) (*Board, string, error) {
	name := strings.TrimPrefix(runID, ArchivePrefix)
	if name == "" || strings.Contains(name, "/") || strings.Contains(name, "..") {
		return nil, "", fmt.Errorf("invalid archive name")
	}
	p := filepath.Join(historyDir, name)
	b, err := OpenReadOnly(p)
	return b, p, err
}

func (b *Board) MessagesOfRun(ctx context.Context, runID, channel string, after int64) ([]ChatMessage, error) {
	if strings.TrimSpace(runID) == "" {
		return b.MessagesOf(ctx, channel, after)
	}
	rows, err := b.db.QueryContext(ctx, chatSelect+` WHERE channel=? AND run_id=? AND seq>? ORDER BY seq ASC LIMIT 200`, channel, runID, after)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ChatMessage
	for rows.Next() {
		m, err := scanChat(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func (b *Board) ChannelsOfRun(ctx context.Context, runID string) (map[string]int, error) {
	if strings.TrimSpace(runID) == "" {
		return b.Channels(ctx)
	}
	rows, err := b.db.QueryContext(ctx, `SELECT channel, COUNT(*) FROM chat_messages WHERE run_id=? GROUP BY channel`, runID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var ch string
		var n int
		if err := rows.Scan(&ch, &n); err == nil {
			out[ch] = n
		}
	}
	return out, rows.Err()
}

func (b *Board) TelemetryForRun(ctx context.Context, runID string) (*TelemetryReport, error) {
	chals, err := b.ListChallenges(ctx)
	if err != nil {
		return nil, err
	}
	rep := &TelemetryReport{RunID: runID}
	for _, ch := range chals {
		toks, cost, _ := b.ChallengeTokenTotals(ctx, ch.ID)
		flags, _ := b.AcceptedFlagCount(ctx, ch.ID)
		rep.TokensTotal += toks
		rep.CostUSD += cost
		rep.Challenges = append(rep.Challenges, TelemetryChallenge{
			ID: ch.ID, Title: ch.Title, Status: string(ch.Status),
			BasePoints: ch.BasePoints, AcceptedFlags: flags, TokensTotal: toks, CostUSD: cost,
			Flags: []TelemetryFlag{},
		})
	}
	return rep, nil
}

// Operator run / call / look persistence.
func (b *Board) StartOperatorRun(ctx context.Context, r OperatorRun) error {
	now := time.Now()
	if r.StartedAt == 0 {
		r.StartedAt = now.Unix()
	}
	_, err := b.db.ExecContext(ctx, `
		INSERT OR REPLACE INTO operator_runs (id, challenge_id, role, tier, profile_id, started_at, started_ns, ended_at, mission, claimed_signal_id, outcome, turns, run_id)
		VALUES (?, ?, ?, ?, ?, ?, ?, 0, ?, ?, '', 0, ?)`,
		r.ID, r.ChallengeID, r.Role, r.Tier, r.ProfileID, r.StartedAt, now.UnixNano(),
		ClipRunes(r.Mission, 400), r.Claimed, b.CurrentRunID())
	return err
}

func (b *Board) FinishOperatorRun(ctx context.Context, id, outcome string, turns int) error {
	_, err := b.db.ExecContext(ctx, `UPDATE operator_runs SET ended_at=?, outcome=?, turns=? WHERE id=?`,
		time.Now().Unix(), ClipRunes(outcome, 120), turns, id)
	return err
}

func (b *Board) UpdateOperatorTurns(ctx context.Context, operatorID string, turns int) {
	_, _ = b.db.ExecContext(ctx, `UPDATE operator_runs SET turns=? WHERE id=? AND turns < ?`, turns, operatorID, turns)
}

func (b *Board) OperatorClaimed(ctx context.Context, runID, signalID string) error {
	_, err := b.db.ExecContext(ctx, `UPDATE operator_runs SET claimed_signal_id=? WHERE id=?`, signalID, runID)
	return err
}

func (b *Board) LeadHeldBy(ctx context.Context, runID string) (string, error) {
	var sid string
	err := b.db.QueryRowContext(ctx, `SELECT claimed_signal_id FROM operator_runs WHERE id=?`, runID).Scan(&sid)
	if err == sql.ErrNoRows {
		return "", nil
	}
	return sid, err
}

func (b *Board) OperatorRunsOf(ctx context.Context, challengeID string) ([]OperatorRun, error) {
	rows, err := b.db.QueryContext(ctx, `
		SELECT id, challenge_id, role, tier, profile_id, started_at, ended_at, mission, claimed_signal_id, outcome, turns
		FROM operator_runs WHERE challenge_id=? ORDER BY started_ns ASC`, challengeID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []OperatorRun
	for rows.Next() {
		var r OperatorRun
		if err := rows.Scan(&r.ID, &r.ChallengeID, &r.Role, &r.Tier, &r.ProfileID, &r.StartedAt, &r.EndedAt, &r.Mission, &r.Claimed, &r.Outcome, &r.Turns); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (b *Board) RecordOperatorCall(ctx context.Context, c OperatorCall) error {
	if c.At == 0 {
		c.At = time.Now().Unix()
	}
	_, err := b.db.ExecContext(ctx, `
		INSERT OR REPLACE INTO operator_calls (operator_id, idx, turn, tool, arguments, result, at)
		VALUES (?, ?, ?, ?, ?, ?, ?)`,
		c.OperatorID, c.Idx, c.Turn, c.Tool, ClipRunes(c.Arguments, 1600), ClipRunes(c.Result, 1600), c.At)
	return err
}

func (b *Board) OperatorCallsOf(ctx context.Context, operatorID string) ([]OperatorCall, error) {
	rows, err := b.db.QueryContext(ctx, `SELECT operator_id, idx, turn, tool, arguments, result, at FROM operator_calls WHERE operator_id=? ORDER BY idx ASC`, operatorID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []OperatorCall
	for rows.Next() {
		var c OperatorCall
		if err := rows.Scan(&c.OperatorID, &c.Idx, &c.Turn, &c.Tool, &c.Arguments, &c.Result, &c.At); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (b *Board) RecordOperatorLook(ctx context.Context, l OperatorLook) error {
	if l.At == 0 {
		l.At = time.Now().Unix()
	}
	_, err := b.db.ExecContext(ctx, `
		INSERT INTO operator_looks (operator_id, challenge_id, at, ran, by_who, action, working, reason)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		l.OperatorID, l.ChallengeID, l.At, l.Ran, l.By, l.Action, ClipRunes(l.Working, 300), ClipRunes(l.Reason, 300))
	return err
}

func (b *Board) OperatorLooksOf(ctx context.Context, operatorID string) ([]OperatorLook, error) {
	rows, err := b.db.QueryContext(ctx, `SELECT id, operator_id, challenge_id, at, ran, by_who, action, working, reason FROM operator_looks WHERE operator_id=? ORDER BY id ASC`, operatorID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []OperatorLook
	for rows.Next() {
		var l OperatorLook
		if err := rows.Scan(&l.ID, &l.OperatorID, &l.ChallengeID, &l.At, &l.Ran, &l.By, &l.Action, &l.Working, &l.Reason); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

func (b *Board) OperatorCountsByChallenge(ctx context.Context) (active, done map[string]int, err error) {
	active, done = map[string]int{}, map[string]int{}
	rows, err := b.db.QueryContext(ctx, `SELECT challenge_id, ended_at FROM operator_runs`)
	if err != nil {
		return active, done, err
	}
	defer rows.Close()
	for rows.Next() {
		var cid string
		var ended int64
		if err := rows.Scan(&cid, &ended); err == nil {
			if ended == 0 {
				active[cid]++
			} else {
				done[cid]++
			}
		}
	}
	return active, done, rows.Err()
}

func (b *Board) MaxOperatorRunSeq(ctx context.Context) int64 {
	var n int64
	_ = b.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM operator_runs`).Scan(&n)
	return n
}

func (b *Board) OperatorCarried(ctx context.Context, operatorID string) (Carried, error) {
	var c Carried
	err := b.db.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(SUM(prompt_tokens),0), COALESCE(SUM(completion_tokens),0), COALESCE(MAX(prompt_tokens),0) FROM token_ledger WHERE operator_id=?`, operatorID).
		Scan(&c.Requests, &c.Prompt, &c.Output, &c.Largest)
	c.Input = c.Prompt
	return c, err
}

func (b *Board) TrimmableArtifacts(ctx context.Context, keepRecent int, olderThan time.Time) ([]Artifact, error) {
	rows, err := b.db.QueryContext(ctx, `SELECT id, challenge_id, kind, file_path, sha256, size_bytes, created_at FROM artifacts WHERE created_at < ? ORDER BY created_at DESC LIMIT -1 OFFSET ?`, olderThan.Unix(), keepRecent)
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

func (b *Board) GetTranslations(ctx context.Context, keys []string, lang string) (map[string]string, error) {
	out := map[string]string{}
	for _, k := range keys {
		var body string
		if err := b.db.QueryRowContext(ctx, `SELECT body FROM message_translations WHERE cache_key=? AND lang=?`, k, lang).Scan(&body); err == nil {
			out[k] = body
		}
	}
	return out, nil
}

func (b *Board) SaveTranslations(ctx context.Context, items map[string]string, lang string) error {
	now := time.Now().Unix()
	for k, v := range items {
		_, _ = b.db.ExecContext(ctx, `INSERT OR REPLACE INTO message_translations (cache_key, lang, body, created_at) VALUES (?, ?, ?, ?)`, k, lang, v, now)
	}
	return nil
}
