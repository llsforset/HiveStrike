package console

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/llsforset/blacklance/internal/board"
	"github.com/llsforset/blacklance/internal/mission"
)

// MissionPackView exposes one registered scenario pack along with its default
// and live effective concurrency policy for Web Console display and editing.
type MissionPackView struct {
	Kind                 string                    `json:"kind"`
	Name                 string                    `json:"name"`
	Summary              string                    `json:"summary"`
	PolicyName           string                    `json:"policy_name"`
	InputMode            string                    `json:"input_mode"`
	AcceptanceMode       string                    `json:"acceptance_mode"`
	LauncherHidden       bool                      `json:"launcher_hidden"`
	EnableChecklist      bool                      `json:"enable_checklist"`
	EnableDeliverables   bool                      `json:"enable_deliverables"`
	PreserveOriginals    bool                      `json:"preserve_originals"`
	DefaultConcurrency   mission.ConcurrencyPolicy `json:"default_concurrency"`
	EffectiveConcurrency mission.ConcurrencyPolicy `json:"effective_concurrency"`
	ActiveOperators      int                       `json:"active_operators"`
	Phases               []mission.PhaseSpec       `json:"phases"`
	ChatPresets          []mission.ChatPreset      `json:"chat_presets,omitempty"`
	DefaultGoalID        string                    `json:"default_goal_id,omitempty"`
	DefaultGoalText      string                    `json:"default_goal_text,omitempty"`
}

// MissionsResponse is returned by GET /api/missions.
type MissionsResponse struct {
	Available          bool              `json:"available"`
	CanEdit            bool              `json:"can_edit"`
	GlobalOperatorCap  int               `json:"global_operator_cap"`
	MaxConcurrentTasks int               `json:"max_concurrent_tasks"`
	Packs              []MissionPackView `json:"packs"`
}

// TaskDeliverablesResponse is returned by GET /api/tasks/{id}/deliverables.
type TaskDeliverablesResponse struct {
	TaskID      string                    `json:"task_id"`
	Phase       string                    `json:"phase"`
	Round       int                       `json:"round"`
	Verdict     board.DeliverableVerdict  `json:"verdict"`
	History     []board.DeliverableRecord `json:"history"`
	AllChecks   []board.AcceptanceCheck   `json:"all_checks"`
	TokensTotal int64                     `json:"tokens_total"`
	CostUSD     float64                   `json:"cost_usd"`
}

// DeliverableReviewRequest is sent to POST /api/tasks/{id}/deliverables/{ver}/review.
type DeliverableReviewRequest struct {
	Action         string `json:"action"` // accept | reject
	ExpectedSHA256 string `json:"expected_sha256,omitempty"`
	Feedback       string `json:"feedback,omitempty"`
}

// DeliverableReviewResponse is returned by POST /api/tasks/{id}/deliverables/{ver}/review.
type DeliverableReviewResponse struct {
	OK      bool                     `json:"ok"`
	TaskID  string                   `json:"task_id"`
	Version int                      `json:"version"`
	Action  string                   `json:"action"`
	Phase   string                   `json:"phase"`
	Round   int                      `json:"round"`
	Status  string                   `json:"status"`
	Verdict board.DeliverableVerdict `json:"verdict"`
}

// TaskChecklistResponse is returned by GET /api/tasks/{id}/checklist.
type TaskChecklistResponse struct {
	TaskID string                `json:"task_id"`
	Phase  string                `json:"phase"`
	Round  int                   `json:"round"`
	Stats  board.ChecklistStats  `json:"stats"`
	Items  []board.ChecklistItem `json:"items"`
}

// MissionManager backs the pluggable mission pack, concurrency config,
// deliverable review, and coverage checklist HTTP endpoints.
type MissionManager interface {
	ListMissions(ctx context.Context) (MissionsResponse, error)
	UpdateConcurrency(ctx context.Context, kind string, cfg mission.ConcurrencyPolicy) (MissionPackView, error)
	TaskDeliverables(ctx context.Context, taskID string) (TaskDeliverablesResponse, error)
	ReadDeliverableFile(ctx context.Context, taskID string, version int, logicalName string) (content []byte, contentType string, filename string, err error)
	ReviewDeliverable(ctx context.Context, taskID string, version int, req DeliverableReviewRequest) (DeliverableReviewResponse, error)
	TaskChecklist(ctx context.Context, taskID string) (TaskChecklistResponse, error)
}

func (c *Console) sanitizeDeliverables(resp TaskDeliverablesResponse) TaskDeliverablesResponse {
	resp.Verdict.Reason = c.quiet(resp.Verdict.Reason)
	for i := range resp.Verdict.Files {
		resp.Verdict.Files[i].ChangeSummary = c.quiet(resp.Verdict.Files[i].ChangeSummary)
	}
	for i := range resp.Verdict.Checks {
		resp.Verdict.Checks[i].Label = c.quiet(resp.Verdict.Checks[i].Label)
		resp.Verdict.Checks[i].Detail = c.quiet(resp.Verdict.Checks[i].Detail)
	}
	for i := range resp.History {
		resp.History[i].ChangeSummary = c.quiet(resp.History[i].ChangeSummary)
	}
	for i := range resp.AllChecks {
		resp.AllChecks[i].Label = c.quiet(resp.AllChecks[i].Label)
		resp.AllChecks[i].Detail = c.quiet(resp.AllChecks[i].Detail)
	}
	return resp
}

func (c *Console) sanitizeChecklist(resp TaskChecklistResponse) TaskChecklistResponse {
	for i := range resp.Items {
		resp.Items[i].Title = c.quiet(resp.Items[i].Title)
		resp.Items[i].Notes = c.quiet(resp.Items[i].Notes)
	}
	return resp
}

func (c *Console) apiMissionsList(w http.ResponseWriter, r *http.Request) {
	if c.missions == nil {
		reg := mission.DefaultRegistry()
		packs := reg.List()
		views := make([]MissionPackView, 0, len(packs))
		for _, p := range packs {
			views = append(views, MissionPackView{
				Kind:                 string(p.Kind),
				Name:                 p.Name,
				Summary:              p.Summary,
				PolicyName:           p.PolicyName,
				InputMode:            string(p.InputMode),
				AcceptanceMode:       string(p.AcceptanceMode),
				LauncherHidden:       p.LauncherHidden,
				EnableChecklist:      p.EnableChecklist,
				EnableDeliverables:   p.EnableDeliverables,
				PreserveOriginals:    p.PreserveOriginals,
				DefaultConcurrency:   p.DefaultConcurrency,
				EffectiveConcurrency: reg.EffectiveConcurrency(p.Kind),
				Phases:               p.Phases,
				ChatPresets:          p.ChatPresets,
				DefaultGoalID:        p.DefaultGoalID,
				DefaultGoalText:      p.DefaultGoalText,
			})
		}
		writeJSON(w, MissionsResponse{
			Available: true,
			CanEdit:   false,
			Packs:     views,
		})
		return
	}
	resp, err := c.missions.ListMissions(r.Context())
	if err != nil {
		writeControlError(w, &ControlError{Status: http.StatusInternalServerError, Reason: err.Error()})
		return
	}
	writeJSON(w, resp)
}

func (c *Console) apiMissionConcurrencyPut(w http.ResponseWriter, r *http.Request) {
	if reason, ok := fromTheConsole(r); !ok {
		writeControlError(w, &ControlError{Status: http.StatusForbidden, Reason: reason})
		return
	}
	if c.missions == nil {
		writeControlError(w, &ControlError{Status: http.StatusServiceUnavailable, Reason: "当前模式未启用场景包并发热配置"})
		return
	}
	kind := strings.TrimSpace(r.PathValue("kind"))
	if kind == "" {
		writeControlError(w, &ControlError{Status: http.StatusBadRequest, Reason: "场景类型不能为空"})
		return
	}
	var cfg mission.ConcurrencyPolicy
	if err := json.NewDecoder(io.LimitReader(r.Body, maxChatBody)).Decode(&cfg); err != nil {
		writeControlError(w, &ControlError{Status: http.StatusBadRequest, Reason: "请求不是合法的 JSON"})
		return
	}
	updated, err := c.missions.UpdateConcurrency(r.Context(), kind, cfg)
	if err != nil {
		writeControlError(w, &ControlError{Status: http.StatusBadRequest, Reason: err.Error()})
		return
	}
	writeJSON(w, updated)
}

func (c *Console) apiTaskDeliverablesGet(w http.ResponseWriter, r *http.Request) {
	taskID := strings.TrimSpace(r.PathValue("id"))
	if taskID == "" {
		writeControlError(w, &ControlError{Status: http.StatusBadRequest, Reason: "缺少任务 ID"})
		return
	}
	if c.missions != nil {
		resp, err := c.missions.TaskDeliverables(r.Context(), taskID)
		if err != nil {
			writeControlError(w, &ControlError{Status: http.StatusNotFound, Reason: err.Error()})
			return
		}
		writeJSON(w, c.sanitizeDeliverables(resp))
		return
	}
	if c.board == nil {
		writeControlError(w, &ControlError{Status: http.StatusServiceUnavailable, Reason: "黑板未就绪"})
		return
	}
	verdict, err := c.board.EvaluateDeliverableAcceptance(r.Context(), taskID)
	if err != nil {
		writeControlError(w, &ControlError{Status: http.StatusInternalServerError, Reason: err.Error()})
		return
	}
	hist, _ := c.board.ListDeliverables(r.Context(), taskID)
	allChecks, _ := c.board.ListAcceptanceChecks(r.Context(), taskID, 0)
	st, _ := c.board.GetTaskPhase(r.Context(), taskID)
	toks, cost, _ := c.board.ChallengeTokenTotals(r.Context(), taskID)
	writeJSON(w, c.sanitizeDeliverables(TaskDeliverablesResponse{
		TaskID:      taskID,
		Phase:       st.Phase,
		Round:       st.Round,
		Verdict:     verdict,
		History:     hist,
		AllChecks:   allChecks,
		TokensTotal: toks,
		CostUSD:     cost,
	}))
}

func (c *Console) apiTaskDeliverableFileGet(w http.ResponseWriter, r *http.Request) {
	if c.missions == nil {
		writeControlError(w, &ControlError{Status: http.StatusServiceUnavailable, Reason: "当前模式未启用交付文件预览"})
		return
	}
	taskID := strings.TrimSpace(r.PathValue("id"))
	verStr := strings.TrimSpace(r.PathValue("ver"))
	ver, err := strconv.Atoi(strings.TrimPrefix(strings.ToLower(verStr), "v"))
	if taskID == "" || err != nil || ver <= 0 {
		writeControlError(w, &ControlError{Status: http.StatusBadRequest, Reason: "无效的任务 ID 或版本号"})
		return
	}
	name := strings.TrimSpace(r.URL.Query().Get("name"))
	if name == "" {
		writeControlError(w, &ControlError{Status: http.StatusBadRequest, Reason: "缺少文件名参数 name"})
		return
	}
	content, contentType, filename, err := c.missions.ReadDeliverableFile(r.Context(), taskID, ver, name)
	if err != nil {
		status := http.StatusNotFound
		if strings.Contains(strings.ToLower(err.Error()), "invalid") || strings.Contains(strings.ToLower(err.Error()), "escapes") {
			status = http.StatusBadRequest
		}
		writeControlError(w, &ControlError{Status: status, Reason: err.Error()})
		return
	}
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	if strings.HasPrefix(contentType, "text/") || strings.Contains(contentType, "json") || strings.Contains(contentType, "csv") {
		content = []byte(c.quiet(string(content)))
	}
	w.Header().Set("Content-Type", contentType)
	if r.URL.Query().Get("download") == "1" {
		base := filepath.Base(filename)
		if base == "" || base == "." || base == "/" {
			base = "deliverable"
		}
		w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", base))
	}
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(content)
}

func (c *Console) apiTaskDeliverableReviewPost(w http.ResponseWriter, r *http.Request) {
	if reason, ok := fromTheConsole(r); !ok {
		writeControlError(w, &ControlError{Status: http.StatusForbidden, Reason: reason})
		return
	}
	if c.missions == nil {
		writeControlError(w, &ControlError{Status: http.StatusServiceUnavailable, Reason: "当前模式未启用交付物验收操作"})
		return
	}
	taskID := strings.TrimSpace(r.PathValue("id"))
	verStr := strings.TrimSpace(r.PathValue("ver"))
	ver, err := strconv.Atoi(strings.TrimPrefix(strings.ToLower(verStr), "v"))
	if taskID == "" || err != nil || ver <= 0 {
		writeControlError(w, &ControlError{Status: http.StatusBadRequest, Reason: "无效的任务 ID 或版本号"})
		return
	}
	var req DeliverableReviewRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, maxChatBody)).Decode(&req); err != nil {
		writeControlError(w, &ControlError{Status: http.StatusBadRequest, Reason: "请求不是合法的 JSON"})
		return
	}
	resp, err := c.missions.ReviewDeliverable(r.Context(), taskID, ver, req)
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, board.ErrVersionConflict) {
			status = http.StatusConflict
		}
		writeControlError(w, &ControlError{Status: status, Reason: err.Error()})
		return
	}
	resp.Verdict.Reason = c.quiet(resp.Verdict.Reason)
	writeJSON(w, resp)
}

func (c *Console) apiTaskChecklistGet(w http.ResponseWriter, r *http.Request) {
	taskID := strings.TrimSpace(r.PathValue("id"))
	if taskID == "" {
		writeControlError(w, &ControlError{Status: http.StatusBadRequest, Reason: "缺少任务 ID"})
		return
	}
	if c.missions != nil {
		resp, err := c.missions.TaskChecklist(r.Context(), taskID)
		if err != nil {
			writeControlError(w, &ControlError{Status: http.StatusNotFound, Reason: err.Error()})
			return
		}
		writeJSON(w, c.sanitizeChecklist(resp))
		return
	}
	if c.board == nil {
		writeControlError(w, &ControlError{Status: http.StatusServiceUnavailable, Reason: "黑板未就绪"})
		return
	}
	items, err := c.board.ListChecklist(r.Context(), taskID)
	if err != nil {
		writeControlError(w, &ControlError{Status: http.StatusInternalServerError, Reason: err.Error()})
		return
	}
	stats, _ := c.board.ChecklistSummary(r.Context(), taskID)
	st, _ := c.board.GetTaskPhase(r.Context(), taskID)
	writeJSON(w, c.sanitizeChecklist(TaskChecklistResponse{
		TaskID: taskID,
		Phase:  st.Phase,
		Round:  st.Round,
		Stats:  stats,
		Items:  items,
	}))
}
