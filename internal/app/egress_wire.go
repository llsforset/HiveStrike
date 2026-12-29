package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"strings"

	"github.com/llsforset/blacklance/internal/board"
	"github.com/llsforset/blacklance/internal/console"
	"github.com/llsforset/blacklance/internal/egress"
)

type appEgressManager struct {
	app    *App
	hub    *egress.Hub
	key    []byte
	execLn net.Listener
}

func newAppEgressManager(a *App) (*appEgressManager, error) {
	key, err := egress.LoadOrCreateSecretKey(a.cfg.DataDir)
	if err != nil {
		return nil, err
	}
	m := &appEgressManager{app: a, key: key}
	m.hub = egress.NewHub(a.cfg.DataDir, func(id string) (egress.Target, error) {
		return m.loadTarget(context.Background(), id)
	})
	if exe, err := os.Executable(); err == nil {
		m.hub.SetRuntime(exe)
	}
	ctx := context.Background()
	if err := a.board.EnsureDefaultCommandList(ctx, egress.DefaultForwardCommands); err != nil {
		a.logf("[egress] default command list: %v", err)
	}
	if err := m.ensureDefaultProfile(ctx); err != nil {
		a.logf("[egress] default profile: %v", err)
	}
	if err := m.syncHubFromBoard(ctx); err != nil {
		a.logf("[egress] load config: %v", err)
	}
	if ln, err := egress.ListenExec(a.cfg.DataDir, m.hub.Exec); err != nil {
		a.logf("[egress] command socket: %v", err)
	} else {
		m.execLn = ln
	}
	return m, nil
}

func (m *appEgressManager) close() {
	if m == nil {
		return
	}
	if m.execLn != nil {
		_ = m.execLn.Close()
		_ = os.Remove(egress.ExecSocket(m.app.cfg.DataDir))
	}
	if m.hub != nil {
		m.hub.Close()
	}
}

func (m *appEgressManager) ensureDefaultProfile(ctx context.Context) error {
	list, err := m.app.board.ListEgressProfiles(ctx)
	if err != nil || len(list) > 0 {
		return err
	}
	raw, _ := json.Marshal(egress.Config{Tools: map[egress.Kind]egress.Tool{}})
	_, err = m.app.board.SaveEgressProfile(ctx, board.EgressProfileRow{
		ID:         "egp_default",
		Name:       "默认直连配置",
		Active:     true,
		ConfigJSON: string(raw),
	})
	return err
}

func (m *appEgressManager) loadTarget(ctx context.Context, id string) (egress.Target, error) {
	row, err := m.app.board.GetRemoteServer(ctx, id)
	if err != nil {
		return egress.Target{}, err
	}
	sec, err := egress.OpenSecret(m.key, row.SecretEnc)
	if err != nil {
		return egress.Target{}, fmt.Errorf("decrypt secret for %s: %w", row.Name, err)
	}
	pass, err := egress.OpenSecret(m.key, row.PassphraseEnc)
	if err != nil {
		return egress.Target{}, fmt.Errorf("decrypt passphrase for %s: %w", row.Name, err)
	}
	return egress.Target{
		ID:          row.ID,
		Host:        row.Host,
		Port:        row.Port,
		Username:    row.Username,
		AuthType:    row.AuthType,
		Secret:      sec,
		Passphrase:  pass,
		HostKeyPath: egress.HostKeyFile(m.app.cfg.DataDir, row.ID),
	}, nil
}

func (m *appEgressManager) commandLists(ctx context.Context) []egress.CommandList {
	rows, err := m.app.board.ListEgressCommandLists(ctx)
	if err != nil {
		return nil
	}
	out := make([]egress.CommandList, 0, len(rows))
	for _, r := range rows {
		out = append(out, egress.CommandList{
			ID:        r.ID,
			Name:      r.Name,
			Commands:  r.Commands,
			IsDefault: r.IsDefault,
		})
	}
	return out
}

func (m *appEgressManager) withEffective(ctx context.Context, cfg egress.Config) egress.Config {
	lists := m.commandLists(ctx)
	cfg.RemoteCommands = egress.EffectiveCommands(cfg.ExplicitCommands, cfg.CommandListID, lists)
	return cfg
}

func (m *appEgressManager) syncHubFromBoard(ctx context.Context) error {
	row, err := m.app.board.ActiveEgressProfile(ctx)
	var cfg egress.Config
	if err == nil && row != nil {
		_ = json.Unmarshal([]byte(row.ConfigJSON), &cfg)
	}
	cfg = m.withEffective(ctx, cfg)
	m.hub.SetConfig(cfg)
	return egress.InstallCommandWrappers(m.hub.CommandDir(), cfg.RemoteCommands)
}

func (m *appEgressManager) ListServers(ctx context.Context) ([]console.ServerView, error) {
	rows, err := m.app.board.ListRemoteServers(ctx)
	if err != nil {
		return nil, err
	}
	tunnels := m.hub.ActiveTunnels()
	out := make([]console.ServerView, 0, len(rows))
	for _, r := range rows {
		out = append(out, console.ServerView{
			ID:        r.ID,
			Name:      r.Name,
			Host:      r.Host,
			Port:      r.Port,
			Username:  r.Username,
			AuthType:  r.AuthType,
			HasSecret: r.HasSecret,
			Tunnel:    tunnels[r.ID],
			UpdatedAt: r.UpdatedAt,
		})
	}
	return out, nil
}

func (m *appEgressManager) SaveServer(ctx context.Context, id string, in console.ServerInput) (console.ServerView, error) {
	host := strings.TrimSpace(in.Host)
	if host == "" {
		return console.ServerView{}, errors.New("主机地址 (host) 不能为空")
	}
	port := in.Port
	if port <= 0 {
		port = 22
	}
	if !egress.ValidPort(port) || port == 0 {
		return console.ServerView{}, errors.New("SSH 端口范围须为 1-65535")
	}
	authType := strings.ToLower(strings.TrimSpace(in.AuthType))
	if authType == "" {
		authType = "password"
	}
	if authType != "password" && authType != "key" {
		return console.ServerView{}, errors.New("认证方式必须为 password 或 key")
	}
	secEnc, err := egress.SealSecret(m.key, in.Secret)
	if err != nil {
		return console.ServerView{}, err
	}
	passEnc, err := egress.SealSecret(m.key, in.Passphrase)
	if err != nil {
		return console.ServerView{}, err
	}
	saved, err := m.app.board.SaveRemoteServer(ctx, board.RemoteServerRow{
		ID:            id,
		Name:          strings.TrimSpace(in.Name),
		Host:          host,
		Port:          port,
		Username:      strings.TrimSpace(in.Username),
		AuthType:      authType,
		SecretEnc:     secEnc,
		PassphraseEnc: passEnc,
	})
	if err != nil {
		return console.ServerView{}, err
	}
	m.hub.DropServer(saved.ID)
	return console.ServerView{
		ID:        saved.ID,
		Name:      saved.Name,
		Host:      saved.Host,
		Port:      saved.Port,
		Username:  saved.Username,
		AuthType:  saved.AuthType,
		HasSecret: saved.HasSecret,
		UpdatedAt: saved.UpdatedAt,
	}, nil
}

func (m *appEgressManager) DeleteServer(ctx context.Context, id string) error {
	m.hub.DropServer(id)
	return m.app.board.DeleteRemoteServer(ctx, id)
}

func (m *appEgressManager) TestServer(ctx context.Context, id string, override *console.ServerInput) console.ServerTestResult {
	var target egress.Target
	var probeCmds []string
	if id != "" {
		loaded, err := m.loadTarget(ctx, id)
		if err != nil {
			return console.ServerTestResult{OK: false, Error: err.Error()}
		}
		target = loaded
	}
	if override != nil {
		if strings.TrimSpace(override.Host) != "" {
			target.Host = strings.TrimSpace(override.Host)
		}
		if override.Port > 0 {
			target.Port = override.Port
		}
		if strings.TrimSpace(override.Username) != "" {
			target.Username = strings.TrimSpace(override.Username)
		}
		if strings.TrimSpace(override.AuthType) != "" {
			target.AuthType = strings.TrimSpace(override.AuthType)
		}
		if override.Secret != "" {
			target.Secret = override.Secret
		}
		if override.Passphrase != "" {
			target.Passphrase = override.Passphrase
		}
		probeCmds = override.ProbeCmds
	}
	if target.HostKeyPath == "" {
		target.HostKeyPath = egress.HostKeyFile(m.app.cfg.DataDir, "probe-"+target.Host)
	}
	ms, missing, err := egress.TestTarget(target, probeCmds)
	if err != nil {
		return console.ServerTestResult{OK: false, LatencyMs: ms, Missing: missing, Error: err.Error()}
	}
	return console.ServerTestResult{OK: true, LatencyMs: ms, Missing: missing}
}

func (m *appEgressManager) profileView(ctx context.Context, row board.EgressProfileRow) console.EgressProfileView {
	var cfg egress.Config
	_ = json.Unmarshal([]byte(row.ConfigJSON), &cfg)
	cfg = m.withEffective(ctx, cfg)
	return console.EgressProfileView{
		ID:                row.ID,
		Name:              row.Name,
		Active:            row.Active,
		Config:            cfg,
		EffectiveCommands: cfg.RemoteCommands,
		UpdatedAt:         row.UpdatedAt,
	}
}

func (m *appEgressManager) GetActiveEgress(ctx context.Context) (console.EgressProfileView, error) {
	row, err := m.app.board.ActiveEgressProfile(ctx)
	if err != nil {
		cfg := m.withEffective(ctx, egress.Config{})
		return console.EgressProfileView{Name: "默认直连配置", Active: true, Config: cfg, EffectiveCommands: cfg.RemoteCommands}, nil
	}
	return m.profileView(ctx, *row), nil
}

func (m *appEgressManager) UpdateActiveEgress(ctx context.Context, cfg egress.Config) (console.EgressProfileView, error) {
	if len(cfg.ExplicitCommands) > 0 {
		parsed, err := egress.ParseCommands(cfg.ExplicitCommands)
		if err != nil {
			return console.EgressProfileView{}, err
		}
		cfg.ExplicitCommands = parsed
	}
	row, err := m.app.board.ActiveEgressProfile(ctx)
	id, name := "egp_default", "默认配置"
	if err == nil && row != nil {
		id, name = row.ID, row.Name
	}
	raw, _ := json.Marshal(cfg)
	saved, err := m.app.board.SaveEgressProfile(ctx, board.EgressProfileRow{
		ID:         id,
		Name:       name,
		Active:     true,
		ConfigJSON: string(raw),
	})
	if err != nil {
		return console.EgressProfileView{}, err
	}
	_ = m.syncHubFromBoard(ctx)
	return m.profileView(ctx, saved), nil
}

func (m *appEgressManager) ListProfiles(ctx context.Context) ([]console.EgressProfileView, error) {
	rows, err := m.app.board.ListEgressProfiles(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]console.EgressProfileView, 0, len(rows))
	for _, r := range rows {
		out = append(out, m.profileView(ctx, r))
	}
	return out, nil
}

func (m *appEgressManager) SaveProfile(ctx context.Context, id string, in console.EgressProfileInput) (console.EgressProfileView, error) {
	if len(in.Config.ExplicitCommands) > 0 {
		parsed, err := egress.ParseCommands(in.Config.ExplicitCommands)
		if err != nil {
			return console.EgressProfileView{}, err
		}
		in.Config.ExplicitCommands = parsed
	}
	raw, _ := json.Marshal(in.Config)
	saved, err := m.app.board.SaveEgressProfile(ctx, board.EgressProfileRow{
		ID:         id,
		Name:       strings.TrimSpace(in.Name),
		Active:     in.Active,
		ConfigJSON: string(raw),
	})
	if err != nil {
		return console.EgressProfileView{}, err
	}
	_ = m.syncHubFromBoard(ctx)
	return m.profileView(ctx, saved), nil
}

func (m *appEgressManager) ActivateProfile(ctx context.Context, id string) (console.EgressProfileView, error) {
	row, err := m.app.board.ActivateEgressProfile(ctx, id)
	if err != nil {
		return console.EgressProfileView{}, err
	}
	_ = m.syncHubFromBoard(ctx)
	return m.profileView(ctx, *row), nil
}

func (m *appEgressManager) DeleteProfile(ctx context.Context, id string) error {
	if err := m.app.board.DeleteEgressProfile(ctx, id); err != nil {
		return err
	}
	_ = m.syncHubFromBoard(ctx)
	return nil
}

func (m *appEgressManager) ListCommandLists(ctx context.Context) ([]egress.CommandList, error) {
	return m.commandLists(ctx), nil
}

func (m *appEgressManager) SaveCommandList(ctx context.Context, id string, in console.CommandListInput) (egress.CommandList, error) {
	cmds, err := egress.ParseCommands(in.Commands)
	if err != nil {
		return egress.CommandList{}, err
	}
	saved, err := m.app.board.SaveEgressCommandList(ctx, board.EgressCommandListRow{
		ID:        id,
		Name:      strings.TrimSpace(in.Name),
		Commands:  cmds,
		IsDefault: in.IsDefault,
	})
	if err != nil {
		return egress.CommandList{}, err
	}
	_ = m.syncHubFromBoard(ctx)
	return egress.CommandList{
		ID:        saved.ID,
		Name:      saved.Name,
		Commands:  saved.Commands,
		IsDefault: saved.IsDefault,
	}, nil
}

func (m *appEgressManager) DeleteCommandList(ctx context.Context, id string) error {
	if err := m.app.board.DeleteEgressCommandList(ctx, id); err != nil {
		return err
	}
	_ = m.syncHubFromBoard(ctx)
	return nil
}
