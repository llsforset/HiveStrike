package console

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"github.com/llsforset/blacklance/internal/egress"
)

// ServerView is the public representation of one SSH jump host (never includes raw secrets).
type ServerView struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Host      string `json:"host"`
	Port      int    `json:"port"`
	Username  string `json:"username"`
	AuthType  string `json:"auth_type"`
	HasSecret bool   `json:"has_secret"`
	Tunnel    string `json:"tunnel,omitempty"`
	UpdatedAt int64  `json:"updated_at"`
}

// ServerInput is the create/update/test payload for an SSH jump host.
type ServerInput struct {
	ID         string   `json:"id,omitempty"`
	Name       string   `json:"name"`
	Host       string   `json:"host"`
	Port       int      `json:"port"`
	Username   string   `json:"username"`
	AuthType   string   `json:"auth_type"`
	Secret     string   `json:"secret,omitempty"`
	Passphrase string   `json:"passphrase,omitempty"`
	ProbeCmds  []string `json:"probe_commands,omitempty"`
}

// EgressProfileView is one saved egress proxy & command-forwarding profile.
type EgressProfileView struct {
	ID                string        `json:"id"`
	Name              string        `json:"name"`
	Active            bool          `json:"active"`
	Config            egress.Config `json:"config"`
	EffectiveCommands []string      `json:"effective_commands"`
	UpdatedAt         int64         `json:"updated_at"`
}

// EgressProfileInput is the create/update payload for an egress profile.
type EgressProfileInput struct {
	Name   string        `json:"name"`
	Active bool          `json:"active"`
	Config egress.Config `json:"config"`
}

// CommandListInput is the create/update payload for a command forwarding list.
type CommandListInput struct {
	Name      string   `json:"name"`
	Commands  []string `json:"commands"`
	IsDefault bool     `json:"is_default"`
}

// ServerTestResult is returned by POST /api/servers/{id}/test.
type ServerTestResult struct {
	OK        bool     `json:"ok"`
	LatencyMs int64    `json:"latency_ms"`
	Missing   []string `json:"missing,omitempty"`
	Error     string   `json:"error,omitempty"`
}

// EgressManager backs the Console Egress & Command Forwarding UI.
type EgressManager interface {
	ListServers(ctx context.Context) ([]ServerView, error)
	SaveServer(ctx context.Context, id string, in ServerInput) (ServerView, error)
	DeleteServer(ctx context.Context, id string) error
	TestServer(ctx context.Context, id string, override *ServerInput) ServerTestResult

	GetActiveEgress(ctx context.Context) (EgressProfileView, error)
	UpdateActiveEgress(ctx context.Context, cfg egress.Config) (EgressProfileView, error)

	ListProfiles(ctx context.Context) ([]EgressProfileView, error)
	SaveProfile(ctx context.Context, id string, in EgressProfileInput) (EgressProfileView, error)
	ActivateProfile(ctx context.Context, id string) (EgressProfileView, error)
	DeleteProfile(ctx context.Context, id string) error

	ListCommandLists(ctx context.Context) ([]egress.CommandList, error)
	SaveCommandList(ctx context.Context, id string, in CommandListInput) (egress.CommandList, error)
	DeleteCommandList(ctx context.Context, id string) error
}

const maxEgressBody = 256 << 10

func (c *Console) requireEgressWrite(w http.ResponseWriter, r *http.Request) bool {
	if reason, ok := fromTheConsole(r); !ok {
		writeControlError(w, &ControlError{Status: http.StatusForbidden, Reason: reason})
		return false
	}
	if c.egress == nil {
		writeControlError(w, &ControlError{Status: http.StatusServiceUnavailable, Reason: "当前模式未启用出口与命令转发管理"})
		return false
	}
	return true
}

func (c *Console) apiServersList(w http.ResponseWriter, r *http.Request) {
	if c.egress == nil {
		writeJSON(w, map[string]any{"items": []ServerView{}, "available": false})
		return
	}
	items, err := c.egress.ListServers(r.Context())
	if err != nil {
		writeControlError(w, &ControlError{Status: http.StatusInternalServerError, Reason: err.Error()})
		return
	}
	writeJSON(w, map[string]any{"items": items, "available": true})
}

func (c *Console) apiServerCreate(w http.ResponseWriter, r *http.Request) {
	if !c.requireEgressWrite(w, r) {
		return
	}
	var in ServerInput
	if err := json.NewDecoder(io.LimitReader(r.Body, maxEgressBody)).Decode(&in); err != nil {
		writeControlError(w, &ControlError{Status: http.StatusBadRequest, Reason: "请求不是合法的 JSON"})
		return
	}
	item, err := c.egress.SaveServer(r.Context(), "", in)
	if err != nil {
		writeControlError(w, &ControlError{Status: http.StatusBadRequest, Reason: err.Error()})
		return
	}
	writeJSON(w, map[string]any{"ok": true, "item": item})
}

func (c *Console) apiServerUpdate(w http.ResponseWriter, r *http.Request) {
	if !c.requireEgressWrite(w, r) {
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	var in ServerInput
	if err := json.NewDecoder(io.LimitReader(r.Body, maxEgressBody)).Decode(&in); err != nil {
		writeControlError(w, &ControlError{Status: http.StatusBadRequest, Reason: "请求不是合法的 JSON"})
		return
	}
	item, err := c.egress.SaveServer(r.Context(), id, in)
	if err != nil {
		writeControlError(w, &ControlError{Status: http.StatusBadRequest, Reason: err.Error()})
		return
	}
	writeJSON(w, map[string]any{"ok": true, "item": item})
}

func (c *Console) apiServerDelete(w http.ResponseWriter, r *http.Request) {
	if !c.requireEgressWrite(w, r) {
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	if err := c.egress.DeleteServer(r.Context(), id); err != nil {
		writeControlError(w, &ControlError{Status: http.StatusBadRequest, Reason: err.Error()})
		return
	}
	writeJSON(w, map[string]any{"ok": true})
}

func (c *Console) apiServerTest(w http.ResponseWriter, r *http.Request) {
	if !c.requireEgressWrite(w, r) {
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	var override *ServerInput
	raw, _ := io.ReadAll(io.LimitReader(r.Body, maxEgressBody))
	if len(strings.TrimSpace(string(raw))) > 2 {
		var tmp ServerInput
		if err := json.Unmarshal(raw, &tmp); err == nil {
			override = &tmp
		}
	}
	res := c.egress.TestServer(r.Context(), id, override)
	res.Error = c.quiet(res.Error)
	writeJSON(w, res)
}

func (c *Console) apiEgressGet(w http.ResponseWriter, r *http.Request) {
	if c.egress == nil {
		writeJSON(w, map[string]any{
			"available": false,
			"active":    EgressProfileView{Config: egress.Config{}},
			"kinds":     egress.Kinds,
		})
		return
	}
	act, err := c.egress.GetActiveEgress(r.Context())
	if err != nil {
		writeControlError(w, &ControlError{Status: http.StatusInternalServerError, Reason: err.Error()})
		return
	}
	writeJSON(w, map[string]any{
		"available": true,
		"active":    act,
		"kinds":     egress.Kinds,
	})
}

func (c *Console) apiEgressPut(w http.ResponseWriter, r *http.Request) {
	if !c.requireEgressWrite(w, r) {
		return
	}
	var cfg egress.Config
	if err := json.NewDecoder(io.LimitReader(r.Body, maxEgressBody)).Decode(&cfg); err != nil {
		writeControlError(w, &ControlError{Status: http.StatusBadRequest, Reason: "请求不是合法的 JSON"})
		return
	}
	act, err := c.egress.UpdateActiveEgress(r.Context(), cfg)
	if err != nil {
		writeControlError(w, &ControlError{Status: http.StatusBadRequest, Reason: err.Error()})
		return
	}
	writeJSON(w, map[string]any{"ok": true, "active": act})
}

func (c *Console) apiEgressProfilesList(w http.ResponseWriter, r *http.Request) {
	if c.egress == nil {
		writeJSON(w, map[string]any{"items": []EgressProfileView{}, "available": false})
		return
	}
	items, err := c.egress.ListProfiles(r.Context())
	if err != nil {
		writeControlError(w, &ControlError{Status: http.StatusInternalServerError, Reason: err.Error()})
		return
	}
	writeJSON(w, map[string]any{"items": items, "available": true})
}

func (c *Console) apiEgressProfileCreate(w http.ResponseWriter, r *http.Request) {
	if !c.requireEgressWrite(w, r) {
		return
	}
	var in EgressProfileInput
	if err := json.NewDecoder(io.LimitReader(r.Body, maxEgressBody)).Decode(&in); err != nil {
		writeControlError(w, &ControlError{Status: http.StatusBadRequest, Reason: "请求不是合法的 JSON"})
		return
	}
	item, err := c.egress.SaveProfile(r.Context(), "", in)
	if err != nil {
		writeControlError(w, &ControlError{Status: http.StatusBadRequest, Reason: err.Error()})
		return
	}
	writeJSON(w, map[string]any{"ok": true, "item": item})
}

func (c *Console) apiEgressProfileUpdate(w http.ResponseWriter, r *http.Request) {
	if !c.requireEgressWrite(w, r) {
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	var in EgressProfileInput
	if err := json.NewDecoder(io.LimitReader(r.Body, maxEgressBody)).Decode(&in); err != nil {
		writeControlError(w, &ControlError{Status: http.StatusBadRequest, Reason: "请求不是合法的 JSON"})
		return
	}
	item, err := c.egress.SaveProfile(r.Context(), id, in)
	if err != nil {
		writeControlError(w, &ControlError{Status: http.StatusBadRequest, Reason: err.Error()})
		return
	}
	writeJSON(w, map[string]any{"ok": true, "item": item})
}

func (c *Console) apiEgressProfileActivate(w http.ResponseWriter, r *http.Request) {
	if !c.requireEgressWrite(w, r) {
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	item, err := c.egress.ActivateProfile(r.Context(), id)
	if err != nil {
		writeControlError(w, &ControlError{Status: http.StatusBadRequest, Reason: err.Error()})
		return
	}
	writeJSON(w, map[string]any{"ok": true, "item": item})
}

func (c *Console) apiEgressProfileDelete(w http.ResponseWriter, r *http.Request) {
	if !c.requireEgressWrite(w, r) {
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	if err := c.egress.DeleteProfile(r.Context(), id); err != nil {
		writeControlError(w, &ControlError{Status: http.StatusBadRequest, Reason: err.Error()})
		return
	}
	writeJSON(w, map[string]any{"ok": true})
}

func (c *Console) apiEgressCommandListsGet(w http.ResponseWriter, r *http.Request) {
	if c.egress == nil {
		writeJSON(w, map[string]any{"items": []egress.CommandList{}, "available": false})
		return
	}
	items, err := c.egress.ListCommandLists(r.Context())
	if err != nil {
		writeControlError(w, &ControlError{Status: http.StatusInternalServerError, Reason: err.Error()})
		return
	}
	writeJSON(w, map[string]any{"items": items, "available": true})
}

func (c *Console) apiEgressCommandListCreate(w http.ResponseWriter, r *http.Request) {
	if !c.requireEgressWrite(w, r) {
		return
	}
	var in CommandListInput
	if err := json.NewDecoder(io.LimitReader(r.Body, maxEgressBody)).Decode(&in); err != nil {
		writeControlError(w, &ControlError{Status: http.StatusBadRequest, Reason: "请求不是合法的 JSON"})
		return
	}
	item, err := c.egress.SaveCommandList(r.Context(), "", in)
	if err != nil {
		writeControlError(w, &ControlError{Status: http.StatusBadRequest, Reason: err.Error()})
		return
	}
	writeJSON(w, map[string]any{"ok": true, "item": item})
}

func (c *Console) apiEgressCommandListUpdate(w http.ResponseWriter, r *http.Request) {
	if !c.requireEgressWrite(w, r) {
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	var in CommandListInput
	if err := json.NewDecoder(io.LimitReader(r.Body, maxEgressBody)).Decode(&in); err != nil {
		writeControlError(w, &ControlError{Status: http.StatusBadRequest, Reason: "请求不是合法的 JSON"})
		return
	}
	item, err := c.egress.SaveCommandList(r.Context(), id, in)
	if err != nil {
		writeControlError(w, &ControlError{Status: http.StatusBadRequest, Reason: err.Error()})
		return
	}
	writeJSON(w, map[string]any{"ok": true, "item": item})
}

func (c *Console) apiEgressCommandListDelete(w http.ResponseWriter, r *http.Request) {
	if !c.requireEgressWrite(w, r) {
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	if err := c.egress.DeleteCommandList(r.Context(), id); err != nil {
		writeControlError(w, &ControlError{Status: http.StatusBadRequest, Reason: err.Error()})
		return
	}
	writeJSON(w, map[string]any{"ok": true})
}
