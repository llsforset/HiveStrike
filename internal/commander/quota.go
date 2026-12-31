package commander

import (
	"context"
	"net"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/llsforset/blacklance/internal/board"
)

const (
	DefaultMaxTotalOperators = 15
	SingleHostOperatorCap    = 3
	MultiHostOperatorCap     = 5
)

var rePrivateIPv4 = regexp.MustCompile(`\b(?:10\.\d{1,3}\.\d{1,3}\.(\d{1,3})|192\.168\.\d{1,3}\.(\d{1,3})|172\.(?:1[6-9]|2\d|3[0-1])\.\d{1,3}\.(\d{1,3}))\b`)

// IsStrikeLimitedSingleSurface protects targets with irreversible lockout
// counters (e.g. 3-strike HTTP 423) by strictly capping concurrency to 1.
func IsStrikeLimitedSingleSurface(ch board.Challenge, facts []board.Fact, flagTotal int) bool {
	if len(ch.TargetEndpoints) != 1 || flagTotal > 1 {
		return false
	}
	var sb strings.Builder
	sb.WriteString(strings.ToLower(ch.Title + "\n" + ch.Description))
	for _, f := range facts {
		sb.WriteByte('\n')
		sb.WriteString(strings.ToLower(f.Title + " " + f.Summary))
	}
	text := sb.String()
	for _, kw := range []string{"lockout", "permanently lock", "423 locked", "http 423", "3-strike", "three invalid", "strike budget", "fraud budget"} {
		if strings.Contains(text, kw) {
			return true
		}
	}
	return false
}

// isWideTopology detects whether a challenge spans multiple hosts/flags/services
// (unlocking up to MultiHostOperatorCap=5 instead of SingleHostOperatorCap=3).
func isWideTopology(ch board.Challenge, facts []board.Fact, flagTotal int) bool {
	if flagTotal > 1 || len(ch.TargetEndpoints) > 1 ||
		ch.Track == board.TrackIntranet || ch.Track == board.TrackFullChain || ch.Track == board.TrackSource {
		return true
	}
	hosts := map[string]bool{}
	for _, f := range facts {
		k := strings.ToLower(strings.TrimSpace(f.Kind))
		if k == "foothold" || k == "pivot" || k == "tunnel" {
			return true
		}
		for _, m := range rePrivateIPv4.FindAllStringSubmatch(f.Title+" "+f.Summary, -1) {
			if m[1]+m[2]+m[3] != "1" {
				hosts[m[0]] = true
			}
		}
	}
	return len(hosts) >= 2
}

// ComputeElasticQuota determines the exact target operator concurrency for one
// workspace strictly from real demand (running + unclaimed orthogonal Intel
// signals), bounded by single-host (3) / multi-host (5) caps, strike-limit
// protection, adaptive target throttling, and the global pool cap (15).
//
// Core invariant: starts at 1 unified Operator when no orthogonal Intel exists,
// expanding only when >=2 distinct unclaimed leads appear in Intel/Vault.
func ComputeElasticQuota(
	ctx context.Context,
	b *board.Board,
	ch board.Challenge,
	running int,
	globalFree int,
	cfg CommanderConfig,
	flagTotal int,
	latencyCap int,
	now time.Time,
) int {
	maxPerChal := cfg.MaxOperatorsPerChallenge
	if maxPerChal <= 0 {
		maxPerChal = MultiHostOperatorCap
	}
	var facts []board.Fact
	unclaimed := 0
	if b != nil {
		facts, _ = b.ListFacts(ctx, ch.ID, 64)
		unclaimed = b.CountUnclaimedOrthogonalSignals(ctx, ch.ID, now)
	}
	if IsStrikeLimitedSingleSurface(ch, facts, flagTotal) {
		return 1
	}

	// Workspace cap: 3 for single-host/single-flag, up to 5 for wide/multi-flag.
	wsCap := SingleHostOperatorCap
	if isWideTopology(ch, facts, flagTotal) {
		wsCap = maxPerChal
	}
	if wsCap > maxPerChal {
		wsCap = maxPerChal
	}
	if latencyCap > 0 && wsCap > latencyCap {
		wsCap = latencyCap
	}
	if stallCap := stallQuotaCap(ch, cfg.ChallengeBudget); stallCap > 0 && wsCap > stallCap {
		wsCap = stallCap
	}
	if wsCap < 1 {
		wsCap = 1
	}

	// Demand-driven scaling: start with 1; expand strictly by unclaimed orthogonal
	// signals so idle/redundant workers are never spawned onto a single path.
	desired := 1
	if running > 0 {
		desired = running + unclaimed
	} else if unclaimed >= 2 {
		desired = unclaimed
	}
	if desired > wsCap {
		desired = wsCap
	}
	// Respect global semaphore pool (default 15).
	maxAllowed := running + globalFree
	if maxAllowed < running {
		maxAllowed = running
	}
	if desired > maxAllowed {
		desired = maxAllowed
	}
	if desired < 0 {
		desired = 0
	}
	return desired
}

// PeerTargetIPs collects the active IP addresses of sibling running challenges
// so egress policy guards physically prevent cross-challenge traffic.
func PeerTargetIPs(challenges []board.Challenge, excludeID string) []string {
	seen := map[string]bool{}
	var out []string
	for _, c := range challenges {
		if c.ID == excludeID || c.Status == board.StatusSolved || c.Status == board.StatusParked {
			continue
		}
		for _, ep := range c.TargetEndpoints {
			if ip := extractHostIP(ep); ip != "" && !seen[ip] {
				seen[ip] = true
				out = append(out, ip)
			}
		}
	}
	return out
}

func extractHostIP(ep string) string {
	raw := strings.TrimSpace(ep)
	if raw == "" {
		return ""
	}
	if strings.Contains(raw, "://") {
		if u, err := url.Parse(raw); err == nil {
			raw = u.Hostname()
		}
	}
	if host, _, err := net.SplitHostPort(raw); err == nil {
		raw = host
	}
	if ip := net.ParseIP(raw); ip != nil {
		return ip.String()
	}
	return ""
}

// RewriteStaleTargetsExcept replaces stale IP addresses inside text when a
// container restarts on a new IP, preserving allowed endpoints.
func RewriteStaleTargetsExcept(text string, currentEndpoints []string) string {
	if text == "" || len(currentEndpoints) == 0 {
		return text
	}
	curIP := extractHostIP(currentEndpoints[0])
	if curIP == "" {
		return text
	}
	allowed := map[string]bool{curIP: true}
	for _, ep := range currentEndpoints {
		if ip := extractHostIP(ep); ip != "" {
			allowed[ip] = true
		}
	}
	return rePrivateIPv4.ReplaceAllStringFunc(text, func(m string) string {
		if allowed[m] || strings.HasSuffix(m, ".1") {
			return m
		}
		return curIP
	})
}
