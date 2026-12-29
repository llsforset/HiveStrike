package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/llsforset/blacklance/internal/board"
	"github.com/llsforset/blacklance/internal/console"
	"github.com/llsforset/blacklance/internal/mission"
)

func newPlatformTestApp(t *testing.T) (*App, *appChatTaskManager, http.Handler) {
	t.Helper()
	a := newPhase0WorkbenchApp(t)
	return a, newAppChatTaskManager(a), a.console.Handler()
}

func sha256File(t *testing.T, p string) string {
	t.Helper()
	data, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("read %s: %v", p, err)
	}
	h := sha256.Sum256(data)
	return hex.EncodeToString(h[:])
}

func doJSONReq(t *testing.T, h http.Handler, method, target string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatalf("encode body: %v", err)
		}
	}
	req := httptest.NewRequest(method, target, &buf)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "http://example.com")
	req.Host = "example.com"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// TestPlatformMonthlyReportRevisionAndAcceptanceE2E verifies the complete
// everyday office deliverable loop:
//   v1 (failed check) -> human reject -> Round 2 -> v2 (passed auto checks) ->
//   409 conflict on stale v1 -> file preview + traversal block -> human accept ->
//   original input files untouched + Markdown report includes deliverable checks.
func TestPlatformMonthlyReportRevisionAndAcceptanceE2E(t *testing.T) {
	ctx := context.Background()
	a, chatMgr, handler := newPlatformTestApp(t)

	ws := t.TempDir()
	origPath := filepath.Join(ws, "sales_2026_03.csv")
	if err := os.WriteFile(origPath, []byte("item,amount\nA,100.00\nB,220.00\n"), 0o644); err != nil {
		t.Fatalf("write original: %v", err)
	}
	origSHA := sha256File(t, origPath)

	sess, err := chatMgr.CreateSession(ctx, "月度经营报表")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	launched, err := chatMgr.LaunchTask(ctx, sess.Session.ID, console.ChatTaskDraft{
		Title:        "2026-03 月度经营报表",
		Kind:         "workbench",
		WorkspaceDir: ws,
		Rules:        []string{"金额统一保留两位小数", "不覆写原始销售表"},
		Deliverables: []string{"deliverables/v2/monthly.csv"},
		Goals:        []console.ChatGoalDraft{{ID: "monthly", Text: "生成月度经营报表并通过核验"}},
	})
	if err != nil {
		t.Fatalf("LaunchTask: %v", err)
	}
	taskID := launched.Session.TaskID

	// Simulate Writer producing v1 inside deliverables/v1/monthly.csv with a 120-yuan discrepancy.
	v1Dir := filepath.Join(ws, "deliverables", "v1")
	if err := os.MkdirAll(v1Dir, 0o755); err != nil {
		t.Fatalf("mkdir v1: %v", err)
	}
	v1CSV := []byte("month,total\n2026-03,200.00\n")
	if err := os.WriteFile(filepath.Join(v1Dir, "monthly.csv"), v1CSV, 0o644); err != nil {
		t.Fatalf("write v1: %v", err)
	}
	v1Sum := sha256.Sum256(v1CSV)
	v1SHA := hex.EncodeToString(v1Sum[:])
	if _, err := a.board.CommitDeliverable(ctx, board.DeliverableRecord{
		ChallengeID: taskID, Version: 1, LogicalName: "monthly.csv",
		RelPath: "deliverables/v1/monthly.csv", SHA256: v1SHA, SizeBytes: int64(len(v1CSV)),
		ChangeSummary: "初版月报", CreatedByOperator: "writer_1",
	}); err != nil {
		t.Fatalf("CommitDeliverable v1: %v", err)
	}
	_, _ = a.board.UpsertAcceptanceCheck(ctx, board.AcceptanceCheck{
		ChallengeID: taskID, DeliverableVersion: 1, DeliverableSHA256: v1SHA,
		CheckKey: "reconcile_total", Label: "汇总金额与源表勾稽", Kind: board.CheckKindAuto, Required: true,
		Status: board.CheckFail, Detail: "汇总金额与源表相差 120 元", Checker: "verifier_1",
	})

	// Human rejects v1 via HTTP API -> bumps round to 2 & resumes task.
	rejRec := doJSONReq(t, handler, http.MethodPost, "/api/tasks/"+taskID+"/deliverables/1/review", console.DeliverableReviewRequest{
		Action:         "reject",
		ExpectedSHA256: v1SHA,
		Feedback:       "请补齐 B 项 120 元差额后重出 v2",
	})
	if rejRec.Code != http.StatusOK {
		t.Fatalf("reject v1 expected 200, got %d: %s", rejRec.Code, rejRec.Body.String())
	}
	var rejResp console.DeliverableReviewResponse
	if err := json.Unmarshal(rejRec.Body.Bytes(), &rejResp); err != nil {
		t.Fatalf("decode reject resp: %v", err)
	}
	if rejResp.Round != 2 || rejResp.Phase != "execute" {
		t.Fatalf("expected round=2 phase=execute after reject, got %+v", rejResp)
	}

	// Simulate Writer committing reconciled v2.
	v2Dir := filepath.Join(ws, "deliverables", "v2")
	if err := os.MkdirAll(v2Dir, 0o755); err != nil {
		t.Fatalf("mkdir v2: %v", err)
	}
	v2CSV := []byte("month,total\n2026-03,320.00\n")
	if err := os.WriteFile(filepath.Join(v2Dir, "monthly.csv"), v2CSV, 0o644); err != nil {
		t.Fatalf("write v2: %v", err)
	}
	v2Sum := sha256.Sum256(v2CSV)
	v2SHA := hex.EncodeToString(v2Sum[:])
	if _, err := a.board.CommitDeliverable(ctx, board.DeliverableRecord{
		ChallengeID: taskID, Version: 2, LogicalName: "monthly.csv",
		RelPath: "deliverables/v2/monthly.csv", SHA256: v2SHA, SizeBytes: int64(len(v2CSV)),
		ChangeSummary: "修复 120 元差额，总额 320.00", CreatedByOperator: "writer_2",
	}); err != nil {
		t.Fatalf("CommitDeliverable v2: %v", err)
	}
	_, _ = a.board.UpsertAcceptanceCheck(ctx, board.AcceptanceCheck{
		ChallengeID: taskID, DeliverableVersion: 2, DeliverableSHA256: v2SHA,
		CheckKey: "reconcile_total", Label: "汇总金额与源表勾稽", Kind: board.CheckKindAuto, Required: true,
		Status: board.CheckPass, Detail: "总额 320.00 与源表完全一致", Checker: "verifier_2",
	})

	// Commander tick transitions task into awaiting_review (StatusParked).
	if err := a.commander.Tick(ctx, time.Now(), 5*time.Second); err != nil {
		t.Fatalf("commander.Tick: %v", err)
	}
	det, err := chatMgr.GetSession(ctx, sess.Session.ID)
	if err != nil {
		t.Fatalf("GetSession: %v", err)
	}
	if det.Session.Status != "awaiting_review" || det.Progress == nil || det.Progress.LatestVersion != 2 {
		t.Fatalf("expected awaiting_review + v2, got session=%+v prog=%+v", det.Session, det.Progress)
	}

	// File preview works for v2/monthly.csv and blocks path traversal.
	prevRec := doJSONReq(t, handler, http.MethodGet, "/api/tasks/"+taskID+"/deliverables/2/file?name=monthly.csv", nil)
	if prevRec.Code != http.StatusOK || !strings.Contains(prevRec.Body.String(), "320.00") {
		t.Fatalf("preview failed: code=%d body=%q", prevRec.Code, prevRec.Body.String())
	}
	travRec := doJSONReq(t, handler, http.MethodGet, "/api/tasks/"+taskID+"/deliverables/2/file?name=../../sales_2026_03.csv", nil)
	if travRec.Code == http.StatusOK {
		t.Fatalf("path traversal must never return 200")
	}

	// Stale v1 accept returns 409 Conflict.
	staleRec := doJSONReq(t, handler, http.MethodPost, "/api/tasks/"+taskID+"/deliverables/1/review", console.DeliverableReviewRequest{
		Action: "accept", ExpectedSHA256: v1SHA,
	})
	if staleRec.Code != http.StatusConflict {
		t.Fatalf("expected 409 Conflict for stale v1 review, got %d: %s", staleRec.Code, staleRec.Body.String())
	}

	// Valid v2 accept completes task.
	accRec := doJSONReq(t, handler, http.MethodPost, "/api/tasks/"+taskID+"/deliverables/2/review", console.DeliverableReviewRequest{
		Action: "accept", ExpectedSHA256: v2SHA, Feedback: "口径核对无误，确认交付",
	})
	if accRec.Code != http.StatusOK {
		t.Fatalf("accept v2 failed: code=%d body=%s", accRec.Code, accRec.Body.String())
	}
	detFinal, _ := chatMgr.GetSession(ctx, sess.Session.ID)
	if detFinal.Session.Status != "completed" {
		t.Fatalf("expected completed after accept, got %+v", detFinal.Session)
	}

	// Original source file must remain byte-for-byte untouched!
	if gotSHA := sha256File(t, origPath); gotSHA != origSHA {
		t.Fatalf("original input file was modified! before=%s after=%s", origSHA, gotSHA)
	}

	// Report Markdown includes versioned deliverables and acceptance checks.
	md, err := a.TargetReportMarkdown(ctx, taskID)
	if err != nil {
		t.Fatalf("TargetReportMarkdown: %v", err)
	}
	for _, want := range []string{"Versioned Deliverables (v2 — accepted)", "monthly.csv", "汇总金额与源表勾稽", "人工确认交付"} {
		if !strings.Contains(md, want) {
			t.Fatalf("report missing %q:\n%s", want, md)
		}
	}
}

// TestPlatformMeetingMinutesOpenEndedAndConcurrencyPersistence verifies:
//   1. Open-ended task (meeting minutes) with auto section check + pending_human check -> human accept.
//   2. Per-pack concurrency hot-update via PUT /api/missions/{kind}/concurrency persists to SQLite.
//   3. Engagement checklist API + Markdown report rendering.
func TestPlatformMeetingMinutesOpenEndedAndConcurrencyPersistence(t *testing.T) {
	ctx := context.Background()
	a, chatMgr, handler := newPlatformTestApp(t)

	// 1. Hot-update workbench concurrency via HTTP API and verify SQLite persistence.
	badRec := doJSONReq(t, handler, http.MethodPut, "/api/missions/workbench/concurrency", mission.ConcurrencyPolicy{
		MaxOperatorsPerTask: 6, MaxWritersPerTask: 2, MaxConcurrentTasks: 2,
		WritePolicy: board.WritePolicySingleWriter, SliceMode: mission.SliceEscalatingRounds, MaxTaskDurationMin: 180,
	})
	if badRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 when max_writers=2 with single_writer_copy_on_write, got %d", badRec.Code)
	}
	okRec := doJSONReq(t, handler, http.MethodPut, "/api/missions/workbench/concurrency", mission.ConcurrencyPolicy{
		MaxOperatorsPerTask: 5, MaxWritersPerTask: 1, MaxConcurrentTasks: 3,
		WritePolicy: board.WritePolicySingleWriter, SliceMode: mission.SliceEscalatingRounds, MaxTaskDurationMin: 180,
	})
	if okRec.Code != http.StatusOK {
		t.Fatalf("expected 200 updating workbench concurrency, got %d: %s", okRec.Code, okRec.Body.String())
	}
	// Reload into a brand-new App using the same SQLite board to prove persistence across restarts.
	a2 := &App{board: a.board, logf: func(string, ...any) {}}
	a2.initMissionRegistry(ctx)
	if got := a2.missions.EffectiveConcurrency(board.TaskWorkbench); got.MaxOperatorsPerTask != 5 || got.MaxConcurrentTasks != 3 {
		t.Fatalf("persisted concurrency not restored after restart: %+v", got)
	}

	// 2. Open-ended Meeting Minutes task (auto check passes + pending_human awaits human confirmation).
	ws := t.TempDir()
	sess, _ := chatMgr.CreateSession(ctx, "周会纪要整理")
	launched, err := chatMgr.LaunchTask(ctx, sess.Session.ID, console.ChatTaskDraft{
		Title:        "产品周会纪要",
		Kind:         "workbench",
		WorkspaceDir: ws,
		Goals:        []console.ChatGoalDraft{{ID: "minutes", Text: "整理会议纪要与行动项"}},
	})
	if err != nil {
		t.Fatalf("LaunchTask minutes: %v", err)
	}
	taskID := launched.Session.TaskID
	if _, err := a.board.CommitDeliverable(ctx, board.DeliverableRecord{
		ChallengeID: taskID, Version: 1, LogicalName: "minutes.md",
		RelPath: "deliverables/v1/minutes.md", SHA256: "minsha1", SizeBytes: 180,
	}); err != nil {
		t.Fatalf("CommitDeliverable minutes: %v", err)
	}
	_, _ = a.board.UpsertAcceptanceCheck(ctx, board.AcceptanceCheck{
		ChallengeID: taskID, DeliverableVersion: 1, DeliverableSHA256: "minsha1",
		CheckKey: "markdown_structure:minutes.md", Label: "文档章节结构完整", Kind: board.CheckKindAuto, Required: true, Status: board.CheckPass,
	})
	_, _ = a.board.UpsertAcceptanceCheck(ctx, board.AcceptanceCheck{
		ChallengeID: taskID, DeliverableVersion: 1, DeliverableSHA256: "minsha1",
		CheckKey: "owners_confirm", Label: "决议内容与责任人业务口径确认", Kind: board.CheckKindHuman, Required: true, Status: board.CheckPendingHuman,
	})
	v, _ := a.board.EvaluateDeliverableAcceptance(ctx, taskID)
	if v.Status != board.DelivAwaitingReview || v.PendingHuman != 1 {
		t.Fatalf("expected awaiting_review with 1 pending_human, got %+v", v)
	}
	accRec := doJSONReq(t, handler, http.MethodPost, "/api/tasks/"+taskID+"/deliverables/1/review", console.DeliverableReviewRequest{
		Action: "accept", ExpectedSHA256: "minsha1", Feedback: "责任人确认无误",
	})
	if accRec.Code != http.StatusOK {
		t.Fatalf("accept minutes failed: %d %s", accRec.Code, accRec.Body.String())
	}

	// 3. Engagement task checklist API + Markdown report.
	ptSess, _ := chatMgr.CreateSession(ctx, "Staging 评估")
	ptLaunch, err := chatMgr.LaunchTask(ctx, ptSess.Session.ID, console.ChatTaskDraft{
		Title:     "Staging 授权评估",
		Kind:      "pentest",
		Addresses: []string{"http://127.0.0.1:19999"},
		Goals:     []console.ChatGoalDraft{{ID: "cov", Text: "完成核心接口排查"}},
	})
	if err != nil {
		t.Fatalf("LaunchTask pentest: %v", err)
	}
	ptID := ptLaunch.Session.TaskID
	artID, _ := a.board.AddArtifact(ctx, board.Artifact{ChallengeID: ptID, Kind: "http_response", FilePath: "admin_403.txt"})
	if _, err := a.board.UpsertChecklistItem(ctx, board.ChecklistItem{
		ChallengeID: ptID, ItemKey: "GET /api/admin::authz", Category: "authz", Title: "Admin Authz",
		Status: board.ChecklistClean, EvidenceArtifactID: artID, Notes: "403 enforced",
	}); err != nil {
		t.Fatalf("UpsertChecklistItem: %v", err)
	}
	chkRec := doJSONReq(t, handler, http.MethodGet, "/api/tasks/"+ptID+"/checklist", nil)
	if chkRec.Code != http.StatusOK || !strings.Contains(chkRec.Body.String(), "Admin Authz") {
		t.Fatalf("GET checklist failed: %d %s", chkRec.Code, chkRec.Body.String())
	}
	ptMD, err := a.TargetReportMarkdown(ctx, ptID)
	if err != nil || !strings.Contains(ptMD, "Coverage Checklist") || !strings.Contains(ptMD, "Admin Authz") {
		t.Fatalf("pentest report missing checklist table: err=%v\n%s", err, ptMD)
	}
}
