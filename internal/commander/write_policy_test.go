package commander

import (
	"testing"

	"github.com/llsforset/blacklance/internal/board"
)

func TestExplicitWritePolicyProtectsPlainChineseExcelTask(t *testing.T) {
	// Plain Chinese office prompt with ZERO SQLite/action_log/submission keywords.
	req := PlanRequest{
		Challenge: board.Challenge{
			ID:           "report-excel-01",
			Title:        "月度经营报表汇总",
			Description:  "把两份销售 CSV 合并生成一张月报 monthly.xlsx，金额保留两位小数。",
			TaskKind:     board.TaskWorkbench,
			WritePolicy:  board.WritePolicySingleWriter,
			WorkspaceDir: "/tmp/monthly-report",
		},
		MaxOperators: 8,
	}
	if !IsCoupledTransactionalWorkspace(req) {
		t.Fatal("P0-4 regression: explicit WritePolicySingleWriter must enforce single-writer protection without SQLite keywords")
	}
	if got := EffectivePlanQuota(req, 0); got != 1 {
		t.Fatalf("expected EffectivePlanQuota=1 for explicit single-writer task, got %d", got)
	}

	// Explicit parallel policy overrides keyword guesses when explicitly opted in.
	parReq := req
	parReq.Challenge.WritePolicy = board.WritePolicyParallel
	parReq.Challenge.Description = "Read sqlite state.db and audit_log in read-only parallel audit"
	if IsCoupledTransactionalWorkspace(parReq) {
		t.Fatal("explicit WritePolicyParallel must not be forced into coupled single-writer mode")
	}
}
