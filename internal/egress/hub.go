package egress

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/crypto/ssh"
)

// Hub manages egress routing decisions, lazy SSH jump-host tunnels, and
// remote command execution.
type Hub struct {
	mu       sync.Mutex
	cfg      Config
	lookup   func(id string) (Target, error)
	live     map[string]*tunnel
	stateDir string
	bin      string
}

type tunnel struct {
	client *ssh.Client
	host   string
	dead   atomic.Bool
	once   sync.Once
}

// NewHub builds a Hub. lookup loads a jump host by ID with decrypted credentials.
func NewHub(stateDir string, lookup func(id string) (Target, error)) *Hub {
	return &Hub{
		lookup:   lookup,
		live:     map[string]*tunnel{},
		cfg:      normalize(Config{}),
		stateDir: stateDir,
	}
}

// SetConfig atomically replaces the active egress configuration snapshot.
func (h *Hub) SetConfig(cfg Config) {
	h.mu.Lock()
	h.cfg = normalize(cfg)
	h.mu.Unlock()
}

// SetRuntime records the blacklance binary path used by forwarded wrappers.
func (h *Hub) SetRuntime(bin string) {
	h.mu.Lock()
	h.bin = bin
	h.mu.Unlock()
}

// CommandDir is where forwarded command wrappers are installed.
func (h *Hub) CommandDir() string {
	return filepath.Join(h.stateDir, "egress-bin", "cmds")
}

// Decide evaluates the routing policy for kind without dialing.
func (h *Hub) Decide(kind Kind, _ string) Decision {
	h.mu.Lock()
	cfg := h.cfg
	h.mu.Unlock()
	return Resolve(cfg, kind, Session{})
}

// ForwardPlan decides whether listed shell commands forward to the jump host.
func (h *Hub) ForwardPlan(_ string) ForwardPlan {
	h.mu.Lock()
	cfg := h.cfg
	plan := ForwardPlan{
		Bin:  h.bin,
		Data: h.stateDir,
		Cmds: filepath.Join(h.stateDir, "egress-bin", "cmds"),
	}
	h.mu.Unlock()
	if !cfg.RemoteExec || cfg.ServerID == "" || len(cfg.RemoteCommands) == 0 {
		return plan
	}
	plan.On = true
	plan.ServerID = cfg.ServerID
	plan.Commands = append([]string(nil), cfg.RemoteCommands...)
	return plan
}

// DialContext dials (network, addr) directly over the jump host's SSH tunnel
// when kind routes through a jump host. Returns (nil, nil) when policy says
// direct so the caller uses its normal local dialer; returns an error (never
// silently falling back to direct) when proxy is enabled but unreachable.
func (h *Hub) DialContext(ctx context.Context, kind Kind, sessionKey, network, addr string) (net.Conn, error) {
	d := h.Decide(kind, sessionKey)
	if !d.UseProxy {
		return nil, nil
	}
	t, err := h.ensure(d)
	if err != nil {
		return nil, fmt.Errorf("egress jump host %s: %w", d.ServerID, err)
	}
	type dialRes struct {
		c   net.Conn
		err error
	}
	ch := make(chan dialRes, 1)
	go func() {
		c, derr := t.client.Dial(network, addr)
		if sshTransportDead(derr) {
			h.drop(d.ServerID, t)
		}
		ch <- dialRes{c, derr}
	}()
	select {
	case <-ctx.Done():
		go func() {
			if r := <-ch; r.c != nil {
				_ = r.c.Close()
			}
		}()
		return nil, ctx.Err()
	case r := <-ch:
		return r.c, r.err
	}
}

// Exec runs argv on the jump host over its open SSH connection, reconnecting
// once if the transport died.
func (h *Hub) Exec(serverID, workdir string, argv []string, out, errOut io.Writer) (int, error) {
	if serverID == "" {
		return 1, fmt.Errorf("missing jump host")
	}
	if len(argv) == 0 {
		return 1, fmt.Errorf("missing command")
	}
	run := func() (int, *tunnel, error) {
		client, t, err := h.clientFor(serverID)
		if err != nil {
			return 1, t, err
		}
		code, err := RunRemote(client, workdir, argv, nil, out, errOut)
		return code, t, err
	}
	code, t, err := run()
	if err != nil && sshTransportDead(err) {
		h.drop(serverID, t)
		code, _, err = run()
	}
	return code, err
}

// DropServer closes any cached SSH tunnel for serverID (e.g. after editing or
// deleting a jump host).
func (h *Hub) DropServer(serverID string) {
	h.mu.Lock()
	t := h.live[serverID]
	delete(h.live, serverID)
	h.mu.Unlock()
	if t != nil {
		t.close()
	}
}

// ActiveTunnels reports live SSH jump-host endpoints by server ID for status UI.
func (h *Hub) ActiveTunnels() map[string]string {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make(map[string]string, len(h.live))
	for id, t := range h.live {
		if t != nil && !t.dead.Load() {
			out[id] = "ssh://" + t.host
		}
	}
	return out
}

// Close shuts down every open SSH tunnel and loopback listener.
func (h *Hub) Close() {
	h.mu.Lock()
	defer h.mu.Unlock()
	for id, t := range h.live {
		t.close()
		delete(h.live, id)
	}
}

func (h *Hub) clientFor(serverID string) (*ssh.Client, *tunnel, error) {
	h.mu.Lock()
	cfg := h.cfg
	h.mu.Unlock()
	d := Decision{
		UseProxy:  true,
		ServerID:  serverID,
		LocalPort: cfg.LocalPort,
		DNSPort:   cfg.DNSPort,
	}
	if serverID != cfg.ServerID {
		d.LocalPort = 0
		d.DNSPort = 0
	}
	t, err := h.ensure(d)
	if err != nil {
		return nil, nil, err
	}
	if t.client == nil || t.dead.Load() {
		return nil, t, fmt.Errorf("jump host connection is down")
	}
	return t.client, t, nil
}

func (h *Hub) ensure(d Decision) (*tunnel, error) {
	h.mu.Lock()
	if t, ok := h.live[d.ServerID]; ok {
		if !t.dead.Load() {
			h.mu.Unlock()
			return t, nil
		}
		delete(h.live, d.ServerID)
		h.mu.Unlock()
		t.close()
		h.mu.Lock()
	}
	lookup := h.lookup
	h.mu.Unlock()

	if lookup == nil {
		return nil, fmt.Errorf("no server lookup")
	}
	target, err := lookup(d.ServerID)
	if err != nil {
		return nil, err
	}
	client, err := DialSSH(target)
	if err != nil {
		return nil, err
	}
	port := target.Port
	if port <= 0 {
		port = 22
	}
	t := &tunnel{
		client: client,
		host:   fmt.Sprintf("%s:%d", target.Host, port),
	}

	h.mu.Lock()
	if old, ok := h.live[d.ServerID]; ok && !old.dead.Load() {
		h.mu.Unlock()
		t.close()
		return old, nil
	}
	h.live[d.ServerID] = t
	h.mu.Unlock()
	go h.keepalive(d.ServerID, t)
	return t, nil
}

func (h *Hub) keepalive(id string, t *tunnel) {
	tick := time.NewTicker(25 * time.Second)
	defer tick.Stop()
	for range tick.C {
		if t.dead.Load() || t.client == nil {
			return
		}
		_, _, err := t.client.SendRequest("keepalive@openssh.com", true, nil)
		if err != nil {
			h.drop(id, t)
			return
		}
	}
}

func (h *Hub) drop(id string, t *tunnel) {
	if t == nil {
		return
	}
	h.mu.Lock()
	if cur, ok := h.live[id]; ok && cur == t {
		delete(h.live, id)
	}
	h.mu.Unlock()
	t.close()
}

func sshTransportDead(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, io.EOF) || errors.Is(err, net.ErrClosed) {
		return true
	}
	msg := err.Error()
	if strings.Contains(msg, "connect failed") {
		return false
	}
	return strings.Contains(msg, "use of closed") ||
		strings.Contains(msg, "connection reset") ||
		strings.Contains(msg, "broken pipe")
}

func (t *tunnel) close() {
	if t == nil {
		return
	}
	t.once.Do(func() {
		t.dead.Store(true)
		if t.client != nil {
			_ = t.client.Close()
		}
	})
}
