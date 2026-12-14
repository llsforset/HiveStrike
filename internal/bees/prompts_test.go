package bees

import (
	"strings"
	"testing"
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
