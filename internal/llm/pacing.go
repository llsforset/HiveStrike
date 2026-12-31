package llm

import (
	"context"
	"math/rand/v2"
	"strings"
	"time"
)

const (
	defaultChalPaceWindow  = 8 * time.Second
	maxChalPaceWindow      = 15 * time.Second
	defaultChalStaggerStep = 1200 * time.Millisecond
	maxChalQueueWait       = 45 * time.Second
)

var defaultMinuteRLBackoffs = []time.Duration{
	6 * time.Second,
	14 * time.Second,
	25 * time.Second,
	32 * time.Second,
}

type chalPacingState struct {
	paceUntil   time.Time
	nextRelease time.Time
	lastLogAt   time.Time
}

func (r *Router) chalKey(challengeID string) string {
	k := strings.TrimSpace(challengeID)
	if k == "" {
		return "_default"
	}
	return k
}

func (r *Router) chalStateLocked(key string) *chalPacingState {
	if r.chalPacing == nil {
		r.chalPacing = make(map[string]*chalPacingState)
	}
	st := r.chalPacing[key]
	if st == nil {
		st = &chalPacingState{}
		r.chalPacing[key] = st
	}
	return st
}

func (r *Router) minuteRLBackoffs() []time.Duration {
	r.mu.Lock()
	custom := r.minuteRLSchedule
	r.mu.Unlock()
	if len(custom) > 0 {
		return custom
	}
	return defaultMinuteRLBackoffs
}

func (r *Router) chalPacingDurations() (paceWin, stagger time.Duration) {
	r.mu.Lock()
	pw, sg := r.chalPaceWindow, r.chalStaggerStep
	r.mu.Unlock()
	if pw <= 0 {
		pw = defaultChalPaceWindow
	}
	if sg <= 0 {
		sg = defaultChalStaggerStep
	}
	return pw, sg
}

// rateLimitBackoffDelay computes the cross-window retry delay with jitter for
// a minute-level TPM/RPM 429 error so in-flight operators survive the minute
// reset instead of dying mid-turn.
func (r *Router) rateLimitBackoffDelay(attempt int, retryAfter time.Duration) time.Duration {
	sched := r.minuteRLBackoffs()
	idx := attempt
	if idx < 0 {
		idx = 0
	}
	if idx >= len(sched) {
		idx = len(sched) - 1
	}
	base := sched[idx]
	// Add 0..35% jitter to break stampedes across concurrent operators.
	jitter := time.Duration(0)
	if span := int64(base) * 35 / 100; span > 0 {
		jitter = time.Duration(rand.Int64N(span))
	}
	wait := base + jitter
	if retryAfter > wait {
		wait = retryAfter
	}
	if wait > 45*time.Second {
		wait = 45 * time.Second
	}
	return wait
}

// waitChallengePacing enforces strictly per-challenge 429 pacing and staggered
// release without reducing concurrency or affecting any other challenge.
func (r *Router) waitChallengePacing(ctx context.Context, challengeID string) error {
	key := r.chalKey(challengeID)
	_, stagger := r.chalPacingDurations()

	now := time.Now()
	r.mu.Lock()
	st := r.chalPacing[key]
	if st == nil {
		r.mu.Unlock()
		return nil
	}
	var wait time.Duration
	maxSlot := now.Add(maxChalQueueWait)
	if now.Before(st.paceUntil) {
		slot := st.paceUntil
		if st.nextRelease.After(slot) {
			slot = st.nextRelease
		}
		if slot.After(maxSlot) {
			slot = maxSlot
		}
		next := slot.Add(stagger)
		if next.After(maxSlot) {
			next = maxSlot
		}
		st.nextRelease = next
		wait = time.Until(slot)
	} else if now.Before(st.nextRelease) {
		slot := st.nextRelease
		if slot.After(maxSlot) {
			slot = maxSlot
		}
		next := slot.Add(stagger)
		if next.After(maxSlot) {
			next = maxSlot
		}
		st.nextRelease = next
		wait = time.Until(slot)
	}
	r.mu.Unlock()

	if wait <= 0 {
		return nil
	}
	select {
	case <-time.After(wait):
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// noteChallengeRateLimit sets a short per-challenge pacing window after a
// minute-level 429 without reducing concurrency or impacting other challenges.
func (r *Router) noteChallengeRateLimit(challengeID, profileID string, retryAfter time.Duration) {
	key := r.chalKey(challengeID)
	paceWin, _ := r.chalPacingDurations()
	if retryAfter > paceWin {
		paceWin = retryAfter
	}
	if paceWin > maxChalPaceWindow {
		paceWin = maxChalPaceWindow
	}
	now := time.Now()
	r.mu.Lock()
	st := r.chalStateLocked(key)
	until := now.Add(paceWin)
	if until.After(st.paceUntil) {
		st.paceUntil = until
	}
	shouldLog := st.lastLogAt.IsZero() || now.Sub(st.lastLogAt) >= 15*time.Second
	if shouldLog {
		st.lastLogAt = now
	}
	r.mu.Unlock()

	if shouldLog && r.logf != nil {
		r.logf("[llm] challenge %s hit minute 429 (%s): per-challenge pacing=%s (backoff only, no concurrency reduction)",
			key, profileID, paceWin.Round(time.Millisecond))
	}
}
