package app

import (
	"fmt"
	"strings"
	"sync"
)

// logLines keeps what an engine says in its log, for a test to read. The
// engine logs from its own goroutines, the commander's and every operator's, while the
// test reads from its own; the lock is what keeps those two apart. A
// strings.Builder written and read without it was the only race the race
// detector found in a whole run of the tree, and it was in a test.
type logLines struct {
	mu     sync.Mutex
	lines  []string
	wake   chan struct{} // one token whenever a line arrives; never blocks
	wakeOn bool
}

// newLogLines is an empty log. It does not wake a waiter; wake makes it do so.
func newLogLines() *logLines { return &logLines{} }

// logf is the function to hand to Options.Logf.
func (l *logLines) logf(format string, args ...any) {
	line := fmt.Sprintf(format, args...)
	l.mu.Lock()
	l.lines = append(l.lines, line)
	l.mu.Unlock()
	if l.wakeOn {
		select {
		case l.wake <- struct{}{}:
		default:
		}
	}
}

// text is everything logged so far, one line per entry.
func (l *logLines) text() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.Join(l.lines, "\n") + "\n"
}

// has says whether a line logged so far holds part.
func (l *logLines) has(part string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, line := range l.lines {
		if strings.Contains(line, part) {
			return true
		}
	}
	return false
}

// at is where a line holding part was logged, counting from zero, or -1.
func (l *logLines) at(part string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	for i, line := range l.lines {
		if strings.Contains(line, part) {
			return i
		}
	}
	return -1
}

// last returns the last line logged so far that holds part, or "".
func (l *logLines) last(part string) string {
	l.mu.Lock()
	defer l.mu.Unlock()
	for i := len(l.lines) - 1; i >= 0; i-- {
		if strings.Contains(l.lines[i], part) {
			return l.lines[i]
		}
	}
	return ""
}

// all returns every line logged so far that holds part, oldest first.
func (l *logLines) all(part string) []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []string
	for _, line := range l.lines {
		if strings.Contains(line, part) {
			out = append(out, line)
		}
	}
	return out
}

// count is how many lines logged so far hold part.
func (l *logLines) count(part string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	n := 0
	for _, line := range l.lines {
		if strings.Contains(line, part) {
			n++
		}
	}
	return n
}
