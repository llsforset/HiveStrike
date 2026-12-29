//go:build linux

package runtime

import (
	"context"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// StartZombieReaper reaps orphaned zombie descendants reparented to PID 1 on
// Linux. When the engine runs directly as container PID 1 (without --init/tini),
// orphaned grandchildren stay in state Z forever and consume the operator UID's
// RLIMIT_NPROC slots. To avoid racing with os/exec.Cmd.Wait() on direct
// children, a zombie is only reaped after it remains in state Z with PPID 1
// across two consecutive scans (at least ~2 seconds).
func StartZombieReaper(ctx context.Context, logf func(string, ...any)) {
	if os.Getpid() != 1 {
		return
	}
	go func() {
		ticker := time.NewTicker(2 * time.Second)
		defer ticker.Stop()
		seen := map[int]int{}
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				zombies := scanOrphanZombies("/proc")
				next := make(map[int]int, len(zombies))
				reaped := 0
				for _, pid := range zombies {
					if seen[pid] >= 1 {
						var ws syscall.WaitStatus
						if wp, err := syscall.Wait4(pid, &ws, syscall.WNOHANG, nil); err == nil && wp == pid {
							reaped++
							continue
						}
					}
					next[pid] = seen[pid] + 1
				}
				seen = next
				if reaped > 0 && logf != nil {
					logf("[runtime] reaped %d orphaned zombie process(es) as PID 1", reaped)
				}
			}
		}
	}()
}

// scanOrphanZombies returns PIDs under procRoot whose /stat entry is in state
// 'Z' (zombie) with PPID 1.
func scanOrphanZombies(procRoot string) []int {
	entries, err := os.ReadDir(procRoot)
	if err != nil {
		return nil
	}
	var out []int
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		pid, err := strconv.Atoi(e.Name())
		if err != nil || pid <= 1 {
			continue
		}
		data, err := os.ReadFile(procRoot + "/" + e.Name() + "/stat")
		if err != nil {
			continue
		}
		if isOrphanZombieStat(string(data)) {
			out = append(out, pid)
		}
	}
	return out
}

// isOrphanZombieStat parses a Linux /proc/<pid>/stat line, safely skipping the
// parenthesized comm field (which may contain spaces or parentheses).
func isOrphanZombieStat(stat string) bool {
	rparen := strings.LastIndexByte(stat, ')')
	if rparen < 0 || rparen+2 >= len(stat) {
		return false
	}
	fields := strings.Fields(stat[rparen+1:])
	if len(fields) < 2 {
		return false
	}
	return fields[0] == "Z" && fields[1] == "1"
}

// KillWorkspaceProcesses terminates any lingering process (such as detached
// nohup/setsid background jobs) whose current working directory is inside
// workDir. Never kills PID 1 or the engine process itself.
func KillWorkspaceProcesses(workDir string) int {
	workDir = strings.TrimRight(workDir, "/")
	if workDir == "" || workDir == "/" {
		return 0
	}
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return 0
	}
	self := os.Getpid()
	killed := 0
	prefix := workDir + "/"
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		pid, err := strconv.Atoi(e.Name())
		if err != nil || pid <= 1 || pid == self {
			continue
		}
		cwd, err := os.Readlink("/proc/" + e.Name() + "/cwd")
		if err != nil {
			continue
		}
		if cwd == workDir || strings.HasPrefix(cwd, prefix) {
			if syscall.Kill(pid, syscall.SIGKILL) == nil {
				killed++
			}
		}
	}
	return killed
}
