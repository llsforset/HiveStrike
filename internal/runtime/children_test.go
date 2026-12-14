package runtime

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// A process that is restarted, or one that was killed outright, leaves its
// children behind: a bash tool, a background listener, an MCP server. Each
// outlives its parent. The next engine finds them by the mark every child
// carries in its environment and ends them, so that a restarted engine does
// not run beside the processes of the one before it: ports held, tunnels up,
// memory spent, and nobody left to stop them.

// aProcDir writes what /proc looks like for a test: a directory per process
// holding an environ file.
func aProcDir(t *testing.T, envirs map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for pid, env := range envirs {
		if err := os.MkdirAll(filepath.Join(root, pid), 0o755); err != nil {
			t.Fatalf("make the process directory: %v", err)
		}
		if err := os.WriteFile(filepath.Join(root, pid, "environ"), []byte(env), 0o600); err != nil {
			t.Fatalf("write environ: %v", err)
		}
	}
	return root
}

// A child of an earlier run is found by its mark, even when its mark begins
// like this run's: marks are whole values, never prefixes. A child of this run, a
// process without a mark, one whose mark only looks like it, a directory that
// is no process and one that cannot be read are none of them.
func TestLeftoversAreToldByTheRunMark(t *testing.T) {
	root := aProcDir(t, map[string]string{
		"100": "PATH=/bin\x00" + ChildEnvMark + "=run-before\x00HOME=/data/x\x00",
		"101": "PATH=/bin\x00" + ChildEnvMark + "=run-now\x00",
		"102": "PATH=/bin\x00HOME=/root\x00",
		"103": "PATH=/bin\x00OTHER_" + ChildEnvMark + "=run-before\x00",
		"104": "PATH=/bin\x00" + ChildEnvMark + "=run-now-earlier\x00",
		"zzz": "",
	})
	left, err := leftovers(root, "run-now")
	if err != nil {
		t.Fatalf("leftovers: %v", err)
	}
	if len(left) != 2 || left[0] != 100 || left[1] != 104 {
		t.Fatalf("the children of earlier runs, and only those, are leftovers: %v", left)
	}
	// A process whose environment cannot be read is left alone, and is no
	// error: there are always some, the engine's own among them once it is
	// not root.
	if err := os.Chmod(filepath.Join(root, "100", "environ"), 0o000); err != nil {
		t.Fatalf("chmod: %v", err)
	}
	left, err = leftovers(root, "run-now")
	if err != nil || len(left) != 1 || left[0] != 104 {
		t.Fatalf("a process that cannot be read is left alone and the rest are still found: %v, %v", left, err)
	}
}

// Every child the engine builds carries the mark of its run, and nothing
// else of the engine's environment comes along with it.
func TestEveryChildCarriesTheMarkOfItsRun(t *testing.T) {
	old := runMark
	runMark = "run-1234"
	t.Cleanup(func() { runMark = old })
	env := ScopedEnv("/data/workspaces/c1", "", "")
	joined := "\x00" + strings.Join(env, "\x00") + "\x00"
	if !strings.Contains(joined, "\x00"+ChildEnvMark+"=run-1234\x00") {
		t.Fatalf("the child's environment carries the run's mark once, got %q", env)
	}
	if strings.Count(joined, ChildEnvMark) != 1 {
		t.Fatalf("the mark is in the environment once: %q", env)
	}
}

// A leftover is ended with everything it started. The children of the engine
// are process groups of their own, so a listener a tool had started in the
// background goes with it.
func TestALeftoverIsEndedWithWhatItStarted(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "listener.pid")
	cmd := exec.Command("/bin/sh", "-c", "sleep 60 & echo $! > '"+pidFile+"' ; wait")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatalf("start a leftover: %v", err)
	}
	t.Cleanup(func() { _ = endProcesses([]int{cmd.Process.Pid}); _ = cmd.Wait() })
	// The leftover is running, and so is what it started.
	if !alive(cmd.Process.Pid) {
		t.Fatalf("the leftover did not start")
	}
	// The shell writes it a moment after it was started.
	var raw []byte
	var err error
	for deadline := time.Now().Add(5 * time.Second); ; {
		raw, err = os.ReadFile(pidFile)
		if err == nil && len(raw) > 0 || time.Now().After(deadline) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err != nil || len(raw) == 0 {
		t.Fatalf("the leftover started nothing: %v", err)
	}
	listener, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil || !alive(listener) {
		t.Fatalf("what the leftover started is not running: pid %q, %v", strings.TrimSpace(string(raw)), err)
	}
	if n := endProcesses([]int{cmd.Process.Pid}); n != 1 {
		t.Fatalf("one leftover is ended: %d", n)
	}
	// A process that was signalled is gone only once it is waited for, by
	// whoever holds it. The test holds the tool, so it waits; what the tool
	// started was let go by the group signal and is gone by itself.
	// An ended process is waited for at once. One that was left running is
	// waited for until it ends by itself, which is how the test tells the two
	// apart.
	waited := make(chan error, 1)
	go func() { waited <- cmd.Wait() }()
	select {
	case <-waited:
	case <-time.After(5 * time.Second):
		t.Fatalf("the leftover is still running 5s after it was to be ended")
	}
	if alive(cmd.Process.Pid) {
		t.Fatalf("the leftover is still running")
	}
	deadline := time.Now().Add(5 * time.Second)
	for alive(listener) && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if alive(listener) {
		t.Fatalf("what the leftover started is still running")
	}
}

// A pid that names nothing is not ended, and counts as none.
func TestNothingIsEndedForAPidThatNamesNothing(t *testing.T) {
	// The largest pid is never in use.
	if n := endProcesses([]int{1 << 22}); n != 0 {
		t.Fatalf("a pid that names no process ends nothing: %d", n)
	}
}

// alive says whether a signal can still be delivered to pid: a process that
// is gone, and no zombie of it either, answers no.
func alive(pid int) bool {
	return syscall.Kill(pid, 0) == nil
}
