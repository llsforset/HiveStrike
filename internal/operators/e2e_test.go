package operators

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/llsforset/blacklance/internal/arsenal"
	"github.com/llsforset/blacklance/internal/board"
)

func openOpBoard(t *testing.T) *board.Board {
	t.Helper()
	b, err := board.Open(filepath.Join(t.TempDir(), "ops.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = b.Close() })
	_ = b.UpsertChallenge(context.Background(), board.Challenge{
		ID: "c01", Title: "PHP Web App", Description: "Linux nginx php-fpm /upload",
		TargetEndpoints: []string{"http://10.0.1.5:8080"}, Track: board.TrackWeb,
	})
	return b
}

func TestRecordFindingVaultAutoMatchesArsenalAndRejectsCrossScopeCTF(t *testing.T) {
	ctx := context.Background()
	b := openOpBoard(t)
	cat := &arsenal.Catalog{
		Entries: []arsenal.Entry{
			{
				ID:          "CVE-2024-4577",
				Product:     "PHP-CGI",
				Aliases:     []string{"php", "php-cgi"},
				Versions:    []string{"8.1"},
				Fingerprint: "Windows PHP-CGI XAMPP",
				Pitfall:     "Windows only",
			},
			{
				ID:          "CVE-2024-9999",
				Product:     "Nginx",
				Aliases:     []string{"nginx"},
				Versions:    []string{">=1.20,<1.25"},
				Fingerprint: "Nginx reverse proxy",
			},
		},
	}

	tool := &recordFindingTool{
		board:      b,
		challenge:  "c01",
		operatorID: "operator-1",
		role:       RoleOperator,
		mode:       board.TaskCTF,
		arsenalCat: cat,
	}

	// Attempt to write task-scoped Vault item in CTF mode -> forced to workspace scope!
	// And Nginx 1.24.0 Linux PHP-FPM must match CVE-2024-9999 while pruning Windows PHP-CGI CVE-2024-4577.
	out, err := tool.Execute(ctx, `{
		"kind": "service",
		"scope": "task",
		"target": "10.0.1.5:8080",
		"title": "Linux nginx 1.24.0 php-fpm",
		"summary": "Server: nginx/1.24.0 on Ubuntu Linux with PHP-FPM"
	}`)
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if !strings.Contains(out, "scope=workspace") {
		t.Fatalf("CTF mode must force workspace Vault scope, got: %s", out)
	}
	if !strings.Contains(out, "CVE-2024-9999") || strings.Contains(out, "CVE-2024-4577") {
		t.Fatalf("expected Nginx match and Windows PHP-CGI prune, got: %s", out)
	}
	sigs, _ := b.ActiveSignals(ctx, "c01", time.Now(), 0)
	if len(sigs) != 1 || sigs[0].Kind != board.SigCVECandidate {
		t.Fatalf("expected 1 auto-injected cve_candidate signal, got %+v", sigs)
	}
}

func TestOnDemandMCPSelectionAndCheckpointHandover(t *testing.T) {
	ctx := context.Background()
	b := openOpBoard(t)

	// Binary challenge selects re-mcp + gdb-mcp only (not browser-mcp).
	binMCPs := SelectOnDemandMCPs(board.Challenge{
		ID: "bin1", Title: "Reverse ELF", Description: "Analyze stripped ELF binary", Track: board.TrackBinary,
	}, "", nil)
	joined := strings.Join(binMCPs, ",")
	if !strings.Contains(joined, "re-mcp") || !strings.Contains(joined, "gdb-mcp") || strings.Contains(joined, "browser-mcp") {
		t.Fatalf("unexpected binary MCP selection: %v", binMCPs)
	}

	// SPA web challenge selects browser-mcp only.
	spaMCPs := SelectOnDemandMCPs(board.Challenge{
		ID: "web1", Title: "React Portal", Description: "Next.js webpack bundle.js SPA", Track: board.TrackWeb,
	}, "", nil)
	if len(spaMCPs) != 1 || spaMCPs[0] != "browser-mcp" {
		t.Fatalf("unexpected SPA MCP selection: %v", spaMCPs)
	}

	// Deterministic CHECKPOINT.md write & read.
	workDir := t.TempDir()
	_, _ = b.UpsertVaultItem(ctx, board.VaultItem{
		Scope: board.VaultScopeWorkspace, WorkspaceID: "c01", Kind: "cred",
		Target: "10.0.1.5:8080", Title: "admin:s3cr3t verified", Status: board.VaultStatusVerified,
	})
	if err := WriteCheckpoint(ctx, b, workDir, "c01", board.TaskCTF, "slice_rotate"); err != nil {
		t.Fatalf("WriteCheckpoint: %v", err)
	}
	cp := ReadCheckpoint(workDir)
	if !strings.Contains(cp, "SHIFT CHECKPOINT") || !strings.Contains(cp, "admin:s3cr3t") {
		t.Fatalf("unexpected checkpoint content: %q", cp)
	}
}
