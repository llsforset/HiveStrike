package operators

import (
	"strings"
	"testing"
)

func TestAOperatorIsToldWhatABountyIsAndHowToWriteOne(t *testing.T) {
	for _, role := range []OperatorRole{RoleScout, RoleBlitz, RoleExploit, RoleNeuroSym, RolePsychRedTeam, RolePivot} {
		p := BuildSystemPrompt(role)
		if !strings.Contains(p, `"kind":"attack_surface|vuln_lead|credential|shell_session|internal_net|binary_sample|source_repo|ai_agent_target|bounty"`) {
			t.Fatalf("the report contract of a %s operator does not offer the kind bounty", role)
		}
		for _, want := range []string{"bounty: a lead you suspect and could not prove yourself", `{"role":"exploit|neuro_sym|psych_redteam|pivot"}`, "the evidence it rests on as artifact_id"} {
			if !strings.Contains(p, want) {
				t.Fatalf("the prompt of a %s operator does not say %q", role, want)
			}
		}
	}
}
