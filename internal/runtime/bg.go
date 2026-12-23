package runtime

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sync"
	"syscall"
	"time"

	"github.com/llsforset/HiveStrike/internal/firewall"
	"github.com/llsforset/HiveStrike/internal/llm"
	"github.com/llsforset/HiveStrike/internal/rtk"
)

// BackgroundRegistry owns the long-lived processes of one challenge. They are
// shared by every bee working on it and die with the challenge context.
type BackgroundRegistry struct {
	ctx         context.Context
	challengeID string
	dir         string
	proxy       string
	socks       string
	scope       *firewall.Scope
	filter      *rtk.Filter
	onFlags     FlagsFunc

	mu     sync.Mutex
	closed bool
	procs  map[string]*bgProc
}

const (
	maxBgProcs          = 6
	bgScannerMaxRuntime = 4 * time.Minute
)

var reBgScanner = regexp.MustCompile(`(?i)\b(ffuf|gobuster|feroxbuster|dirsearch|wfuzz|nuclei|hydra|medusa|httpx|sqlmap|nikto|nmap|masscan)\b`)

type bgProc struct {
	cmd         *exec.Cmd
	log         *capBuffer
	dir         string
	name        string
	lastFlagLen int
	// done is closed once Wait has returned, so readers never race the reaper.
	done chan struct{}
}

func (p *bgProc) exited() bool {
	select {
	case <-p.done:
		return true
	default:
		return false
	}
}

const bgLogTailRunes = 6000

func NewBackgroundRegistry(ctx context.Context, challengeID, workDir, proxyURL, socksURL string, scope *firewall.Scope, filter *rtk.Filter, onFlags FlagsFunc) *BackgroundRegistry {
	r := &BackgroundRegistry{
		ctx: ctx, challengeID: challengeID, dir: workDir, proxy: proxyURL, socks: socksURL,
		scope: scope, filter: filter, onFlags: onFlags, procs: map[string]*bgProc{},
	}
	go func() {
		<-ctx.Done()
		r.killAll()
	}()
	return r
}

// NewBackgroundTools returns the three tools backed by a registry that lives
// for the lifetime of the caller's process.
func NewBackgroundTools(challengeID, workDir, proxyURL, socksURL string, scope *firewall.Scope) []Tool {
	return NewBackgroundRegistry(context.Background(), challengeID, workDir, proxyURL, socksURL, scope, nil, nil).Tools()
}

func (r *BackgroundRegistry) Tools() []Tool {
	return []Tool{&bgStart{r: r}, &bgLogs{r: r}, &bgStop{r: r}}
}

// KillAll immediately terminates all background processes in this registry.
func (r *BackgroundRegistry) KillAll() { r.killAll() }

func (r *BackgroundRegistry) killAll() {
	r.mu.Lock()
	r.closed = true
	procs := r.procs
	r.procs = map[string]*bgProc{}
	r.mu.Unlock()
	for _, p := range procs {
		p.kill()
	}
}

func (p *bgProc) kill() {
	if p.cmd.Process != nil {
		_ = syscall.Kill(-p.cmd.Process.Pid, syscall.SIGKILL)
	}
}

var reBgName = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,48}$`)

type bgStart struct{ r *BackgroundRegistry }

func (b *bgStart) Def() llm.ToolDef {
	return llm.ToolDef{
		Name:        "bg_start",
		Description: "Start a long-lived process that survives later bash calls. Tunnels/listeners survive until the challenge ends; background scanners/fuzzers are auto-stopped after 4m.",
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"name":    map[string]any{"type": "string"},
				"command": map[string]any{"type": "string"},
			},
			"required": []string{"name", "command"},
		},
	}
}

func (b *bgStart) IsReadOnly() bool { return false }

func (b *bgStart) Execute(ctx context.Context, args string) (string, error) {
	var in struct {
		Name    string `json:"name"`
		Command string `json:"command"`
	}
	if err := json.Unmarshal([]byte(args), &in); err != nil {
		return "", err
	}
	if !reBgName.MatchString(in.Name) {
		return "invalid process name: use up to 48 letters, digits, '.', '_' or '-'", nil
	}
	if b.r.ctx.Err() != nil {
		return "background registry closed for this challenge pass", nil
	}
	b.r.mu.Lock()
	if b.r.closed {
		b.r.mu.Unlock()
		return "background registry closed for this challenge pass", nil
	}
	if _, replacing := b.r.procs[in.Name]; !replacing {
		alive := 0
		for _, ep := range b.r.procs {
			if !ep.exited() {
				alive++
			}
		}
		if alive >= maxBgProcs {
			b.r.mu.Unlock()
			return fmt.Sprintf("background process limit reached (%d active); stop one with bg_stop first", maxBgProcs), nil
		}
	}
	b.r.mu.Unlock()
	if err := firewall.CheckCommandForChallenge(in.Command, b.r.scope, b.r.challengeID); err != nil {
		return err.Error(), nil
	}
	argv := ExecWrapCommand([]string{"/bin/bash", "-c", in.Command})
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Dir = b.r.dir
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Env = ScopedEnv(b.r.dir, b.r.proxy, b.r.socks)
	cmd.WaitDelay = 3 * time.Second
	log := &capBuffer{max: 1 << 20}
	cmd.Stdout, cmd.Stderr = log, log
	if err := cmd.Start(); err != nil {
		return err.Error(), nil
	}
	p := &bgProc{cmd: cmd, log: log, dir: b.r.dir, name: in.Name, done: make(chan struct{})}
	b.r.mu.Lock()
	if b.r.closed || b.r.ctx.Err() != nil {
		b.r.mu.Unlock()
		p.kill()
		go func() { _ = cmd.Wait(); close(p.done) }()
		return "background registry closed for this challenge pass", nil
	}
	if old := b.r.procs[in.Name]; old != nil {
		old.kill()
	}
	b.r.procs[in.Name] = p
	b.r.mu.Unlock()
	isScanner := reBgScanner.MatchString(in.Command)
	go func() { // reap, and release the log and pipes once the process is gone
		_ = cmd.Wait()
		close(p.done)
	}()
	if isScanner {
		go func() {
			t := time.NewTimer(bgScannerMaxRuntime)
			defer t.Stop()
			select {
			case <-p.done:
			case <-t.C:
				_, _ = fmt.Fprintf(log, "\n[bg_start: auto-stopped %s after %s scanner TTL]\n", in.Name, bgScannerMaxRuntime)
				p.kill()
			}
		}()
		return fmt.Sprintf("started %s pid=%d (scanner TTL %s)", in.Name, cmd.Process.Pid, bgScannerMaxRuntime), nil
	}
	return fmt.Sprintf("started %s pid=%d", in.Name, cmd.Process.Pid), nil
}

type bgLogs struct{ r *BackgroundRegistry }

func (b *bgLogs) Def() llm.ToolDef {
	return llm.ToolDef{
		Name:        "bg_logs",
		Description: "Read the tail of a background process log. The full log is kept in a file when it is long.",
		Parameters: map[string]any{
			"type":       "object",
			"properties": map[string]any{"name": map[string]any{"type": "string"}},
			"required":   []string{"name"},
		},
	}
}

func (b *bgLogs) IsReadOnly() bool { return true }

func (b *bgLogs) Execute(ctx context.Context, args string) (string, error) {
	var in struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal([]byte(args), &in); err != nil {
		return "", err
	}
	b.r.mu.Lock()
	p := b.r.procs[in.Name]
	b.r.mu.Unlock()
	if p == nil {
		return "no such background process", nil
	}
	text := p.log.String()
	statusLine := "[status: running]\n"
	if p.exited() {
		statusLine = "[status: exited]\n"
	}
	// Only scan newly appended bytes for candidate flags so repeated bg_logs
	// polls never spam duplicate artifacts or re-trigger onFlags.
	b.r.mu.Lock()
	prevLen := p.lastFlagLen
	if len(text) > prevLen {
		p.lastFlagLen = len(text)
	}
	b.r.mu.Unlock()
	if len(text) > prevLen && b.r.filter != nil && b.r.onFlags != nil {
		delta := text[prevLen:]
		if len(rtk.ExtractCandidateFlags(delta)) > 0 {
			if res, err := b.r.filter.Process(ctx, b.r.challengeID, "bg_logs", "bg_logs "+in.Name, delta); err == nil && len(res.DetectedFlags) > 0 {
				b.r.onFlags(res.DetectedFlags, res.ArtifactID, "bg_logs "+in.Name)
			}
		}
	}
	body := text
	note := statusLine
	if r := []rune(text); len(r) > bgLogTailRunes {
		path := filepath.Join(p.dir, ".bg", p.name+".log")
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err == nil && os.WriteFile(path, []byte(text), 0o644) == nil {
			note = fmt.Sprintf("[showing the last %d runes; full log: %s]\n", bgLogTailRunes, path)
			body = string(r[len(r)-bgLogTailRunes:])
		} else {
			body = string(r[len(r)-bgLogTailRunes:])
			note = fmt.Sprintf("[showing the last %d runes]\n", bgLogTailRunes)
		}
	}
	wrapped, _ := firewall.WrapUntrusted("bg_logs:"+in.Name, note+body)
	return wrapped, nil
}

type bgStop struct{ r *BackgroundRegistry }

func (b *bgStop) Def() llm.ToolDef {
	return llm.ToolDef{
		Name:        "bg_stop",
		Description: "Stop a background process by name.",
		Parameters: map[string]any{
			"type":       "object",
			"properties": map[string]any{"name": map[string]any{"type": "string"}},
			"required":   []string{"name"},
		},
	}
}

func (b *bgStop) IsReadOnly() bool { return false }

func (b *bgStop) Execute(_ context.Context, args string) (string, error) {
	var in struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal([]byte(args), &in); err != nil {
		return "", err
	}
	b.r.mu.Lock()
	p := b.r.procs[in.Name]
	delete(b.r.procs, in.Name)
	b.r.mu.Unlock()
	if p == nil {
		return "no such background process", nil
	}
	p.kill()
	return "stopped " + in.Name, nil
}
