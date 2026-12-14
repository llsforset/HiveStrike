package runtime

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
)

// Everything a model can steer runs in a child of the engine, and a child
// outlives its parent: when the engine is restarted after a hang, or killed
// outright, nothing stops the bash tools, the background listeners and the
// MCP servers it had started. So every child carries the mark of the run
// that started it, and a starting engine ends the children of earlier runs
// before it starts any of its own.

// ChildEnvMark is the variable that carries a run's mark into every child.
// It is set by ScopedEnv alone, which builds the whole environment of a
// child, so a child of the engine always has it and nothing else does.
const ChildEnvMark = "HIVESTRIKE_RUN"

var (
	markMu sync.RWMutex
	// runMark is the mark of the run in this process; empty until MarkRun.
	runMark string
)

// MarkRun gives this process's children the mark id. It is set once, by the
// engine, before the first child is started. An empty id marks nothing.
func MarkRun(id string) {
	markMu.Lock()
	runMark = id
	markMu.Unlock()
}

func runMarkValue() string {
	markMu.RLock()
	defer markMu.RUnlock()
	return runMark
}

// markOf is the run id a process's environ carries (NUL separated, as
// /proc/<pid>/environ holds it), and whether it carries one.
func markOf(environ []byte) (id string, marked bool) {
	for _, kv := range strings.Split(string(environ), "\x00") {
		if v, ok := strings.CutPrefix(kv, ChildEnvMark+"="); ok {
			return v, true
		}
	}
	return "", false
}

// leftovers lists, under procRoot (/proc in a container), every process that
// carries the mark of another run. A process whose environment cannot be
// read is left alone: there are always some, and none of them is a child of
// the engine, whose environments are readable. Nothing to read at all, as
// where there is no /proc, is no error either: the engine then says so.
func leftovers(procRoot, thisRun string) ([]int, error) {
	entries, err := os.ReadDir(procRoot)
	if err != nil {
		return nil, err
	}
	var pids []int
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(procRoot, e.Name(), "environ"))
		if err != nil {
			continue
		}
		id, marked := markOf(raw)
		if !marked || id == "" || id == thisRun {
			continue
		}
		pids = append(pids, pid)
	}
	return pids, nil
}

// KillLeftovers ends every child of an earlier run of the engine, and answers
// how many were ended. It is called once, at the start of a run, before this
// process has started any child of its own.
//
// Where there is no /proc, as on macOS, nothing can be found; that is
// answered as an error for the log and is not fatal, since a rehearsal on a
// developer's machine is restarted by hand.
func KillLeftovers(procRoot, thisRun string) (int, error) {
	if thisRun == "" {
		return 0, nil
	}
	if procRoot == "" {
		procRoot = "/proc"
	}
	pids, err := leftovers(procRoot, thisRun)
	if err != nil {
		return 0, err
	}
	return endProcesses(pids), nil
}

// endProcesses ends each pid with everything it started, and answers how
// many were ended. A child of the engine is a process group of its own (a
// bash tool, a background process), so the whole group is ended: a tool may
// have left grandchildren. A child that shares the engine's group (an MCP
// server, a target of the built-in testbed) is ended alone; only a group
// leader's pid names a group.
func endProcesses(pids []int) int {
	ended := 0
	for _, pid := range pids {
		if syscall.Kill(-pid, syscall.SIGKILL) != nil && syscall.Kill(pid, syscall.SIGKILL) != nil {
			continue
		}
		ended++
	}
	return ended
}
