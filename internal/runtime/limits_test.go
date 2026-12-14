package runtime

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// A command a model writes can take more than the engine can spare: memory
// enough to have the container killed, processes enough to fill the table,
// a file large enough to fill the disk. Each command the model steers is
// started under limits, so that one bad command ends by itself and not the
// engine with it.

// aLine runs one shell line under the limits and answers what it printed.
func aLine(t *testing.T, limits Limits, line string) string {
	t.Helper()
	argv := ExecWrapLimited([]string{"/bin/bash", "-c", line}, limits)
	out, err := exec.Command(argv[0], argv[1:]...).CombinedOutput()
	if err != nil {
		t.Fatalf("run %q: %v\n%s", line, err, out)
	}
	return strings.TrimSpace(string(out))
}

func softOf(t *testing.T, limits Limits, flag string) int {
	t.Helper()
	out := aLine(t, limits, "ulimit "+flag)
	n, err := strconv.Atoi(out)
	if err != nil {
		t.Fatalf("ulimit %s answered %q: %v", flag, out, err)
	}
	return n
}

// The limits are in force inside a command, and they are the configured ones.
func TestACommandRunsUnderTheConfiguredLimits(t *testing.T) {
	limits := Limits{Processes: 40, FileKB: 2048, MemoryKB: 1 << 20, CPUSec: 600}
	if got := softOf(t, limits, "-u"); got != 40 {
		t.Fatalf("a command may start at most %d processes, got %d", limits.Processes, got)
	}
	if got := softOf(t, limits, "-f"); got != 2048 {
		t.Fatalf("a command may write a file of at most %d KiB, got %d", limits.FileKB, got)
	}
	if got := softOf(t, limits, "-t"); got != 600 {
		t.Fatalf("a command may use at most %d seconds of processor time, got %d", limits.CPUSec, got)
	}
}

// A command that writes past the file limit is stopped by it: the disk is
// not filled by one command.
func TestACommandCannotFillTheDisk(t *testing.T) {
	limits := Limits{FileKB: 1024}
	path := filepath.Join(t.TempDir(), "big")
	// One megabyte asked for, in pieces smaller than the limit.
	line := "dd if=/dev/zero of=" + path + " bs=8192 count=200 2>/dev/null; echo dd-exit=$?"
	out := aLine(t, limits, line)
	if !strings.Contains(out, "dd-exit=153") && !strings.Contains(out, "dd-exit=1") {
		t.Fatalf("a command that writes past the limit is stopped by it, got %q", out)
	}
	// On Linux the file is cut at the limit. macOS delivers the signal only
	// once the writing is done, so the size is not looked at there.
	if runtime.GOOS == "linux" {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatalf("stat: %v", err)
		}
		if info.Size() > int64(limits.FileKB)*1024 {
			t.Fatalf("the file is cut at the limit: %d bytes, limit %d", info.Size(), limits.FileKB*1024)
		}
	}
}

// A command that starts more processes than the limit allows is stopped by
// it: a fork bomb ends where the limit is.
func TestACommandCannotFillTheProcessTable(t *testing.T) {
	limits := Limits{Processes: 64}
	argv := ExecWrapLimited([]string{"/bin/bash", "-c", "for i in $(seq 2000); do sleep 30 & done; wait"}, limits)
	done := make(chan error, 1)
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatalf("start: %v", err)
	}
	go func() { done <- cmd.Wait() }()
	// The shell gives up when it cannot start another process.
	select {
	case err := <-done:
		if err == nil {
			t.Fatalf("a command that starts too many processes does not end well")
		}
	case <-time.After(20 * time.Second):
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		t.Fatalf("a command that starts too many processes was not stopped")
	}
}

// With no limits named nothing is added: the command runs as it would have.
func TestNoLimitsLeavesACommandAlone(t *testing.T) {
	argv := ExecWrapLimited([]string{"/bin/bash", "-c", "echo hi"}, Limits{})
	if len(argv) != 3 || argv[0] != "/bin/bash" || argv[2] != "echo hi" {
		t.Fatalf("with no limits the command is started as it is: %q", argv)
	}
}
