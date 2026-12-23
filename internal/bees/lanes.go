package bees

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/llsforset/HiveStrike/internal/firewall"
	"github.com/llsforset/HiveStrike/internal/llm"
	"github.com/llsforset/HiveStrike/internal/runtime"
)

const (
	probeCacheTTL         = 10 * time.Minute
	shortProbeCacheTTL    = 2 * time.Minute
	maxHeavyPerChallenge  = 1
	destructiveLockTTL    = 60 * time.Second
	maxCachedProbesPerCh  = 512
	maxDedupSummaryLength = 260
)

type cachedProbe struct {
	beeID     string
	artID     string
	summary   string
	expiresAt time.Time
}

type destLock struct {
	beeID     string
	reason    string
	expiresAt time.Time
}

// laneCoordinator enforces per-challenge runtime isolation between concurrent
// operators: active (lane, scope_key) leases, semantic read-only command
// deduplication, heavy-tool concurrency caps, destructive action locks, and
// per-challenge proxy authentication tokens.
type laneCoordinator struct {
	mu          sync.Mutex
	activeLanes map[string]map[string]string
	probeCache  map[string]map[string]cachedProbe
	heavySems   map[string]chan struct{}
	destLocks   map[string]destLock
	proxyURLs   map[string]string
	dedupHits   atomic.Int64
}

func newLaneCoordinator() *laneCoordinator {
	return &laneCoordinator{
		activeLanes: make(map[string]map[string]string),
		probeCache:  make(map[string]map[string]cachedProbe),
		heavySems:   make(map[string]chan struct{}),
		destLocks:   make(map[string]destLock),
		proxyURLs:   make(map[string]string),
	}
}

func laneKey(lane, scopeKey string) string {
	return strings.ToLower(strings.TrimSpace(lane)) + "|" + strings.ToLower(strings.TrimSpace(scopeKey))
}

// AcquireLane reserves (lane, scopeKey) on challengeID if unoccupied. Returns
// true when lane is empty (unlaned operator) or reservation succeeds.
func (lc *laneCoordinator) AcquireLane(challengeID, lane, scopeKey, owner string) bool {
	if lc == nil || strings.TrimSpace(lane) == "" {
		return true
	}
	k := laneKey(lane, scopeKey)
	lc.mu.Lock()
	defer lc.mu.Unlock()
	m := lc.activeLanes[challengeID]
	if m == nil {
		m = make(map[string]string)
		lc.activeLanes[challengeID] = m
	}
	if _, busy := m[k]; busy {
		return false
	}
	m[k] = owner
	return true
}

// ReleaseLane frees (lane, scopeKey) on challengeID when held by owner.
func (lc *laneCoordinator) ReleaseLane(challengeID, lane, scopeKey, owner string) {
	if lc == nil || strings.TrimSpace(lane) == "" {
		return
	}
	k := laneKey(lane, scopeKey)
	lc.mu.Lock()
	defer lc.mu.Unlock()
	m := lc.activeLanes[challengeID]
	if m == nil {
		return
	}
	if owner == "" || m[k] == owner {
		delete(m, k)
	}
	if len(m) == 0 {
		delete(lc.activeLanes, challengeID)
	}
}

// ClearChallenge drops cached read-only probes for a challenge (e.g. when its
// target endpoints restart).
func (lc *laneCoordinator) ClearChallenge(challengeID string) {
	if lc == nil {
		return
	}
	lc.mu.Lock()
	delete(lc.probeCache, challengeID)
	delete(lc.destLocks, challengeID)
	lc.mu.Unlock()
}

// DedupHits returns total semantic read-only command cache hits.
func (lc *laneCoordinator) DedupHits() int64 {
	if lc == nil {
		return 0
	}
	return lc.dedupHits.Load()
}

// ProxyURLFor returns baseProxyURL annotated with an opaque per-challenge
// Basic auth token registered in scope, so the scope proxy enforces isolation
// even across concurrent challenges.
func (lc *laneCoordinator) ProxyURLFor(scope *firewall.Scope, baseProxyURL, challengeID string) string {
	if lc == nil || scope == nil || baseProxyURL == "" || challengeID == "" {
		return baseProxyURL
	}
	lc.mu.Lock()
	if existing, ok := lc.proxyURLs[challengeID]; ok {
		lc.mu.Unlock()
		return existing
	}
	lc.mu.Unlock()

	u, err := url.Parse(baseProxyURL)
	if err != nil || u.Host == "" {
		return baseProxyURL
	}
	var buf [12]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return baseProxyURL
	}
	tok := hex.EncodeToString(buf[:])
	scope.RegisterProxyToken(tok, challengeID)
	u.User = url.UserPassword("c", tok)
	tagged := u.String()

	lc.mu.Lock()
	if existing, ok := lc.proxyURLs[challengeID]; ok {
		lc.mu.Unlock()
		return existing
	}
	lc.proxyURLs[challengeID] = tagged
	lc.mu.Unlock()
	return tagged
}

func (lc *laneCoordinator) heavySem(challengeID string) chan struct{} {
	lc.mu.Lock()
	defer lc.mu.Unlock()
	sem := lc.heavySems[challengeID]
	if sem == nil {
		sem = make(chan struct{}, maxHeavyPerChallenge)
		lc.heavySems[challengeID] = sem
	}
	return sem
}

func (lc *laneCoordinator) lookupProbe(challengeID, key string) (cachedProbe, bool) {
	now := time.Now()
	lc.mu.Lock()
	defer lc.mu.Unlock()
	m := lc.probeCache[challengeID]
	if m == nil {
		return cachedProbe{}, false
	}
	p, ok := m[key]
	if !ok || now.After(p.expiresAt) {
		delete(m, key)
		return cachedProbe{}, false
	}
	return p, true
}

func (lc *laneCoordinator) storeProbe(challengeID, key string, p cachedProbe) {
	now := time.Now()
	lc.mu.Lock()
	defer lc.mu.Unlock()
	m := lc.probeCache[challengeID]
	if m == nil {
		m = make(map[string]cachedProbe)
		lc.probeCache[challengeID] = m
	}
	if len(m) >= maxCachedProbesPerCh {
		for k, v := range m {
			if now.After(v.expiresAt) {
				delete(m, k)
			}
		}
		if len(m) >= maxCachedProbesPerCh {
			// Evict oldest-expiring entry.
			var oldestK string
			var oldestT time.Time
			for k, v := range m {
				if oldestK == "" || v.expiresAt.Before(oldestT) {
					oldestK, oldestT = k, v.expiresAt
				}
			}
			delete(m, oldestK)
		}
	}
	m[key] = p
}

var (
	reLeadPrelude   = regexp.MustCompile(`^\s*(?:(?:cd|export|set)\s+[^;&|]+(?:&&|;)\s*)+`)
	reLeadTimeout   = regexp.MustCompile(`^\s*timeout\s+(?:-[a-zA-Z]\s+\S+\s+)*\d+[smhd]?\s+`)
	reTrailPipe     = regexp.MustCompile(`\s*\|\s*(?:head|tail|wc|cat|cut|tr|sed\s+-n)[^|]*$`)
	reRedirectStd   = regexp.MustCompile(`\s*(?:2>&1|2>/dev/null|1>/dev/null|>/dev/null)\s*`)
	reLaneSlotIP    = regexp.MustCompile(`\b10\.0\.\d{1,3}\.\d{1,3}\b`)
	reArtifactIDTag = regexp.MustCompile(`\bart_[a-zA-Z0-9_-]{4,}\b`)
	reMultiSpace    = regexp.MustCompile(`\s+`)
)

// SemanticProbeKey normalizes a shell command into a canonical hash if and only
// if it is a single, strictly read-only inspection command safe to deduplicate.
func SemanticProbeKey(cmd string) (string, bool) {
	s := strings.TrimSpace(cmd)
	if s == "" || strings.Contains(s, "\n") || strings.Contains(s, "$(") || strings.Contains(s, "`") {
		return "", false
	}
	s = reLeadPrelude.ReplaceAllString(s, "")
	s = reLeadTimeout.ReplaceAllString(s, "")
	for {
		next := reTrailPipe.ReplaceAllString(s, "")
		if next == s {
			break
		}
		s = next
	}
	s = reRedirectStd.ReplaceAllString(s, " ")
	s = strings.TrimSpace(s)
	// Do not cache compound commands, file writes, or pipes to interpreters.
	if strings.ContainsAny(s, ";|&<>") {
		return "", false
	}
	fields := strings.Fields(s)
	if len(fields) < 2 {
		return "", false
	}
	bin := strings.ToLower(fields[0])
	switch bin {
	case "curl":
		for i := 1; i < len(fields); i++ {
			f := fields[i]
			switch f {
			case "-d", "--data", "--data-raw", "--data-binary", "--data-urlencode", "--json", "-F", "--form", "-T", "--upload-file", "-o", "--output", "-O":
				return "", false
			case "-X", "--request":
				if i+1 < len(fields) {
					m := strings.ToUpper(fields[i+1])
					if m != "GET" && m != "HEAD" && m != "OPTIONS" {
						return "", false
					}
				}
			}
			if strings.HasPrefix(f, "--data=") || strings.HasPrefix(f, "--json=") {
				return "", false
			}
		}
	case "wget":
		if !strings.Contains(s, "-O-") && !strings.Contains(s, "-O -") && !strings.Contains(s, "--spider") {
			return "", false
		}
		if strings.Contains(s, "--post-") || strings.Contains(s, "--method=") {
			return "", false
		}
	case "nmap", "ffuf", "gobuster", "feroxbuster", "dirb", "httpx", "whatweb", "dig", "nslookup":
		for _, f := range fields[1:] {
			if f == "-o" || f == "-oN" || f == "-oA" || f == "-oX" || f == "-oG" {
				return "", false
			}
		}
	case "nc", "ncat":
		hasZ := false
		for _, f := range fields[1:] {
			if f == "-z" || strings.HasPrefix(f, "-") && strings.Contains(f, "z") {
				hasZ = true
				break
			}
		}
		if !hasZ {
			return "", false
		}
	default:
		return "", false
	}
	norm := strings.ToLower(reMultiSpace.ReplaceAllString(s, " "))
	norm = reLaneSlotIP.ReplaceAllString(norm, "TARGET")
	sum := sha256.Sum256([]byte(norm))
	return hex.EncodeToString(sum[:12]), true
}

func isHeavyCmd(cmd string) bool {
	low := " " + strings.ToLower(cmd) + " "
	for _, tool := range []string{"ffuf", "hydra", "nmap", "angr", "medusa", "sqlmap", "gobuster", "feroxbuster"} {
		if strings.Contains(low, " "+tool+" ") || strings.Contains(low, "/"+tool+" ") || strings.HasPrefix(strings.TrimSpace(low), tool+" ") {
			return true
		}
	}
	return false
}

func isCacheableOutput(out string) bool {
	if strings.TrimSpace(out) == "" {
		return false
	}
	for _, bad := range []string{
		"[command cancelled]",
		"command timed out",
		"HIVESTRIKE_CMD_GUARD",
		"HIVESTRIKE_SCOPE_GUARD",
		"PLATFORM_WARNING",
		"start error:",
		"exit_code: 254",
		"exit status 254",
		" 429 ",
		" 502 ",
		" 503 ",
		" 504 ",
	} {
		if strings.Contains(out, bad) {
			return false
		}
	}
	return true
}

type dedupBashTool struct {
	inner       *runtime.BashTool
	coord       *laneCoordinator
	challengeID string
	beeID       string
}

func (t *dedupBashTool) Def() llm.ToolDef {
	d := t.inner.Def()
	if props, ok := d.Parameters["properties"].(map[string]any); ok {
		props["force"] = map[string]any{
			"type":        "boolean",
			"description": "Optional. Set true to bypass the semantic read-only dedup cache only after target state changed.",
		}
	}
	return d
}

func (t *dedupBashTool) IsReadOnly() bool { return false }

// ShortPeerProbeKey returns a short-TTL dedup hash for non-mutating inspection
// commands that SemanticProbeKey skips (e.g. multiline python3 analysis scripts,
// piped read-only commands, or deterministic static checks), excluding commands
// that perform file writes, deletions, or remote state changes.
func ShortPeerProbeKey(cmd string) (string, bool) {
	s := strings.TrimSpace(cmd)
	if len(s) < 16 {
		return "", false
	}
	s = reLeadPrelude.ReplaceAllString(s, "")
	s = strings.TrimSpace(s)
	low := " " + strings.ToLower(s) + " "
	for _, mut := range []string{
		" rm ", " mv ", " cp ", " chmod ", " chown ", " mkdir ", " touch ",
		" kill ", " pkill ", " ssh ", " scp ", " sftp ", " tee ", " apt ",
		" pip ", " install ", " submit_flag", " >>", " > ", " >/", " -o ",
		" -O ", " --output", "open(", "write_text", "write_bytes", "file_put_contents",
		" -T ", " --upload-file", " -X delete", " -X put",
	} {
		if strings.Contains(low, mut) {
			return "", false
		}
	}
	norm := strings.ToLower(reMultiSpace.ReplaceAllString(s, " "))
	norm = reLaneSlotIP.ReplaceAllString(norm, "TARGET")
	sum := sha256.Sum256([]byte("short:" + norm))
	return hex.EncodeToString(sum[:12]), true
}

func (t *dedupBashTool) Execute(ctx context.Context, argsJSON string) (string, error) {
	var in struct {
		Command string `json:"command"`
		Force   bool   `json:"force"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &in); err != nil {
		return t.inner.Execute(ctx, argsJSON)
	}
	key, readOnly := SemanticProbeKey(in.Command)
	cacheTTL := probeCacheTTL
	shortMode := false
	if !readOnly {
		if sk, ok := ShortPeerProbeKey(in.Command); ok {
			key, readOnly, cacheTTL, shortMode = sk, true, shortProbeCacheTTL, true
		}
	}
	if readOnly && !in.Force && t.coord != nil {
		if hit, ok := t.coord.lookupProbe(t.challengeID, key); ok && (!shortMode || hit.beeID != t.beeID) {
			t.coord.dedupHits.Add(1)
			art := hit.artID
			if art == "" {
				art = "none"
			}
			return fmt.Sprintf("[DEDUP] %s already ran an equivalent read-only check (artifact: %s). Excerpt: %s\nInspect it with read_artifact instead of re-running, or pass force:true only if target state changed.",
				hit.beeID, art, hit.summary), nil
		}
	}
	if isHeavyCmd(in.Command) && t.coord != nil {
		sem := t.coord.heavySem(t.challengeID)
		select {
		case sem <- struct{}{}:
			defer func() { <-sem }()
		case <-ctx.Done():
			return "[command cancelled while waiting for heavy-tool slot]", nil
		}
	}
	out, err := t.inner.Execute(ctx, argsJSON)
	if err == nil && readOnly && t.coord != nil && isCacheableOutput(out) {
		artID := reArtifactIDTag.FindString(out)
		summary := clip(strings.Join(strings.Fields(out), " "), maxDedupSummaryLength)
		t.coord.storeProbe(t.challengeID, key, cachedProbe{
			beeID:     t.beeID,
			artID:     artID,
			summary:   summary,
			expiresAt: time.Now().Add(cacheTTL),
		})
	}
	return out, err
}

// destructiveLockTool coordinates mutually exclusive stateful/restart operations
// among concurrent operators on the same challenge.
type destructiveLockTool struct {
	coord       *laneCoordinator
	challengeID string
	beeID       string
}

func (t *destructiveLockTool) Def() llm.ToolDef {
	return llm.ToolDef{
		Name:        "acquire_destructive_lock",
		Description: "Reserve a 60-second exclusive lock on this challenge before restarting a service, overwriting shared config, or running disruptive actions that could break sibling operators' sessions.",
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"reason":  map[string]any{"type": "string", "description": "Short reason for the exclusive action."},
				"release": map[string]any{"type": "boolean", "description": "Optional. Set true to release a lock you currently hold."},
			},
			"required": []string{"reason"},
		},
	}
}

func (t *destructiveLockTool) IsReadOnly() bool { return false }

func (t *destructiveLockTool) Execute(_ context.Context, argsJSON string) (string, error) {
	var in struct {
		Reason  string `json:"reason"`
		Release bool   `json:"release"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &in); err != nil {
		return "", err
	}
	now := time.Now()
	t.coord.mu.Lock()
	defer t.coord.mu.Unlock()
	cur, ok := t.coord.destLocks[t.challengeID]
	if in.Release {
		if ok && cur.beeID == t.beeID {
			delete(t.coord.destLocks, t.challengeID)
			return "destructive lock released", nil
		}
		return "you do not hold the destructive lock", nil
	}
	if ok && cur.beeID != t.beeID && now.Before(cur.expiresAt) {
		rem := time.Until(cur.expiresAt).Round(time.Second)
		return fmt.Sprintf("lock busy: held by %s for %s (%s). Wait and work on non-disruptive tasks.", cur.beeID, rem, clip(cur.reason, 120)), nil
	}
	t.coord.destLocks[t.challengeID] = destLock{
		beeID:     t.beeID,
		reason:    strings.TrimSpace(in.Reason),
		expiresAt: now.Add(destructiveLockTTL),
	}
	return fmt.Sprintf("destructive lock acquired for %s on %s", destructiveLockTTL, t.challengeID), nil
}
