package runtime

import (
	"strconv"
	"strings"
	"sync"
)

// A command a model writes can take more than the engine can spare: memory
// enough to have the container killed, processes enough to fill the table, a
// file large enough to fill the disk, processor time for as long as the task
// lasts. Each command the model steered is started under limits, so that one
// bad command ends by itself and not the engine with it.

// Limits is what one command of the model may take. A zero field leaves that
// resource as it was.
type Limits struct {
	// MemoryKB is the address space one command may map, in KiB.
	MemoryKB int
	// Processes is how many processes the operator user may have at once.
	Processes int
	// FileKB is the largest file one command may write, in KiB.
	FileKB int
	// CPUSec is the processor time one command may use.
	CPUSec int
}

// DefaultLimits is what a command may take when the configuration names
// nothing. Four gigabytes is more than any tool of the arsenal needs and far
// from what fills a small host; 2048 processes gives the shared operator UID enough
// headroom across concurrent operators, MCP servers, and multi-threaded tools while
// still stopping a runaway fork bomb (combine with --init / zombie reaping);
// half a gigabyte is far more than a log and far less than a disk; two hours
// of processor time is longer than any tool of a stage runs.
var DefaultLimits = Limits{MemoryKB: 4 << 20, Processes: 2048, FileKB: 512 << 10, CPUSec: 2 * 3600}

// limitsScript is the shell that applies the limits and then becomes the
// command, so nothing of it stays behind as a parent the tool would see.
//
// Each limit is set on its own. The shell's ulimit stops at the first limit
// it cannot set (macOS has none on address space, for one), and one the
// platform lacks must not take the others with it. A limit is only ever made
// tighter: what the platform already holds lower stays as it is. A resource
// the configuration leaves at zero is not named at all.
func limitsScript(l Limits) string {
	var sb strings.Builder
	for _, item := range []struct {
		flag string
		kib  int
	}{
		{"-v", l.MemoryKB}, {"-u", l.Processes}, {"-f", l.FileKB}, {"-t", l.CPUSec},
	} {
		if item.kib <= 0 {
			continue
		}
		sb.WriteString("ulimit " + item.flag + " " + strconv.Itoa(item.kib) + " 2>/dev/null; ")
	}
	sb.WriteString(`exec "$@"`)
	return sb.String()
}

// ExecWrapLimited returns argv behind the privilege prefix and under the
// limits. The command is started through a shell that makes the limits its
// own and then becomes the command, so they hold for the command and for
// everything it starts.
func ExecWrapLimited(argv []string, limits Limits) []string {
	if limits == (Limits{}) {
		return ExecWrap(argv)
	}
	return ExecWrap(append([]string{"/bin/bash", "-c", limitsScript(limits), "operator-limit"}, argv...))
}

// The limits of this process's commands: set by the engine before the first
// command runs, DefaultLimits until then. They are read at every command, so
// they are kept under the lock that writes them.
var limitsState struct {
	sync.RWMutex
	limits Limits
}

func init() { limitsState.limits = DefaultLimits }

// SetLimits makes limits hold for every command the model steers from now
// on. It is called by the engine before any command is started. The
// engine decides what an unnamed limit is (the defaults, or nothing where a
// limit cannot hold, as the count of processes where the operators share the
// engine's user); what it passes is what holds.
func SetLimits(limits Limits) {
	limitsState.Lock()
	limitsState.limits = limits
	limitsState.Unlock()
}

// ExecWrapCommand returns argv behind the privilege prefix, under the limits
// set for this process. It is how every command the model steers is started.
func ExecWrapCommand(argv []string) []string {
	return ExecWrapLimited(argv, CommandLimits())
}

// CommandLimits is what a command of the model may take in this process.
func CommandLimits() Limits {
	limitsState.RLock()
	defer limitsState.RUnlock()
	return limitsState.limits
}

// String is the limits in words, for the engine's log.
func (l Limits) String() string {
	return "memory " + strconv.Itoa(l.MemoryKB>>10) + "MiB, processes " + strconv.Itoa(l.Processes) +
		", file " + strconv.Itoa(l.FileKB>>10) + "MiB, cpu " + strconv.Itoa(l.CPUSec) + "s"
}
