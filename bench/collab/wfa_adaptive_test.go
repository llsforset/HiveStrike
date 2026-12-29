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
	"sync/atomic"
	"testing"
	"time"
)

// Deliberately disagree on two different records. The first needs correcting,
// the second needs protection from incorrect advice. Exercise real board I/O.
func TestWFAAdaptiveBlindDisputes(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []struct{ Content string }
			Tools    []json.RawMessage
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.Messages) != 2 || len(req.Tools) != 0 {
			t.Error("expected a fresh read-only context")
			http.Error(w, "invalid", 400)
			return
		}
		q := req.Messages[1].Content
		if strings.Contains(q, "expected.json") || strings.Contains(q, "grade.py") || strings.Contains(q, "\"Values\":") || strings.Contains(q, "Cell evidence ") || strings.Contains(q, "My independent finding:") {
			t.Error("leaked proposed answer or grade")
		}
		vals := map[string]string{"REL-01": "COMPLIANT", "REL-02": "SELF_APPROVAL", "REL-03": "COMPLIANT", "REL-04": "BACKDATED_APPROVAL", "REL-05": "MISSING_APPROVAL", "REL-06": "BACKDATED_APPROVAL"}
		ref := ""
		switch {
		case strings.HasPrefix(q, "Independently prepare"):
			vals["REL-03"] = "BACKDATED_APPROVAL"
		case strings.HasPrefix(q, "Check just"):
			vals["REL-04"] = "COMPLIANT"
		case strings.HasPrefix(q, "Blind second reading"):
			if !strings.Contains(q, "attributed peer messages") || strings.Contains(q, "REL-01") || strings.Contains(q, "REL-05") || strings.Contains(q, "REL-03") == strings.Contains(q, "REL-04") {
				t.Error("unexpected referral context")
			}
			ref = "rows_00"
			if strings.Contains(q, "REL-04") {
				ref = "rows_01"
			}
		default:
			t.Error("unexpected model call")
		}
		// Returning extra keys also tests enforcement of the assigned scope.
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(mockChatResp(jsonText(map[string]any{"claims": vals, "reference": ref}), nil))
	}))
	defer server.Close()
	dir := t.TempDir()
	p := testPolicy(7)
	p.PerDoc, p.Mode, p.DocumentCap = 7, "", 8000
	tasks := []CollabTask{wfaTaskOPS08AuditEvidence()}
	cfg := RunConfig{KeepDir: dir, GatewayURL: server.URL + "/v1", Model: "mock-model", Quiet: true, TokenCap: p.DocumentCap}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	if err := runWFABatch(ctx, tasks, cfg, p, false, filepath.Join(dir, "events")); err != nil {
		t.Fatal(err)
	}
	rot, err := newWFA(p, tasks)
	if err != nil {
		t.Fatal(err)
	}
	b := wfaBatch{wfaRotation: rot, private: filepath.Join(dir, "batch")}
	if err = b.restore(); err != nil {
		t.Fatal(err)
	}
	d := b.Documents[0]
	m := d.Metrics
	if b.Policy.Mode != modeAdaptive || d.State != docAccepted || d.Visit != 1 || m.WriterCalls != 1 || m.SubtaskCalls != 4 || m.PeerCalls != 2 || m.Conflicts != 2 || m.Resolved != 2 || m.RecheckCells != 2 || m.Questions != 2 || m.Replies != 2 || m.PeerCitations != 2 || m.PeerReads != 2 || m.PeerTokens != 720 || m.OwnerReads != 0 || m.BoardMerged != 4 || m.DraftChanges != 1 || m.Corroborated != 6 {
		t.Fatalf("%s %s %+v", d.State, d.Issue, m)
	}
	folder := filepath.Join(b.private, "workers", d.ID+"_v1_writer")
	for _, name := range []string{"draft.json", "draft-cells.json", "decisions.json", "merge.json"} {
		if _, err := os.Stat(filepath.Join(folder, name)); err != nil {
			t.Fatal(err)
		}
	}
}

func TestWFAAdaptiveScopeAndVotes(t *testing.T) {
	l := &sheetLayout{Output: "decisions.json", Keys: []string{"A", "B", "C", "D"}}
	vals, doubt, _ := l.parse(`{"claims":{"A":10,"B":"PAY","extra":"123","C":null},"doubt":["B","alien"]}`, []string{"A", "B", "C"})
	if len(vals) != 2 || vals["A"] != "10" || !slices.Equal(doubt, []string{"B", "C"}) {
		t.Fatal(vals, doubt)
	}
	a := cellTeam{layout: l, draft: vals, doubt: doubt}
	d := &wfaDocument{}
	var mail []sheetMail
	add := func(id, author string, keys []string, claims map[string]string) {
		d.Parts = append(d.Parts, sheetPart{ID: id, Author: author, State: "delivered", Cells: &cellScope{Keys: keys}})
		mail = append(mail, sheetMail{author: author, Part: id, cellEvidence: cellEvidence{Values: claims}})
	}
	add("a", "reader", l.Keys, map[string]string{"A": "9", "B": "PAY", "C": "3"})
	add("b", "reader", l.Keys, map[string]string{"A": "9", "C": "3"})
	add("c", "other", []string{"C"}, map[string]string{"A": "9", "C": "3"})
	mail[2].author = "unrelated"
	if got := a.reconcile(d, mail); !slices.Equal(got, l.Keys) || a.audit["A"].Selected != "10" || a.audit["D"].Rule != "missing" {
		t.Fatalf("invalid duplicate, source or scope %+v", a.audit)
	}
	mail[2].author = "other"
	d.Parts[2].Cells.Second = true
	if got := a.reconcile(d, mail); !slices.Equal(got, []string{"A", "B", "D"}) || a.audit["C"].Rule != "corroborated" {
		t.Fatal(got, a.audit)
	}
	add("d", "blind", []string{"B"}, map[string]string{"B": "HOLD"})
	d.Parts[3].Cells.Second = true
	a.reconcile(d, mail)
	if a.audit["B"].Rule != "provisional" {
		t.Fatal("unresolved doubt was treated as consensus")
	}
	view := l.view(documentExcerpts{"e.csv": "id,rev\nA,10\nB,1\nA,2\n", "limits.csv": "group,n\nX,5\n"}, []string{"A"})
	if view["e.csv"] != "id,rev\nA,10\nA,2\n" || !strings.Contains(view["limits.csv"], "X,5") {
		t.Fatal(view)
	}
	l.Output = "payment_run.csv"
	l.Vendor = map[string]string{"A": "vendor1", "D": "vendor1"}
	for _, keys := range l.checks(l.Keys, 1) {
		if slices.Contains(keys, "A") != slices.Contains(keys, "D") {
			t.Fatal("split vendor")
		}
	}
}

func TestWFAAdaptiveBudgetFlush(t *testing.T) {
	task := officeTasks(71)[0]
	work, eval, private := t.TempDir(), t.TempDir(), t.TempDir()
	if err := task.Materialize(work, eval); err != nil {
		t.Fatal(err)
	}
	files, err := sheetSources(work, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	l, err := layoutFor(sheetFormats[task.ID], files)
	if err != nil {
		t.Fatal(err)
	}
	b := &wfaBatch{docs: map[string]*singleTaskRange{task.ID: newSingleTaskRange(task, work, eval, nil, nil)}}
	d := &wfaDocument{ID: task.ID, State: docWriting, Allowance: time.Minute}
	s := &reportSession{cells: &cellTeam{layout: l}, owner: &sheetSession{folder: private}, phase: "draft", reply: make(chan reportReply, 1)}
	v := &wfaVisit{d: d, report: s, files: files, ctx: t.Context(), desk: newSheetDesk(nil, d, modeAdaptive, files)}
	s.reply <- reportReply{text: jsonText(map[string]any{"claims": map[string]string{l.Keys[0]: "X", l.Keys[1]: "Y"}})}
	dest := filepath.Join(work, "submission", "decisions.json")
	v.stopping = docPaused
	b.flushAtTokenLimit(v)
	if _, err := os.Stat(dest); !os.IsNotExist(err) {
		t.Fatal("pause ignored")
	}
	v.stopping = ""
	b.flushAtTokenLimit(v)
	if _, err := os.Stat(dest); err != nil || d.State == docAccepted || d.Metrics.WriterCalls != 0 || d.Metrics.BudgetSkips != 1 || d.Issue != "" {
		t.Fatal("lost candidate", err, d.Issue)
	}
}

func TestWFAOfficeIsolation(t *testing.T) {
	first, repeat, changed := officeTasks(17), officeTasks(17), officeTasks(18)
	if len(first) != 4 {
		t.Fatal("office catalog")
	}
	for i, task := range first {
		dir, grade := t.TempDir(), t.TempDir()
		read := func(task CollabTask, dir, grade string) string {
			if err := task.Materialize(dir, grade); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(filepath.Join(dir, "expected.json")); !os.IsNotExist(err) {
				t.Fatal("answer in workspace")
			}
			files, err := sheetSources(dir, task.ID)
			if err != nil {
				t.Fatal(err)
			}
			return sheetVersion(files)
		}
		v := read(task, dir, grade)
		if v != read(repeat[i], t.TempDir(), t.TempDir()) || v == read(changed[i], t.TempDir(), t.TempDir()) {
			t.Fatal("seed was not deterministic")
		}
		if _, err := task.ApplyReferenceSolution(t.Context(), dir, nil); err != nil {
			t.Fatal(err)
		}
		if score, err := task.EvaluateWFA(dir, grade); err != nil || !score.Resolved {
			t.Fatal(score, err)
		}
		if err := os.WriteFile(filepath.Join(dir, "records.csv"), []byte("changed"), 0600); err != nil {
			t.Fatal(err)
		}
		if score, err := task.EvaluateWFA(dir, grade); err != nil || score.Resolved || !score.IntegrityFailed {
			t.Fatal("altered source accepted", score, err)
		}
	}
}

func TestWFAAdaptiveFreeForm(t *testing.T) {
	var reviews atomic.Int32
	server := mockDocuments(t, 800*time.Millisecond, &reviews)
	defer server.Close()
	tasks := ledgerSheets(1)
	tasks[0].Difficulty = "hard"
	p := testPolicy(3)
	p.Mode = modeAdaptive
	dir := t.TempDir()
	cfg := RunConfig{KeepDir: dir, GatewayURL: server.URL + "/v1", Model: "mock-model", Quiet: true, TokenCap: p.DocumentCap}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	if err := runWFABatch(ctx, tasks, cfg, p, false, filepath.Join(dir, "events")); err != nil {
		t.Fatal(err)
	}
	rot, err := newWFA(p, tasks)
	if err != nil {
		t.Fatal(err)
	}
	b := wfaBatch{wfaRotation: rot, private: filepath.Join(dir, "batch")}
	if err = b.restore(); err != nil {
		t.Fatal(err)
	}
	d := b.Documents[0]
	if d.State != docAccepted || d.Metrics.Published != 2 || d.Metrics.SubtaskCalls != 2 || d.Metrics.PeerCalls != 0 {
		t.Fatalf("unexpected rechecking on shared input %s %+v", d.State, d.Metrics)
	}
	// A concrete question between the same two roles must still be routed.
	desk := newSheetDesk(nil, d, modeAdaptive, nil)
	if !strings.Contains(desk.instructions(d.Parts), "question") {
		t.Fatal("missing peer option")
	}
	desk.findings[0] = sheetFinding{result: sheetReview{To: "total", Question: "Does the total use cents?"}}
	desk.findings[1] = sheetFinding{}
	if pairs := desk.pairs(d); len(pairs) != 1 || pairs[0].to != 1 || pairs[0].question == "" {
		t.Fatal(pairs)
	}
}

// One primary reader failed before producing evidence. Replace just its
// assignment, then check that a final repair cannot rewrite a locked cell.
func TestWFAAdaptiveRecoveryAndRepair(t *testing.T) {
	task := officeTasks(31)[0]
	work, eval, private := t.TempDir(), t.TempDir(), t.TempDir()
	if err := task.Materialize(work, eval); err != nil {
		t.Fatal(err)
	}
	files, err := sheetSources(work, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	l, err := layoutFor(sheetFormats[task.ID], files)
	if err != nil {
		t.Fatal(err)
	}
	key, gap := l.Keys[0], l.Keys[1]
	d := &wfaDocument{ID: task.ID, Visit: 1}
	a := &cellTeam{layout: l, draft: map[string]string{key: "X"}}
	a.add(d, files, []string{key}, false)
	a.add(d, files, []string{gap}, false)
	d.Parts[0].State, d.Parts[0].Author = "delivered", "review0"
	d.Parts[1].State = "failed"
	s := &reportSession{cells: a, owner: &sheetSession{folder: private}}
	v := &wfaVisit{d: d, report: s, files: files, ctx: t.Context(), desk: newSheetDesk(nil, d, modeAdaptive, files)}
	mail := []sheetMail{{Part: d.Parts[0].ID, author: "review0", cellEvidence: cellEvidence{Values: map[string]string{key: "X"}}}}
	pending := a.reconcile(d, mail)
	if err = a.refer(v, pending); err != nil {
		t.Fatal(err)
	}
	if len(d.Parts) != 3 || d.Metrics.RecoveredScopes != 1 || d.Metrics.Questions != 0 || !d.Parts[2].Cells.Second || !slices.Equal(d.Parts[2].Cells.Keys, []string{gap}) {
		t.Fatal(d.Parts, d.Metrics)
	}
	a.unresolved = a.reconcile(d, mail)
	b := &wfaBatch{docs: map[string]*singleTaskRange{task.ID: newSingleTaskRange(task, work, eval, nil, nil)}}
	if err = a.finish(b, v, map[string]string{key: "UNRELATED", gap: "Y"}); err != nil {
		t.Fatal(err)
	}
	if a.audit[key].Selected != "X" || a.audit[gap].Selected != "Y" || a.audit[gap].Rule != "writer review" || d.Metrics.DraftChanges != 1 {
		t.Fatal(a.audit)
	}
}

func TestWFAAdaptiveSharedReserve(t *testing.T) {
	b := &wfaBatch{wfaRotation: rotation(t, 2), active: map[string]*wfaVisit{}}
	for _, d := range b.Documents {
		b.active[d.ID] = &wfaVisit{d: d, report: &reportSession{cells: &cellTeam{}}}
	}
	b.Policy.TokenCap = 7000
	if !b.canAddPart(b.Documents[0]) {
		t.Fatal("small reader was unnecessarily denied")
	}
	b.Documents[1].Parts[0].State = "running"
	if b.canAddPart(b.Documents[0]) {
		t.Fatal("ignored another document's outstanding reader")
	}
}
