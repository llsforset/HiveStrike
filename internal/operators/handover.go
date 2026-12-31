package operators

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/llsforset/blacklance/internal/board"
)

const checkpointFilename = "CHECKPOINT.md"

// WriteCheckpoint deterministically persists workspace/CHECKPOINT.md from
// Vault + Findings + Attempts + open Intel signals so the next wave or next
// pentest shift resumes cleanly with zero historical context bloat.
func WriteCheckpoint(ctx context.Context, b *board.Board, workDir, challengeID string, mode board.TaskKind, reason string) error {
	if b == nil || strings.TrimSpace(workDir) == "" {
		return nil
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "# SHIFT CHECKPOINT (%s)\n", challengeID)
	fmt.Fprintf(&sb, "Generated: %s | Reason: %s\n\n", time.Now().UTC().Format(time.RFC3339), reason)
	if vault := b.RenderVaultSection(ctx, "global", challengeID, mode == board.TaskPentest); vault != "" {
		sb.WriteString(vault)
	}
	if facts, err := b.ListFacts(ctx, challengeID, 20); err == nil && len(facts) > 0 {
		sb.WriteString("### VERIFIED FINDINGS\n")
		for _, f := range facts {
			fmt.Fprintf(&sb, "- [%s][%s] %s — %s (art=%s)\n", f.ID, f.Kind, board.ClipRunes(f.Title, 110), board.ClipRunes(f.Summary, 160), f.EvidenceArtifactID)
		}
		sb.WriteString("\n")
	}
	if sigs, err := b.ActiveSignals(ctx, challengeID, time.Now(), 0.25); err == nil && len(sigs) > 0 {
		sb.WriteString("### OPEN INTEL LEADS FOR NEXT SHIFT\n")
		for i, s := range sigs {
			if i >= 12 {
				break
			}
			fmt.Fprintf(&sb, "- [%s][%s w=%.2f] @%s %s\n", s.ID, s.Kind, s.EffectiveWeight, s.Target, board.ClipRunes(s.Title, 120))
		}
		sb.WriteString("\n")
	}
	if att := b.RenderAttemptsSection(ctx, challengeID, 12); att != "" {
		sb.WriteString(att)
	}
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		return err
	}
	path := filepath.Join(workDir, checkpointFilename)
	return os.WriteFile(path, []byte(sb.String()), 0o644)
}

// ReadCheckpoint returns any prior workspace/CHECKPOINT.md (clipped cleanly) so
// incoming operators resume seamlessly after slice rotation or shift handover.
func ReadCheckpoint(workDir string) string {
	if strings.TrimSpace(workDir) == "" {
		return ""
	}
	data, err := os.ReadFile(filepath.Join(workDir, checkpointFilename))
	if err != nil || len(data) == 0 {
		return ""
	}
	return board.ClipRunes(string(data), 3500)
}
