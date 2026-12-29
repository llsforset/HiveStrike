package operators

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/llsforset/blacklance/internal/board"
)

func TestDeliverableCommitCheckAndChecklistTools(t *testing.T) {
	ctx := context.Background()
	b, err := board.Open(filepath.Join(t.TempDir(), "ops.db"))
	if err != nil {
		t.Fatalf("board.Open: %v", err)
	}
	defer b.Close()

	ws := t.TempDir()
	origFile := filepath.Join(ws, "raw_sales.csv")
	origData := []byte("id,amount\n1,100.00\n2,220.00\n")
	if err := os.WriteFile(origFile, origData, 0o644); err != nil {
		t.Fatalf("write original: %v", err)
	}
	origHash := sha256.Sum256(origData)

	if err := b.UpsertChallenge(ctx, board.Challenge{
		ID: "wb-tool-1", Title: "Monthly Report", Status: board.StatusSquad,
		TaskKind: board.TaskWorkbench, WorkspaceDir: ws,
	}); err != nil {
		t.Fatalf("UpsertChallenge: %v", err)
	}

	commitTool := &deliverableCommitTool{board: b, challenge: "wb-tool-1", operatorID: "writer_1", workDir: ws}

	// Path traversal must be rejected.
	out, err := commitTool.Execute(ctx, `{"logical_name":"../escape.csv","content":"a,b\n1,2\n"}`)
	if err != nil || !strings.Contains(out, "invalid logical_name") {
		t.Fatalf("expected path traversal rejected, got out=%q err=%v", out, err)
	}

	// Commit monthly.csv into v1.
	out, err = commitTool.Execute(ctx, `{"logical_name":"monthly.csv","content":"month,total\n2026-03,320.00\n","change_summary":"v1 monthly csv"}`)
	if err != nil {
		t.Fatalf("commit monthly.csv: %v", err)
	}
	var res1 map[string]any
	if err := json.Unmarshal([]byte(out), &res1); err != nil || res1["ok"] != true {
		t.Fatalf("expected ok=true, got %q", out)
	}
	if res1["verdict_status"] != board.DelivAwaitingReview {
		t.Fatalf("expected awaiting_review after passing CSV auto checks, got %v", res1["verdict_status"])
	}

	// Bundle summary.md into the same v1.
	out, err = commitTool.Execute(ctx, `{"logical_name":"summary.md","content":"# Monthly Summary\n\nTotal: 320.00\n","bundle_with_latest":true,"change_summary":"v1 summary"}`)
	if err != nil {
		t.Fatalf("commit summary.md: %v", err)
	}
	recs, _ := b.ListDeliverables(ctx, "wb-tool-1")
	if len(recs) != 2 || recs[0].Version != 1 || recs[1].Version != 1 {
		t.Fatalf("expected 2 files bundled in v1, got %+v", recs)
	}
	// Verify files exist inside deliverables/v1/ and original file is untouched.
	if _, err := os.Stat(filepath.Join(ws, "deliverables", "v1", "monthly.csv")); err != nil {
		t.Fatalf("expected deliverables/v1/monthly.csv on disk: %v", err)
	}
	gotOrig, _ := os.ReadFile(origFile)
	gotHash := sha256.Sum256(gotOrig)
	if hex.EncodeToString(gotHash[:]) != hex.EncodeToString(origHash[:]) {
		t.Fatalf("original file mutated!")
	}

	// Independent verifier flags an issue via deliverable_check without touching disk.
	checkTool := &deliverableCheckTool{board: b, challenge: "wb-tool-1", operatorID: "verifier_1", role: "verifier"}
	out, err = checkTool.Execute(ctx, `{"version":1,"logical_name":"monthly.csv","checks":[{"check_key":"reconcile","label":"源表总额勾稽","kind":"auto","status":"fail","detail":"差额 120 元"}]}`)
	if err != nil {
		t.Fatalf("deliverable_check: %v", err)
	}
	var chkRes map[string]any
	if err := json.Unmarshal([]byte(out), &chkRes); err != nil || chkRes["verdict_status"] != board.DelivNeedsRevision {
		t.Fatalf("expected needs_revision after verifier failure, got %q", out)
	}

	// Checklist update tool enforces evidence_artifact_id on clean/finding.
	chkTool := &checklistUpdateTool{board: b, challenge: "wb-tool-1", operatorID: "analyst_1"}
	out, err = chkTool.Execute(ctx, `{"items":[{"item_key":"file:raw_sales.csv","category":"input","title":"Raw Sales","status":"clean"}]}`)
	if err != nil || !strings.Contains(out, "evidence_artifact_id") {
		t.Fatalf("expected missing evidence_artifact_id error, got %q err=%v", out, err)
	}
	artID, _ := b.AddArtifact(ctx, board.Artifact{ChallengeID: "wb-tool-1", Kind: "file_read", FilePath: origFile})
	out, err = chkTool.Execute(ctx, `{"items":[{"item_key":"file:raw_sales.csv","category":"input","title":"Raw Sales","status":"clean","evidence_artifact_id":"`+artID+`"}]}`)
	if err != nil || !strings.Contains(out, `"ok":true`) {
		t.Fatalf("expected checklist_update ok=true with valid artifact, got %q err=%v", out, err)
	}
}
