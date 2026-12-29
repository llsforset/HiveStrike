// Package egress manages SSH jump-host tunnels (SOCKS5 + DNS relay) and
// selective remote command forwarding for BlackLance (adapted from ARTEX).
//
// Other processes on the host are never affected: every local listener binds
// strictly to 127.0.0.1 and is used only by BlackLance's own scoped proxies,
// LLM client, and forwarded tool wrappers.
package egress

import (
	"context"
	"strconv"
)

// Kind is one class of BlackLance outbound traffic.
type Kind string

const (
	KindLLM     Kind = "llm"
	KindHTTP    Kind = "http"
	KindShell   Kind = "shell"
	KindBrowser Kind = "browser"
	KindDNS     Kind = "dns"
)

// Kinds is the canonical display order for UI and tests.
var Kinds = []Kind{KindLLM, KindHTTP, KindShell, KindBrowser, KindDNS}

// Tool is an optional per-traffic-kind override. When On is false, that kind
// follows the session override or global egress switch.
type Tool struct {
	On       bool   `json:"on"`
	ServerID string `json:"server_id"`
	Port     int    `json:"port,omitempty"`
}

// Session is an optional per-task/session override.
type Session struct {
	Present    bool   `json:"present"`
	Enabled    bool   `json:"enabled"`
	ForwardSet bool   `json:"forward_set"`
	Forward    bool   `json:"forward"`
	ServerID   string `json:"server_id,omitempty"`
	Port       int    `json:"port,omitempty"`
}

// Config is one egress profile's routing and command-forwarding settings.
type Config struct {
	Enabled          bool          `json:"enabled"`
	ServerID         string        `json:"server_id"`
	LocalPort        int           `json:"local_port"`
	DNSPort          int           `json:"dns_port"`
	Tools            map[Kind]Tool `json:"tools,omitempty"`
	RemoteExec       bool          `json:"remote_exec"`
	RemoteCommands   []string      `json:"remote_commands,omitempty"`
	ExplicitCommands []string      `json:"explicit_commands,omitempty"`
	CommandListID    string        `json:"command_list_id,omitempty"`
}

// CommandList is one saved forwarding command preset.
type CommandList struct {
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	Commands  []string `json:"commands"`
	IsDefault bool     `json:"is_default"`
}

// EffectiveCommands picks the active command list for forwarding.
// Explicit commands win; otherwise the selected list ID, else the default list.
func EffectiveCommands(explicit []string, listID string, lists []CommandList) []string {
	if len(explicit) > 0 {
		return append([]string(nil), explicit...)
	}
	if listID != "" {
		for _, list := range lists {
			if list.ID == listID {
				return append([]string(nil), list.Commands...)
			}
		}
	}
	for _, list := range lists {
		if list.IsDefault {
			return append([]string(nil), list.Commands...)
		}
	}
	return nil
}

// Decision is the resolved routing policy for one outbound connection.
type Decision struct {
	UseProxy  bool
	ServerID  string
	LocalPort int
	DNSPort   int
	Via       string // "tool", "session", "global", or "direct"
}

// Resolve applies tool override, then session override, then global switch.
func Resolve(cfg Config, kind Kind, session Session) Decision {
	cfg = normalize(cfg)
	base := Decision{LocalPort: cfg.LocalPort, DNSPort: cfg.DNSPort, Via: "direct"}

	if tool, ok := cfg.Tools[kind]; ok && tool.On {
		// Empty ServerID pins this kind directly to the local host.
		if tool.ServerID == "" {
			base.Via = "tool"
			return base
		}
		base.UseProxy = true
		base.ServerID = tool.ServerID
		base.Via = "tool"
		return base
	}
	if session.Present {
		if !session.Enabled {
			return base
		}
		id := session.ServerID
		if id == "" {
			id = cfg.ServerID
		}
		if id != "" {
			base.UseProxy = true
			base.ServerID = id
			base.Via = "session"
			return base
		}
		return base
	}
	if cfg.Enabled && cfg.ServerID != "" {
		base.UseProxy = true
		base.ServerID = cfg.ServerID
		base.Via = "global"
	}
	return base
}

func normalize(cfg Config) Config {
	if cfg.LocalPort < 0 || cfg.LocalPort > 65535 {
		cfg.LocalPort = 0
	}
	if cfg.DNSPort < 0 || cfg.DNSPort > 65535 {
		cfg.DNSPort = 0
	}
	return cfg
}

// Loopback returns 127.0.0.1:<port> (port 0 asks the OS for an ephemeral port).
func Loopback(port int) string {
	return "127.0.0.1:" + strconv.Itoa(port)
}

// ValidPort reports whether port is a valid TCP/UDP port (or 0 for ephemeral).
func ValidPort(port int) bool {
	return port >= 0 && port <= 65535
}

type sessionKey struct{}

// WithSession attaches a session/task key to ctx.
func WithSession(ctx context.Context, session string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, sessionKey{}, session)
}

// SessionFrom extracts the session key stored by WithSession.
func SessionFrom(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	s, _ := ctx.Value(sessionKey{}).(string)
	return s
}
