package app

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/llsforset/blacklance/internal/board"
	"github.com/llsforset/blacklance/internal/console"
	"github.com/llsforset/blacklance/internal/llm"
	"github.com/llsforset/blacklance/internal/manual"
	"github.com/llsforset/blacklance/internal/mission"
)

type appChatTaskManager struct {
	app *App
}

func newAppChatTaskManager(a *App) *appChatTaskManager {
	m := &appChatTaskManager{app: a}
	m.restorePersistedTasks(context.Background())
	return m
}

// restorePersistedTasks reloads previously launched interactive tasks from
// SQLite into the dynamic manual range on startup.
func (m *appChatTaskManager) restorePersistedTasks(ctx context.Context) {
	mr, ok := m.app.rng.(*manual.Range)
	if !ok || m.app.board == nil {
		return
	}
	rows, err := m.app.board.ListManualTasks(ctx)
	if err != nil {
		return
	}
	restored := 0
	for _, r := range rows {
		if r.Status != "active" {
			continue
		}
		t := manualTargetFromRow(r)
		if err := mr.UpsertTarget(t); err != nil {
			continue
		}
		restored++
	}
	if restored > 0 {
		m.app.logf("[chat] restored %d interactive task(s) from SQLite", restored)
	}
}

func manualTargetFromRow(r board.ManualTaskRow) manual.Target {
	goals := make([]manual.Goal, 0, len(r.Goals))
	for _, g := range r.Goals {
		goals = append(goals, manual.Goal{ID: g.ID, Text: g.Text})
	}
	return manual.Target{
		ID:           r.ID,
		Name:         r.Title,
		Kind:         r.Kind,
		WritePolicy:  r.WritePolicy,
		Addresses:    r.Addresses,
		WorkspaceDir: r.WorkspaceDir,
		Role:         r.Role,
		Rules:        r.Rules,
		Forbidden:    r.Forbidden,
		Credentials:  r.Credentials,
		Deliverables: r.Deliverables,
		Goals:        goals,
	}
}

// deriveSessionStatus returns one authoritative session status shared across
// ListSessions, GetSession, and UI controls so list/detail/range never drift.
func (m *appChatTaskManager) deriveSessionStatus(ctx context.Context, sess board.UserChatSession, ch *board.Challenge) string {
	status := sess.Status
	if sess.TaskID == "" {
		return status
	}
	if ch != nil {
		switch ch.Status {
		case board.StatusSolved:
			return "completed"
		case board.StatusParked:
			if m.app.board != nil {
				if st, err := m.app.board.GetTaskPhase(ctx, ch.ID); err == nil && st.Phase == "awaiting_review" {
					return "awaiting_review"
				}
			}
			return "stopped"
		}
	}
	if mr, ok := m.app.rng.(*manual.Range); ok && !mr.HasTarget(sess.TaskID) {
		if status == "running" {
			return "stopped"
		}
	}
	return status
}

func (m *appChatTaskManager) CanLaunch() (bool, string) {
	if _, ok := m.app.rng.(*manual.Range); !ok {
		return false, "当前引擎绑定的是平台/本地演练靶场（" + m.app.mode + "）。如需通过聊天启动渗透/审计/通用任务，请以 `-mode ui -target manual`（或不配置平台地址）启动。"
	}
	return true, ""
}

func (m *appChatTaskManager) ListSessions(ctx context.Context) ([]console.ChatSessionSummary, error) {
	rows, err := m.app.board.ListChatSessions(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]console.ChatSessionSummary, 0, len(rows))
	for _, r := range rows {
		kind := ""
		if r.DraftJSON != "" {
			var d console.ChatTaskDraft
			if json.Unmarshal([]byte(r.DraftJSON), &d) == nil {
				kind = d.Kind
			}
		}
		var ch *board.Challenge
		if r.TaskID != "" {
			ch, _ = m.app.board.GetChallenge(ctx, r.TaskID)
		}
		status := m.deriveSessionStatus(ctx, r, ch)
		out = append(out, console.ChatSessionSummary{
			ID:        r.ID,
			Title:     r.Title,
			TaskID:    r.TaskID,
			TaskKind:  kind,
			Status:    status,
			UpdatedAt: r.UpdatedAt,
		})
	}
	return out, nil
}

func (m *appChatTaskManager) CreateSession(ctx context.Context, title string) (console.ChatSessionDetail, error) {
	sess, err := m.app.board.CreateChatSession(ctx, title)
	if err != nil {
		return console.ChatSessionDetail{}, err
	}
	welcome := "你好！告诉我你想开展的任务，我会自动整理成可执行方案供你确认后派发多干员协同执行：\n" +
		"• 日常办公工作台：例如「把 /path/to/reports 目录的销售和退货表格汇总成 monthly.csv 和 summary.md，保留两位小数，不覆写原件」\n" +
		"• 会议纪要与文档整理：例如「整理 /path/to/notes 目录的会议记录，输出 minutes.md 含决议与行动项，业务口径由我最终确认」\n" +
		"• 授权安全评估：例如「对 https://10.0.0.15:8443 做授权安全评估，排查越权与输入校验，禁止 DoS」\n" +
		"• 源码安全审计：例如「审计 /path/to/repo 目录下的后端源码，排查鉴权绕过和 SQL 构造缺陷」"
	_, _ = m.app.board.AddChatMessage(ctx, board.UserChatMessage{
		SessionID: sess.ID,
		Role:      "assistant",
		Body:      welcome,
	})
	return m.GetSession(ctx, sess.ID)
}

func (m *appChatTaskManager) GetSession(ctx context.Context, id string) (console.ChatSessionDetail, error) {
	sess, err := m.app.board.GetChatSession(ctx, id)
	if err != nil {
		return console.ChatSessionDetail{}, err
	}
	msgs, err := m.app.board.ListChatMessages(ctx, id)
	if err != nil {
		return console.ChatSessionDetail{}, err
	}
	var draft *console.ChatTaskDraft
	if strings.TrimSpace(sess.DraftJSON) != "" {
		var d console.ChatTaskDraft
		if json.Unmarshal([]byte(sess.DraftJSON), &d) == nil {
			draft = &d
		}
	}
	msgViews := make([]console.ChatMessageView, 0, len(msgs))
	for _, msg := range msgs {
		msgViews = append(msgViews, console.ChatMessageView{
			ID:        msg.ID,
			Role:      msg.Role,
			Body:      msg.Body,
			CreatedAt: msg.CreatedAt,
		})
	}
	var ch *board.Challenge
	var prog *console.ChatTaskProgress
	if sess.TaskID != "" {
		ch, _ = m.app.board.GetChallenge(ctx, sess.TaskID)
		prog = m.taskProgress(ctx, sess.TaskID, draft)
	}
	status := m.deriveSessionStatus(ctx, *sess, ch)
	kind := ""
	if draft != nil {
		kind = draft.Kind
	}
	return console.ChatSessionDetail{
		Session: console.ChatSessionSummary{
			ID:        sess.ID,
			Title:     sess.Title,
			TaskID:    sess.TaskID,
			TaskKind:  kind,
			Status:    status,
			UpdatedAt: sess.UpdatedAt,
		},
		Draft:    draft,
		Messages: msgViews,
		Progress: prog,
	}, nil
}

func (m *appChatTaskManager) taskProgress(ctx context.Context, taskID string, draft *console.ChatTaskDraft) *console.ChatTaskProgress {
	ch, err := m.app.board.GetChallenge(ctx, taskID)
	if err != nil || ch == nil {
		return nil
	}
	facts, _ := m.app.board.AllFacts(ctx, taskID)
	deads, _ := m.app.board.AllDeadEnds(ctx, taskID)
	runs, _ := m.app.board.OperatorRunsOf(ctx, taskID)
	goalsReached, _ := m.app.board.GoalsReached(ctx, taskID)
	active := 0
	if m.app.spawner != nil {
		active = m.app.spawner.RunningOperators(taskID)
	}
	vulns := 0
	highlights := make([]console.ChatTaskFindingView, 0, 8)
	for i := len(facts) - 1; i >= 0; i-- {
		f := facts[i]
		if f.Kind == "vuln" || f.Kind == "cred" || f.Kind == "goal_met" {
			if f.Kind == "vuln" {
				vulns++
			}
		}
		if f.Kind == board.FactKindVerification || f.Kind == "origin" {
			continue
		}
		if len(highlights) < 8 {
			highlights = append(highlights, console.ChatTaskFindingView{
				ID:      f.ID,
				Kind:    f.Kind,
				Title:   f.Title,
				Summary: f.Summary,
				By:      f.CreatorOperator,
			})
		}
	}
	goalsTotal := 0
	if draft != nil {
		goalsTotal = len(draft.Goals)
	}
	reachedCount := 0
	for _, g := range goalsReached {
		if g.Checked || !m.app.cfg.Features.Verification {
			reachedCount++
		}
	}
	var presentDeliv, missingDeliv []string
	if mr, ok := m.app.rng.(*manual.Range); ok {
		if t, found := mr.Scope().Target(taskID); found && len(t.Deliverables) > 0 {
			presentDeliv, missingDeliv = manual.CheckDeliverables(t)
		}
	} else if draft != nil && len(draft.Deliverables) > 0 {
		presentDeliv, missingDeliv = manual.CheckDeliverables(manual.Target{
			WorkspaceDir: ch.WorkspaceDir,
			Deliverables: draft.Deliverables,
		})
	}
	taskKind := ch.EffectiveTaskKind(true)
	reg := m.app.missions
	if reg == nil {
		reg = mission.DefaultRegistry()
	}
	pack := reg.Resolve(taskKind)
	conc := reg.EffectiveConcurrency(taskKind)
	rtState, _ := m.app.board.GetTaskPhase(ctx, taskID)
	phase := rtState.Phase
	round := rtState.Round
	if round <= 0 && ch.ParkCount >= 0 {
		round = ch.ParkCount + 1
	}
	phaseLabel := phase
	for _, ps := range pack.Phases {
		if ps.ID == phase {
			phaseLabel = ps.Label
			break
		}
	}
	var chkStatsPtr *board.ChecklistStats
	if pack.EnableChecklist {
		if st, cerr := m.app.board.ChecklistSummary(ctx, taskID); cerr == nil {
			chkStatsPtr = &st
		}
	}
	delivStatus := ""
	latestVer := 0
	passedAuto, failedAuto, pendingHuman := 0, 0, 0
	if pack.EnableDeliverables {
		if dv, derr := m.app.board.EvaluateDeliverableAcceptance(ctx, taskID); derr == nil {
			delivStatus = dv.Status
			latestVer = dv.LatestVersion
			passedAuto = dv.PassedAuto
			failedAuto = dv.FailedAuto
			pendingHuman = dv.PendingHuman
		}
	}
	toksTotal, costUSD, _ := m.app.board.ChallengeTokenTotals(ctx, taskID)

	return &console.ChatTaskProgress{
		TaskID:              ch.ID,
		Title:               ch.Title,
		Kind:                string(taskKind),
		WritePolicy:         ch.WritePolicy,
		Status:              string(ch.Status),
		Endpoints:           ch.TargetEndpoints,
		WorkspaceDir:        ch.WorkspaceDir,
		DeliverablesPresent: presentDeliv,
		DeliverablesMissing: missingDeliv,
		ActiveOperators:     active,
		MaxOperatorsCap:     conc.MaxOperatorsPerTask,
		TotalOperators:      len(runs),
		Phase:               phase,
		PhaseLabel:          phaseLabel,
		Round:               round,
		AcceptanceMode:      string(pack.AcceptanceMode),
		DeliverableStatus:   delivStatus,
		LatestVersion:       latestVer,
		PassedAuto:          passedAuto,
		FailedAuto:          failedAuto,
		PendingHuman:        pendingHuman,
		ChecklistStats:      chkStatsPtr,
		TokensTotal:         toksTotal,
		CostUSD:             costUSD,
		FactsCount:          len(facts),
		VulnsCount:          vulns,
		GoalsReached:        reachedCount,
		GoalsTotal:          goalsTotal,
		DeadEndsCount:       len(deads),
		Highlights:          highlights,
	}
}

func (m *appChatTaskManager) SendMessage(ctx context.Context, id, text string) (console.ChatSessionDetail, error) {
	sess, err := m.app.board.GetChatSession(ctx, id)
	if err != nil {
		return console.ChatSessionDetail{}, err
	}
	text = strings.TrimSpace(text)
	if _, err := m.app.board.AddChatMessage(ctx, board.UserChatMessage{
		SessionID: id,
		Role:      "user",
		Body:      text,
	}); err != nil {
		return console.ChatSessionDetail{}, err
	}

	// If a task is already launched for this session, inject the user's message
	// directly as a live directive into the running squad & discussion room.
	if sess.TaskID != "" {
		_, _, _ = m.app.board.PostMessage(ctx, board.ChatMessage{
			Channel:        sess.TaskID,
			AuthorOperator: "operator",
			AuthorRole:     "human",
			Kind:           board.MsgNote,
			Body:           text,
		})
		steered := 0
		if m.app.spawner != nil {
			steered = m.app.spawner.SteerChallenge(sess.TaskID, "[OPERATOR LIVE DIRECTIVE] "+text)
		}
		reply := fmt.Sprintf("已将你的补充指令写入任务 `%s` 的讨论室", sess.TaskID)
		if steered > 0 {
			reply += fmt.Sprintf("，并已实时推送给当前在途的 %d 名干员。", steered)
		} else {
			reply += "，将在下一波干员启动时生效。"
		}
		_, _ = m.app.board.AddChatMessage(ctx, board.UserChatMessage{
			SessionID: id,
			Role:      "assistant",
			Body:      reply,
		})
		return m.GetSession(ctx, id)
	}

	// Otherwise, run LLM intent parsing (with clean heuristic fallback) to reply
	// and/or produce an editable structured task draft card.
	history, _ := m.app.board.ListChatMessages(ctx, id)
	var prevDraft *console.ChatTaskDraft
	if strings.TrimSpace(sess.DraftJSON) != "" {
		var d console.ChatTaskDraft
		if json.Unmarshal([]byte(sess.DraftJSON), &d) == nil {
			prevDraft = &d
		}
	}
	reply, nextDraft := m.parseChatIntent(ctx, history, prevDraft, text)
	if nextDraft != nil {
		normalizeDraft(nextDraft)
		raw, _ := json.Marshal(nextDraft)
		sess.DraftJSON = string(raw)
		if (sess.Title == "新建任务对话" || sess.Title == "") && nextDraft.Title != "" {
			sess.Title = nextDraft.Title
		}
		_ = m.app.board.UpdateChatSession(ctx, *sess)
	}
	_, _ = m.app.board.AddChatMessage(ctx, board.UserChatMessage{
		SessionID: id,
		Role:      "assistant",
		Body:      reply,
	})
	return m.GetSession(ctx, id)
}

const chatIntentSystemPrompt = `You are the BlackLance Mission Intake Copilot.
Talk concisely in Chinese ("说人话") with the security engineer to turn their natural-language request into an actionable non-CTF multi-agent task draft.
Respond with ONLY one JSON object (no markdown fences):
{
  "reply": "concise Chinese response explaining what you understood, or asking what is missing (e.g. target URL/IP or local directory path)",
  "draft": {
    "title": "short task title",
    "kind": "pentest|audit|workflow",
    "addresses": ["https://host:port or ip:port"],
    "workspace_dir": "/absolute/local/path or empty",
    "role": "brief target/codebase description",
    "goals": [{"id": "short-kebab-id", "text": "concrete objective"}],
    "rules": ["engagement rules"],
    "forbidden": ["forbidden techniques like denial of service"],
    "credentials": ["optional provided credentials"],
    "deliverables": ["optional expected output filenames"]
  }
}
Rules:
- If the user is only asking a general question or has NOT yet provided any target address OR local directory path, set "draft": null and ask concisely for the target URL/IP or local path.
- If a target URL/IP/domain OR a local directory path is present (either newly mentioned or already in the previous draft), fill "draft" completely by merging previous draft + new details so the user can edit or click Launch immediately.
- Choose kind="pentest" for live network/web/API targets, kind="audit" for local source code / binary security audits, and kind="workflow" for general data/log/file analysis workflows.
- Every goal.id must match ^[A-Za-z0-9][A-Za-z0-9._-]*$.`

func (m *appChatTaskManager) parseChatIntent(ctx context.Context, history []board.UserChatMessage, prevDraft *console.ChatTaskDraft, latest string) (string, *console.ChatTaskDraft) {
	if m.app.router != nil && !m.app.opts.Scripted {
		msgs := []llm.Message{{Role: "system", Content: chatIntentSystemPrompt}}
		if prevDraft != nil {
			if raw, err := json.Marshal(prevDraft); err == nil {
				msgs = append(msgs, llm.Message{Role: "system", Content: "Current task draft JSON: " + string(raw)})
			}
		}
		start := 0
		if len(history) > 40 {
			start = len(history) - 40
		}
		for _, h := range history[start:] {
			role := h.Role
			if role != "user" && role != "assistant" {
				continue
			}
			msgs = append(msgs, llm.Message{Role: role, Content: h.Body})
		}
		cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		resp, err := m.app.router.Complete(cctx, llm.CompletionRequest{
			ChallengeID:     "chat_launcher",
			OperatorID:      "chat_copilot",
			Tier:            "fast",
			Messages:        msgs,
			DisableThinking: true,
		})
		cancel()
		if err == nil && resp != nil && strings.TrimSpace(resp.Content) != "" {
			if parsedReply, parsedDraft, ok := decodeChatIntentJSON(resp.Content); ok {
				return parsedReply, parsedDraft
			}
		}
	}
	return heuristicChatIntent(prevDraft, latest)
}

func decodeChatIntentJSON(raw string) (string, *console.ChatTaskDraft, bool) {
	s := strings.TrimSpace(raw)
	i := strings.IndexByte(s, '{')
	j := strings.LastIndexByte(s, '}')
	if i < 0 || j <= i {
		return "", nil, false
	}
	var out struct {
		Reply string                 `json:"reply"`
		Draft *console.ChatTaskDraft `json:"draft"`
	}
	if err := json.Unmarshal([]byte(s[i:j+1]), &out); err != nil {
		return "", nil, false
	}
	if strings.TrimSpace(out.Reply) == "" {
		return "", nil, false
	}
	if out.Draft != nil && len(out.Draft.Addresses) == 0 && strings.TrimSpace(out.Draft.WorkspaceDir) == "" {
		out.Draft = nil
	}
	return strings.TrimSpace(out.Reply), out.Draft, true
}

var (
	reChatURL   = regexp.MustCompile(`https?://[^\s\x60'"<>，。；）\]]+`)
	reChatIP    = regexp.MustCompile(`\b(?:\d{1,3}\.){3}\d{1,3}(?::\d{1,5})?\b`)
	reChatPath  = regexp.MustCompile(`(?:^|[\s「『（(])(/(?:Users|home|tmp|var|opt|srv|app|workspace|data|mnt|root)[^\s，。；）)》'"` + "`" + `]*)`)
	reGoalSafe  = regexp.MustCompile(`[^A-Za-z0-9._-]+`)
)

func heuristicChatIntent(prev *console.ChatTaskDraft, text string) (string, *console.ChatTaskDraft) {
	var d console.ChatTaskDraft
	if prev != nil {
		d = *prev
	}
	for _, u := range reChatURL.FindAllString(text, 8) {
		d.Addresses = appendUnique(d.Addresses, strings.TrimRight(u, ".,;)"))
	}
	for _, ip := range reChatIP.FindAllString(text, 8) {
		covered := false
		for _, existing := range d.Addresses {
			if strings.Contains(existing, ip) {
				covered = true
				break
			}
		}
		if !covered {
			d.Addresses = appendUnique(d.Addresses, ip)
		}
	}
	if m := reChatPath.FindStringSubmatch(text); len(m) > 1 {
		d.WorkspaceDir = strings.TrimSpace(m[1])
	}
	low := strings.ToLower(text)
	if strings.Contains(text, "月报") || strings.Contains(text, "报表") || strings.Contains(text, "会议纪要") || strings.Contains(text, "纪要") || strings.Contains(text, "文档整理") || strings.Contains(text, "汇总") || strings.Contains(low, "excel") || strings.Contains(low, ".xlsx") || strings.Contains(low, ".csv") || strings.Contains(low, "workbench") {
		d.Kind = "workbench"
	} else if strings.Contains(text, "审计") || strings.Contains(low, "audit") || strings.Contains(text, "源码") || strings.Contains(low, "source") {
		d.Kind = "audit"
	} else if strings.Contains(text, "工作流") || strings.Contains(text, "日志") || strings.Contains(low, "workflow") {
		d.Kind = "workflow"
	} else if d.Kind == "" {
		if len(d.Addresses) > 0 {
			d.Kind = "pentest"
		} else if d.WorkspaceDir != "" {
			d.Kind = "workbench"
		}
	}
	if strings.Contains(low, "dos") || strings.Contains(text, "拒绝服务") {
		d.Forbidden = appendUnique(d.Forbidden, "denial of service")
	}
	if strings.Contains(text, "删库") || strings.Contains(text, "删除数据") || strings.Contains(low, "destructive") {
		d.Forbidden = appendUnique(d.Forbidden, "destructive data deletion")
	}
	if len(d.Addresses) == 0 && d.WorkspaceDir == "" {
		return "请提供至少一个授权目标地址（例如 `https://10.0.0.15:8443` 或 `192.168.1.20:8080`），或一个本地源码/工作目录路径（例如 `/path/to/repo`），我再帮你生成任务草案。", nil
	}
	if d.Title == "" {
		if len(d.Addresses) > 0 {
			d.Title = "目标评估 · " + d.Addresses[0]
		} else {
			d.Title = "本地分析 · " + filepath.Base(d.WorkspaceDir)
		}
	}
	if d.Role == "" {
		d.Role = text
	}
	if len(d.Goals) == 0 {
		switch d.Kind {
		case "workbench":
			d.Goals = []console.ChatGoalDraft{{ID: "deliverable", Text: "完成本地资料整理与版本化交付物校验验收"}}
		case "audit":
			d.Goals = []console.ChatGoalDraft{{ID: "code-audit", Text: "排查源码高危安全漏洞并给出精确文件行号与证据"}}
		case "workflow":
			d.Goals = []console.ChatGoalDraft{{ID: "deliverable", Text: "完成目录分析并输出经核验的交付物"}}
		default:
			d.Goals = []console.ChatGoalDraft{{ID: "vuln-assessment", Text: "排查目标攻击面与可利用漏洞并留存可复现证据"}}
		}
	}
	normalizeDraft(&d)
	return "我已根据你的描述整理出右侧/下方的任务草案。你可以直接微调目标地址、本地目录、任务类型、目标清单或禁止项，确认无误后点击「确认并启动小队」。", &d
}

var reKindSlug = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*$`)

func normalizeDraft(d *console.ChatTaskDraft) {
	d.Title = strings.TrimSpace(d.Title)
	d.Addresses = cleanStrings(d.Addresses)
	d.WorkspaceDir = strings.TrimSpace(d.WorkspaceDir)
	d.Role = strings.TrimSpace(d.Role)
	d.Rules = cleanStrings(d.Rules)
	d.Forbidden = cleanStrings(d.Forbidden)
	d.Credentials = cleanStrings(d.Credentials)
	d.Deliverables = cleanStrings(d.Deliverables)
	d.WritePolicy = strings.ToLower(strings.TrimSpace(d.WritePolicy))
	d.Kind = strings.ToLower(strings.TrimSpace(d.Kind))
	if d.Kind == "" || !reKindSlug.MatchString(d.Kind) {
		if len(d.Addresses) == 0 && d.WorkspaceDir != "" {
			if len(d.Deliverables) > 0 {
				d.Kind = "workflow"
			} else {
				d.Kind = "audit"
			}
		} else {
			d.Kind = "pentest"
		}
	}
	seenG := map[string]bool{}
	var goals []console.ChatGoalDraft
	for i, g := range d.Goals {
		text := strings.TrimSpace(g.Text)
		if text == "" {
			continue
		}
		gid := strings.Trim(reGoalSafe.ReplaceAllString(strings.TrimSpace(g.ID), "-"), ".-")
		if gid == "" {
			gid = fmt.Sprintf("goal-%d", i+1)
		}
		for seenG[gid] {
			gid += fmt.Sprintf("-%d", i+1)
		}
		seenG[gid] = true
		goals = append(goals, console.ChatGoalDraft{ID: gid, Text: text})
	}
	d.Goals = goals
}

func cleanStrings(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	out := make([]string, 0, len(in))
	seen := map[string]bool{}
	for _, s := range in {
		s = strings.TrimSpace(s)
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}

func (m *appChatTaskManager) LaunchTask(ctx context.Context, id string, draft console.ChatTaskDraft) (console.ChatSessionDetail, error) {
	if ok, why := m.CanLaunch(); !ok {
		return console.ChatSessionDetail{}, errors.New(why)
	}
	sess, err := m.app.board.GetChatSession(ctx, id)
	if err != nil {
		return console.ChatSessionDetail{}, err
	}
	normalizeDraft(&draft)
	if len(draft.Addresses) == 0 && draft.WorkspaceDir == "" {
		return console.ChatSessionDetail{}, errors.New("请至少填写一个目标地址或一个本地目录路径")
	}
	if draft.WorkspaceDir != "" {
		st, serr := os.Stat(draft.WorkspaceDir)
		if serr != nil || !st.IsDir() {
			return console.ChatSessionDetail{}, fmt.Errorf("本地目录不存在或不可访问：%s", draft.WorkspaceDir)
		}
	}
	if draft.Title == "" {
		if len(draft.Addresses) > 0 {
			draft.Title = draft.Addresses[0]
		} else {
			draft.Title = filepath.Base(draft.WorkspaceDir)
		}
	}

	taskID := sess.TaskID
	if taskID == "" {
		var rnd [3]byte
		_, _ = rand.Read(rnd[:])
		slug := strings.Trim(reGoalSafe.ReplaceAllString(strings.ToLower(draft.Kind), "-"), ".-")
		if slug == "" {
			slug = "task"
		}
		taskID = fmt.Sprintf("%s-%s", slug, hex.EncodeToString(rnd[:]))
	}
	goals := make([]manual.Goal, 0, len(draft.Goals))
	goalRows := make([]board.ManualGoalRow, 0, len(draft.Goals))
	for _, g := range draft.Goals {
		goals = append(goals, manual.Goal{ID: g.ID, Text: g.Text})
		goalRows = append(goalRows, board.ManualGoalRow{ID: g.ID, Text: g.Text})
	}

	mr := m.app.rng.(*manual.Range)
	target := manual.Target{
		ID:           taskID,
		Name:         draft.Title,
		Kind:         draft.Kind,
		WritePolicy:  draft.WritePolicy,
		Addresses:    draft.Addresses,
		WorkspaceDir: draft.WorkspaceDir,
		Role:         draft.Role,
		Rules:        draft.Rules,
		Forbidden:    draft.Forbidden,
		Credentials:  draft.Credentials,
		Deliverables: draft.Deliverables,
		Goals:        goals,
	}
	effectiveWP := target.EffectiveWritePolicy()
	target.WritePolicy = effectiveWP
	draft.WritePolicy = effectiveWP
	if err := mr.UpsertTarget(target); err != nil {
		return console.ChatSessionDetail{}, err
	}
	if _, err := m.app.board.SaveManualTask(ctx, board.ManualTaskRow{
		ID:           taskID,
		Title:        draft.Title,
		Kind:         draft.Kind,
		WritePolicy:  effectiveWP,
		Addresses:    draft.Addresses,
		WorkspaceDir: draft.WorkspaceDir,
		Role:         draft.Role,
		Goals:        goalRows,
		Rules:        draft.Rules,
		Forbidden:    draft.Forbidden,
		Credentials:  draft.Credentials,
		Deliverables: draft.Deliverables,
		Status:       "active",
		SessionID:    sess.ID,
	}); err != nil {
		return console.ChatSessionDetail{}, err
	}
	// Sync immediately onto the blackboard so Commander dispatches on the next tick.
	if err := m.app.SyncChallenges(ctx); err != nil {
		m.app.logf("[chat] sync after launch %s: %v", taskID, err)
	}
	// Ensure the newly launched task is eligible even if previously parked.
	_ = m.app.board.SetStatus(ctx, taskID, board.StatusPending)
	reg := m.app.missions
	if reg == nil {
		reg = mission.DefaultRegistry()
	}
	pack := reg.Resolve(board.TaskKind(draft.Kind))
	firstPhase := "explore"
	if len(pack.Phases) > 0 {
		firstPhase = pack.Phases[0].ID
	}
	_ = m.app.board.SetTaskPhase(ctx, taskID, firstPhase, 1)

	draftJSON, _ := json.Marshal(draft)
	sess.Title = draft.Title
	sess.TaskID = taskID
	sess.DraftJSON = string(draftJSON)
	sess.Status = "running"
	_ = m.app.board.UpdateChatSession(ctx, *sess)

	_, _ = m.app.board.AddChatMessage(ctx, board.UserChatMessage{
		SessionID: sess.ID,
		Role:      "system",
		Body:      fmt.Sprintf("任务已正式启动（ID: %s，模式: %s）。多干员小队将在几秒内完成侦察与分工，你可随时在下方继续发消息下达补充指令，或点击查看攻击图谱与报告。", taskID, draft.Kind),
	})
	m.app.logf("[chat] launched interactive task id=%s kind=%s title=%q", taskID, draft.Kind, draft.Title)
	return m.GetSession(ctx, sess.ID)
}

func (m *appChatTaskManager) StopTask(ctx context.Context, id string) (console.ChatSessionDetail, error) {
	sess, err := m.app.board.GetChatSession(ctx, id)
	if err != nil {
		return console.ChatSessionDetail{}, err
	}
	if sess.TaskID == "" {
		return console.ChatSessionDetail{}, errors.New("当前对话尚未启动任务")
	}
	if m.app.commander != nil {
		m.app.commander.CancelPlan(sess.TaskID)
	}
	if m.app.spawner != nil {
		m.app.spawner.WindDownChallenge(sess.TaskID)
	}
	_ = m.app.board.SetStatus(ctx, sess.TaskID, board.StatusParked)
	_ = m.app.board.UpdateManualTaskStatus(ctx, sess.TaskID, "stopped")
	sess.Status = "stopped"
	_ = m.app.board.UpdateChatSession(ctx, *sess)
	_, _ = m.app.board.AddChatMessage(ctx, board.UserChatMessage{
		SessionID: sess.ID,
		Role:      "system",
		Body:      fmt.Sprintf("已向任务 `%s` 发送收尾停止信号，当前在途干员正在保存结论后退出。", sess.TaskID),
	})
	return m.GetSession(ctx, sess.ID)
}

func (m *appChatTaskManager) ResumeTask(ctx context.Context, id string) (console.ChatSessionDetail, error) {
	if ok, why := m.CanLaunch(); !ok {
		return console.ChatSessionDetail{}, errors.New(why)
	}
	sess, err := m.app.board.GetChatSession(ctx, id)
	if err != nil {
		return console.ChatSessionDetail{}, err
	}
	if sess.TaskID == "" {
		return console.ChatSessionDetail{}, errors.New("当前对话尚未启动任务")
	}
	mr := m.app.rng.(*manual.Range)
	ch, _ := m.app.board.GetChallenge(ctx, sess.TaskID)
	// Idempotent guard: calling Resume twice on an already active, registered
	// task returns its current state without duplicating work or log noise.
	if mr.HasTarget(sess.TaskID) && ch != nil && ch.Status != board.StatusParked && ch.Status != board.StatusSolved && sess.Status == "running" {
		return m.GetSession(ctx, sess.ID)
	}
	var target manual.Target
	if row, rerr := m.app.board.GetManualTask(ctx, sess.TaskID); rerr == nil && row != nil {
		target = manualTargetFromRow(*row)
	} else if strings.TrimSpace(sess.DraftJSON) != "" {
		var d console.ChatTaskDraft
		if json.Unmarshal([]byte(sess.DraftJSON), &d) == nil {
			normalizeDraft(&d)
			goals := make([]manual.Goal, 0, len(d.Goals))
			for _, g := range d.Goals {
				goals = append(goals, manual.Goal{ID: g.ID, Text: g.Text})
			}
			target = manual.Target{
				ID:           sess.TaskID,
				Name:         d.Title,
				Kind:         d.Kind,
				WritePolicy:  d.WritePolicy,
				Addresses:    d.Addresses,
				WorkspaceDir: d.WorkspaceDir,
				Role:         d.Role,
				Rules:        d.Rules,
				Forbidden:    d.Forbidden,
				Credentials:  d.Credentials,
				Deliverables: d.Deliverables,
				Goals:        goals,
			}
		}
	}
	if target.ID == "" {
		return console.ChatSessionDetail{}, fmt.Errorf("未找到任务 %s 的持久化定义，无法恢复执行", sess.TaskID)
	}
	if target.WorkspaceDir != "" {
		st, serr := os.Stat(target.WorkspaceDir)
		if serr != nil || !st.IsDir() {
			return console.ChatSessionDetail{}, fmt.Errorf("无法恢复任务：本地目录不存在或不可访问（%s）", target.WorkspaceDir)
		}
	}
	if m.app.commander != nil {
		m.app.commander.CancelPlan(sess.TaskID)
	}
	if err := mr.UpsertTarget(target); err != nil {
		return console.ChatSessionDetail{}, fmt.Errorf("重新注册任务失败：%w", err)
	}
	if err := m.app.board.UpdateManualTaskStatus(ctx, sess.TaskID, "active"); err != nil {
		return console.ChatSessionDetail{}, err
	}
	if err := m.app.SyncChallenges(ctx); err != nil {
		m.app.logf("[chat] sync after resume %s: %v", sess.TaskID, err)
	}
	_ = m.app.board.SetStatus(ctx, sess.TaskID, board.StatusSquad)
	sess.Status = "running"
	_ = m.app.board.UpdateChatSession(ctx, *sess)
	_, _ = m.app.board.AddChatMessage(ctx, board.UserChatMessage{
		SessionID: sess.ID,
		Role:      "system",
		Body:      fmt.Sprintf("已恢复任务 `%s` 并重新挂载至运行列表，总指挥将在下一个调度周期继续派发干员。", sess.TaskID),
	})
	return m.GetSession(ctx, sess.ID)
}

func (m *appChatTaskManager) DeleteSession(ctx context.Context, id string) error {
	if sess, err := m.app.board.GetChatSession(ctx, id); err == nil && sess != nil && sess.TaskID != "" {
		if m.app.commander != nil {
			m.app.commander.CancelPlan(sess.TaskID)
		}
		if m.app.spawner != nil {
			m.app.spawner.CancelChallenge(sess.TaskID)
		}
		_ = m.app.board.UpdateManualTaskStatus(ctx, sess.TaskID, "stopped")
		if mr, ok := m.app.rng.(*manual.Range); ok {
			mr.RemoveTarget(sess.TaskID)
		}
	}
	return m.app.board.DeleteChatSession(ctx, id)
}

func (m *appChatTaskManager) TaskReportMarkdown(ctx context.Context, taskID string) (string, error) {
	return m.app.TargetReportMarkdown(ctx, taskID)
}

func appendUnique(list []string, val string) []string {
	val = strings.TrimSpace(val)
	if val == "" {
		return list
	}
	for _, x := range list {
		if x == val {
			return list
		}
	}
	return append(list, val)
}
