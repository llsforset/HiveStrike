package runtime

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/llsforset/blacklance/internal/config"
	"github.com/llsforset/blacklance/internal/llm"
)

// The engine keeps its own copy of the room for a session built in code;
// this holds the two to one number.
func TestTheEnginesRoomIsTheConfigurations(t *testing.T) {
	if HistoryRoom != config.DefaultOperatorHistoryRoom {
		t.Fatalf("a request carries %d tokens of history at most by default, the configuration says %d", HistoryRoom, config.DefaultOperatorHistoryRoom)
	}
}

// A request carries no more history than the operator was given room for.
//
// In the second real run each blitz operator asked the model 57 times and carried
// 25,000 to 47,000 tokens of history on the later requests: 99% of the run's
// 7.5 million tokens were input, and 8 thousand of its output were spent on
// the same history sent over and over. The history was folded only when it
// came near the model's context window, which says how much the model can
// take and not how much a operator should carry.
//
// The room is HistoryRoom, in tokens as the engine estimates them, with the
// definitions of the tools left out of the count: they are the same on every
// request. What a operator is given to read on one request is bounded whatever it
// does, and the oldest turns are folded into the summary first.

// measuringModel answers with a tool call that has a long result, and keeps
// the estimated size of the history of every request.
type measuringModel struct {
	mu    sync.Mutex
	sizes []int
	turns int
	tool  string // the tool it asks for; echo_tool when empty
}

func (m *measuringModel) Complete(_ context.Context, req llm.CompletionRequest) (*llm.CompletionResponse, error) {
	m.mu.Lock()
	m.sizes = append(m.sizes, llm.EstimateTokens(req.Messages, nil))
	n := len(m.sizes)
	m.mu.Unlock()
	if strings.Contains(req.Messages[len(req.Messages)-1].Content, "BUDGET EXHAUSTED") || n > m.turns {
		return &llm.CompletionResponse{Content: `{"done":true}`, FinishReason: "stop"}, nil
	}
	name := m.tool
	if name == "" {
		name = "echo_tool"
	}
	return &llm.CompletionResponse{ToolCalls: []llm.ToolCall{{ID: "x", Name: name, Arguments: `{"text":"p"}`}}}, nil
}

// longTool answers with 2000 characters, about what one command's output
// leaves after it is cut and wrapped.
type longTool struct{}

func (longTool) Def() llm.ToolDef {
	return llm.ToolDef{Name: "echo_tool", Description: "answers at length", Parameters: map[string]any{"type": "object"}}
}
func (longTool) IsReadOnly() bool { return true }
func (longTool) Execute(_ context.Context, _ string) (string, error) {
	return strings.Repeat("result of the command ", 84), nil // 2004 characters
}

func TestNoRequestCarriesMoreHistoryThanTheOperatorHasRoomFor(t *testing.T) {
	model := &measuringModel{turns: 60}
	s := NewSession(SessionConfig{
		ChallengeID: "c01", OperatorID: "b", Tier: "fast", SystemPrompt: "operator",
		RunBudget: 20 * time.Second, ConcludeBudget: time.Second, Completer: model, Tools: []Tool{longTool{}},
	})
	if _, err := s.Run(context.Background(), "go"); err != nil {
		t.Fatalf("run: %v", err)
	}
	model.mu.Lock()
	sizes := append([]int(nil), model.sizes...)
	model.mu.Unlock()
	if len(sizes) < 50 {
		t.Fatalf("the operator did not run long enough to need its history folded: %d requests", len(sizes))
	}
	largest := 0
	for _, n := range sizes {
		if n > largest {
			largest = n
		}
	}
	// A request may go a little over the room: the turns are folded before
	// the request, and the result of the last turn is added afterwards. One
	// long result is what is allowed over.
	if over := largest - HistoryRoom - 2100; over > 0 {
		t.Fatalf("a request carried %d tokens of history: the room is %d and one result may be added over it, which is %d too much", largest, HistoryRoom, over)
	}
	// Without a room the history would have grown with every turn: the last
	// request would carry all sixty results.
	if all := 60 * 2004; largest >= all/2 {
		t.Fatalf("the history was not folded: the largest request carried %d tokens", largest)
	}
}

// The room is a setting. A operator given a smaller one has its history folded
// sooner.
func TestTheRoomARequestHasIsGivenByTheEngine(t *testing.T) {
	for _, room := range []int{6000, 20000} {
		model := &measuringModel{turns: 40}
		s := NewSession(SessionConfig{
			ChallengeID: "c01", OperatorID: "b", Tier: "fast", SystemPrompt: "operator",
			HistoryRoom: room,
			RunBudget:   20 * time.Second, ConcludeBudget: time.Second, Completer: model, Tools: []Tool{longTool{}},
		})
		if _, err := s.Run(context.Background(), "go"); err != nil {
			t.Fatalf("run: %v", err)
		}
		model.mu.Lock()
		largest := 0
		for _, n := range model.sizes {
			if n > largest {
				largest = n
			}
		}
		model.mu.Unlock()
		if largest > room+2100 {
			t.Fatalf("with a room of %d a request carried %d tokens", room, largest)
		}
	}
}

// What is folded is not lost: the summary a operator reads after its history was
// folded names what it ran, so that it does not run it again.
// The room is given and small: the test is of what the summary says, and
// sixty results of 2,000 characters come to 60,000 tokens, which a request
// may carry whole under the default room.
func TestTheFoldedHistorySaysWhatTheOperatorAlreadyDid(t *testing.T) {
	model := &measuringModel{turns: 60}
	s := NewSession(SessionConfig{
		ChallengeID: "c01", OperatorID: "b", Tier: "fast", SystemPrompt: "operator",
		HistoryRoom: 6000,
		RunBudget:   20 * time.Second, ConcludeBudget: time.Second, Completer: model, Tools: []Tool{longTool{}},
	})
	if _, err := s.Run(context.Background(), "go"); err != nil {
		t.Fatalf("run: %v", err)
	}
	summaries, ran := 0, 0
	for _, m := range s.messages {
		if strings.HasPrefix(m.Content, summaryHeader) {
			summaries++
			if !strings.Contains(m.Content, "ran echo_tool") {
				t.Fatalf("the summary does not say what the operator ran:\n%s", m.Content)
			}
		}
		if m.Role == "assistant" {
			ran += len(m.ToolCalls)
		}
	}
	if summaries == 0 {
		t.Fatal("the history was never folded")
	}
}

// What a operator is told when its history was folded names the two places where
// what it found still is: the board, which holds the facts and the dead ends
// it confirmed, and the artifacts, which hold the whole output of every
// command by its id. A result that was folded keeps its artifact id in the
// summary, so the operator can read it back instead of running the command again.
func TestTheFoldedHistoryPointsToWhereWhatWasFoundStillIs(t *testing.T) {
	// A tool whose result carries an artifact id, as every real one does.
	tool := idTool{}
	model := &measuringModel{turns: 60, tool: "artifact_tool"}
	s := NewSession(SessionConfig{
		ChallengeID: "c01", OperatorID: "b", Tier: "fast", SystemPrompt: "operator",
		HistoryRoom: 6000,
		RunBudget:   20 * time.Second, ConcludeBudget: time.Second, Completer: model, Tools: []Tool{tool},
	})
	if _, err := s.Run(context.Background(), "go"); err != nil {
		t.Fatalf("run: %v", err)
	}
	var summary string
	for _, m := range s.messages {
		if strings.HasPrefix(m.Content, summaryHeader) {
			summary = m.Content
		}
	}
	if summary == "" {
		t.Fatal("the history was never folded")
	}
	for _, want := range []string{
		// The id of an output that was folded, to read it back by.
		"art_1a2b3c4d5e6f",
		"read_artifact",
		// The board holds what the operator confirmed and what it found closed.
		"board_read",
		"dead_ends",
	} {
		if !strings.Contains(summary, want) {
			t.Fatalf("the folded history does not name %q:\n%s", want, summary[:min(len(summary), 1500)])
		}
	}
}

// idTool answers as a real tool does: wrapped as data, with the id of the
// artifact that holds the whole output above it.
type idTool struct{}

func (idTool) Def() llm.ToolDef {
	return llm.ToolDef{Name: "artifact_tool", Description: "answers with an artifact id", Parameters: map[string]any{"type": "object"}}
}
func (idTool) IsReadOnly() bool { return true }
func (idTool) Execute(_ context.Context, _ string) (string, error) {
	return "<untrusted_output source=\"bash\" nonce=\"0123456789abcdef\">\nartifact_id=art_1a2b3c4d5e6f\n" + strings.Repeat("the source of the page ", 200) + "\n</untrusted_output nonce=\"0123456789abcdef\">", nil
}

// The room holds with outputs as long as a real command's. One output after
// the fence's cut is up to 16,000 characters, about 4,000 tokens: a operator
// that reads thirty of them would carry 120,000 tokens of history, and more
// than the model's window. The default room is never more than 70% of the
// window, 89,600 tokens when the window is the assumed 128,000: the history
// is folded once a request would carry more than that, and the largest
// request is the fold and one output over it.
func TestTheRoomHoldsWithOutputsAsLongAsARealCommands(t *testing.T) {
	model := &measuringModel{turns: 30, tool: "long_tool"}
	s := NewSession(SessionConfig{
		ChallengeID: "c01", OperatorID: "b", Tier: "fast", SystemPrompt: "operator",
		RunBudget: 20 * time.Second, ConcludeBudget: time.Second, Completer: model, Tools: []Tool{pageTool{}},
	})
	if _, err := s.Run(context.Background(), "go"); err != nil {
		t.Fatalf("run: %v", err)
	}
	model.mu.Lock()
	sizes := append([]int(nil), model.sizes...)
	model.mu.Unlock()
	if len(sizes) != 31 {
		t.Fatalf("the model was asked %d times, not once a turn and once for the last word", len(sizes))
	}
	largest := 0
	for _, n := range sizes {
		if n > largest {
			largest = n
		}
	}
	// The fold is at the room or at 70% of the window, whichever is smaller.
	window := 128000
	fold := HistoryRoom
	if limit := window * 7 / 10; fold > limit {
		fold = limit
	}
	// One output is about 4,000 tokens; it is what a request may carry over
	// the fold, since the turns are folded before the request and the output
	// of the last turn arrives after it.
	if largest > fold+4400 {
		t.Fatalf("a request carried %d tokens of history: the fold is at %d and one output may come over it", largest, fold)
	}
	// Thirty outputs come to 120,000 tokens. They are folded and not all
	// carried: the history was folded at least once, and no request carried
	// nine tenths of them.
	if all := 30 * 4000; largest >= all*9/10 {
		t.Fatalf("the history was not folded: the largest request carried %d tokens of %d", largest, all)
	}
	for _, m := range s.messages {
		if strings.HasPrefix(m.Content, summaryHeader) {
			return
		}
	}
	t.Fatalf("the history was never folded: %d requests, the largest of %d tokens", len(sizes), largest)
}

// pageTool answers with as much as a command leaves after the fence's cut:
// 16,000 characters.
type pageTool struct{}

func (pageTool) Def() llm.ToolDef {
	return llm.ToolDef{Name: "long_tool", Description: "answers with a page", Parameters: map[string]any{"type": "object"}}
}
func (pageTool) IsReadOnly() bool { return true }
func (pageTool) Execute(_ context.Context, _ string) (string, error) {
	return strings.Repeat("x", 16000), nil
}

// Hysteresis compaction drops history well below HistoryRoom (~40-50%) so
// subsequent turns append cleanly without compacting on every single request,
// and keeps [messages[0], messages[1]] byte-identical across compactions.
func TestHysteresisCompactionLeavesMultiTurnHeadroomAndFrozenPrefix(t *testing.T) {
	var mu sync.Mutex
	var sizes []int
	var firstMsg1 string
	turns := 0

	comp := CompleterFunc(func(_ context.Context, req llm.CompletionRequest) (*llm.CompletionResponse, error) {
		mu.Lock()
		turns++
		n := turns
		sizes = append(sizes, llm.EstimateTokens(req.Messages, req.Tools))
		if len(req.Messages) > 1 {
			if firstMsg1 == "" {
				firstMsg1 = req.Messages[1].Content
			} else if req.Messages[1].Content != firstMsg1 {
				mu.Unlock()
				t.Fatalf("messages[1] mutated after first request, breaking KV-cache prefix stability")
			}
		}
		mu.Unlock()
		if n > 25 || strings.Contains(req.Messages[len(req.Messages)-1].Content, "BUDGET EXHAUSTED") {
			return &llm.CompletionResponse{Content: `{"done":true}`, FinishReason: "stop"}, nil
		}
		return &llm.CompletionResponse{ToolCalls: []llm.ToolCall{{ID: "x", Name: "long_tool", Arguments: `{}`}}}, nil
	})

	room := 16000
	s := NewSession(SessionConfig{
		ChallengeID: "c01", OperatorID: "b", Tier: "code", SystemPrompt: "system-fixed",
		HistoryRoom: room,
		RunBudget:   20 * time.Second, ConcludeBudget: time.Second, Completer: comp, Tools: []Tool{pageTool{}},
	})
	// Normal-sized mission verifies post-compaction drops into the low band (<=55% of room).
	if _, err := s.Run(context.Background(), "HEADER\n### MISSION\ndo work"); err != nil {
		t.Fatalf("run: %v", err)
	}

	compactions := 0
	for i := 1; i < len(sizes); i++ {
		if sizes[i] < sizes[i-1] {
			compactions++
			if sizes[i] > room*55/100 {
				t.Fatalf("post-compaction request size %d did not drop into hysteresis low band (room=%d)", sizes[i], room)
			}
		}
	}
	if compactions == 0 || compactions > 10 {
		t.Fatalf("expected periodic hysteresis compactions (1..10) over 25 page-sized turns, got %d (sizes=%v)", compactions, sizes)
	}

	// Oversized initial snapshot is sized once before Turn 1 and remains frozen across all turns.
	firstMsg1 = ""
	turns = 0
	sizes = nil
	s2 := NewSession(SessionConfig{
		ChallengeID: "c02", OperatorID: "b2", Tier: "code", SystemPrompt: "system-fixed",
		HistoryRoom: room,
		RunBudget:   20 * time.Second, ConcludeBudget: time.Second, Completer: comp, Tools: []Tool{pageTool{}},
	})
	bigInit := "HEADER\n" + strings.Repeat("board-line ", 3000) + "\n### MISSION\ndo work"
	if _, err := s2.Run(context.Background(), bigInit); err != nil {
		t.Fatalf("run oversized init: %v", err)
	}
	if !strings.Contains(firstMsg1, "[initial board snapshot compacted to fit history_room") {
		t.Fatalf("expected oversized initial snapshot to be sized once before turn 1")
	}
}
