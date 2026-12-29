package board

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"time"
)

// ManualGoalRow is one goal of a dynamic non-CTF task.
type ManualGoalRow struct {
	ID   string `json:"id"`
	Text string `json:"text"`
}

// ManualTaskRow is a dynamically created non-CTF task persisted in SQLite.
type ManualTaskRow struct {
	ID           string          `json:"id"`
	Title        string          `json:"title"`
	Kind         string          `json:"kind"`
	WritePolicy  string          `json:"write_policy"`
	Addresses    []string        `json:"addresses"`
	WorkspaceDir string          `json:"workspace_dir"`
	Role         string          `json:"role"`
	Goals        []ManualGoalRow `json:"goals"`
	Rules        []string        `json:"rules"`
	Forbidden    []string        `json:"forbidden"`
	Credentials  []string        `json:"credentials"`
	Deliverables []string        `json:"deliverables"`
	Status       string          `json:"status"`
	SessionID    string          `json:"session_id"`
	CreatedAt    int64           `json:"created_at"`
	UpdatedAt    int64           `json:"updated_at"`
}

// UserChatSession is one human-to-engine task-launcher conversation.
type UserChatSession struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	TaskID    string `json:"task_id"`
	DraftJSON string `json:"draft_json"`
	Status    string `json:"status"` // draft | running | stopped | completed
	CreatedAt int64  `json:"created_at"`
	UpdatedAt int64  `json:"updated_at"`
}

// UserChatMessage is one turn inside a UserChatSession.
type UserChatMessage struct {
	ID        int64  `json:"id"`
	SessionID string `json:"session_id"`
	Role      string `json:"role"` // user | assistant | system
	Body      string `json:"body"`
	MetaJSON  string `json:"meta_json,omitempty"`
	CreatedAt int64  `json:"created_at"`
}

func scanManualTask(scan func(dest ...any) error) (ManualTaskRow, error) {
	var r ManualTaskRow
	var addrJ, goalJ, ruleJ, forbJ, credJ, delivJ string
	if err := scan(&r.ID, &r.Title, &r.Kind, &r.WritePolicy, &addrJ, &r.WorkspaceDir, &r.Role, &goalJ,
		&ruleJ, &forbJ, &credJ, &delivJ, &r.Status, &r.SessionID, &r.CreatedAt, &r.UpdatedAt); err != nil {
		return ManualTaskRow{}, err
	}
	_ = json.Unmarshal([]byte(addrJ), &r.Addresses)
	_ = json.Unmarshal([]byte(goalJ), &r.Goals)
	_ = json.Unmarshal([]byte(ruleJ), &r.Rules)
	_ = json.Unmarshal([]byte(forbJ), &r.Forbidden)
	_ = json.Unmarshal([]byte(credJ), &r.Credentials)
	_ = json.Unmarshal([]byte(delivJ), &r.Deliverables)
	return r, nil
}

func (b *Board) ListManualTasks(ctx context.Context) ([]ManualTaskRow, error) {
	if !b.hasTable(ctx, "manual_tasks") {
		return []ManualTaskRow{}, nil
	}
	rows, err := b.db.QueryContext(ctx, `
		SELECT id, title, kind, write_policy, addresses_json, workspace_dir, role, goals_json,
		       rules_json, forbidden_json, credentials_json, deliverables_json,
		       status, session_id, created_at, updated_at
		FROM manual_tasks ORDER BY updated_at DESC, id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ManualTaskRow{}
	for rows.Next() {
		r, err := scanManualTask(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (b *Board) GetManualTask(ctx context.Context, id string) (*ManualTaskRow, error) {
	if !b.hasTable(ctx, "manual_tasks") {
		return nil, sql.ErrNoRows
	}
	row := b.db.QueryRowContext(ctx, `
		SELECT id, title, kind, write_policy, addresses_json, workspace_dir, role, goals_json,
		       rules_json, forbidden_json, credentials_json, deliverables_json,
		       status, session_id, created_at, updated_at
		FROM manual_tasks WHERE id = ?`, id)
	r, err := scanManualTask(row.Scan)
	if err != nil {
		return nil, err
	}
	return &r, nil
}

func (b *Board) SaveManualTask(ctx context.Context, r ManualTaskRow) (ManualTaskRow, error) {
	now := time.Now().Unix()
	if strings.TrimSpace(r.ID) == "" {
		r.ID = newID("task")
	}
	if strings.TrimSpace(r.Kind) == "" {
		r.Kind = "pentest"
	}
	if strings.TrimSpace(r.Status) == "" {
		r.Status = "active"
	}
	if r.CreatedAt == 0 {
		r.CreatedAt = now
	}
	r.UpdatedAt = now
	addrJ, _ := json.Marshal(nonNilStrings(r.Addresses))
	goalJ, _ := json.Marshal(r.Goals)
	if r.Goals == nil {
		goalJ = []byte("[]")
	}
	ruleJ, _ := json.Marshal(nonNilStrings(r.Rules))
	forbJ, _ := json.Marshal(nonNilStrings(r.Forbidden))
	credJ, _ := json.Marshal(nonNilStrings(r.Credentials))
	delivJ, _ := json.Marshal(nonNilStrings(r.Deliverables))
	_, err := b.db.ExecContext(ctx, `
		INSERT INTO manual_tasks (
			id, title, kind, write_policy, addresses_json, workspace_dir, role, goals_json,
			rules_json, forbidden_json, credentials_json, deliverables_json,
			status, session_id, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			title=excluded.title, kind=excluded.kind, write_policy=excluded.write_policy,
			addresses_json=excluded.addresses_json, workspace_dir=excluded.workspace_dir,
			role=excluded.role, goals_json=excluded.goals_json,
			rules_json=excluded.rules_json, forbidden_json=excluded.forbidden_json,
			credentials_json=excluded.credentials_json, deliverables_json=excluded.deliverables_json,
			status=excluded.status, session_id=excluded.session_id, updated_at=excluded.updated_at
	`, r.ID, r.Title, r.Kind, r.WritePolicy, string(addrJ), r.WorkspaceDir, r.Role, string(goalJ),
		string(ruleJ), string(forbJ), string(credJ), string(delivJ),
		r.Status, r.SessionID, r.CreatedAt, r.UpdatedAt)
	if err != nil {
		return ManualTaskRow{}, err
	}
	return r, nil
}

func (b *Board) UpdateManualTaskStatus(ctx context.Context, id, status string) error {
	_, err := b.db.ExecContext(ctx, `UPDATE manual_tasks SET status = ?, updated_at = ? WHERE id = ?`, status, time.Now().Unix(), id)
	return err
}

func (b *Board) CreateChatSession(ctx context.Context, title string) (UserChatSession, error) {
	now := time.Now().Unix()
	title = strings.TrimSpace(title)
	if title == "" {
		title = "新建任务对话"
	}
	s := UserChatSession{
		ID:        newID("chat"),
		Title:     title,
		Status:    "draft",
		CreatedAt: now,
		UpdatedAt: now,
	}
	_, err := b.db.ExecContext(ctx, `
		INSERT INTO user_chat_sessions (id, title, task_id, draft_json, status, created_at, updated_at)
		VALUES (?, ?, '', '', 'draft', ?, ?)
	`, s.ID, s.Title, s.CreatedAt, s.UpdatedAt)
	if err != nil {
		return UserChatSession{}, err
	}
	return s, nil
}

func (b *Board) ListChatSessions(ctx context.Context) ([]UserChatSession, error) {
	if !b.hasTable(ctx, "user_chat_sessions") {
		return []UserChatSession{}, nil
	}
	rows, err := b.db.QueryContext(ctx, `
		SELECT id, title, task_id, draft_json, status, created_at, updated_at
		FROM user_chat_sessions ORDER BY updated_at DESC, id DESC LIMIT 100`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []UserChatSession{}
	for rows.Next() {
		var s UserChatSession
		if err := rows.Scan(&s.ID, &s.Title, &s.TaskID, &s.DraftJSON, &s.Status, &s.CreatedAt, &s.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

func (b *Board) GetChatSession(ctx context.Context, id string) (*UserChatSession, error) {
	if !b.hasTable(ctx, "user_chat_sessions") {
		return nil, sql.ErrNoRows
	}
	var s UserChatSession
	err := b.db.QueryRowContext(ctx, `
		SELECT id, title, task_id, draft_json, status, created_at, updated_at
		FROM user_chat_sessions WHERE id = ?`, id).
		Scan(&s.ID, &s.Title, &s.TaskID, &s.DraftJSON, &s.Status, &s.CreatedAt, &s.UpdatedAt)
	if err != nil {
		return nil, err
	}
	return &s, nil
}

func (b *Board) UpdateChatSession(ctx context.Context, s UserChatSession) error {
	_, err := b.db.ExecContext(ctx, `
		UPDATE user_chat_sessions
		SET title = ?, task_id = ?, draft_json = ?, status = ?, updated_at = ?
		WHERE id = ?
	`, s.Title, s.TaskID, s.DraftJSON, s.Status, time.Now().Unix(), s.ID)
	return err
}

func (b *Board) DeleteChatSession(ctx context.Context, id string) error {
	res, err := b.db.ExecContext(ctx, `DELETE FROM user_chat_sessions WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

func (b *Board) AddChatMessage(ctx context.Context, m UserChatMessage) (UserChatMessage, error) {
	now := time.Now().Unix()
	m.CreatedAt = now
	res, err := b.db.ExecContext(ctx, `
		INSERT INTO user_chat_messages (session_id, role, body, meta_json, created_at)
		VALUES (?, ?, ?, ?, ?)
	`, m.SessionID, m.Role, m.Body, m.MetaJSON, m.CreatedAt)
	if err != nil {
		return UserChatMessage{}, err
	}
	m.ID, _ = res.LastInsertId()
	_, _ = b.db.ExecContext(ctx, `UPDATE user_chat_sessions SET updated_at = ? WHERE id = ?`, now, m.SessionID)
	return m, nil
}

func (b *Board) ListChatMessages(ctx context.Context, sessionID string) ([]UserChatMessage, error) {
	if !b.hasTable(ctx, "user_chat_messages") {
		return []UserChatMessage{}, nil
	}
	rows, err := b.db.QueryContext(ctx, `
		SELECT id, session_id, role, body, meta_json, created_at
		FROM user_chat_messages WHERE session_id = ? ORDER BY id ASC`, sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []UserChatMessage{}
	for rows.Next() {
		var m UserChatMessage
		if err := rows.Scan(&m.ID, &m.SessionID, &m.Role, &m.Body, &m.MetaJSON, &m.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func nonNilStrings(in []string) []string {
	if in == nil {
		return []string{}
	}
	return in
}
