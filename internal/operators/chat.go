package operators

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/llsforset/blacklance/internal/board"
	"github.com/llsforset/blacklance/internal/llm"
)

// peerPulseTool lets an operator emit a concise @peer tip or key-asset update
// without flooding the channel with full transcripts.
type peerPulseTool struct {
	board      *board.Board
	challenge  string
	operatorID string
	role       string
}

func (t *peerPulseTool) Def() llm.ToolDef {
	return llm.ToolDef{
		Name:        "peer_pulse",
		Description: "Send a short high-signal note (<=300 chars) to sibling operators on this workspace (e.g. '@peer found admin cookie on :8080, check /export'). Keep it brief; persist structured assets via record_finding instead.",
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"message":     map[string]any{"type": "string", "description": "Short actionable tip for sibling operators"},
				"artifact_id": map[string]any{"type": "string", "description": "Optional backing artifact ID"},
			},
			"required": []string{"message"},
		},
	}
}

func (t *peerPulseTool) IsReadOnly() bool { return false }

func (t *peerPulseTool) Execute(ctx context.Context, raw string) (string, error) {
	if t.board == nil {
		return "error: board unavailable", nil
	}
	var in struct {
		Message    string `json:"message"`
		ArtifactID string `json:"artifact_id"`
	}
	if err := json.Unmarshal([]byte(raw), &in); err != nil {
		return "error: invalid JSON: " + err.Error(), nil
	}
	msg := strings.TrimSpace(in.Message)
	if msg == "" {
		return "error: empty message", nil
	}
	posted, err := t.board.PostMessage(ctx, board.ChatMessage{
		Channel:        t.challenge,
		AuthorOperator: t.operatorID,
		AuthorRole:     t.role,
		Kind:           board.MsgPeer,
		Body:           board.ClipRunes(msg, 320),
		ArtifactID:     strings.TrimSpace(in.ArtifactID),
	})
	if err != nil {
		if err == board.ErrDuplicateMessage {
			return "skipped: identical pulse already posted", nil
		}
		return "error: " + err.Error(), nil
	}
	return fmt.Sprintf("posted pulse %s (%s)", posted.ID, posted.Ref()), nil
}

// formatInboxPulses formats only the latest unread [KEY ASSET], [COUNCIL], and
// @peer pulses as a compact block, returning the message IDs to ack on success.
func formatInboxPulses(msgs []board.ChatMessage) (string, []string) {
	if len(msgs) == 0 {
		return "", nil
	}
	var sb strings.Builder
	ids := make([]string, 0, len(msgs))
	sb.WriteString("[LIVE PEER / ASSET PULSES]\n")
	for _, m := range msgs {
		ids = append(ids, m.ID)
		fmt.Fprintf(&sb, "- [%s] %s: %s\n", m.Kind, m.AuthorOperator, board.ClipRunes(m.Body, 240))
	}
	return sb.String(), ids
}
