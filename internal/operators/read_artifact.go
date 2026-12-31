package operators

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/llsforset/blacklance/internal/board"
	"github.com/llsforset/blacklance/internal/llm"
)

type readArtifactTool struct {
	board     *board.Board
	challenge string
}

func (t *readArtifactTool) Def() llm.ToolDef {
	return llm.ToolDef{
		Name:        "read_artifact",
		Description: "Read a slice of a stored command output or file artifact by its artifact_id.",
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"artifact_id": map[string]any{"type": "string"},
				"offset":      map[string]any{"type": "integer", "description": "Byte offset (default 0)"},
				"limit":       map[string]any{"type": "integer", "description": "Max bytes to return (default 8192, max 32768)"},
			},
			"required": []string{"artifact_id"},
		},
	}
}

func (t *readArtifactTool) IsReadOnly() bool { return true }

func (t *readArtifactTool) Execute(ctx context.Context, raw string) (string, error) {
	if t.board == nil {
		return "error: board unavailable", nil
	}
	var in struct {
		ArtifactID string `json:"artifact_id"`
		Offset     int    `json:"offset"`
		Limit      int    `json:"limit"`
	}
	if err := json.Unmarshal([]byte(raw), &in); err != nil {
		return "error: invalid JSON: " + err.Error(), nil
	}
	art, err := t.board.GetArtifact(ctx, strings.TrimSpace(in.ArtifactID))
	if err != nil || art == nil {
		return "error: artifact not found", nil
	}
	if art.ChallengeID != t.challenge {
		return "refused: artifact belongs to a different workspace", nil
	}
	data, err := os.ReadFile(art.FilePath)
	if err != nil {
		return "error: could not read artifact file: " + err.Error(), nil
	}
	if in.Offset < 0 {
		in.Offset = 0
	}
	if in.Offset >= len(data) {
		return fmt.Sprintf("(EOF: artifact %s has %d bytes)", art.ID, len(data)), nil
	}
	limit := in.Limit
	if limit <= 0 {
		limit = 8192
	}
	if limit > 32768 {
		limit = 32768
	}
	end := min(len(data), in.Offset+limit)
	return fmt.Sprintf("[%s bytes %d..%d/%d]\n%s", art.ID, in.Offset, end, len(data), string(data[in.Offset:end])), nil
}
