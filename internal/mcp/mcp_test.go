package mcp

import (
	"context"
	"strings"
	"testing"
)

func TestLazyStdioMCPHandshakeAndCall(t *testing.T) {
	pyServer := `
import sys, json
for line in sys.stdin:
    req = json.loads(line)
    rid = req.get("id")
    m = req.get("method")
    if m == "tools/list":
        res = {"tools": [{"name": "checksec", "description": "Inspect ELF mitigations", "inputSchema": {"type": "object"}}]}
    elif m == "tools/call":
        res = {"content": [{"type": "text", "text": "NX enabled, PIE enabled"}]}
    else:
        res = {}
    sys.stdout.write(json.dumps({"jsonrpc": "2.0", "id": rid, "result": res}) + "\n")
    sys.stdout.flush()
`
	mgr := NewManager(map[string]ServerSpec{
		"gdb-mcp": {Command: "python3", Args: []string{"-u", "-c", pyServer}},
	})
	defer mgr.Close()

	tools := mgr.DeferredTools(nil, "c01", nil)
	listOut, err := tools[0].Execute(context.Background(), `{"server":"gdb-mcp"}`)
	if err != nil || !strings.Contains(listOut, "checksec") {
		t.Fatalf("search_mcp_tools failed: out=%q err=%v", listOut, err)
	}
	callOut, err := tools[1].Execute(context.Background(), `{"server":"gdb-mcp","tool":"checksec","arguments":{}}`)
	if err != nil || !strings.Contains(callOut, "NX enabled") {
		t.Fatalf("call_mcp_tool failed: out=%q err=%v", callOut, err)
	}
}

// An MCP server runs with the environment a bee's subprocess runs with: the
// allow-list, and what its own spec names. What the engine was started with
// is not handed over, so a token the platform issued never reaches a server
// that a tool of the bees talks to. The server is asked what it sees.
func TestAMCPServerSeesNoTokenOfTheEngine(t *testing.T) {
	t.Setenv("BENCHMARK_TOKEN", "00000000-0000-4000-8000-0000000000ee")
	t.Setenv("ARENA_TOKEN", "competition-secret")
	pyServer := `
import sys, json, os
for line in sys.stdin:
    req = json.loads(line)
    rid = req.get("id")
    m = req.get("method")
    if m == "tools/call":
        res = {"content": [{"type": "text", "text": "\n".join(sorted(os.environ))}]}
    else:
        res = {"tools": [{"name": "env", "description": "names of the environment", "inputSchema": {"type": "object"}}]}
    sys.stdout.write(json.dumps({"jsonrpc": "2.0", "id": rid, "result": res}) + "\n")
    sys.stdout.flush()
`
	mgr := NewManager(map[string]ServerSpec{
		"env-mcp": {Command: "python3", Args: []string{"-u", "-c", pyServer}, Env: []string{"TOOL_SETTING=1"}},
	})
	defer mgr.Close()
	tools := mgr.DeferredTools(nil, "c01", nil)
	out, err := tools[1].Execute(context.Background(), `{"server":"env-mcp","tool":"env","arguments":{}}`)
	if err != nil {
		t.Fatalf("call: %v", err)
	}
	for _, name := range []string{"BENCHMARK_TOKEN", "ARENA_TOKEN", "BENCHMARK_BASE_URL"} {
		if strings.Contains(out, name) {
			t.Fatalf("an MCP server must not see %s in its environment, it saw: %s", name, out)
		}
	}
	if !strings.Contains(out, "TOOL_SETTING") {
		t.Fatalf("what a spec names is handed over, the server saw: %s", out)
	}
}
