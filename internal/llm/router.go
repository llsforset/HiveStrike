package llm

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/llsforset/HiveStrike/internal/config"
)

// ErrExhausted means every candidate profile refused or is cooling down. A bee
// that ends with it made no progress for infrastructure reasons.
var ErrExhausted = errors.New("all llm profiles exhausted")

const maxCooldownWait = 3 * time.Minute

type Router struct {
	profiles []config.ModelProfile
	recorder TokenRecorder
	// logf receives a line for each call the gateway did not serve and for
	// each moment a profile is put into cooldown. Nil means nothing is
	// written. SetLogf sets it while the engine is wired.
	logf func(format string, args ...any)

	mu       sync.Mutex
	cooldown map[string]time.Time
	streaks  map[string]int
	sems     map[string]chan struct{}
}

func NewRouter(profiles []config.ModelProfile, recorder TokenRecorder) *Router {
	return &Router{
		profiles: profiles,
		recorder: recorder,
		cooldown: make(map[string]time.Time),
		streaks:  make(map[string]int),
		sems:     make(map[string]chan struct{}),
	}
}

// SetLogf says where the router writes why a call failed. A failed call is in
// no other record: the token ledger holds the calls that were served, and the
// bee's own log says only that its profiles are exhausted.
func (r *Router) SetLogf(fn func(format string, args ...any)) {
	if fn != nil {
		r.logf = fn
	}
}

// noteFailure writes one line about a call the gateway did not serve: which
// tier and profile, for which bee, and what the gateway answered. The answer
// is cut, for a gateway's error can carry the whole request back.
func (r *Router) noteFailure(p config.ModelProfile, req CompletionRequest, err error, attempt int) {
	if r.logf == nil {
		return
	}
	body := err.Error()
	if n := strings.IndexAny(body, "\n"); n >= 0 {
		body = body[:n]
	}
	if len(body) > 300 {
		body = body[:300] + "…"
	}
	r.logf("[llm] a call of tier %s was not served: profile=%s bee=%s attempt=%d: %s", req.Tier, p.ID, req.BeeID, attempt+1, body)
}

func (r *Router) Profiles() []config.ModelProfile {
	return append([]config.ModelProfile(nil), r.profiles...)
}

func (r *Router) ProfilesByTier(tier string) []config.ModelProfile {
	var out []config.ModelProfile
	for _, p := range r.profiles {
		if p.Tier == tier {
			out = append(out, p)
		}
	}
	return out
}

// WindowForTier is the smallest context window among the profiles a request can
// land on, so compaction is never planned against a window it may not get.
func (r *Router) WindowForTier(tier, pinnedProfileID string) int {
	win := 0
	for _, p := range r.candidates(CompletionRequest{Tier: tier, PinnedProfileID: pinnedProfileID}) {
		if p.ContextWindow > 0 && (win == 0 || p.ContextWindow < win) {
			win = p.ContextWindow
		}
	}
	return win
}

// Available reports whether a bee can be sent right now. It is what the
// queen asks before it decides, and while it is false the queen holds the
// ladder: bees sent into an outage only burn every challenge's active budget.
//
// The answer is about the fast tier. A request falls to a lower tier (reason
// to code to fast, code to fast) and never to a higher one, and the scout of
// every challenge is sent with the fast tier. So a profile of the fast tier
// that can take a request means every request can be served, and without one
// the scouts cannot be served at all: while any other profile was well the
// answer used to be yes, and the queen sent a scout a second, each of which
// ended at once with no profile for its tier.
func (r *Router) Available() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := time.Now()
	for _, p := range r.profiles {
		if p.Tier != "fast" {
			continue
		}
		if until, ok := r.cooldown[p.ID]; !ok || now.After(until) {
			return true
		}
	}
	return false
}

func (r *Router) candidates(req CompletionRequest) []config.ModelProfile {
	if req.PinnedProfileID != "" {
		for _, p := range r.profiles {
			if p.ID == req.PinnedProfileID {
				return []config.ModelProfile{p}
			}
		}
		return nil
	}
	var out []config.ModelProfile
	for _, p := range r.profiles {
		if p.Tier == req.Tier {
			out = append(out, p)
		}
	}
	var lower []string
	switch req.Tier {
	case "reason":
		lower = []string{"code", "fast"}
	case "code":
		lower = []string{"fast"}
	}
	for _, tier := range lower {
		for _, p := range r.profiles {
			if p.Tier == tier {
				out = append(out, p)
			}
		}
	}
	return out
}

// waitForCandidate blocks while every candidate is cooling down instead of
// failing the bee. It gives up after maxCooldownWait or when ctx ends.
func (r *Router) waitForCandidate(ctx context.Context, cands []config.ModelProfile) error {
	deadline := time.Now().Add(maxCooldownWait)
	for {
		r.mu.Lock()
		soonest := time.Duration(0)
		ready := false
		for _, p := range cands {
			until, ok := r.cooldown[p.ID]
			if !ok || time.Now().After(until) {
				ready = true
				break
			}
			if wait := time.Until(until); soonest == 0 || wait < soonest {
				soonest = wait
			}
		}
		r.mu.Unlock()
		if ready {
			return nil
		}
		if time.Now().Add(soonest).After(deadline) {
			return fmt.Errorf("%w: every profile is cooling down for at least %s", ErrExhausted, soonest.Round(time.Second))
		}
		if soonest > 5*time.Second {
			soonest = 5 * time.Second
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(soonest):
		}
	}
}

func (r *Router) Complete(ctx context.Context, req CompletionRequest) (*CompletionResponse, error) {
	cands := r.candidates(req)
	if len(cands) == 0 {
		return nil, fmt.Errorf("no llm profile configured for tier=%q", req.Tier)
	}
	if err := r.waitForCandidate(ctx, cands); err != nil {
		return nil, err
	}
	var lastErr error
	for _, p := range cands {
		if r.inCooldown(p.ID) {
			continue
		}
		for attempt := 0; attempt < 3; attempt++ {
			if err := r.acquire(ctx, p); err != nil {
				return nil, err
			}
			resp, err := callOpenAICompat(ctx, defaultHTTPClient, p, req)
			r.release(p)
			if err == nil {
				r.recordSuccess(p.ID)
				fillEstimatedUsage(resp, req)
				if r.recorder != nil {
					cost := (float64(resp.PromptTokens)*p.InputCostPer1M + float64(resp.CompletionTokens)*p.OutputCostPer1M) / 1e6
					r.recorder.RecordTokens(ctx, req.ChallengeID, req.BeeID, p.ID, p.Tier, resp.PromptTokens, resp.CompletionTokens, cost)
				}
				return resp, nil
			}
			lastErr = err
			r.noteFailure(p, req, err, attempt)
			ae, ok := isAPIError(err)
			if ok && ae.QuotaExhausted {
				r.tripCircuit(p.ID, 30*time.Minute)
				break
			}
			if ok && ae.Committed {
				break
			}
			if ok && ae.Retryable && attempt < 2 {
				select {
				case <-ctx.Done():
					return nil, ctx.Err()
				case <-time.After(time.Duration(500*(1<<attempt)) * time.Millisecond):
				}
				continue
			}
			r.recordFailure(p.ID)
			break
		}
	}
	if lastErr == nil {
		lastErr = errors.New("no candidate profile was tried")
	}
	return nil, fmt.Errorf("%w: %w", ErrExhausted, lastErr)
}

// LostAnswer reports whether a failed call lost its answer on the way: the
// stream had started when it broke, or the connection never carried anything.
// Nothing is executed from an answer until it is complete, so sending such a
// request again has no side effect. A gateway that refused to serve at all,
// for want of quota or because the request is invalid, did not lose anything.
func LostAnswer(err error) bool {
	ae, ok := isAPIError(err)
	return ok && !ae.QuotaExhausted && (ae.Committed || ae.StatusCode == 0)
}

// fillEstimatedUsage keeps the token ledger meaningful when a gateway sends no
// usage block in the stream: the reason-tier quota lock is driven by that ledger.
func fillEstimatedUsage(resp *CompletionResponse, req CompletionRequest) {
	if resp.PromptTokens <= 0 {
		resp.PromptTokens = EstimateTokens(req.Messages, req.Tools)
	}
	if resp.CompletionTokens <= 0 {
		out := resp.Content + resp.Reasoning
		for _, tc := range resp.ToolCalls {
			out += tc.Name + tc.Arguments
		}
		resp.CompletionTokens = EstimateTokens([]Message{{Content: out}}, nil)
	}
}

func (r *Router) acquire(ctx context.Context, p config.ModelProfile) error {
	n := p.MaxConcurrency
	if n <= 0 {
		n = 2
	}
	r.mu.Lock()
	sem, ok := r.sems[p.ID]
	if !ok {
		sem = make(chan struct{}, n)
		r.sems[p.ID] = sem
	}
	r.mu.Unlock()
	select {
	case sem <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (r *Router) release(p config.ModelProfile) {
	r.mu.Lock()
	sem := r.sems[p.ID]
	r.mu.Unlock()
	if sem == nil {
		return
	}
	select {
	case <-sem:
	default:
	}
}

func (r *Router) inCooldown(id string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	until, ok := r.cooldown[id]
	return ok && time.Now().Before(until)
}

func (r *Router) tripCircuit(id string, d time.Duration) {
	r.mu.Lock()
	r.cooldown[id] = time.Now().Add(d)
	r.mu.Unlock()
	if r.logf != nil {
		r.logf("[llm] profile %s is cooling down for %s: its quota is spent", id, d)
	}
}

func (r *Router) recordSuccess(id string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.streaks[id] = 0
}

func (r *Router) recordFailure(id string) {
	r.mu.Lock()
	r.streaks[id]++
	if r.streaks[id] < 3 {
		r.mu.Unlock()
		return
	}
	r.cooldown[id] = time.Now().Add(2 * time.Minute)
	r.streaks[id] = 0
	r.mu.Unlock()
	// A profile in cooldown takes the queen's ladder with it when it is of
	// the fast tier, so the moment is written to the log.
	if r.logf != nil {
		r.logf("[llm] profile %s is cooling down for %s after three failed calls in a row", id, 2*time.Minute)
	}
}
