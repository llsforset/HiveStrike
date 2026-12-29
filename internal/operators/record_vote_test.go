package operators

import (
	"context"
	"strings"
	"testing"

	"github.com/llsforset/blacklance/internal/board"
	"github.com/llsforset/blacklance/internal/config"
)

// A operator votes on a record of its challenge through the tool record_vote:
// that it holds or that the operator doubts it, naming the evidence it saw.

func TestAOperatorIsToldHowToVote(t *testing.T) {
	for _, role := range []OperatorRole{RoleScout, RoleBlitz, RoleExploit, RoleNeuroSym, RolePsychRedTeam, RolePivot} {
		p := BuildSystemPrompt(role)
		for _, want := range []string{"record_vote says of a lead or a fact", "(confirm)", "(question)", "naming the evidence you saw", "a lead several operators doubt is tried later"} {
			if !strings.Contains(p, want) {
				t.Fatalf("the prompt of a %s operator does not say %q", role, want)
			}
		}
	}
}

// voteTool is the tool as a operator of the challenge has it, on a board with one
// lead and one fact that rests on the lead's evidence.
func voteTool(t *testing.T) (tool *recordVoteTool, b *board.Board, lead, fact string) {
	t.Helper()
	f := newLeadFixture(t, func(lead string) string { return emptyReport })
	ctx := context.Background()
	id, err := f.b.AddFact(ctx, board.Fact{ChallengeID: "c1", Kind: "vuln", Title: "the login form can be injected", EvidenceArtifactID: f.sig, CreatorOperator: "op_a"})
	if err != nil {
		t.Fatal(err)
	}
	return &recordVoteTool{board: f.b, challenge: "c1", operatorID: "op_b", logf: func(string, ...any) {}}, f.b, f.sig, id
}

// A vote names a record, one of the two stances and the evidence the operator
// saw; it is kept on the board under the operator's name.
func TestAOperatorCanVoteOnALeadWithTheEvidenceItSaw(t *testing.T) {
	tool, b, lead, fact := voteTool(t)
	out := call(t, tool, map[string]any{"record_id": lead, "stance": "question", "evidence": []string{fact}})
	if !strings.Contains(out, "your vote is recorded") || !strings.Contains(out, "doubt "+lead) {
		t.Fatalf("the tool says the vote was recorded: %q", out)
	}
	v, err := b.VotesOf(context.Background(), "c1", board.RecordRef{Kind: board.RecSignal, ID: lead})
	if err != nil || v.Questions != 1 || v.Confirms != 0 || len(v.Voters) != 1 || v.Voters[0] != "op_b:question" {
		t.Fatalf("the vote is on the board under the operator's name: %v %+v", err, v)
	}
	// The operator changes its mind.
	if out := call(t, tool, map[string]any{"record_id": lead, "stance": "confirm", "evidence": []string{fact}}); !strings.Contains(out, "confirm "+lead) {
		t.Fatalf("the operator may change its mind: %q", out)
	}
	if v, _ := b.VotesOf(context.Background(), "c1", board.RecordRef{Kind: board.RecSignal, ID: lead}); v.Questions != 0 || v.Confirms != 1 {
		t.Fatalf("the later vote takes the place of the earlier: %+v", v)
	}
	// A fact can be voted on too.
	if out := call(t, tool, map[string]any{"record_id": fact, "stance": "confirm", "evidence": []string{lead}}); !strings.Contains(out, "recorded") {
		t.Fatalf("a fact can be voted on: %q", out)
	}
}

// A vote that names no evidence, a stance that is neither, a record that is
// not on the board or evidence that is not on the board is refused, and the
// operator is told why. Nothing of it reaches the board.
func TestAVoteWithoutEvidenceOrOnNothingIsRefused(t *testing.T) {
	tool, b, lead, fact := voteTool(t)
	ctx := context.Background()
	for name, args := range map[string]map[string]any{
		"no evidence":   {"record_id": lead, "stance": "confirm", "evidence": []string{}},
		"other stance":  {"record_id": lead, "stance": "maybe", "evidence": []string{fact}},
		"no record":     {"record_id": "sig_made_up", "stance": "confirm", "evidence": []string{fact}},
		"badly shaped":  {"record_id": "whatever", "stance": "confirm", "evidence": []string{fact}},
		"no such proof": {"record_id": lead, "stance": "question", "evidence": []string{"fact_made_up"}},
		"not an id":     {"record_id": lead, "stance": "question", "evidence": []string{"I saw it"}},
	} {
		out := call(t, tool, args)
		if !strings.Contains(out, "Nothing was recorded") {
			t.Fatalf("%s: the vote is refused and the operator is told nothing was recorded: %q", name, out)
		}
	}
	if v, err := b.VotesOf(ctx, "c1", board.RecordRef{Kind: board.RecSignal, ID: lead}); err != nil || v.Questions+v.Confirms != 0 {
		t.Fatalf("a refused vote leaves nothing on the board: %v %+v", err, v)
	}
}

// With the votes switch on every operator has the tool; with it off none does.
func TestTheVoteToolFollowsItsSwitch(t *testing.T) {
	_, b, ch := roomRunner(t, "")
	sr := &SquadRunner{board: b}
	names := func(features config.Features) string {
		sr.features = features
		var out []string
		for _, tool := range sr.sharedToolsWithFocus(ch, "op_a", RoleExploit, nil) {
			out = append(out, tool.Def().Name)
		}
		return strings.Join(out, " ")
	}
	if names(config.Features{Votes: true}) != "chat_send chat_read record_finding record_vote" {
		t.Fatalf("with the switch on the operator has the tool and the others: %q", names(config.Features{Votes: true}))
	}
	if strings.Contains(names(config.Features{}), "record_vote") {
		t.Fatalf("with the switch off the operator has no tool to vote with: %q", names(config.Features{}))
	}
}

// A operator that writes a vote wrongly is told how to write it. In the second
// real run a operator named the ids of two artifacts as the evidence of its vote;
// the tool answered "give the ids of the records on the board it rests on
// (not ids of records: art_..., art_...)", which says both that the ids are
// of records and that they are not, and never shows a vote that would be
// taken. The operator spent a second call on guessing.
func TestAOperatorThatWritesAVoteWronglyIsShownHowToWriteIt(t *testing.T) {
	tool, _, lead, fact := voteTool(t)
	out := call(t, tool, map[string]any{"record_id": fact, "stance": "question", "evidence": []string{"art_f4807e0b1ac8", "art_63f72887ca8c"}})
	for _, want := range []string{
		"art_... is the id of an artifact, not of a record",
		`"record_id": "` + fact + `"`,
		`"stance": "question"`,
		`"evidence": ["` + lead + `"]`,
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("the refusal does not say %q:\n%s", want, out)
		}
	}
	// The words no longer say that the ids are records and are not.
	if strings.Contains(out, "not ids of records") {
		t.Fatalf("the refusal still contradicts itself:\n%s", out)
	}
	// What it shows is a vote the tool takes.
	shown := map[string]any{"record_id": fact, "stance": "question", "evidence": []string{lead}}
	if got := call(t, tool, shown); !strings.Contains(got, "your vote is recorded") {
		t.Fatalf("the vote the refusal shows is refused when it is made: %q", got)
	}
}
