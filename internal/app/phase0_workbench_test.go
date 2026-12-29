package app

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/llsforset/blacklance/internal/board"
	"github.com/llsforset/blacklance/internal/config"
	"github.com/llsforset/blacklance/internal/console"
	"github.com/llsforset/blacklance/internal/manual"
)

func newPhase0WorkbenchApp(t *testing.T) *App {
	t.Helper()
	llmStub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"error":{"message":"stub"}}`, http.StatusBadRequest)
	}))
	t.Cleanup(llmStub.Close)
	t.Setenv("BLACKLANCE_TEST_KEY", "dummy-key")

	cfg := testConfig(t)
	cfg.Target = config.TargetManual
	cfg.Manual.Dynamic = true
	cfg.Manual.ScopeFile = ""
	cfg.Models = []config.ModelProfile{{
		ID:            "test-fast",
		Tier:          "fast",
		Model:         "test-fast",
		BaseURL:       llmStub.URL,
		APIKeyEnv:     "BLACKLANCE_TEST_KEY",
		ContextWindow: 32000,
		MaxTokens:     2048,
	}}
	a, err := Wire(Options{
		Config:      cfg,
		Console:     true,
		ConsoleAddr: "127.0.0.1:0",
		Logf:        func(format string, args ...any) {},
	})
	if err != nil {
		t.Fatalf("wire workbench app: %v", err)
	}
	t.Cleanup(func() { _ = a.Shutdown(context.Background()) })
	return a
}

func TestPhase0P0FixesDeliverablesIsolationAndResumeConsistency(t *testing.T) {
	ctx := context.Background()
	a := newPhase0WorkbenchApp(t)
	mgr := newAppChatTaskManager(a)

	dirA := t.TempDir()
	dirB := t.TempDir()

	// Create and launch two parallel local spreadsheet/report tasks with conflicting rules.
	sA, err := mgr.CreateSession(ctx, "报表A")
	if err != nil {
		t.Fatalf("create session A: %v", err)
	}
	sA, err = mgr.LaunchTask(ctx, sA.Session.ID, console.ChatTaskDraft{
		Title:        "月报 A",
		Kind:         "spreadsheet", // custom kind slug must be preserved
		WorkspaceDir: dirA,
		Role:         "合并两份销售 CSV 生成 monthly.csv",
		Deliverables: []string{"monthly.csv"},
		Rules:        []string{"金额统一保留两位小数"},
		Goals:        []console.ChatGoalDraft{{ID: "gen-a", Text: "产出 monthly.csv"}},
	})
	if err != nil {
		t.Fatalf("launch A: %v", err)
	}
	taskA := sA.Session.TaskID

	sB, err := mgr.CreateSession(ctx, "报表B")
	if err != nil {
		t.Fatalf("create session B: %v", err)
	}
	sB, err = mgr.LaunchTask(ctx, sB.Session.ID, console.ChatTaskDraft{
		Title:        "月报 B",
		Kind:         "workbench",
		WorkspaceDir: dirB,
		Role:         "汇总成本明细生成 cost.xlsx",
		Deliverables: []string{"cost.xlsx"},
		Rules:        []string{"金额统一取整数"},
		Goals:        []console.ChatGoalDraft{{ID: "gen-b", Text: "产出 cost.xlsx"}},
	})
	if err != nil {
		t.Fatalf("launch B: %v", err)
	}
	taskB := sB.Session.TaskID

	// P0-4 & Custom kind: verify preserved custom kind and explicit single-writer policy.
	chA, err := a.board.GetChallenge(ctx, taskA)
	if err != nil || chA == nil {
		t.Fatalf("get challenge A: %v", err)
	}
	if chA.TaskKind != board.TaskKind("spreadsheet") {
		t.Fatalf("expected custom task_kind=spreadsheet preserved, got %q", chA.TaskKind)
	}
	if chA.WritePolicy != board.WritePolicySingleWriter {
		t.Fatalf("expected explicit WritePolicySingleWriter on board, got %q", chA.WritePolicy)
	}

	// P0-1: Even if goal_met is recorded and verified, missing monthly.csv blocks Completed.
	artA, err := a.board.AddArtifact(ctx, board.Artifact{ChallengeID: taskA, Kind: "file", FilePath: "check.txt"})
	if err != nil {
		t.Fatalf("add artifact: %v", err)
	}
	goalFact, err := a.board.AddFact(ctx, board.Fact{
		ChallengeID: taskA, Kind: board.FactKindGoalMet, Title: board.GoalFactTitle("gen-a"),
		Summary: "claimed done", EvidenceArtifactID: artA, CreatorOperator: "op-1",
	})
	if err != nil {
		t.Fatalf("add goal_met: %v", err)
	}
	verFact, err := a.board.AddFact(ctx, board.Fact{
		ChallengeID: taskA, Kind: board.FactKindVerification, Title: "HOLDS: checked",
		Summary: "verified", EvidenceArtifactID: artA, CreatorOperator: "op-2",
	})
	if err != nil {
		t.Fatalf("add verification: %v", err)
	}
	_, _ = a.board.AddLink(ctx, board.Link{
		ChallengeID: taskA, Kind: board.LinkBasedOn,
		SrcKind: board.RecFact, SrcID: goalFact, DstKind: board.RecFact, DstID: verFact,
	})

	mr := a.rng.(*manual.Range)
	listed, err := mr.List(ctx)
	if err != nil {
		t.Fatalf("range list: %v", err)
	}
	for _, item := range listed {
		if item.ID == taskA && item.Completed {
			t.Fatal("P0-1 regression: Range.List returned Completed=true while monthly.csv is missing")
		}
	}
	detA, _ := mgr.GetSession(ctx, sA.Session.ID)
	if detA.Progress == nil || len(detA.Progress.DeliverablesMissing) != 1 || detA.Progress.DeliverablesMissing[0] != "monthly.csv" {
		t.Fatalf("expected monthly.csv reported missing in progress: %+v", detA.Progress)
	}

	// Write monthly.csv -> now Range.List allows completion.
	if err := os.WriteFile(filepath.Join(dirA, "monthly.csv"), []byte("month,amt\n2026-12,12.34\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	listed, _ = mr.List(ctx)
	foundCompleted := false
	for _, item := range listed {
		if item.ID == taskA {
			foundCompleted = item.Completed
		}
	}
	if !foundCompleted {
		t.Fatal("expected task A Completed=true after monthly.csv was created non-empty")
	}

	// P0-2: Rebuild manager & range from scratch -> task A and task B rules MUST stay strictly isolated!
	a.rng = manual.NewEmpty("Restarted Workbench", goalReader(a.board, a.cfg.Features.Verification))
	mgrRestarted := newAppChatTaskManager(a)
	mr2 := a.rng.(*manual.Range)
	listed2, _ := mr2.List(ctx)
	var descA, descB string
	for _, item := range listed2 {
		if item.ID == taskA {
			descA = item.Description
		}
		if item.ID == taskB {
			descB = item.Description
		}
	}
	if !strings.Contains(descA, "金额统一保留两位小数") || strings.Contains(descA, "金额统一取整数") {
		t.Fatalf("P0-2 regression after restart on task A:\n%s", descA)
	}
	if !strings.Contains(descB, "金额统一取整数") || strings.Contains(descB, "金额统一保留两位小数") {
		t.Fatalf("P0-2 regression after restart on task B:\n%s", descB)
	}

	// P0-3a: If board marks challenge parked while session row is stale "running",
	// BOTH ListSessions AND GetSession must agree on "stopped".
	_ = a.board.SetStatus(ctx, taskB, board.StatusParked)
	listS, err := mgrRestarted.ListSessions(ctx)
	if err != nil {
		t.Fatalf("list sessions: %v", err)
	}
	detB, err := mgrRestarted.GetSession(ctx, sB.Session.ID)
	if err != nil {
		t.Fatalf("get session B: %v", err)
	}
	var listStatusB string
	for _, s := range listS {
		if s.ID == sB.Session.ID {
			listStatusB = s.Status
		}
	}
	if listStatusB != "stopped" || detB.Session.Status != "stopped" {
		t.Fatalf("P0-3a status split: list=%q detail=%q (want both stopped)", listStatusB, detB.Session.Status)
	}

	// P0-3b: Stop task B -> rebuild manager with empty Range -> Resume twice ->
	// task B MUST be restored into Range.List, idempotent, and consistently "running".
	if _, err := mgrRestarted.StopTask(ctx, sB.Session.ID); err != nil {
		t.Fatalf("stop task B: %v", err)
	}
	a.rng = manual.NewEmpty("Fresh After Stop", goalReader(a.board, a.cfg.Features.Verification))
	mgrAfterStop := newAppChatTaskManager(a)
	mr3 := a.rng.(*manual.Range)
	if mr3.HasTarget(taskB) {
		t.Fatal("stopped task B should not be auto-registered as active on startup")
	}

	res1, err := mgrAfterStop.ResumeTask(ctx, sB.Session.ID)
	if err != nil {
		t.Fatalf("resume task B: %v", err)
	}
	if !mr3.HasTarget(taskB) {
		t.Fatal("P0-3b regression: ResumeTask returned running but target is missing from manual.Range")
	}
	if res1.Session.Status != "running" || res1.Progress == nil || res1.Progress.Status != string(board.StatusSquad) {
		t.Fatalf("expected running/squad after resume, got session=%+v prog=%+v", res1.Session, res1.Progress)
	}
	msgCountAfterFirstResume := len(res1.Messages)

	// Calling ResumeTask a second time must be idempotent (no duplicate system message).
	res2, err := mgrAfterStop.ResumeTask(ctx, sB.Session.ID)
	if err != nil {
		t.Fatalf("second resume task B: %v", err)
	}
	if len(res2.Messages) != msgCountAfterFirstResume {
		t.Fatalf("expected idempotent double-resume without duplicate message: before=%d after=%d", msgCountAfterFirstResume, len(res2.Messages))
	}
	// Verify task B's isolated rules survived Stop -> Restart -> Resume!
	listed3, _ := mr3.List(ctx)
	var resumedDescB string
	for _, item := range listed3 {
		if item.ID == taskB {
			resumedDescB = item.Description
		}
	}
	if !strings.Contains(resumedDescB, "金额统一取整数") || strings.Contains(resumedDescB, "金额统一保留两位小数") {
		t.Fatalf("resumed task B rules drifted:\n%s", resumedDescB)
	}

	// P0-3c: Resume must fail clearly (not fake "running") if WorkspaceDir is gone.
	_, _ = mgrAfterStop.StopTask(ctx, sB.Session.ID)
	_ = os.RemoveAll(dirB)
	if _, err := mgrAfterStop.ResumeTask(ctx, sB.Session.ID); err == nil {
		t.Fatal("expected ResumeTask to return an error when workspace_dir no longer exists")
	}
	detAfterFail, _ := mgrAfterStop.GetSession(ctx, sB.Session.ID)
	if detAfterFail.Session.Status != "stopped" {
		t.Fatalf("failed resume must keep status=stopped, got %q", detAfterFail.Session.Status)
	}
}
