package operators

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/llsforset/blacklance/internal/board"
	"github.com/llsforset/blacklance/internal/llm"
)

const maxChecklistBatchSize = 30

// checklistUpdateTool lets non-CTF operators register and update structured
// coverage items (routes, endpoints, modules, document checks) on the board's
// task_checklists table. Never mounted for CTF challenges.
type checklistUpdateTool struct {
	board      *board.Board
	challenge  string
	operatorID string
}

func (t *checklistUpdateTool) Def() llm.ToolDef {
	return llm.ToolDef{
		Name: "checklist_update",
		Description: "Batch-create or update structured coverage checklist items for this task (up to 30 items per call, capped at 120 total items per task). " +
			"Valid statuses: pending, testing, finding, clean, skipped. " +
			"IMPORTANT: marking an item 'clean' or 'finding' REQUIRES a real evidence_artifact_id (art_...) belonging to this task.",
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"items": map[string]any{
					"type": "array",
					"items": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"item_key":             map[string]any{"type": "string", "description": "Unique stable key (e.g. 'POST /api/orders::idor' or 'file:sales_q1.csv')."},
							"category":             map[string]any{"type": "string", "description": "Category bucket (e.g. auth, idor, sqli, file_io, reconciliation, section)."},
							"title":                map[string]any{"type": "string", "description": "Concise human-readable label."},
							"status":               map[string]any{"type": "string", "description": "pending | testing | finding | clean | skipped"},
							"evidence_artifact_id": map[string]any{"type": "string", "description": "Required for status=clean or status=finding: real art_... id."},
							"finding_fact_id":      map[string]any{"type": "string", "description": "Optional fact_... id when status=finding."},
							"notes":                map[string]any{"type": "string", "description": "Concise verification/coverage note."},
						},
						"required": []string{"item_key", "status"},
					},
				},
			},
			"required": []string{"items"},
		},
	}
}

func (t *checklistUpdateTool) IsReadOnly() bool { return false }

func (t *checklistUpdateTool) Execute(ctx context.Context, argsJSON string) (string, error) {
	if t.board == nil {
		return "error: board unavailable", nil
	}
	var args struct {
		Items []struct {
			ItemKey            string `json:"item_key"`
			Category           string `json:"category"`
			Title              string `json:"title"`
			Status             string `json:"status"`
			EvidenceArtifactID string `json:"evidence_artifact_id"`
			FindingFactID      string `json:"finding_fact_id"`
			Notes              string `json:"notes"`
		} `json:"items"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return "invalid arguments: " + err.Error(), nil
	}
	if len(args.Items) == 0 {
		return "error: items must not be empty", nil
	}
	if len(args.Items) > maxChecklistBatchSize {
		return fmt.Sprintf("error: at most %d items per call (got %d)", maxChecklistBatchSize, len(args.Items)), nil
	}

	updated := 0
	var errs []string
	for _, raw := range args.Items {
		_, err := t.board.UpsertChecklistItem(ctx, board.ChecklistItem{
			ChallengeID:        t.challenge,
			ItemKey:            strings.TrimSpace(raw.ItemKey),
			Category:           strings.TrimSpace(raw.Category),
			Title:              clip(strings.TrimSpace(raw.Title), 200),
			Status:             strings.TrimSpace(raw.Status),
			OwnerOperator:      t.operatorID,
			EvidenceArtifactID: strings.TrimSpace(raw.EvidenceArtifactID),
			FindingFactID:      strings.TrimSpace(raw.FindingFactID),
			Notes:              clip(strings.TrimSpace(raw.Notes), 400),
		})
		if err != nil {
			errs = append(errs, err.Error())
			continue
		}
		updated++
	}

	stats, _ := t.board.ChecklistSummary(ctx, t.challenge)
	out, _ := json.Marshal(map[string]any{
		"ok":      len(errs) == 0,
		"updated": updated,
		"errors":  errs,
		"stats":   stats,
	})
	return string(out), nil
}
