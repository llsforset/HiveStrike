package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sync"
	"sync/atomic"
	"time"

	"github.com/llsforset/HiveStrike/internal/runtime"
)

// defaultMCPHome is where the servers keep their caches and state. It is also
// their HOME, so nothing of the engine user is reachable through it.
const defaultMCPHome = "/tmp/hivestrike"

type ServerSpec struct {
	Command string
	Args    []string
	Env     []string
	Home    string
}

type StdioClient struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	reader *bufio.Reader
	mu     sync.Mutex
	nextID atomic.Int64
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
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Env = append(scopedServerEnv(home), spec.Env...)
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
	return &StdioClient{cmd: cmd, stdin: stdin, reader: bufio.NewReader(stdout)}, nil
}

func scopedServerEnv(home string) []string {
	// The tools behind MCP talk to local files only; no proxy is handed over.
	env := runtime.ScopedEnv(home, "", "")
	return append(env, "HIVESTRIKE_DATA_DIR="+home)
}

func (c *StdioClient) RPC(ctx context.Context, method string, params any) (json.RawMessage, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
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
		if c.cmd.Process != nil {
			_ = c.cmd.Process.Kill()
		}
		return nil, ctx.Err()
	case r := <-done:
		if r.err != nil {
			if c.cmd.Process != nil {
				_ = c.cmd.Process.Kill()
			}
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
	if c.cmd.Process != nil {
		_ = c.cmd.Process.Kill()
	}
	return c.cmd.Wait()
}
