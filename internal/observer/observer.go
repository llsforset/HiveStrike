package observer

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/llsforset/blacklance/internal/board"
	"github.com/llsforset/blacklance/internal/llm"
	"github.com/llsforset/blacklance/internal/runtime"
)

// Two-level Inspector:
//   - L1 (CheckDeterministic): 0-token real-time rule watchdog checking exact
//     repeats, parametric loops, dedup storms, rate-limit/reset storms, HTTP 414,
//     local-only spinning on live targets, and cross-claim peer poaching.
//   - L2 (InspectModel): stall/event-gated LLM review that stays silent while
//     an operator makes fresh board progress and outputs steer (max 2) or kill.

const (
	LookEvery         = 4 * time.Minute
	exactRepeatWindow = 4
	exactRepeatLimit  = 3
	patternWindow     = 8
	patternLimit      = 4
	localSpinWindow   = 10
)

type ChallengeView struct {
	Title       string
	Description string
	Targets     []string
	TaskKind    string
}

type OperatorView struct {
	Role      string
	Mission   string
	Ran       time.Duration
	Challenge ChallengeView
	Trace     []runtime.TraceEvent
}

type Decision struct {
	Action      string // ok | steer | kill
	Reason      string
	Guidance    string
	Fingerprint string
	Working     string
}

type strikeState struct {
	fingerprint string
	strikes     int
	nextLook    time.Duration
	steeredAt   time.Duration
	lastSteer   string
}

type Observer struct {
	completer      runtime.Completer
	board          *board.Board
	arsenalMatcher func(text string) string

	mu         sync.Mutex
	lookEvery  time.Duration
	states     map[string]*strikeState
	inspecting map[string]bool
	steers     int
	kills      int
}

func New(completer runtime.Completer, b *board.Board) *Observer {
	return &Observer{
		completer:  completer,
		board:      b,
		lookEvery:  LookEvery,
		states:     make(map[string]*strikeState),
		inspecting: make(map[string]bool),
	}
}

func (o *Observer) SetLookEvery(d time.Duration) {
	o.mu.Lock()
	o.lookEvery = d
	o.mu.Unlock()
}

func (o *Observer) SetArsenalMatcher(fn func(text string) string) {
	o.mu.Lock()
	o.arsenalMatcher = fn
	o.mu.Unlock()
}

func (o *Observer) Stats() (steers, kills int) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.steers, o.kills
}

func (o *Observer) Asks() int { return 0 }

func (o *Observer) Forget(operatorID string) {
	o.mu.Lock()
	delete(o.states, operatorID)
	delete(o.inspecting, operatorID)
	o.mu.Unlock()
}

func (o *Observer) stateOf(operatorID string, every time.Duration) *strikeState {
	st, ok := o.states[operatorID]
	if !ok {
		st = &strikeState{nextLook: every}
		o.states[operatorID] = st
	}
	return st
}

// CheckDeterministic runs all L1 zero-token watchdog rules synchronously.
func (o *Observer) CheckDeterministic(ctx context.Context, challengeID, operatorID string, view OperatorView) (Decision, bool) {
	trace := view.Trace
	if len(trace) == 0 {
		return Decision{Action: "ok"}, false
	}
	skipEvent := func(ev runtime.TraceEvent) bool {
		return runtime.IsResourceExhaustion(ev.Summary) ||
			strings.Contains(ev.Summary, "exit status 254") ||
			strings.Contains(ev.Summary, "exit_code: 254")
	}

	// 1. Cross-claim peer poaching guard: stop an operator from repeatedly
	// hitting a target explicitly leased by a sibling ([CLAIMED by peer]).
	if o.board != nil && len(trace) >= 3 {
		if peers := o.board.ActivePeerTargets(ctx, challengeID, operatorID, time.Now()); len(peers) > 0 {
			for peerTarget, owner := range peers {
				lt := strings.ToLower(strings.TrimSpace(peerTarget))
				if len(lt) < 6 {
					continue
				}
				hits := 0
				for _, ev := range trace[len(trace)-3:] {
					if ev.ToolName == "bash" && strings.Contains(strings.ToLower(ev.Arguments), lt) {
						hits++
					}
				}
				if hits >= 2 {
					return o.strike(ctx, challengeID, operatorID, "poach:"+lt,
						fmt.Sprintf("poached sibling %s's leased target %s (%d/3 recent calls)", owner, peerTarget, hits),
						fmt.Sprintf("STOP working on %s — it is actively leased [CLAIMED by %s]. Pick an UNCLAIMED high-weight Intel signal from board_read or conclude cleanly.", peerTarget, owner)), true
				}
			}
		}
	}

	// 2. Oversized GET query string / HTTP 414.
	if last := trace[len(trace)-1]; last.ToolName == "bash" {
		if strings.Contains(last.Summary, "414 ") || strings.Contains(last.Summary, "URI Too Long") || strings.Contains(last.Summary, "Request-URI Too Large") {
			o.mu.Lock()
			o.steers++
			o.mu.Unlock()
			return Decision{
				Action:      "steer",
				Reason:      "oversized GET query string / HTTP 414",
				Guidance:    "Switch from oversized GET query strings to a compact POST body or reusable workspace script.",
				Fingerprint: "uri-too-long:" + operatorID,
			}, true
		}
	}

	if len(trace) < exactRepeatWindow {
		return Decision{Action: "ok"}, false
	}

	// 3. Semantic dedup hit storm (zero-increment duplicate probes).
	dedupStart := max(0, len(trace)-12)
	dedupHits := 0
	for _, ev := range trace[dedupStart:] {
		if strings.Contains(ev.Summary, "[DEDUP]") {
			dedupHits++
		}
	}
	if dedupHits >= 3 {
		return o.strike(ctx, challengeID, operatorID, "dedup:"+operatorID,
			fmt.Sprintf("hit %d duplicate cached probes in the last 12 calls", dedupHits),
			"STOP repeating probes that peers already executed. Read the referenced artifact IDs and switch to an unclaimed surface or hypothesis."), true
	}

	// 4. Rate-limit / connection-reset / timeout storm in trailing 4 calls.
	stormHits := 0
	for _, ev := range trace[len(trace)-4:] {
		if !skipEvent(ev) && isRateLimitOrResetStorm(ev.Summary) {
			stormHits++
		}
	}
	if stormHits >= 3 {
		return o.strike(ctx, challengeID, operatorID, "ratelimit-storm:"+operatorID,
			fmt.Sprintf("hit %d rate-limit/reset/timeout responses in the last 4 calls", stormHits),
			"Target is throttling, resetting, or timing out connections. Stop repeated burst probes immediately, back off, verify reachability with a single probe, or pivot to another surface."), true
	}

	// 5. Exact repeat & parametric enumeration loop detection.
	exact := map[string]int{}
	writeGen := 0
	for _, ev := range trace[len(trace)-exactRepeatWindow:] {
		if ev.ToolName == "write_file" || ev.ToolName == "edit_file" {
			writeGen++
			continue
		}
		if skipEvent(ev) {
			continue
		}
		if (ev.ToolName == "bash" && looksLikeFileWrite(ev.Arguments)) || (ev.ToolName == "py_repl" && strings.Contains(ev.Arguments, "=")) {
			writeGen++
		}
		key := fmt.Sprintf("%s@%d:%s", ev.ToolName, writeGen, ev.Arguments)
		exact[key]++
	}
	for fp, n := range exact {
		if n >= exactRepeatLimit {
			return o.strike(ctx, challengeID, operatorID, fp,
				fmt.Sprintf("repeated identical call %d times without progress", n),
				"STOP repeating that call. Read the result you already have, pivot to another unclaimed Intel signal, or record an attempt and conclude."), true
		}
	}

	patStart := max(0, len(trace)-patternWindow)
	pattern := map[string]int{}
	for _, ev := range trace[patStart:] {
		if pagingTools[ev.ToolName] || skipEvent(ev) || ev.ToolName == "write_file" || ev.ToolName == "edit_file" {
			continue
		}
		pattern[ev.ToolName+":"+normalizeCmd(ev.Arguments)]++
	}
	for fp, n := range pattern {
		if n >= patternLimit {
			return o.strike(ctx, challengeID, operatorID, fp,
				fmt.Sprintf("manual enumeration repeated %d times with only a number changed", n),
				"STOP stepping through values by hand. Script the check in one command (using conservative backoff/cursor) or record an attempt and pivot."), true
		}
	}

	// 6. Local-only inspection spinning on live network targets.
	if len(view.Challenge.Targets) > 0 && len(trace) >= localSpinWindow && (len(trace)-localSpinWindow)%5 == 0 {
		allLocal := true
		for _, ev := range trace[len(trace)-localSpinWindow:] {
			if skipEvent(ev) || !isLocalInspectEvent(ev) {
				allLocal = false
				break
			}
		}
		if allLocal {
			return o.strike(ctx, challengeID, operatorID, "local-spin:"+operatorID,
				fmt.Sprintf("%d consecutive local-only inspection calls without contacting live target", localSpinWindow),
				"STOP re-reading local files/logs/board without running a new experiment. Execute a decisive probe against the live target endpoint."), true
		}
	}

	// Clear stale strike when operator resumed clean behavior.
	o.mu.Lock()
	if st, ok := o.states[operatorID]; ok {
		st.fingerprint = ""
		st.strikes = 0
	}
	o.mu.Unlock()
	return Decision{Action: "ok"}, false
}

// strike escalates an L1 infraction: strike 1-2 steer, strike 3 kill + record
// objective Attempt (non-blocking) so future operators see what stalled.
func (o *Observer) strike(ctx context.Context, challengeID, operatorID, fp, reason, guidance string) Decision {
	o.mu.Lock()
	every := o.lookEvery
	if every <= 0 {
		every = LookEvery
	}
	st := o.stateOf(operatorID, every)
	if st.fingerprint == fp {
		st.strikes++
	} else {
		st.fingerprint = fp
		st.strikes = 1
	}
	strikes := st.strikes
	var dec Decision
	if strikes <= 2 {
		o.steers++
		dec = Decision{Action: "steer", Reason: reason, Guidance: guidance, Fingerprint: fp}
	} else {
		o.kills++
		dec = Decision{Action: "kill", Reason: reason, Guidance: guidance, Fingerprint: fp}
	}
	o.mu.Unlock()

	o.noteLook(ctx, challengeID, operatorID, 0, "rule", dec)
	if dec.Action == "kill" && o.board != nil {
		_, _ = o.board.RecordProbeAttempt(ctx, board.ProbeAttempt{
			WorkspaceID: challengeID,
			Action:      "observer-stopped:" + board.ClipRunes(fp, 120),
			Observed:    reason,
			OperatorID:  operatorID,
		})
	}
	return dec
}

// InspectModel runs L2 stall/event-gated LLM review.
func (o *Observer) InspectModel(ctx context.Context, challengeID, operatorID string, view OperatorView) Decision {
	if o.completer == nil {
		return Decision{Action: "ok"}
	}
	o.mu.Lock()
	if o.inspecting[operatorID] {
		o.mu.Unlock()
		return Decision{Action: "ok"}
	}
	o.inspecting[operatorID] = true
	every := o.lookEvery
	if every <= 0 {
		every = LookEvery
	}
	st := o.stateOf(operatorID, every)
	afterSteer := st.steeredAt > 0
	due := view.Ran >= st.nextLook
	if due {
		st.nextLook = view.Ran + every
	}
	lastSteer := st.lastSteer
	o.mu.Unlock()

	defer func() {
		o.mu.Lock()
		delete(o.inspecting, operatorID)
		o.mu.Unlock()
	}()
	if !due {
		return Decision{Action: "ok"}
	}
	// Event/stall gating: stay silent while operator recently recorded board
	// progress (Vault/Finding/Attempt/Flag) unless following up on a steer.
	if !afterSteer && every >= 2*time.Minute && hasRecentProductiveProgress(view.Trace) {
		return Decision{Action: "ok"}
	}
	dec := o.askModel(ctx, challengeID, operatorID, view, lastSteer, afterSteer)
	o.mu.Lock()
	st = o.stateOf(operatorID, every)
	switch dec.Action {
	case "steer":
		o.steers++
		st.steeredAt = view.Ran
		st.lastSteer = dec.Guidance
	case "kill":
		o.kills++
	default:
		st.steeredAt = 0
		st.lastSteer = ""
	}
	o.mu.Unlock()
	o.noteLook(ctx, challengeID, operatorID, view.Ran, "model", dec)
	return dec
}

func (o *Observer) Inspect(ctx context.Context, challengeID, operatorID string, view OperatorView) Decision {
	if dec, hit := o.CheckDeterministic(ctx, challengeID, operatorID, view); hit {
		return dec
	}
	return o.InspectModel(ctx, challengeID, operatorID, view)
}

func (o *Observer) askModel(ctx context.Context, challengeID, operatorID string, view OperatorView, prevSteer string, afterSteer bool) Decision {
	start := max(0, len(view.Trace)-15)
	var sb strings.Builder
	fmt.Fprintf(&sb, "Challenge: %s | Targets: %v\nMission: %s\n", view.Challenge.Title, view.Challenge.Targets, board.ClipRunes(view.Mission, 300))
	if afterSteer && prevSteer != "" {
		fmt.Fprintf(&sb, "Previous steer: %s\n", prevSteer)
	}
	sb.WriteString("Recent tool trace:\n")
	for _, ev := range view.Trace[start:] {
		fmt.Fprintf(&sb, "- t%d %s(%s) -> %s\n", ev.Turn, ev.ToolName, board.ClipRunes(ev.Arguments, 160), board.ClipRunes(ev.Summary, 160))
	}
	req := llm.CompletionRequest{
		Tier:            "fast",
		ChallengeID:     challengeID,
		OperatorID:      operatorID,
		DisableThinking: true,
		MaxTokens:       400,
		Messages: []llm.Message{
			{Role: "system", Content: observerRules},
			{Role: "user", Content: sb.String()},
		},
	}
	resp, err := o.completer.Complete(ctx, req)
	if err != nil || resp == nil {
		return Decision{Action: "ok"}
	}
	var ans struct {
		Action  string `json:"action"`
		Working string `json:"working"`
		Next    string `json:"next"`
		Reason  string `json:"reason"`
	}
	raw := strings.TrimSpace(resp.Content)
	if i, j := strings.IndexByte(raw, '{'), strings.LastIndexByte(raw, '}'); i >= 0 && j > i {
		raw = raw[i : j+1]
	}
	if json.Unmarshal([]byte(raw), &ans) != nil {
		return Decision{Action: "ok"}
	}
	act := strings.ToLower(strings.TrimSpace(ans.Action))
	if act != "steer" && act != "kill" {
		act = "ok"
	}
	return Decision{Action: act, Working: ans.Working, Guidance: ans.Next, Reason: ans.Reason}
}

func (o *Observer) noteLook(ctx context.Context, challengeID, operatorID string, ran time.Duration, by string, dec Decision) {
	if o.board == nil {
		return
	}
	_ = o.board.RecordOperatorLook(ctx, board.OperatorLook{
		OperatorID:  operatorID,
		ChallengeID: challengeID,
		Ran:         ran.Round(time.Second).String(),
		By:          by,
		Action:      dec.Action,
		Working:     dec.Working,
		Reason:      dec.Reason,
	})
}

func hasRecentProductiveProgress(trace []runtime.TraceEvent) bool {
	start := max(0, len(trace)-8)
	for _, ev := range trace[start:] {
		if ev.ToolName == "submit_flag" || ev.ToolName == "record_finding" || ev.ToolName == "claim_intel" {
			low := strings.ToLower(ev.Summary)
			if !strings.Contains(low, "refused") && !strings.Contains(low, "error:") {
				return true
			}
		}
	}
	return false
}

func isRateLimitOrResetStorm(summary string) bool {
	low := strings.ToLower(summary)
	for _, c := range []string{
		"429 too many requests", "too many requests", "exceeded maxstartups",
		"connection reset by peer", "connection refused", "operation timed out",
		"i/o timeout", "connection timed out", "remote host closed connection",
	} {
		if strings.Contains(low, c) {
			return true
		}
	}
	return false
}

var (
	pagingTools         = map[string]bool{"read_file": true, "read_artifact": true, "search_files": true, "board_read": true}
	reDigits            = regexp.MustCompile(`\d+`)
	reDirectNetProbeCue = regexp.MustCompile(`(?i)(?:https?://|\b(?:curl|wget|nc|ncat|nmap|ssh|ftp|sqlmap|ffuf|httpx|socat|chisel|ligolo|smbclient|mysql|psql|redis-cli|ldapsearch)\b|\./[a-z0-9_.-]+)`)
	reScriptInterp      = regexp.MustCompile(`(?i)\b(?:python3?|perl|ruby|node|php)\b`)
	reInlineScriptFlag  = regexp.MustCompile(`(?i)\b(?:python3?\s+-[^\s]*c|php\s+-[^\s]*r|node\s+-[^\s]*e)\b`)
	reScriptNetCue      = regexp.MustCompile(`(?i)(?:https?://|\b(?:requests|urllib|http\.client|httpx|aiohttp|socket|pwntools|pwn|remote|paramiko|connect|fetch|localhost|127\.0\.0\.1)\b|\b(?:10|172|192)\.\d{1,3}\.\d{1,3}\.\d{1,3}\b)`)
)

func normalizeCmd(s string) string { return reDigits.ReplaceAllString(s, "N") }

func looksLikeFileWrite(args string) bool {
	return strings.Contains(args, "cat >") || strings.Contains(args, "cat <<") || strings.Contains(args, "tee ")
}

func isLocalInspectEvent(ev runtime.TraceEvent) bool {
	switch ev.ToolName {
	case "read_file", "read_artifact", "board_read", "chat_read", "bg_logs", "search_mcp_tools", "search_files":
		return true
	case "bash":
		if reDirectNetProbeCue.MatchString(ev.Arguments) {
			return false
		}
		if reScriptInterp.MatchString(ev.Arguments) {
			if !reInlineScriptFlag.MatchString(ev.Arguments) {
				return false
			}
			return !reScriptNetCue.MatchString(ev.Arguments)
		}
		return true
	default:
		return false
	}
}

const observerRules = `You are the L2 Inspector watching one autonomous security operator.
Return ONLY one JSON object:
{"working":"one-sentence summary","action":"ok|steer|kill","next":"concrete next step if steering","reason":"one-sentence reason"}
- action="ok" when the operator is testing a concrete, distinct hypothesis or advancing evidence.
- action="steer" when it is spinning without new evidence, hitting container bridge .1 gateway, or duplicating peer work.
- action="kill" only when it ignored a prior steer or exhausted every viable path so its slot should be released.`
