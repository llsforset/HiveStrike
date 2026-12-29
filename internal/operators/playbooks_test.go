package operators

import (
	"strings"
	"testing"

	"github.com/llsforset/blacklance/internal/board"
)

func TestBuildDynamicTacticalCardsAttachesMatchingPlaybooks(t *testing.T) {
	ch := board.Challenge{
		ID:              "mix-01",
		Title:           "Gateway & Signed Token Validator",
		Description:     "HTTP gateway validates auth cookies via libauth.so ELF helper.",
		Track:           board.TrackWeb,
		HintUnlocked:    true,
		TargetEndpoints: []string{"http://10.0.0.5:8080"},
	}
	facts := []board.Fact{
		{Kind: "cred", Title: "SSH backup user", Summary: "admin password recovered for 172.18.0.4"},
	}
	cards := BuildDynamicTacticalCards(ch, facts, board.Signal{}, "Exploit gateway and pivot internally", 3)
	for _, want := range []string{
		"OFFICIAL PLATFORM HINT BREAKTHROUGH",
		"WEB & APP EXPLOITATION",
		"BINARY, CRYPTO & SOURCE RE",
		"INTRANET LATERAL & FOOTHOLD PERSISTENCE",
	} {
		if !strings.Contains(cards, want) {
			t.Fatalf("missing expected dynamic card %q in:\n%s", want, cards)
		}
	}
}

func TestBuildDynamicTacticalCardsSkippedForNonSecurityOfficeTasks(t *testing.T) {
	for _, kind := range []board.TaskKind{board.TaskWorkflow, board.TaskWorkbench, board.TaskKind("spreadsheet")} {
		ch := board.Challenge{
			ID:          "office-" + string(kind),
			Title:       "Monthly SQL & Login Activity Report",
			Description: "Summarize login counts and sql export tables from api/ logs into monthly.xlsx",
			TaskKind:    kind,
		}
		if got := BuildDynamicTacticalCards(ch, nil, board.Signal{}, "Generate monthly.xlsx", 0); got != "" {
			t.Fatalf("kind %q should never receive offensive tactical cards, got:\n%s", kind, got)
		}
	}
}

func TestBuildDynamicTacticalCardsIncludesSourceDisclosurePivot(t *testing.T) {
	ch := board.Challenge{
		ID: "src-01", Title: "Feedback App", Track: board.TrackWeb,
		TargetEndpoints: []string{"http://10.0.1.5:80/"},
	}
	plain := BuildDynamicTacticalCards(ch, nil, board.Signal{}, "inspect routes", 1)
	if strings.Contains(plain, "SOURCE DISCLOSURE / WHITE-BOX PIVOT") {
		t.Fatalf("plain web target without source cue must not include source pivot card")
	}
	withSrc := BuildDynamicTacticalCards(ch, []board.Fact{
		{Kind: "vuln", Title: "index.php /?source exposes full PHP source"},
	}, board.Signal{}, "audit app", 1)
	if !strings.Contains(withSrc, "SOURCE DISCLOSURE / WHITE-BOX PIVOT") || !strings.Contains(withSrc, "ast-audit-mcp") {
		t.Fatalf("source disclosure fact should attach white-box ast-audit-mcp pivot card:\n%s", withSrc)
	}
}
