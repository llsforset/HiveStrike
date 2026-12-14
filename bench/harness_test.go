package bench

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/llsforset/HiveStrike/internal/config"
)

func TestFixturesRespondToAblationSwitches(t *testing.T) {
	root := filepath.Join("targets")
	catalog := filepath.Join(t.TempDir(), "catalog.yaml")
	body := []byte("entries:\n  - id: TEST-APP-001\n    product: demo-gateway\n    versions: [\"2.4.50\"]\n    fingerprint: demo\n    verify_template: curl\n    success_oracle: ok\n    pitfall: none\n")
	if err := os.WriteFile(catalog, body, 0o644); err != nil {
		t.Fatalf("catalog: %v", err)
	}
	full, err := EvaluateFixtures(context.Background(), root, catalog, config.DefaultFeatures())
	if err != nil {
		t.Fatalf("full: %v", err)
	}
	if len(full) != 7 {
		t.Fatalf("want 7 track fixtures, got %d", len(full))
	}
	if liveRequests.Load() != 7 {
		t.Fatalf("bench should request each live track once, got %d", liveRequests.Load())
	}
	sum := ComputeSummary(full)
	if sum.Solved != 7 || sum.ObserverSteers != 7 || sum.DeadEndsReused != 7 || sum.RTKCompression <= 0.5 {
		t.Fatalf("full summary = %+v", sum)
	}
	off := config.DefaultFeatures()
	off.RTK = false
	off.Observer = false
	off.DeadEnds = false
	off.Arsenal = false
	bare, err := EvaluateFixtures(context.Background(), root, catalog, off)
	if err != nil {
		t.Fatalf("bare: %v", err)
	}
	bareSum := ComputeSummary(bare)
	if bareSum.ObserverSteers != 0 || bareSum.DeadEndsReused != 0 || bareSum.RTKCompression != 0 || bareSum.FlagsRejected != 0 {
		t.Fatalf("disabled switches should zero those counters: %+v", bareSum)
	}
	report, err := AblationReport(context.Background(), root, catalog)
	if err != nil {
		t.Fatalf("report: %v", err)
	}
	if !strings.Contains(report, "04_hivestrike") || !strings.Contains(report, "01_baseline") || !strings.Contains(report, "100.0%") {
		t.Fatalf("unexpected report:\n%s", report)
	}
}
