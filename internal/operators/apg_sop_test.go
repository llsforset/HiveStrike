package operators

import (
	"strings"
	"testing"

	"github.com/llsforset/blacklance/internal/board"
)

func TestWebAPGChecklistTargetsWebOnlyAndUnifiesLazyMCPs(t *testing.T) {
	webCh := board.Challenge{
		ID:              "web1",
		Track:           board.TrackWeb,
		TargetEndpoints: []string{"http://10.0.0.12:8080"},
	}
	sop := WebAPGChecklist(webCh, nil)
	for _, want := range []string{"browser_recon_snapshot", ".web_surface.json", "py_repl", "secondary", "127.0.0.1"} {
		if !strings.Contains(sop, want) {
			t.Fatalf("WebAPGChecklist missing %q:\n%s", want, sop)
		}
	}

	// Port-inferred Web challenge before track classification also gets the checklist.
	unknownTrackHTTP := board.Challenge{
		ID:              "http2368",
		TargetEndpoints: []string{"10.0.0.15:2368"},
	}
	if WebAPGChecklist(unknownTrackHTTP, nil) == "" {
		t.Fatalf("expected port :2368 challenge to receive Web APG checklist")
	}

	// Pure binary/non-HTTP challenge receives zero Web SOP injection.
	binCh := board.Challenge{
		ID:              "pwn1",
		Track:           board.TrackBinary,
		TargetEndpoints: []string{"10.0.0.20:9999"},
	}
	if got := WebAPGChecklist(binCh, nil); got != "" {
		t.Fatalf("expected empty WebAPGChecklist for binary challenge, got:\n%s", got)
	}

	// Verify solver roles share the unified lazy MCP server list.
	for _, role := range []OperatorRole{RoleBlitz, RoleExploit, RoleNeuroSym, RolePivot} {
		servers := strings.Join(RoleRegistry[role].MCPServers, ",")
		for _, wantMCP := range []string{"ast-audit-mcp", "browser-mcp", "gdb-mcp", "re-mcp"} {
			if !strings.Contains(servers, wantMCP) {
				t.Fatalf("role %s missing lazy MCP %s (got %v)", role, wantMCP, RoleRegistry[role].MCPServers)
			}
		}
	}
}
