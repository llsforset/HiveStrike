package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"
)

var sheetWidths = []int{1, 3, 6, 8}

// Fixed work per document, no assumed speedup from extra reviewers.
// All six blocked sheets remain available for later rounds.
func TestWFAVirtualCoverage(t *testing.T) {
	for _, n := range []int{10, 14, 24} {
		b := rotation(t, n)
		var complete, by30, by45, peak int
		var first, last, cover time.Duration
		for now := time.Duration(0); now <= 120*time.Minute; now += 5 * time.Second {
			active := 0
			for i, d := range b.Documents {
				if d.State != docWriting {
					continue
				}
				b.charge(d, 5*time.Second, 1)
				switch {
				case i >= 6 && d.Lifetime >= 8*time.Minute:
					b.finish(d, EvalScore{Resolved: true}, "done")
					complete++
					if first == 0 {
						first = now
					}
					last = now
				case d.left() == 0:
					b.finish(d, EvalScore{}, "time")
				default:
					active++
				}
			}
			for {
				d := b.next()
				if d == nil {
					break
				}
				if d.Visit == 0 {
					cover = now
				}
				b.admit(d)
				active++
			}
			peak = max(peak, active)
			if now == 30*time.Minute {
				by30 = complete
			}
			if now == 45*time.Minute {
				by45 = complete
			}
		}
		if peak != n || complete != n-6 || first == 0 || cover != 0 {
			t.Fatal("lost coverage", n, complete)
		}
		t.Logf("VIRTUAL documents=%d peak=%d first_min=%.0f cover_min=%.0f last_min=%.0f done30=%d done45=%d", n, peak, first.Minutes(), cover.Minutes(), last.Minutes(), by30, by45)
	}
}

// Five ready checks per synthetic file. Only the local width should
// affect reservations, even with many workspaces.
func wideSheets(count int) []CollabTask {
	tasks := ledgerSheets(count)
	for i := range tasks {
		tasks[i].Difficulty = "hard"
		tasks[i].Goals = append(tasks[i].Goals, TaskGoal{ID: "columns", Text: "List column names"}, TaskGoal{ID: "blanks", Text: "Find empty cells"}, TaskGoal{ID: "duplicates", Text: "Identify duplicate rows"})
	}
	return tasks
}

// Opt-in local observation. Every mock request has the same service time.
// The finite queue is intentional and is not a measurement of a provider.
func TestWFAObserveConcurrency(t *testing.T) {
	if os.Getenv("WFA_OBSERVE") == "" {
		t.Skip("opt-in 14-document concurrency observation")
	}
	for _, width := range sheetWidths {
		t.Run(fmt.Sprintf("per-doc-%d", width), func(t *testing.T) {
			var reviews, requests, peak, inflight atomic.Int32
			base := mockDocuments(t, 480*time.Millisecond, &reviews)
			defer base.Close()
			capacity := 6
			if os.Getenv("WFA_MOCK_WIDE") != "" {
				capacity = 24
			}
			queue := make(chan struct{}, capacity)
			mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				current := inflight.Add(1)
				defer inflight.Add(-1)
				for p := peak.Load(); current > p && !peak.CompareAndSwap(p, current); p = peak.Load() {
				}
				requests.Add(1)
				queue <- struct{}{}
				defer func() { <-queue }()
				time.Sleep(180 * time.Millisecond)
				base.Config.Handler.ServeHTTP(w, r)
			}))
			defer mock.Close()
			tasks := wideSheets(14)
			dir := t.TempDir()
			cfg := RunConfig{KeepDir: dir, GatewayURL: mock.URL + "/v1", Model: "mock-model", Quiet: true, TokenCap: 1500000}
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			p := testPolicy(width)
			start := time.Now()
			if err := runWFABatch(ctx, tasks, cfg, p, false, filepath.Join(dir, "visits.ndjson")); err != nil {
				t.Fatal(err)
			}
			total := time.Since(start)
			rotation, err := newWFA(p, tasks)
			if err != nil {
				t.Fatal(err)
			}
			b := &wfaBatch{wfaRotation: rotation, private: filepath.Join(dir, "batch")}
			if err := b.restore(); err != nil {
				t.Fatal(err)
			}
			var waits, ends []int64
			var published int
			var tokens int64
			for _, d := range b.Documents {
				if d.State != docAccepted || d.Visit != 1 {
					t.Fatalf("%s state=%s visits=%d", d.ID, d.State, d.Visit)
				}
				waits = append(waits, d.FirstStart.Sub(start).Milliseconds())
				ends = append(ends, d.Finished.Sub(start).Milliseconds())
				tokens += d.Tokens
				published += d.ReviewsPublished
			}
			slices.Sort(waits)
			slices.Sort(ends)
			if b.PeakDocs != len(tasks) || b.PeakWorkers > p.PerDoc*len(tasks) {
				t.Fatal("reservation exceeded")
			}
			t.Logf("OBS service=%d per_doc=%d workspaces=%d accepted=14 ms=%d median_start_ms=%d last_start_ms=%d first_done_ms=%d eighth_ms=%d peak_reserved=%d peak_http=%d requests=%d reviews=%d cited=%d tokens=%d", capacity, p.PerDoc, len(tasks), total.Milliseconds(), (waits[6]+waits[7])/2, waits[13], ends[0], ends[7], b.PeakWorkers, peak.Load(), requests.Load(), reviews.Load(), published, tokens)
		})
	}
}
