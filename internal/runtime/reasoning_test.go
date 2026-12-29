package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/llsforset/blacklance/internal/llm"
)

// A thinking model may reason before it calls a tool, and a gateway of that
// kind refuses the next request unless that reasoning is sent back with the
// assistant message it belongs to. The first real run of a thinking model on
// the TSecBench range lost a scout on its eleventh call to exactly this: the
// reasoning was dropped when the answer was written into the history.

// thinkingGateway is what such a gateway does: it reasons on its first answer,
// and afterwards serves a request only when the reasoning of every earlier
// answer of its own is still attached to it.
type thinkingGateway struct {
	turns int
}

var errReasoningNotPassedBack = errors.New("The `reasoning_content` in the thinking mode must be passed back to the API")

func (g *thinkingGateway) Complete(_ context.Context, req llm.CompletionRequest) (*llm.CompletionResponse, error) {
	g.turns++
	for _, m := range req.Messages {
		if m.Role != "assistant" {
			continue
		}
		if m.Reasoning == "" {
			return nil, errReasoningNotPassedBack
		}
	}
	switch g.turns {
	case 1:
		return &llm.CompletionResponse{
			Reasoning: "The workspace first, then the target.",
			ToolCalls: []llm.ToolCall{{ID: "tc1", Name: "echo_tool", Arguments: `{"text":"probe"}`}},
		}, nil
	case 2:
		return &llm.CompletionResponse{
			Reasoning: "The tool answered; now the last word.",
			Content:   `{"status":"concluded","summary":"done after thinking"}`,
		}, nil
	}
	return &llm.CompletionResponse{Content: `{"status":"concluded","summary":"done"}`}, nil
}

func newThinkingSession(t *testing.T, completer Completer) *Session {
	t.Helper()
	return NewSession(SessionConfig{
		ChallengeID:    "c01",
		OperatorID:     "scout-1",
		Tier:           "fast",
		SystemPrompt:   "You are a test operator.",
		RunBudget:      5 * time.Second,
		ConcludeBudget: 2 * time.Second,
		Completer:      completer,
		Tools:          []Tool{echoTool{}},
		TranscriptPath: t.TempDir() + "/tx.jsonl",
	})
}

func TestTheReasoningOfAnAnswerTravelsWithItIntoTheNextRequest(t *testing.T) {
	g := &thinkingGateway{}
	s := newThinkingSession(t, g)
	res, err := s.Run(context.Background(), "start")
	if err != nil {
		t.Fatalf("the gateway refused a request: %v", err)
	}
	if !strings.Contains(res.FinalText, "done after thinking") || res.Turns != 2 {
		t.Fatalf("the operator did not finish its two turns: %+v", res)
	}
}

func TestTheReasoningSurvivesTheCheckpointOfATranscript(t *testing.T) {
	// A operator that is resumed reads its transcript back, and its next request
	// holds the answers of the earlier run: the reasoning has to be in the file.
	path := t.TempDir() + "/tx.jsonl"
	first := newThinkingSession(t, &thinkingGateway{})
	first.cfg.TranscriptPath = path
	if _, err := first.Run(context.Background(), "start"); err != nil {
		t.Fatalf("the first run failed: %v", err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("the transcript was not written: %v", err)
	}
	var kept int
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		var m llm.Message
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Fatalf("a line of the transcript is not a message: %v", err)
		}
		if m.Role == "assistant" && m.Reasoning != "" {
			kept++
		}
	}
	if kept != 2 {
		t.Fatalf("the transcript keeps the reasoning of %d answers, not of both", kept)
	}

	// The second run opens on the transcript of the first, and its gateway
	// refuses a request that lacks the reasoning of any earlier answer.
	resumed := NewSession(SessionConfig{
		ChallengeID:    "c01",
		OperatorID:     "scout-1",
		Tier:           "fast",
		SystemPrompt:   "You are a test operator.",
		RunBudget:      5 * time.Second,
		ConcludeBudget: 2 * time.Second,
		Completer:      &thinkingGateway{},
		Tools:          []Tool{echoTool{}},
		TranscriptPath: path,
	})
	res, err := resumed.Run(context.Background(), "continue")
	if err != nil {
		t.Fatalf("the gateway refused the request of the resumed operator: %v", err)
	}
	if !strings.Contains(res.FinalText, "done") {
		t.Fatalf("the resumed operator did not finish: %+v", res)
	}
}
