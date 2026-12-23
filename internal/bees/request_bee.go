package bees

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/llsforset/HiveStrike/internal/board"
	"github.com/llsforset/HiveStrike/internal/llm"
)

// How a bee asks the queen for another bee.

// requestBeeTool lets a bee ask the queen for another bee on its challenge:
// which role, and why. The queen decides on its next tick and answers in the
// room, as a reply to the request, which the bee reads before its next step.
//
// A bee asks at most once in a run: the request is for a role the swarm is
// missing on the challenge, and one such request says it.
type requestBeeTool struct {
	board     *board.Board
	challenge string
	beeID     string
	role      string
	logf      func(format string, args ...any)
	// asked says the bee has asked in this run.
	asked bool
	// noFlags says the range takes no flag, as chatSendTool has it.
	noFlags bool
}

func (t *requestBeeTool) Def() llm.ToolDef {
	return llm.ToolDef{
		Name: "request_bee",
		Description: "Ask the queen for another bee on this challenge, of a role the work here needs and nobody has. The queen decides on its next step and answers you in the room. You can ask once in a run. " +
			"role: exploit, neuro_sym, psych_redteam or pivot. reason: what you found that calls for that role, in one or two sentences.",
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"role":   map[string]any{"type": "string", "description": "exploit, neuro_sym, psych_redteam or pivot"},
				"reason": map[string]any{"type": "string", "description": "What you found that calls for that role."},
			},
			"required": []string{"role", "reason"},
		},
	}
}

func (t *requestBeeTool) IsReadOnly() bool { return false }

func (t *requestBeeTool) Execute(ctx context.Context, argsJSON string) (string, error) {
	var in struct {
		Role   string `json:"role"`
		Reason string `json:"reason"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &in); err != nil {
		return "", err
	}
	if t.asked {
		return "this bee has already asked the queen for a bee in this run; one request a run", nil
	}
	norm, ok := NormalizeRole(in.Role)
	role := string(norm)
	if !ok || !queenRole(role) {
		return fmt.Sprintf("unknown role %q: ask for exploit, neuro_sym, psych_redteam or pivot", in.Role), nil
	}
	reason := strings.TrimSpace(in.Reason)
	if reason == "" {
		return "say what you found that calls for that role", nil
	}
	if len([]rune(reason)) > 800 {
		reason = string([]rune(reason)[:800])
	}
	if flagIn(reason) {
		if t.noFlags {
			return "that reason carries a word shaped like a flag. This range has no flag and nothing is submitted: say what you found without such words.", nil
		}
		return "that reason carries a flag. A flag is never posted to the room: call submit_flag with it and the artifact_id it came from.", nil
	}
	if _, _, err := t.board.PostMessage(ctx, board.ChatMessage{
		Channel: t.challenge, AuthorBee: t.beeID, AuthorRole: t.role, Kind: board.MsgHelp,
		Body: fmt.Sprintf("%s (%s): %s", board.BeeRequestPrefix, role, reason),
	}); err != nil {
		return "the request was not posted: " + err.Error(), nil
	}
	t.asked = true
	if t.logf != nil {
		t.logf("[bee] %s asked the queen for a %s bee: %s", t.beeID, role, clip(firstLine(reason), 160))
	}
	return fmt.Sprintf("you asked the queen for a %s bee. It decides on its next step and answers you in the room; keep working meanwhile.", role), nil
}

// queenRole says whether a role is one the swarm has. They are the names of
// the bees' roles, as the queen names them in its plans.
func queenRole(role string) bool {
	switch role {
	case string(RoleExploit), string(RoleNeuroSym), string(RolePsychRedTeam), string(RolePivot):
		return true
	}
	return false
}
