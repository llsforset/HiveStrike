package console

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
)

// ModelProfileView is the public representation of a model profile returned by
// GET /api/models. Raw API keys are NEVER included.
type ModelProfileView struct {
	ID              string  `json:"id"`
	Tier            string  `json:"tier"`
	Model           string  `json:"model"`
	BaseURL         string  `json:"base_url"`
	APIKeyEnv       string  `json:"api_key_env"`
	HasAPIKey       bool    `json:"has_api_key"`
	ContextWindow   int     `json:"context_window"`
	MaxTokens       int     `json:"max_tokens"`
	ThinkingType    string  `json:"thinking_type"`
	ReasoningEffort string  `json:"reasoning_effort"`
	EnableThinking  *bool   `json:"enable_thinking,omitempty"`
	Family          string  `json:"family"`
	InputCostPer1M  float64 `json:"input_cost_per_1m"`
	OutputCostPer1M float64 `json:"output_cost_per_1m"`
	MaxConcurrency  int     `json:"max_concurrency"`
	StreamUsage     bool    `json:"stream_usage"`
	CooldownUntil   int64   `json:"cooldown_until"`
	CooldownSec     int64   `json:"cooldown_sec"`
}

// ModelProfileInput is the write payload accepted by model configuration endpoints.
// Leaving APIKey empty preserves any existing stored inline key unless ClearAPIKey is true.
type ModelProfileInput struct {
	ID              string  `json:"id"`
	Tier            string  `json:"tier"`
	Model           string  `json:"model"`
	BaseURL         string  `json:"base_url"`
	APIKeyEnv       string  `json:"api_key_env"`
	APIKey          string  `json:"api_key,omitempty"`
	ClearAPIKey     bool    `json:"clear_api_key,omitempty"`
	ContextWindow   int     `json:"context_window"`
	MaxTokens       int     `json:"max_tokens"`
	ThinkingType    string  `json:"thinking_type"`
	ReasoningEffort string  `json:"reasoning_effort"`
	EnableThinking  *bool   `json:"enable_thinking,omitempty"`
	Family          string  `json:"family"`
	InputCostPer1M  float64 `json:"input_cost_per_1m"`
	OutputCostPer1M float64 `json:"output_cost_per_1m"`
	MaxConcurrency  int     `json:"max_concurrency"`
	StreamUsage     bool    `json:"stream_usage"`
}

// ModelStore backs the Model Config page with hot-reload & persistence.
type ModelStore interface {
	ListModels() []ModelProfileView
	SaveModels(inputs []ModelProfileInput) (string, error)
	UpsertModel(id string, in ModelProfileInput) (string, error)
	DeleteModel(id string) (string, error)
	TestModel(ctx context.Context, id string, override *ModelProfileInput) (int64, error)
}

const maxModelsBody = 128 << 10

func (c *Console) requireModelControl(w http.ResponseWriter, r *http.Request) bool {
	if reason, ok := fromTheConsole(r); !ok {
		writeControlError(w, &ControlError{Status: http.StatusForbidden, Reason: reason})
		return false
	}
	if c.operator == nil || c.models == nil {
		writeControlError(w, ErrNoControl)
		return false
	}
	return true
}

func (c *Console) apiModels(w http.ResponseWriter, _ *http.Request) {
	list := []ModelProfileView{}
	canControl := c.operator != nil && c.models != nil
	if c.models != nil {
		if cur := c.models.ListModels(); cur != nil {
			list = cur
		}
	}
	writeJSON(w, map[string]any{
		"models":      list,
		"can_control": canControl,
	})
}

func (c *Console) apiModelsPut(w http.ResponseWriter, r *http.Request) {
	if !c.requireModelControl(w, r) {
		return
	}
	var in struct {
		Models []ModelProfileInput `json:"models"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, maxModelsBody)).Decode(&in); err != nil {
		writeControlError(w, &ControlError{Status: http.StatusBadRequest, Reason: "请求不是合法的 JSON"})
		return
	}
	savedPath, err := c.models.SaveModels(in.Models)
	if err != nil {
		writeControlError(w, &ControlError{Status: http.StatusBadRequest, Reason: err.Error()})
		return
	}
	writeJSON(w, map[string]any{
		"ok":         true,
		"saved_path": savedPath,
		"models":     c.models.ListModels(),
	})
}

func (c *Console) apiModelsPost(w http.ResponseWriter, r *http.Request) {
	if !c.requireModelControl(w, r) {
		return
	}
	var in ModelProfileInput
	if err := json.NewDecoder(io.LimitReader(r.Body, maxModelsBody)).Decode(&in); err != nil {
		writeControlError(w, &ControlError{Status: http.StatusBadRequest, Reason: "请求不是合法的 JSON"})
		return
	}
	id := strings.TrimSpace(in.ID)
	if id == "" {
		writeControlError(w, &ControlError{Status: http.StatusBadRequest, Reason: "模型 ID 不能为空"})
		return
	}
	savedPath, err := c.models.UpsertModel(id, in)
	if err != nil {
		writeControlError(w, &ControlError{Status: http.StatusBadRequest, Reason: err.Error()})
		return
	}
	writeJSON(w, map[string]any{
		"ok":         true,
		"saved_path": savedPath,
		"models":     c.models.ListModels(),
	})
}

func (c *Console) apiModelPut(w http.ResponseWriter, r *http.Request) {
	if !c.requireModelControl(w, r) {
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	var in ModelProfileInput
	if err := json.NewDecoder(io.LimitReader(r.Body, maxModelsBody)).Decode(&in); err != nil {
		writeControlError(w, &ControlError{Status: http.StatusBadRequest, Reason: "请求不是合法的 JSON"})
		return
	}
	savedPath, err := c.models.UpsertModel(id, in)
	if err != nil {
		writeControlError(w, &ControlError{Status: http.StatusBadRequest, Reason: err.Error()})
		return
	}
	writeJSON(w, map[string]any{
		"ok":         true,
		"saved_path": savedPath,
		"models":     c.models.ListModels(),
	})
}

func (c *Console) apiModelDelete(w http.ResponseWriter, r *http.Request) {
	if !c.requireModelControl(w, r) {
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	savedPath, err := c.models.DeleteModel(id)
	if err != nil {
		writeControlError(w, &ControlError{Status: http.StatusBadRequest, Reason: err.Error()})
		return
	}
	writeJSON(w, map[string]any{
		"ok":         true,
		"saved_path": savedPath,
		"models":     c.models.ListModels(),
	})
}

func (c *Console) apiModelTest(w http.ResponseWriter, r *http.Request) {
	if !c.requireModelControl(w, r) {
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	var override *ModelProfileInput
	raw, _ := io.ReadAll(io.LimitReader(r.Body, maxModelsBody))
	if len(strings.TrimSpace(string(raw))) > 2 {
		var tmp ModelProfileInput
		if err := json.Unmarshal(raw, &tmp); err == nil {
			override = &tmp
		}
	}
	ms, err := c.models.TestModel(r.Context(), id, override)
	if err != nil {
		writeJSON(w, map[string]any{
			"ok":         false,
			"id":         id,
			"latency_ms": ms,
			"error":      c.quiet(err.Error()),
		})
		return
	}
	writeJSON(w, map[string]any{
		"ok":         true,
		"id":         id,
		"latency_ms": ms,
	})
}
