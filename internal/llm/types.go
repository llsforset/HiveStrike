package llm

import "context"

type ToolDef struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Parameters  map[string]any `json:"parameters"`
}

type ToolCall struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

// ImageBlock carries a base64-encoded image attached to a multimodal message.
type ImageBlock struct {
	MimeType string `json:"mime_type"`
	Data     string `json:"data"`
}

// Message is one line of a conversation as it is sent to a model.
type Message struct {
	Role       string       `json:"role"`
	Content    string       `json:"content"`
	Images     []ImageBlock `json:"images,omitempty"`
	ToolCallID string       `json:"tool_call_id,omitempty"`
	ToolCalls  []ToolCall   `json:"tool_calls,omitempty"`
	// Reasoning is what a thinking model thought before it wrote an assistant
	// message. A gateway of that kind refuses the next request unless it is
	// sent back with the message, so it travels with the message: into the
	// next request, and into the transcript of the operator.
	Reasoning string `json:"reasoning,omitempty"`
}

type CompletionRequest struct {
	ChallengeID     string
	OperatorID      string
	Tier            string
	PinnedProfileID string
	Messages        []Message
	Tools           []ToolDef
	ToolChoice      string
	MaxTokens       int
	Temperature     *float64
	SkipLedger      bool
	// SkipCircuit keeps auxiliary callers (such as console UI translation) from
	// mutating a profile's failure streak or cooldown, so they cannot trip the
	// commander's gateway health probe and pause the squad.
	SkipCircuit bool
	// DisableThinking overrides a thinking-enabled profile for one compact call
	// (e.g. a planner JSON retry after a thinking-budget length truncation).
	DisableThinking bool
}

type CompletionResponse struct {
	ModelID          string
	Content          string
	Reasoning        string
	ToolCalls        []ToolCall
	FinishReason     string
	PromptTokens     int
	CompletionTokens int
}

type TokenRecorder interface {
	RecordTokens(ctx context.Context, challengeID, operatorID, modelID, tier string, promptTok, compTok int, costUSD float64)
}
