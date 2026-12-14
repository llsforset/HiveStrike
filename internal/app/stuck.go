package app

import (
	"context"
	"os"
	"runtime"
	"sync/atomic"
	"time"

	"github.com/llsforset/HiveStrike/internal/config"
)

// A run that nobody watches must not hang silently. The main loop is
// synchronous: one tick that never returns stops every decision after it, and
// the process then looks alive to the container's watchdog while it does
// nothing. So the engine watches its own ticks. A tick still running long
// after any healthy one is over is a hung engine: its goroutines are written
// to the log and the process is ended with a code the watchdog restarts.

// ExitCodeStuck ends the process so that entrypoint.sh restarts it: 0 and 2
// are the codes the watchdog leaves alone (a clean end, a configuration that
// cannot run), and every other code is restarted.
const ExitCodeStuck = 3

// DefaultStuckAfter is how long one tick may take before the engine is given
// up, when the configuration names nothing. A healthy tick is short: it reads
// the board and asks the range, whose calls are each bounded by a timeout of
// their own. Five minutes is far beyond any healthy tick.
const DefaultStuckAfter = config.DefaultStuckAfter

// tickWatch holds the moment the main loop began the tick it is in. Nothing is
// held between ticks: a loop waiting for its next tick is not a hung tick.
type tickWatch struct {
	started atomic.Int64 // unix nanoseconds; 0 while no tick is running
}

func (w *tickWatch) begin(at time.Time) { w.started.Store(at.UnixNano()) }
func (w *tickWatch) end()               { w.started.Store(0) }

// hungAt reports whether the tick in hand has run for limit by now, and how
// long it has run. Nothing is hung while no tick is running or when limit is
// not positive.
func (w *tickWatch) hungAt(now time.Time, limit time.Duration) (hung bool, ran time.Duration) {
	started := w.started.Load()
	if limit <= 0 || started == 0 {
		return false, 0
	}
	ran = now.Sub(time.Unix(0, started))
	return ran >= limit, ran
}

// stackTrace is every goroutine's stack, for the log of a hung engine.
func stackTrace() string {
	buf := make([]byte, 64<<10)
	for {
		n := runtime.Stack(buf, true)
		if n < len(buf) {
			return string(buf[:n])
		}
		buf = make([]byte, 2*len(buf))
	}
}

// watchTicks ends the process when a tick of the main loop runs for longer
// than the configuration allows. It is asked from its own goroutine, because
// the loop that would notice the hang is the one that is hung. The watch ends
// with the run.
func (a *App) watchTicks(ctx context.Context, w *tickWatch, limit time.Duration) {
	if limit <= 0 {
		return
	}
	// The watch looks often enough that a hang is found not long after the
	// limit, and never so often that it is a load of its own.
	period := limit / 10
	if period < 100*time.Millisecond {
		period = 100 * time.Millisecond
	}
	ticker := time.NewTicker(period)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			hung, ran := w.hungAt(now, limit)
			if !hung {
				continue
			}
			a.logf("[hivestrike] the engine hung: a tick that began %s ago has not returned; ending the process with exit code %d so that it is restarted",
				ran.Round(time.Second), ExitCodeStuck)
			a.logf("[hivestrike] goroutines at the hang:\n%s", stackTrace())
			if a.opts.Exit != nil {
				a.opts.Exit(ExitCodeStuck)
				return
			}
			os.Exit(ExitCodeStuck)
		}
	}
}
