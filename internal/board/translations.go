package board

import (
	"context"
	"strings"
	"time"
)

// GetTranslations looks up cached translations for cache keys in target lang.
// Returns an empty non-nil map if the table is absent (e.g. legacy DB).
func (b *Board) GetTranslations(ctx context.Context, keys []string, lang string) (map[string]string, error) {
	out := make(map[string]string, len(keys))
	lang = strings.ToLower(strings.TrimSpace(lang))
	if len(keys) == 0 || lang == "" || !b.hasTable(ctx, "message_translations") {
		return out, nil
	}
	uniq := make([]string, 0, len(keys))
	seen := make(map[string]bool, len(keys))
	for _, k := range keys {
		if k != "" && !seen[k] {
			seen[k] = true
			uniq = append(uniq, k)
		}
	}
	if len(uniq) == 0 {
		return out, nil
	}
	placeholders := strings.Repeat("?,", len(uniq)-1) + "?"
	args := make([]any, 0, len(uniq)+1)
	args = append(args, lang)
	for _, k := range uniq {
		args = append(args, k)
	}
	rows, err := b.db.QueryContext(ctx, `SELECT cache_key, body FROM message_translations WHERE lang = ? AND cache_key IN (`+placeholders+`)`, args...)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var k, body string
		if err := rows.Scan(&k, &body); err == nil {
			out[k] = body
		}
	}
	return out, rows.Err()
}

// SaveTranslations persists cached translations for target lang.
func (b *Board) SaveTranslations(ctx context.Context, items map[string]string, lang string) error {
	lang = strings.ToLower(strings.TrimSpace(lang))
	if len(items) == 0 || lang == "" {
		return nil
	}
	tx, err := b.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	stmt, err := tx.PrepareContext(ctx, `INSERT OR REPLACE INTO message_translations (cache_key, lang, body, created_at) VALUES (?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	now := time.Now().Unix()
	for k, body := range items {
		if k == "" || strings.TrimSpace(body) == "" {
			continue
		}
		if _, err := stmt.ExecContext(ctx, k, lang, body, now); err != nil {
			return err
		}
	}
	return tx.Commit()
}
