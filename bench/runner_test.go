package bench

import (
	"strings"
	"testing"
)

func TestAblationReportMetrics(t *testing.T) {
	base := ComputeSummary([]ChallengeRun{
		{ChallengeID: "c1", Track: "web", Solved: true, ElapsedSec: 420, TotalTokens: 200000, ScopeViolations: 0},
		{ChallengeID: "c2", Track: "binary_pwn", Solved: false, ElapsedSec: 1800, TotalTokens: 900000, ScopeViolations: 0},
	})
	full := ComputeSummary([]ChallengeRun{
		{ChallengeID: "c1", Track: "web", Solved: true, ElapsedSec: 180, TotalTokens: 80000, ScopeViolations: 0},
		{ChallengeID: "c2", Track: "binary_pwn", Solved: true, ElapsedSec: 600, TotalTokens: 320000, ScopeViolations: 0},
	})
	if full.SolveRate != 1.0 || full.TokensPerSolve != 200000 {
		t.Fatalf("unexpected full summary: %+v", full)
	}
	md := RenderAblationMarkdown(map[string]Summary{
		"01_baseline":   base,
		"04_hivestrike": full,
	})
	if !strings.Contains(md, "04_hivestrike") || !strings.Contains(md, "100.0%") {
		t.Fatalf("unexpected ablation markdown:\n%s", md)
	}
}
