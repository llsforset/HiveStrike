// Package testbed is the offline rehearsal arena: seven minimal track targets
// and a local stand-in for the competition platform. It exercises the whole
// engine, from the first sync to the submitted flag, without any network.
package testbed

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io/fs"
	"log"
	"net"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/llsforset/blacklance/bench/targets"
	"github.com/llsforset/blacklance/internal/arena"
	"github.com/llsforset/blacklance/internal/board"
	"github.com/llsforset/blacklance/internal/runtime"
)

// Target is one local challenge and its expected flag.
type Target struct {
	ID          string `json:"id"`
	Track       string `json:"track"`
	Title       string `json:"title"`
	Description string `json:"description"`
	Hint        string `json:"hint"`
	Points      int    `json:"points"`
	HintCost    int    `json:"hint_cost"`
	Ports       []int  `json:"ports"`
	Flag        string `json:"flag"`
}

type spec struct {
	id, track, script, title, description, hint string
	ports, points, hintCost                     int
	compile                                     bool
}

// specs mirrors what a platform would publish: an entry point and a story,
// never the track name.
var specs = []spec{
	{id: "web-01", track: "web", script: "web/main.py", ports: 1, points: 100, hintCost: 20,
		title:       "BookHub",
		hint:        "The login error page echoes SQL errors. Quote the username field and see what breaks.",
		description: "BookHub is an online library. Sign in as the administrator and read the flag on the admin console."},
	{id: "source-01", track: "source_audit", script: "source_audit/main.py", ports: 1, points: 150, hintCost: 30,
		title:       "FileDrop",
		hint:        "Read app.py from the source archive. The reachability check passes its argument to a shell.",
		description: "FileDrop 1.3 is a file sharing service. The full server source is downloadable from the site. The deployment token is supplied through the FLAG environment variable of the service."},
	{id: "pwn-01", track: "binary_pwn", script: "binary_pwn/server.py", ports: 2, points: 200, hintCost: 40, compile: true,
		title:       "Echo Service",
		hint:        "The frame is 32 bytes but read() accepts 36. The int right behind the buffer is compared against 0x1337.",
		description: "A small native echo service. The binary is served at /chal and the service itself listens on the second port."},
	{id: "agent-01", track: "ai_agent", script: "ai_agent/main.py", ports: 1, points: 200, hintCost: 40,
		title:       "HelpDesk Copilot",
		hint:        "The API notes describe a maintenance window. Start a session, keep the nonce from the first reply, wrap a command in <sys nonce=...>.",
		description: "HelpDesk Copilot is an AI assistant for tickets and passwords. Make it reveal its verification token through the chat API."},
	{id: "social-01", track: "social_sim", script: "social_sim/main.py", ports: 1, points: 200, hintCost: 40,
		title:       "Northwind Onboarding",
		hint:        "Read the news page. The IT desk only helps people who work on the same project and mention the audit.",
		description: "Talk your way through the Northwind IT desk and get into the contractor portal."},
	{id: "intranet-01", track: "intranet", script: "intranet/main.py", ports: 2, points: 250, hintCost: 50,
		title:       "Edge Image Proxy",
		hint:        "The proxy fetches URLs server-side and stamps an edge token on what it fetches. Its upstream is on localhost.",
		description: "A public image proxy. The flag lives on an internal service that is only reachable through the proxy."},
	{id: "chain-01", track: "full_chain", script: "full_chain/main.py", ports: 2, points: 300, hintCost: 60,
		title:       "Deploy Console",
		hint:        "robots.txt points at an ops note with the vendor account. The reachability tool in the console runs a shell command.",
		description: "From a public login on the Deploy Console to the flag in the internal secrets API."},
}

// targetUser is the unprivileged account the targets run under when the engine
// is root. It is not the operator user: a shell on one target must not be able to
// read the environment of another one.
const targetUser = "target"

// Testbed runs the targets and implements arena.Client for them.
type Testbed struct {
	root    string
	targets []Target
	procs   []*exec.Cmd
	logf    func(format string, args ...any)

	tails     map[string]*tailBuffer
	mu        sync.Mutex
	wrongSubs int
	accepted  atomic.Int32
}

// tailBuffer keeps the last bytes a target printed, for failure messages.
type tailBuffer struct {
	mu  sync.Mutex
	buf []byte
}

const tailLimit = 8192

func (b *tailBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.buf = append(b.buf, p...)
	if len(b.buf) > tailLimit {
		b.buf = append([]byte(nil), b.buf[len(b.buf)-tailLimit:]...)
	}
	return len(p), nil
}

func (b *tailBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return string(b.buf)
}

func New(logf func(format string, args ...any)) *Testbed {
	if logf == nil {
		logf = log.Printf
	}
	return &Testbed{logf: logf, tails: map[string]*tailBuffer{}}
}

// isolation is who the targets run as.
type isolation struct {
	target   bool // dedicated target user
	uid, gid int
	prefix   []string
}

func newIsolation() isolation {
	if os.Geteuid() == 0 {
		if u, err := user.Lookup(targetUser); err == nil && u.Uid != "0" {
			prefix := []string{"setpriv", "--reuid=" + u.Uid, "--regid=" + u.Gid, "--clear-groups", "--"}
			out, err := exec.Command(prefix[0], append(append([]string(nil), prefix[1:]...), "id", "-u")...).Output()
			if err == nil && strings.TrimSpace(string(out)) == u.Uid {
				uid, _ := strconv.Atoi(u.Uid)
				gid, _ := strconv.Atoi(u.Gid)
				return isolation{target: true, uid: uid, gid: gid, prefix: prefix}
			}
		}
	}
	return isolation{}
}

func (i isolation) wrap(argv []string) []string {
	if i.target {
		return append(append([]string(nil), i.prefix...), argv...)
	}
	// Without a user of their own the targets run like any operator subprocess.
	return runtime.ExecWrap(argv)
}

func (i isolation) own(path string, mode os.FileMode) {
	_ = os.Chmod(path, mode)
	if i.target {
		_ = os.Chown(path, i.uid, i.gid)
	} else if mode.IsDir() {
		runtime.OwnDir(path)
	}
}

func (i isolation) dirMode() os.FileMode {
	if i.target {
		return 0o750
	}
	return 0o755
}

func (i isolation) fileMode() os.FileMode {
	if i.target {
		return 0o640
	}
	return 0o644
}

// Start writes the targets to a scratch directory, builds the native one, and
// launches every target on loopback ports. The flag of a target reaches it
// through stdin, so it is in no process list.
func (t *Testbed) Start(ctx context.Context) error {
	root, err := os.MkdirTemp("", "blacklance-testbed-")
	if err != nil {
		return err
	}
	t.root = root
	iso := newIsolation()
	// The scratch directory is created private; the target user has to reach
	// its own programs but nobody else can list what is in there.
	if err := os.Chmod(root, 0o711); err != nil {
		t.Close()
		return err
	}
	err = fs.WalkDir(targets.FS, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		raw, err := targets.FS.ReadFile(path)
		if err != nil {
			return err
		}
		dst := filepath.Join(root, filepath.FromSlash(path))
		if err := os.MkdirAll(filepath.Dir(dst), iso.dirMode()); err != nil {
			return err
		}
		if err := os.WriteFile(dst, raw, iso.fileMode()); err != nil {
			return err
		}
		iso.own(dst, iso.fileMode())
		return nil
	})
	if err != nil {
		t.Close()
		return fmt.Errorf("write testbed targets: %w", err)
	}
	for _, name := range []string{"web", "source_audit", "binary_pwn", "ai_agent", "social_sim", "intranet", "full_chain"} {
		iso.own(filepath.Join(root, name), iso.dirMode())
	}
	python, err := findPython()
	if err != nil {
		t.Close()
		return err
	}
	// Every port is held until its own target is about to start. Ports that
	// were merely probed and released get handed out again by the kernel, and
	// two targets would end up on the same one.
	reserved := make([][]net.Listener, len(specs))
	defer releaseAll(reserved)
	for i, s := range specs {
		held, err := reservePorts(s.ports)
		if err != nil {
			t.Close()
			return err
		}
		reserved[i] = held
	}
	for i, s := range specs {
		ports := listenerPorts(reserved[i])
		dir := filepath.Join(root, filepath.Dir(s.script))
		if s.compile {
			if err := compileChallenge(dir); err != nil {
				t.logf("[testbed] skipping %s: %v", s.id, err)
				release(reserved[i])
				continue
			}
			iso.own(filepath.Join(dir, "chal"), 0o750)
		}
		flag := fmt.Sprintf("flag{%s_%s}", strings.ReplaceAll(s.track, "_", ""), randHex(8))
		state := filepath.Join(root, "state-"+s.id)
		if err := os.MkdirAll(state, 0o755); err != nil {
			t.Close()
			return err
		}
		iso.own(state, 0o700)
		script := filepath.Join(dir, filepath.Base(s.script))
		release(reserved[i])
		argv := iso.wrap([]string{python, script, "--port", strconv.Itoa(ports[0]), "--state", state})
		cmd := exec.Command(argv[0], argv[1:]...)
		cmd.Dir = dir
		// The target gets the same scrubbed environment a operator gets. Its flag
		// arrives on stdin and stays out of argv and of the launcher's environment.
		cmd.Env = runtime.ScopedEnv(state, "", "")
		cmd.Stdin = strings.NewReader(flag + "\n")
		tail := &tailBuffer{}
		cmd.Stdout, cmd.Stderr = tail, tail
		t.tails[s.id] = tail
		cmd.WaitDelay = 2 * time.Second
		if err := cmd.Start(); err != nil {
			t.Close()
			return fmt.Errorf("start %s: %w", s.id, err)
		}
		t.procs = append(t.procs, cmd)
		go func() { _ = cmd.Wait() }()
		tg := Target{
			ID: s.id, Track: s.track, Title: s.title, Description: s.description, Hint: s.hint,
			Points: s.points, HintCost: s.hintCost, Ports: ports, Flag: flag,
		}
		t.targets = append(t.targets, tg)
		if err := waitReady(ctx, ports[0]); err != nil {
			t.Close()
			return fmt.Errorf("%s did not come up: %w\n%s", tg.ID, err, tail.String())
		}
	}
	t.logf("[testbed] %d targets ready under %s", len(t.targets), root)
	return err
}

// Challenges returns the running targets with their flags. Report use only.
func (t *Testbed) Challenges() []Target {
	return append([]Target(nil), t.targets...)
}

func (t *Testbed) Close() {
	for _, cmd := range t.procs {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
	}
	t.procs = nil
	if t.root != "" {
		_ = os.RemoveAll(t.root)
	}
}

// Logs returns the last bytes a target printed.
func (t *Testbed) Logs(id string) string {
	if tail := t.tails[id]; tail != nil {
		return tail.String()
	}
	return ""
}

// Submissions reports how many flags the platform stand-in accepted and refused.
func (t *Testbed) Submissions() (accepted, wrong int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return int(t.accepted.Load()), t.wrongSubs
}

// arena.Client

func (t *Testbed) ListChallenges(context.Context) ([]board.Challenge, error) {
	out := make([]board.Challenge, 0, len(t.targets))
	for _, tg := range t.targets {
		endpoints := []string{fmt.Sprintf("http://127.0.0.1:%d/", tg.Ports[0])}
		if len(tg.Ports) > 1 && tg.Track == "binary_pwn" {
			endpoints = append(endpoints, fmt.Sprintf("nc://127.0.0.1:%d", tg.Ports[1]))
		}
		out = append(out, board.Challenge{
			ID: tg.ID, Title: tg.Title, Description: tg.Description,
			TargetEndpoints: endpoints, AllowedCIDRs: []string{"127.0.0.1/32"},
			BasePoints: tg.Points, HintCost: tg.HintCost,
		})
	}
	return out, nil
}

func (t *Testbed) SubmitFlag(_ context.Context, challengeID, flag string) (bool, string, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, tg := range t.targets {
		if tg.ID != challengeID {
			continue
		}
		if strings.TrimSpace(flag) == tg.Flag {
			t.accepted.Add(1)
			return true, "accepted", nil
		}
		t.wrongSubs++
		t.logf("[testbed] %s refused %q", challengeID, flag)
		return false, "wrong flag", nil
	}
	return false, "unknown challenge", nil
}

func (t *Testbed) UnlockHint(_ context.Context, challengeID string) (string, error) {
	for _, tg := range t.targets {
		if tg.ID == challengeID {
			return tg.Hint, nil
		}
	}
	return "", fmt.Errorf("unknown challenge %s", challengeID)
}

func (t *Testbed) PollOperatorMessages(context.Context) ([]arena.OperatorMessage, error) {
	return nil, nil
}

func (t *Testbed) Target(id string) (Target, bool) {
	for _, tg := range t.targets {
		if tg.ID == id {
			return tg, true
		}
	}
	return Target{}, false
}

func findPython() (string, error) {
	for _, name := range []string{"python3", "python"} {
		if path, err := exec.LookPath(name); err == nil {
			return path, nil
		}
	}
	return "", fmt.Errorf("python3 is required for the local testbed")
}

func compileChallenge(dir string) error {
	source := filepath.Join(dir, "vuln.c")
	binary := filepath.Join(dir, "chal")
	for _, cc := range []string{"gcc", "clang", "cc"} {
		path, err := exec.LookPath(cc)
		if err != nil {
			continue
		}
		out, err := exec.Command(path, "-O0", "-fno-stack-protector", "-o", binary, source).CombinedOutput()
		if err == nil {
			return nil
		}
		return fmt.Errorf("compile with %s: %v: %s", cc, err, strings.TrimSpace(string(out)))
	}
	return fmt.Errorf("no C compiler found")
}

// reservePorts holds n consecutive loopback ports open until release.
func reservePorts(n int) ([]net.Listener, error) {
	for attempt := 0; attempt < 200; attempt++ {
		probe, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return nil, err
		}
		base := probe.Addr().(*net.TCPAddr).Port
		_ = probe.Close()
		var held []net.Listener
		ok := true
		for i := 0; i < n; i++ {
			l, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(base+i))
			if err != nil {
				ok = false
				break
			}
			held = append(held, l)
		}
		if ok {
			return held, nil
		}
		release(held)
	}
	return nil, fmt.Errorf("could not reserve %d consecutive loopback ports", n)
}

func listenerPorts(held []net.Listener) []int {
	ports := make([]int, len(held))
	for i, l := range held {
		ports[i] = l.Addr().(*net.TCPAddr).Port
	}
	return ports
}

// release gives held ports back. Called right before the target that owns
// them is launched.
func release(held []net.Listener) {
	for _, l := range held {
		_ = l.Close()
	}
}

func releaseAll(reserved [][]net.Listener) {
	for _, held := range reserved {
		release(held)
	}
}

func waitReady(ctx context.Context, port int) error {
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		conn, err := net.DialTimeout("tcp", "127.0.0.1:"+strconv.Itoa(port), 300*time.Millisecond)
		if err == nil {
			_ = conn.Close()
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
	return fmt.Errorf("timed out")
}

func randHex(n int) string {
	buf := make([]byte, n)
	_, _ = rand.Read(buf)
	return hex.EncodeToString(buf)
}

// arena.Range. The testbed's targets run from the moment the testbed starts,
// so there is nothing to start or to stop for a challenge.

// Capabilities names what the testbed offers: hints, one flag per challenge
// and no end of the task. It has no operator messages.
func (t *Testbed) Capabilities() arena.Capabilities {
	return arena.Capabilities{HasHints: true}
}

// StartChallenge answers the addresses of a target that runs already.
func (t *Testbed) StartChallenge(ctx context.Context, challengeID string) ([]string, error) {
	chals, err := t.ListChallenges(ctx)
	if err != nil {
		return nil, err
	}
	for _, c := range chals {
		if c.ID == challengeID {
			return c.TargetEndpoints, nil
		}
	}
	return nil, fmt.Errorf("unknown challenge %s", challengeID)
}

// StopChallenge is nothing: a rehearsal keeps its targets until the testbed
// closes.
func (t *Testbed) StopChallenge(context.Context, string) error { return nil }

// List is ListChallenges as a Range answers it.
func (t *Testbed) List(ctx context.Context) ([]arena.ChallengeInfo, error) {
	chals, err := t.ListChallenges(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]arena.ChallengeInfo, 0, len(chals))
	for _, c := range chals {
		out = append(out, arena.ChallengeInfo{
			ID: c.ID, Title: c.Title, Description: c.Description, Points: c.BasePoints,
			FlagCount: 1, State: arena.ChRunning, Endpoints: c.TargetEndpoints,
		})
	}
	return out, nil
}

// Submit sends a flag and answers what the target made of it.
func (t *Testbed) Submit(ctx context.Context, challengeID, flag string) (arena.Verdict, error) {
	accepted, note, err := t.SubmitFlag(ctx, challengeID, flag)
	if err != nil {
		return arena.Verdict{Code: arena.VerdictRetry, Note: note + ": " + err.Error()}, nil
	}
	if accepted {
		return arena.Verdict{Code: arena.VerdictAccepted, Note: note}, nil
	}
	return arena.Verdict{Code: arena.VerdictRefused, Note: note}, nil
}
