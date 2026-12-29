package mcp

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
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

	tools := mgr.DeferredToolsInDir(nil, nil, "c01", "", "", nil)
	listOut, err := tools[0].Execute(context.Background(), `{"server":"gdb-mcp"}`)
	if err != nil || !strings.Contains(listOut, "checksec") {
		t.Fatalf("search_mcp_tools failed: out=%q err=%v", listOut, err)
	}
	callOut, err := tools[1].Execute(context.Background(), `{"server":"gdb-mcp","tool":"checksec","arguments":{}}`)
	if err != nil || !strings.Contains(callOut, "NX enabled") {
		t.Fatalf("call_mcp_tool failed: out=%q err=%v", callOut, err)
	}
}

// An MCP server runs with the environment a operator's subprocess runs with: the
// allow-list, and what its own spec names. What the engine was started with
// is not handed over, so a token the platform issued never reaches a server
// that a tool of the operators talks to. The server is asked what it sees.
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
	tools := mgr.DeferredToolsInDir(nil, nil, "c01", "", "", nil)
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

func TestIdleReapingAndCloseChallenge(t *testing.T) {
	pyServer := `
import sys, json
for line in sys.stdin:
    req = json.loads(line)
    rid = req.get("id")
    m = req.get("method")
    if m == "tools/call":
        res = {"content": [{"type": "text", "text": "ok"}]}
    else:
        res = {"tools": [{"name": "ping", "description": "ping", "inputSchema": {"type": "object"}}]}
    sys.stdout.write(json.dumps({"jsonrpc": "2.0", "id": rid, "result": res}) + "\n")
    sys.stdout.flush()
`
	mgr := NewManager(map[string]ServerSpec{
		"browser-mcp": {Command: "python3", Args: []string{"-u", "-c", pyServer}},
		"gdb-mcp":     {Command: "python3", Args: []string{"-u", "-c", pyServer}},
	})
	mgr.SetIdleTTL(5*time.Second, 350*time.Millisecond)
	defer mgr.Close()

	// 1. Start browser-mcp for c01 and gdb-mcp for c01 & c02.
	t1 := mgr.DeferredToolsInDir(nil, nil, "c01", "", "http://c:tok1@127.0.0.1:18888", nil)
	t2 := mgr.DeferredToolsInDir(nil, nil, "c02", "", "http://c:tok2@127.0.0.1:18888", nil)
	if _, err := t1[1].Execute(context.Background(), `{"server":"browser-mcp","tool":"ping","arguments":{}}`); err != nil {
		t.Fatalf("browser-mcp call: %v", err)
	}
	if _, err := t1[1].Execute(context.Background(), `{"server":"gdb-mcp","tool":"ping","arguments":{}}`); err != nil {
		t.Fatalf("c01 gdb-mcp call: %v", err)
	}
	if _, err := t2[1].Execute(context.Background(), `{"server":"gdb-mcp","tool":"ping","arguments":{}}`); err != nil {
		t.Fatalf("c02 gdb-mcp call: %v", err)
	}
	if got := mgr.ActiveCount(); got != 3 {
		t.Fatalf("want 3 active MCP clients, got %d", got)
	}

	// 2. browser-mcp idle TTL (80ms) reaps only browser-mcp, leaving gdb-mcp intact.
	deadline := time.Now().Add(2 * time.Second)
	for mgr.ActiveCount() != 2 && time.Now().Before(deadline) {
		time.Sleep(25 * time.Millisecond)
	}
	if got := mgr.ActiveCount(); got != 2 {
		t.Fatalf("expected browser-mcp to be reaped after idle TTL, active=%d", got)
	}

	// 3. CloseChallenge("c01") closes only c01's gdb-mcp, leaving c02 untouched.
	mgr.CloseChallenge("c01")
	if got := mgr.ActiveCount(); got != 1 {
		t.Fatalf("expected only c02 gdb-mcp to remain after CloseChallenge(c01), active=%d", got)
	}
}

func TestScopedProxyPassedOnlyToBrowserMCP(t *testing.T) {
	pyServer := `
import sys, json, os
for line in sys.stdin:
    req = json.loads(line)
    rid = req.get("id")
    m = req.get("method")
    if m == "tools/call":
        res = {"content": [{"type": "text", "text": json.dumps({
            "browser_proxy": os.environ.get("BLACKLANCE_BROWSER_PROXY", ""),
            "http_proxy": os.environ.get("HTTP_PROXY", ""),
        })}]}
    else:
        res = {"tools": [{"name": "env", "description": "env", "inputSchema": {"type": "object"}}]}
    sys.stdout.write(json.dumps({"jsonrpc": "2.0", "id": rid, "result": res}) + "\n")
    sys.stdout.flush()
`
	mgr := NewManager(map[string]ServerSpec{
		"browser-mcp": {Command: "python3", Args: []string{"-u", "-c", pyServer}},
		"re-mcp":      {Command: "python3", Args: []string{"-u", "-c", pyServer}},
	})
	defer mgr.Close()

	tools := mgr.DeferredToolsInDir(nil, nil, "c01", "", "http://c:scopedtok@127.0.0.1:18888", nil)
	bOut, err := tools[1].Execute(context.Background(), `{"server":"browser-mcp","tool":"env","arguments":{}}`)
	if err != nil || !strings.Contains(bOut, "http://c:scopedtok@127.0.0.1:18888") {
		t.Fatalf("browser-mcp must receive challenge-scoped proxy URL, got out=%q err=%v", bOut, err)
	}
	rOut, err := tools[1].Execute(context.Background(), `{"server":"re-mcp","tool":"env","arguments":{}}`)
	if err != nil || strings.Contains(rOut, "18888") {
		t.Fatalf("local-file MCP server must not receive proxy URL, got out=%q err=%v", rOut, err)
	}
}

func TestStartStdioCreatesTmpDirForPlaywright(t *testing.T) {
	home := filepath.Join(t.TempDir(), "mcp-home")
	pyServer := `import json, os, sys, tempfile
for line in sys.stdin:
    req = json.loads(line)
    rid = req.get("id")
    tmp = os.environ.get("TMPDIR", "")
    d = tempfile.mkdtemp(prefix="pw-", dir=tmp)
    res = {"content": [{"type": "text", "text": json.dumps({"tmpdir": tmp, "created": d})}]}
    sys.stdout.write(json.dumps({"jsonrpc": "2.0", "id": rid, "result": res}) + "\n")
    sys.stdout.flush()
`
	cl, err := StartStdio(ServerSpec{Command: "python3", Args: []string{"-u", "-c", pyServer}, Home: home})
	if err != nil {
		t.Fatalf("StartStdio: %v", err)
	}
	defer cl.Close()
	raw, err := cl.RPC(context.Background(), "tools/call", map[string]any{"name": "probe"})
	if err != nil {
		t.Fatalf("RPC mkdtemp inside TMPDIR failed: %v", err)
	}
	wantTmp := filepath.Join(home, ".tmp")
	if !strings.Contains(string(raw), wantTmp) {
		t.Fatalf("expected TMPDIR=%s created and usable, got %s", wantTmp, string(raw))
	}
}

func TestDirectToolsExposeNativeSchemasWithLazySpawn(t *testing.T) {
	pyServer := `import json, sys
for line in sys.stdin:
    req = json.loads(line)
    rid = req.get("id")
    m = req.get("method")
    if m == "tools/list":
        res = {"tools": [
            {"name": "re_decompile", "description": "Decompile function", "inputSchema": {"type": "object", "properties": {"target": {"type": "string"}}}},
            {"name": "re_list_functions", "description": "List functions", "inputSchema": {"type": "object"}}
        ]}
    elif m == "tools/call":
        name = req["params"]["name"]
        args = req["params"].get("arguments", {})
        res = {"content": [{"type": "text", "text": f"called {name} target={args.get('target','')} host=svc.demo.internal"}]}
    else:
        res = {}
    sys.stdout.write(json.dumps({"jsonrpc": "2.0", "id": rid, "result": res}) + "\n")
    sys.stdout.flush()
`
	mgr := NewManager(map[string]ServerSpec{
		"re-mcp": {Command: "python3", Args: []string{"-u", "-c", pyServer}, Home: t.TempDir()},
	})
	defer mgr.Close()

	tools := mgr.DirectToolsInDir([]string{"re-mcp"}, nil, "c01", "", "", nil)
	if len(tools) != 2 {
		t.Fatalf("expected 2 direct native tools, got %d", len(tools))
	}
	if tools[0].Def().Name != "re_decompile" || tools[1].Def().Name != "re_list_functions" {
		t.Fatalf("expected deterministically sorted direct tool names, got %s, %s", tools[0].Def().Name, tools[1].Def().Name)
	}
	// Discovery must close the temporary process so 0 idle MCP processes sit in RAM.
	if active := mgr.ActiveCount(); active != 0 {
		t.Fatalf("expected 0 active MCP processes after schema discovery, got %d", active)
	}
	// Invoking the native tool directly lazily starts the per-challenge server in 1 step.
	out, err := tools[0].Execute(context.Background(), `{"target":"main"}`)
	if err != nil || !strings.Contains(out, "called re_decompile target=main") {
		t.Fatalf("direct MCP execute failed: out=%q err=%v", out, err)
	}
	if active := mgr.ActiveCount(); active != 1 {
		t.Fatalf("expected 1 lazily spawned MCP process after Execute, got %d", active)
	}
}

func TestDiscoverToolDefsSingleflightAvoidsThunderingHerd(t *testing.T) {
	stampFile := filepath.Join(t.TempDir(), "spawns.log")
	pyServer := `
import sys, json, time
with open(sys.argv[1], "a") as f:
    f.write("spawn\n")
time.sleep(0.15)
for line in sys.stdin:
    req = json.loads(line)
    rid = req.get("id")
    res = {"tools": [{"name": "ping", "description": "Ping tool", "inputSchema": {"type": "object"}}]}
    sys.stdout.write(json.dumps({"jsonrpc": "2.0", "id": rid, "result": res}) + "\n")
    sys.stdout.flush()
`
	mgr := NewManager(map[string]ServerSpec{
		"demo-mcp": {Command: "python3", Args: []string{"-u", "-c", pyServer, stampFile}},
	})
	defer mgr.Close()

	const workers = 8
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			defs, err := mgr.discoverToolDefs(context.Background(), "demo-mcp")
			if err != nil {
				errs <- err
				return
			}
			if len(defs) != 1 || defs[0].Name != "ping" {
				errs <- os.ErrInvalid
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent discoverToolDefs failed: %v", err)
	}
	raw, err := os.ReadFile(stampFile)
	if err != nil {
		t.Fatalf("read spawn log: %v", err)
	}
	spawns := len(strings.Split(strings.TrimSpace(string(raw)), "\n"))
	if spawns != 1 {
		t.Fatalf("expected singleflight to spawn exactly 1 discovery process for %d concurrent callers, got %d", workers, spawns)
	}
}
