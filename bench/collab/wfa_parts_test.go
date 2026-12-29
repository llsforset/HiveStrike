package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestWFAPartsAndDependencies(t *testing.T) {
	files := documentExcerpts{"a.csv": "item\nAA001", "b.csv": "total\n12000"}
	a := sheetPart{ID: "count", Goal: "Check total", Product: "Row count", Check: "Tie to source", Inputs: []string{"Inputs.a.csv", "a.csv"}, State: "delivered", Citation: "fake", Result: "invented", Author: "not a worker"}
	dup := sheetPart{ID: "alias", Goal: "check TOTAL!", Product: "same thing", Check: "Check", Inputs: []string{"a.csv"}}
	b := sheetPart{ID: "tie", Goal: "Tie records", Product: "Matched IDs", Check: "All records", Inputs: []string{"b.csv"}, Needs: []string{"alias", "count"}}
	c := sheetPart{ID: "other", Goal: "Check total", Product: "Row count", Check: "Check", Inputs: []string{"b.csv"}}
	parts, n, err := compileParts([]sheetPart{a, dup, b, c}, files)
	if err != nil || n != 1 || len(parts) != 3 || !slices.Equal(parts[1].Needs, []string{"count"}) || len(parts[0].Inputs) != 1 {
		t.Fatalf("wrong plan %v %d %v", parts, n, err)
	}
	if p := parts[0]; p.State != "" || p.Citation != "" || p.Author != "" || p.Result != "" {
		t.Fatal("planner was able to inject worker state")
	}
	d := &wfaDocument{Parts: parts}
	if d.readyPart() != 0 {
		t.Fatal("expected first source")
	}
	d.Parts[0].State = "running"
	if d.readyPart() != 2 || len(d.partSources(2, files)) != 1 {
		t.Fatal("independent work blocked")
	}
	d.Parts[2].State = "running"
	d.Parts[0].State = "delivered"
	if d.readyPart() != -1 {
		t.Fatal("accepted uncited predecessor")
	}
	d.Parts[0].Citation = "evidence"
	d.Parts[0].Result = "AA001"
	if d.readyPart() != 1 || d.predecessors(1)["count"] != "AA001" {
		t.Fatal("cited work not forwarded")
	}
	bad := a
	bad.Inputs = []string{"unlisted.csv"}
	cycle := a
	cycle.Needs = []string{"count"}
	for _, plan := range [][]sheetPart{{b, a}, {bad}, {cycle}, {a, a}, {{ID: "empty"}}} {
		if _, _, err := compileParts(plan, files); err == nil {
			t.Fatalf("invalid assignment accepted: %+v", plan)
		}
	}
	if !writerOwned(sheetPart{ID: "assemble_submission"}, "result.csv") || !writerOwned(sheetPart{Product: "Final report"}, "result.csv") || writerOwned(a, "result.csv") {
		t.Fatal("incorrect ownership")
	}
}

func TestWFAIndependentWorkspaceLimits(t *testing.T) {
	tasks := wideSheets(10)
	r, err := newWFA(testPolicy(6), tasks)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range r.Documents {
		r.admit(d)
	}
	if err = r.apply(wfaCommand{Seq: 1, ID: r.Documents[0].ID, Action: "limit", Workers: 2}); err != nil {
		t.Fatal(err)
	}
	r.assignReviews(func(*wfaDocument, int) bool { return true })
	total := len(tasks)
	for i, d := range r.Documents {
		want := 5
		if i == 0 {
			want = 1
		}
		if d.inFlight() != want {
			t.Errorf("workspace %d: got %d readers, want %d", i, d.inFlight(), want)
		}
		total += d.inFlight()
	}
	if total != 56 {
		t.Fatal("unexpected cross-workspace restriction", total)
	}
}

func TestWFACheckpointEvidence(t *testing.T) {
	for _, test := range []struct {
		first, second, part string
		stop                bool
	}{
		{"", "", "", false}, {"one", "two", "", false}, {"one", "one", "running", false}, {"one", "one", "", true},
	} {
		d := &wfaDocument{Parts: []sheetPart{{State: test.part}}}
		if d.confirmBlock(test.first) || d.confirmBlock(test.second) != test.stop || !d.CheckedFour || !d.CheckedSix {
			t.Fatal(test)
		}
	}
}

func TestWFAEvidenceAndCoverage(t *testing.T) {
	var a sheetAnswer
	err := json.Unmarshal([]byte(`{"report":{"ids":["REL-01","REL-02","REL-05"],"amount":12000},"used":[{"id":"one","value":"REL-01"},{"id":"one","value":"REL-01"},{"id":"two","value":"REL-0"},{"id":"three","value":"REL-05"},{"id":"four","value":"12000"},{"id":"five","value":"REL-02"}]}`), &a)
	if err != nil {
		t.Fatal(err)
	}
	parts := []sheetPart{
		{ID: "one", State: "delivered", Citation: "a", Result: "checked REL-01"},
		{ID: "two", State: "delivered", Citation: "b", Result: "checked REL-0"},
		{ID: "three", State: "delivered", Citation: "c", Result: "checked REL-051"},
		{ID: "four", State: "delivered", Citation: "d", Result: "12000 cents"},
		{ID: "five", State: "failed", Citation: "e", Result: "checked REL-02"},
	}
	if ids := evidenceUsed(parts, a); !slices.Equal(ids, []string{"one", "four"}) {
		t.Fatal(ids)
	}
	files := documentExcerpts{"deploy_ledger.db/releases.csv": "release_id\nA\nB\n"}
	for i, report := range []string{`{"compliant_releases":["A"],"violations":[{"release_id":"B"}]}`, `{"compliant_releases":["A"]}`, `{"compliant_releases":["A","B"],"violations":[{"release_id":"B"}]}`, `{"compliant_releases":["A","C"]}`} {
		if (checkSheetCoverage("wfa-ops-08", files, []byte(report)) == nil) != (i == 0) {
			t.Fatal(report)
		}
	}
}

func TestWFAReserveForPublication(t *testing.T) {
	b := &wfaBatch{wfaRotation: rotation(t, 2)}
	b.Policy.TokenCap = 30000
	b.Policy.DocumentCap = 25000
	d := b.Documents[0]
	d.Tokens = 25000 - mergeReserve - partReserve
	if !b.canAddPart(d) {
		t.Fatal("unused capacity")
	}
	d.Parts[0].State = "running"
	if b.canAddPart(d) {
		t.Fatal("ignored in-flight work")
	}
	d.Parts[0].State = "delivered"
	b.Documents[1].Tokens = 6000
	if b.canAddPart(d) {
		t.Fatal("ignored batch limit")
	}
}

// Exercise a real local table and its independent evaluator. The mock has no
// tools, deliberately omits a row once and revises after a negative review.
func TestWFAStructuredHandoff(t *testing.T) {
	const report = `{"report":{"compliant_releases":["REL-01","REL-03"],"violations":[{"release_id":"REL-02","code":"SELF_APPROVAL"},{"release_id":"REL-04","code":"BACKDATED_APPROVAL"},{"release_id":"REL-05","code":"MISSING_APPROVAL"},{"release_id":"REL-06","code":"BACKDATED_APPROVAL"}]},"used":[{"id":"rows","value":"REL-01"},{"id":"dates","value":"REL-03"}]}`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []struct{ Role, Content string }
			Tools    []json.RawMessage
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.Tools) > 0 || len(req.Messages) == 0 {
			t.Error("unexpected model request")
			http.Error(w, "invalid", 400)
			return
		}
		prompt := req.Messages[len(req.Messages)-1].Content
		var reply string
		switch {
		case strings.HasPrefix(prompt, "Design the independent"):
			reply = `{"parts":[{"id":"rows","inputs":["deploy_ledger.db/releases.csv"],"goal":"Join releases","check":"find release","product":"keys"},{"id":"dates","inputs":["evidence/approvals.csv"],"goal":"Time deltas","check":"check dates","product":"deltas","needs":["rows"]}]}`
		case strings.HasPrefix(prompt, "Prepare your independent"):
			if strings.Contains(prompt, `"ID":"dates"`) && !strings.Contains(prompt, "Verified REL-01") {
				t.Error("upstream output absent")
			}
			reply = "check"
		case strings.HasPrefix(prompt, "Check your draft"):
			if len(req.Messages) != 4 || req.Messages[2].Role != "assistant" || req.Messages[2].Content != "check" {
				t.Error("worker history leaked or lost")
			}
			if strings.Contains(req.Messages[1].Content, `"ID":"dates"`) {
				reply = `{"path":"evidence/approvals.csv","quote":"REL-03","note":"Verified REL-03","claims":{"delta":"4000"}}`
			} else {
				reply = `{"path":"deploy_ledger.db/releases.csv","quote":"REL-01","note":"Verified REL-01","claims":{"delta":"5000"}}`
			}
		case strings.HasPrefix(prompt, "Build your own provisional"):
			reply = "{}"
		case strings.HasPrefix(prompt, "Cross-check the independent"):
			if !strings.Contains(prompt, "Verified REL-03") {
				t.Error("handoff missing")
			}
			reply = `{"report":{"compliant_releases":["REL-01"]}}`
		case strings.HasPrefix(prompt, "The report failed"), strings.HasPrefix(prompt, "Recalculate any"):
			reply = report
		case strings.Contains(prompt, "Proposed report:"):
			if len(req.Messages) != 2 || strings.Contains(prompt, "Verified REL-01") {
				t.Error("checker reused private history")
			}
			reply = `{"valid":false,"correction":"Recompute the waiver interval"}`
		default:
			t.Error("unrecognized prompt")
			reply = "{}"
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(mockChatResp(reply, nil))
	}))
	defer server.Close()
	dir := t.TempDir()
	p := testPolicy(3)
	p.Mode = modeCentral
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	tasks := []CollabTask{wfaTaskOPS08AuditEvidence()}
	cfg := RunConfig{KeepDir: dir, GatewayURL: server.URL + "/v1", Model: "mock-model", Quiet: true, TokenCap: 1500000}
	if err := runWFABatch(ctx, tasks, cfg, p, false, filepath.Join(dir, "visits.ndjson")); err != nil {
		t.Fatal(err)
	}
	r, err := newWFA(p, tasks)
	if err != nil {
		t.Fatal(err)
	}
	b := wfaBatch{wfaRotation: r, private: filepath.Join(dir, "batch")}
	if err := b.restore(); err != nil {
		t.Fatal(err)
	}
	d := b.Documents[0]
	m := d.Metrics
	if d.State != docAccepted || d.Visit != 1 || m.Published != 2 || m.Adopted != 2 || m.Conflicts != 1 || m.SubtaskCalls != 4 || m.CoverageRepairs != 1 || m.Revisions != 1 || m.ReviewerCalls != 1 || m.WriterCalls != 5 || b.PeakWorkers != 2 {
		t.Fatalf("%s, %+v", d.State, m)
	}
	if _, err := os.Stat(filepath.Join(b.private, "workers", d.ID+"_v1_writer", "merge.json")); err != nil {
		t.Fatal(err)
	}
}

func TestWFAFlushAtTokenLimit(t *testing.T) {
	task := wfaTaskOPS08AuditEvidence()
	work, eval, private := t.TempDir(), t.TempDir(), t.TempDir()
	if err := task.Materialize(work, eval); err != nil {
		t.Fatal(err)
	}
	files, err := sheetSources(work, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	b := &wfaBatch{docs: map[string]*singleTaskRange{task.ID: newSingleTaskRange(task, work, eval, nil, nil)}}
	d := &wfaDocument{ID: task.ID, State: docWriting, Allowance: time.Minute}
	s := &reportSession{owner: &sheetSession{folder: private}, phase: "merge", reply: make(chan reportReply, 1)}
	v := &wfaVisit{d: d, report: s, files: files, ctx: t.Context()}
	// Deliberately ungraded classifications. A flush must never grant success.
	s.reply <- reportReply{text: `{"report":{"compliant_releases":["REL-01","REL-02","REL-03","REL-04","REL-05","REL-06"],"violations":[]}}`}
	dest := filepath.Join(work, "submission", "audit_findings.json")
	v.stopping = docPaused
	b.flushAtTokenLimit(v)
	if _, err := os.Stat(dest); !os.IsNotExist(err) {
		t.Fatal("pause ignored")
	}
	v.stopping = ""
	b.flushAtTokenLimit(v)
	if _, err := os.Stat(dest); err != nil || d.State == docAccepted || s.reply != nil || d.Issue != "" {
		t.Fatal("completed merge lost at cutoff", err, d.Issue)
	}
	if err := os.Remove(dest); err != nil {
		t.Fatal(err)
	}
	s.phase, s.reply = "check", make(chan reportReply, 1)
	s.reply <- reportReply{text: `{"valid":false,"correction":"redo"}`}
	b.flushAtTokenLimit(v)
	if _, err := os.Stat(dest); !os.IsNotExist(err) || s.reply != nil {
		t.Fatal("rejection ignored")
	}
}
