package operators

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/llsforset/blacklance/internal/board"
	"github.com/llsforset/blacklance/internal/llm"
)

type boardReadTool struct {
	board     *board.Board
	challenge string
	mode      board.TaskKind
}

func (t *boardReadTool) Def() llm.ToolDef {
	return llm.ToolDef{
		Name:        "board_read",
		Description: "Read the latest shared environment snapshot: 'all' (Vault + Findings + Hot Intel with [CLAIMED] tags), 'vault', 'attempts' (objective non-blocking history of tried inputs to avoid exact duplicates), or 'signals'.",
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"section": map[string]any{"type": "string", "enum": []string{"all", "vault", "signals", "attempts"}, "description": "Default 'all'"},
			},
		},
	}
}

func (t *boardReadTool) IsReadOnly() bool { return true }

func (t *boardReadTool) Execute(ctx context.Context, raw string) (string, error) {
	if t.board == nil {
		return "error: board unavailable", nil
	}
	var in struct {
		Section string `json:"section"`
	}
	_ = json.Unmarshal([]byte(raw), &in)
	switch strings.ToLower(strings.TrimSpace(in.Section)) {
	case "vault":
		txt := t.board.RenderVaultSection(ctx, "global", t.challenge, t.mode == board.TaskPentest)
		if txt == "" {
			return "(vault is currently empty)", nil
		}
		return txt, nil
	case "attempts":
		txt := t.board.RenderAttemptsSection(ctx, t.challenge, 20)
		if txt == "" {
			return "(no recorded attempts yet)", nil
		}
		return txt, nil
	default:
		txt, err := t.board.RenderCompactBoard(ctx, t.challenge, time.Now())
		if err != nil {
			return "error: " + err.Error(), nil
		}
		return txt, nil
	}
}
