package operators

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/llsforset/blacklance/internal/board"
	"github.com/llsforset/blacklance/internal/llm"
)

// How a operator votes on a record of its challenge.

// recordVoteTool lets a operator say of a lead or a fact on the board that it
// holds or that it doubts it. A vote must name the evidence the operator saw: the
// ids of the records on the board it rests on. The votes are read by every
// operator on the board and by the commander, and a lead that several operators doubt is
// tried later.
type recordVoteTool struct {
	board      *board.Board
	challenge  string
	operatorID string
	logf       func(format string, args ...any)
}

func (t *recordVoteTool) Def() llm.ToolDef {
	return llm.ToolDef{
		Name:        "record_vote",
		Description: "Say of a lead (sig_...) or a fact (fact_...) on the board that you checked it and it holds (confirm), or that you doubt it (question). Name the evidence you saw: ids of records on the board of this challenge. Every operator and the Commander read the votes; a lead several operators doubt is tried later.",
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
		Challenge: t.challenge, Record: record[0], OperatorID: t.operatorID, Stance: stance, Evidence: evidence,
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
		if len(evidence) == 0 {
			// Nothing that can be used as evidence was named. The operator is
			// shown a vote the tool takes, on the records of this challenge:
			// it read the evidence in an artifact, and the records that rest
			// on it are what another operator can look up. In the second real run
			// a operator named two artifacts as evidence, was told only that they
			// were "not ids of records", and spent a second call on guessing.
			refused += ". " + t.shownVote(record[0].ID, stance)
		} else if len(unknown) > 0 {
			refused += " (not ids of records: " + strings.Join(unknown, ", ") + ")"
		}
		return refused + ". Nothing was recorded.", nil
	}
	if t.logf != nil {
		t.logf("[operator] %s voted %s on %s", t.operatorID, stance, record[0].ID)
	}
	return fmt.Sprintf("your vote is recorded: you %s %s. Every operator reads it on the board.", stanceWord(stance), record[0].ID), nil
}

// shownVote answers the words that tell a operator which ids are evidence and how a
// vote is written, with a vote the tool takes: the record voted on, the stance
// the operator gave, and as the evidence a record of this challenge that rests on
// what the operator saw. It is written for the ids a operator read in an output: an
// artifact (art_...) is not a record of the board; the fact or the lead that
// rests on it is.
func (t *recordVoteTool) shownVote(recordID, stance string) string {
	if stance != board.VoteConfirm && stance != board.VoteQuestion {
		stance = board.VoteQuestion
	}
	shown := `{"record_id": "` + recordID + `", "stance": "` + stance + `", "evidence": ["<a fact_..., sig_..., dead_... or msg_... of this challenge>"]}`
	where := "on the board of this challenge (board_read lists them)"
	if example := t.evidenceExample(recordID); example != "" {
		shown = `{"record_id": "` + recordID + `", "stance": "` + stance + `", "evidence": ["` + example + `"]}`
		where = "for example the fact or the lead " + example + ", which is on the board of this challenge"
	}
	return "A record is a fact (fact_...), a lead (sig_...), a dead end (dead_...) or a message (msg_...); art_... is the id of an artifact, not of a record. " +
		"Name the fact or the lead that rests on what you saw, " + where + ". A vote as the tool takes it: " + string(shown)
}

// evidenceExample answers a record of this challenge that can stand as the
// evidence of a vote on recordID: a record the board says recordID rests on,
// else the first lead of the challenge. Empty when there is none, and the operator
// is then told where the records are listed.
func (t *recordVoteTool) evidenceExample(recordID string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if links, err := t.board.ListLinks(ctx, t.challenge); err == nil {
		for _, l := range links {
			if l.SrcID == recordID && l.DstID != "" {
				return l.DstID
			}
		}
	}
	leads, err := t.board.ActiveSignals(ctx, t.challenge, time.Now(), 0)
	if err != nil {
		return ""
	}
	for _, s := range leads {
		if s.ID != recordID {
			return s.ID
		}
	}
	return ""
}

// evidenceIDs lists the ids of the records named as evidence, for a refusal.
func evidenceIDs(refs []board.RecordRef) []string {
	out := make([]string, 0, len(refs))
	for _, r := range refs {
		out = append(out, r.ID)
	}
	return out
}

// stanceWord is the stance as a operator reads it in a sentence.
func stanceWord(stance string) string {
	if stance == board.VoteQuestion {
		return "doubt"
	}
	return "confirm"
}
