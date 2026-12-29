package operators

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/llsforset/blacklance/internal/board"
	"github.com/llsforset/blacklance/internal/llm"
)

// How a operator asks the commander for another operator.

// requestOperatorTool lets a operator ask the commander for another operator on its challenge:
// which role, and why. The commander decides on its next tick and answers in the
// room, as a reply to the request, which the operator reads before its next step.
//
// A operator asks at most once in a run: the request is for a role the squad is
// missing on the challenge, and one such request says it.
type requestOperatorTool struct {
	board      *board.Board
	challenge  string
	operatorID string
	role       string
	logf       func(format string, args ...any)
	// asked says the operator has asked in this run.
	asked bool
	// noFlags says the range takes no flag, as chatSendTool has it.
	noFlags bool
}

func (t *requestOperatorTool) Def() llm.ToolDef {
	return llm.ToolDef{
		Name: "request_operator",
		Description: "Ask the Commander for another operator on this challenge, of a role the work here needs and nobody has. The Commander decides on its next step and answers you in the room. You can ask once in a run. " +
			"role: exploit, neuro_sym, psych_redteam, pivot, striker or verifier. reason: what you found that calls for that role, in one or two sentences. Optionally supply scope_key, goal, check, and artifact_id so the Commander can dispatch a deduplicated orthogonal assignment.",
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"role":        map[string]any{"type": "string", "description": "exploit, neuro_sym, psych_redteam, pivot, striker or verifier"},
				"reason":      map[string]any{"type": "string", "description": "What you found that calls for that role."},
				"scope_key":   map[string]any{"type": "string", "description": "Optional orthogonal partition/file/endpoint scope for the requested operator."},
				"goal":        map[string]any{"type": "string", "description": "Optional concrete sub-goal for the requested operator."},
				"check":       map[string]any{"type": "string", "description": "Optional acceptance criterion proving the sub-goal is done."},
				"artifact_id": map[string]any{"type": "string", "description": "Optional supporting artifact_id (art_...) from this challenge."},
			},
			"required": []string{"role", "reason"},
		},
	}
}

func (t *requestOperatorTool) IsReadOnly() bool { return false }

func (t *requestOperatorTool) Execute(ctx context.Context, argsJSON string) (string, error) {
	var in struct {
		Role       string `json:"role"`
		Reason     string `json:"reason"`
		ScopeKey   string `json:"scope_key"`
		Goal       string `json:"goal"`
		Check      string `json:"check"`
		ArtifactID string `json:"artifact_id"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &in); err != nil {
		return "", err
	}
	if t.asked {
		return "this operator has already asked the Commander for an operator in this run; one request a run", nil
	}
	norm, ok := NormalizeRole(in.Role)
	role := string(norm)
	if !ok || !commanderRole(role) {
		return fmt.Sprintf("unknown role %q: ask for exploit, neuro_sym, psych_redteam, pivot, striker or verifier", in.Role), nil
	}
	reason := strings.TrimSpace(in.Reason)
	if reason == "" {
		return "say what you found that calls for that role", nil
	}
	if len([]rune(reason)) > 800 {
		reason = string([]rune(reason)[:800])
	}
	scopeKey := strings.TrimSpace(in.ScopeKey)
	goal := strings.TrimSpace(in.Goal)
	check := strings.TrimSpace(in.Check)
	artID := strings.TrimSpace(in.ArtifactID)
	if flagIn(reason + " " + scopeKey + " " + goal + " " + check) {
		if t.noFlags {
			return "that reason carries a word shaped like a flag. This range has no flag and nothing is submitted: say what you found without such words.", nil
		}
		return "that reason carries a flag. A flag is never posted to the room: call submit_flag with it and the artifact_id it came from.", nil
	}
	if artID != "" {
		ev := recordFindingTool{board: t.board, challenge: t.challenge}
		if !ev.artifactBelongsToChallenge(ctx, artID) {
			return fmt.Sprintf("the request was not posted: artifact_id %q was not found on challenge %s", artID, t.challenge), nil
		}
	}
	body := fmt.Sprintf("%s (%s): %s", board.OperatorRequestPrefix, role, reason)
	var extra []string
	if scopeKey != "" {
		extra = append(extra, "scope="+clip(scopeKey, 120))
	}
	if goal != "" {
		extra = append(extra, "goal="+clip(goal, 240))
	}
	if check != "" {
		extra = append(extra, "check="+clip(check, 200))
	}
	if len(extra) > 0 {
		body += " | " + strings.Join(extra, " | ")
	}
	if _, _, err := t.board.PostMessage(ctx, board.ChatMessage{
		Channel: t.challenge, AuthorOperator: t.operatorID, AuthorRole: t.role, Kind: board.MsgHelp,
		Body: body, ArtifactID: artID,
	}); err != nil {
		return "the request was not posted: " + err.Error(), nil
	}
	t.asked = true
	if t.logf != nil {
		t.logf("[operator] %s asked the Commander for a %s operator: %s", t.operatorID, role, clip(board.FirstLine(reason), 160))
	}
	return fmt.Sprintf("you asked the Commander for a %s operator. It decides on its next step and answers you in the room; keep working meanwhile.", role), nil
}

// commanderRole says whether a role is one the squad has. They are the names of
// the operators' roles, as the commander names them in its plans.
func commanderRole(role string) bool {
	switch role {
	case string(RoleExploit), string(RoleNeuroSym), string(RolePsychRedTeam), string(RolePivot), string(RoleStriker), string(RoleVerifier):
		return true
	}
	return false
}
