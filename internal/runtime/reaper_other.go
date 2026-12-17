//go:build !linux

package runtime

import "context"

// StartZombieReaper is a no-op outside Linux containers (on non-Linux hosts
// launchd/init is PID 1 and handles orphaned children).
func StartZombieReaper(ctx context.Context, logf func(string, ...any)) {}
