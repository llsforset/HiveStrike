package operators

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWorkspaceInventoryHighlightsSmallLogHits(t *testing.T) {
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "fz.log"), []byte("HIT target_endpoint 200 ok\ndone 129.8\n"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "noise.log"), []byte("nothing interesting here\n"), 0o644)
	got := workspaceInventory(dir)
	if !strings.Contains(got, "HIGH-SIGNAL WORKSPACE LOG HIGHLIGHTS") {
		t.Fatalf("expected highlights section, got %q", got)
	}
	if !strings.Contains(got, "HIT target_endpoint 200") {
		t.Fatalf("expected fz.log preview, got %q", got)
	}
	if strings.Contains(got, "noise.log: nothing") {
		t.Fatalf("noise.log should not be highlighted: %q", got)
	}
}

func TestSplitRecordRefsIgnoresArtifactPrefix(t *testing.T) {
	refs, unknown := splitRecordRefs([]string{"fact_abc", "art_deadbeef", "sig_123", "bogus_1"})
	if len(refs) != 2 {
		t.Fatalf("expected 2 valid record refs, got %+v", refs)
	}
	if len(unknown) != 1 || unknown[0] != "bogus_1" {
		t.Fatalf("expected only bogus_1 in unknown (art_ ignored), got %+v", unknown)
	}
}
