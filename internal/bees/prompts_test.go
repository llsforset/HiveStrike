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
	if !strings.Contains(prompt, `|`+board.FactKindGoalMet+`|`) {
		t.Fatalf("the contract lists the kind %q among the kinds of a fact", board.FactKindGoalMet)
	}
}

// In the second real run the bees looked for the flag as a file: /flag,
// /flag.txt and the like, all of which answered that there is no such file.
// The last step of the challenge was written on a lead, "the approval endpoint
// of the administrators lacks a check of permission", and the flag is most
// likely returned by that endpoint once it is reached. The prompt said only
// what to do when a flag appears, and nothing of what to do until then.
//
// The prompt now tells the bee where a flag comes from and what to do while
// none has appeared: follow the description of the challenge to the function
// it points out, reach it with what was found, and stop looking for flag
// files once those paths are dead.
func TestTheBeeIsToldWhatToDoWhileNoFlagHasAppeared(t *testing.T) {
	for _, role := range []BeeRole{RoleScout, RoleBlitz, RoleExploit, RoleNeuroSym, RolePivot} {
		lower := strings.ToLower(BuildSystemPrompt(role))
		for _, want := range []string{"while no flag has appeared", "follow the description of the challenge", "looking for a file named flag"} {
			if !strings.Contains(lower, want) {
				t.Fatalf("the prompt of a %s bee says nothing of %q", role, want)
			}
		}
	}
	// The example of a path in the prompt is not a place to look for a flag:
	// the prompt names the paths that were tried to say not to try them.
	prompt := BuildSystemPrompt(RoleBlitz)
	if strings.Contains(prompt, "/flag.txt") && !strings.Contains(prompt, "is not a way to the flag") {
		t.Fatalf("the prompt names a flag file without saying it is not a way to the flag")
	}
}

// A dead end is told as a method, how much of it was tried, and why it leads
// nowhere, and the words that tell the method in a command. One method is on
// the board once: a bee is told to read the dead ends of its challenge before
// it records one, and not to record a method that is there already.
func TestTheBeeIsToldHowToRecordADeadEnd(t *testing.T) {
	prompt := BuildSystemPrompt(RoleBlitz)
	for _, want := range []string{`"method":`, `"scope":`, `"why":`, `"matches":`} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("the output contract of a bee has no field %s", want)
		}
	}
	lower := strings.ToLower(prompt)
	for _, want := range []string{"one method is on the board once", "before you record one"} {
		if !strings.Contains(lower, want) {
			t.Fatalf("the prompt says nothing of %q", want)
		}
	}
}

// A bee that checks a conclusion of another bee says what it found in a fact
// of its final answer. The output contract of every bee lists that kind and
// names the two words its title starts by, one when the conclusion stands and
// one when it does not: a check the engine cannot read leaves its conclusion
// unchecked.
func TestTheContractTellsABeeHowACheckIsWritten(t *testing.T) {
	for _, takesFlags := range []bool{true, false} {
		prompt := BuildPromptFor(RoleExploit, takesFlags)
		// The kind is among the kinds of a fact, as the contract lists them.
		if !strings.Contains(prompt, `|`+board.FactKindVerification+`"`) {
			t.Errorf("the contract lists the kind %q among the kinds of a fact (flags=%v): %q", board.FactKindVerification, takesFlags, prompt)
		}
		// The two words, written as a model is to write them.
		for _, word := range []string{`"` + board.CheckHolds + `"`, `"` + board.CheckRefuted + `"`, board.FactKindVerification + `: a check of a conclusion of another bee`} {
			if !strings.Contains(prompt, word) {
				t.Errorf("the prompt names %q (flags=%v)", word, takesFlags)
			}
		}
	}
}

// The prompt says when a bee is to speak in the room and when it is not.
// Before it said what a message was for (a milestone, a dead end, a request
// for help) and nothing of what makes a message worth the others' reading,
// nor what a bee is to keep to itself: in the real runs bees posted what they
// were about to do, and posted conclusions without the evidence.
func TestThePromptSaysWhenABeeIsToSpeakAndWhenNot(t *testing.T) {
	prompt := BuildSystemPrompt(RoleExploit)
	for _, want := range []string{
		// When to speak.
		"SPEAK WHEN",
		"another bee's message is wrong",
		// When not to.
		"DO NOT SPEAK",
		"what you are about to try",
		// What a message carries.
		"based_on",
		"artifact",
	} {
		if !strings.Contains(prompt, want) {
			t.Errorf("the prompt of a bee does not say %q", want)
		}
	}
	// The same for every role, and on a range that takes no flag.
	for _, role := range []BeeRole{RoleScout, RoleBlitz, RoleExploit, RoleNeuroSym, RolePsychRedTeam, RolePivot} {
		for _, takesFlags := range []bool{true, false} {
			p := BuildPromptFor(role, takesFlags)
			if !strings.Contains(p, "SPEAK WHEN") || !strings.Contains(p, "DO NOT SPEAK") {
				t.Errorf("the prompt of a %s bee (flags=%v) says when to speak and when not", role, takesFlags)
			}
		}
	}
}
