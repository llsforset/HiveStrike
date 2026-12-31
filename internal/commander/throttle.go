package commander

import (
	"context"
	"log"
	"time"

	"github.com/llsforset/blacklance/internal/board"
)

const (
	targetHealthProbeInterval = 20 * time.Second
	targetHealthSlowThreshold = 3 * time.Second
	targetHealthFastThreshold = 1500 * time.Millisecond
	targetHealthDeadThreshold = 2 * time.Minute
	targetHealthRecoverProbes = 3
)

type targetHealthState struct {
	lastProbeAt     time.Time
	unhealthySince  time.Time
	consecutiveBad  int
	consecutiveSlow int
	consecutiveGood int
	workerCap       int
	probeInFlight   bool
	pendingReset    bool
	probeGen        uint64
}

func (q *Commander) SetTargetLatencyProbe(fn func(ctx context.Context, endpoints []string) (bool, time.Duration)) {
	q.mu.Lock()
	q.latencyProbe = fn
	q.mu.Unlock()
}

func (q *Commander) targetWorkerCap(challengeID string) int {
	q.mu.Lock()
	defer q.mu.Unlock()
	if st := q.targetHealth[challengeID]; st != nil && st.workerCap > 0 {
		return st.workerCap
	}
	return 0
}

func (q *Commander) resetTargetHealthState(challengeID string) {
	q.mu.Lock()
	delete(q.targetHealth, challengeID)
	q.mu.Unlock()
}

// scheduleTargetHealthProbe runs async non-blocking target liveness/latency
// probing (singleflight per challenge). Returns true when a target has been
// continuously unreachable for >=2m and requires a container reset.
func (q *Commander) scheduleTargetHealthProbe(ctx context.Context, c board.Challenge, now time.Time) bool {
	if len(c.TargetEndpoints) == 0 {
		return false
	}
	q.mu.Lock()
	lprobe := q.latencyProbe
	hcheck := q.healthCheck
	if lprobe == nil && hcheck == nil {
		q.mu.Unlock()
		return false
	}
	if q.targetHealth == nil {
		q.targetHealth = make(map[string]*targetHealthState)
	}
	st := q.targetHealth[c.ID]
	if st == nil {
		st = &targetHealthState{}
		q.targetHealth[c.ID] = st
	}
	if st.pendingReset {
		st.pendingReset = false
		q.mu.Unlock()
		return true
	}
	if st.probeInFlight || (!st.lastProbeAt.IsZero() && now.Sub(st.lastProbeAt) < targetHealthProbeInterval) {
		q.mu.Unlock()
		return false
	}
	st.probeInFlight = true
	st.lastProbeAt = now
	st.probeGen++
	gen := st.probeGen
	eps := append([]string(nil), c.TargetEndpoints...)
	q.mu.Unlock()

	go func() {
		pctx, cancel := context.WithTimeout(ctx, 8*time.Second)
		defer cancel()
		ok := true
		var lat time.Duration
		if lprobe != nil {
			ok, lat = lprobe(pctx, eps)
		} else if hcheck != nil {
			t0 := time.Now()
			ok = hcheck(pctx, eps)
			lat = time.Since(t0)
		}

		q.mu.Lock()
		defer q.mu.Unlock()
		cur := q.targetHealth[c.ID]
		if cur == nil || cur.probeGen != gen {
			return
		}
		cur.probeInFlight = false
		ts := time.Now()
		if !ok {
			cur.consecutiveGood = 0
			cur.consecutiveBad++
			if cur.unhealthySince.IsZero() {
				cur.unhealthySince = ts
			}
			if cur.consecutiveBad >= 2 {
				cur.workerCap = 1
			}
			if ts.Sub(cur.unhealthySince) >= targetHealthDeadThreshold {
				cur.pendingReset = true
				log.Printf("[commander] target %s continuously unreachable for %s; scheduling reset", c.ID, ts.Sub(cur.unhealthySince).Round(time.Second))
			}
			return
		}
		cur.unhealthySince = time.Time{}
		cur.consecutiveBad = 0
		if lat >= targetHealthSlowThreshold {
			cur.consecutiveSlow++
			cur.consecutiveGood = 0
			if cur.consecutiveSlow >= 2 {
				cur.workerCap = 1
			} else if cur.workerCap == 0 || cur.workerCap > 2 {
				cur.workerCap = 2
			}
		} else if lat <= targetHealthFastThreshold {
			cur.consecutiveSlow = 0
			cur.consecutiveGood++
			if cur.workerCap > 0 && cur.consecutiveGood >= targetHealthRecoverProbes {
				cur.workerCap = 0
			}
		}
	}()
	return false
}
