package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestWFAWorkerCapacity(t *testing.T) {
	for _, n := range []int{1, 2, 3, 4, 5, 14} {
		p := testPolicy(8)
		b, err := newWFA(p, ledgerSheets(n))
		if err != nil {
			t.Fatal(err)
		}
		total := 0
		for _, d := range b.Documents {
			total += d.Limit
		}
		if total != 8*n || b.FirstBudget != 15*time.Minute {
			t.Fatalf("%d workspaces, capacity=%d budget=%v", n, total, b.FirstBudget)
		}
	}
	for _, limit := range []int{0, 9} {
		if _, err := newWFA(testPolicy(limit), ledgerSheets(4)); err == nil {
			t.Errorf("accepted per-workspace limit %d", limit)
		}
	}
}

// Exercise the adaptive path with four synthetic files large enough for
// seven independent readers each. Count actual simultaneous HTTP requests,
// not merely the number of reservations on the scheduler.
func TestWFAAdaptiveFullCapacity(t *testing.T) {
	tasks := officeTasks(31)
	for i := range tasks {
		// In this capacity fixture even the routing workbook has 28 rows.
		tasks[i].ExpectedTopology, tasks[i].Difficulty = TopologySquad, "hard"
		tasks[i].Materialize = func(work, private string) error {
			var rows strings.Builder
			rows.WriteString("id,desk\n")
			expected := map[string]string{}
			for j := range 28 {
				key := fmt.Sprintf("R%03d", j)
				fmt.Fprintf(&rows, "%s,OFFICE\n", key)
				expected[key] = "OFFICE"
			}
			files := map[string]string{"records.csv": rows.String(), "policy.md": "Copy each desk code."}
			if err := writeFiles(work, files, nil); err != nil {
				return err
			}
			if err := os.MkdirAll(filepath.Join(work, "submission"), 0755); err != nil {
				return err
			}
			if err := writeProtectedHashes(private, work, []string{"records.csv", "policy.md"}); err != nil {
				return err
			}
			return writeFiles(private, map[string]string{"grade.py": officeGrader, "expected.json": jsonText(expected)}, nil)
		}
	}
	var peak, live, writers, readers atomic.Int32
	all := make(chan struct{})
	release := sync.OnceFunc(func() { close(all) })
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Messages []struct{ Content string } }
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.Messages) != 2 {
			t.Error("expected a fresh workbook session")
			http.Error(w, "invalid", 400)
			return
		}
		q := req.Messages[1].Content
		_, scope, _ := strings.Cut(q, "\nAssigned keys: ")
		line, _, _ := strings.Cut(scope, "\n")
		var keys []string
		if err := json.Unmarshal([]byte(line), &keys); err != nil {
			t.Error(err)
		}
		switch {
		case strings.HasPrefix(q, "Independently prepare") && len(keys) == 28:
			writers.Add(1)
		case strings.HasPrefix(q, "Check just") && len(keys) == 4:
			readers.Add(1)
		default:
			t.Error("unexpected assignment")
		}
		n := live.Add(1)
		defer live.Add(-1)
		for p := peak.Load(); p < n && !peak.CompareAndSwap(p, n); p = peak.Load() {
		}
		if n == 32 {
			release()
		}
		select {
		case <-all:
		case <-r.Context().Done():
			return
		case <-time.After(5 * time.Second):
			t.Errorf("peak HTTP concurrency only %d", peak.Load())
		}
		vals := map[string]string{}
		for _, k := range keys {
			vals[k] = "OFFICE"
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(mockChatResp(jsonText(map[string]any{"claims": vals}), nil))
	}))
	defer server.Close()
	dir := t.TempDir()
	p := testPolicy(maxSheetWorkers)
	p.Mode, p.PerDoc = modeAdaptive, 1+maxSheetHelpers
	cfg := RunConfig{KeepDir: dir, GatewayURL: server.URL + "/v1", Model: "mock-model", Quiet: true, TokenCap: p.DocumentCap}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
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
	t.Logf("workspaces=%d reservations=%d peak_HTTP=%d writers=%d readers=%d", b.PeakDocs, b.PeakWorkers, peak.Load(), writers.Load(), readers.Load())
	if peak.Load() != 32 || writers.Load() != 4 || readers.Load() != 28 || b.PeakWorkers != 32 || b.PeakDocs != 4 {
		t.Fatal("did not fill four independent groups of eight")
	}
	for _, d := range b.Documents {
		if d.State != docAccepted || d.Visit != 1 || d.PeakHelpers != 7 || d.Metrics.BoardMerged != 7 {
			t.Fatalf("%s state=%s visit=%d helpers=%d merged=%d", d.ID, d.State, d.Visit, d.PeakHelpers, d.Metrics.BoardMerged)
		}
	}
}

// Resuming an older checkpoint must not resurrect the legacy pool, change
// local limits, or grant another round of time.
func TestWFALegacyWorkspaceCheckpoint(t *testing.T) {
	tasks := ledgerSheets(4)
	r, err := newWFA(testPolicy(7), tasks)
	if err != nil {
		t.Fatal(err)
	}
	r.Deadline = time.Now().Add(time.Hour)
	r.admit(r.Documents[0])
	r.Documents[0].Limit = 2
	r.charge(r.Documents[0], 3*time.Minute, 1)
	dir := t.TempDir()
	saved := strings.Replace(jsonText(r), "\"Policy\":{", "\"Policy\":{\"Slots\":3,\"Workers\":12,", 1)
	if !strings.Contains(saved, "\"Workers\":12") {
		t.Fatal("legacy settings missing from fixture")
	}
	if err = os.WriteFile(filepath.Join(dir, "state.json"), []byte(saved), 0600); err != nil {
		t.Fatal(err)
	}
	b := wfaBatch{wfaRotation: r, private: dir}
	if err = b.restore(); err != nil {
		t.Fatal(err)
	}
	if !b.Deadline.Equal(r.Deadline) || b.Documents[0].Limit != 2 || b.Documents[0].left() != 12*time.Minute || b.Documents[3].Limit != 7 {
		t.Fatal("lost saved policy or progress")
	}
	if s := jsonText(b.Policy); strings.Contains(s, "Workers") || strings.Contains(s, "Slots") {
		t.Fatal("retained legacy pool", s)
	}
}
