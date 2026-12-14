package observer

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"sync"

	"github.com/llsforset/HiveStrike/internal/board"
	"github.com/llsforset/HiveStrike/internal/llm"
	"github.com/llsforset/HiveStrike/internal/runtime"
)

// A decision is what the observer does about a bee it looked at: leave it
// alone ("ok"), tell it to change course ("steer"), ask the room for it
// ("ask") or stop it ("kill").
type Decision struct {
	Action      string `json:"action"`
	Reason      string `json:"reason"`
	Guidance    string `json:"guidance"`
	Fingerprint string `json:"fingerprint"`
}

// askGuidance is what a bee that loops a second time is told: it has asked the
// room, and keeps working on something else while it waits.
const askGuidance = "STOP repeating that call. You are going in circles: a help request was posted to the discussion room for you. Keep working on something else while you wait, and read the answer when it is handed to you."

type Observer struct {
	completer runtime.Completer
	board     *board.Board
	mu        sync.Mutex
	strikes   map[string]int
	steers    int
	asks      int
	kills     int
}

func New(completer runtime.Completer, b *board.Board) *Observer {
	return &Observer{completer: completer, board: b, strikes: make(map[string]int)}
}

// Counts since start, for the run report.
func (o *Observer) Stats() (steers, kills int) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.steers, o.kills
}

// Asks is how many help requests the observer posted for a looping bee.
func (o *Observer) Asks() int {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.asks
}

var reDigits = regexp.MustCompile(`\d+`)

func normalizeCmd(s string) string {
	return strings.ToLower(strings.TrimSpace(reDigits.ReplaceAllString(s, "#")))
}

// Tools whose arguments differ only by an offset while a bee reads through
// something. Changing the offset is paging, not looping.
var pagingTools = map[string]struct{}{"read_file": {}, "bg_logs": {}, "search_mcp_tools": {}}

const (
	exactRepeatLimit  = 3 // identical call, within the last 4 steps
	exactRepeatWindow = 4
	patternLimit      = 6 // same call with only numbers changed, within the trace window
)

// Inspect looks for two kinds of loops before asking the model. An identical
// call repeated back to back is a stuck bee. A call that only changes a number
// is manual enumeration, which is fine for a few steps and a waste after that.
//
// A looping bee is dealt with in three steps: the first time it is told to
// change course; the second time the room is asked for it (the bee keeps
// working, and the answer reaches it before its next step); the third time it
// is stopped, and what it was trying goes on the board as a dead end.
func (o *Observer) Inspect(ctx context.Context, challengeID, beeID string, trace []runtime.TraceEvent) Decision {
	if len(trace) < exactRepeatLimit {
		// Too little to judge, which is also a bee that is not repeating itself:
		// its earlier strike no longer counts.
		o.resetStrike(beeID)
		return Decision{Action: "ok"}
	}
	exact := map[string]int{}
	pattern := map[string]int{}
	for _, ev := range trace[len(trace)-exactRepeatWindow:] {
		exact[ev.ToolName+":"+ev.Arguments]++
	}
	for _, ev := range trace {
		if _, paging := pagingTools[ev.ToolName]; paging {
			continue
		}
		pattern[ev.ToolName+":"+normalizeCmd(ev.Arguments)]++
	}
	for fp, n := range exact {
		if n >= exactRepeatLimit {
			return o.strike(ctx, challengeID, beeID, fp,
				"the same call was repeated "+fmt.Sprint(n)+" times without progress",
				"STOP repeating that call. Read the result you already have, change the approach, or record a dead_end.")
		}
	}
	for fp, n := range pattern {
		if n >= patternLimit {
			return o.strike(ctx, challengeID, beeID, fp,
				"manual enumeration repeated "+fmt.Sprint(n)+" times with only a number changed",
				"STOP stepping through values by hand. Script the enumeration in one command, or record a dead_end.")
		}
	}
	if o.completer == nil {
		o.resetStrike(beeID)
		return Decision{Action: "ok"}
	}
	rawTrace, _ := json.Marshal(trace)
	resp, err := o.completer.Complete(ctx, llm.CompletionRequest{
		ChallengeID: challengeID,
		BeeID:       "observer:" + beeID,
		Tier:        "fast",
		MaxTokens:   256,
		Messages: []llm.Message{
			{Role: "system", Content: `You are a side-channel security Observer. Return STRICT JSON: {"action":"ok|steer|kill","reason":"...","guidance":"...","fingerprint":"short_dead_end_key"}.`},
			{Role: "user", Content: string(rawTrace)},
		},
	})
	if err != nil {
		return Decision{Action: "ok"}
	}
	var dec Decision
	if err := json.Unmarshal([]byte(extractJSONObj(resp.Content)), &dec); err != nil {
		return Decision{Action: "ok"}
	}
	if dec.Action == "steer" || dec.Action == "kill" {
		return o.strike(ctx, challengeID, beeID, dec.Fingerprint, dec.Reason, dec.Guidance)
	}
	o.resetStrike(beeID)
	return Decision{Action: "ok"}
}

// strike counts a looping bee and says what to do with it.
func (o *Observer) strike(ctx context.Context, challengeID, beeID, fp, reason, guidance string) Decision {
	o.mu.Lock()
	o.strikes[beeID]++
	cnt := o.strikes[beeID]
	switch {
	case cnt >= killStrike:
		o.kills++
	case cnt == askStrike:
		o.asks++
	default:
		o.steers++
	}
	o.mu.Unlock()
	if fp == "" {
		fp = fmt.Sprintf("loop:%s", beeID)
	}
	if cnt >= killStrike {
		if o.board != nil {
			_, _ = o.board.RecordDeadEnd(ctx, board.DeadEnd{
				ChallengeID: challengeID,
				Fingerprint: fp,
				Reason:      reason,
				CreatorBee:  "observer:" + beeID,
			})
		}
		return Decision{Action: "kill", Reason: reason, Guidance: guidance, Fingerprint: fp}
	}
	if cnt == askStrike {
		return Decision{Action: "ask", Reason: reason, Guidance: askGuidance, Fingerprint: fp}
	}
	return Decision{Action: "steer", Reason: reason, Guidance: guidance, Fingerprint: fp}
}

// askStrike is the strike on which the room is asked for a bee, and killStrike
// the one on which it is stopped.
const (
	askStrike  = 2
	killStrike = 3
)

func (o *Observer) resetStrike(beeID string) {
	o.mu.Lock()
	delete(o.strikes, beeID)
	o.mu.Unlock()
}

func extractJSONObj(s string) string {
	start := strings.IndexByte(s, '{')
	end := strings.LastIndexByte(s, '}')
	if start >= 0 && end > start {
		return s[start : end+1]
	}
	return s
}
