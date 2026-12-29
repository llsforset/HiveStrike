package llm

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/llsforset/blacklance/internal/config"
)

// A thinking model's gateway refuses the request that follows an answer of
// its own when the reasoning of that answer is not in it. The encoder is what
// puts the reasoning into the request, and it is asked for here on a real
// HTTP request, over the same path the engine uses.

// thinkingRequestGate stands where such a gateway stands: it answers 400,
// with the words of the one that refused the scout, unless every assistant
// message that carries a tool call also carries reasoning.
type thinkingRequestGate struct {
	got chan []map[string]any
}

func (g *thinkingRequestGate) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Messages []map[string]any `json:"messages"`
	}
	raw, _ := io.ReadAll(r.Body)
	_ = json.Unmarshal(raw, &body)
	g.got <- body.Messages
	for _, m := range body.Messages {
		if m["role"] != "assistant" {
			continue
		}
		if _, hasReasoning := m["reasoning_content"]; !hasReasoning {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"message":"The ` + "`reasoning_content`" + ` in the thinking mode must be passed back to the API"}}`))
			return
		}
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(`{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"ok"}}],"usage":{"prompt_tokens":1,"completion_tokens":1}}`))
}

func TestTheReasoningIsSentBackWithTheAnswerItBelongsTo(t *testing.T) {
	gate := &thinkingRequestGate{got: make(chan []map[string]any, 4)}
	server := httptest.NewServer(gate)
	defer server.Close()
	t.Setenv("BLACKLANCE_TEST_KEY", "a-key-for-this-test")

	profile := config.ModelProfile{ID: "thinker", Model: "thinking-model", BaseURL: server.URL, APIKeyEnv: "BLACKLANCE_TEST_KEY"}
	_, err := callOpenAICompatWithKey(context.Background(), server.Client(), profile, CompletionRequest{
		Messages: []Message{
			{Role: "system", Content: "You are a test operator."},
			{Role: "user", Content: "start"},
			{Role: "assistant", Content: "", Reasoning: "Look at the workspace first.", ToolCalls: []ToolCall{{ID: "tc1", Name: "bash", Arguments: `{"command":"ls"}`}}},
			{Role: "tool", ToolCallID: "tc1", Content: "a.txt"},
			{Role: "assistant", Content: `{"status":"concluded"}`, Reasoning: "Enough has been seen."},
		},
	}, "")
	if err != nil {
		t.Fatalf("the gateway refused the request: %v", err)
	}
	sent := <-gate.got
	if len(sent) != 5 {
		t.Fatalf("the request holds %d messages, not 5", len(sent))
	}
	if got := sent[2]["reasoning_content"]; got != "Look at the workspace first." {
		t.Fatalf("the reasoning of the answer that called the tool was sent as %q", got)
	}
	if got := sent[4]["reasoning_content"]; got != "Enough has been seen." {
		t.Fatalf("the reasoning of the final answer was sent as %q", got)
	}
	// The system prompt, the mission and the tool result never carry reasoning:
	// they are the messages at 0, 1 and 3, and none of them is sent with the field.
	for i, where := range map[int]string{0: "the system prompt", 1: "the mission", 3: "the tool result"} {
		if _, has := sent[i]["reasoning_content"]; has {
			t.Fatalf("%s (message %d) was sent with a reasoning_content field", where, i)
		}
	}
}

func TestAModelThatDidNotReasonIsAskedWithoutAReasoningField(t *testing.T) {
	// With thinking off, or a model that never reasons, the answer holds no
	// reasoning and the request is as it was before: no empty field is added.
	var got map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &got)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"ok"}}],"usage":{"prompt_tokens":1,"completion_tokens":1}}`))
	}))
	defer server.Close()
	t.Setenv("BLACKLANCE_TEST_KEY", "a-key-for-this-test")
	profile := config.ModelProfile{ID: "plain", Model: "plain-model", BaseURL: server.URL, APIKeyEnv: "BLACKLANCE_TEST_KEY"}
	_, err := callOpenAICompatWithKey(context.Background(), server.Client(), profile, CompletionRequest{
		Messages: []Message{
			{Role: "user", Content: "start"},
			{Role: "assistant", Content: "", ToolCalls: []ToolCall{{ID: "tc1", Name: "bash", Arguments: `{"command":"ls"}`}}},
			{Role: "tool", ToolCallID: "tc1", Content: "a.txt"},
		},
	}, "")
	if err != nil {
		t.Fatalf("the call failed: %v", err)
	}
	msgs := got["messages"].([]any)
	if len(msgs) != 3 {
		t.Fatalf("the request holds %d messages, not 3", len(msgs))
	}
	for i := range msgs {
		if _, has := msgs[i].(map[string]any)["reasoning_content"]; has {
			t.Fatalf("message %d was sent with a reasoning_content field though no answer reasoned", i)
		}
	}
	if !strings.Contains(got["model"].(string), "plain-model") {
		t.Fatalf("the request names the model %v", got["model"])
	}
}
