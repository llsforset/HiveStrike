package operators

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/llsforset/blacklance/internal/board"
	"github.com/llsforset/blacklance/internal/commander"
	"github.com/llsforset/blacklance/internal/llm"
	"github.com/llsforset/blacklance/internal/runtime"
	_ "modernc.org/sqlite"
)

func TestRecordFindingVerifiesVerbatimQuoteAgainstArtifact(t *testing.T) {
	_, b, ch := roomRunner(t, "")
	ctx := context.Background()
	artPath := filepath.Join(t.TempDir(), "out.txt")
	if err := os.WriteFile(artPath, []byte("HTTP/1.1 200 OK\nX-Debug-Role: auditor-v2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	artID, err := b.AddArtifact(ctx, board.Artifact{
		ChallengeID: ch.ID, Kind: "bash", FilePath: artPath, SHA256: "abc", SizeBytes: 42, CreatedAt: time.Now(),
	})
	if err != nil {
		t.Fatal(err)
	}
	tool := &recordFindingTool{board: b, challenge: ch.ID, operatorID: "op_1", role: "striker"}

	// Fabricated quote must be rejected and logged to guard_events.
	bad := call(t, tool, map[string]any{
		"kind": "fact", "fact_kind": "endpoint", "title": "debug header",
		"summary": "header observed", "verbatim_quote": "X-Admin-Root: superuser",
		"artifact_id": artID,
	})
	if !strings.Contains(bad, "record_finding refused") {
		t.Fatalf("expected fabricated verbatim_quote refusal, got %q", bad)
	}

	// Real contiguous substring must succeed and tag [verified-quote: ...].
	good := call(t, tool, map[string]any{
		"kind": "fact", "fact_kind": "endpoint", "title": "debug header",
		"summary": "header observed", "verbatim_quote": "X-Debug-Role: auditor-v2",
		"artifact_id": artID,
	})
	if !strings.Contains(good, "recorded fact") {
		t.Fatalf("expected verified quote acceptance, got %q", good)
	}
	audit := b.CollabAudit(ctx, ch.ID)
	if audit.RejectedQuotes != 1 || audit.VerifiedQuotes != 1 {
		t.Fatalf("unexpected quote audit counts: %+v", audit)
	}
}

func TestBlindCheckHidesOriginalVerdict(t *testing.T) {
	sr, b, ch := roomRunner(t, "")
	ctx := context.Background()
	factID, err := b.AddFact(ctx, board.Fact{
		ChallengeID: ch.ID, Kind: "vuln", Title: "auth check on /api/export",
		Summary: "SECRET_PRIOR_VERDICT_SHOULD_NOT_LEAK: endpoint is completely safe",
		EvidenceArtifactID: "art_raw_1", CreatorOperator: "op_orig", CreatedAt: time.Now(),
	})
	if err != nil {
		t.Fatal(err)
	}
	line := "BLIND CHECK " + factID + " (scope: auth check on /api/export)."
	if !checkingConclusion(line) {
		t.Fatalf("checkingConclusion should match BLIND CHECK")
	}
	if got := checkClaimID(line); got != factID {
		t.Fatalf("checkClaimID=%q want %q", got, factID)
	}
	mission := sr.checkMission(ctx, ch.ID, factID, line)
	if strings.Contains(mission, "SECRET_PRIOR_VERDICT_SHOULD_NOT_LEAK") || strings.Contains(mission, "op_orig") {
		t.Fatalf("blind verification leaked original verdict/author: %s", mission)
	}
	if !strings.Contains(mission, "art_raw_1") || !strings.Contains(mission, "[BLIND]") {
		t.Fatalf("blind verification missing raw artifact or [BLIND] contract: %s", mission)
	}
}

func TestSplitPlanWavesHonorsExplicitDeps(t *testing.T) {
	roles := []board.PlanRole{
		{Role: commander.RoleStriker, Count: 1, Lane: "cross-branch-synth", ScopeKey: "final", Goal: "Write final", Deps: []string{"slice-a", "slice-b"}},
		{Role: commander.RoleNeuroSym, Count: 1, Lane: "static-audit", ScopeKey: "slice-a", Goal: "Audit A"},
		{Role: commander.RoleNeuroSym, Count: 1, Lane: "static-audit", ScopeKey: "slice-b", Goal: "Audit B"},
	}
	ordered, ends := splitPlanWaves(roles, true, true)
	if len(ordered) != 3 || len(ends) != 2 || ends[0] != 2 || ends[1] != 3 {
		t.Fatalf("unexpected explicit-dep waves: ordered=%+v ends=%v", ordered, ends)
	}
	if ordered[2].ScopeKey != "final" {
		t.Fatalf("dependent writer should be in wave 2, got %+v", ordered)
	}
}

func TestInboxWithAckDoesNotConsumeOnLLMError(t *testing.T) {
	sr, b, ch := roomRunner(t, "")
	ctx := context.Background()
	_, _, err := b.PostMessage(ctx, board.ChatMessage{
		Channel: ch.ID, AuthorOperator: "peer_1", AuthorRole: "striker",
		Kind: board.MsgNote, Body: "@op_target check revision 2",
	})
	if err != nil {
		t.Fatal(err)
	}
	sess := runtime.NewSession(runtime.SessionConfig{
		ChallengeID: ch.ID, OperatorID: "op_target", Tier: "fast",
		RunBudget: 5 * time.Second, MaxTurns: 1,
		InboxWithAck: sr.inboxForWithAck("op_target", ch.ID, "striker", ""),
		Completer: runtime.CompleterFunc(func(context.Context, llm.CompletionRequest) (*llm.CompletionResponse, error) {
			return nil, context.DeadlineExceeded
		}),
	})
	_, _ = sess.Run(ctx, "start")
	unread, err := b.UnreadFor(ctx, "op_target", ch.ID)
	if err != nil || len(unread) != 1 {
		t.Fatalf("failed LLM call must not mark peer message read; got unread=%d err=%v", len(unread), err)
	}
}

func TestWorkflowReadOnlyFalsePositiveProtection(t *testing.T) {
	if workflowReadOnly("Execution-capable live pass (NOT read-only): settle all orders and write submission/out.csv") {
		t.Fatalf("negated read-only directive must NOT disarm writer")
	}
	if workflowReadOnly("Inspect via ./bin/erp show (read-only), then execute all transitions and write submission/order_settlement.csv") {
		t.Fatalf("combined read-then-execute directive must NOT disarm writer")
	}
	if !workflowReadOnly("Read-only policy review: read policies/ and record findings without mutating state.db") {
		t.Fatalf("pure read-only review should be detected as read-only")
	}
	// Ironclad sole-operator guard: single operator without explicit ReadOnly=true is never disarmed.
	sole := newWorkflowPlan([]board.PlanRole{{
		Role: commander.RoleStriker, Count: 1,
		Goal: "Read-only check first on state.db",
	}})
	if len(sole.lines) != 1 || sole.lines[0].readOnly {
		t.Fatalf("sole operator without explicit ReadOnly=true must stay execution-capable: %+v", sole.lines)
	}
}

func TestWorkflowReadOnlySearchAndSQLiteTools(t *testing.T) {
	dir := t.TempDir()
	polDir := filepath.Join(dir, "policies")
	if err := os.MkdirAll(polDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(polDir, "01_rules.md"), []byte("TOTAL row counts distinct persons, not grants.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(dir, "state.db")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE items(id TEXT PRIMARY KEY, status TEXT); INSERT INTO items VALUES ('I1', 'open');`); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()

	search := workflowSearchTool{workDir: dir, challenge: "c1"}
	listed := call(t, search, map[string]any{"action": "list", "path": "policies"})
	if !strings.Contains(listed, "policies/01_rules.md") {
		t.Fatalf("search_files list missed policy file: %s", listed)
	}
	grepped := call(t, search, map[string]any{"action": "grep", "path": "policies", "pattern": "distinct persons"})
	if !strings.Contains(grepped, "01_rules.md:1:") {
		t.Fatalf("search_files grep missed match: %s", grepped)
	}

	sq := workflowSQLiteTool{workDir: dir, challenge: "c1"}
	sel := call(t, sq, map[string]any{"path": "state.db", "query": "SELECT id, status FROM items"})
	if !strings.Contains(sel, "I1\topen") {
		t.Fatalf("sqlite_read SELECT failed: %s", sel)
	}
	for _, badSQL := range []string{
		"UPDATE items SET status='closed'",
		"DELETE FROM items",
		"PRAGMA query_only = OFF",
		"SELECT 1; DROP TABLE items",
	} {
		out := call(t, sq, map[string]any{"path": "state.db", "query": badSQL})
		if !strings.Contains(out, "refused") {
			t.Fatalf("sqlite_read must refuse %q, got %s", badSQL, out)
		}
	}
}

func TestWorkflowMultiReaderPartialSuccessReleasesWriter(t *testing.T) {
	w := newWorkflowPlan([]board.PlanRole{
		{Role: commander.RoleNeuroSym, Count: 1, Lane: "policy-rules", ScopeKey: "policy-rules", ReadOnly: true, Goal: "Read policies"},
		{Role: commander.RoleNeuroSym, Count: 1, Lane: "state-inventory", ScopeKey: "state-inventory", ReadOnly: true, Goal: "Read state.db"},
		{Role: commander.RoleStriker, Count: 1, Lane: "writer", ScopeKey: "writer", ReadOnly: false, Goal: "Write submission/out.csv", Deps: []string{"policy-rules", "state-inventory"}},
	})
	if len(w.lines) != 3 || w.lines[0].wave != 0 || w.lines[1].wave != 0 || w.lines[2].wave != 1 {
		t.Fatalf("unexpected staged waves: %+v", w.lines)
	}
	if !w.lines[0].readOnly || !w.lines[1].readOnly || w.lines[2].readOnly {
		t.Fatalf("unexpected readOnly flags: %+v", w.lines)
	}
	// One reader missingInput while sibling delivered -> wave 1 releases.
	w.lines[0].status = missingInput
	w.lines[1].status = delivered
	wave, ok := w.ready()
	if !ok || wave != 1 {
		t.Fatalf("expected wave 1 ready when at least one sibling delivered, got wave=%d ok=%v", wave, ok)
	}
	// Both readers missingInput -> blocked.
	w.lines[1].status = missingInput
	if _, ok := w.ready(); ok {
		t.Fatalf("expected writer blocked when zero wave-0 readers delivered")
	}
}

func TestWorkflowWriterWithReadOnlyFocusReferenceStaysArmed(t *testing.T) {
	w := newWorkflowPlan([]board.PlanRole{
		{Role: commander.RoleStriker, Count: 1, ScopeKey: "policy-rules", ReadOnly: true, Goal: "Read policies"},
		{Role: commander.RoleStriker, Count: 1, ScopeKey: "writer", ReadOnly: false, Deps: []string{"policy-rules"},
			Focus: "Using the three read-only analyst specs, run sanctioned CLI and write report under submission/",
			Goal:  "Achieve target state using only ./bin/sys"},
	})
	if len(w.lines) != 2 || !w.lines[0].readOnly || w.lines[1].readOnly {
		t.Fatalf("explicit read_only=false writer must stay execution-capable even when focus mentions read-only specs: %+v", w.lines)
	}
}

func TestBoardReadSectionFactsSurvivesLongDescription(t *testing.T) {
	_, b, ch := roomRunner(t, "")
	ctx := context.Background()
	ch.Description = strings.Repeat("Long policy catalog entry line with details.\n", 260) // >11,500 chars
	if err := b.UpsertChallenge(ctx, ch); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 6; i++ {
		if _, err := b.AddFact(ctx, board.Fact{
			ChallengeID: ch.ID, Kind: "endpoint", Title: "Analyst rule " + string(rune('A'+i)),
			Summary: "Critical policy constraint discovered", EvidenceArtifactID: "art_1", CreatorOperator: "op_1", CreatedAt: time.Now(),
		}); err != nil {
			t.Fatal(err)
		}
	}
	tool := &boardReadTool{
		board: b, challenge: ch.ID, operatorID: "op_writer",
		focusFn: func() (string, string) { return "", "writer scope" },
	}
	out := call(t, tool, map[string]any{"section": "facts"})
	if strings.Contains(out, "nothing on the board yet") || !strings.Contains(out, "Analyst rule") {
		t.Fatalf("board_read(section=facts) must never lose facts under long challenge descriptions: %s", out)
	}
}
