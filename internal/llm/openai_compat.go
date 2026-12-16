package llm

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/llsforset/HiveStrike/internal/config"
)

type apiError struct {
	StatusCode     int
	Body           string
	QuotaExhausted bool
	Retryable      bool
	Committed      bool
}

func (e *apiError) Error() string {
	return fmt.Sprintf("llm status=%d quota=%v retryable=%v committed=%v body=%s", e.StatusCode, e.QuotaExhausted, e.Retryable, e.Committed, e.Body)
}

func isQuotaExhausted(status int, body string) bool {
	if status == http.StatusPaymentRequired {
		return true
	}
	low := strings.ToLower(body)
	for _, kw := range []string{"insufficient_quota", "credit balance", "quota exceeded", "arrears", "balance is not enough"} {
		if strings.Contains(low, kw) {
			return true
		}
	}
	return false
}

func callOpenAICompat(ctx context.Context, hc *http.Client, p config.ModelProfile, req CompletionRequest) (*CompletionResponse, error) {
	if p.BaseURL == "" {
		p.BaseURL = os.Getenv("LLM_GATEWAY_URL")
	}
	url := strings.TrimRight(p.BaseURL, "/") + "/chat/completions"
	maxTok := req.MaxTokens
	if maxTok <= 0 {
		maxTok = p.MaxTokens
	}
	if maxTok <= 0 {
		maxTok = 4096
	}
	payload := map[string]any{
		"model":      p.Model,
		"messages":   encodeMessages(req.Messages),
		"max_tokens": maxTok,
		"stream":     true,
	}
	if req.Temperature != nil {
		payload["temperature"] = *req.Temperature
	}
	if p.ReasoningEffort != "" {
		payload["reasoning_effort"] = p.ReasoningEffort
	}
	if p.ThinkingType != "" {
		payload["thinking"] = map[string]any{"type": p.ThinkingType}
	}
	if p.EnableThinking != nil {
		payload["enable_thinking"] = *p.EnableThinking
	}
	if p.StreamUsage {
		payload["stream_options"] = map[string]any{"include_usage": true}
	}
	if len(req.Tools) > 0 {
		tools := make([]map[string]any, 0, len(req.Tools))
		for _, t := range req.Tools {
			tools = append(tools, map[string]any{
				"type": "function",
				"function": map[string]any{
					"name":        t.Name,
					"description": t.Description,
					"parameters":  t.Parameters,
				},
			})
		}
		payload["tools"] = tools
	}
	rawReq, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(rawReq))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if key := os.Getenv(p.APIKeyEnv); key != "" {
		httpReq.Header.Set("Authorization", "Bearer "+key)
	}
	resp, err := hc.Do(httpReq)
	if err != nil {
		return nil, &apiError{StatusCode: 0, Body: err.Error(), Retryable: true}
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		rawBody, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		q := isQuotaExhausted(resp.StatusCode, string(rawBody))
		retryable := !q && (resp.StatusCode == 408 || resp.StatusCode == 429 || resp.StatusCode >= 500)
		return nil, &apiError{StatusCode: resp.StatusCode, Body: string(rawBody), QuotaExhausted: q, Retryable: retryable}
	}
	if strings.Contains(resp.Header.Get("Content-Type"), "text/event-stream") {
		return parseSSE(resp.Body, p.ID)
	}
	rawBody, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	return parseJSONCompletion(rawBody, p.ID)
}

func parseJSONCompletion(rawBody []byte, modelID string) (*CompletionResponse, error) {
	var parsed struct {
		Choices []struct {
			FinishReason string `json:"finish_reason"`
			Message      struct {
				Content          string `json:"content"`
				ReasoningContent string `json:"reasoning_content"`
				ToolCalls        []struct {
					ID       string `json:"id"`
					Function struct {
						Name      string `json:"name"`
						Arguments string `json:"arguments"`
					} `json:"function"`
				} `json:"tool_calls"`
			} `json:"message"`
		} `json:"choices"`
		Usage struct {
			PromptTokens     int `json:"prompt_tokens"`
			CompletionTokens int `json:"completion_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(rawBody, &parsed); err != nil {
		return nil, fmt.Errorf("decode llm response: %w", err)
	}
	if len(parsed.Choices) == 0 {
		return nil, &apiError{StatusCode: 200, Body: "empty choices", Retryable: true}
	}
	c := parsed.Choices[0]
	out := &CompletionResponse{
		ModelID:          modelID,
		Content:          c.Message.Content,
		Reasoning:        c.Message.ReasoningContent,
		FinishReason:     c.FinishReason,
		PromptTokens:     parsed.Usage.PromptTokens,
		CompletionTokens: parsed.Usage.CompletionTokens,
	}
	for _, tc := range c.Message.ToolCalls {
		out.ToolCalls = append(out.ToolCalls, ToolCall{ID: tc.ID, Name: tc.Function.Name, Arguments: tc.Function.Arguments})
	}
	if out.Content == "" && len(out.ToolCalls) == 0 {
		return nil, &apiError{StatusCode: 200, Body: "empty content and tool_calls", Retryable: true}
	}
	return out, nil
}

func parseSSE(body io.Reader, modelID string) (*CompletionResponse, error) {
	sc := bufio.NewScanner(body)
	sc.Buffer(make([]byte, 0, 64*1024), 4<<20)
	st := &sseState{modelID: modelID, calls: map[int]*ToolCall{}}
	committed := func() bool { return st.committed }

	// The reader closes the channel at EOF. A closed channel is the only end
	// signal, so buffered lines are always drained before the stream is judged,
	// even when a short response arrives in one piece.
	lines := make(chan string, 64)
	done := make(chan struct{})
	var readErr error
	go func() {
		for sc.Scan() {
			select {
			case <-done:
				return
			case lines <- sc.Text():
			}
		}
		readErr = sc.Err()
		close(lines)
	}()

	idle := time.NewTimer(45 * time.Second)
	defer idle.Stop()
	ended := func() error {
		if st.content == "" && len(st.calls) == 0 {
			return &apiError{StatusCode: 200, Body: "empty stream", Retryable: !st.committed, Committed: st.committed}
		}
		if readErr != nil {
			return &apiError{StatusCode: 200, Body: readErr.Error(), Retryable: !st.committed, Committed: st.committed}
		}
		// Some gateways close the stream without a [DONE] line after a finish_reason.
		if st.finish != "" {
			return nil
		}
		return &apiError{StatusCode: 200, Body: "stream ended without DONE", Retryable: !st.committed, Committed: st.committed}
	}
	for {
		select {
		case <-idle.C:
			if committed() {
				return nil, &apiError{StatusCode: 200, Body: "stream idle after commit", Committed: true}
			}
			return nil, &apiError{StatusCode: 200, Body: "stream idle", Retryable: true}
		case line, ok := <-lines:
			if !ok {
				if err := ended(); err != nil {
					return nil, err
				}
				return st.result(), nil
			}
			if !idle.Stop() {
				select {
				case <-idle.C:
				default:
				}
			}
			idle.Reset(45 * time.Second)
			if out, complete := st.feed(line); complete {
				if out == nil {
					return nil, &apiError{StatusCode: 200, Body: "empty stream", Retryable: !st.committed, Committed: st.committed}
				}
				return out, nil
			}
		}
	}
}

type sseState struct {
	modelID            string
	content, reasoning string
	finish             string
	calls              map[int]*ToolCall
	prompt, completion int
	committed          bool
}

func (s *sseState) result() *CompletionResponse {
	out := &CompletionResponse{ModelID: s.modelID, Content: s.content, Reasoning: s.reasoning, FinishReason: s.finish, PromptTokens: s.prompt, CompletionTokens: s.completion}
	for i := 0; i < len(s.calls); i++ {
		if tc := s.calls[i]; tc != nil {
			out.ToolCalls = append(out.ToolCalls, *tc)
		}
	}
	return out
}

// feed handles one stream line. The second result is true once the response is
// complete.
func (s *sseState) feed(raw string) (*CompletionResponse, bool) {
	line := strings.TrimSpace(raw)
	if line == "" || strings.HasPrefix(line, ":") || !strings.HasPrefix(line, "data:") {
		return nil, false
	}
	data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
	if data == "[DONE]" {
		out := s.result()
		if out.Content == "" && len(out.ToolCalls) == 0 {
			return nil, true
		}
		return out, true
	}
	var chunk struct {
		Choices []struct {
			FinishReason *string `json:"finish_reason"`
			Delta        struct {
				Content          string `json:"content"`
				ReasoningContent string `json:"reasoning_content"`
				ToolCalls        []struct {
					Index    int    `json:"index"`
					ID       string `json:"id"`
					Function struct {
						Name      string `json:"name"`
						Arguments string `json:"arguments"`
					} `json:"function"`
				} `json:"tool_calls"`
			} `json:"delta"`
		} `json:"choices"`
		Usage *struct {
			PromptTokens     int `json:"prompt_tokens"`
			CompletionTokens int `json:"completion_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal([]byte(data), &chunk); err != nil {
		return nil, false
	}
	if chunk.Usage != nil && chunk.Usage.PromptTokens > 0 {
		s.prompt, s.completion = chunk.Usage.PromptTokens, chunk.Usage.CompletionTokens
	}
	if len(chunk.Choices) == 0 {
		return nil, false
	}
	if chunk.Choices[0].FinishReason != nil && *chunk.Choices[0].FinishReason != "" {
		s.finish = *chunk.Choices[0].FinishReason
	}
	d := chunk.Choices[0].Delta
	if d.Content != "" {
		s.content += d.Content
		s.committed = true
	}
	s.reasoning += d.ReasoningContent
	for _, tc := range d.ToolCalls {
		cur := s.calls[tc.Index]
		if cur == nil {
			cur = &ToolCall{}
			s.calls[tc.Index] = cur
		}
		if tc.ID != "" {
			cur.ID = tc.ID
		}
		cur.Name += tc.Function.Name
		cur.Arguments += tc.Function.Arguments
		s.committed = true
	}
	return nil, false
}

func encodeMessages(msgs []Message) []map[string]any {
	out := make([]map[string]any, 0, len(msgs))
	for _, m := range msgs {
		obj := map[string]any{"role": m.Role, "content": m.Content}
		if m.Reasoning != "" {
			// What a thinking model thought before this message. Some gateways
			// refuse a request that leaves it out (DeepSeek: 400, "The
			// reasoning_content in the thinking mode must be passed back").
			obj["reasoning_content"] = m.Reasoning
		}
		if m.ToolCallID != "" {
			obj["tool_call_id"] = m.ToolCallID
		}
		if len(m.ToolCalls) > 0 {
			tcs := make([]map[string]any, 0, len(m.ToolCalls))
			for _, tc := range m.ToolCalls {
				tcs = append(tcs, map[string]any{
					"id":       tc.ID,
					"type":     "function",
					"function": map[string]any{"name": tc.Name, "arguments": tc.Arguments},
				})
			}
			obj["tool_calls"] = tcs
		}
		out = append(out, obj)
	}
	return out
}

func isAPIError(err error) (*apiError, bool) {
	var ae *apiError
	if errors.As(err, &ae) {
		return ae, true
	}
	return nil, false
}

// EstimateTokens is a local count for gateways that send no usage block.
// ASCII runs at roughly four bytes per token, other scripts near one token per rune.
func EstimateTokens(msgs []Message, tools []ToolDef) int {
	total := 0
	for _, m := range msgs {
		total += 8 + estimateString(m.Content)
		for _, tc := range m.ToolCalls {
			total += 12 + estimateString(tc.Name) + estimateString(tc.Arguments)
		}
	}
	if len(tools) > 0 {
		if b, err := json.Marshal(tools); err == nil {
			total += estimateString(string(b))
		}
	}
	return total
}

func estimateString(s string) int {
	ascii, other := 0, 0
	for _, r := range s {
		if r < 128 {
			ascii++
		} else {
			other++
		}
	}
	return ascii/4 + other
}

// One call may run for ten minutes in total. A thinking model on the reason
// tier streams its reasoning for several minutes before the first useful
// token; a shorter cap cut exactly those calls. A hung stream is caught much
// earlier by the idle timeout in parseSSE, and a runaway bee by its budget.
const maxCallTime = 10 * time.Minute

var defaultHTTPClient = &http.Client{Timeout: maxCallTime}
