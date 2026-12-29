package board

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
)

// How the squad votes on a record of the board. A operator that has seen the
// evidence a record rests on says of it that it holds or that it doubts it,
// naming what it saw. The votes are read by the operators, on the board, and by
// the commander; a lead that several operators doubt is tried later.

// The two stances a operator may take on a record.
const (
	VoteConfirm  = "confirm"
	VoteQuestion = "question"
)

// What is wrong with a vote the board refuses.
var (
	// ErrVoteStance: the vote is neither confirm nor question.
	ErrVoteStance = errors.New("a vote is either confirm or question")
	// ErrVoteWithoutEvidence: the vote names no evidence.
	ErrVoteWithoutEvidence = errors.New("a vote must name the evidence the operator saw")
	// ErrVoteUnknownRecord: the record voted on is not on the board of this challenge.
	ErrVoteUnknownRecord = errors.New("the record voted on is not on the board of this challenge")
	// ErrVoteUnknownEvidence: the vote names, as evidence, a record that is not on the board of this challenge.
	ErrVoteUnknownEvidence = errors.New("the evidence of a vote must be a record of this challenge")
)

// Vote is what one operator says of one record: that it holds or that it doubts
// it, with the evidence it saw.
type Vote struct {
	Challenge  string
	Record     RecordRef
	OperatorID string
	Stance     string
	// Evidence holds the records the operator saw before it voted.
	Evidence []RecordRef
}

// VoteCount is how the votes on one record stand.
type VoteCount struct {
	Record    RecordRef
	Confirms  int
	Questions int
	// Voters holds "operator:stance" for each operator that voted, oldest vote first.
	Voters []string
}

// Vote writes the vote of one operator on one record. A vote must take one of the
// two stances, and both the record voted on and every record named as
// evidence must be on the board of the challenge: a vote on nothing counts
// for nothing. A later vote of the same operator takes the place of the earlier.
func (b *Board) Vote(ctx context.Context, v Vote) error {
	if v.Stance != VoteConfirm && v.Stance != VoteQuestion {
		return ErrVoteStance
	}
	if len(v.Evidence) == 0 {
		return ErrVoteWithoutEvidence
	}
	onBoard := func(r RecordRef) error {
		ok, err := b.recordExists(ctx, r.Kind, r.ID, v.Challenge)
		if err != nil {
			return err
		}
		if !ok {
			return ErrVoteUnknownRecord
		}
		return nil
	}
	if err := onBoard(v.Record); err != nil {
		return err
	}
	for _, r := range v.Evidence {
		ok, err := b.recordExists(ctx, r.Kind, r.ID, v.Challenge)
		if err != nil {
			return err
		}
		if !ok {
			return ErrVoteUnknownEvidence
		}
	}
	evidence, err := json.Marshal(v.Evidence)
	if err != nil {
		return err
	}
	_, err = b.db.ExecContext(ctx, `INSERT INTO record_votes (challenge_id, record_kind, record_id, operator_id, stance, evidence_json, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (record_kind, record_id, operator_id) DO UPDATE SET stance = excluded.stance, evidence_json = excluded.evidence_json, created_at = excluded.created_at`,
		v.Challenge, v.Record.Kind, v.Record.ID, clipRunes(v.OperatorID, 80), v.Stance, string(evidence), time.Now().Unix())
	if err == nil {
		b.bumpVersion(ctx, v.Challenge)
	}
	return err
}

// VotesOf is how the votes on one record stand.
func (b *Board) VotesOf(ctx context.Context, challengeID string, record RecordRef) (VoteCount, error) {
	out := VoteCount{Record: record, Voters: []string{}}
	rows, err := b.db.QueryContext(ctx, `SELECT operator_id, stance FROM record_votes
		WHERE challenge_id = ? AND record_kind = ? AND record_id = ? ORDER BY created_at, rowid`, challengeID, record.Kind, record.ID)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var opID, stance string
		if err := rows.Scan(&opID, &stance); err != nil {
			return out, err
		}
		if stance == VoteQuestion {
			out.Questions++
		} else {
			out.Confirms++
		}
		out.Voters = append(out.Voters, opID+":"+stance)
	}
	return out, rows.Err()
}

// VoteCounts lists, for the records of a challenge that operators voted on, how
// the votes stand: the most doubted first, then the most confirmed, then by
// id. It is what the commander is told of the votes before a plan.
func (b *Board) VoteCounts(ctx context.Context, challengeID string) ([]VoteCount, error) {
	rows, err := b.db.QueryContext(ctx, `SELECT record_kind, record_id, operator_id, stance FROM record_votes
		WHERE challenge_id = ? ORDER BY created_at, rowid`, challengeID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var order []RecordRef
	byRecord := map[RecordRef]*VoteCount{}
	for rows.Next() {
		var kind, id, opID, stance string
		if err := rows.Scan(&kind, &id, &opID, &stance); err != nil {
			return nil, err
		}
		r := RecordRef{Kind: kind, ID: id}
		c := byRecord[r]
		if c == nil {
			c = &VoteCount{Record: r, Voters: []string{}}
			byRecord[r] = c
			order = append(order, r)
		}
		if stance == VoteQuestion {
			c.Questions++
		} else {
			c.Confirms++
		}
		c.Voters = append(c.Voters, opID+":"+stance)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make([]VoteCount, 0, len(order))
	for _, r := range order {
		out = append(out, *byRecord[r])
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Questions != out[j].Questions {
			return out[i].Questions > out[j].Questions
		}
		return out[i].Confirms > out[j].Confirms
	})
	return out, nil
}

// votesLine is what the board says under a record of the votes on it, or ""
// when no operator voted on it.
func (b *Board) votesLine(ctx context.Context, challengeID string, r RecordRef) string {
	c, err := b.VotesOf(ctx, challengeID, r)
	if err != nil || c.Questions+c.Confirms == 0 {
		return ""
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "  votes: %s", operatorsWord(c.Questions, "doubt", "doubts")+" this lead")
	if c.Confirms > 0 {
		sb.WriteString(", " + operatorsWord(c.Confirms, "confirm", "confirms") + " it")
	}
	sb.WriteString("\n")
	return sb.String()
}

// operatorsWord is "N operators doubt" or "1 operator doubts".
func operatorsWord(n int, plural, singular string) string {
	if n == 1 {
		return fmt.Sprintf("1 operator %s", singular)
	}
	return fmt.Sprintf("%d operators %s", n, plural)
}

// votesOf reads, once for a graph, how the operators voted on every lead of the
// board: by the id of the lead, only for the leads that were voted on.
func (b *Board) votesOf(ctx context.Context) (map[string]*graphVoted, error) {
	rows, err := b.db.QueryContext(ctx, `SELECT record_id, stance, COUNT(*) FROM record_votes
		WHERE record_kind = ? GROUP BY record_id, stance`, RecSignal)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]*graphVoted{}
	for rows.Next() {
		var id, stance string
		var n int
		if err := rows.Scan(&id, &stance, &n); err != nil {
			return nil, err
		}
		v := out[id]
		if v == nil {
			v = &graphVoted{}
			out[id] = v
		}
		if stance == VoteQuestion {
			v.Questions += n
		} else {
			v.Confirms += n
		}
	}
	return out, rows.Err()
}
