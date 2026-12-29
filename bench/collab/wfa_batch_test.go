package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func ledgerSheets(n int) []CollabTask {
	var out []CollabTask
	for i := 0; i < n; i++ {
		id := fmt.Sprintf("sheet%02d", i+1)
		out = append(out, CollabTask{ID: id, Suite: SuiteWFA, NoFlags: true, Title: "Reconcile expenses " + id, Difficulty: "easy", ExpectedTopology: TopologySquad, Points: 1,
			Goals: []TaskGoal{{ID: "units", Text: "Check units"}, {ID: "total", Text: "Recompute total"}},
			Description: func(work string, _ []string) string {
				return "Reconcile " + id + " expenses and write report.csv in " + work
			},
			Materialize: func(work, eval string) error {
				return os.WriteFile(filepath.Join(work, "expenses.csv"), []byte("amount\n1200\n"), 0600)
			},
			EvaluateWFA: func(work, eval string) (EvalScore, error) {
				body, err := os.ReadFile(filepath.Join(work, "report.csv"))
				if err == nil && strings.TrimSpace(string(body)) == "1200" {
					return EvalScore{Resolved: true, ContinuousScore: 100}, nil
				}
				return EvalScore{}, nil
			}})
	}
	return out
}

func testPolicy(perDoc int) wfaPolicy {
	return wfaPolicy{Mode: modeCentral, PerDoc: perDoc, Window: 8 * time.Hour, TokenCap: 10000000, DocumentCap: 1500000}
}
func rotation(t *testing.T, n int) *wfaRotation {
	t.Helper()
	b, err := newWFA(testPolicy(3), ledgerSheets(n))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestWFARoundsAndIndependentTime(t *testing.T) {
	b := rotation(t, 4)
	first := b.next()
	b.admit(first)
	b.charge(first, 9*time.Minute, 1)
	if first.reviewSlots() != 0 {
		t.Fatal("early expansion")
	}
	b.charge(first, time.Minute, 1)
	b.assignReviews(func(d *wfaDocument, axis int) bool { return true })
	if first.inFlight() != 2 || first.Visit != 1 || first.left() != 5*time.Minute {
		t.Fatal(first)
	}
	b.charge(first, 3*time.Minute, 3)
	if first.reviewSlots() != 0 || first.left() != 2*time.Minute || b.WorkerTime != 19*time.Minute {
		t.Fatal("wall time was multiplied by worker count")
	}
	b.finish(first, EvalScore{}, "time")
	for i := 1; i < 4; i++ {
		next := b.next()
		if next.Round != 1 {
			t.Fatal("skipped first round")
		}
		b.admit(next)
		if i != 3 {
			b.finish(next, EvalScore{Resolved: true}, "done")
		}
	}
	if b.next() != first {
		t.Fatal("cannot borrow idle slot")
	}
	b.admit(first)
	if first.left() != 30*time.Minute || first.reviewSlots() != 2 {
		t.Fatal(first)
	}
	b.finish(first, EvalScore{}, "time")
	if b.next() != nil {
		t.Fatal("borrowed two rounds ahead")
	}
	b.finish(b.Documents[3], EvalScore{Resolved: true}, "done")
	b.admit(first)
	if first.left() != time.Hour {
		t.Fatal("wrong third round budget")
	}
	b.finish(first, EvalScore{}, "time")
	for i := 0; i < 3; i++ {
		b.admit(first)
		if first.Round != 4 || first.left() != reviewPeriod {
			t.Fatal(first)
		}
		b.finish(first, EvalScore{ContinuousScore: float64(i + 1)}, "time")
	}
	if first.State != docQueued {
		t.Fatal("stopped despite progress")
	}
	for i := 0; i < 2; i++ {
		b.admit(first)
		b.finish(first, EvalScore{}, "time")
	}
	if first.State != docWaiting || b.next() != nil {
		t.Fatal("unbounded retries without new inputs")
	}
}

func TestWFAControlsAndRestart(t *testing.T) {
	b := &wfaBatch{wfaRotation: rotation(t, 3), private: t.TempDir()}
	b.Deadline = time.Now().Add(time.Hour)
	d := b.next()
	b.admit(d)
	b.charge(d, 11*time.Minute, 1)
	path := filepath.Join(b.private, "commands.jsonl")
	cmd := func(seq int, action string) {
		t.Helper()
		f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.NewEncoder(f).Encode(wfaCommand{Seq: int64(seq), ID: d.ID, Action: action, Minutes: 5, Workers: 1}); err != nil {
			t.Fatal(err)
		}
		f.Close()
		if err := b.commands(); err != nil {
			t.Fatal(err)
		}
	}
	cmd(1, "pause")
	b.charge(d, 40*time.Minute, 1)
	if b.next() == d || d.left() != 4*time.Minute {
		t.Fatal("pause reset the clock")
	}
	cmd(2, "extend")
	cmd(3, "resume")
	cmd(4, "limit")
	b.admit(d)
	if err := b.save(); err != nil {
		t.Fatal(err)
	}
	reloaded := &wfaBatch{wfaRotation: rotation(t, 3), private: b.private}
	if err := reloaded.restore(); err != nil {
		t.Fatal(err)
	}
	if err := reloaded.commands(); err != nil {
		t.Fatal(err)
	}
	next := reloaded.next()
	if next.ID != d.ID || next.left() != 9*time.Minute || next.Round != 1 || next.Limit != 1 || !reloaded.Deadline.Equal(b.Deadline) {
		t.Fatal(next)
	}
}

func TestWFAQuotaAndScope(t *testing.T) {
	p := testPolicy(3)
	p.Window = time.Hour
	b, err := newWFA(p, ledgerSheets(14))
	if err != nil || b.FirstBudget != 15*time.Minute {
		t.Fatal(b, err)
	}
	for _, d := range b.Documents {
		b.admit(d)
		d.Used = 10 * time.Minute
	}
	b.Documents[0].Serial = true
	var started []int
	for i := 0; i < 2; i++ {
		b.assignReviews(func(d *wfaDocument, axis int) bool { started = append(started, axis); return true })
	}
	if len(started) != 26 || b.Documents[0].inFlight() != 0 || b.Documents[13].inFlight() != 2 {
		t.Fatal(started)
	}
	for i, axis := range started {
		if axis != i/13 {
			t.Fatal("reviews were not assigned in depth order")
		}
	}
	bad := ledgerSheets(1)
	bad[0].Suite = SuiteSEC
	if _, err := newWFA(p, bad); err == nil {
		t.Fatal("non-WFA batch")
	}
	bad = ledgerSheets(1)
	bad[0].StartTarget = func(context.Context, string) (*LiveTarget, error) { panic("must not run") }
	if _, err := newWFA(p, bad); err == nil {
		t.Fatal("external workspaces admitted")
	}
}

func TestWFAStaleReview(t *testing.T) {
	dir := t.TempDir()
	if err := ledgerSheets(1)[0].Materialize(dir, ""); err != nil {
		t.Fatal(err)
	}
	data, err := excerpts(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "expenses.csv"), []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := saveReview(t.Context(), nil, dir, t.TempDir(), "sheet", "review", data, sheetReview{Path: "expenses.csv", Quote: "1200"}); err == nil {
		t.Fatal("accepted stale reference")
	}
}

func mockDocuments(t *testing.T, delay time.Duration, reviews *atomic.Int32) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Tools    []json.RawMessage
			Messages []struct{ Role, Content string }
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if len(req.Tools) == 0 {
			reviews.Add(1)
			_ = json.NewEncoder(w).Encode(mockChatResp(`{"path":"expenses.csv","quote":"1200","note":"One expense of 1200"}`, nil))
			return
		}
		for _, msg := range req.Messages {
			if msg.Role == "tool" {
				_ = json.NewEncoder(w).Encode(mockChatResp(`{"facts":[]}`, nil))
				return
			}
		}
		time.Sleep(delay)
		args := `{"path":"report.csv","content":"1200"}`
		_ = json.NewEncoder(w).Encode(mockChatResp("", []map[string]any{{"id": "report", "type": "function", "function": map[string]string{"name": "write_file", "arguments": args}}}))
	}))
}

func TestWFABatchEngine(t *testing.T) {
	var reviews atomic.Int32
	m := mockDocuments(t, 550*time.Millisecond, &reviews)
	defer m.Close()
	tasks := ledgerSheets(3)
	for i := range tasks {
		tasks[i].Difficulty = "hard"
	}
	dir := t.TempDir()
	cfg := RunConfig{KeepDir: dir, GatewayURL: m.URL + "/v1", Model: "mock-model", Quiet: true, TokenCap: 1500000}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	p := testPolicy(3)
	out := filepath.Join(dir, "results.jsonl")
	if err := runWFABatch(ctx, tasks, cfg, p, false, out); err != nil {
		data, _ := os.ReadFile(filepath.Join(dir, "batch/state.json"))
		t.Log(string(data))
		t.Fatal(err)
	}
	b := &wfaBatch{wfaRotation: rotation(t, 3), private: filepath.Join(dir, "batch")}
	if err := b.restore(); err != nil {
		t.Fatal(err)
	}
	if b.PeakDocs != 3 || b.PeakWorkers != 9 || reviews.Load() == 0 {
		t.Fatalf("unexpected concurrency %+v, reviews=%d", b, reviews.Load())
	}
	for _, d := range b.Documents {
		snapshot, err := os.ReadFile(filepath.Join(dir, "batch", d.Snapshot, "report.csv"))
		if err != nil || string(snapshot) != "1200" {
			t.Fatal("missing durable result", err)
		}
		if d.State != docAccepted || d.Visit != 1 || d.Tokens == 0 || d.Version == "" {
			t.Fatalf("bad handoff %+v", d)
		}
	}
	if matches, _ := filepath.Glob(filepath.Join(dir, "batch", "workers", "*_review*", "result.json")); len(matches) == 0 {
		t.Fatal("no review artifact")
	}
	deadline := b.Deadline
	if err := runWFABatch(ctx, tasks, cfg, p, true, out); err != nil {
		t.Fatal(err)
	}
	if err := b.restore(); err != nil || !b.Deadline.Equal(deadline) {
		t.Fatal("deadline changed", err)
	}
	data, err := os.ReadFile(out)
	if err != nil || strings.Count(string(data), "\n") != 3 {
		t.Fatal("replayed complete work", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "data/workspaces/sheet01/report.csv"), []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := runWFABatch(ctx, tasks, cfg, p, true, out); err != nil {
		t.Fatal(err)
	}
	if err := b.restore(); err != nil || b.Documents[0].State != docWaiting || b.Documents[0].Last.Resolved {
		t.Fatal("stale grade reused on restart", err)
	}
}

// Exercise an in-flight pause and a real document write with two helpers.
// Only the ten minutes of waiting are advanced via the persisted balance.
func TestWFAPauseThenTenMinuteJoin(t *testing.T) {
	dir := t.TempDir()
	private := filepath.Join(dir, "batch")
	path := filepath.Join(private, "commands.jsonl")
	var paused, received atomic.Bool
	var reviews atomic.Int32
	base := mockDocuments(t, 750*time.Millisecond, &reviews)
	defer base.Close()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if paused.CompareAndSwap(false, true) {
			if err := os.WriteFile(path, []byte("{\"Seq\":1,\"ID\":\"sheet01\",\"Action\":\"pause\"}\n"), 0600); err != nil {
				t.Error(err)
			}
			select {
			case <-r.Context().Done():
			case <-time.After(2 * time.Second):
			}
			return
		}
		data, _ := io.ReadAll(r.Body)
		if strings.Contains(string(data), "Independent document review") {
			received.Store(true)
		}
		r.Body = io.NopCloser(bytes.NewReader(data))
		base.Config.Handler.ServeHTTP(w, r)
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	p := testPolicy(3)
	cfg := RunConfig{KeepDir: dir, GatewayURL: server.URL + "/v1", Model: "mock-model", Quiet: true}
	docs := ledgerSheets(1)
	out := filepath.Join(dir, "events.ndjson")
	if err := runWFABatch(ctx, docs, cfg, p, false, out); err != nil {
		t.Fatal(err)
	}
	b := &wfaBatch{wfaRotation: rotation(t, 1), private: private}
	if err := b.restore(); err != nil {
		t.Fatal(err)
	}
	d := b.Documents[0]
	if d.State != docPaused || d.Visit != 1 || d.Round != 1 || d.Used >= time.Minute {
		t.Fatalf("wrong paused state %+v", d)
	}
	d.Used = 10 * time.Minute
	d.Lifetime = d.Used
	if err := b.save(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("{\"Seq\":2,\"ID\":\"sheet01\",\"Action\":\"resume\"}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := runWFABatch(ctx, docs, cfg, p, true, out); err != nil {
		t.Fatal(err)
	}
	if err := b.restore(); err != nil {
		t.Fatal(err)
	}
	d = b.Documents[0]
	if d.State != docAccepted || d.Round != 1 || d.Visit != 2 || d.ReviewsPublished != 2 || !received.Load() || d.left() > 5*time.Minute {
		t.Fatalf("resume lost work or feedback: %+v, delivered=%t", d, received.Load())
	}
}

func TestWFAManualReviewAndRetry(t *testing.T) {
	b := rotation(t, 3)
	d := b.Documents[1]
	if b.nextAvailable(map[string]bool{b.Documents[0].ID: true}) != d {
		t.Fatal("backoff blocked a ready peer")
	}
	b.admit(d)
	if err := b.apply(wfaCommand{Seq: 1, ID: d.ID, Action: "assist"}); err != nil {
		t.Fatal(err)
	}
	if d.reviewSlots() != 2 {
		t.Fatal("early review was not scheduled")
	}
	b.charge(d, 3*time.Minute, 1)
	b.finish(d, EvalScore{ContinuousScore: 10}, "continue")
	if d.Round != 1 || d.left() != 12*time.Minute {
		t.Fatal("session boundary discarded earned time")
	}
	b.admit(d)
	b.finish(d, EvalScore{ContinuousScore: 10}, "time")
	if d.Assist || d.Round != 2 {
		t.Fatal("temporary directive leaked into the next round")
	}
}

func TestWFABatchStopsAtAggregateTokenLimit(t *testing.T) {
	var reviews atomic.Int32
	server := mockDocuments(t, 0, &reviews)
	defer server.Close()
	dir := t.TempDir()
	cfg := RunConfig{KeepDir: dir, GatewayURL: server.URL + "/v1", Model: "mock-model", Quiet: true}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	p := testPolicy(2)
	p.TokenCap = 1
	tasks := ledgerSheets(2)
	if err := runWFABatch(ctx, tasks, cfg, p, false, filepath.Join(dir, "visits.ndjson")); err != nil {
		t.Fatal(err)
	}
	r, err := newWFA(p, tasks)
	if err != nil {
		t.Fatal(err)
	}
	b := &wfaBatch{wfaRotation: r, private: filepath.Join(dir, "batch")}
	if err := b.restore(); err != nil {
		t.Fatal(err)
	}
	// Every ready writer is now admitted in the same tick. Once those
	// requests are accounted for, even a resume must not start new work.
	if b.Documents[0].Tokens+b.Documents[1].Tokens == 0 || b.Documents[0].Visit != 1 || b.Documents[1].Visit != 1 {
		t.Fatal("unexpected admissions before aggregate cutoff")
	}
	if err := runWFABatch(ctx, tasks, cfg, p, true, filepath.Join(dir, "visits.ndjson")); err != nil {
		t.Fatal(err)
	}
	if err := b.restore(); err != nil || b.Documents[0].Visit != 1 || b.Documents[1].Visit != 1 {
		t.Fatal("aggregate budget was reset on resume", err)
	}
}
