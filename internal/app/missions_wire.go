package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/llsforset/blacklance/internal/board"
	"github.com/llsforset/blacklance/internal/console"
	"github.com/llsforset/blacklance/internal/manual"
	"github.com/llsforset/blacklance/internal/mission"
)

const (
	settingMissionConcurrency = "mission_concurrency_overrides"
	maxDeliverablePreviewSize = 4 << 20 // 4 MiB preview/download cap
)

type appMissionManager struct {
	app *App
}

func newAppMissionManager(a *App) *appMissionManager {
	return &appMissionManager{app: a}
}

func (a *App) initMissionRegistry(ctx context.Context) {
	if a.missions == nil {
		a.missions = mission.NewBuiltinRegistry()
	}
	if a.board == nil {
		return
	}
	raw, ok, err := a.board.GetSetting(ctx, settingMissionConcurrency)
	if err != nil || !ok || strings.TrimSpace(raw) == "" {
		return
	}
	var saved map[string]mission.ConcurrencyPolicy
	if err := json.Unmarshal([]byte(raw), &saved); err != nil {
		a.logf("[missions] ignore malformed concurrency overrides in SQLite: %v", err)
		return
	}
	loaded := 0
	for k, cfg := range saved {
		if _, err := a.missions.SetConcurrency(board.TaskKind(k), cfg); err != nil {
			a.logf("[missions] skip invalid saved concurrency for %s: %v", k, err)
			continue
		}
		loaded++
	}
	if loaded > 0 {
		a.logf("[missions] restored %d scenario concurrency override(s) from SQLite", loaded)
	}
}

func (a *App) saveMissionConcurrencyOverrides(ctx context.Context) error {
	if a.board == nil || a.missions == nil {
		return nil
	}
	overrides := a.missions.OverridesSnapshot()
	raw, err := json.Marshal(overrides)
	if err != nil {
		return err
	}
	return a.board.SetSetting(ctx, settingMissionConcurrency, string(raw))
}

func (m *appMissionManager) activeOperatorsByKind(ctx context.Context) map[string]int {
	counts := map[string]int{}
	if m.app.board == nil || m.app.spawner == nil {
		return counts
	}
	chals, err := m.app.board.ListChallenges(ctx)
	if err != nil {
		return counts
	}
	noFlags := m.app.rng == nil || m.app.rng.Capabilities().NoFlags
	for _, ch := range chals {
		n := m.app.spawner.RunningOperators(ch.ID)
		if n <= 0 {
			continue
		}
		k := string(ch.EffectiveTaskKind(noFlags))
		counts[k] += n
	}
	return counts
}

func (m *appMissionManager) packView(p mission.Pack, active int) console.MissionPackView {
	reg := m.app.missions
	if reg == nil {
		reg = mission.DefaultRegistry()
	}
	return console.MissionPackView{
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
		ActiveOperators:      active,
		Phases:               p.Phases,
		ChatPresets:          p.ChatPresets,
		DefaultGoalID:        p.DefaultGoalID,
		DefaultGoalText:      p.DefaultGoalText,
	}
}

func (m *appMissionManager) ListMissions(ctx context.Context) (console.MissionsResponse, error) {
	reg := m.app.missions
	if reg == nil {
		reg = mission.DefaultRegistry()
	}
	activeByKind := m.activeOperatorsByKind(ctx)
	packs := reg.List()
	views := make([]console.MissionPackView, 0, len(packs))
	for _, p := range packs {
		views = append(views, m.packView(p, activeByKind[string(p.Kind)]))
	}
	globalCap := 0
	maxConc := 0
	if m.app.cfg != nil {
		globalCap = m.app.cfg.MaxTotalOperators
		maxConc = m.app.cfg.MaxConcurrentChallenges
	}
	return console.MissionsResponse{
		Available:          true,
		CanEdit:            true,
		GlobalOperatorCap:  globalCap,
		MaxConcurrentTasks: maxConc,
		Packs:              views,
	}, nil
}

func (m *appMissionManager) UpdateConcurrency(ctx context.Context, kind string, cfg mission.ConcurrencyPolicy) (console.MissionPackView, error) {
	if m.app.missions == nil {
		return console.MissionPackView{}, errors.New("mission registry unavailable")
	}
	tk := board.TaskKind(strings.ToLower(strings.TrimSpace(kind)))
	if _, err := m.app.missions.SetConcurrency(tk, cfg); err != nil {
		return console.MissionPackView{}, err
	}
	if err := m.app.saveMissionConcurrencyOverrides(ctx); err != nil {
		return console.MissionPackView{}, fmt.Errorf("保存并发策略失败: %w", err)
	}
	p := m.app.missions.Resolve(tk)
	active := m.activeOperatorsByKind(ctx)[string(p.Kind)]
	m.app.logf("[missions] updated concurrency for %s: max_ops=%d max_writers=%d max_tasks=%d write_policy=%s slice_mode=%s",
		p.Kind, cfg.MaxOperatorsPerTask, cfg.MaxWritersPerTask, cfg.MaxConcurrentTasks, cfg.WritePolicy, cfg.SliceMode)
	return m.packView(p, active), nil
}

func (m *appMissionManager) TaskDeliverables(ctx context.Context, taskID string) (console.TaskDeliverablesResponse, error) {
	if m.app.board == nil {
		return console.TaskDeliverablesResponse{}, errors.New("board unavailable")
	}
	verdict, err := m.app.board.EvaluateDeliverableAcceptance(ctx, taskID)
	if err != nil {
		return console.TaskDeliverablesResponse{}, err
	}
	hist, err := m.app.board.ListDeliverables(ctx, taskID)
	if err != nil {
		return console.TaskDeliverablesResponse{}, err
	}
	allChecks, _ := m.app.board.ListAcceptanceChecks(ctx, taskID, 0)
	st, _ := m.app.board.GetTaskPhase(ctx, taskID)
	toks, cost, _ := m.app.board.ChallengeTokenTotals(ctx, taskID)
	return console.TaskDeliverablesResponse{
		TaskID:      taskID,
		Phase:       st.Phase,
		Round:       st.Round,
		Verdict:     verdict,
		History:     hist,
		AllChecks:   allChecks,
		TokensTotal: toks,
		CostUSD:     cost,
	}, nil
}

func (m *appMissionManager) ReadDeliverableFile(ctx context.Context, taskID string, version int, logicalName string) ([]byte, string, string, error) {
	if m.app.board == nil {
		return nil, "", "", errors.New("board unavailable")
	}
	all, err := m.app.board.ListDeliverables(ctx, taskID)
	if err != nil {
		return nil, "", "", err
	}
	want := strings.TrimSpace(strings.ReplaceAll(logicalName, "\\", "/"))
	var match *board.DeliverableRecord
	for i := range all {
		if all[i].Version == version && (all[i].LogicalName == want || all[i].RelPath == want) {
			match = &all[i]
			break
		}
	}
	if match == nil {
		return nil, "", "", fmt.Errorf("未找到任务 %s 版本 v%d 的交付文件 %q", taskID, version, logicalName)
	}

	workDir := ""
	if ch, cerr := m.app.board.GetChallenge(ctx, taskID); cerr == nil && ch != nil {
		workDir = strings.TrimSpace(ch.WorkspaceDir)
	}
	if workDir == "" {
		if row, rerr := m.app.board.GetManualTask(ctx, taskID); rerr == nil && row != nil {
			workDir = strings.TrimSpace(row.WorkspaceDir)
		}
	}
	if workDir == "" {
		return nil, "", "", fmt.Errorf("任务 %s 未绑定本地工作目录", taskID)
	}

	verRoot, err := filepath.Abs(filepath.Join(workDir, "deliverables", fmt.Sprintf("v%d", version)))
	if err != nil {
		return nil, "", "", err
	}
	absTarget, err := filepath.Abs(filepath.Join(workDir, filepath.FromSlash(match.RelPath)))
	if err != nil {
		return nil, "", "", err
	}
	rel, err := filepath.Rel(verRoot, absTarget)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return nil, "", "", errors.New("invalid deliverable path: escapes version directory")
	}
	st, err := os.Stat(absTarget)
	if err != nil {
		return nil, "", "", fmt.Errorf("交付文件不可读: %w", err)
	}
	if st.IsDir() {
		return nil, "", "", errors.New("invalid deliverable path: is directory")
	}
	if st.Size() > maxDeliverablePreviewSize {
		return nil, "", "", fmt.Errorf("文件大小 %.1f MB 超过预览上限 (4 MB)", float64(st.Size())/(1024*1024))
	}
	data, err := os.ReadFile(absTarget)
	if err != nil {
		return nil, "", "", err
	}
	return data, deliverableContentType(match.LogicalName), path.Base(match.LogicalName), nil
}

func deliverableContentType(name string) string {
	switch strings.ToLower(path.Ext(name)) {
	case ".csv":
		return "text/csv; charset=utf-8"
	case ".md", ".markdown":
		return "text/markdown; charset=utf-8"
	case ".json":
		return "application/json; charset=utf-8"
	case ".txt", ".log", ".yaml", ".yml", ".xml", ".sql":
		return "text/plain; charset=utf-8"
	case ".html", ".htm":
		// Serve HTML as plain text to avoid executing untrusted markup in console.
		return "text/plain; charset=utf-8"
	default:
		return "application/octet-stream"
	}
}

func (m *appMissionManager) findSessionByTask(ctx context.Context, taskID string) *board.UserChatSession {
	if m.app.board == nil {
		return nil
	}
	sessions, err := m.app.board.ListChatSessions(ctx)
	if err != nil {
		return nil
	}
	for i := range sessions {
		if sessions[i].TaskID == taskID {
			return &sessions[i]
		}
	}
	return nil
}

func (m *appMissionManager) ReviewDeliverable(ctx context.Context, taskID string, version int, req console.DeliverableReviewRequest) (console.DeliverableReviewResponse, error) {
	if m.app.board == nil {
		return console.DeliverableReviewResponse{}, errors.New("board unavailable")
	}
	action := strings.ToLower(strings.TrimSpace(req.Action))
	verdict, err := m.app.board.ReviewDeliverable(ctx, taskID, version, req.ExpectedSHA256, action, req.Feedback)
	if err != nil {
		return console.DeliverableReviewResponse{}, err
	}
	rtState, _ := m.app.board.GetTaskPhase(ctx, taskID)
	curRound := rtState.Round
	if curRound <= 0 {
		curRound = 1
	}

	sess := m.findSessionByTask(ctx, taskID)
	switch action {
	case "accept":
		if m.app.commander != nil {
			m.app.commander.CancelPlan(taskID)
		}
		if m.app.spawner != nil {
			m.app.spawner.WindDownChallenge(taskID)
		}
		_ = m.app.board.SetStatus(ctx, taskID, board.StatusSolved)
		_ = m.app.board.SetTaskPhase(ctx, taskID, "accepted", curRound)
		_ = m.app.board.UpdateManualTaskStatus(ctx, taskID, "completed")
		_, _, _ = m.app.board.PostMessage(ctx, board.ChatMessage{
			Channel:        taskID,
			AuthorOperator: "operator",
			AuthorRole:     "human",
			Kind:           board.MsgNote,
			Body:           fmt.Sprintf("[HUMAN ACCEPTED v%d] 交付版本 v%d 已人工确认通过。", version, version),
		})
		if sess != nil {
			sess.Status = "completed"
			_ = m.app.board.UpdateChatSession(ctx, *sess)
			note := fmt.Sprintf("已确认验收交付版本 v%d，任务已标记完成。", version)
			if fb := strings.TrimSpace(req.Feedback); fb != "" {
				note += " 备注：" + fb
			}
			_, _ = m.app.board.AddChatMessage(ctx, board.UserChatMessage{
				SessionID: sess.ID,
				Role:      "system",
				Body:      note,
			})
		}
		return console.DeliverableReviewResponse{
			OK:      true,
			TaskID:  taskID,
			Version: version,
			Action:  action,
			Phase:   "accepted",
			Round:   curRound,
			Status:  "completed",
			Verdict: verdict,
		}, nil

	case "reject":
		nextRound := curRound + 1
		if m.app.commander != nil {
			m.app.commander.CancelPlan(taskID)
		}
		_ = m.app.board.SetTaskPhase(ctx, taskID, "execute", nextRound)
		fb := strings.TrimSpace(req.Feedback)
		if fb == "" {
			fb = "人工复核退回，请修正问题后重新通过 deliverable_commit 提交新版本。"
		}
		_, _, _ = m.app.board.PostMessage(ctx, board.ChatMessage{
			Channel:        taskID,
			AuthorOperator: "operator",
			AuthorRole:     "human",
			Kind:           board.MsgNote,
			Body:           fmt.Sprintf("[HUMAN REVISION REQUESTED v%d -> Round %d] %s", version, nextRound, fb),
		})
		// Ensure target is active in manual range so Commander dispatches the revision wave immediately.
		if mr, ok := m.app.rng.(*manual.Range); ok {
			if !mr.HasTarget(taskID) {
				if row, rerr := m.app.board.GetManualTask(ctx, taskID); rerr == nil && row != nil {
					_ = mr.UpsertTarget(manualTargetFromRow(*row))
				}
			}
		}
		_ = m.app.board.UpdateManualTaskStatus(ctx, taskID, "active")
		_ = m.app.board.SetStatus(ctx, taskID, board.StatusSquad)
		if sess != nil {
			sess.Status = "running"
			_ = m.app.board.UpdateChatSession(ctx, *sess)
			_, _ = m.app.board.AddChatMessage(ctx, board.UserChatMessage{
				SessionID: sess.ID,
				Role:      "system",
				Body:      fmt.Sprintf("已退回版本 v%d 并启动第 %d 轮修订：%s", version, nextRound, fb),
			})
		}
		return console.DeliverableReviewResponse{
			OK:      true,
			TaskID:  taskID,
			Version: version,
			Action:  action,
			Phase:   "execute",
			Round:   nextRound,
			Status:  "running",
			Verdict: verdict,
		}, nil
	default:
		return console.DeliverableReviewResponse{}, fmt.Errorf("unsupported review action %q", req.Action)
	}
}

func (m *appMissionManager) TaskChecklist(ctx context.Context, taskID string) (console.TaskChecklistResponse, error) {
	if m.app.board == nil {
		return console.TaskChecklistResponse{}, errors.New("board unavailable")
	}
	items, err := m.app.board.ListChecklist(ctx, taskID)
	if err != nil {
		return console.TaskChecklistResponse{}, err
	}
	stats, _ := m.app.board.ChecklistSummary(ctx, taskID)
	st, _ := m.app.board.GetTaskPhase(ctx, taskID)
	return console.TaskChecklistResponse{
		TaskID: taskID,
		Phase:  st.Phase,
		Round:  st.Round,
		Stats:  stats,
		Items:  items,
	}, nil
}
