package board

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// RemoteServerRow is a persisted SSH jump host with encrypted credentials.
type RemoteServerRow struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	Host          string `json:"host"`
	Port          int    `json:"port"`
	Username      string `json:"username"`
	AuthType      string `json:"auth_type"`
	SecretEnc     string `json:"-"`
	PassphraseEnc string `json:"-"`
	HasSecret     bool   `json:"has_secret"`
	CreatedAt     int64  `json:"created_at"`
	UpdatedAt     int64  `json:"updated_at"`
}

// EgressProfileRow is one saved egress proxy & command-forwarding profile.
type EgressProfileRow struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Active     bool   `json:"active"`
	ConfigJSON string `json:"config_json"`
	CreatedAt  int64  `json:"created_at"`
	UpdatedAt  int64  `json:"updated_at"`
}

// EgressCommandListRow is one saved command-forwarding list preset.
type EgressCommandListRow struct {
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	Commands  []string `json:"commands"`
	IsDefault bool     `json:"is_default"`
	CreatedAt int64    `json:"created_at"`
	UpdatedAt int64    `json:"updated_at"`
}

func (b *Board) ListRemoteServers(ctx context.Context) ([]RemoteServerRow, error) {
	if !b.hasTable(ctx, "remote_servers") {
		return []RemoteServerRow{}, nil
	}
	rows, err := b.db.QueryContext(ctx, `
		SELECT id, name, host, port, username, auth_type, secret_enc, passphrase_enc, created_at, updated_at
		FROM remote_servers ORDER BY updated_at DESC, id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []RemoteServerRow{}
	for rows.Next() {
		var r RemoteServerRow
		if err := rows.Scan(&r.ID, &r.Name, &r.Host, &r.Port, &r.Username, &r.AuthType, &r.SecretEnc, &r.PassphraseEnc, &r.CreatedAt, &r.UpdatedAt); err != nil {
			return nil, err
		}
		r.HasSecret = r.SecretEnc != ""
		out = append(out, r)
	}
	return out, rows.Err()
}

func (b *Board) GetRemoteServer(ctx context.Context, id string) (*RemoteServerRow, error) {
	if !b.hasTable(ctx, "remote_servers") {
		return nil, sql.ErrNoRows
	}
	var r RemoteServerRow
	err := b.db.QueryRowContext(ctx, `
		SELECT id, name, host, port, username, auth_type, secret_enc, passphrase_enc, created_at, updated_at
		FROM remote_servers WHERE id = ?`, id).
		Scan(&r.ID, &r.Name, &r.Host, &r.Port, &r.Username, &r.AuthType, &r.SecretEnc, &r.PassphraseEnc, &r.CreatedAt, &r.UpdatedAt)
	if err != nil {
		return nil, err
	}
	r.HasSecret = r.SecretEnc != ""
	return &r, nil
}

func (b *Board) SaveRemoteServer(ctx context.Context, r RemoteServerRow) (RemoteServerRow, error) {
	now := time.Now().Unix()
	if strings.TrimSpace(r.ID) == "" {
		r.ID = newID("srv")
		r.CreatedAt = now
	}
	if r.Port <= 0 {
		r.Port = 22
	}
	if strings.TrimSpace(r.Username) == "" {
		r.Username = "root"
	}
	if strings.TrimSpace(r.AuthType) == "" {
		r.AuthType = "password"
	}
	if strings.TrimSpace(r.Name) == "" {
		r.Name = r.Host
	}
	r.UpdatedAt = now
	// Preserve existing secrets on update if left empty.
	if existing, err := b.GetRemoteServer(ctx, r.ID); err == nil {
		if r.SecretEnc == "" {
			r.SecretEnc = existing.SecretEnc
		}
		if r.PassphraseEnc == "" {
			r.PassphraseEnc = existing.PassphraseEnc
		}
		if r.CreatedAt == 0 {
			r.CreatedAt = existing.CreatedAt
		}
	} else if r.CreatedAt == 0 {
		r.CreatedAt = now
	}
	_, err := b.db.ExecContext(ctx, `
		INSERT INTO remote_servers (id, name, host, port, username, auth_type, secret_enc, passphrase_enc, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			name=excluded.name, host=excluded.host, port=excluded.port,
			username=excluded.username, auth_type=excluded.auth_type,
			secret_enc=excluded.secret_enc, passphrase_enc=excluded.passphrase_enc,
			updated_at=excluded.updated_at
	`, r.ID, r.Name, r.Host, r.Port, r.Username, r.AuthType, r.SecretEnc, r.PassphraseEnc, r.CreatedAt, r.UpdatedAt)
	if err != nil {
		return RemoteServerRow{}, err
	}
	r.HasSecret = r.SecretEnc != ""
	return r, nil
}

func (b *Board) DeleteRemoteServer(ctx context.Context, id string) error {
	res, err := b.db.ExecContext(ctx, `DELETE FROM remote_servers WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

func (b *Board) ListEgressProfiles(ctx context.Context) ([]EgressProfileRow, error) {
	if !b.hasTable(ctx, "egress_profiles") {
		return []EgressProfileRow{}, nil
	}
	rows, err := b.db.QueryContext(ctx, `
		SELECT id, name, active, config_json, created_at, updated_at
		FROM egress_profiles ORDER BY active DESC, updated_at DESC, id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []EgressProfileRow{}
	for rows.Next() {
		var r EgressProfileRow
		var act int
		if err := rows.Scan(&r.ID, &r.Name, &act, &r.ConfigJSON, &r.CreatedAt, &r.UpdatedAt); err != nil {
			return nil, err
		}
		r.Active = act == 1
		out = append(out, r)
	}
	return out, rows.Err()
}

func (b *Board) GetEgressProfile(ctx context.Context, id string) (*EgressProfileRow, error) {
	if !b.hasTable(ctx, "egress_profiles") {
		return nil, sql.ErrNoRows
	}
	var r EgressProfileRow
	var act int
	err := b.db.QueryRowContext(ctx, `
		SELECT id, name, active, config_json, created_at, updated_at
		FROM egress_profiles WHERE id = ?`, id).
		Scan(&r.ID, &r.Name, &act, &r.ConfigJSON, &r.CreatedAt, &r.UpdatedAt)
	if err != nil {
		return nil, err
	}
	r.Active = act == 1
	return &r, nil
}

func (b *Board) ActiveEgressProfile(ctx context.Context) (*EgressProfileRow, error) {
	if !b.hasTable(ctx, "egress_profiles") {
		return nil, sql.ErrNoRows
	}
	var r EgressProfileRow
	var act int
	err := b.db.QueryRowContext(ctx, `
		SELECT id, name, active, config_json, created_at, updated_at
		FROM egress_profiles WHERE active = 1 ORDER BY updated_at DESC LIMIT 1`).
		Scan(&r.ID, &r.Name, &act, &r.ConfigJSON, &r.CreatedAt, &r.UpdatedAt)
	if err != nil {
		return nil, err
	}
	r.Active = act == 1
	return &r, nil
}

func (b *Board) SaveEgressProfile(ctx context.Context, r EgressProfileRow) (EgressProfileRow, error) {
	now := time.Now().Unix()
	if strings.TrimSpace(r.ID) == "" {
		r.ID = newID("egp")
		r.CreatedAt = now
	}
	if strings.TrimSpace(r.Name) == "" {
		r.Name = "默认配置"
	}
	if strings.TrimSpace(r.ConfigJSON) == "" {
		r.ConfigJSON = "{}"
	}
	if existing, err := b.GetEgressProfile(ctx, r.ID); err == nil {
		if r.CreatedAt == 0 {
			r.CreatedAt = existing.CreatedAt
		}
	} else if r.CreatedAt == 0 {
		r.CreatedAt = now
	}
	r.UpdatedAt = now
	if r.Active {
		_, _ = b.db.ExecContext(ctx, `UPDATE egress_profiles SET active = 0`)
	}
	_, err := b.db.ExecContext(ctx, `
		INSERT INTO egress_profiles (id, name, active, config_json, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			name=excluded.name, active=excluded.active,
			config_json=excluded.config_json, updated_at=excluded.updated_at
	`, r.ID, r.Name, boolToInt(r.Active), r.ConfigJSON, r.CreatedAt, r.UpdatedAt)
	if err != nil {
		return EgressProfileRow{}, err
	}
	return r, nil
}

func (b *Board) ActivateEgressProfile(ctx context.Context, id string) (*EgressProfileRow, error) {
	if _, err := b.GetEgressProfile(ctx, id); err != nil {
		return nil, err
	}
	if _, err := b.db.ExecContext(ctx, `UPDATE egress_profiles SET active = 0`); err != nil {
		return nil, err
	}
	if _, err := b.db.ExecContext(ctx, `UPDATE egress_profiles SET active = 1, updated_at = ? WHERE id = ?`, time.Now().Unix(), id); err != nil {
		return nil, err
	}
	return b.GetEgressProfile(ctx, id)
}

func (b *Board) DeleteEgressProfile(ctx context.Context, id string) error {
	res, err := b.db.ExecContext(ctx, `DELETE FROM egress_profiles WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

func (b *Board) EnsureDefaultCommandList(ctx context.Context, defaults []string) error {
	if !b.hasTable(ctx, "egress_command_lists") {
		return nil
	}
	var count int
	if err := b.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM egress_command_lists`).Scan(&count); err != nil {
		return err
	}
	if count > 0 {
		return nil
	}
	_, err := b.SaveEgressCommandList(ctx, EgressCommandListRow{
		ID:        "egl_default",
		Name:      "默认扫描工具列表",
		Commands:  defaults,
		IsDefault: true,
	})
	return err
}

func (b *Board) ListEgressCommandLists(ctx context.Context) ([]EgressCommandListRow, error) {
	if !b.hasTable(ctx, "egress_command_lists") {
		return []EgressCommandListRow{}, nil
	}
	rows, err := b.db.QueryContext(ctx, `
		SELECT id, name, commands_json, is_default, created_at, updated_at
		FROM egress_command_lists ORDER BY is_default DESC, updated_at DESC, id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []EgressCommandListRow{}
	for rows.Next() {
		var r EgressCommandListRow
		var raw string
		var def int
		if err := rows.Scan(&r.ID, &r.Name, &raw, &def, &r.CreatedAt, &r.UpdatedAt); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(raw), &r.Commands)
		if r.Commands == nil {
			r.Commands = []string{}
		}
		r.IsDefault = def == 1
		out = append(out, r)
	}
	return out, rows.Err()
}

func (b *Board) SaveEgressCommandList(ctx context.Context, r EgressCommandListRow) (EgressCommandListRow, error) {
	now := time.Now().Unix()
	if strings.TrimSpace(r.ID) == "" {
		r.ID = newID("egl")
		r.CreatedAt = now
	}
	if strings.TrimSpace(r.Name) == "" {
		return EgressCommandListRow{}, errors.New("命令列表名称不能为空")
	}
	if r.Commands == nil {
		r.Commands = []string{}
	}
	raw, _ := json.Marshal(r.Commands)
	if r.CreatedAt == 0 {
		r.CreatedAt = now
	}
	r.UpdatedAt = now
	if r.IsDefault {
		_, _ = b.db.ExecContext(ctx, `UPDATE egress_command_lists SET is_default = 0`)
	}
	_, err := b.db.ExecContext(ctx, `
		INSERT INTO egress_command_lists (id, name, commands_json, is_default, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			name=excluded.name, commands_json=excluded.commands_json,
			is_default=excluded.is_default, updated_at=excluded.updated_at
	`, r.ID, r.Name, string(raw), boolToInt(r.IsDefault), r.CreatedAt, r.UpdatedAt)
	if err != nil {
		return EgressCommandListRow{}, err
	}
	return r, nil
}

func (b *Board) DeleteEgressCommandList(ctx context.Context, id string) error {
	var isDef int
	err := b.db.QueryRowContext(ctx, `SELECT is_default FROM egress_command_lists WHERE id = ?`, id).Scan(&isDef)
	if err != nil {
		return err
	}
	if isDef == 1 {
		return errors.New("不能删除默认命令列表")
	}
	_, err = b.db.ExecContext(ctx, `DELETE FROM egress_command_lists WHERE id = ?`, id)
	return err
}
