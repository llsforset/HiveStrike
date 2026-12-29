package console

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"github.com/llsforset/blacklance/internal/board"
)

// ChatGoalDraft is one editable target goal inside a chat task draft.
type ChatGoalDraft struct {
	ID   string `json:"id"`
	Text string `json:"text"`
}

// ChatTaskDraft is the structured non-CTF task proposal extracted from user chat.
type ChatTaskDraft struct {
	Title        string          `json:"title"`
	Kind         string          `json:"kind"` // workbench | workflow | pentest | audit | custom slug
	WritePolicy  string          `json:"write_policy,omitempty"`
	Addresses    []string        `json:"addresses,omitempty"`
	WorkspaceDir string          `json:"workspace_dir,omitempty"`
	Role         string          `json:"role,omitempty"`
	Goals        []ChatGoalDraft `json:"goals,omitempty"`
	Rules        []string        `json:"rules,omitempty"`
	Forbidden    []string        `json:"forbidden,omitempty"`
	Credentials  []string        `json:"credentials,omitempty"`
	Deliverables []string        `json:"deliverables,omitempty"`
}

// ChatSessionSummary is one entry in the left session rail.
type ChatSessionSummary struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	TaskID    string `json:"task_id,omitempty"`
	TaskKind  string `json:"task_kind,omitempty"`
	Status    string `json:"status"`
	UpdatedAt int64  `json:"updated_at"`
}

// ChatMessageView is one message rendered in the conversation thread.
type ChatMessageView struct {
	ID        int64  `json:"id"`
	Role      string `json:"role"`
	Body      string `json:"body"`
	CreatedAt int64  `json:"created_at"`
}

// ChatTaskFindingView is one highlight finding shown in the live task card.
type ChatTaskFindingView struct {
	ID      string `json:"id"`
	Kind    string `json:"kind"`
	Title   string `json:"title"`
	Summary string `json:"summary"`
	By      string `json:"by"`
}

// ChatTaskProgress summarizes live squad execution for a launched chat task.
type ChatTaskProgress struct {
	TaskID              string                `json:"task_id"`
	Title               string                `json:"title"`
	Kind                string                `json:"kind"`
	WritePolicy         string                `json:"write_policy,omitempty"`
	Status              string                `json:"status"`
	Endpoints           []string              `json:"endpoints,omitempty"`
	WorkspaceDir        string                `json:"workspace_dir,omitempty"`
	DeliverablesPresent []string              `json:"deliverables_present,omitempty"`
	DeliverablesMissing []string              `json:"deliverables_missing,omitempty"`
	ActiveOperators     int                   `json:"active_operators"`
	MaxOperatorsCap     int                   `json:"max_operators_cap,omitempty"`
	TotalOperators      int                   `json:"total_operators"`
	Phase               string                `json:"phase,omitempty"`
	PhaseLabel          string                `json:"phase_label,omitempty"`
	Round               int                   `json:"round,omitempty"`
	AcceptanceMode      string                `json:"acceptance_mode,omitempty"`
	DeliverableStatus   string                `json:"deliverable_status,omitempty"`
	LatestVersion       int                   `json:"latest_version,omitempty"`
	PassedAuto          int                   `json:"passed_auto,omitempty"`
	FailedAuto          int                   `json:"failed_auto,omitempty"`
	PendingHuman        int                   `json:"pending_human,omitempty"`
	ChecklistStats      *board.ChecklistStats `json:"checklist_stats,omitempty"`
	TokensTotal         int64                 `json:"tokens_total,omitempty"`
	CostUSD             float64               `json:"cost_usd,omitempty"`
	FactsCount          int                   `json:"facts_count"`
	VulnsCount          int                   `json:"vulns_count"`
	GoalsReached        int                   `json:"goals_reached"`
	GoalsTotal          int                   `json:"goals_total"`
	DeadEndsCount       int                   `json:"dead_ends_count"`
	Highlights          []ChatTaskFindingView `json:"highlights"`
}

// ChatSessionDetail is returned by GET /api/chat/sessions/{id}.
type ChatSessionDetail struct {
	Session  ChatSessionSummary `json:"session"`
	Draft    *ChatTaskDraft     `json:"draft,omitempty"`
	Messages []ChatMessageView  `json:"messages"`
	Progress *ChatTaskProgress  `json:"progress,omitempty"`
}

// ChatTaskManager backs the interactive non-CTF chat task launcher.
type ChatTaskManager interface {
	CanLaunch() (bool, string)
	ListSessions(ctx context.Context) ([]ChatSessionSummary, error)
	CreateSession(ctx context.Context, title string) (ChatSessionDetail, error)
	GetSession(ctx context.Context, id string) (ChatSessionDetail, error)
	SendMessage(ctx context.Context, id, text string) (ChatSessionDetail, error)
	LaunchTask(ctx context.Context, id string, draft ChatTaskDraft) (ChatSessionDetail, error)
	StopTask(ctx context.Context, id string) (ChatSessionDetail, error)
	ResumeTask(ctx context.Context, id string) (ChatSessionDetail, error)
	DeleteSession(ctx context.Context, id string) error
	TaskReportMarkdown(ctx context.Context, taskID string) (string, error)
}

const maxChatBody = 256 << 10

func (c *Console) requireChatWrite(w http.ResponseWriter, r *http.Request) bool {
	if reason, ok := fromTheConsole(r); !ok {
		writeControlError(w, &ControlError{Status: http.StatusForbidden, Reason: reason})
		return false
	}
	if c.chat == nil {
		writeControlError(w, &ControlError{Status: http.StatusServiceUnavailable, Reason: "当前模式未启用对话任务启动器"})
		return false
	}
	return true
}

func (c *Console) sanitizeChatDetail(d ChatSessionDetail) ChatSessionDetail {
	for i := range d.Messages {
		d.Messages[i].Body = c.quiet(d.Messages[i].Body)
	}
	if d.Progress != nil {
		for i := range d.Progress.Highlights {
			d.Progress.Highlights[i].Title = c.quiet(d.Progress.Highlights[i].Title)
			d.Progress.Highlights[i].Summary = c.quiet(d.Progress.Highlights[i].Summary)
		}
	}
	return d
}

func (c *Console) apiChatSessionsList(w http.ResponseWriter, r *http.Request) {
	if c.chat == nil {
		writeJSON(w, map[string]any{
			"available":  false,
			"can_launch": false,
			"reason":     "仅在可控制模式下支持对话式任务启动",
			"sessions":   []ChatSessionSummary{},
		})
		return
	}
	list, err := c.chat.ListSessions(r.Context())
	if err != nil {
		writeControlError(w, &ControlError{Status: http.StatusInternalServerError, Reason: err.Error()})
		return
	}
	canLaunch, reason := c.chat.CanLaunch()
	writeJSON(w, map[string]any{
		"available":  true,
		"can_launch": canLaunch,
		"reason":     reason,
		"sessions":   list,
	})
}

func (c *Console) apiChatSessionCreate(w http.ResponseWriter, r *http.Request) {
	if !c.requireChatWrite(w, r) {
		return
	}
	var in struct {
		Title string `json:"title"`
	}
	_ = json.NewDecoder(io.LimitReader(r.Body, maxChatBody)).Decode(&in)
	det, err := c.chat.CreateSession(r.Context(), in.Title)
	if err != nil {
		writeControlError(w, &ControlError{Status: http.StatusInternalServerError, Reason: err.Error()})
		return
	}
	writeJSON(w, c.sanitizeChatDetail(det))
}

func (c *Console) apiChatSessionGet(w http.ResponseWriter, r *http.Request) {
	if c.chat == nil {
		writeControlError(w, &ControlError{Status: http.StatusServiceUnavailable, Reason: "对话启动器未启用"})
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	det, err := c.chat.GetSession(r.Context(), id)
	if err != nil {
		writeControlError(w, &ControlError{Status: http.StatusNotFound, Reason: err.Error()})
		return
	}
	writeJSON(w, c.sanitizeChatDetail(det))
}

func (c *Console) apiChatSessionSend(w http.ResponseWriter, r *http.Request) {
	if !c.requireChatWrite(w, r) {
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	var in struct {
		Message string `json:"message"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, maxChatBody)).Decode(&in); err != nil {
		writeControlError(w, &ControlError{Status: http.StatusBadRequest, Reason: "请求不是合法的 JSON"})
		return
	}
	if strings.TrimSpace(in.Message) == "" {
		writeControlError(w, &ControlError{Status: http.StatusBadRequest, Reason: "消息不能为空"})
		return
	}
	det, err := c.chat.SendMessage(r.Context(), id, in.Message)
	if err != nil {
		writeControlError(w, &ControlError{Status: http.StatusBadRequest, Reason: err.Error()})
		return
	}
	writeJSON(w, c.sanitizeChatDetail(det))
}

func (c *Console) apiChatSessionLaunch(w http.ResponseWriter, r *http.Request) {
	if !c.requireChatWrite(w, r) {
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	var in struct {
		Draft ChatTaskDraft `json:"draft"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, maxChatBody)).Decode(&in); err != nil {
		writeControlError(w, &ControlError{Status: http.StatusBadRequest, Reason: "请求不是合法的 JSON"})
		return
	}
	det, err := c.chat.LaunchTask(r.Context(), id, in.Draft)
	if err != nil {
		writeControlError(w, &ControlError{Status: http.StatusBadRequest, Reason: err.Error()})
		return
	}
	writeJSON(w, c.sanitizeChatDetail(det))
}

func (c *Console) apiChatSessionStop(w http.ResponseWriter, r *http.Request) {
	if !c.requireChatWrite(w, r) {
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	det, err := c.chat.StopTask(r.Context(), id)
	if err != nil {
		writeControlError(w, &ControlError{Status: http.StatusBadRequest, Reason: err.Error()})
		return
	}
	writeJSON(w, c.sanitizeChatDetail(det))
}

func (c *Console) apiChatSessionResume(w http.ResponseWriter, r *http.Request) {
	if !c.requireChatWrite(w, r) {
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	det, err := c.chat.ResumeTask(r.Context(), id)
	if err != nil {
		writeControlError(w, &ControlError{Status: http.StatusBadRequest, Reason: err.Error()})
		return
	}
	writeJSON(w, c.sanitizeChatDetail(det))
}

func (c *Console) apiChatSessionDelete(w http.ResponseWriter, r *http.Request) {
	if !c.requireChatWrite(w, r) {
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	if err := c.chat.DeleteSession(r.Context(), id); err != nil {
		writeControlError(w, &ControlError{Status: http.StatusBadRequest, Reason: err.Error()})
		return
	}
	writeJSON(w, map[string]any{"ok": true})
}

func (c *Console) apiTaskReportMarkdown(w http.ResponseWriter, r *http.Request) {
	if c.chat == nil {
		writeControlError(w, &ControlError{Status: http.StatusServiceUnavailable, Reason: "报告服务未启用"})
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	md, err := c.chat.TaskReportMarkdown(r.Context(), id)
	if err != nil {
		writeControlError(w, &ControlError{Status: http.StatusNotFound, Reason: err.Error()})
		return
	}
	md = c.quiet(md)
	w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="report-`+safeFilename(id)+`.md"`)
	_, _ = w.Write([]byte(md))
}

func safeFilename(s string) string {
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		}
	}
	if b.Len() == 0 {
		return "task"
	}
	return b.String()
}
