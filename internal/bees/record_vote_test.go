package bees

import (
	"context"
	"strings"
	"testing"

	"github.com/llsforset/HiveStrike/internal/board"
	"github.com/llsforset/HiveStrike/internal/config"
)

// A bee votes on a record of its challenge through the tool record_vote:
// that it holds or that the bee doubts it, naming the evidence it saw.

func TestABeeIsToldHowToVote(t *testing.T) {
	for _, role := range []BeeRole{RoleScout, RoleBlitz, RoleExploit, RoleNeuroSym, RolePsychRedTeam, RolePivot} {
		p := BuildSystemPrompt(role)
		for _, want := range []string{"record_vote says of a lead or a fact", "(confirm)", "(question)", "naming the evidence you saw", "a lead several bees doubt is tried later"} {
			if !strings.Contains(p, want) {
				t.Fatalf("the prompt of a %s bee does not say %q", role, want)
			}
		}
	}
}

// voteTool is the tool as a bee of the challenge has it, on a board with one
// lead and one fact that rests on the lead's evidence.
func voteTool(t *testing.T) (tool *recordVoteTool, b *board.Board, lead, fact string) {
	t.Helper()
	f := newLeadFixture(t, func(lead string) string { return emptyReport })
	ctx := context.Background()
	id, err := f.b.AddFact(ctx, board.Fact{ChallengeID: "c1", Kind: "vuln", Title: "the login form can be injected", EvidenceArtifactID: f.sig, CreatorBee: "bee_a"})
	if err != nil {
		t.Fatal(err)
	}
	return &recordVoteTool{board: f.b, challenge: "c1", beeID: "bee_b", logf: func(string, ...any) {}}, f.b, f.sig, id
}

// A vote names a record, one of the two stances and the evidence the bee
// saw; it is kept on the board under the bee's name.
func TestABeeCanVoteOnALeadWithTheEvidenceItSaw(t *testing.T) {
	tool, b, lead, fact := voteTool(t)
	out := call(t, tool, map[string]any{"record_id": lead, "stance": "question", "evidence": []string{fact}})
	if !strings.Contains(out, "your vote is recorded") || !strings.Contains(out, "doubt "+lead) {
		t.Fatalf("the tool says the vote was recorded: %q", out)
	}
	v, err := b.VotesOf(context.Background(), "c1", board.RecordRef{Kind: board.RecSignal, ID: lead})
	if err != nil || v.Questions != 1 || v.Confirms != 0 || len(v.Voters) != 1 || v.Voters[0] != "bee_b:question" {
		t.Fatalf("the vote is on the board under the bee's name: %v %+v", err, v)
	}
	// The bee changes its mind.
	if out := call(t, tool, map[string]any{"record_id": lead, "stance": "confirm", "evidence": []string{fact}}); !strings.Contains(out, "confirm "+lead) {
		t.Fatalf("the bee may change its mind: %q", out)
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
// bee is told why. Nothing of it reaches the board.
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
			t.Fatalf("%s: the vote is refused and the bee is told nothing was recorded: %q", name, out)
		}
	}
	if v, err := b.VotesOf(ctx, "c1", board.RecordRef{Kind: board.RecSignal, ID: lead}); err != nil || v.Questions+v.Confirms != 0 {
		t.Fatalf("a refused vote leaves nothing on the board: %v %+v", err, v)
	}
}

// With the votes switch on every bee has the tool; with it off none does.
func TestTheVoteToolFollowsItsSwitch(t *testing.T) {
	_, b, ch := roomRunner(t, "")
	sr := &SwarmRunner{board: b}
	names := func(features config.Features) string {
		sr.features = features
		var out []string
		for _, tool := range sr.sharedTools(ch, "bee_a", RoleExploit) {
			out = append(out, tool.Def().Name)
		}
		return strings.Join(out, " ")
	}
	if names(config.Features{Votes: true}) != "chat_send chat_read record_vote" {
		t.Fatalf("with the switch on the bee has the tool and the others: %q", names(config.Features{Votes: true}))
	}
	if strings.Contains(names(config.Features{}), "record_vote") {
		t.Fatalf("with the switch off the bee has no tool to vote with: %q", names(config.Features{}))
	}
}
