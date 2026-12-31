package llm

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/llsforset/blacklance/internal/config"
)

// ErrExhausted means every candidate profile refused or is cooling down. A operator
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
	apiKeys  map[string]string // optional in-memory/UI key overrides by profile ID

	// Strictly per-challenge 429 pacing & AIMD concurrency state so one heavy
	// challenge hitting minute TPM limits never throttles other challenges.
	chalPacing       map[string]*chalPacingState
	minuteRLSchedule []time.Duration // optional test override
	chalPaceWindow   time.Duration   // optional test override
	chalStaggerStep  time.Duration   // optional test override
}

func NewRouter(profiles []config.ModelProfile, recorder TokenRecorder) *Router {
	return &Router{
		profiles: append([]config.ModelProfile(nil), profiles...),
		recorder: recorder,
		cooldown: make(map[string]time.Time),
		streaks:  make(map[string]int),
		sems:     make(map[string]chan struct{}),
		apiKeys:  make(map[string]string),
	}
}

// SetLogf says where the router writes why a call failed. A failed call is in
// no other record: the token ledger holds the calls that were served, and the
// operator's own log says only that its profiles are exhausted.
func (r *Router) SetLogf(fn func(format string, args ...any)) {
	if fn != nil {
		r.logf = fn
	}
}

// noteFailure writes one line about a call the gateway did not serve: which
// tier and profile, for which operator, and what the gateway answered. The answer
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
	r.logf("[llm] a call of tier %s was not served: profile=%s operator=%s attempt=%d: %s", req.Tier, p.ID, req.OperatorID, attempt+1, body)
}

func (r *Router) Profiles() []config.ModelProfile {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]config.ModelProfile(nil), r.profiles...)
}

// SetProfiles atomically replaces the active model profiles and rebuilds
// semaphores for profiles whose MaxConcurrency changed (in-flight callers hold
// a release closure to the exact channel they acquired).
func (r *Router) SetProfiles(profiles []config.ModelProfile) {
	r.mu.Lock()
	defer r.mu.Unlock()
	next := append([]config.ModelProfile(nil), profiles...)
	keep := make(map[string]int, len(next))
	for _, p := range next {
		n := effectiveConcurrency(p.MaxConcurrency)
		keep[p.ID] = n
		if cur, ok := r.sems[p.ID]; ok && cap(cur) != n {
			r.sems[p.ID] = make(chan struct{}, n)
		}
	}
	for id := range r.sems {
		if _, ok := keep[id]; !ok {
			delete(r.sems, id)
		}
	}
	r.profiles = next
}

// SetAPIKey stores an optional runtime API key override for a profile ID.
func (r *Router) SetAPIKey(profileID, key string) {
	if profileID == "" {
		return
	}
	r.mu.Lock()
	if r.apiKeys == nil {
		r.apiKeys = make(map[string]string)
	}
	if key == "" {
		delete(r.apiKeys, profileID)
	} else {
		r.apiKeys[profileID] = key
	}
	r.mu.Unlock()
}

// APIKeysSnapshot returns a copy of stored runtime API key overrides.
func (r *Router) APIKeysSnapshot() map[string]string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make(map[string]string, len(r.apiKeys))
	for k, v := range r.apiKeys {
		out[k] = v
	}
	return out
}

// HasAPIKey reports whether a profile currently has either an override key or
// a non-empty environment variable set.
func (r *Router) HasAPIKey(p config.ModelProfile) bool {
	r.mu.Lock()
	_, hasOverride := r.apiKeys[p.ID]
	r.mu.Unlock()
	if hasOverride {
		return true
	}
	return p.APIKeyEnv != "" && os.Getenv(p.APIKeyEnv) != ""
}

// CooldownUntil returns the Unix timestamp until which profile id is cooling
// down, or 0 if it is currently ready.
func (r *Router) CooldownUntil(id string) int64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	if until, ok := r.cooldown[id]; ok && time.Now().Before(until) {
		return until.Unix()
	}
	return 0
}

// TestProfile performs a minimal non-ledger connectivity probe against p.
func (r *Router) TestProfile(ctx context.Context, p config.ModelProfile, keyOverride string) (time.Duration, error) {
	if keyOverride == "" {
		r.mu.Lock()
		keyOverride = r.apiKeys[p.ID]
		r.mu.Unlock()
	}
	hc := &http.Client{Timeout: 25 * time.Second}
	start := time.Now()
	_, err := callOpenAICompatWithKey(ctx, hc, p, CompletionRequest{
		Tier:       p.Tier,
		MaxTokens:  16,
		SkipLedger: true,
		Messages:   []Message{{Role: "user", Content: "Reply with OK."}},
	}, keyOverride)
	return time.Since(start), err
}

func (r *Router) ProfilesByTier(tier string) []config.ModelProfile {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []config.ModelProfile
	for _, p := range r.profiles {
		if p.Tier == tier {
			out = append(out, p)
		}
	}
	return out
}

// CanonicalModelKey normalizes a configured model identifier so duplicate
// profiles serving the same underlying model across tiers or backup gateways
// (e.g. "jd/deepseek-v4.1-flash-1214" vs "deepseek-v4.1-flash-1214") collapse
// to a single canonical key.
func CanonicalModelKey(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		return ""
	}
	if idx := strings.LastIndexByte(s, '/'); idx >= 0 && idx+1 < len(s) {
		s = s[idx+1:]
	}
	return s
}

// DistinctPlanningProfiles returns healthy (non-cooling-down) profile IDs
// across planning-capable tiers ("code" first, then "reason"), deduplicated by
// canonical underlying model identity.
func (r *Router) DistinctPlanningProfiles() []string {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	now := time.Now()
	seen := make(map[string]bool, len(r.profiles))
	var out []string
	for _, tier := range []string{"code", "reason"} {
		for _, p := range r.profiles {
			if p.Tier != tier || p.ID == "" {
				continue
			}
			if until, ok := r.cooldown[p.ID]; ok && now.Before(until) {
				continue
			}
			key := CanonicalModelKey(p.Model)
			if key == "" {
				key = strings.ToLower(strings.TrimSpace(p.ID))
			}
			if seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, p.ID)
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

// TierUsesThinking reports whether the primary candidate profile for (tier,
// pinnedProfileID) explicitly enables native reasoning/thinking mode.
func (r *Router) TierUsesThinking(tier, pinnedProfileID string) bool {
	if r == nil {
		return false
	}
	cands := r.candidates(CompletionRequest{Tier: tier, PinnedProfileID: pinnedProfileID})
	if len(cands) == 0 {
		return false
	}
	p := cands[0]
	return strings.EqualFold(strings.TrimSpace(p.ThinkingType), "enabled") ||
		(p.EnableThinking != nil && *p.EnableThinking) ||
		strings.TrimSpace(p.ReasoningEffort) != ""
}

// TierSupportsVision reports whether the primary candidate profile for (tier,
// pinnedProfileID) declares multimodal image input support.
func (r *Router) TierSupportsVision(tier, pinnedProfileID string) bool {
	if r == nil {
		return false
	}
	cands := r.candidates(CompletionRequest{Tier: tier, PinnedProfileID: pinnedProfileID})
	if len(cands) == 0 {
		return false
	}
	return cands[0].SupportsVision
}

// Available reports whether a operator can be sent right now. It is what the
// commander asks before it decides, and while it is false the commander holds the
// ladder: operators sent into an outage only burn every challenge's active budget.
//
// The answer is about the fast tier. A request falls to a lower tier (reason
// to code to fast, code to fast) and never to a higher one, and the scout of
// every challenge is sent with the fast tier. So a profile of the fast tier
// that can take a request means every request can be served, and without one
// the scouts cannot be served at all: while any other profile was well the
// answer used to be yes, and the commander sent a scout a second, each of which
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
	r.mu.Lock()
	profiles := append([]config.ModelProfile(nil), r.profiles...)
	load := make(map[string]int, len(profiles))
	for _, p := range profiles {
		if sem := r.sems[p.ID]; sem != nil {
			load[p.ID] = len(sem)
		}
	}
	r.mu.Unlock()
	if req.PinnedProfileID != "" {
		for _, p := range profiles {
			if p.ID == req.PinnedProfileID {
				return []config.ModelProfile{p}
			}
		}
		return nil
	}
	// Balance across multiple profiles in the same tier by lowest active load,
	// preserving configured priority order on equal load (e.g. primary before
	// backup when idle).
	pickTier := func(tier string) []config.ModelProfile {
		var list []config.ModelProfile
		for _, p := range profiles {
			if p.Tier == tier {
				list = append(list, p)
			}
		}
		if len(list) > 1 {
			sort.SliceStable(list, func(i, j int) bool {
				return load[list[i].ID] < load[list[j].ID]
			})
		}
		return list
	}
	out := pickTier(req.Tier)
	var lower []string
	switch req.Tier {
	case "reason":
		lower = []string{"code", "fast"}
	case "code":
		lower = []string{"fast"}
	}
	for _, tier := range lower {
		out = append(out, pickTier(tier)...)
	}
	return out
}

// waitForCandidate blocks while every candidate is cooling down instead of
// failing the operator. It gives up after maxCooldownWait or when ctx ends.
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
	rateLimitedModels := make(map[string]bool)
	for _, p := range cands {
		if r.inCooldown(p.ID) {
			continue
		}
		modelKey := CanonicalModelKey(p.Model)
		if modelKey != "" && rateLimitedModels[modelKey] {
			continue
		}
		maxAttempts := 3
		for attempt := 0; attempt < maxAttempts; attempt++ {
			if err := r.waitChallengePacing(ctx, req.ChallengeID); err != nil {
				return nil, err
			}
			rel, err := r.acquire(ctx, p)
			if err != nil {
				return nil, err
			}
			r.mu.Lock()
			keyOverride := r.apiKeys[p.ID]
			r.mu.Unlock()
			resp, err := callOpenAICompatWithKey(ctx, defaultHTTPClient, p, req, keyOverride)
			rel()
			if err == nil {
				if !req.SkipCircuit {
					r.recordSuccess(p.ID)
				}
				fillEstimatedUsage(resp, req)
				if r.recorder != nil && !req.SkipLedger {
					cost := (float64(resp.PromptTokens)*p.InputCostPer1M + float64(resp.CompletionTokens)*p.OutputCostPer1M) / 1e6
					r.recorder.RecordTokens(ctx, req.ChallengeID, req.OperatorID, p.ID, p.Tier, resp.PromptTokens, resp.CompletionTokens, cost)
				}
				return resp, nil
			}
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			lastErr = err
			r.noteFailure(p, req, err, attempt)
			ae, ok := isAPIError(err)
			if ok && ae.QuotaExhausted {
				if !req.SkipCircuit {
					r.tripCircuit(p.ID, 30*time.Minute)
				}
				break
			}
			if ok && ae.Committed {
				break
			}
			if ok && ae.StatusCode == http.StatusBadRequest {
				// 400 is a malformed request; do not cascade across lower tiers
				// or trip their cooldown streaks.
				return nil, fmt.Errorf("%w: %w", ErrExhausted, lastErr)
			}
			if ok && ae.MinuteRateLimit {
				// Minute-window TPM/RPM 429: apply strictly per-challenge pacing
				// and cross-window exponential backoff without tripping the global
				// 2-minute profile circuit breaker for other challenges.
				r.noteChallengeRateLimit(req.ChallengeID, p.ID, ae.RetryAfter)
				if maxAttempts < 5 {
					maxAttempts = 5
				}
				if attempt < maxAttempts-1 {
					wait := r.rateLimitBackoffDelay(attempt, ae.RetryAfter)
					select {
					case <-ctx.Done():
						return nil, ctx.Err()
					case <-time.After(wait):
					}
					continue
				}
				if modelKey != "" {
					rateLimitedModels[modelKey] = true
				}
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
			if !req.SkipCircuit {
				r.recordFailure(p.ID)
			}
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

func effectiveConcurrency(n int) int {
	if n <= 0 {
		// Default 16 so the 15-operator dynamic pool is never artificially
		// bottlenecked at 2 when max_concurrency is omitted/0.
		return 16
	}
	return n
}

func (r *Router) acquire(ctx context.Context, p config.ModelProfile) (func(), error) {
	n := effectiveConcurrency(p.MaxConcurrency)
	r.mu.Lock()
	sem, ok := r.sems[p.ID]
	if !ok {
		sem = make(chan struct{}, n)
		r.sems[p.ID] = sem
	}
	r.mu.Unlock()
	select {
	case sem <- struct{}{}:
		var once sync.Once
		return func() {
			once.Do(func() {
				select {
				case <-sem:
				default:
				}
			})
		}, nil
	case <-ctx.Done():
		return nil, ctx.Err()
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
	// A profile in cooldown takes the commander's ladder with it when it is of
	// the fast tier, so the moment is written to the log.
	if r.logf != nil {
		r.logf("[llm] profile %s is cooling down for %s after three failed calls in a row", id, 2*time.Minute)
	}
}
