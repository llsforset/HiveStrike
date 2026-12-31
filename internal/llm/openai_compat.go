package llm

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/llsforset/blacklance/internal/config"
	"github.com/llsforset/blacklance/internal/masking"
)

type apiError struct {
	StatusCode      int
	Body            string
	QuotaExhausted  bool
	Retryable       bool
	Committed       bool
	MinuteRateLimit bool
	RetryAfter      time.Duration
}

func (e *apiError) Error() string {
	return fmt.Sprintf("llm status=%d quota=%v retryable=%v committed=%v body=%s", e.StatusCode, e.QuotaExhausted, e.Retryable, e.Committed, e.Body)
}

func isMinuteRateLimit(status int, body string, retryAfter time.Duration) bool {
	if status != http.StatusTooManyRequests {
		return false
	}
	if retryAfter > 0 {
		return true
	}
	low := strings.ToLower(body)
	for _, kw := range []string{
		"tokens limit for minute", "requests limit for minute", "token limit",
		"rate_limit", "too many requests", "tpm", "rpm", "访问限制",
	} {
		if strings.Contains(low, kw) {
			return true
		}
	}
	return false
}

func parseRetryAfter(val string) time.Duration {
	val = strings.TrimSpace(val)
	if val == "" {
		return 0
	}
	if secs, err := strconv.Atoi(val); err == nil && secs > 0 {
		d := time.Duration(secs) * time.Second
		if d > 60*time.Second {
			d = 60 * time.Second
		}
		return d
	}
	if t, err := http.ParseTime(val); err == nil {
		if d := time.Until(t); d > 0 {
			if d > 60*time.Second {
				d = 60 * time.Second
			}
			return d
		}
	}
	return 0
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

// CompleteProfile sends a single request directly to p without going through a
// Router (no shared semaphore, circuit breaker, or token ledger). Used by
// standalone auxiliary callers such as the optional console translator.
func CompleteProfile(ctx context.Context, hc *http.Client, p config.ModelProfile, req CompletionRequest, keyOverride string) (*CompletionResponse, error) {
	if hc == nil {
		hc = defaultHTTPClient
	}
	return callOpenAICompatWithKey(ctx, hc, p, req, keyOverride)
}

func callOpenAICompatWithKey(ctx context.Context, hc *http.Client, p config.ModelProfile, req CompletionRequest, keyOverride string) (*CompletionResponse, error) {
	if p.BaseURL == "" {
		p.BaseURL = os.Getenv("LLM_GATEWAY_URL")
	}
	url := strings.TrimRight(p.BaseURL, "/") + "/chat/completions"
	maxTok := fitMaxTokens(req.MaxTokens, p, req.Messages, req.Tools)
	thinkingOff := p.ThinkingOff() || req.DisableThinking
	payload := map[string]any{
		"model":      p.Model,
		"messages":   encodeMessagesFor(req.Messages, !thinkingOff),
		"max_tokens": maxTok,
		"stream":     true,
	}
	if req.OperatorID != "" {
		payload["user"] = req.OperatorID
	}
	if req.Temperature != nil {
		payload["temperature"] = *req.Temperature
	}
	if p.ReasoningEffort != "" && !req.DisableThinking {
		payload["reasoning_effort"] = p.ReasoningEffort
	}
	if req.DisableThinking {
		if p.ThinkingType != "" {
			payload["thinking"] = map[string]any{"type": "disabled"}
		}
		if p.EnableThinking != nil {
			payload["enable_thinking"] = false
		}
	} else {
		if p.ThinkingType != "" {
			payload["thinking"] = map[string]any{"type": p.ThinkingType}
		}
		if p.EnableThinking != nil {
			payload["enable_thinking"] = *p.EnableThinking
		}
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
		if req.ToolChoice != "" {
			payload["tool_choice"] = req.ToolChoice
		}
	}
	rawReq, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	reqCtx := ctx
	if req.OperatorID != "" || req.ChallengeID != "" {
		sid := req.OperatorID
		if req.ChallengeID != "" && req.OperatorID != "" {
			sid = req.ChallengeID + "/" + req.OperatorID
		} else if sid == "" {
			sid = req.ChallengeID
		}
		reqCtx = masking.WithSessionID(reqCtx, sid)
	}
	httpReq, err := http.NewRequestWithContext(reqCtx, http.MethodPost, url, bytes.NewReader(rawReq))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	key := keyOverride
	if key == "" && p.APIKeyEnv != "" {
		key = os.Getenv(p.APIKeyEnv)
	}
	if key != "" {
		httpReq.Header.Set("Authorization", "Bearer "+key)
	}
	if err := masking.ApplyRequest(httpReq); err != nil {
		return nil, &apiError{StatusCode: http.StatusForbidden, Body: err.Error(), Retryable: false}
	}
	resp, err := hc.Do(httpReq)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, &apiError{StatusCode: 0, Body: err.Error(), Retryable: true}
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		rawBody, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		q := isQuotaExhausted(resp.StatusCode, string(rawBody))
		retryable := !q && (resp.StatusCode == 408 || resp.StatusCode == 429 || resp.StatusCode >= 500)
		ra := parseRetryAfter(resp.Header.Get("Retry-After"))
		minRL := !q && isMinuteRateLimit(resp.StatusCode, string(rawBody), ra)
		return nil, &apiError{
			StatusCode:      resp.StatusCode,
			Body:            string(rawBody),
			QuotaExhausted:  q,
			Retryable:       retryable,
			MinuteRateLimit: minRL,
			RetryAfter:      ra,
		}
	}
	masking.RestoreResponse(resp)
	if strings.Contains(strings.ToLower(resp.Header.Get("Content-Type")), "text/event-stream") {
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
		if out.FinishReason == "length" && out.Reasoning != "" {
			return out, nil
		}
		return nil, &apiError{StatusCode: 200, Body: "empty content and tool_calls", Retryable: true}
	}
	return out, nil
}

func parseSSE(body io.Reader, modelID string) (*CompletionResponse, error) {
	sc := bufio.NewScanner(body)
	sc.Buffer(make([]byte, 0, 64*1024), 4<<20)
	st := &sseState{modelID: modelID, calls: map[int]*sseToolCall{}}
	committed := func() bool { return st.committed }

	// The reader closes the channel at EOF. Closing done on exit guarantees the
	// scanner goroutine cannot leak on early [DONE] or idle timeout returns.
	lines := make(chan string, 64)
	done := make(chan struct{})
	defer close(done)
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
		if st.content.Len() == 0 && len(st.calls) == 0 {
			if st.finish == "length" && st.reasoning.Len() > 0 {
				return nil
			}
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

type sseToolCall struct {
	id   string
	name strings.Builder
	args strings.Builder
}

type sseState struct {
	modelID            string
	content, reasoning strings.Builder
	finish             string
	calls              map[int]*sseToolCall
	prompt, completion int
	committed          bool
}

func (s *sseState) result() *CompletionResponse {
	out := &CompletionResponse{
		ModelID:          s.modelID,
		Content:          s.content.String(),
		Reasoning:        s.reasoning.String(),
		FinishReason:     s.finish,
		PromptTokens:     s.prompt,
		CompletionTokens: s.completion,
	}
	if len(s.calls) > 0 {
		idxs := make([]int, 0, len(s.calls))
		for k := range s.calls {
			idxs = append(idxs, k)
		}
		sort.Ints(idxs)
		for _, k := range idxs {
			if tc := s.calls[k]; tc != nil {
				out.ToolCalls = append(out.ToolCalls, ToolCall{
					ID:        tc.id,
					Name:      tc.name.String(),
					Arguments: tc.args.String(),
				})
			}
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
			if out.FinishReason == "length" && out.Reasoning != "" {
				return out, true
			}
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
		s.content.WriteString(d.Content)
		s.committed = true
	}
	if d.ReasoningContent != "" {
		s.reasoning.WriteString(d.ReasoningContent)
	}
	for _, tc := range d.ToolCalls {
		cur := s.calls[tc.Index]
		if cur == nil {
			cur = &sseToolCall{}
			s.calls[tc.Index] = cur
		}
		if tc.ID != "" {
			cur.id = tc.ID
		}
		cur.name.WriteString(tc.Function.Name)
		cur.args.WriteString(tc.Function.Arguments)
		s.committed = true
	}
	return nil, false
}

func encodeMessagesFor(msgs []Message, keepReasoning bool) []map[string]any {
	// Only assistant turns after the most recent user message need their
	// reasoning_content passed back (DeepSeek thinking-mode contract). Earlier
	// user-turn reasoning wastes prompt tokens across every subsequent step.
	lastUser := -1
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == "user" {
			lastUser = i
			break
		}
	}
	out := make([]map[string]any, 0, len(msgs))
	for i, m := range msgs {
		var contentVal any = m.Content
		if len(m.Images) > 0 {
			parts := make([]map[string]any, 0, len(m.Images)+1)
			if m.Content != "" {
				parts = append(parts, map[string]any{"type": "text", "text": m.Content})
			}
			for _, img := range m.Images {
				if img.MimeType == "" || img.Data == "" {
					continue
				}
				parts = append(parts, map[string]any{
					"type": "image_url",
					"image_url": map[string]any{
						"url": "data:" + img.MimeType + ";base64," + img.Data,
					},
				})
			}
			if len(parts) > 0 {
				contentVal = parts
			}
		}
		obj := map[string]any{"role": m.Role, "content": contentVal}
		if keepReasoning && m.Reasoning != "" && i > lastUser {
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
	lastUser := -1
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == "user" {
			lastUser = i
			break
		}
	}
	total := 0
	for i, m := range msgs {
		total += 8 + estimateString(m.Content)
		// Match Pi compaction.ts ESTIMATED_IMAGE_CHARS (4800 chars ≈ 1200 tokens per image).
		if len(m.Images) > 0 {
			total += len(m.Images) * 1200
		}
		if i > lastUser {
			total += estimateString(m.Reasoning)
		}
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

// fitMaxTokens resolves the output token budget for one request and dynamically
// clamps it to the profile's remaining context window so configuring max_tokens
// up to the full window (e.g. 1M) maximizes completion capacity without causing
// HTTP 400 errors (prompt_tokens + max_tokens > context_window).
func fitMaxTokens(requested int, p config.ModelProfile, msgs []Message, tools []ToolDef) int {
	maxTok := requested
	if maxTok <= 0 {
		maxTok = p.MaxTokens
	}
	if maxTok <= 0 {
		maxTok = 4096
	}
	if p.ContextWindow > 0 {
		estIn := EstimateTokens(msgs, tools)
		// Reserve a conservative 1.5x margin over the char heuristic plus 4K framing
		// headroom so tokenizer differences on dense code/JSON/CJK never overrun.
		reserved := estIn*3/2 + 4096
		if avail := p.ContextWindow - reserved; avail >= 1024 && maxTok > avail {
			maxTok = avail
		}
	}
	return maxTok
}

// One call may run for ten minutes in total. A thinking model on the reason
// tier streams its reasoning for several minutes before the first useful
// token; a shorter cap cut exactly those calls. A hung stream is caught much
// earlier by the idle timeout in parseSSE, and a runaway operator by its budget.
const maxCallTime = 10 * time.Minute

// DialFunc optionally overrides how the LLM HTTP client dials endpoints (e.g.
// via an egress jump-host tunnel). Returning (nil, nil) falls back to direct.
type DialFunc func(ctx context.Context, network, addr string) (net.Conn, error)

var customDialer atomic.Pointer[DialFunc]

// SetDialContext installs or clears (nil) an optional egress dialer for LLM calls.
func SetDialContext(fn DialFunc) {
	if fn == nil {
		customDialer.Store(nil)
		return
	}
	customDialer.Store(&fn)
}

var defaultHTTPClient = func() *http.Client {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.MaxIdleConns = 128
	tr.MaxIdleConnsPerHost = 64
	baseDialer := &net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}
	tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		if fp := customDialer.Load(); fp != nil && *fp != nil {
			conn, err := (*fp)(ctx, network, addr)
			if err != nil || conn != nil {
				return conn, err
			}
		}
		return baseDialer.DialContext(ctx, network, addr)
	}
	return &http.Client{Timeout: maxCallTime, Transport: tr}
}()
