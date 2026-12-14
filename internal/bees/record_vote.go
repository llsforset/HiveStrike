package bees

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/llsforset/HiveStrike/internal/board"
	"github.com/llsforset/HiveStrike/internal/llm"
)

// How a bee votes on a record of its challenge.

// recordVoteTool lets a bee say of a lead or a fact on the board that it
// holds or that it doubts it. A vote must name the evidence the bee saw: the
// ids of the records on the board it rests on. The votes are read by every
// bee on the board and by the queen, and a lead that several bees doubt is
// tried later.
type recordVoteTool struct {
	board     *board.Board
	challenge string
	beeID     string
	logf      func(format string, args ...any)
}

func (t *recordVoteTool) Def() llm.ToolDef {
	return llm.ToolDef{
		Name:        "record_vote",
		Description: "Say of a lead (sig_...) or a fact (fact_...) on the board that you checked it and it holds (confirm), or that you doubt it (question). Name the evidence you saw: ids of records on the board of this challenge. Every bee and the queen read the votes; a lead several bees doubt is tried later.",
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"record_id": map[string]any{"type": "string", "description": "The lead (sig_...) or fact (fact_...) you vote on."},
				"stance":    map[string]any{"type": "string", "description": "confirm or question"},
				"evidence":  map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Ids of the records you saw before you voted: fact_..., sig_..., dead_... or msg_...."},
			},
			"required": []string{"record_id", "stance", "evidence"},
		},
	}
}

func (t *recordVoteTool) IsReadOnly() bool { return false }

func (t *recordVoteTool) Execute(ctx context.Context, argsJSON string) (string, error) {
	var in struct {
		RecordID string   `json:"record_id"`
		Stance   string   `json:"stance"`
		Evidence []string `json:"evidence"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &in); err != nil {
		return "", err
	}
	record := parseRecordRefs([]string{strings.TrimSpace(in.RecordID)})
	if len(record) != 1 {
		return "record_id must be the id of a lead (sig_...) or a fact (fact_...) on the board. Nothing was recorded.", nil
	}
	// Ids that are not shaped like a record of the board are dropped here;
	// ones that are shaped right but not on this challenge are refused by
	// the board.
	evidence, unknown := splitRecordRefs(in.Evidence)
	stance := strings.ToLower(strings.TrimSpace(in.Stance))
	err := t.board.Vote(ctx, board.Vote{
		Challenge: t.challenge, Record: record[0], BeeID: t.beeID, Stance: stance, Evidence: evidence,
	})
	var refused string
	switch {
	case err == nil:
	case errors.Is(err, board.ErrVoteStance):
		refused = "stance must be confirm or question"
	case errors.Is(err, board.ErrVoteWithoutEvidence):
		refused = "a vote names the evidence you saw: give the ids of the records on the board it rests on"
	case errors.Is(err, board.ErrVoteUnknownRecord):
		refused = fmt.Sprintf("%s is not a lead or a fact on the board of this challenge", record[0].ID)
	case errors.Is(err, board.ErrVoteUnknownEvidence):
		refused = "the evidence of a vote must be records on the board of this challenge: " + strings.Join(evidenceIDs(evidence), ", ")
	default:
		return "", err
	}
	if refused != "" {
		if len(unknown) > 0 {
			refused += " (not ids of records: " + strings.Join(unknown, ", ") + ")"
		}
		return refused + ". Nothing was recorded.", nil
	}
	if t.logf != nil {
		t.logf("[bee] %s voted %s on %s", t.beeID, stance, record[0].ID)
	}
	return fmt.Sprintf("your vote is recorded: you %s %s. Every bee reads it on the board.", stanceWord(stance), record[0].ID), nil
}

// evidenceIDs lists the ids of the records named as evidence, for a refusal.
func evidenceIDs(refs []board.RecordRef) []string {
	out := make([]string, 0, len(refs))
	for _, r := range refs {
		out = append(out, r.ID)
	}
	return out
}

// stanceWord is the stance as a bee reads it in a sentence.
func stanceWord(stance string) string {
	if stance == board.VoteQuestion {
		return "doubt"
	}
	return "confirm"
}
