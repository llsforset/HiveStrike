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

	"github.com/llsforset/blacklance/internal/llm"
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
// tools write at the start of their answer: a command that was cancelled before
// it finished ([command cancelled]), and a tool that failed (tool error:).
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
	OperatorID      string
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
	// could take, the room how much a operator should carry.
	HistoryRoom    int
	Completer      Completer
	Tools          []Tool
	TranscriptPath string
	OnTurnComplete func(turn int, trace []TraceEvent)
	// Inbox is asked before every model call for what the operator has not been
	// told yet, such as messages from the discussion room. Unlike a steer it
	// does not skip the tool calls the model asked for: the text is appended
	// as a user message before the request and the turn goes on as usual. A
	// nil Inbox asks nothing.
	Inbox func() string
	// InboxWithAck is an optional post-success variant of Inbox: it returns
	// the message batch to inject plus an ack callback that Session.Run invokes
	// ONLY after s.complete() succeeds so failed/timed-out model turns never
	// silently consume unread peer messages.
	InboxWithAck func() (string, func())
	// ConcludeNote is a sentence the one that runs the operator adds to the
	// request for its last report, when its time runs out: what else that
	// report is to hold. The runtime knows the facts, the leads, the dead
	// ends and the flags; the runner may ask for more. Empty asks nothing
	// more.
	ConcludeNote string
	// IsFinalText decides whether a reply without tool calls is the operator's final
	// answer. A nil value accepts every such reply, which is what a plain agent expects.
	IsFinalText func(text string) bool
	// OnToolCall is told about every tool call once it has run, with its
	// result. It is what lets the engine keep a record of a operator's calls
	// without reading its transcript afterwards.
	OnToolCall func(ev TraceEvent)
	// MaxTurns bounds total turns in one session (0 = unlimited). Reaching it
	// exits cleanly into the ConcludeBudget wrap-up so a runaway worker cannot
	// spin 300+ turns burning tokens.
	MaxTurns int
	// CheckpointEvery injects a concise hypothesis-review prompt every N turns
	// (0 = off) to raise reasoning density per tool call.
	CheckpointEvery int
	// PreConcludeNote, when non-empty on a bounded MaxTurns session, is injected
	// 4 turns before MaxTurns so deliverable-producing operators materialize and
	// verify concrete outputs on disk before concluding into the next wave.
	PreConcludeNote string
	// WarmContinue, when non-nil, is asked once before accepting a premature
	// final JSON exit; returning a non-empty prompt keeps the warm session
	// running on the next hypothesis instead of cold-restarting a new worker.
	WarmContinue func(elapsed time.Duration, turns int) string
	// ThinkingPrefixCache attaches mid-trajectory runtime updates (Inbox,
	// Checkpoint, PreConcludeNote, Steer, Conclude) onto the trailing unsent
	// tool result instead of inserting a new role="user" message, keeping
	// last_user_idx pinned at messages[1] so DeepSeek thinking-mode prefixes
	// stay 100% append-only across all turns.
	ThinkingPrefixCache bool
	// PreserveToolPrefix retains the identical tool schema definitions with
	// tool_choice="none" during the conclude turn so token #0 of the prompt
	// prefix stays byte-identical for KV-cache reuse.
	PreserveToolPrefix bool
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
	initSized      bool
	transcriptFile *os.File
	softStop       chan struct{}
	softOnce       sync.Once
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
// is one assistant message with the tool results that answer it, so a operator that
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
// alive so the operator runs its ConcludeBudget summary phase and persists facts,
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

func (s *Session) closeTranscript() {
	if s.transcriptFile != nil {
		_ = s.transcriptFile.Close()
		s.transcriptFile = nil
	}
}

func (s *Session) appendMsg(m llm.Message) {
	s.messages = append(s.messages, m)
	if s.cfg.TranscriptPath == "" {
		return
	}
	if s.transcriptFile == nil {
		// The transcript sits in a directory of the operator's own, which does not exist
		// yet. Without this the open failed and nothing was ever written down.
		if err := os.MkdirAll(filepath.Dir(s.cfg.TranscriptPath), 0o750); err != nil {
			return
		}
		f, err := os.OpenFile(s.cfg.TranscriptPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o640)
		if err != nil {
			return
		}
		s.transcriptFile = f
	}
	b, _ := json.Marshal(m)
	_, _ = s.transcriptFile.Write(append(b, '\n'))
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
// them. It is the default of the setting operator_history_room.
//
// It used to be 70% of the model's context window, 89,600 tokens when the
// window was the assumed 128,000. That says how much the model can take and
// not how much a operator should carry: in the second real run each of three
// blitz operators asked the model 57 times, carried 25,000 to 47,000 tokens of
// history on the later requests, and spent 1.4 to 1.7 million tokens of
// input to produce 11,000 to 19,000 of output. Input was 99% of the run.
//
// The user chose 100,000 on 2026-12-16, wide as the other limits are. With
// the assumed window the room is 89,600 tokens, for the room is never more
// than 70% of the window, and a operator that carries less is not folded at all.
// A operator's first request is its system prompt, the board, the mission and
// the definitions of its tools, and nothing of it can be folded: that was
// 3,200 tokens for the scout, 6,000 to 10,100 for a blitz operator, and 10,500
// to 10,750 for a operator sent on the commander's plan.
//
// What it costs is what the second run showed: every request sends the
// whole history again, so a history that grows with each turn is paid for
// on every turn. With this room a run spends more on input than with a
// smaller one, and a run that should spend less gives operator_history_room a
// smaller number.
const HistoryRoom = 48_000

// compactIfNeeded folds older turns into one summary once the history is
// larger than the operator's room, or than 70% of the model's context window
// when that is smaller. The mission prompt and the last compactTail messages
// stay verbatim, and an earlier summary is carried over instead of being cut.
func (s *Session) compactIfNeeded() {
	s.compactWithGrace(0)
}

func (s *Session) compactWithGrace(graceTokens int) {
	window := s.cfg.ContextWindow
	if window <= 0 {
		window = 128000
	}
	room := s.cfg.HistoryRoom
	if room <= 0 {
		room = HistoryRoom
	}
	// The room is never more than the window allows: a model with a small
	// window folds at 70% of it, whatever room the operator was given.
	if limit := window * 7 / 10; room > limit {
		room = limit
	}
	// Size an oversized initial board snapshot at most once — before the very
	// first model call — so [messages[0], messages[1]] stays byte-identical
	// across the entire session for Prefix KV-Cache reuse.
	if !s.initSized && len(s.messages) > 1 && s.messages[1].Role == "user" {
		s.initSized = true
		maxInitTokens := room * 35 / 100
		initCeiling := 12000
		if room > 100000 {
			initCeiling = 64000
		}
		if maxInitTokens > initCeiling {
			maxInitTokens = initCeiling
		}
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
	trigger := room + graceTokens
	if hardCap := window * 85 / 100; trigger > hardCap {
		trigger = hardCap
	}
	if llm.EstimateTokens(s.messages, s.toolDefs(false)) < trigger {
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
	// True total-size hysteresis low-watermark: account for head + tool schema +
	// compacted summary overhead so post-compaction TOTAL request tokens always
	// drop into <=48% of room (reclaiming >=50% fresh append-only KV-cache runway
	// instead of re-compacting every 5-6 turns).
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
	headOverhead := llm.EstimateTokens(s.messages[:keep], s.toolDefs(false)) + summaryCap/3
	tailBudget := room*48/100 - headOverhead
	if maxTail := room * 38 / 100; tailBudget > maxTail {
		tailBudget = maxTail
	}
	if minTail := room * 16 / 100; tailBudget < minTail {
		tailBudget = minTail
	}
	for tailStart < len(s.messages)-2 && llm.EstimateTokens(s.messages[tailStart:], nil) > tailBudget {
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
	defer s.closeTranscript()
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
			s.appendTurnNote("[OBSERVER_STEER]\n" + steer)
		}
		flushLead := 4
		if s.cfg.MaxTurns >= 30 {
			flushLead = 6
		} else if s.cfg.MaxTurns >= 16 {
			flushLead = 8
		}
		if s.cfg.PreConcludeNote != "" && s.cfg.MaxTurns >= 10 && turn == s.cfg.MaxTurns-flushLead {
			s.appendTurnNote(s.cfg.PreConcludeNote)
		} else if s.cfg.CheckpointEvery > 0 && turn > 1 && (turn-1)%s.cfg.CheckpointEvery == 0 {
			s.appendTurnNote("[HYPOTHESIS CHECKPOINT] Pause before your next bash call: review your latest artifact (read_artifact) or board_read, state (1) what is proven vs disproven, (2) your highest-value remaining hypothesis, and (3) one decisive scripted experiment instead of micro-probing.")
		}
		// What the room said since the last call. It arrives before the request
		// and in place of nothing, so a operator that asked for help reads the answer
		// without being interrupted in what it was doing. When InboxWithAck is set,
		// read receipts are committed ONLY after the model call succeeds.
		var inboxAck func()
		if s.cfg.InboxWithAck != nil {
			if inbox, ack := s.cfg.InboxWithAck(); inbox != "" {
				s.appendTurnNote(inbox)
				inboxAck = ack
			} else if ack != nil {
				// Acknowledge filtered/skipped system rows that produced no text.
				ack()
			}
		} else if s.cfg.Inbox != nil {
			if inbox := s.cfg.Inbox(); inbox != "" {
				s.appendTurnNote(inbox)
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
		if inboxAck != nil {
			inboxAck()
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
			// the model thinking out loud. Nudge it back to work instead of ending the operator.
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
		results := s.executeToolBatch(runCtx, turn, resp.ToolCalls)
		for i, tc := range resp.ToolCalls {
			s.appendMsg(llm.Message{Role: "tool", ToolCallID: tc.ID, Content: results[i]})
		}
		if s.cfg.OnTurnComplete != nil {
			// The whole trace, oldest first: the observer keeps the last of it
			// for the model. It used to be given eight calls, which is less
			// than a rule about repeats needs when a operator pages or reads.
			s.cfg.OnTurnComplete(turn, s.RecentTrace(0))
		}
	}

	if ctx.Err() != nil {
		// The parent cancelled: solved, SIGTERM, or observer kill. No conclude call.
		res.TerminatedBy = "cancelled"
		return res, ctx.Err()
	}
	// The operator spent its own time. Summarize while the parent is still alive
	// so concrete leads reach the blackboard.
	res.TerminatedBy = "timeout"
	concludeCtx, cCancel := context.WithTimeout(ctx, s.cfg.ConcludeBudget)
	defer cCancel()
	// Allow a brief grace buffer on the single final conclude request so a turn
	// that just nudged over HistoryRoom keeps its hot KV-cache and verbatim
	// findings instead of triggering a destructive compaction right before JSON output.
	s.compactWithGrace(3500)
	concludePrompt := "[BUDGET EXHAUSTED — CONCLUDE PHASE]\n" +
		"Execution tools are now disabled. Output strict JSON summarizing confirmed facts, hot signals, dead_ends, and any verbatim flag." +
		concludeNote(s.cfg.ConcludeNote)
	if s.cfg.ThinkingPrefixCache && len(s.messages) > 2 && s.messages[len(s.messages)-1].Role == "tool" {
		s.appendTurnNote(concludePrompt)
	} else {
		s.appendMsg(llm.Message{Role: "user", Content: concludePrompt})
	}
	resp, err := s.completeConclude(concludeCtx)
	res.LostAnswers = s.lostAnswers
	if err == nil {
		res.FinalText = resp.Content
		res.Concluded = true
		res.TerminatedBy = res.TerminatedBy + "_concluded"
		s.appendMsg(llm.Message{Role: "assistant", Content: resp.Content, Reasoning: resp.Reasoning})
	}
	return res, nil
}

// concludeNote is what the one that runs the operator adds to the request for its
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
// once it is complete. The operator gives up after maxLostAnswers in a row.
func (s *Session) complete(ctx context.Context, withTools bool) (*llm.CompletionResponse, error) {
	return s.completeWithChoice(ctx, withTools, "")
}

func (s *Session) completeConclude(ctx context.Context) (*llm.CompletionResponse, error) {
	if s.cfg.PreserveToolPrefix && len(s.cfg.Tools) > 0 {
		resp, err := s.completeWithChoice(ctx, true, "none")
		if err == nil || ctx.Err() != nil {
			return resp, err
		}
		// Fallback cleanly for any non-OpenAI gateway that rejects tool_choice="none".
	}
	return s.completeWithChoice(ctx, false, "")
}

func (s *Session) completeWithChoice(ctx context.Context, withTools bool, toolChoice string) (*llm.CompletionResponse, error) {
	req := llm.CompletionRequest{
		ChallengeID:     s.cfg.ChallengeID,
		OperatorID:      s.cfg.OperatorID,
		Tier:            s.cfg.Tier,
		PinnedProfileID: s.cfg.PinnedProfileID,
		Messages:        s.messages,
	}
	if withTools {
		req.Tools = s.toolDefs(false)
		req.ToolChoice = toolChoice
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

// appendTurnNote delivers a mid-trajectory runtime update (inbox, checkpoint,
// pre-conclude reminder, or steer). When ThinkingPrefixCache is enabled and the
// latest message is the trailing unsent tool result from the just-finished turn,
// it attaches the update to that tool result so last_user_idx remains pinned at
// messages[1] and 100% of prior thinking-mode KV-cache prefixes stay valid.
func (s *Session) appendTurnNote(content string) {
	if s.cfg.ThinkingPrefixCache {
		if n := len(s.messages); n > 2 && s.messages[n-1].Role == "tool" {
			s.messages[n-1].Content += "\n\n" + content
			return
		}
	}
	s.appendUserMsg(content)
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
