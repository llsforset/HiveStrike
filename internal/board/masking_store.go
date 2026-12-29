package board

import (
	"context"
	"database/sql"
	"strings"
	"time"
)

// DataMaskHit is one sensitive-word or secret interception persisted for audit.
type DataMaskHit struct {
	ID          int64  `json:"id"`
	Kind        string `json:"kind"`
	Category    string `json:"category"`
	ByFinder    string `json:"by"`
	Action      string `json:"action"`
	Head        string `json:"head"`
	Placeholder string `json:"placeholder"`
	Value       string `json:"value"`
	SessionID   string `json:"session_id"`
	Length      int    `json:"length"`
	CreatedAt   int64  `json:"created_at"`
}

// GetSetting reads a persisted application setting by key.
func (b *Board) GetSetting(ctx context.Context, key string) (string, bool, error) {
	if !b.hasTable(ctx, "app_settings") {
		return "", false, nil
	}
	var val string
	err := b.db.QueryRowContext(ctx, `SELECT value FROM app_settings WHERE key = ?`, key).Scan(&val)
	if err == sql.ErrNoRows {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return val, true, nil
}

// SetSetting upserts a persisted application setting.
func (b *Board) SetSetting(ctx context.Context, key, value string) error {
	_, err := b.db.ExecContext(ctx, `
		INSERT INTO app_settings (key, value, updated_at)
		VALUES (?, ?, ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at
	`, key, value, time.Now().Unix())
	return err
}

// SaveMaskHit persists one data-masking hit (implements masking.Store).
func (b *Board) SaveMaskHit(kind, category, byFinder, action, head, placeholder, value, sessionID string, length int) error {
	if b == nil || b.db == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, err := b.db.ExecContext(ctx, `
		INSERT INTO data_mask_hits (kind, category, by_finder, action, head, placeholder, value, session_id, length, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, kind, category, byFinder, action, head, placeholder, value, sessionID, length, time.Now().Unix())
	return err
}

// ListMaskHits returns recent data-masking hits filtered by kind, query, or session.
func (b *Board) ListMaskHits(ctx context.Context, kind, q, sessionID string, limit int) ([]DataMaskHit, error) {
	if !b.hasTable(ctx, "data_mask_hits") {
		return []DataMaskHit{}, nil
	}
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	var conds []string
	var args []any
	if k := strings.TrimSpace(kind); k != "" {
		conds = append(conds, "kind = ?")
		args = append(args, k)
	}
	if s := strings.TrimSpace(sessionID); s != "" {
		conds = append(conds, "session_id = ?")
		args = append(args, s)
	}
	if query := strings.TrimSpace(q); query != "" {
		like := "%" + query + "%"
		conds = append(conds, "(placeholder LIKE ? OR head LIKE ? OR kind LIKE ? OR session_id LIKE ?)")
		args = append(args, like, like, like, like)
	}
	sqlStr := `SELECT id, kind, category, by_finder, action, head, placeholder, value, session_id, length, created_at FROM data_mask_hits`
	if len(conds) > 0 {
		sqlStr += " WHERE " + strings.Join(conds, " AND ")
	}
	sqlStr += " ORDER BY id DESC LIMIT ?"
	args = append(args, limit)
	rows, err := b.db.QueryContext(ctx, sqlStr, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []DataMaskHit{}
	for rows.Next() {
		var h DataMaskHit
		if err := rows.Scan(&h.ID, &h.Kind, &h.Category, &h.ByFinder, &h.Action, &h.Head, &h.Placeholder, &h.Value, &h.SessionID, &h.Length, &h.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

// ClearMaskHits removes all persisted data-masking audit records.
func (b *Board) ClearMaskHits(ctx context.Context) error {
	if !b.hasTable(ctx, "data_mask_hits") {
		return nil
	}
	_, err := b.db.ExecContext(ctx, `DELETE FROM data_mask_hits`)
	return err
}
