package console

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/llsforset/blacklance/internal/board"
)

// A lead on the page says how it was tried: by how many operators, whether one is
// on it now, whether one got somewhere, which ways failed on it and what the
// last operator said of how it went. What was said there was written by operators, so
// a flag is taken out of it as out of everything else the page shows.
func TestALeadOnThePageSaysHowItWasTried(t *testing.T) {
	b := storyBoard(t)
	ctx := context.Background()
	// The open lead of the story, and what was tried on it.
	var open string
	sigs, err := b.SignalsOf(ctx, "web-01", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range sigs {
		if !s.Resolved {
			open = s.ID
		}
	}
	if open == "" {
		t.Fatal("the story has an open lead")
	}
	first, err := b.OpenAttempt(ctx, board.Attempt{
		ChallengeID: "web-01", SignalID: open, OperatorID: "web-01_exploit_1", Role: "exploit", Approach: "union injection",
		StartedAt: time.Unix(1_700_000_020, 0),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := b.CloseAttempt(ctx, first, board.OutcomeFailed, "the WAF blocks it; the flag flag{never_shown_in_the_console} is no help"); err != nil {
		t.Fatal(err)
	}
	// A second operator is on the lead now, in another way.
	if _, err := b.OpenAttempt(ctx, board.Attempt{
		ChallengeID: "web-01", SignalID: open, OperatorID: "web-01_exploit_2", Role: "exploit", Approach: "blind injection",
		StartedAt: time.Unix(1_700_000_030, 0),
	}); err != nil {
		t.Fatal(err)
	}
	base := startConsole(t, b)
	resp, body := get(t, base+"/api/challenges/web-01")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status=%d body=%s", resp.StatusCode, body)
	}
	if strings.Contains(body, "flag{never_shown_in_the_console}") {
		t.Fatalf("a flag in what a operator said of a lead must not leave the engine: %s", body)
	}
	var d struct {
		Signals []struct {
			ID       string `json:"id"`
			Resolved bool   `json:"resolved"`
			Tries    *struct {
				Tries    int      `json:"tries"`
				Open     int      `json:"open"`
				Failed   int      `json:"failed"`
				Worked   bool     `json:"worked"`
				Ways     []string `json:"failed_ways"`
				LastSaid string   `json:"last_said"`
			} `json:"tries"`
		} `json:"signals"`
	}
	if err := json.Unmarshal([]byte(body), &d); err != nil {
		t.Fatalf("the detail must be JSON: %v", err)
	}
	for _, s := range d.Signals {
		if s.ID != open {
			continue
		}
		if s.Tries == nil {
			t.Fatalf("a lead that was tried says how on the page: %s", body)
		}
		if s.Tries.Tries != 2 || s.Tries.Open != 1 || s.Tries.Failed != 1 || s.Tries.Worked || len(s.Tries.Ways) != 1 || s.Tries.Ways[0] != "union injection" {
			t.Fatalf("how the lead was tried: %+v", s.Tries)
		}
		if !strings.Contains(s.Tries.LastSaid, "the WAF blocks it") || !strings.Contains(s.Tries.LastSaid, "[flag]") {
			t.Fatalf("what the last operator said reaches the page with the flag taken out: %q", s.Tries.LastSaid)
		}
		return
	}
	t.Fatalf("the open lead %s is on the page", open)
}

// The page shows the switches of the squad as the engine has them, each by the
// name BLACKLANCE_DISABLE knows, so that an operator sees which are on in the
// run they are looking at.
func TestTheOverviewShowsTheSwitchesOfTheSquad(t *testing.T) {
	c := New(storyBoard(t), switchState{on: map[string]bool{"boardread": true, "claimorder": true, "rebuttals": false}})
	_, body := get(t, startConsoleWith(t, c)+"/api/overview")
	var v struct {
		Switches map[string]bool `json:"switches"`
	}
	if err := json.Unmarshal([]byte(body), &v); err != nil {
		t.Fatalf("the overview must be JSON: %v %s", err, body)
	}
	if len(v.Switches) != 3 || !v.Switches["boardread"] || !v.Switches["claimorder"] || v.Switches["rebuttals"] {
		t.Fatalf("the overview says which switches are on: %v %s", v.Switches, body)
	}
	// A console over a board alone knows no switches: it says none, and the
	// list is there for a page to read.
	_, body = get(t, startConsoleWith(t, New(storyBoard(t), nil))+"/api/overview")
	if !strings.Contains(body, `"switches":{}`) {
		t.Fatalf("a console over a board alone shows no switches: %s", body)
	}
}

// switchState is an engine whose switches the test sets.
type switchState struct {
	fakeState
	on map[string]bool
}

func (s switchState) Switches() map[string]bool { return s.on }

// A bounty on the page says which role it takes, and nothing else does: the
// name is one of the roles of the squad, read out of what a operator wrote by the
// engine. A bounty that names a role the squad has not takes none, and no
// other kind of lead takes one.
func TestABountyOnThePageSaysWhichRoleItTakes(t *testing.T) {
	b := storyBoard(t)
	ctx := context.Background()
	sigs, err := b.SignalsOf(ctx, "web-01", time.Now())
	if err != nil || len(sigs) == 0 {
		t.Fatalf("the story has a lead: %v", err)
	}
	art := sigs[0].EvidenceArtifactID
	for id, payload := range map[string]string{"takes_pivot": `{"role":"pivot"}`, "takes_none": `{"role":"wizard"}`} {
		if _, err := b.EmitSignal(ctx, board.Signal{ChallengeID: "web-01", Kind: board.SigBounty, Title: "suspicion " + id, PayloadJSON: payload, PriorityBase: 1, CreatorOperator: "web-01_scout_1", EvidenceArtifactID: art}); err != nil {
			t.Fatal(err)
		}
	}
	_, body := get(t, startConsole(t, b)+"/api/challenges/web-01")
	var d struct {
		Signals []struct {
			ID    string `json:"id"`
			Kind  string `json:"kind"`
			Takes string `json:"takes"`
		} `json:"signals"`
	}
	if err := json.Unmarshal([]byte(body), &d); err != nil {
		t.Fatalf("the detail must be JSON: %v %s", err, body)
	}
	count := 0
	var takes string
	for _, s := range d.Signals {
		if s.Takes != "" {
			count++
			takes = s.Takes
		}
	}
	// Two bounties were written: one names a role of the squad, one does
	// not. Only the first says what it takes.
	if count != 1 || takes != "pivot" {
		t.Fatalf("one bounty of the two names a role the squad has: %d leads take a role, %q", count, takes)
	}
}

// A lead the operators voted on says on the page how: how many doubt it and how
// many confirm it. A lead nobody voted on says nothing of votes.
func TestALeadOnThePageSaysHowTheOperatorsVotedOnIt(t *testing.T) {
	b := storyBoard(t)
	ctx := context.Background()
	sigs, err := b.SignalsOf(ctx, "web-01", time.Now())
	if err != nil || len(sigs) < 1 {
		t.Fatalf("the story has a lead: %v", err)
	}
	lead := board.RecordRef{Kind: board.RecSignal, ID: sigs[0].ID}
	for i, operator := range []string{"web-01_exploit_1", "web-01_exploit_2", "web-01_exploit_3"} {
		stance := board.VoteQuestion
		if i == 2 {
			stance = board.VoteConfirm
		}
		if err := b.Vote(ctx, board.Vote{Challenge: "web-01", Record: lead, OperatorID: operator, Stance: stance, Evidence: []board.RecordRef{lead}}); err != nil {
			t.Fatal(err)
		}
	}
	_, body := get(t, startConsole(t, b)+"/api/challenges/web-01")
	var d struct {
		Signals []struct {
			ID    string `json:"id"`
			Votes *struct {
				Questions int `json:"questions"`
				Confirms  int `json:"confirms"`
			} `json:"votes"`
		} `json:"signals"`
	}
	if err := json.Unmarshal([]byte(body), &d); err != nil {
		t.Fatalf("the detail must be JSON: %v %s", err, body)
	}
	for _, s := range d.Signals {
		if s.ID == lead.ID {
			if s.Votes == nil || s.Votes.Questions != 2 || s.Votes.Confirms != 1 {
				t.Fatalf("the lead says how the operators voted on it: %+v", s.Votes)
			}
			continue
		}
		if s.Votes != nil {
			t.Fatalf("a lead nobody voted on says nothing of votes: %+v", s)
		}
	}
}
