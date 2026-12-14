#!/usr/bin/env python3
"""Route and sink indexing. Skips vendor, tests, and dependency trees."""
import json
import re
import sys
from pathlib import Path

CODE_EXTS = {".py", ".go", ".java", ".js", ".ts", ".php", ".c", ".cpp", ".rb"}
BLOCKED = {".git", "node_modules", "vendor", "dist", "test", "tests", "__pycache__"}
ROUTE_PATTERNS = [
    re.compile(r"@\w+\.(route|get|post|put|delete|patch)\s*\("),
    re.compile(r"@(RequestMapping|GetMapping|PostMapping|PutMapping|DeleteMapping)\s*\("),
    re.compile(r"\b(router|mux|r|app|e)\.(GET|POST|PUT|DELETE|HandleFunc|Handle|get|post|use)\s*\("),
]
SINK_PATTERNS = {
    "command_exec": re.compile(r"\b(os\.system|subprocess\.(Popen|run|check_output)|Runtime\.getRuntime\(\)\.exec|ProcessBuilder|exec\.Command|shell_exec|passthru|system\()"),
    "sql_raw": re.compile(r"\b(execute|raw|query|prepare)\s*\(.*(\+|%s|\$\{|format\()"),
    "deserialization": re.compile(r"\b(pickle\.loads|yaml\.load\(|ObjectInputStream|unserialize\(|JSON\.parseObject)"),
    "file_path": re.compile(r"\b(open\(|os\.Open|ioutil\.ReadFile|Files\.read|send_file|file_get_contents)"),
    "ssrf_http": re.compile(r"\b(requests\.(get|post)|urllib\.request|http\.Get|fetch\(|curl_exec)"),
    "template_eval": re.compile(r"\b(render_template_string|eval\(|exec\(|ScriptEngineManager|SpelExpressionParser)"),
}


def iter_code_files(root: Path):
    for p in root.rglob("*"):
        if p.is_file() and p.suffix.lower() in CODE_EXTS and not (set(p.parts) & BLOCKED):
            yield p


def tool_find_routes(args: dict) -> dict:
    root = Path(args["repo_dir"])
    if not root.exists():
        return {"error": f"path not found: {root}"}
    hits = []
    for f in iter_code_files(root):
        try:
            lines = f.read_text(errors="ignore").splitlines()
        except Exception:
            continue
        for idx, line in enumerate(lines, 1):
            if any(p.search(line) for p in ROUTE_PATTERNS):
                hits.append({"file": str(f.relative_to(root)), "lineno": idx, "line": line.strip()[:160]})
                if len(hits) >= 120:
                    return {"routes": hits, "truncated": True}
    return {"routes": hits, "truncated": False}


def tool_scan_sinks(args: dict) -> dict:
    root = Path(args["repo_dir"])
    if not root.exists():
        return {"error": f"path not found: {root}"}
    hits = []
    for f in iter_code_files(root):
        try:
            lines = f.read_text(errors="ignore").splitlines()
        except Exception:
            continue
        for idx, line in enumerate(lines, 1):
            for cat, pat in SINK_PATTERNS.items():
                if pat.search(line):
                    hits.append({"category": cat, "file": str(f.relative_to(root)), "lineno": idx, "line": line.strip()[:180]})
                    if len(hits) >= 150:
                        return {"sinks": hits, "truncated": True}
    return {"sinks": hits, "truncated": False}


def tool_trace_symbol(args: dict) -> dict:
    root = Path(args["repo_dir"])
    sym = args["symbol"]
    if not re.match(r"^[A-Za-z0-9_.-]+$", sym):
        return {"error": "invalid symbol"}
    pat = re.compile(r"\b" + re.escape(sym) + r"\b")
    refs = []
    for f in iter_code_files(root):
        try:
            lines = f.read_text(errors="ignore").splitlines()
        except Exception:
            continue
        for idx, line in enumerate(lines, 1):
            if pat.search(line):
                refs.append({"file": str(f.relative_to(root)), "lineno": idx, "line": line.strip()[:180]})
                if len(refs) >= 80:
                    return {"symbol": sym, "refs": refs, "truncated": True}
    return {"symbol": sym, "refs": refs, "truncated": False}


TOOLS = [
    {"name": "find_routes", "description": "List HTTP handler declarations.", "inputSchema": {"type": "object", "properties": {"repo_dir": {"type": "string"}}, "required": ["repo_dir"]}},
    {"name": "scan_sinks", "description": "Locate command, SQL, deserialization, file, SSRF, and eval sinks.", "inputSchema": {"type": "object", "properties": {"repo_dir": {"type": "string"}}, "required": ["repo_dir"]}},
    {"name": "trace_symbol", "description": "Find references to a symbol.", "inputSchema": {"type": "object", "properties": {"repo_dir": {"type": "string"}, "symbol": {"type": "string"}}, "required": ["repo_dir", "symbol"]}},
]
HANDLERS = {"find_routes": tool_find_routes, "scan_sinks": tool_scan_sinks, "trace_symbol": tool_trace_symbol}


def reply(rid, result=None, error=None):
    msg = {"jsonrpc": "2.0", "id": rid}
    if error is not None:
        msg["error"] = error
    else:
        msg["result"] = result
    sys.stdout.write(json.dumps(msg) + "\n")
    sys.stdout.flush()


def main():
    for raw in sys.stdin:
        raw = raw.strip()
        if not raw:
            continue
        try:
            req = json.loads(raw)
        except Exception as exc:
            reply(None, error={"code": -32700, "message": str(exc)})
            continue
        rid = req.get("id")
        params = req.get("params") or {}
        try:
            if req.get("method") == "tools/list":
                reply(rid, {"tools": TOOLS})
            elif req.get("method") == "tools/call":
                fn = HANDLERS.get(params.get("name"))
                if not fn:
                    reply(rid, error={"code": -32601, "message": "unknown tool"})
                    continue
                out = fn(params.get("arguments") or {})
                reply(rid, {"content": [{"type": "text", "text": json.dumps(out, ensure_ascii=False)}]})
            else:
                reply(rid, {})
        except Exception as exc:
            reply(rid, error={"code": -32000, "message": str(exc)})


if __name__ == "__main__":
    main()
