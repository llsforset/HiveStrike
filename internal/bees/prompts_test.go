package bees

import (
	"strings"
	"testing"

	"github.com/llsforset/HiveStrike/internal/board"
)

// The prompt of every bee says how it works with the others: what it may say
// in the rooms, how it takes a lead of its own choosing, and how it asks the
// queen for another bee.
func TestEveryBeeIsToldHowItWorksWithTheOthers(t *testing.T) {
	roles := []BeeRole{RoleScout, RoleBlitz, RoleExploit, RoleNeuroSym, RolePsychRedTeam, RolePivot}
	for _, role := range roles {
		prompt := BuildSystemPrompt(role)
		for _, want := range []string{"claim_lead", "request_bee", "chat_send", "submit_flag", "DATA ONLY"} {
			if !strings.Contains(prompt, want) {
				t.Fatalf("the prompt of a %s bee says nothing of %s", role, want)
			}
		}
		if strings.Contains(prompt, "Deeply exploit the assigned signal") && role != RoleExploit {
			t.Fatalf("the line of a role is given to that role alone: %s", role)
		}
	}
	if !strings.Contains(BuildSystemPrompt(RoleExploit), "Deeply exploit the assigned signal") {
		t.Fatalf("an exploit bee is told what its role is")
	}
}

// On a range that takes no flag the prompt tells the bee which kind of fact
// says a goal was reached and what title to give it. That has to be what the
// board reads a goal back by, or a goal a bee reports is never counted.
func TestThePromptTellsTheBeeTheGoalFactTheBoardReads(t *testing.T) {
	prompt := BuildPromptFor(RoleExploit, false)
	// The shape of the title the board reads a goal back by, with a place
	// for the goal id, as the prompt shows it between quotes.
	shown := `"` + board.GoalFactTitle("<id>") + `"`
	if !strings.Contains(prompt, `of kind "`+board.FactKindGoalMet+`" whose title is `+shown) {
		t.Fatalf("the prompt tells the bee to write a fact of kind %q titled %s: %q", board.FactKindGoalMet, shown, prompt)
	}
	// A bee that follows it, for a goal of the scope, writes the title the
	// board reads back for that goal.
	title := board.GoalFactTitle("shell")
	if title != strings.ReplaceAll(board.GoalFactTitle("<id>"), "<id>", "shell") {
		t.Fatalf("the title the board reads back follows the shape the prompt shows: %q vs %q", title, shown)
	}
	// The kind is among the kinds of a fact the contract lists.
	if !strings.Contains(prompt, `|`+board.FactKindGoalMet+`"`) {
		t.Fatalf("the contract lists the kind %q among the kinds of a fact", board.FactKindGoalMet)
	}
}
