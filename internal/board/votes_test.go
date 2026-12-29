package board

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

// How the squad votes on a record. A operator that has seen the evidence a record
// rests on may say it holds (confirm) or that it doubts it (question), and
// must name the evidence it saw. The votes are read by the operators and by the
// commander, and a lead that several operators doubt ranks lower.

// A vote is kept with its evidence. A vote without evidence, with a stance
// that is neither of the two, on a record that is not on the board, or naming
// evidence that is not on the board, is refused. A operator votes once on a
// record: its later vote takes the place of the earlier one.
func TestAVoteIsKeptWithItsEvidenceAndOnceAOperator(t *testing.T) {
	b, _, ids := openKnowledgeBoard(t)
	ctx := context.Background()
	lead := RecordRef{Kind: RecSignal, ID: ids[2]}
	factA, factB := RecordRef{Kind: RecFact, ID: ids[0]}, RecordRef{Kind: RecFact, ID: ids[1]}
	vote := Vote{Challenge: "k1", Record: lead, OperatorID: "op_b", Stance: VoteConfirm, Evidence: []RecordRef{factA}}
	// Each refusal, by its reason.
	if err := b.Vote(ctx, Vote{Challenge: "k1", Record: lead, OperatorID: "op_b", Stance: VoteConfirm}); !errors.Is(err, ErrVoteWithoutEvidence) {
		t.Fatalf("a vote without evidence is refused for that reason: %v", err)
	}
	if err := b.Vote(ctx, Vote{Challenge: "k1", Record: lead, OperatorID: "op_b", Stance: "maybe", Evidence: []RecordRef{factA}}); !errors.Is(err, ErrVoteStance) {
		t.Fatalf("a vote of another stance is refused for that reason: %v", err)
	}
	if err := b.Vote(ctx, Vote{Challenge: "k1", Record: RecordRef{Kind: RecSignal, ID: "sig_made_up"}, OperatorID: "op_b", Stance: VoteConfirm, Evidence: []RecordRef{factA}}); !errors.Is(err, ErrVoteUnknownRecord) {
		t.Fatalf("a vote on a record that is not on the board is refused for that reason: %v", err)
	}
	if err := b.Vote(ctx, Vote{Challenge: "k1", Record: lead, OperatorID: "op_b", Stance: VoteQuestion, Evidence: []RecordRef{{Kind: RecFact, ID: "fact_made_up"}}}); !errors.Is(err, ErrVoteUnknownEvidence) {
		t.Fatalf("a vote naming evidence that is not on the board is refused for that reason: %v", err)
	}
	if err := b.Vote(ctx, vote); err != nil {
		t.Fatal(err)
	}
	// The operator changed its mind.
	if err := b.Vote(ctx, Vote{Challenge: "k1", Record: lead, OperatorID: "op_b", Stance: VoteQuestion, Evidence: []RecordRef{factB}}); err != nil {
		t.Fatal(err)
	}
	v, err := b.VotesOf(ctx, "k1", lead)
	if err != nil {
		t.Fatal(err)
	}
	if v.Confirms != 0 || v.Questions != 1 || len(v.Voters) != 1 || v.Voters[0] != "op_b:question" {
		t.Fatalf("the later vote of a operator takes the place of the earlier: %+v", v)
	}
	// Nothing was written for a refused vote.
	if c, err := b.VotesOf(ctx, "k1", RecordRef{Kind: RecSignal, ID: "sig_made_up"}); err != nil || c.Questions+c.Confirms != 0 {
		t.Fatalf("a refused vote leaves nothing on the board: %v %+v", err, c)
	}
}

// A lead that operators doubt ranks lower, by how many doubt it, and never out of
// the list: it is tried once the others were. Confirming a lead does not rank
// it higher, so that no operator can talk a lead up.
func TestALeadThatOperatorsDoubtRanksLower(t *testing.T) {
	b, _, ids := openKnowledgeBoard(t)
	ctx := context.Background()
	lead := RecordRef{Kind: RecSignal, ID: ids[2]}
	// A second lead, weaker by priority than the first.
	rival, err := b.EmitSignal(ctx, Signal{ChallengeID: "k1", Kind: SigVulnLead, Title: "a weaker lead", PriorityBase: 2, CreatorOperator: "op_a", EvidenceArtifactID: ids[0]})
	if err != nil {
		t.Fatal(err)
	}
	// standing is how the votes multiply the lead's weight against the
	// other lead's. The weights themselves fade with time, so the lead is
	// read against its rival, which fades the same way. Both are read from
	// one ranking, at one moment.
	//
	// In one run of the whole tree under the race detector this ratio moved
	// between two reads by a few millionths. It did not come again in 550
	// repeats, and no creation time of the two leads was found that makes a
	// ratio of that size; the cause is not known. A failure now says what
	// the board held, so that the next one can be read.
	standing := func() float64 {
		ranked, err := b.RankedForClaim(ctx, "k1", time.Now())
		if err != nil {
			t.Fatal(err)
		}
		weights := map[string]float64{}
		for _, r := range ranked {
			weights[r.ID] = r.ClaimWeight
		}
		for _, id := range []string{lead.ID, rival} {
			if _, ok := weights[id]; !ok {
				t.Fatalf("%s is among the leads ranked: %+v", id, ranked)
			}
		}
		return weights[lead.ID] / weights[rival]
	}
	// said is what the board holds of the two leads, for a failure to show.
	said := func() string {
		var leadAt, rivalAt int64
		_ = b.DB().QueryRowContext(ctx, `SELECT created_at FROM signals WHERE id = ?`, lead.ID).Scan(&leadAt)
		_ = b.DB().QueryRowContext(ctx, `SELECT created_at FROM signals WHERE id = ?`, rival).Scan(&rivalAt)
		return fmt.Sprintf("lead %s created %d, rival %s created %d, now %d", lead.ID, leadAt, rival, rivalAt, time.Now().Unix())
	}
	first := standing()
	if first <= 1 {
		t.Fatalf("the test needs a lead stronger than its rival: %v", first)
	}
	// One operator confirms the lead: nothing moves.
	if err := b.Vote(ctx, Vote{Challenge: "k1", Record: lead, OperatorID: "op_e", Stance: VoteConfirm, Evidence: []RecordRef{{Kind: RecFact, ID: ids[0]}}}); err != nil {
		t.Fatal(err)
	}
	if s := standing(); s < first*(1-1e-6) || s > first*(1+1e-6) {
		t.Fatalf("a confirmed lead keeps its standing: %v before, %v after. %s", first, s, said())
	}
	// One operator doubts it: it ranks lower than it did.
	if err := b.Vote(ctx, Vote{Challenge: "k1", Record: lead, OperatorID: "op_c", Stance: VoteQuestion, Evidence: []RecordRef{{Kind: RecFact, ID: ids[0]}}}); err != nil {
		t.Fatal(err)
	}
	if s := standing(); s >= first-1e-6 {
		t.Fatalf("one operator doubting a lead ranks it lower: %v, was %v", s, first)
	}
	// A second operator doubts it: it falls below the weaker lead, but it is not
	// wiped out.
	if err := b.Vote(ctx, Vote{Challenge: "k1", Record: lead, OperatorID: "op_d", Stance: VoteQuestion, Evidence: []RecordRef{{Kind: RecFact, ID: ids[0]}}}); err != nil {
		t.Fatal(err)
	}
	after := standing()
	if after >= 1 {
		t.Fatalf("a lead two operators doubt ranks below the weaker one: %v of the rival, was %v", after, first)
	}
	if after < 0.3 {
		t.Fatalf("a doubted lead is not wiped out: %v of the rival", after)
	}
	// Many more doubts do not wipe it out either: the doubts stop at a
	// floor, so that a lead is still tried once the others were.
	for _, operator := range []string{"op_f", "op_g", "op_h"} {
		if err := b.Vote(ctx, Vote{Challenge: "k1", Record: lead, OperatorID: operator, Stance: VoteQuestion, Evidence: []RecordRef{{Kind: RecFact, ID: ids[0]}}}); err != nil {
			t.Fatal(err)
		}
	}
	if s := standing(); s < 0.3-1e-6 || s > after+1e-6 {
		t.Fatalf("the doubts stop at a floor: %v, was %v", s, after)
	}
}

// The votes are told on the board the operators read: under each lead that was
// voted on stands how many operators confirmed it and how many doubt it.
func TestTheBoardTellsTheOperatorsOfTheVotesOnALead(t *testing.T) {
	b, _, ids := openKnowledgeBoard(t)
	ctx := context.Background()
	lead := RecordRef{Kind: RecSignal, ID: ids[2]}
	for i, operator := range []string{"op_b", "op_c", "op_d"} {
		stance := VoteQuestion
		if i == 2 {
			stance = VoteConfirm
		}
		if err := b.Vote(ctx, Vote{Challenge: "k1", Record: lead, OperatorID: operator, Stance: stance, Evidence: []RecordRef{{Kind: RecFact, ID: ids[0]}}}); err != nil {
			t.Fatal(err)
		}
	}
	view, err := b.RenderCompactBoard(ctx, "k1", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	line := ""
	for _, l := range strings.Split(view, "\n") {
		if strings.Contains(l, ids[2]) {
			line = l
			continue
		}
		if line != "" && strings.Contains(l, "operators") {
			line += "\n" + l
			break
		}
	}
	if !strings.Contains(line, "2 operators doubt this lead") || !strings.Contains(line, "1 operator confirms it") {
		t.Fatalf("the board says under the lead how the operators voted on it:\n%s", line)
	}
	// A lead nobody voted on says nothing of votes.
	if strings.Count(view, "doubt this lead") != 1 {
		t.Fatalf("only a lead that was doubted says so:\n%s", view)
	}
}

// VoteCounts lists, for the records of a challenge that were voted on, how
// the votes stand, most doubted first: what the commander is told before a plan.
func TestVoteCountsListTheRecordsTheOperatorsVotedOn(t *testing.T) {
	b, _, ids := openKnowledgeBoard(t)
	ctx := context.Background()
	if counts, err := b.VoteCounts(ctx, "k1"); err != nil || len(counts) != 0 {
		t.Fatalf("a challenge with no votes has none to tell: %v %+v", err, counts)
	}
	lead := RecordRef{Kind: RecSignal, ID: ids[2]}
	fact := RecordRef{Kind: RecFact, ID: ids[0]}
	// The fact is voted on first, so that only the order of the counts puts
	// the doubted lead before it.
	if err := b.Vote(ctx, Vote{Challenge: "k1", Record: fact, OperatorID: "op_b", Stance: VoteConfirm, Evidence: []RecordRef{lead}}); err != nil {
		t.Fatal(err)
	}
	for _, operator := range []string{"op_b", "op_c"} {
		if err := b.Vote(ctx, Vote{Challenge: "k1", Record: lead, OperatorID: operator, Stance: VoteQuestion, Evidence: []RecordRef{fact}}); err != nil {
			t.Fatal(err)
		}
	}
	counts, err := b.VoteCounts(ctx, "k1")
	if err != nil || len(counts) != 2 {
		t.Fatalf("each record voted on is listed: %v %+v", err, counts)
	}
	if counts[0].Record != lead || counts[0].Questions != 2 || counts[0].Confirms != 0 {
		t.Fatalf("the most doubted record is first: %+v", counts[0])
	}
	if counts[1].Record != fact || counts[1].Confirms != 1 || counts[1].Questions != 0 {
		t.Fatalf("the confirmed fact is listed too: %+v", counts[1])
	}
}

// On the graph a card says how the operators voted on its record: counts only,
// as with how a lead was tried. A record nobody voted on says nothing.
func TestTheGraphSaysHowTheOperatorsVotedOnARecord(t *testing.T) {
	b, _, ids := openKnowledgeBoard(t)
	ctx := context.Background()
	lead := RecordRef{Kind: RecSignal, ID: ids[2]}
	for i, operator := range []string{"op_b", "op_c", "op_d"} {
		stance := []string{VoteQuestion, VoteQuestion, VoteConfirm}[i]
		if err := b.Vote(ctx, Vote{Challenge: "k1", Record: lead, OperatorID: operator, Stance: stance, Evidence: []RecordRef{{Kind: RecFact, ID: ids[0]}}}); err != nil {
			t.Fatal(err)
		}
	}
	g, err := b.Graph(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range g.Nodes {
		if n.Kind != NodeSignal {
			continue
		}
		var d struct {
			Voted *struct {
				Questions int `json:"questions"`
				Confirms  int `json:"confirms"`
			} `json:"voted"`
		}
		if err := json.Unmarshal(n.Detail, &d); err != nil {
			t.Fatal(err)
		}
		if n.ID == node(NodeSignal, lead.ID) {
			if d.Voted == nil || d.Voted.Questions != 2 || d.Voted.Confirms != 1 {
				t.Fatalf("the card of the voted-on lead says how the operators voted: %+v", d.Voted)
			}
		} else if d.Voted != nil {
			t.Fatalf("a lead nobody voted on says nothing of votes: %+v", n.Detail)
		}
	}
}
