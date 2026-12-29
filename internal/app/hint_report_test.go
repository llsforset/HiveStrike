package app

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/llsforset/blacklance/internal/board"
	"github.com/llsforset/blacklance/internal/config"
)

// Wire the reporting path on a reused board without starting a task. Neither
// collecting nor serializing the audit may ask the platform for a hint.
func TestHintReportOnReusedBoard(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()
	cfg := testConfig(t)
	cfg.Target, cfg.BenchmarkBaseURL, cfg.BenchmarkToken = config.TargetTSecBench, server.URL, "TEST_TOKEN"
	cfg.TSecBench.Hints = config.HintsNever
	cfg.Models = []config.ModelProfile{{ID: "fast", Tier: "fast", Model: "none", BaseURL: server.URL + "/v1", APIKeyEnv: "BLACKLANCE_TEST_KEY"}}
	if err := os.MkdirAll(cfg.DataDir, 0700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(cfg.DataDir, "blacklance.db")
	b, err := board.Open(file)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	for _, c := range []board.Challenge{
		{ID: "prior", Title: "A", HintUnlocked: true},
		{ID: "changed", Title: "B"},
		{ID: "empty", Title: "C"},
	} {
		if err := b.UpsertChallenge(ctx, c); err != nil {
			t.Fatal(err)
		}
	}
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
	a, err := Wire(Options{Config: cfg, CatalogPath: filepath.Join(t.TempDir(), "absent.yaml"), Logf: func(string, ...any) {}})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	initial := a.Report()
	if initial.HintAudit == nil || initial.HintAudit.Policy != "disabled" || initial.HintAudit.New != 0 || initial.HintAudit.Preexisting != 1 || initial.HintAudit.NotRecorded != 2 {
		t.Fatalf("unexpected baseline %+v", initial.HintAudit)
	}
	// Simulate a local database change only. No platform operation occurs.
	if err := a.Board().MarkHintUnlocked(ctx, "changed"); err != nil {
		t.Fatal(err)
	}
	if err := a.Finish(); err != nil {
		t.Fatal(err)
	}
	report := a.LastReport()
	want := HintAudit{Policy: "disabled", BaselineAvailable: true, RecordsAvailable: true, Preexisting: 1, New: 1, NotRecorded: 1}
	if report.HintAudit == nil || *report.HintAudit != want || initial.HintAudit.New != 0 {
		t.Fatalf("unexpected audit %+v", report.HintAudit)
	}
	md := report.Markdown()
	for _, text := range []string{"| Hint record |", "Automatic unlocking was disabled", "| preexisting |", "| new |", "| not_recorded |", "New local hint markers appeared"} {
		if !strings.Contains(md, text) {
			t.Errorf("markdown missing %q", text)
		}
	}
	path := filepath.Join(t.TempDir(), "run.json")
	if err := a.WriteReport(path); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var saved Report
	if err := json.Unmarshal(raw, &saved); err != nil {
		t.Fatal(err)
	}
	if saved.HintAudit == nil || *saved.HintAudit != want || len(saved.Challenges) != 3 {
		t.Fatalf("JSON audit %+v", saved.HintAudit)
	}
	records := map[string]string{"prior": "preexisting", "changed": "new", "empty": "not_recorded"}
	for _, c := range saved.Challenges {
		if records[c.ID] != c.HintRecord || c.HintUnlocked != (c.ID != "empty") {
			t.Fatal(c.ID, c.HintRecord, c.HintUnlocked)
		}
	}
	reopened, err := board.Open(file)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	rec, err := reopened.GetRun(ctx, a.runID)
	if err != nil || rec == nil {
		t.Fatalf("missing run summary %v", err)
	}
	var summary struct {
		Audit HintAudit `json:"hint_audit"`
	}
	if err := json.Unmarshal([]byte(rec.SummaryJSON), &summary); err != nil || summary.Audit != want {
		t.Fatalf("history audit %+v, %v", summary.Audit, err)
	}
	if requests.Load() != 0 {
		t.Fatalf("reporting made %d unexpected requests", requests.Load())
	}
}

func TestHintReportUnavailableSnapshots(t *testing.T) {
	h := hintHistory{policy: "disabled"}
	r := &Report{Challenges: []ChallengeReport{{ID: "a", HintUnlocked: true}}}
	h.annotate(r, nil)
	if r.HintAudit.BaselineAvailable || r.HintAudit.New != 0 || r.HintAudit.UnknownOrigin != 1 || r.Challenges[0].HintRecord != "unknown_origin" {
		t.Fatalf("missing baseline was treated as empty: %+v", r.HintAudit)
	}
	if md := r.Markdown(); !strings.Contains(md, "undated unlock record") || strings.Contains(md, "0 new") {
		t.Fatal("missing baseline must not imply zero new records")
	}
	r = &Report{}
	h.annotate(r, errors.New("unavailable"))
	if r.HintAudit.RecordsAvailable || strings.Contains(r.Markdown(), "No challenge was ever synced") || !strings.Contains(r.Markdown(), "totals are unknown") {
		t.Fatal("missing records were treated as zero")
	}
}

func TestHintReportLegacyReport(t *testing.T) {
	var r Report
	if err := json.Unmarshal([]byte(`{"challenges":[{"id":"past","hint_unlocked":true}]}`), &r); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	if !r.Challenges[0].HintUnlocked || strings.Contains(string(raw), "hint_audit") || strings.Contains(string(raw), "hint_record") || strings.Contains(r.Markdown(), "Hint record") {
		t.Fatal("legacy report was attributed to the current run")
	}
}
