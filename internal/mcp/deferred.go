package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"

	"github.com/llsforset/HiveStrike/internal/llm"
	"github.com/llsforset/HiveStrike/internal/rtk"
	"github.com/llsforset/HiveStrike/internal/runtime"
)

type Manager struct {
	specs   map[string]ServerSpec
	mu      sync.Mutex
	clients map[string]*StdioClient
}

func NewManager(specs map[string]ServerSpec) *Manager {
	return &Manager{specs: specs, clients: make(map[string]*StdioClient)}
}

func (m *Manager) drop(name string) {
	m.mu.Lock()
	c := m.clients[name]
	delete(m.clients, name)
	m.mu.Unlock()
	if c != nil {
		_ = c.Close()
	}
}

func (m *Manager) getOrStart(name string) (*StdioClient, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if c, ok := m.clients[name]; ok {
		if c.cmd.ProcessState != nil && c.cmd.ProcessState.Exited() {
			delete(m.clients, name)
		} else {
			return c, nil
		}
	}
	spec, ok := m.specs[name]
	if !ok {
		return nil, fmt.Errorf("unknown mcp server %q", name)
	}
	c, err := StartStdio(spec)
	if err != nil {
		return nil, err
	}
	m.clients[name] = c
	return c, nil
}

func (m *Manager) Close() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for k, c := range m.clients {
		_ = c.Close()
		delete(m.clients, k)
	}
}

func (m *Manager) DeferredTools(filter *rtk.Filter, challengeID string, onFlags runtime.FlagsFunc) []runtime.Tool {
	names := make([]string, 0, len(m.specs))
	for k := range m.specs {
		names = append(names, k)
	}
	return []runtime.Tool{
		&searchTool{mgr: m, serverNames: names},
		&callTool{mgr: m, filter: filter, challengeID: challengeID, onFlags: onFlags},
	}
}

type searchTool struct {
	mgr         *Manager
	serverNames []string
}

func (s *searchTool) Def() llm.ToolDef {
	return llm.ToolDef{
		Name:        "search_mcp_tools",
		Description: "Discover specialized track tools on demand (available servers: " + strings.Join(s.serverNames, ", ") + ").",
		Parameters: map[string]any{
			"type":       "object",
			"properties": map[string]any{"server": map[string]any{"type": "string"}},
			"required":   []string{"server"},
		},
	}
}

func (s *searchTool) IsReadOnly() bool { return true }

func (s *searchTool) Execute(ctx context.Context, argsJSON string) (string, error) {
	var in struct {
		Server string `json:"server"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &in); err != nil {
		return "", err
	}
	c, err := s.mgr.getOrStart(in.Server)
	if err != nil {
		return err.Error(), nil
	}
	res, err := c.RPC(ctx, "tools/list", map[string]any{})
	if err != nil {
		s.mgr.drop(in.Server)
		return err.Error(), nil
	}
	return string(res), nil
}

type callTool struct {
	mgr         *Manager
	filter      *rtk.Filter
	challengeID string
	onFlags     runtime.FlagsFunc
}

func (t *callTool) Def() llm.ToolDef {
	return llm.ToolDef{
		Name:        "call_mcp_tool",
		Description: "Invoke a specialized MCP tool discovered via search_mcp_tools.",
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"server":    map[string]any{"type": "string"},
				"tool":      map[string]any{"type": "string"},
				"arguments": map[string]any{"type": "object"},
			},
			"required": []string{"server", "tool", "arguments"},
		},
	}
}

func (t *callTool) IsReadOnly() bool { return false }

func (t *callTool) Execute(ctx context.Context, argsJSON string) (string, error) {
	var in struct {
		Server    string         `json:"server"`
		Tool      string         `json:"tool"`
		Arguments map[string]any `json:"arguments"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &in); err != nil {
		return "", err
	}
	c, err := t.mgr.getOrStart(in.Server)
	if err != nil {
		return err.Error(), nil
	}
	raw, err := c.RPC(ctx, "tools/call", map[string]any{"name": in.Tool, "arguments": in.Arguments})
	if err != nil {
		t.mgr.drop(in.Server)
		return err.Error(), nil
	}
	if t.filter == nil || t.challengeID == "" {
		return string(raw), nil
	}
	fRes, err := t.filter.Process(ctx, t.challengeID, "mcp:"+in.Server+":"+in.Tool, in.Tool, string(raw))
	if err != nil {
		return err.Error(), nil
	}
	if len(fRes.DetectedFlags) > 0 && t.onFlags != nil {
		t.onFlags(fRes.DetectedFlags, fRes.ArtifactID, in.Tool)
	}
	return fRes.WrappedForLLM, nil
}
