#!/usr/bin/env python3
"""Structured binary inspection over stdio JSON-RPC."""
import hashlib
import json
import os
import re
import shutil
import subprocess
import sys
from pathlib import Path

CACHE_DIR = Path(os.environ.get("BLACKLANCE_DATA_DIR", "/tmp/blacklance")) / "bin_cache"
CACHE_DIR.mkdir(parents=True, exist_ok=True)


def de_bruijn(length: int) -> str:
    alphabet = "abcdefghijklmnopqrstuvwxyz"
    k = len(alphabet)
    n = 4
    a = [0] * (k * n)
    seq = []

    def db(t: int, p: int):
        if len(seq) >= length:
            return
        if t > n:
            if n % p == 0:
                seq.extend(a[1 : p + 1])
        else:
            a[t] = a[t - p]
            db(t + 1, p)
            for j in range(a[t - p] + 1, k):
                a[t] = j
                db(t + 1, t)

    db(1, 1)
    return "".join(alphabet[i] for i in seq[:length])


def run_cmd(argv: list[str], timeout: int = 30) -> tuple[int, str]:
    try:
        p = subprocess.run(argv, capture_output=True, text=True, timeout=timeout)
        return p.returncode, (p.stdout + "\n" + p.stderr).strip()
    except Exception as exc:
        return -1, f"exec_error: {exc}"


def sha256_file(path: Path) -> str:
    h = hashlib.sha256()
    with path.open("rb") as f:
        for chunk in iter(lambda: f.read(65536), b""):
            h.update(chunk)
    return h.hexdigest()


def tool_inspect_binary(args: dict) -> dict:
    p = Path(args["path"])
    if not p.is_file():
        return {"error": f"file not found: {p}"}
    digest = sha256_file(p)
    cache_file = CACHE_DIR / f"inspect_{digest}.json"
    if cache_file.exists():
        return json.loads(cache_file.read_text())
    _, file_info = run_cmd(["file", str(p)])
    mitigations = ""
    if shutil.which("checksec"):
        _, mitigations = run_cmd(["checksec", "--file=" + str(p)])
    elif shutil.which("readelf"):
        _, mitigations = run_cmd(["readelf", "-lW", str(p)])
    syms = ""
    if shutil.which("nm"):
        _, syms = run_cmd(["nm", "-C", "--defined-only", str(p)])
    result = {
        "sha256": digest,
        "file": file_info,
        "mitigations": mitigations[:3000],
        "symbols_head": syms.splitlines()[:80],
    }
    cache_file.write_text(json.dumps(result, ensure_ascii=False))
    return result


def tool_disasm_function(args: dict) -> dict:
    p = Path(args["path"])
    func = args["function"]
    if not re.match(r"^[A-Za-z0-9_@.$]+$", func):
        return {"error": "invalid function identifier"}
    if not p.is_file():
        return {"error": f"file not found: {p}"}
    gdb_bin = shutil.which("gdb-multiarch") or shutil.which("gdb")
    if gdb_bin:
        rc, out = run_cmd([gdb_bin, "-batch", "-ex", f"disassemble {func}", str(p)], timeout=20)
        return {"rc": rc, "disasm": out[:8000]}
    objdump_bin = shutil.which("x86_64-linux-gnu-objdump") or shutil.which("objdump")
    if objdump_bin:
        rc, out = run_cmd([objdump_bin, "-d", "-M", "intel", str(p)], timeout=20)
        return {"rc": rc, "disasm": out[:8000]}
    return {"error": "neither gdb nor objdump available"}


def tool_gdb_run_snapshot(args: dict) -> dict:
    p = Path(args["path"])
    if not p.is_file():
        return {"error": f"file not found: {p}"}
    gdb_bin = shutil.which("gdb-multiarch") or shutil.which("gdb")
    if not gdb_bin:
        return {"error": "gdb not installed in container"}
    stdin_hex = args.get("stdin_hex", "")
    bp = str(args.get("breakpoint", "")).strip()
    if bp and not re.match(r"^(\*?0x[0-9a-fA-F]+|[A-Za-z0-9_+.]+)$", bp):
        return {"error": "invalid breakpoint syntax"}
    if bp.startswith("*"):
        bp = bp[1:]
    info = tool_inspect_binary({"path": str(p)}).get("file", "")
    stack_cmd = "x/16wx $sp" if "32-bit" in info else "x/16gx $sp"
    in_path = CACHE_DIR / f"stdin_{os.getpid()}.bin"
    try:
        in_path.write_bytes(bytes.fromhex(stdin_hex) if stdin_hex else b"")
    except ValueError:
        return {"error": "stdin_hex is not valid hex"}
    cmds = ["set pagination off", "set confirm off"]
    if bp:
        cmds.append(f"b *{bp}" if bp.startswith("0x") else f"b {bp}")
    cmds.extend([
        f"run < {in_path}",
        "echo ===REGS===\\n",
        "info registers",
        "echo ===BT===\\n",
        "bt 12",
        "echo ===DISASM===\\n",
        "x/10i $pc",
        "echo ===STACK===\\n",
        stack_cmd,
    ])
    argv = [gdb_bin, "-batch"]
    for c in cmds:
        argv.extend(["-ex", c])
    argv.append(str(p))
    rc, out = run_cmd(argv, timeout=int(args.get("timeout_sec", 15)))
    return {"rc": rc, "snapshot": out[:10000]}


def tool_cyclic_find_offset(args: dict) -> dict:
    length = min(max(int(args.get("length", 256)), 16), 8192)
    pat = de_bruijn(length)
    sub = args.get("subseq", "")
    offset = pat.find(sub) if sub else -1
    return {"length": length, "pattern": pat, "subseq": sub, "offset": offset}


TOOLS = [
    {"name": "inspect_binary", "description": "Cached file type, mitigations, and defined symbols.", "inputSchema": {"type": "object", "properties": {"path": {"type": "string"}}, "required": ["path"]}},
    {"name": "disasm_function", "description": "Disassemble one symbol.", "inputSchema": {"type": "object", "properties": {"path": {"type": "string"}, "function": {"type": "string"}}, "required": ["path", "function"]}},
    {"name": "gdb_run_snapshot", "description": "Run under GDB and return registers, backtrace, disassembly, and stack in one call.", "inputSchema": {"type": "object", "properties": {"path": {"type": "string"}, "stdin_hex": {"type": "string"}, "breakpoint": {"type": "string", "description": "Hex address (e.g. 0x401234 or *0x401234) or symbol name (e.g. main)."}, "timeout_sec": {"type": "integer"}}, "required": ["path"]}},
    {"name": "cyclic_find_offset", "description": "Cyclic pattern and 4-byte subsequence offset.", "inputSchema": {"type": "object", "properties": {"length": {"type": "integer"}, "subseq": {"type": "string"}}}},
]
HANDLERS = {
    "inspect_binary": tool_inspect_binary,
    "disasm_function": tool_disasm_function,
    "gdb_run_snapshot": tool_gdb_run_snapshot,
    "cyclic_find_offset": tool_cyclic_find_offset,
}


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
        method = req.get("method")
        params = req.get("params") or {}
        try:
            if method == "tools/list":
                reply(rid, {"tools": TOOLS})
            elif method == "tools/call":
                fn = HANDLERS.get(params.get("name"))
                if not fn:
                    reply(rid, error={"code": -32601, "message": f"unknown tool {params.get('name')}"})
                    continue
                out = fn(params.get("arguments") or {})
                reply(rid, {"content": [{"type": "text", "text": json.dumps(out, ensure_ascii=False)}]})
            else:
                reply(rid, {})
        except Exception as exc:
            reply(rid, error={"code": -32000, "message": str(exc)})


if __name__ == "__main__":
    main()
