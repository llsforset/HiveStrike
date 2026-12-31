package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/llsforset/blacklance/internal/llm"
	"github.com/llsforset/blacklance/internal/rtk"
	"github.com/llsforset/blacklance/internal/runtime"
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

type discoverCall struct {
	done chan struct{}
	defs []llm.ToolDef
	err  error
}

type startCall struct {
	done chan struct{}
	err  error
}

type Manager struct {
	specs          map[string]ServerSpec
	mu             sync.Mutex
	clients        map[string]*managedClient
	starting       map[string]*startCall
	chalGen        map[string]uint64
	listCache      map[string]string
	schemaCache    map[string][]llm.ToolDef
	discovering    map[string]*discoverCall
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
		starting:       make(map[string]*startCall),
		chalGen:        make(map[string]uint64),
		listCache:      make(map[string]string),
		schemaCache:    make(map[string][]llm.ToolDef),
		discovering:    make(map[string]*discoverCall),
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
	// Isolate every MCP server per challenge when challengeID is present so one
	// challenge's cancellation, idle timeout, workspace path, or restart never
	// interferes with another challenge.
	if challengeID != "" {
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
// count so the idle reaper never closes an active RPC mid-call. Subprocess
// startup runs outside m.mu with per-key singleflight so slow forks never block
// unrelated challenges and concurrent callers never spawn duplicate servers.
func (m *Manager) acquire(ctx context.Context, challengeID, name, workDir, proxyURL string) (*StdioClient, string, func(), error) {
	key := clientKey(challengeID, name)
	for {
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
		if sc, inFlight := m.starting[key]; inFlight {
			m.mu.Unlock()
			select {
			case <-sc.done:
				if sc.err != nil {
					return nil, key, nil, sc.err
				}
				continue
			case <-ctx.Done():
				return nil, key, nil, ctx.Err()
			}
		}
		spec, ok := m.specs[name]
		if !ok {
			m.mu.Unlock()
			return nil, key, nil, fmt.Errorf("unknown mcp server %q", name)
		}
		// Run per-challenge MCP servers directly inside the operator-owned challenge
		// workspace so relative paths and caches (e.g. .web_surface.json) land in
		// workDir rather than root-owned /app.
		if workDir != "" && key != name {
			spec.WorkDir = workDir
		}
		// Only network-capable MCP servers receive the configured egress proxy URL.
		if name == "browser-mcp" && proxyURL != "" {
			spec.ProxyURL = proxyURL
		}
		if m.starting == nil {
			m.starting = make(map[string]*startCall)
		}
		sc := &startCall{done: make(chan struct{})}
		m.starting[key] = sc
		var gen uint64
		if challengeID != "" {
			gen = m.chalGen[challengeID]
		}
		m.mu.Unlock()

		c, err := StartStdio(spec)

		m.mu.Lock()
		delete(m.starting, key)
		if err != nil {
			m.mu.Unlock()
			sc.err = err
			close(sc.done)
			return nil, key, nil, err
		}
		if m.closed {
			m.mu.Unlock()
			_ = c.Close()
			sc.err = fmt.Errorf("mcp manager closed")
			close(sc.done)
			return nil, key, nil, sc.err
		}
		if challengeID != "" && m.chalGen[challengeID] != gen {
			m.mu.Unlock()
			_ = c.Close()
			sc.err = fmt.Errorf("mcp challenge %s closed during startup", challengeID)
			close(sc.done)
			return nil, key, nil, sc.err
		}
		m.clients[key] = &managedClient{
			client:   c,
			server:   name,
			lastUsed: time.Now(),
			inFlight: 1,
		}
		m.ensureReaperLocked()
		m.mu.Unlock()
		close(sc.done)
		return c, key, m.releaseFn(key, c), nil
	}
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
	if m.chalGen == nil {
		m.chalGen = make(map[string]uint64)
	}
	m.chalGen[challengeID]++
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

// DeferredToolsInDir exposes lazy-loaded MCP server discovery & invocation tools
// for the servers listed in allow (or all servers when allow is empty), with an
// explicit per-challenge workspace directory and optional egress proxy URL.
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

// discoverToolDefs performs a one-time short-lived tools/list handshake for a
// server, caches its ToolDefs, and immediately terminates the discovery process
// so zero Chromium/angr/gdb processes sit idle in RAM.
func (m *Manager) discoverToolDefs(ctx context.Context, name string) ([]llm.ToolDef, error) {
	m.mu.Lock()
	if cached, ok := m.schemaCache[name]; ok {
		m.mu.Unlock()
		return cached, nil
	}
	if m.closed {
		m.mu.Unlock()
		return nil, fmt.Errorf("mcp manager closed")
	}
	spec, ok := m.specs[name]
	if !ok {
		m.mu.Unlock()
		return nil, fmt.Errorf("unknown mcp server %q", name)
	}
	if call, inFlight := m.discovering[name]; inFlight {
		m.mu.Unlock()
		select {
		case <-call.done:
			return call.defs, call.err
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if m.discovering == nil {
		m.discovering = make(map[string]*discoverCall)
	}
	call := &discoverCall{done: make(chan struct{})}
	m.discovering[name] = call
	m.mu.Unlock()

	defs, err := m.runDiscoverToolDefs(name, spec)
	call.defs = defs
	call.err = err

	m.mu.Lock()
	if err == nil {
		if m.schemaCache == nil {
			m.schemaCache = make(map[string][]llm.ToolDef)
		}
		m.schemaCache[name] = defs
	}
	delete(m.discovering, name)
	m.mu.Unlock()
	close(call.done)
	return defs, err
}

func (m *Manager) runDiscoverToolDefs(name string, spec ServerSpec) ([]llm.ToolDef, error) {
	cl, err := StartStdio(spec)
	if err != nil {
		return nil, err
	}
	defer func() { _ = cl.Close() }()
	dctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	raw, err := cl.RPC(dctx, "tools/list", map[string]any{})
	if err != nil {
		return nil, err
	}
	var payload struct {
		Tools []struct {
			Name        string         `json:"name"`
			Description string         `json:"description"`
			InputSchema map[string]any `json:"inputSchema"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, err
	}
	defs := make([]llm.ToolDef, 0, len(payload.Tools))
	for _, t := range payload.Tools {
		if strings.TrimSpace(t.Name) == "" {
			continue
		}
		params := t.InputSchema
		if params == nil {
			params = map[string]any{"type": "object", "properties": map[string]any{}}
		}
		defs = append(defs, llm.ToolDef{
			Name:        strings.TrimSpace(t.Name),
			Description: strings.TrimSpace(t.Description),
			Parameters:  params,
		})
	}
	if len(defs) == 0 {
		return nil, fmt.Errorf("mcp server %q returned 0 tools", name)
	}
	return defs, nil
}

// DirectToolsInDir exposes all tools of the allowed MCP servers directly as
// first-class native tools (zero two-step discovery friction, deterministic
// sorted order for KV-cache prefix stability) while keeping actual server
// processes lazily spawned on first Execute() call. Any server whose schema
// discovery fails falls back gracefully to DeferredToolsInDir.
func (m *Manager) DirectToolsInDir(allow []string, filter *rtk.Filter, challengeID, workDir, proxyURL string, onFlags runtime.FlagsFunc) []runtime.Tool {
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
	var direct []runtime.Tool
	var fallback []string
	usedNames := map[string]bool{}
	for _, srv := range names {
		defs, err := m.discoverToolDefs(context.Background(), srv)
		if err != nil {
			fallback = append(fallback, srv)
			continue
		}
		for _, td := range defs {
			exposed := td.Name
			if usedNames[exposed] {
				exposed = strings.ReplaceAll(srv, "-", "_") + "_" + td.Name
			}
			usedNames[exposed] = true
			desc := td.Description
			prefix := "[MCP:" + srv + "] "
			if !strings.HasPrefix(desc, prefix) {
				desc = prefix + desc
			}
			direct = append(direct, &directMCPTool{
				mgr:         m,
				server:      srv,
				origName:    td.Name,
				def:         llm.ToolDef{Name: exposed, Description: desc, Parameters: td.Parameters},
				filter:      filter,
				challengeID: challengeID,
				workDir:     workDir,
				proxyURL:    proxyURL,
				onFlags:     onFlags,
			})
		}
	}
	sort.Slice(direct, func(i, j int) bool {
		return direct[i].Def().Name < direct[j].Def().Name
	})
	if len(fallback) > 0 {
		direct = append(direct, m.DeferredToolsInDir(fallback, filter, challengeID, workDir, proxyURL, onFlags)...)
	}
	return direct
}

var readOnlyMCPTools = map[string]bool{
	"find_routes":             true,
	"scan_sinks":              true,
	"trace_symbol":            true,
	"inspect_binary":          true,
	"disasm_function":         true,
	"cyclic_find_offset":      true,
	"re_list_functions":       true,
	"re_decompile":            true,
	"re_read_bytes":           true,
	"re_strings_and_sections": true,
	"browser_network_log":     true,
	"list_strategies":         true,
}

type directMCPTool struct {
	mgr         *Manager
	server      string
	origName    string
	def         llm.ToolDef
	filter      *rtk.Filter
	challengeID string
	workDir     string
	proxyURL    string
	onFlags     runtime.FlagsFunc
}

func (t *directMCPTool) Def() llm.ToolDef { return t.def }
func (t *directMCPTool) IsReadOnly() bool { return readOnlyMCPTools[t.origName] }

func (t *directMCPTool) Execute(ctx context.Context, argsJSON string) (string, error) {
	args := map[string]any{}
	if strings.TrimSpace(argsJSON) != "" {
		if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
			return fmt.Sprintf("invalid %s arguments: %v", t.def.Name, err), nil
		}
	}
	c, key, release, err := t.mgr.acquire(ctx, t.challengeID, t.server, t.workDir, t.proxyURL)
	if err != nil {
		return err.Error(), nil
	}
	raw, err := c.RPC(ctx, "tools/call", map[string]any{"name": t.origName, "arguments": args})
	release()
	if err != nil {
		if !isRPCWaitErr(err) {
			t.mgr.drop(key, c)
		}
		return err.Error(), nil
	}
	if t.filter == nil || t.challengeID == "" {
		return string(raw), nil
	}
	fRes, err := t.filter.Process(ctx, t.challengeID, "mcp:"+t.server+":"+t.origName, t.origName, string(raw))
	if err != nil {
		return err.Error(), nil
	}
	if len(fRes.DetectedFlags) > 0 && t.onFlags != nil {
		t.onFlags(fRes.DetectedFlags, fRes.ArtifactID, t.origName)
	}
	return fRes.WrappedForLLM, nil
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
	c, key, release, err := s.mgr.acquire(ctx, s.challengeID, in.Server, s.workDir, s.proxyURL)
	if err != nil {
		return err.Error(), nil
	}
	res, err := c.RPC(ctx, "tools/list", map[string]any{})
	release()
	if err != nil {
		if !isRPCWaitErr(err) {
			s.mgr.drop(key, c)
		}
		return err.Error(), nil
	}
	wrapped, _ := rtk.WrapUntrusted("mcp:list:"+in.Server, string(res))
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
	c, key, release, err := t.mgr.acquire(ctx, t.challengeID, in.Server, t.workDir, t.proxyURL)
	if err != nil {
		return err.Error(), nil
	}
	raw, err := c.RPC(ctx, "tools/call", map[string]any{"name": in.Tool, "arguments": in.Arguments})
	release()
	if err != nil {
		if !isRPCWaitErr(err) {
			t.mgr.drop(key, c)
		}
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
