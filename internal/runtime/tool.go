package runtime

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/llsforset/blacklance/internal/llm"
	"github.com/llsforset/blacklance/internal/rtk"
)

// FlagsFunc is called with candidate flags found in a tool output, the artifact
// that holds the raw output, and the command or tool call that produced it.
type FlagsFunc func(flags []string, artifactID, command string)

type Tool interface {
	Def() llm.ToolDef
	IsReadOnly() bool
	Execute(ctx context.Context, argsJSON string) (string, error)
}

// ToolOutput is returned by RichTool implementations that can emit structured
// multimodal attachments (e.g., images read by ReadFileTool) alongside text.
type ToolOutput struct {
	Text   string
	Images []llm.ImageBlock
}

// RichTool is an optional extension of Tool for multimodal results.
type RichTool interface {
	Tool
	ExecuteRich(ctx context.Context, argsJSON string) (ToolOutput, error)
}

// CommandForwardEnvFunc optionally returns extra environment overrides (PATH,
// BASH_ENV, BLACKLANCE_REMOTE_*) for selective remote command forwarding.
type CommandForwardEnvFunc func(challengeID, currentPath string) []string

var commandForwardEnv atomic.Pointer[CommandForwardEnvFunc]

// SetCommandForwardEnv installs or clears (nil) the jump-host command-forwarder
// environment hook used by BashTool.
func SetCommandForwardEnv(fn CommandForwardEnvFunc) {
	if fn == nil {
		commandForwardEnv.Store(nil)
		return
	}
	commandForwardEnv.Store(&fn)
}

func mergeEnv(base, extra []string) []string {
	if len(extra) == 0 {
		return base
	}
	over := make(map[string]string, len(extra))
	order := make([]string, 0, len(extra))
	for _, kv := range extra {
		if i := strings.IndexByte(kv, '='); i > 0 {
			k := kv[:i]
			if _, seen := over[k]; !seen {
				order = append(order, k)
			}
			over[k] = kv
		}
	}
	out := make([]string, 0, len(base)+len(extra))
	replaced := make(map[string]bool, len(over))
	for _, kv := range base {
		if i := strings.IndexByte(kv, '='); i > 0 {
			if repl, ok := over[kv[:i]]; ok {
				out = append(out, repl)
				replaced[kv[:i]] = true
				continue
			}
		}
		out = append(out, kv)
	}
	for _, k := range order {
		if !replaced[k] {
			out = append(out, over[k])
		}
	}
	return out
}

func envValue(env []string, key string) string {
	prefix := key + "="
	for _, kv := range env {
		if strings.HasPrefix(kv, prefix) {
			return kv[len(prefix):]
		}
	}
	return ""
}

const (
	defaultBashTimeout = 60 * time.Second
	maxBashTimeout     = 180 * time.Second
	maxBashOutput      = 4 << 20
)

type BashTool struct {
	workDir     string
	proxyURL    string
	socksURL    string
	filter      *rtk.Filter
	challengeID string
	onFlags     FlagsFunc
}

func NewBashTool(workDir, proxyURL, socksURL string, filter *rtk.Filter, challengeID string, onFlags FlagsFunc) *BashTool {
	_ = os.MkdirAll(workDir, 0o755)
	_ = os.MkdirAll(filepath.Join(workDir, ".tmp"), 0o755)
	OwnDir(workDir)
	OwnDir(filepath.Join(workDir, ".tmp"))
	return &BashTool{
		workDir: workDir, proxyURL: proxyURL, socksURL: socksURL,
		filter: filter, challengeID: challengeID, onFlags: onFlags,
	}
}

func (b *BashTool) Def() llm.ToolDef {
	return llm.ToolDef{
		Name:        "bash",
		Description: "Run a shell command inside the scoped workspace. Output is filtered by RTK and archived.",
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"command":     map[string]any{"type": "string"},
				"timeout_sec": map[string]any{"type": "integer", "description": "Optional, default 60, maximum 180."},
			},
			"required": []string{"command"},
		},
	}
}

func (b *BashTool) IsReadOnly() bool { return false }

func (b *BashTool) Execute(ctx context.Context, argsJSON string) (string, error) {
	var in struct {
		Command    string `json:"command"`
		TimeoutSec int    `json:"timeout_sec"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &in); err != nil {
		return "", fmt.Errorf("invalid bash args: %w", err)
	}
	if strings.TrimSpace(in.Command) == "" {
		return "empty command", nil
	}
	timeout := bashTimeout(in.TimeoutSec)
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	argv := ExecWrapCommand([]string{"/bin/bash", "-c", in.Command})
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Dir = b.workDir
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Env = ScopedEnv(b.workDir, b.proxyURL, b.socksURL)
	if fp := commandForwardEnv.Load(); fp != nil && *fp != nil {
		if extra := (*fp)(b.challengeID, envValue(cmd.Env, "PATH")); len(extra) > 0 {
			cmd.Env = mergeEnv(cmd.Env, extra)
		}
	}
	// Do not hang on a grandchild that left the process group and still holds the pipes.
	cmd.WaitDelay = 3 * time.Second
	out := &capBuffer{max: maxBashOutput}
	cmd.Stdout = out
	cmd.Stderr = out
	if err := cmd.Start(); err != nil {
		return fmt.Sprintf("start error: %v", err), nil
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()

	var runErr error
	select {
	case runErr = <-done:
	case <-runCtx.Done():
		if cmd.Process != nil {
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		}
		runErr = <-done
		if ctx.Err() != nil {
			return "[command cancelled]", nil
		}
		runErr = fmt.Errorf("command timed out after %v (the process group was killed)", timeout)
	}
	raw := out.String()
	if runErr != nil {
		raw += fmt.Sprintf("\n[exit_error: %v]", runErr)
	} else {
		raw += "\n[exit_code: 0]"
	}
	if IsResourceExhaustion(raw) {
		noteResourceExhaustion(b.challengeID)
		raw += "\n[PLATFORM_WARNING: container process/thread limit exhausted (fork/EAGAIN); this is NOT a target failure — avoid spawning subprocesses or threads, reuse a single process]"
	}
	if b.filter == nil {
		return raw, nil
	}
	res, err := b.filter.Process(ctx, b.challengeID, "bash", in.Command, raw)
	if err != nil {
		return raw, nil
	}
	if len(res.DetectedFlags) > 0 && b.onFlags != nil {
		b.onFlags(res.DetectedFlags, res.ArtifactID, in.Command)
	}
	return res.WrappedForLLM, nil
}

var lastExhaustionWarn atomic.Int64

func noteResourceExhaustion(challengeID string) {
	now := time.Now().Unix()
	prev := lastExhaustionWarn.Load()
	if now-prev < 30 {
		return
	}
	if lastExhaustionWarn.CompareAndSwap(prev, now) {
		log.Printf("[runtime] resource exhaustion (fork/EAGAIN) while running bash for chal=%s; check PID 1 zombie reaping (--init) and operator_limits.processes", challengeID)
	}
}

// bashTimeout clamps a requested timeout: the default when none is given, and
// the maximum for a longer request instead of silently shortening it.
func bashTimeout(sec int) time.Duration {
	timeout := time.Duration(sec) * time.Second
	if timeout <= 0 {
		return defaultBashTimeout
	}
	if timeout > maxBashTimeout {
		return maxBashTimeout
	}
	return timeout
}

// ScopedEnv is the whole environment of a model-driven subprocess: path and
// locale settings, the home directory, and the egress proxies. Nothing else.
func ScopedEnv(home, proxyURL, socksURL string) []string {
	var env []string
	for _, k := range []string{"PATH", "LANG", "LC_ALL", "TERM", "TZ", "PLAYWRIGHT_BROWSERS_PATH", "QEMU_LD_PREFIX"} {
		if v, ok := os.LookupEnv(k); ok {
			env = append(env, k+"="+v)
		}
	}
	if home == "" {
		home, _ = os.LookupEnv("HOME")
	}
	if home != "" {
		env = append(env, "HOME="+home, "TMPDIR="+filepath.Join(home, ".tmp"))
	} else if v, ok := os.LookupEnv("TMPDIR"); ok {
		env = append(env, "TMPDIR="+v)
	}
	if proxyURL != "" {
		env = append(env, "HTTP_PROXY="+proxyURL, "HTTPS_PROXY="+proxyURL, "http_proxy="+proxyURL, "https_proxy="+proxyURL)
	}
	if socksURL != "" {
		env = append(env, "ALL_PROXY="+socksURL, "all_proxy="+socksURL)
	}
	// Loopback bypasses the egress proxy: it is where tunnels and local listeners
	// live, and it cannot leave the container.
	env = append(env, "NO_PROXY=localhost,127.0.0.1,::1", "no_proxy=localhost,127.0.0.1,::1")
	// The mark of the run tells the next engine which processes this one
	// left behind.
	if id := runMarkValue(); id != "" {
		env = append(env, ChildEnvMark+"="+id)
	}
	return env
}

// capBuffer keeps at most max bytes and remembers whether it had to cut.
type capBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
	max int
	cut bool
}

func (c *capBuffer) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.max <= 0 {
		c.max = 4 << 20
	}
	if c.buf.Len() >= c.max {
		c.cut = true
		return len(p), nil
	}
	if c.buf.Len()+len(p) > c.max {
		_, _ = c.buf.Write(p[:c.max-c.buf.Len()])
		c.cut = true
		return len(p), nil
	}
	return c.buf.Write(p)
}

func (c *capBuffer) String() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := c.buf.String()
	if c.cut {
		s += "\n... [OUTPUT CAPPED]"
	}
	return s
}

type ReadFileTool struct {
	roots         []string
	visionEnabled bool
}

func NewReadFileTool(roots ...string) *ReadFileTool { return &ReadFileTool{roots: roots} }

func NewReadFileToolWithVision(visionEnabled bool, roots ...string) *ReadFileTool {
	return &ReadFileTool{roots: roots, visionEnabled: visionEnabled}
}

func (r *ReadFileTool) Def() llm.ToolDef {
	return llm.ToolDef{
		Name:        "read_file",
		Description: "Read a local file inside the challenge workspace, artifact directory, or loaded skill directory. Supports text files (with start_line/offset and max_lines/limit) and images (jpg, png, gif, webp, bmp).",
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"path":       map[string]any{"type": "string"},
				"start_line": map[string]any{"type": "integer", "description": "1-indexed line number to start from (alias: offset)."},
				"max_lines":  map[string]any{"type": "integer", "description": "Maximum number of lines to read (alias: limit)."},
				"offset":     map[string]any{"type": "integer", "description": "Alias for start_line (1-indexed)."},
				"limit":      map[string]any{"type": "integer", "description": "Alias for max_lines."},
			},
			"required": []string{"path"},
		},
	}
}

func (r *ReadFileTool) IsReadOnly() bool { return true }

func (r *ReadFileTool) Execute(ctx context.Context, argsJSON string) (string, error) {
	out, err := r.ExecuteRich(ctx, argsJSON)
	return out.Text, err
}

func (r *ReadFileTool) ExecuteRich(_ context.Context, argsJSON string) (ToolOutput, error) {
	var in struct {
		Path      string `json:"path"`
		StartLine int    `json:"start_line"`
		MaxLines  int    `json:"max_lines"`
		Offset    int    `json:"offset"`
		Limit     int    `json:"limit"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &in); err != nil {
		return ToolOutput{}, err
	}
	if in.StartLine <= 0 && in.Offset > 0 {
		in.StartLine = in.Offset
	}
	if in.MaxLines <= 0 && in.Limit > 0 {
		in.MaxLines = in.Limit
	}
	p := in.Path
	if !filepath.IsAbs(p) && len(r.roots) > 0 {
		p = filepath.Join(r.roots[0], p)
	}
	if !pathAllowed(p, r.roots) {
		return ToolOutput{Text: "read rejected: path is outside the challenge workspace"}, nil
	}
	const maxReadFileBytes = 2 << 20
	const maxReadImageBytes = 4 << 20
	const maxReadLineRunes = 2000
	fi, err := os.Stat(p)
	if err != nil {
		return ToolOutput{Text: fmt.Sprintf("read error: %v", err)}, nil
	}

	// Mirror Pi tools/read.ts: sniff supported image magic bytes before text/binary dispatch.
	if mimeType, merr := DetectSupportedImageMimeTypeFromFile(p); merr == nil && mimeType != "" {
		if fi.Size() > maxReadImageBytes {
			return ToolOutput{Text: fmt.Sprintf("Read image file %s [%s] (%d bytes, exceeds %d-byte limit; inspect/resize with python Pillow in bash or py_repl)", in.Path, mimeType, fi.Size(), maxReadImageBytes)}, nil
		}
		raw, rerr := os.ReadFile(p)
		if rerr != nil {
			return ToolOutput{Text: fmt.Sprintf("read error: %v", rerr)}, nil
		}
		dims := ""
		if cfg, _, derr := image.DecodeConfig(bytes.NewReader(raw)); derr == nil && cfg.Width > 0 && cfg.Height > 0 {
			dims = fmt.Sprintf(", %dx%d", cfg.Width, cfg.Height)
		}
		note := fmt.Sprintf("Read image file %s [%s%s, %d bytes]", in.Path, mimeType, dims, len(raw))
		if !r.visionEnabled {
			return ToolOutput{
				Text: note + " — current model profile does not enable vision input (set supports_vision: true to attach images); use python Pillow/OCR/exiftool in bash or py_repl if needed.",
			}, nil
		}
		return ToolOutput{
			Text: note,
			Images: []llm.ImageBlock{{
				MimeType: mimeType,
				Data:     base64.StdEncoding.EncodeToString(raw),
			}},
		}, nil
	}

	if fi.Size() > maxReadFileBytes {
		return ToolOutput{Text: fmt.Sprintf("(file is %d bytes, over %d-byte limit; inspect slices with bash using head/tail/sed/rg/strings)", fi.Size(), maxReadFileBytes)}, nil
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		return ToolOutput{Text: fmt.Sprintf("read error: %v", err)}, nil
	}
	if bytes.Contains(raw, []byte{0}) {
		return ToolOutput{Text: fmt.Sprintf("(binary file, %d bytes; use bash tools such as strings, file or xxd to inspect it)", len(raw))}, nil
	}
	lines := strings.Split(string(raw), "\n")
	start := in.StartLine - 1
	if start < 0 {
		start = 0
	}
	if start >= len(lines) {
		return ToolOutput{Text: fmt.Sprintf("(EOF: the file has %d lines)", len(lines))}, nil
	}
	limit := in.MaxLines
	if limit <= 0 || limit > 400 {
		limit = 200
	}
	end := start + limit
	if end > len(lines) {
		end = len(lines)
	}
	clipped := make([]string, 0, end-start)
	for _, ln := range lines[start:end] {
		if rs := []rune(ln); len(rs) > maxReadLineRunes {
			clipped = append(clipped, string(rs[:maxReadLineRunes])+fmt.Sprintf("... [line truncated, %d runes total]", len(rs)))
		} else {
			clipped = append(clipped, ln)
		}
	}
	wrapped, _ := rtk.WrapUntrusted("read_file", fmt.Sprintf("[lines %d-%d of %d]\n", start+1, end, len(lines))+strings.Join(clipped, "\n"))
	return ToolOutput{Text: wrapped}, nil
}

type WriteFileTool struct{ roots []string }

func NewWriteFileTool(roots ...string) *WriteFileTool { return &WriteFileTool{roots: roots} }

func (w *WriteFileTool) Def() llm.ToolDef {
	return llm.ToolDef{
		Name:        "write_file",
		Description: "Write a UTF-8 text file inside the challenge workspace.",
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"path":    map[string]any{"type": "string"},
				"content": map[string]any{"type": "string"},
			},
			"required": []string{"path", "content"},
		},
	}
}

func (w *WriteFileTool) IsReadOnly() bool { return false }

func (w *WriteFileTool) Execute(_ context.Context, argsJSON string) (string, error) {
	var in struct {
		Path    string `json:"path"`
		Content string `json:"content"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &in); err != nil {
		return "", err
	}
	p := in.Path
	if !filepath.IsAbs(p) && len(w.roots) > 0 {
		p = filepath.Join(w.roots[0], p)
	}
	if !pathAllowed(p, w.roots) {
		return "write rejected: path is outside the challenge workspace", nil
	}
	if len(in.Content) > 1<<20 {
		return "write rejected: content exceeds 1MB", nil
	}
	return withFileMutationLock(p, func() (string, error) {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err.Error(), nil
		}
		if err := os.WriteFile(p, []byte(in.Content), 0o644); err != nil {
			return err.Error(), nil
		}
		ownFile(p)
		return "wrote " + p, nil
	})
}

// pathAllowed keeps reads and writes inside the roots and away from engine
// files. A symlink is followed first, so a link to a protected file is refused too.
func pathAllowed(path string, roots []string) bool {
	clean := filepath.Clean(path)
	candidates := []string{clean}
	// Follow symlinks on the whole path, or on the parent when the file is new.
	if resolved, err := filepath.EvalSymlinks(clean); err == nil {
		candidates = append(candidates, resolved)
	} else if dir, err := filepath.EvalSymlinks(filepath.Dir(clean)); err == nil {
		candidates = append(candidates, filepath.Join(dir, filepath.Base(clean)))
	}
	for _, c := range candidates {
		base := strings.ToLower(filepath.Base(c))
		if base == "config.yaml" || strings.Contains(base, "blacklance.db") || strings.HasPrefix(c, "/proc") {
			return false
		}
	}
	// Roots are resolved as well, so a root reached through a symlink still counts.
	bounds := make([]string, 0, 2*len(roots))
	for _, root := range roots {
		bounds = append(bounds, filepath.Clean(root))
		if resolved, err := filepath.EvalSymlinks(root); err == nil {
			bounds = append(bounds, resolved)
		}
	}
	// The path and its symlink target must both sit inside a root.
	for _, c := range candidates {
		inside := false
		for _, r := range bounds {
			if c == r || strings.HasPrefix(c, r+string(os.PathSeparator)) {
				inside = true
				break
			}
		}
		if !inside {
			return false
		}
	}
	return len(candidates) > 0
}
