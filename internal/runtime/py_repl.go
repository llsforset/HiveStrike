package runtime

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/llsforset/HiveStrike/internal/firewall"
	"github.com/llsforset/HiveStrike/internal/llm"
	"github.com/llsforset/HiveStrike/internal/rtk"
)

const pyKernelStartupTimeout = 10 * time.Second

// pyKernelScript drives a persistent Python 3 execution loop inside the scoped
// workspace. Protocol frames travel exclusively over duplicated non-inheritable
// descriptors while standard file descriptors 0/1/2 are redirected per cell so
// print statements, stack traces, and child processes never corrupt framing.
const pyKernelScript = `import ast, base64, hashlib, hmac, html, json, os, re, struct, sys, tempfile, time, traceback, urllib.parse, urllib.request

_in_fd = os.dup(0)
_out_fd = os.dup(1)
os.set_inheritable(_in_fd, False)
os.set_inheritable(_out_fd, False)
_proto_in = os.fdopen(_in_fd, "r", encoding="utf-8", errors="replace")
_proto_out = os.fdopen(_out_fd, "w", encoding="utf-8", buffering=1)
_devnull = os.open(os.devnull, os.O_RDWR)
os.dup2(_devnull, 0)
os.dup2(_devnull, 1)
os.dup2(_devnull, 2)

_work_dir = os.environ.pop("HIVESTRIKE_WORK_DIR", os.getcwd())
try:
    _targets = json.loads(os.environ.pop("HIVESTRIKE_TARGETS", "[]"))
except Exception:
    _targets = []

def _make_session():
    try:
        import urllib3
        urllib3.disable_warnings()
    except Exception:
        pass
    try:
        import requests
        s = requests.Session()
        s.verify = False
        return s
    except Exception:
        return None

_ns = {
    "__name__": "__main__",
    "WORK_DIR": _work_dir,
    "TARGET": _targets,
    "os": os,
    "sys": sys,
    "json": json,
    "re": re,
    "time": time,
    "base64": base64,
    "hashlib": hashlib,
    "hmac": hmac,
    "struct": struct,
    "html": html,
    "urllib": urllib,
    "S": _make_session(),
    "secondary": _make_session(),
}

_MAX_OUT = 1024 * 1024

def _run_cell(code):
    tree = ast.parse(code, "<py_repl>", "exec")
    if tree.body and isinstance(tree.body[-1], ast.Expr):
        last_expr = ast.Expression(tree.body.pop().value)
        ast.fix_missing_locations(tree)
        ast.fix_missing_locations(last_expr)
        if tree.body:
            exec(compile(tree, "<py_repl>", "exec"), _ns)
        val = eval(compile(last_expr, "<py_repl>", "eval"), _ns)
        if val is not None:
            print(repr(val))
    else:
        exec(compile(tree, "<py_repl>", "exec"), _ns)

_proto_out.write(json.dumps({"ready": True}) + "\n")
_proto_out.flush()

for _line in _proto_in:
    _line = _line.strip()
    if not _line:
        continue
    try:
        _req = json.loads(_line)
    except Exception:
        continue
    _rid = _req.get("id", 0)
    _code = _req.get("code", "")
    _ok = True
    _err = ""
    _tmp = tempfile.TemporaryFile(mode="w+b")
    try:
        try:
            sys.stdout.flush()
            sys.stderr.flush()
        except Exception:
            pass
        os.dup2(_tmp.fileno(), 1)
        os.dup2(_tmp.fileno(), 2)
        try:
            _run_cell(_code)
        except SystemExit as _se:
            _ok = False
            _err = f"SystemExit: {_se.code}"
        except BaseException:
            _ok = False
            _err = traceback.format_exc()
        finally:
            try:
                sys.stdout.flush()
                sys.stderr.flush()
            except Exception:
                pass
    finally:
        os.dup2(_devnull, 1)
        os.dup2(_devnull, 2)
    _tmp.seek(0)
    _raw = _tmp.read(_MAX_OUT + 1)
    _tmp.close()
    _cut = len(_raw) > _MAX_OUT
    if _cut:
        _raw = _raw[:_MAX_OUT]
    _out = _raw.decode("utf-8", errors="replace")
    if _cut:
        _out += "\n... [OUTPUT CAPPED]"
    _proto_out.write(json.dumps({"id": _rid, "ok": _ok, "output": _out, "error": _err}) + "\n")
    _proto_out.flush()
`

type pyKernelReq struct {
	ID   int    `json:"id"`
	Code string `json:"code"`
}

type pyKernelResp struct {
	Ready  bool   `json:"ready"`
	ID     int    `json:"id"`
	OK     bool   `json:"ok"`
	Output string `json:"output"`
	Error  string `json:"error"`
}

type pyKernelProc struct {
	cmd       *exec.Cmd
	stdin     io.WriteCloser
	respCh    chan pyKernelResp
	waitCh    chan error
	stderrBuf *capBuffer
}

// PyREPLTool provides a persistent, stateful Python 3 session per operator so
// HTTP sessions (S, secondary), cookies, CSRF tokens, and parsed data structures
// survive across turns without cold-spawning processes on each step.
type PyREPLTool struct {
	workDir     string
	proxyURL    string
	socksURL    string
	targets     []string
	scope       *firewall.Scope
	filter      *rtk.Filter
	challengeID string
	onFlags     FlagsFunc
	deadWays    DeadWaysFunc

	mu     sync.Mutex
	proc   *pyKernelProc
	nextID int
}

func NewPyREPLTool(workDir, proxyURL, socksURL string, targets []string, scope *firewall.Scope, filter *rtk.Filter, challengeID string, onFlags FlagsFunc) *PyREPLTool {
	_ = os.MkdirAll(workDir, 0o755)
	_ = os.MkdirAll(filepath.Join(workDir, ".tmp"), 0o755)
	OwnDir(workDir)
	OwnDir(filepath.Join(workDir, ".tmp"))
	cpTargets := append([]string(nil), targets...)
	return &PyREPLTool{
		workDir:     workDir,
		proxyURL:    proxyURL,
		socksURL:    socksURL,
		targets:     cpTargets,
		scope:       scope,
		filter:      filter,
		challengeID: challengeID,
		onFlags:     onFlags,
	}
}

func (p *PyREPLTool) SetDeadWays(fn DeadWaysFunc) { p.deadWays = fn }

func (p *PyREPLTool) Def() llm.ToolDef {
	return llm.ToolDef{
		Name: "py_repl",
		Description: "Execute Python 3 code in a persistent, stateful kernel inside the challenge workspace. " +
			"Variables, functions, cookies, and pre-configured proxy-aware requests.Session() instances `S` and `secondary` " +
			"(plus `WORK_DIR`, `TARGET`, `json`, `re`, `base64`, `hashlib`, `struct`, `urllib`) persist across turns. " +
			"Prefer py_repl over bash curl loops for multi-step HTTP workflows, API/auth state testing, and data parsing.",
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"code":        map[string]any{"type": "string", "description": "Python 3 code cell to run in the persistent namespace."},
				"timeout_sec": map[string]any{"type": "integer", "description": "Optional per-cell timeout in seconds (default 60, max 180)."},
				"reset":       map[string]any{"type": "boolean", "description": "Optional: set true to restart the Python kernel with a clean namespace before running code."},
			},
			"required": []string{"code"},
		},
	}
}

func (p *PyREPLTool) IsReadOnly() bool { return false }

func (p *PyREPLTool) Close() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.killLocked()
	return nil
}

func (p *PyREPLTool) killLocked() {
	proc := p.proc
	if proc == nil {
		return
	}
	p.proc = nil
	_ = proc.stdin.Close()
	if proc.cmd.Process != nil {
		_ = syscall.Kill(-proc.cmd.Process.Pid, syscall.SIGKILL)
	}
	<-proc.waitCh
}

func (p *PyREPLTool) ensureKernelLocked(ctx context.Context) (*pyKernelProc, error) {
	if p.proc != nil {
		select {
		case <-p.proc.waitCh:
			// Process exited unexpectedly; clean up and respawn.
			_ = p.proc.stdin.Close()
			p.proc = nil
		default:
			return p.proc, nil
		}
	}

	pyBin, err := exec.LookPath("python3")
	if err != nil {
		pyBin, err = exec.LookPath("python")
		if err != nil {
			return nil, fmt.Errorf("python3 executable not found in PATH")
		}
	}

	argv := ExecWrapCommand([]string{pyBin, "-u", "-W", "ignore", "-c", pyKernelScript})
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Dir = p.workDir
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.WaitDelay = 2 * time.Second

	targetsJSON, _ := json.Marshal(p.targets)
	env := ScopedEnv(p.workDir, p.proxyURL, p.socksURL)
	env = append(env,
		"HIVESTRIKE_WORK_DIR="+p.workDir,
		"HIVESTRIKE_TARGETS="+string(targetsJSON),
	)
	cmd.Env = env

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("py_repl stdin pipe: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, fmt.Errorf("py_repl stdout pipe: %w", err)
	}
	stderrBuf := &capBuffer{max: 64 << 10}
	cmd.Stderr = stderrBuf

	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		return nil, fmt.Errorf("py_repl start: %w", err)
	}

	proc := &pyKernelProc{
		cmd:       cmd,
		stdin:     stdin,
		respCh:    make(chan pyKernelResp, 4),
		waitCh:    make(chan error, 1),
		stderrBuf: stderrBuf,
	}
	go func() {
		proc.waitCh <- cmd.Wait()
	}()
	go func() {
		defer close(proc.respCh)
		rd := bufio.NewReaderSize(stdout, 64*1024)
		for {
			line, rerr := rd.ReadBytes('\n')
			if len(line) > 0 {
				var msg pyKernelResp
				if jerr := json.Unmarshal(line, &msg); jerr == nil && (msg.Ready || msg.ID > 0) {
					proc.respCh <- msg
				}
			}
			if rerr != nil {
				return
			}
		}
	}()

	startCtx, cancel := context.WithTimeout(ctx, pyKernelStartupTimeout)
	defer cancel()
	select {
	case msg, ok := <-proc.respCh:
		if !ok || !msg.Ready {
			_ = stdin.Close()
			if cmd.Process != nil {
				_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			}
			<-proc.waitCh
			return nil, fmt.Errorf("py_repl kernel exited during startup: %s", strings.TrimSpace(stderrBuf.String()))
		}
	case <-startCtx.Done():
		_ = stdin.Close()
		if cmd.Process != nil {
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		}
		<-proc.waitCh
		return nil, fmt.Errorf("py_repl kernel startup timed out: %s", strings.TrimSpace(stderrBuf.String()))
	}

	p.proc = proc
	return proc, nil
}

func (p *PyREPLTool) Execute(ctx context.Context, argsJSON string) (string, error) {
	var in struct {
		Code       string `json:"code"`
		TimeoutSec int    `json:"timeout_sec"`
		Reset      bool   `json:"reset"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &in); err != nil {
		return "", fmt.Errorf("invalid py_repl args: %w", err)
	}
	if strings.TrimSpace(in.Code) == "" && !in.Reset {
		return "empty code", nil
	}
	if in.Code != "" {
		if err := firewall.CheckCommandForChallenge(in.Code, p.scope, p.challengeID); err != nil {
			return err.Error(), nil
		}
		if why := matchDeadWays(ctx, p.deadWays, in.Code); why != "" {
			return "[HIVESTRIKE_CMD_GUARD: command not run. " + why + "]", nil
		}
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	if in.Reset {
		p.killLocked()
		if strings.TrimSpace(in.Code) == "" {
			return "[py_repl kernel reset]", nil
		}
	}

	proc, err := p.ensureKernelLocked(ctx)
	if err != nil {
		return fmt.Sprintf("start error: %v", err), nil
	}

	p.nextID++
	reqID := p.nextID
	payload, err := json.Marshal(pyKernelReq{ID: reqID, Code: in.Code})
	if err != nil {
		return "", err
	}
	if _, err := proc.stdin.Write(append(payload, '\n')); err != nil {
		// Kernel broke pipe between calls; respawn once transparently.
		p.killLocked()
		proc, err = p.ensureKernelLocked(ctx)
		if err != nil {
			return fmt.Sprintf("start error: %v", err), nil
		}
		if _, err := proc.stdin.Write(append(payload, '\n')); err != nil {
			p.killLocked()
			return fmt.Sprintf("write error: %v", err), nil
		}
	}

	timeout := bashTimeout(in.TimeoutSec)
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var resp pyKernelResp
	var runErr error
	for {
		select {
		case msg, ok := <-proc.respCh:
			if !ok {
				stderr := strings.TrimSpace(proc.stderrBuf.String())
				p.killLocked()
				if stderr != "" {
					runErr = fmt.Errorf("py_repl kernel exited unexpectedly: %s", stderr)
				} else {
					runErr = fmt.Errorf("py_repl kernel exited unexpectedly (kernel will auto-restart on next call)")
				}
				goto formatOut
			}
			if msg.ID != reqID {
				continue
			}
			resp = msg
			goto formatOut
		case <-runCtx.Done():
			p.killLocked()
			if ctx.Err() != nil {
				return "[command cancelled]", nil
			}
			runErr = fmt.Errorf("py_repl cell timed out after %v (kernel process group killed and reset; re-initialize variables on next call)", timeout)
			goto formatOut
		}
	}

formatOut:
	var raw string
	if resp.Output != "" {
		raw = resp.Output
	}
	if resp.Error != "" {
		if raw != "" && !strings.HasSuffix(raw, "\n") {
			raw += "\n"
		}
		raw += resp.Error
	}
	if runErr != nil {
		if raw != "" && !strings.HasSuffix(raw, "\n") {
			raw += "\n"
		}
		raw += fmt.Sprintf("[exit_error: %v]", runErr)
	} else if !resp.OK {
		if !strings.HasSuffix(raw, "\n") && raw != "" {
			raw += "\n"
		}
		raw += "[exit_code: 1]"
	} else {
		if raw != "" && !strings.HasSuffix(raw, "\n") {
			raw += "\n"
		}
		raw += "[exit_code: 0]"
	}

	if IsResourceExhaustion(raw) {
		noteResourceExhaustion(p.challengeID)
		raw += "\n[PLATFORM_WARNING: container process/thread limit exhausted (fork/EAGAIN); this is NOT a target failure — avoid spawning subprocesses or threads, reuse the persistent py_repl kernel]"
	}
	if p.scope != nil && p.challengeID != "" {
		for _, m := range reObservedURLHost.FindAllStringSubmatch(raw, 32) {
			p.scope.AddObservedHost(p.challengeID, m[1])
		}
	}
	if p.filter == nil {
		wrapped, _ := firewall.WrapUntrusted("py_repl", raw)
		return wrapped, nil
	}
	res, err := p.filter.Process(ctx, p.challengeID, "py_repl", in.Code, raw)
	if err != nil {
		wrapped, _ := firewall.WrapUntrusted("py_repl", raw)
		return wrapped, nil
	}
	if len(res.DetectedFlags) > 0 && p.onFlags != nil {
		p.onFlags(res.DetectedFlags, res.ArtifactID, "py_repl: "+clipLine(in.Code, 200))
	}
	return res.WrappedForLLM, nil
}
