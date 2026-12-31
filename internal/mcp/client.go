package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/llsforset/blacklance/internal/runtime"
)

// rpcWaitError wraps a context cancellation or deadline that fired while
// waiting to acquire the server's RPC turn — before any request was sent to
// the subprocess — so callers know NOT to kill a healthy server actively
// serving a peer operator.
type rpcWaitError struct{ err error }

func (e rpcWaitError) Error() string {
	return fmt.Sprintf("mcp rpc cancelled while waiting for server slot: %v", e.err)
}
func (e rpcWaitError) Unwrap() error { return e.err }

func isRPCWaitErr(err error) bool {
	var we rpcWaitError
	return errors.As(err, &we)
}

// defaultMCPHome is where the servers keep their caches and state. It is also
// their HOME, so nothing of the engine user is reachable through it.
const defaultMCPHome = "/tmp/blacklance"

type ServerSpec struct {
	Command  string
	Args     []string
	Env      []string
	Home     string
	WorkDir  string
	ProxyURL string
}

type StdioClient struct {
	cmd     *exec.Cmd
	stdin   io.WriteCloser
	reader  *bufio.Reader
	rpcLock chan struct{}
	nextID  atomic.Int64
	done    chan struct{}
	waitMu  sync.Mutex
	err     error
}

func (c *StdioClient) Exited() bool {
	select {
	case <-c.done:
		return true
	default:
		return false
	}
}

func (c *StdioClient) killGroup() {
	if c.cmd != nil && c.cmd.Process != nil {
		_ = syscall.Kill(-c.cmd.Process.Pid, syscall.SIGKILL)
		_ = c.cmd.Process.Kill()
	}
}

// StartStdio launches a server the same way a bash tool is launched: through the
// privilege prefix, with the scrubbed environment. A server that runs debugger
// or analysis code on challenge files never sees the engine's credentials.
func StartStdio(spec ServerSpec) (*StdioClient, error) {
	argv := runtime.ExecWrap(append([]string{spec.Command}, spec.Args...))
	home := spec.Home
	if home == "" {
		home = defaultMCPHome
	}
	_ = os.MkdirAll(home, 0o755)
	runtime.OwnDir(home)
	tmpDir := filepath.Join(home, ".tmp")
	_ = os.MkdirAll(tmpDir, 0o755)
	runtime.OwnDir(tmpDir)
	cmd := exec.Command(argv[0], argv[1:]...)
	if spec.WorkDir != "" {
		_ = os.MkdirAll(spec.WorkDir, 0o755)
		runtime.OwnDir(spec.WorkDir)
		cmd.Dir = spec.WorkDir
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Env = append(scopedServerEnv(home, spec.ProxyURL), spec.Env...)
	cmd.WaitDelay = 2 * time.Second
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	cl := &StdioClient{
		cmd:     cmd,
		stdin:   stdin,
		reader:  bufio.NewReader(stdout),
		rpcLock: make(chan struct{}, 1),
		done:    make(chan struct{}),
	}
	go func() {
		werr := cmd.Wait()
		cl.waitMu.Lock()
		cl.err = werr
		cl.waitMu.Unlock()
		close(cl.done)
	}()
	return cl, nil
}

func scopedServerEnv(home, proxyURL string) []string {
	// Most MCP servers work on local files only and receive no proxy. Only
	// network-capable servers explicitly configured with an egress proxy URL
	// (such as browser-mcp) receive proxy variables.
	env := runtime.ScopedEnv(home, proxyURL, "")
	env = append(env, "BLACKLANCE_DATA_DIR="+home)
	if proxyURL != "" {
		env = append(env, "BLACKLANCE_BROWSER_PROXY="+proxyURL)
	}
	return env
}

func (c *StdioClient) acquireRPC(ctx context.Context) (func(), error) {
	if c.rpcLock == nil {
		return func() {}, nil
	}
	select {
	case c.rpcLock <- struct{}{}:
		return func() { <-c.rpcLock }, nil
	case <-c.done:
		return nil, fmt.Errorf("mcp server process exited")
	case <-ctx.Done():
		return nil, rpcWaitError{err: ctx.Err()}
	}
}

func (c *StdioClient) RPC(ctx context.Context, method string, params any) (json.RawMessage, error) {
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 90*time.Second)
		defer cancel()
	}
	release, err := c.acquireRPC(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	id := c.nextID.Add(1)
	req := map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params}
	line, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	if _, err := c.stdin.Write(append(line, '\n')); err != nil {
		return nil, err
	}
	type readResult struct {
		line []byte
		err  error
	}
	done := make(chan readResult, 1)
	go func() {
		// Skip anything that is not the reply to this request: server logs that
		// slipped onto stdout, or notifications sent before the result.
		for {
			buf, err := c.reader.ReadBytes('\n')
			if err != nil {
				done <- readResult{nil, err}
				return
			}
			if isReplyTo(buf, id) {
				done <- readResult{buf, nil}
				return
			}
		}
	}()
	select {
	case <-ctx.Done():
		c.killGroup()
		return nil, ctx.Err()
	case r := <-done:
		if r.err != nil {
			c.killGroup()
			return nil, r.err
		}
		var resp struct {
			Result json.RawMessage `json:"result"`
			Error  *struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := json.Unmarshal(r.line, &resp); err != nil {
			return nil, err
		}
		if resp.Error != nil {
			return nil, fmt.Errorf("mcp error: %s", resp.Error.Message)
		}
		return resp.Result, nil
	}
}

func isReplyTo(line []byte, id int64) bool {
	var probe struct {
		ID *float64 `json:"id"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(line), &probe); err != nil || probe.ID == nil {
		return false
	}
	return int64(*probe.ID) == id
}

func (c *StdioClient) Close() error {
	_ = c.stdin.Close()
	c.killGroup()
	<-c.done
	c.waitMu.Lock()
	defer c.waitMu.Unlock()
	return c.err
}
