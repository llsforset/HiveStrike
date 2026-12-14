package app

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/llsforset/HiveStrike/internal/arena"
	"github.com/llsforset/HiveStrike/internal/config"
	"github.com/llsforset/HiveStrike/internal/runtime"
)

// A run that nobody watches must not hang silently. The main loop is
// synchronous: a range that never answers, a board that never returns, leaves
// the engine in one tick for good while the process looks alive. The engine
// watches its own ticks and ends the process with a code the watchdog restarts.

// hangingRange is a range that, once told to, never answers a call again.
// Any call may be the one that never returns, so every one of them hangs.
type hangingRange struct {
	*rehearsalTSecBench
	hang   chan struct{} // closed when the range is to stop answering
	inCall chan struct{} // closed once a call is hanging
}

func newHangingRange(rng *rehearsalTSecBench) *hangingRange {
	return &hangingRange{rehearsalTSecBench: rng, hang: make(chan struct{}), inCall: make(chan struct{})}
}

// stopAnswering makes every later call hang until its context ends.
func (h *hangingRange) stopAnswering() { close(h.hang) }

// hanging reports whether this call hangs; when it does, the test is told so.
func (h *hangingRange) hanging(ctx context.Context) bool {
	select {
	case <-h.hang:
	default:
		return false
	}
	select {
	case <-h.inCall:
	default:
		close(h.inCall)
	}
	<-ctx.Done()
	return true
}

func (h *hangingRange) List(ctx context.Context) ([]arena.ChallengeInfo, error) {
	if h.hanging(ctx) {
		return nil, ctx.Err()
	}
	return h.rehearsalTSecBench.List(ctx)
}

func (h *hangingRange) StartChallenge(ctx context.Context, id string) ([]string, error) {
	if h.hanging(ctx) {
		return nil, ctx.Err()
	}
	return h.rehearsalTSecBench.StartChallenge(ctx, id)
}

func (h *hangingRange) StopChallenge(ctx context.Context, id string) error {
	if h.hanging(ctx) {
		return ctx.Err()
	}
	return h.rehearsalTSecBench.StopChallenge(ctx, id)
}

var _ arena.Range = (*hangingRange)(nil)

// exitSpy stands in for os.Exit: it notes the code and the time, and it does
// not end the test's process.
type exitSpy struct {
	mu   sync.Mutex
	code int
	at   time.Time
}

func (e *exitSpy) exit(code int) {
	e.mu.Lock()
	e.code, e.at = code, time.Now()
	e.mu.Unlock()
}

func (e *exitSpy) asked() (int, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.code, !e.at.IsZero()
}

// An engine whose range stops answering in the middle of a tick is given up:
// the process is ended with the code the watchdog restarts, and the log says
// why and shows every goroutine's stack.
func TestAnEngineStuckInATickEndsTheProcessSoThatItIsRestarted(t *testing.T) {
	rng := newRehearsalTSecBench(nil, 3)
	hang := newHangingRange(rng)
	cfg := testConfig(t)
	cfg.ArenaSyncInterval = 2 * time.Second
	var logMu sync.Mutex
	var lines []string
	spy := &exitSpy{}
	app, err := Wire(Options{
		Config: cfg, Local: true, Scripted: true, Range: hang,
		TickInterval: 50 * time.Millisecond, StuckAfter: 500 * time.Millisecond, Exit: spy.exit,
		CatalogPath: "../../arsenal/catalog.yaml",
		Logf: func(format string, args ...any) {
			line := fmt.Sprintf(format, args...)
			logMu.Lock()
			lines = append(lines, line)
			logMu.Unlock()
		},
	})
	if err != nil {
		t.Fatalf("wire: %v", err)
	}
	t.Cleanup(func() { _ = app.Shutdown(context.Background()) })
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = app.Run(ctx) }()
	// A healthy engine runs on: however slow its ticks, they return, and the
	// watch sees no tick in hand for long.
	time.Sleep(3 * time.Second)
	if code, asked := spy.asked(); asked {
		t.Fatalf("a healthy engine is not given up: exit code %d", code)
	}
	// The range stops answering in the middle of a tick.
	hang.stopAnswering()
	select {
	case <-hang.inCall:
	case <-time.After(15 * time.Second):
		t.Fatalf("the range was never asked for anything after it stopped answering")
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		if code, asked := spy.asked(); asked {
			if code != ExitCodeStuck {
				t.Fatalf("a hung engine ends with exit code %d; the watchdog restarts %d", code, ExitCodeStuck)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("an engine hung in a tick was not given up")
		}
		time.Sleep(20 * time.Millisecond)
	}
	// The log says what happened, with the stacks.
	logMu.Lock()
	defer logMu.Unlock()
	var why, stacks int
	for _, l := range lines {
		switch {
		case strings.Contains(l, "the engine hung"):
			why++
		case strings.Contains(l, "(*hangingRange)."):
			stacks++
		}
	}
	if why != 1 {
		t.Fatalf("the hang is written once, got %d times", why)
	}
	if stacks != 1 {
		t.Fatalf("the stacks at the hang are written once, and show the call that hung: %d", stacks)
	}
}

// The first sync comes before the first tick, and a range that never
// answers it hangs the engine as surely as a tick does: the watch is on from
// the first sync.
func TestAnEngineHungInItsFirstSyncIsGivenUp(t *testing.T) {
	rng := newRehearsalTSecBench(nil, 3)
	hang := newHangingRange(rng)
	hang.stopAnswering()
	cfg := testConfig(t)
	spy := &exitSpy{}
	app, err := Wire(Options{
		Config: cfg, Local: true, Scripted: true, Range: hang,
		TickInterval: 50 * time.Millisecond, StuckAfter: 300 * time.Millisecond, Exit: spy.exit,
		CatalogPath: "../../arsenal/catalog.yaml",
		Logf:        func(format string, args ...any) {},
	})
	if err != nil {
		t.Fatalf("wire: %v", err)
	}
	t.Cleanup(func() { _ = app.Shutdown(context.Background()) })
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = app.Run(ctx) }()
	deadline := time.Now().Add(15 * time.Second)
	for {
		if code, asked := spy.asked(); asked {
			if code != ExitCodeStuck {
				t.Fatalf("a hung first sync ends the process with %d, not %d", code, ExitCodeStuck)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("an engine hung in its first sync was not given up")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// A loop waiting for its next tick is not hung, a tick under the limit is
// not, a tick at the limit is, and nothing is watched when the limit is off.
func TestALoopWaitingForItsNextTickIsNotHung(t *testing.T) {
	var w tickWatch
	begin := time.Now()
	w.begin(begin)
	w.end()
	if hung, ran := w.hungAt(begin.Add(time.Hour), DefaultStuckAfter); hung || ran != 0 {
		t.Fatalf("no tick is running, so nothing is hung: hung=%v ran=%s", hung, ran)
	}
	w.begin(begin)
	if hung, _ := w.hungAt(begin.Add(DefaultStuckAfter-time.Second), DefaultStuckAfter); hung {
		t.Fatalf("a tick under the limit is not hung")
	}
	hung, ran := w.hungAt(begin.Add(DefaultStuckAfter), DefaultStuckAfter)
	if !hung || ran != DefaultStuckAfter {
		t.Fatalf("a tick that ran for the limit is hung: hung=%v ran=%s", hung, ran)
	}
	if hung, _ := w.hungAt(begin.Add(time.Hour), 0); hung {
		t.Fatalf("with stuck_after off nothing is given up")
	}
}

// stuck_after may be named in the YAML; a negative value is refused.
func TestStuckAfterIsConfigurable(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("stuck_after: 2m\n"), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if cfg.StuckAfter != 2*time.Minute {
		t.Fatalf("stuck_after = %s", cfg.StuckAfter)
	}
	// Left out, the default; named as zero or a negative value, off.
	cfg, err = config.Load("")
	if err != nil || cfg.StuckAfter != config.DefaultStuckAfter {
		t.Fatalf("stuck_after left out is the default: %s, err %v", cfg.StuckAfter, err)
	}
	for _, off := range []string{"stuck_after: 0s", "stuck_after: -1s"} {
		if err := os.WriteFile(path, []byte(off+"\n"), 0o600); err != nil {
			t.Fatalf("write config: %v", err)
		}
		cfg, err = config.Load(path)
		if err != nil || cfg.StuckAfter > 0 {
			t.Fatalf("%s switches the watch off: %s, err %v", off, cfg.StuckAfter, err)
		}
	}
}

// The engine that starts ends the children an earlier run left behind. An
// engine restarted after a hang, or killed outright, leaves its bash tools
// and background listeners running; the next one finds them by the mark of
// the run that started them and ends them before it starts a child of its
// own.
func TestAStartingEngineEndsTheChildrenOfAnEarlierRun(t *testing.T) {
	// What an earlier run left: a process group of its own, as every child
	// of the engine is, standing in the process table with the mark of that
	// run in its environment.
	earlier := exec.Command("/bin/sh", "-c", "sleep 60 & wait")
	earlier.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := earlier.Start(); err != nil {
		t.Fatalf("start a child of an earlier run: %v", err)
	}
	proc := filepath.Join(t.TempDir(), "proc")
	dir := filepath.Join(proc, strconv.Itoa(earlier.Process.Pid))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("make the process table: %v", err)
	}
	environ := "PATH=/bin\x00" + runtime.ChildEnvMark + "=1700000000-1\x00"
	if err := os.WriteFile(filepath.Join(dir, "environ"), []byte(environ), 0o600); err != nil {
		t.Fatalf("write environ: %v", err)
	}
	waited := make(chan error, 1)
	go func() { waited <- earlier.Wait() }()
	t.Cleanup(func() {
		_ = syscall.Kill(-earlier.Process.Pid, syscall.SIGKILL)
		select {
		case <-waited:
		case <-time.After(5 * time.Second):
		}
	})
	cfg := testConfig(t)
	var lines []string
	app, err := Wire(Options{
		Config: cfg, Local: true, Scripted: true, ProcRoot: proc,
		CatalogPath: "../../arsenal/catalog.yaml",
		Logf:        func(format string, args ...any) { lines = append(lines, fmt.Sprintf(format, args...)) },
	})
	if err != nil {
		t.Fatalf("wire: %v", err)
	}
	t.Cleanup(func() { _ = app.Shutdown(context.Background()) })
	select {
	case <-waited:
	case <-time.After(10 * time.Second):
		t.Fatalf("the child of the earlier run is still running after the engine started")
	}
	// The log says what was ended.
	var said bool
	for _, l := range lines {
		if strings.Contains(l, "ended 1 processes left by an earlier run") {
			said = true
		}
	}
	if !said {
		t.Fatalf("the log says that a process was ended, got %q", lines)
	}
}

// What a command of the bees may take is written at the start, so that an
// operator reading the log knows. Where the bees share the engine's user the
// count of processes is not limited: the count is a limit on a user, and it
// would take in the engine's own processes, so that no command could start.
func TestTheLimitsOfACommandAreWrittenAndTheCountOfProcessesOnlyWhereTheBeesHaveTheirOwnUser(t *testing.T) {
	cfg := testConfig(t)
	var lines []string
	app, err := Wire(Options{
		Config: cfg, Local: true, Scripted: true,
		CatalogPath: "../../arsenal/catalog.yaml",
		Logf:        func(format string, args ...any) { lines = append(lines, fmt.Sprintf(format, args...)) },
	})
	if err != nil {
		t.Fatalf("wire: %v", err)
	}
	t.Cleanup(func() { _ = app.Shutdown(context.Background()) })
	var said string
	for _, l := range lines {
		if strings.Contains(l, "a command of the bees may take") {
			said = l
		}
	}
	if said == "" {
		t.Fatalf("the log says what a command may take, got %q", lines)
	}
	limits := runtime.CommandLimits()
	if limits.MemoryKB != 4096<<10 || limits.FileKB != 512<<10 || limits.CPUSec != 7200 {
		t.Fatalf("the defaults hold where the configuration names nothing: %s", limits)
	}
	if runtime.DropActive() {
		if limits.Processes != 256 {
			t.Fatalf("where the bees have their own user the count of processes is limited: %s", limits)
		}
	} else if limits.Processes != 0 {
		t.Fatalf("where the bees share the engine's user the count of processes is not limited: %s", limits)
	}
}
