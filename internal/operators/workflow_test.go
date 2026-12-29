package operators

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/llsforset/blacklance/internal/board"
	"github.com/llsforset/blacklance/internal/commander"
)

func workflowRoles() []board.PlanRole {
	var roles []board.PlanRole
	for _, area := range []string{"A", "B", "C"} {
		roles = append(roles, board.PlanRole{Role: commander.RoleNeuroSym, Count: 1, Lane: "static-audit", ScopeKey: area, Goal: "Review policy " + area + "; do not mutate state.db"})
	}
	return append(roles, board.PlanRole{Role: commander.RoleStriker, Count: 1, Goal: "Write submission/report.csv"})
}

func workflowFixture(t *testing.T, sr *SquadRunner, c board.Challenge, roles []board.PlanRole) board.Challenge {
	t.Helper()
	sr.SetNoFlags(true)
	c.Track = board.TrackSource
	c.TargetEndpoints = nil
	if err := sr.board.UpsertChallenge(t.Context(), c); err != nil {
		t.Fatal(err)
	}
	if err := sr.board.SavePlan(t.Context(), board.Plan{ID: "documents", Challenge: c.ID, Source: "model", CreatedAt: 1}, roles); err != nil {
		t.Fatal(err)
	}
	return c
}

func runWorkflowWave(t *testing.T, sr *SquadRunner, c board.Challenge) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if err := sr.SpawnForStage(t.Context(), c, commander.StageDecision{Action: commander.ActionSquad, Tier: "fast"}); err != nil {
		t.Fatal(err)
	}
	if err := sr.WaitIdle(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestWorkflowPreservesAssignmentsAndRetriesBusyLane(t *testing.T) {
	roles := workflowRoles()
	roles[0].Count = 2
	w := newWorkflowPlan(roles)
	if len(w.lines) != 5 || w.lines[3].wave != 0 || w.lines[4].wave != 1 {
		t.Fatalf("lost work: %+v", w)
	}
	sr, b, c := planRunner(t)
	c = workflowFixture(t, sr, c, roles[:1])
	if !sr.lanes.AcquireLane(c.ID, roles[0].Lane, "A", "earlier") {
		t.Fatal("lease failed")
	}
	runWorkflowWave(t, sr, c)
	if !sr.HasPendingPlanLines(c.ID) || sr.launchedOf[c.ID].sent != 0 {
		t.Fatal("unstarted work was marked sent")
	}
	sr.lanes.ReleaseLane(c.ID, roles[0].Lane, "A", "earlier")
	runWorkflowWave(t, sr, c)
	if runs, err := b.OperatorRunsOf(t.Context(), c.ID); err != nil || len(runs) != 1 {
		t.Fatalf("want one worker on the same lane, got %+v %v", runs, err)
	}
	if !sr.HasPendingPlanLines(c.ID) {
		t.Fatal("second copy disappeared")
	}
}

func TestWorkflowEmptyReviewBlocksWriter(t *testing.T) {
	sr, b, c := planRunner(t)
	roles := workflowRoles()
	c = workflowFixture(t, sr, c, []board.PlanRole{roles[0], roles[3]})
	runWorkflowWave(t, sr, c)
	// Skip the generic backoff so the dependency check itself is exercised.
	sr.mu.Lock()
	delete(sr.emptyEnds, c.ID)
	sr.mu.Unlock()
	runWorkflowWave(t, sr, c)
	runs, err := b.OperatorRunsOf(t.Context(), c.ID)
	if err != nil || len(runs) != 1 || runs[0].Outcome != "missing_input" || sr.HasPendingPlanLines(c.ID) {
		t.Fatalf("expected a blocked plan available for replanning, got %+v %v", runs, err)
	}
}

func TestWorkflowReaderEvidenceReleasesWriter(t *testing.T) {
	var calls atomic.Int32
	artifact := regexp.MustCompile("artifact_id=(art_[a-zA-Z0-9_-]+)")
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []struct{ Content string }
			Tools    []struct{ Function struct{ Name string } }
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		n := calls.Add(1)
		if n <= 2 {
			for _, tool := range req.Tools {
				switch tool.Function.Name {
				case "write_file", "bash", "py_repl":
					t.Errorf("reviewer received %s", tool.Function.Name)
				}
			}
		}
		msg := map[string]any{"role": "assistant", "content": `{"facts":[]}`}
		reason := "stop"
		switch n {
		case 1:
			reason = "tool_calls"
			msg = map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{"type": "function", "id": "read", "function": map[string]any{"name": "read_file", "arguments": `{"path":"policy.txt"}`}}}}
		case 2:
			var id string
			for _, m := range req.Messages {
				if parts := artifact.FindStringSubmatch(m.Content); len(parts) > 0 {
					id = parts[1]
				}
			}
			if id == "" {
				t.Error("read_file returned no reference")
			}
			msg["content"] = fmt.Sprintf(`{"facts":[{"kind":"note","title":"Table header checked","summary":"amount","artifact_id":%q}]}`, id)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": msg, "finish_reason": reason}}, "usage": map[string]int{"prompt_tokens": 10, "completion_tokens": 5}})
	}))
	defer mock.Close()
	sr, b, c := roomRunner(t, mock.URL)
	roles := workflowRoles()
	c = workflowFixture(t, sr, c, []board.PlanRole{roles[0], roles[3]})
	if err := os.WriteFile(filepath.Join(sr.workDirFor(c.ID), "policy.txt"), []byte("Header must contain amount"), 0600); err != nil {
		t.Fatal(err)
	}
	runWorkflowWave(t, sr, c)
	if !sr.HasPendingPlanLines(c.ID) {
		t.Fatal("missing review evidence")
	}
	runWorkflowWave(t, sr, c)
	runs, err := b.OperatorRunsOf(t.Context(), c.ID)
	if err != nil || len(runs) != 2 || !strings.Contains(runs[1].Mission, "report.csv") {
		t.Fatalf("writer not dispatched: %+v %v", runs, err)
	}
}

func TestWorkflowDirectedMessagesSurviveStartup(t *testing.T) {
	sr, b, c := planRunner(t)
	sr.SetNoFlags(true)
	sr.features.BoardSync = true
	post := func(msg string) {
		t.Helper()
		if _, _, err := b.PostMessage(t.Context(), board.ChatMessage{Channel: c.ID, AuthorOperator: "author", Kind: board.MsgNote, Body: msg}); err != nil {
			t.Fatal(err)
		}
	}
	post("@editor correct the header")
	post("earlier routine news")
	sr.seedWorkflowInbox(t.Context(), c.ID, "editor", "", "")
	post("@editor update the total")
	inbox := testInbox(sr, "editor", c.ID, "", "")()
	if !strings.Contains(inbox, "correct the header") || !strings.Contains(inbox, "update the total") {
		t.Fatal(inbox)
	}
}

func TestWorkflowReadOnlyBeforeWriter(t *testing.T) {
	for _, goal := range []string{"Read-only review", "Read only spreadsheet review", "只读审阅金额列"} {
		w := newWorkflowPlan([]board.PlanRole{{Goal: "Write submission/report.csv", Count: 1}, {Goal: goal, Count: 1}})
		if len(w.lines) != 2 || !w.lines[0].readOnly || !w.lines[0].needsEvidence || w.lines[1].wave != 1 {
			t.Fatalf("unsatisfied dependency for %q: %+v", goal, w)
		}
	}
}

func TestWorkflowDocumentGuards(t *testing.T) {
	leases := newLaneCoordinator()
	if !leases.AcquireLane("doc", "", "reports/../daily.csv", "writer") {
		t.Fatal("first lease failed")
	}
	leases.ReleaseLane("doc", "editor", "daily.csv", "peer")
	if leases.AcquireLane("doc", "editor", "daily.csv", "peer") {
		t.Fatal("overlapping file claims across roles")
	}
	leases.ReleaseLane("doc", "", "reports/../daily.csv", "writer")
	if !leases.AcquireLane("doc", "editor", "daily.csv", "peer") {
		t.Fatal("owner did not free the file")
	}
	for _, key := range []func(string) (string, bool){SemanticProbeKey, ShortPeerProbeKey} {
		if _, ok := key("cd alpha && cat daily_report.txt"); ok {
			t.Fatal("shared cache ignores working directory")
		}
	}
	_, b, c := planRunner(t)
	report := `{"facts":[{"kind":"note","title":"Report checked","artifact_id":"art_missing"}]}`
	if _, _, _, n := applyOperatorOutput(t.Context(), b, nil, c, "editor", report, time.Now(), false, false, nil); n != 0 {
		t.Fatal("stored a claim with a nonexistent reference")
	}
}
