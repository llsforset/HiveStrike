package runtime

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/llsforset/HiveStrike/internal/llm"
)

type Completer interface {
	Complete(ctx context.Context, req llm.CompletionRequest) (*llm.CompletionResponse, error)
}

// CompleterFunc adapts a function to Completer.
type CompleterFunc func(ctx context.Context, req llm.CompletionRequest) (*llm.CompletionResponse, error)

func (f CompleterFunc) Complete(ctx context.Context, req llm.CompletionRequest) (*llm.CompletionResponse, error) {
	return f(ctx, req)
}

type TraceEvent struct {
	Turn      int       `json:"turn"`
	ToolName  string    `json:"tool_name"`
	Arguments string    `json:"arguments"`
	Summary   string    `json:"summary"`
	At        time.Time `json:"at"`
}

// ToolCallRecord is one tool call of a run as the engine keeps it: what was
// asked, and what came back, cut to a summary. Result carries the marks the
// tools write at the start of their answer: a refusal by the command or scope
// fence ([HIVESTRIKE_CMD_GUARD / [HIVESTRIKE_SCOPE_GUARD), a command that was
// cancelled before it finished ([command cancelled]), and a tool that failed
// (tool error:).
type ToolCallRecord struct {
	Turn      int       `json:"turn"`
	Tool      string    `json:"tool"`
	Arguments string    `json:"arguments"`
	Result    string    `json:"result"`
	At        time.Time `json:"at"`
}

type RunResult struct {
	FinalText string
	Turns     int
	Nudges    int
	// LostAnswers counts requests sent again because the stream broke on the
	// way; Truncations counts answers cut off at max_tokens.
	LostAnswers  int
	Truncations  int
	TimedOut     bool
	Concluded    bool
	TerminatedBy string
}

// toolCallKeep is how much of a tool result the engine keeps for each call
// in a record of the run. It is a preview for the pages, not the output
// itself: the whole of it stays in the artifact and in the transcript.
const toolCallKeep = 600

type SessionConfig struct {
	ChallengeID     string
	BeeID           string
	Tier            string
	PinnedProfileID string
	SystemPrompt    string
	RunBudget       time.Duration
	ConcludeBudget  time.Duration
	ContextWindow   int
	// HistoryRoom is how much history, in tokens as the engine estimates
	// them, one request carries at most before its older turns are folded
	// into the summary. Zero is HistoryRoom. It is a setting of its own and
	// not the model's context window: the window says how much the model
	// could take, the room how much a bee should carry.
	HistoryRoom    int
	Completer      Completer
	Tools          []Tool
	TranscriptPath string
	OnTurnComplete func(turn int, trace []TraceEvent)
	// Inbox is asked before every model call for what the bee has not been
	// told yet, such as messages from the discussion room. Unlike a steer it
	// does not skip the tool calls the model asked for: the text is appended
	// as a user message before the request and the turn goes on as usual. A
	// nil Inbox asks nothing.
	Inbox func() string
	// ConcludeNote is a sentence the one that runs the bee adds to the
	// request for its last report, when its time runs out: what else that
	// report is to hold. The runtime knows the facts, the leads, the dead
	// ends and the flags; the runner may ask for more. Empty asks nothing
	// more.
	ConcludeNote string
	// IsFinalText decides whether a reply without tool calls is the bee's final
	// answer. A nil value accepts every such reply, which is what a plain agent expects.
	IsFinalText func(text string) bool
	// OnToolCall is told about every tool call once it has run, with its
	// result. It is what lets the engine keep a record of a bee's calls
	// without reading its transcript afterwards.
	OnToolCall func(ev TraceEvent)
	// Guard is asked of every tool call before it runs. It answers why the
	// call is refused, or "" to let it run. A refused call is not run: the
	// model is told why, as the tool's answer. When stop is true the bee is
	// ended with the turn, and what it was doing is not summarized: it is
	// for a technique the operator forbade, and the model is not asked for
	// a last word. A nil Guard lets every call through.
	Guard func(call llm.ToolCall) (refusal string, stop bool)
	// MaxTurns bounds total turns in one session (0 = unlimited). Reaching it
	// exits cleanly into the ConcludeBudget wrap-up so a runaway worker cannot
	// spin 300+ turns burning tokens.
	MaxTurns int
	// CheckpointEvery injects a concise hypothesis-review prompt every N turns
	// (0 = off) to raise reasoning density per tool call.
	CheckpointEvery int
	// WarmContinue, when non-nil, is asked once before accepting a premature
	// final JSON exit; returning a non-empty prompt keeps the warm session
	// running on the next hypothesis instead of cold-restarting a new worker.
	WarmContinue func(elapsed time.Duration, turns int) string
}

type Session struct {
	cfg           SessionConfig
	toolMap       map[string]Tool
	mu            sync.Mutex
	steerQ        []string
	traces        []TraceEvent
	messages      []llm.Message
	nudges        int
	warmContinues int
	lostAnswers   int
	truncations   int
	initSized     bool
	softStop      chan struct{}
	softOnce      sync.Once
}

const maxNudges = 2

// maxLostAnswers bounds how often one request is sent again after its answer
// was lost. truncateNotice is what the model reads after max_tokens cut its
// answer: thinking tokens count toward max_tokens on most gateways, so a
// thinking model is the one that gets cut.
const maxLostAnswers = 2

// lostAnswerPause is the first pause; each further one is longer by one step.
var lostAnswerPause = 2 * time.Second

const truncateNotice = "[TRUNCATED] Your answer was cut off by max_tokens before it was complete. Nothing from it was kept or executed. Say less: think briefly, call at most one tool at a time with short arguments, and output ONLY the final JSON object when you are done."

const summaryHeader = "[COMPACTED earlier turns. You already ran these; do not run them again.\n" +
	"Each result keeps its artifact id: read the whole output back with read_artifact. " +
	"The facts you confirmed and the dead_ends you recorded are on the board (board_read): check them before you try a path again.]" +
	"\n"

// Messages that must stay complete: the system prompt, the mission, and the
// most recent turns. Everything in between is folded into one summary. A turn
// is one assistant message with the tool results that answer it, so a bee that
// runs tools in parallel spends several messages per turn: the tail counts
// turns first and only then falls back to a number of messages.
const (
	compactRounds = 4
	compactTail   = 8
)

func NewSession(cfg SessionConfig) *Session {
	if cfg.RunBudget <= 0 {
		cfg.RunBudget = 10 * time.Minute
	}
	if cfg.ConcludeBudget <= 0 {
		cfg.ConcludeBudget = 45 * time.Second
	}
	tm := make(map[string]Tool, len(cfg.Tools))
	for _, t := range cfg.Tools {
		tm[t.Def().Name] = t
	}
	return &Session{cfg: cfg, toolMap: tm, softStop: make(chan struct{})}
}

// SoftStop ends the active tool-execution loop while keeping the parent context
// alive so the bee runs its ConcludeBudget summary phase and persists facts,
// signals, dead_ends, and flags to the blackboard before exiting.
func (s *Session) SoftStop() {
	s.softOnce.Do(func() {
		if s.softStop != nil {
			close(s.softStop)
		}
	})
}

func (s *Session) Steer(msg string) {
	s.mu.Lock()
	s.steerQ = append(s.steerQ, msg)
	s.mu.Unlock()
}

func (s *Session) drainSteer() (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.steerQ) == 0 {
		return "", false
	}
	m := strings.Join(s.steerQ, "\n")
	s.steerQ = nil
	return m, true
}

func (s *Session) RecentTrace(n int) []TraceEvent {
	s.mu.Lock()
	defer s.mu.Unlock()
	if n <= 0 || len(s.traces) <= n {
		cp := make([]TraceEvent, len(s.traces))
		copy(cp, s.traces)
		return cp
	}
	cp := make([]TraceEvent, n)
	copy(cp, s.traces[len(s.traces)-n:])
	return cp
}

func (s *Session) loadTranscript() {
	if s.cfg.TranscriptPath == "" {
		return
	}
	f, err := os.Open(s.cfg.TranscriptPath)
	if err != nil {
		return
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 8*1024*1024)
	for sc.Scan() {
		var m llm.Message
		if err := json.Unmarshal(sc.Bytes(), &m); err == nil {
			s.messages = append(s.messages, m)
		}
	}
	if n := len(s.messages); n > 0 && s.messages[n-1].Role == "assistant" && len(s.messages[n-1].ToolCalls) > 0 {
		for _, tc := range s.messages[n-1].ToolCalls {
			s.messages = append(s.messages, llm.Message{
				Role: "tool", ToolCallID: tc.ID, Content: "[INTERRUPTED BEFORE TOOL RESULT]",
			})
		}
	}
}

func (s *Session) appendMsg(m llm.Message) {
	s.messages = append(s.messages, m)
	if s.cfg.TranscriptPath == "" {
		return
	}
	// The transcript sits in a directory of the bee's own, which does not exist
	// yet. Without this the open failed and nothing was ever written down.
	if err := os.MkdirAll(filepath.Dir(s.cfg.TranscriptPath), 0o750); err != nil {
		return
	}
	f, err := os.OpenFile(s.cfg.TranscriptPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o640)
	if err != nil {
		return
	}
	defer f.Close()
	b, _ := json.Marshal(m)
	_, _ = f.Write(append(b, '\n'))
}

func (s *Session) toolDefs(excludeBash bool) []llm.ToolDef {
	defs := make([]llm.ToolDef, 0, len(s.cfg.Tools))
	for _, t := range s.cfg.Tools {
		if excludeBash && t.Def().Name == "bash" {
			continue
		}
		defs = append(defs, t.Def())
	}
	return defs
}

// HistoryRoom is how much history one request carries at most before its
// older turns are folded into the summary, in tokens as the engine estimates
// them. It is the default of the setting bee_history_room.
//
// It used to be 70% of the model's context window, 89,600 tokens when the
// window was the assumed 128,000. That says how much the model can take and
// not how much a bee should carry: in the second real run each of three
// blitz bees asked the model 57 times, carried 25,000 to 47,000 tokens of
// history on the later requests, and spent 1.4 to 1.7 million tokens of
// input to produce 11,000 to 19,000 of output. Input was 99% of the run.
//
// The user chose 100,000 on 2026-12-16, wide as the other limits are. With
// the assumed window the room is 89,600 tokens, for the room is never more
// than 70% of the window, and a bee that carries less is not folded at all.
// A bee's first request is its system prompt, the board, the mission and
// the definitions of its tools, and nothing of it can be folded: that was
// 3,200 tokens for the scout, 6,000 to 10,100 for a blitz bee, and 10,500
// to 10,750 for a bee sent on the queen's plan.
//
// What it costs is what the second run showed: every request sends the
// whole history again, so a history that grows with each turn is paid for
// on every turn. With this room a run spends more on input than with a
// smaller one, and a run that should spend less gives bee_history_room a
// smaller number.
const HistoryRoom = 48_000

// compactIfNeeded folds older turns into one summary once the history is
// larger than the bee's room, or than 70% of the model's context window
// when that is smaller. The mission prompt and the last compactTail messages
// stay verbatim, and an earlier summary is carried over instead of being cut.
func (s *Session) compactIfNeeded() {
	window := s.cfg.ContextWindow
	if window <= 0 {
		window = 128000
	}
	room := s.cfg.HistoryRoom
	if room <= 0 {
		room = HistoryRoom
	}
	// The room is never more than the window allows: a model with a small
	// window folds at 70% of it, whatever room the bee was given.
	if limit := window * 7 / 10; room > limit {
		room = limit
	}
	// Size an oversized initial board snapshot at most once — before the very
	// first model call — so [messages[0], messages[1]] stays byte-identical
	// across the entire session for Prefix KV-Cache reuse.
	if !s.initSized && len(s.messages) > 1 && s.messages[1].Role == "user" {
		s.initSized = true
		maxInitTokens := room * 35 / 100
		if maxInitTokens < 1000 {
			maxInitTokens = 1000
		}
		if llm.EstimateTokens(s.messages[:2], nil) > room*4/10 {
			maxRunes := maxInitTokens * 3 // ~3 chars/token conservative budget
			r := []rune(s.messages[1].Content)
			if len(r) > maxRunes {
				head := maxRunes / 4
				tail := maxRunes - head // preserve ### MISSION and workspace/target notes near the end
				s.messages[1].Content = string(r[:head]) +
					"\n... [initial board snapshot compacted to fit history_room; call board_read(section=...) as needed] ...\n" +
					string(r[len(r)-tail:])
			}
		}
	}
	if llm.EstimateTokens(s.messages, s.toolDefs(false)) < room {
		return
	}
	keep := 1
	if len(s.messages) > 1 && s.messages[1].Role == "user" {
		keep = 2 // system prompt and the mission
	}
	if len(s.messages) <= keep+compactTail {
		return
	}
	tailStart := s.roundStart(keep)
	// Hysteresis low-watermark: keep compactRounds whole turns while bounding
	// the verbatim tail to <=38% of room so compaction reclaims ~50%+ headroom
	// for multi-turn append-only KV-Cache reuse.
	for tailStart < len(s.messages)-2 && llm.EstimateTokens(s.messages[tailStart:], nil) > room*38/100 {
		tailStart++
	}
	// The tail must not open on a tool result whose request was folded away.
	for tailStart < len(s.messages) && s.messages[tailStart].Role == "tool" {
		tailStart++
	}
	var carried, digest strings.Builder
	for _, m := range s.messages[keep:tailStart] {
		if strings.HasPrefix(m.Content, summaryHeader) {
			carried.WriteString(strings.TrimPrefix(m.Content, summaryHeader))
			continue
		}
		switch m.Role {
		case "assistant":
			digest.WriteString("- assistant said: " + clipLine(m.Content, 400) + "\n")
			for _, tc := range m.ToolCalls {
				digest.WriteString("  ran " + tc.Name + "(" + clipLine(tc.Arguments, 240) + ")\n")
			}
		case "tool":
			digest.WriteString("- result: " + summarizeToolResult(m.Content) + "\n")
		default:
			digest.WriteString("- " + m.Role + ": " + clipLine(m.Content, 300) + "\n")
		}
	}
	// The summary is allowed at most an eighth of the window and a quarter
	// of the room, in runes: for CJK heavy text one rune is about one token.
	// At an eighth of the room the summary kept three or four results and cut
	// the rest away, a quarter of them being the words that say where the
	// whole of each is read back.
	summaryCap := window / 8
	if room/5 < summaryCap {
		summaryCap = room / 5
	}
	if summaryCap > 6000 {
		summaryCap = 6000
	}
	if summaryCap < 500 {
		summaryCap = 500
	}
	summary := clipRunes(summaryHeader+clipRunes(carried.String(), summaryCap/2)+digest.String(), summaryCap)
	head := append([]llm.Message(nil), s.messages[:keep]...)
	s.messages = append(append(head, llm.Message{Role: "user", Content: summary}), s.messages[tailStart:]...)
}

// roundStart is where the last compactRounds assistant turns begin. Four short
// turns can be fewer than compactTail messages; the tail is then stretched
// back to compactTail messages.
func (s *Session) roundStart(keep int) int {
	start := len(s.messages)
	for rounds := 0; start > keep && rounds < compactRounds; {
		start--
		if s.messages[start].Role == "assistant" {
			rounds++
		}
	}
	if tail := len(s.messages) - compactTail; start > tail {
		start = tail
	}
	return start
}

var reArtifactRef = regexp.MustCompile(`artifact_id=(\S+)`)

func summarizeToolResult(content string) string {
	ref := ""
	if m := reArtifactRef.FindStringSubmatch(content); m != nil {
		ref = "artifact " + m[1] + ": "
	}
	body := reTag.ReplaceAllString(content, " ")
	return ref + clipLine(body, 240)
}

var reTag = regexp.MustCompile(`<[^>]*>`)

func clipLine(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	return clipRunes(s, n)
}

func clipRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

func (s *Session) closeTools() {
	for _, t := range s.cfg.Tools {
		if c, ok := t.(io.Closer); ok {
			_ = c.Close()
		}
	}
}

func (s *Session) Run(ctx context.Context, initialPrompt string) (RunResult, error) {
	defer s.closeTools()
	s.loadTranscript()
	if len(s.messages) == 0 {
		s.appendMsg(llm.Message{Role: "system", Content: s.cfg.SystemPrompt})
		s.appendMsg(llm.Message{Role: "user", Content: initialPrompt})
	} else {
		s.appendMsg(llm.Message{Role: "user", Content: "[RESUMED AFTER CHECKPOINT]\n" + initialPrompt})
	}

	runCtx, cancel := context.WithTimeout(ctx, s.cfg.RunBudget)
	defer cancel()
	if s.softStop != nil {
		go func() {
			select {
			case <-s.softStop:
				cancel()
			case <-runCtx.Done():
			}
		}()
	}

	res := RunResult{}
	loopStart := time.Now()
	for turn := 1; ; turn++ {
		if ctx.Err() != nil {
			res.TerminatedBy = "cancelled"
			return res, ctx.Err()
		}
		if runCtx.Err() != nil || (s.cfg.MaxTurns > 0 && turn > s.cfg.MaxTurns) {
			res.TimedOut = true
			break
		}
		if steer, ok := s.drainSteer(); ok {
			s.appendUserMsg("[OBSERVER_STEER]\n" + steer)
		}
		if s.cfg.CheckpointEvery > 0 && turn > 1 && (turn-1)%s.cfg.CheckpointEvery == 0 {
			s.appendUserMsg("[HYPOTHESIS CHECKPOINT] Pause before your next bash call: review your latest artifact (read_artifact) or board_read, state (1) what is proven vs disproven, (2) your highest-value remaining hypothesis, and (3) one decisive scripted experiment instead of micro-probing.")
		}
		// What the room said since the last call. It arrives before the request
		// and in place of nothing, so a bee that asked for help reads the answer
		// without being interrupted in what it was doing.
		if s.cfg.Inbox != nil {
			if inbox := s.cfg.Inbox(); inbox != "" {
				s.appendUserMsg(inbox)
			}
		}
		s.compactIfNeeded()
		resp, err := s.complete(runCtx, true)
		res.LostAnswers = s.lostAnswers
		if err != nil {
			if ctx.Err() != nil {
				res.TerminatedBy = "cancelled"
				return res, ctx.Err()
			}
			if runCtx.Err() != nil {
				res.TimedOut = true
				break
			}
			return res, err
		}
		res.Turns = turn
		if resp.FinishReason == "length" {
			s.truncations++
			res.Truncations = s.truncations
			s.appendTruncated(resp)
			if s.truncations > maxNudges {
				// Never append/execute a truncated assistant tool call after
				// repeated cutoffs; conclude cleanly instead of poisoning history.
				res.TimedOut = true
				break
			}
			continue
		}
		s.truncations = 0
		// The reasoning is kept with the answer it belongs to: a thinking
		// model's gateway refuses the next request without it.
		s.appendMsg(llm.Message{Role: "assistant", Content: resp.Content, Reasoning: resp.Reasoning, ToolCalls: resp.ToolCalls})
		if len(resp.ToolCalls) == 0 {
			// A reply that is neither a tool call nor the required final answer is
			// the model thinking out loud. Nudge it back to work instead of ending the bee.
			if s.cfg.IsFinalText != nil && !s.cfg.IsFinalText(resp.Content) && s.nudges < maxNudges {
				s.nudges++
				res.Nudges = s.nudges
				s.appendMsg(llm.Message{Role: "user", Content: "[CONTINUE] That reply was not the final JSON. Keep working with tools, or output ONLY the final JSON object."})
				continue
			}
			if s.cfg.WarmContinue != nil && s.warmContinues == 0 {
				if prompt := s.cfg.WarmContinue(time.Since(loopStart), turn); prompt != "" {
					s.warmContinues++
					s.appendUserMsg(prompt)
					continue
				}
			}
			res.FinalText = resp.Content
			res.TerminatedBy = "completed"
			return res, nil
		}
		if steerMsg, ok := s.drainSteer(); ok {
			for _, tc := range resp.ToolCalls {
				s.appendMsg(llm.Message{
					Role:       "tool",
					ToolCallID: tc.ID,
					Content:    "[OBSERVER_STEER — tool skipped to apply immediate course correction]\n" + steerMsg,
				})
			}
			continue
		}
		toRun, ended := s.refuseForbidden(resp.ToolCalls)
		if ended {
			// A technique the operator forbade. The calls of this turn were
			// answered and not run, and the bee is ended with the turn: it is
			// not asked for a last word.
			res.TerminatedBy = "forbidden"
			return res, nil
		}
		results := s.executeToolBatch(runCtx, turn, toRun)
		for i, tc := range toRun {
			s.appendMsg(llm.Message{Role: "tool", ToolCallID: tc.ID, Content: results[i]})
		}
		if s.cfg.OnTurnComplete != nil {
			// The whole trace, oldest first: the observer keeps the last of it
			// for the model. It used to be given eight calls, which is less
			// than a rule about repeats needs when a bee pages or reads.
			s.cfg.OnTurnComplete(turn, s.RecentTrace(0))
		}
	}

	if ctx.Err() != nil {
		// The parent cancelled: solved, SIGTERM, or observer kill. No conclude call.
		res.TerminatedBy = "cancelled"
		return res, ctx.Err()
	}
	// The bee spent its own time. Summarize while the parent is still alive
	// so concrete leads reach the blackboard.
	res.TerminatedBy = "timeout"
	concludeCtx, cCancel := context.WithTimeout(ctx, s.cfg.ConcludeBudget)
	defer cCancel()
	s.compactIfNeeded()
	s.appendMsg(llm.Message{
		Role: "user",
		Content: "[BUDGET EXHAUSTED — CONCLUDE PHASE]\n" +
			"Execution tools are now disabled. Output strict JSON summarizing confirmed facts, hot signals, dead_ends, and any verbatim flag." +
			concludeNote(s.cfg.ConcludeNote),
	})
	resp, err := s.complete(concludeCtx, false)
	res.LostAnswers = s.lostAnswers
	if err == nil {
		res.FinalText = resp.Content
		res.Concluded = true
		res.TerminatedBy = res.TerminatedBy + "_concluded"
		s.appendMsg(llm.Message{Role: "assistant", Content: resp.Content, Reasoning: resp.Reasoning})
	}
	return res, nil
}

// concludeNote is what the one that runs the bee adds to the request for its
// last report: a space and the sentence, or nothing.
func concludeNote(note string) string {
	if note == "" {
		return ""
	}
	return " " + note
}

// complete calls the model and, when the answer is lost on the way, sends the
// same request again after a pause. A stream that breaks after it started and
// a connection that carries nothing are both common over a long day of real
// gateways, and neither leaves anything behind: an answer is only acted on
// once it is complete. The bee gives up after maxLostAnswers in a row.
func (s *Session) complete(ctx context.Context, withTools bool) (*llm.CompletionResponse, error) {
	req := llm.CompletionRequest{
		ChallengeID:     s.cfg.ChallengeID,
		BeeID:           s.cfg.BeeID,
		Tier:            s.cfg.Tier,
		PinnedProfileID: s.cfg.PinnedProfileID,
		Messages:        s.messages,
	}
	if withTools {
		req.Tools = s.toolDefs(false)
	}
	for attempt := 0; ; attempt++ {
		resp, err := s.cfg.Completer.Complete(ctx, req)
		if err == nil || attempt >= maxLostAnswers || ctx.Err() != nil || !llm.LostAnswer(err) {
			return resp, err
		}
		s.lostAnswers++
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(time.Duration(attempt+1) * lostAnswerPause):
		}
	}
}

// appendTruncated keeps a cut-off answer out of the work: none of it is run,
// and the model is told to say less.
//
// None of it is kept in the history either. A tool call cut off by max_tokens
// ends in the middle of its JSON, and a gateway refuses a request that holds
// such a call: with 400, and every request after it as long as the call stays
// in the history. So the answer is not sent back to the gateway at all. What
// the model did before it is still in the history, and the notice goes to it
// as a user message.
func (s *Session) appendTruncated(resp *llm.CompletionResponse) {
	_ = resp
	s.appendMsg(llm.Message{Role: "user", Content: truncateNotice})
}

// appendUserMsg appends a user message, merging into the previous message if it
// is already an injected user message (index > 1, never mutating the initial
// mission prompt at index 1).
func (s *Session) appendUserMsg(content string) {
	if n := len(s.messages); n > 2 && s.messages[n-1].Role == "user" {
		s.messages[n-1].Content += "\n\n" + content
		return
	}
	s.appendMsg(llm.Message{Role: "user", Content: content})
}

// refuseForbidden asks the guard of every call of one turn before any of
// them runs, and answers each refused call with why, as its tool result: a
// call the model made is always answered, and a refused one is never run.
// It answers the calls to run, without the refused ones.
//
// When it says true the bee is to be ended on this turn. Then no call of the
// turn runs, whatever the guard said of the others: they were asked for by
// the same turn as a forbidden one, and each is answered as not run.
func (s *Session) refuseForbidden(calls []llm.ToolCall) (run []llm.ToolCall, ended bool) {
	if s.cfg.Guard == nil {
		return calls, false
	}
	refused := make([]bool, len(calls))
	for i, tc := range calls {
		refusal, end := s.cfg.Guard(tc)
		ended = ended || end
		if refusal == "" {
			continue
		}
		refused[i] = true
		s.appendMsg(llm.Message{Role: "tool", ToolCallID: tc.ID, Content: refusal})
	}
	if ended {
		for i, tc := range calls {
			if !refused[i] {
				s.appendMsg(llm.Message{Role: "tool", ToolCallID: tc.ID, Content: "[NOT RUN] the bee was ended in this turn, before this call ran."})
			}
		}
	}
	run = make([]llm.ToolCall, 0, len(calls))
	for i, tc := range calls {
		if !refused[i] {
			run = append(run, tc)
		}
	}
	return run, ended
}

func (s *Session) executeToolBatch(ctx context.Context, turn int, calls []llm.ToolCall) []string {
	out := make([]string, len(calls))
	allReadOnly := true
	for _, tc := range calls {
		t, ok := s.toolMap[tc.Name]
		if !ok || !t.IsReadOnly() {
			allReadOnly = false
			break
		}
	}
	runOne := func(idx int, tc llm.ToolCall) {
		t, ok := s.toolMap[tc.Name]
		if !ok {
			out[idx] = fmt.Sprintf("unknown tool: %s", tc.Name)
			return
		}
		res, err := t.Execute(ctx, tc.Arguments)
		if err != nil {
			res = fmt.Sprintf("tool error: %v", err)
		}
		out[idx] = res
		ev := TraceEvent{Turn: turn, ToolName: tc.Name, Arguments: tc.Arguments, Summary: clipRunes(res, 200), At: time.Now()}
		s.mu.Lock()
		s.traces = append(s.traces, ev)
		s.mu.Unlock()
		if s.cfg.OnToolCall != nil {
			s.cfg.OnToolCall(TraceEvent{Turn: turn, ToolName: tc.Name, Arguments: tc.Arguments, Summary: clipRunes(res, toolCallKeep), At: ev.At})
		}
	}
	if allReadOnly && len(calls) > 1 {
		var wg sync.WaitGroup
		for i, tc := range calls {
			wg.Add(1)
			go func(idx int, call llm.ToolCall) {
				defer wg.Done()
				runOne(idx, call)
			}(i, tc)
		}
		wg.Wait()
		return out
	}
	for i, tc := range calls {
		runOne(i, tc)
	}
	return out
}
