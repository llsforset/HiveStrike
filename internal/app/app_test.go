package app

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/llsforset/blacklance/internal/board"
	"github.com/llsforset/blacklance/internal/config"
)

func testConfig(t *testing.T) *config.Config {
	t.Helper()
	return &config.Config{
		DataDir:                  filepath.Join(t.TempDir(), "data"),
		ProxyListenAddr:          "127.0.0.1:0",
		MaxConcurrentChallenges:  3,
		MaxTotalOperators:        15,
		MaxOperatorsPerChallenge: 5,
		ReasonTokenBudgetRatio:   0.35,
		DailyRunDuration:         time.Hour,
		FlagRegex:                `(?i)(?:flag|ctf)\{[A-Za-z0-9_\-+=/:.!@#$%^&*()]{4,128}\}`,
		Features:                 config.DefaultFeatures(),
		OperatorUser:             "operator",
		MCPDir:                   filepath.Join(t.TempDir(), "no-mcp"),
		ArenaSyncInterval:        30 * time.Second,
		TickInterval:             5 * time.Second,
	}
}

// TestScriptedSevenTargetRehearsalWithUnifiedOperators verifies the entire lean
// architecture end-to-end against the built-in 7-target testbed using unified
// Operators (zero Scout/Blitz, zero central ModelPlanner).
func TestScriptedSevenTargetRehearsalWithUnifiedOperators(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping 7-target rehearsal in -short mode")
	}
	cfg := testConfig(t)
	app, err := Wire(Options{
		Config: cfg, Local: true, Scripted: true,
		TickInterval: 250 * time.Millisecond, CatalogPath: filepath.Join("..", "..", "arsenal", "catalog.yaml"),
		Logf: func(format string, args ...any) { t.Logf(format, args...) },
	})
	if err != nil {
		t.Fatalf("Wire: %v", err)
	}
	t.Cleanup(func() { _ = app.Shutdown(context.Background()) })

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- app.Run(ctx) }()

	total := len(app.Testbed().Challenges())
	deadline := time.Now().Add(120 * time.Second)
	for {
		chals, _ := app.Board().ListChallenges(context.Background())
		solved := 0
		for _, c := range chals {
			if c.Status == board.StatusSolved {
				solved++
			}
		}
		if solved == total {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %d/%d testbed challenges to solve (solved=%d)", total, total, solved)
		}
		select {
		case err := <-done:
			t.Fatalf("app.Run exited early: %v", err)
		case <-time.After(150 * time.Millisecond):
		}
	}
	cancel()
	<-done
	if err := app.Finish(); err != nil {
		t.Fatalf("Finish: %v", err)
	}
	rep := app.LastReport()
	if rep == nil || rep.Solved != total {
		t.Fatalf("expected all %d targets solved, got report=%+v", total, rep)
	}
	if rep.Runner.Launched["scout"] != 0 || rep.Runner.Launched["blitz"] != 0 {
		t.Fatalf("unified operator architecture must launch 0 scout/blitz, got %+v", rep.Runner.Launched)
	}
	if rep.Runner.Launched["operator"] < total {
		t.Fatalf("expected >=%d unified operators launched, got %+v", total, rep.Runner.Launched)
	}
}

func TestPentestReportFromVaultAndFindings(t *testing.T) {
	ctx := context.Background()
	b, err := board.Open(filepath.Join(t.TempDir(), "pt.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer b.Close()

	_ = b.UpsertChallenge(ctx, board.Challenge{ID: "pt-1", Title: "Corp Portal", TaskKind: board.TaskPentest})
	artID, _ := b.AddArtifact(ctx, board.Artifact{ChallengeID: "pt-1", Kind: "command_output", FilePath: "/tmp/proof.txt"})
	_, _ = b.UpsertVaultItem(ctx, board.VaultItem{
		Scope: board.VaultScopeTask, TaskID: "global", WorkspaceID: "pt-1",
		Kind: "cred", Target: "10.10.0.5:22", Title: "ops:hunter2 SSH verified",
		Status: board.VaultStatusVerified, ArtifactID: artID,
	})
	_, _ = b.AddFact(ctx, board.Fact{
		ChallengeID: "pt-1", Kind: "vuln", Target: "10.10.0.5:8080/api",
		VulnClass: "CWE-89", Severity: "high", Title: "SQL Injection in /api/search",
		Summary: "Boolean oracle confirmed", ReproSteps: "GET /api/search?q=1' OR 1=1--",
		EvidenceArtifactID: artID, CreatorOperator: "operator-1",
	})

	a := &App{board: b}
	md, err := a.targetReportMarkdown(ctx, "pt-1")
	if err != nil {
		t.Fatalf("targetReportMarkdown: %v", err)
	}
	for _, want := range []string{"Corp Portal", "ops:hunter2 SSH verified", "CWE-89", "SQL Injection", artID} {
		if !strings.Contains(md, want) {
			t.Fatalf("report missing %q:\n%s", want, md)
		}
	}
}
