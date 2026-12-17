package runtime

import "strings"

// IsResourceExhaustion reports whether a tool output indicates that the host
// or container hit a process/thread limit (e.g. RLIMIT_NPROC or cgroup pids)
// rather than a target-side failure.
func IsResourceExhaustion(output string) bool {
	if output == "" {
		return false
	}
	for _, marker := range []string{
		"Resource temporarily unavailable",
		"fork: retry:",
		"Cannot fork",
		"fork failed",
		"can't start new thread",
		"BlockingIOError",
	} {
		if strings.Contains(output, marker) {
			return true
		}
	}
	return false
}
