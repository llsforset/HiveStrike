package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/llsforset/HiveStrike/internal/firewall"
	"github.com/llsforset/HiveStrike/internal/llm"
	"github.com/llsforset/HiveStrike/internal/rtk"
	"github.com/llsforset/HiveStrike/internal/runtime"
)

const (
	defaultServerIdleTTL = 10 * time.Minute
	browserServerIdleTTL = 3 * time.Minute
)

type managedClient struct {
	client   *StdioClient
	server   string
	lastUsed time.Time
	inFlight int
}

type Manager struct {
	specs          map[string]ServerSpec
	mu             sync.Mutex
	clients        map[string]*managedClient
	listCache      map[string]string
	defaultIdleTTL time.Duration
	browserIdleTTL time.Duration
	closed         bool
	reaperStarted  bool
	stopReap       chan struct{}
	reapWG         sync.WaitGroup
}

func NewManager(specs map[string]ServerSpec) *Manager {
	return &Manager{
		specs:          specs,
		clients:        make(map[string]*managedClient),
		listCache:      make(map[string]string),
		defaultIdleTTL: defaultServerIdleTTL,
		browserIdleTTL: browserServerIdleTTL,
		stopReap:       make(chan struct{}),
	}
}

// SetIdleTTL overrides idle eviction windows (0 disables idle reaping for that
// class). Call before starting servers (primarily used by tests).
func (m *Manager) SetIdleTTL(defaultTTL, browserTTL time.Duration) {
	m.mu.Lock()
	m.defaultIdleTTL = defaultTTL
	m.browserIdleTTL = browserTTL
	m.mu.Unlock()
}

func clientKey(challengeID, name string) string {
	// Isolate stateful per-challenge MCP servers so one operator's cancellation
	// or completion never wipes another challenge's session or leaks proxy scope.
	if challengeID != "" && (name == "gdb-mcp" || name == "re-mcp" || name == "redteam-mcp" || name == "browser-mcp") {
		return challengeID + ":" + name
	}
	return name
}

func (m *Manager) idleTTLForLocked(server string) time.Duration {
	if server == "browser-mcp" {
		return m.browserIdleTTL
	}
	return m.defaultIdleTTL
}

func (m *Manager) ensureReaperLocked() {
	if m.reaperStarted || m.closed {
		return
	}
	if m.defaultIdleTTL <= 0 && m.browserIdleTTL <= 0 {
		return
	}
	interval := 30 * time.Second
	for _, d := range []time.Duration{m.defaultIdleTTL, m.browserIdleTTL} {
		if d > 0 && d/2 < interval {
			interval = d / 2
		}
	}
	if interval < 10*time.Millisecond {
		interval = 10 * time.Millisecond
	}
	m.reaperStarted = true
	m.reapWG.Add(1)
	go func() {
		defer m.reapWG.Done()
		t := time.NewTicker(interval)
		defer t.Stop()
		for {
			select {
			case <-m.stopReap:
				return
			case now := <-t.C:
				m.reapIdle(now)
			}
		}
	}()
}

func (m *Manager) reapIdle(now time.Time) {
	var expired []*StdioClient
	m.mu.Lock()
	for k, mc := range m.clients {
		if mc.client.Exited() {
			delete(m.clients, k)
			continue
		}
		if mc.inFlight > 0 {
			continue
		}
		ttl := m.idleTTLForLocked(mc.server)
		if ttl > 0 && now.Sub(mc.lastUsed) >= ttl {
			expired = append(expired, mc.client)
			delete(m.clients, k)
		}
	}
	m.mu.Unlock()
	for _, c := range expired {
		_ = c.Close()
	}
}

func (m *Manager) drop(key string, expected *StdioClient) {
	m.mu.Lock()
	mc := m.clients[key]
	if mc == nil || (expected != nil && mc.client != expected) {
		m.mu.Unlock()
		return
	}
	delete(m.clients, key)
	m.mu.Unlock()
	_ = mc.client.Close()
}

// acquire gets or lazily starts the MCP server and increments its in-flight
// count so the idle reaper never closes an active RPC mid-call.
func (m *Manager) acquire(challengeID, name, workDir, proxyURL string) (*StdioClient, string, func(), error) {
	key := clientKey(challengeID, name)
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil, key, nil, fmt.Errorf("mcp manager closed")
	}
	if mc, ok := m.clients[key]; ok {
		if mc.client.Exited() {
			delete(m.clients, key)
		} else {
			mc.inFlight++
			mc.lastUsed = time.Now()
			c := mc.client
			m.mu.Unlock()
			return c, key, m.releaseFn(key, c), nil
		}
	}
	spec, ok := m.specs[name]
	if !ok {
		m.mu.Unlock()
		return nil, key, nil, fmt.Errorf("unknown mcp server %q", name)
	}
	// Run per-challenge MCP servers directly inside the bee-owned challenge
	// workspace so relative paths and caches (e.g. .web_surface.json) land in
	// workDir rather than root-owned /app.
	if workDir != "" && key != name {
		spec.WorkDir = workDir
	}
	// Only network-capable MCP servers receive the per-challenge ScopeProxy URL.
	if name == "browser-mcp" && proxyURL != "" {
		spec.ProxyURL = proxyURL
	}
	c, err := StartStdio(spec)
	if err != nil {
		m.mu.Unlock()
		return nil, key, nil, err
	}
	m.clients[key] = &managedClient{
		client:   c,
		server:   name,
		lastUsed: time.Now(),
		inFlight: 1,
	}
	m.ensureReaperLocked()
	m.mu.Unlock()
	return c, key, m.releaseFn(key, c), nil
}

func (m *Manager) releaseFn(key string, c *StdioClient) func() {
	var once sync.Once
	return func() {
		once.Do(func() {
			m.mu.Lock()
			if mc, ok := m.clients[key]; ok && mc.client == c {
				if mc.inFlight > 0 {
					mc.inFlight--
				}
				mc.lastUsed = time.Now()
			}
			m.mu.Unlock()
		})
	}
}

// CloseChallenge terminates all per-challenge MCP server instances (including
// browser-mcp, gdb-mcp, re-mcp, and redteam-mcp) so RAM and PIDs are released
// immediately when a challenge finishes, parks, or resets.
func (m *Manager) CloseChallenge(challengeID string) {
	if m == nil || challengeID == "" {
		return
	}
	prefix := challengeID + ":"
	var closing []*StdioClient
	m.mu.Lock()
	for k, mc := range m.clients {
		if strings.HasPrefix(k, prefix) {
			closing = append(closing, mc.client)
			delete(m.clients, k)
		}
	}
	m.mu.Unlock()
	for _, c := range closing {
		_ = c.Close()
	}
}

// ActiveCount reports how many live MCP server processes are currently held.
func (m *Manager) ActiveCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for k, mc := range m.clients {
		if mc.client.Exited() {
			delete(m.clients, k)
			continue
		}
		n++
	}
	return n
}

func (m *Manager) Close() {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	m.closed = true
	close(m.stopReap)
	closing := make([]*StdioClient, 0, len(m.clients))
	for k, mc := range m.clients {
		closing = append(closing, mc.client)
		delete(m.clients, k)
	}
	m.mu.Unlock()
	m.reapWG.Wait()
	for _, c := range closing {
		_ = c.Close()
	}
}

func (m *Manager) DeferredTools(filter *rtk.Filter, challengeID string, onFlags runtime.FlagsFunc) []runtime.Tool {
	return m.DeferredToolsFor(nil, filter, challengeID, onFlags)
}

// DeferredToolsFor exposes only the MCP servers listed in allow (or all servers
// when allow is empty), sorted deterministically for prompt-prefix caching.
func (m *Manager) DeferredToolsFor(allow []string, filter *rtk.Filter, challengeID string, onFlags runtime.FlagsFunc) []runtime.Tool {
	return m.DeferredToolsWithProxy(allow, filter, challengeID, "", onFlags)
}

// DeferredToolsWithProxy is DeferredToolsFor with a challenge-scoped ScopeProxy
// URL passed strictly to network-capable MCP servers (browser-mcp).
func (m *Manager) DeferredToolsWithProxy(allow []string, filter *rtk.Filter, challengeID, proxyURL string, onFlags runtime.FlagsFunc) []runtime.Tool {
	return m.DeferredToolsInDir(allow, filter, challengeID, "", proxyURL, onFlags)
}

// DeferredToolsInDir is DeferredToolsWithProxy with an explicit per-challenge
// workspace directory set as the working directory of per-challenge MCP servers.
func (m *Manager) DeferredToolsInDir(allow []string, filter *rtk.Filter, challengeID, workDir, proxyURL string, onFlags runtime.FlagsFunc) []runtime.Tool {
	var allowSet map[string]bool
	if len(allow) > 0 {
		allowSet = make(map[string]bool, len(allow))
		for _, a := range allow {
			allowSet[a] = true
		}
	}
	names := make([]string, 0, len(m.specs))
	for k := range m.specs {
		if allowSet != nil && !allowSet[k] {
			continue
		}
		names = append(names, k)
	}
	if len(names) == 0 && len(m.specs) > 0 && allowSet != nil {
		return nil
	}
	sort.Strings(names)
	return []runtime.Tool{
		&searchTool{mgr: m, serverNames: names, challengeID: challengeID, workDir: workDir, proxyURL: proxyURL},
		&callTool{mgr: m, filter: filter, challengeID: challengeID, workDir: workDir, proxyURL: proxyURL, onFlags: onFlags, allow: allowSet},
	}
}

type searchTool struct {
	mgr         *Manager
	serverNames []string
	challengeID string
	workDir     string
	proxyURL    string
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
	s.mgr.mu.Lock()
	cached, ok := s.mgr.listCache[in.Server]
	s.mgr.mu.Unlock()
	if ok {
		return cached, nil
	}
	c, key, release, err := s.mgr.acquire(s.challengeID, in.Server, s.workDir, s.proxyURL)
	if err != nil {
		return err.Error(), nil
	}
	res, err := c.RPC(ctx, "tools/list", map[string]any{})
	release()
	if err != nil {
		s.mgr.drop(key, c)
		return err.Error(), nil
	}
	wrapped, _ := firewall.WrapUntrusted("mcp:list:"+in.Server, string(res))
	s.mgr.mu.Lock()
	s.mgr.listCache[in.Server] = wrapped
	s.mgr.mu.Unlock()
	return wrapped, nil
}

type callTool struct {
	mgr         *Manager
	filter      *rtk.Filter
	challengeID string
	workDir     string
	proxyURL    string
	onFlags     runtime.FlagsFunc
	allow       map[string]bool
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
	if t.allow != nil && !t.allow[in.Server] {
		return fmt.Sprintf("mcp server %q is not assigned to this operator profile", in.Server), nil
	}
	c, key, release, err := t.mgr.acquire(t.challengeID, in.Server, t.workDir, t.proxyURL)
	if err != nil {
		return err.Error(), nil
	}
	raw, err := c.RPC(ctx, "tools/call", map[string]any{"name": in.Tool, "arguments": in.Arguments})
	release()
	if err != nil {
		t.mgr.drop(key, c)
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
