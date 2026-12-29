#!/usr/bin/env python3
"""Static binary analysis and pseudo-C decompiler MCP over stdio JSON-RPC.

Uses angr (CFGFast + Decompiler), pyelftools/readelf, radare2 (if present), and
objdump to give operators clean pseudo-C code, function lists, strings/sections, and
exact virtual-address byte reads (jump tables, S-boxes, VM bytecode) without
manually transcribing thousands of lines of raw disassembly.
"""
import hashlib
import json
import os
import re
import shutil
import struct
import subprocess
import sys
import tempfile
from pathlib import Path

CACHE_DIR = Path(os.environ.get("BLACKLANCE_DATA_DIR", "/tmp/blacklance")) / "re_cache"
CACHE_DIR.mkdir(parents=True, exist_ok=True)


def sha256_file(path: Path) -> str:
    h = hashlib.sha256()
    with path.open("rb") as f:
        for chunk in iter(lambda: f.read(65536), b""):
            h.update(chunk)
    return h.hexdigest()


def run_cmd(argv: list[str], timeout: int = 30) -> tuple[int, str]:
    try:
        p = subprocess.run(argv, capture_output=True, text=True, timeout=timeout)
        return p.returncode, (p.stdout + "\n" + p.stderr).strip()
    except Exception as exc:
        return -1, f"exec_error: {exc}"


def tool_re_list_functions(args: dict) -> dict:
    raw_path = args.get("path") or args.get("file") or ""
    p = Path(raw_path)
    if not p.is_file():
        return {"error": f"file not found: {p}"}
    limit = min(max(int(args.get("limit", 80)), 1), 200)
    digest = sha256_file(p)
    cache = CACHE_DIR / f"funcs_{digest}.json"
    if cache.exists():
        data = json.loads(cache.read_text())
        data["functions"] = data["functions"][:limit]
        return data

    _, file_info = run_cmd(["file", str(p)], timeout=10)
    funcs = []
    engine = "angr"
    try:
        import logging, angr
        for name in ("angr", "cle", "pyvex", "claripy"):
            logging.getLogger(name).setLevel(logging.ERROR)

        proj = angr.Project(str(p), auto_load_libs=False)
        cfg = proj.analyses.CFGFast(normalize=True)
        for addr, f in sorted(cfg.kb.functions.items()):
            if f.is_plt or f.is_simprocedure:
                continue
            funcs.append({"addr": hex(addr), "name": f.name, "size": f.size})
        entry = hex(proj.entry)
        arch = proj.arch.name
    except Exception as exc:
        engine = f"fallback({exc})"
        entry = ""
        arch = ""
        if shutil.which("nm"):
            _, out = run_cmd(["nm", "-C", "--defined-only", str(p)], timeout=15)
            for line in out.splitlines():
                parts = line.split(None, 2)
                if len(parts) == 3 and parts[1] in ("T", "t"):
                    funcs.append({"addr": "0x" + parts[0], "name": parts[2], "size": 0})
        if not funcs and shutil.which("r2"):
            _, out = run_cmd(["r2", "-q", "-c", "aaa; afl", str(p)], timeout=25)
            for line in out.splitlines():
                parts = line.split()
                if len(parts) >= 4 and parts[0].startswith("0x"):
                    funcs.append({"addr": parts[0], "name": parts[-1], "size": int(parts[2]) if parts[2].isdigit() else 0})

    data = {
        "sha256": digest,
        "file": file_info,
        "arch": arch,
        "entry": entry,
        "engine": engine,
        "total_functions": len(funcs),
        "functions": funcs,
    }
    try:
        cache.write_text(json.dumps(data, ensure_ascii=False))
    except Exception:
        pass
    data["functions"] = funcs[:limit]
    return data


def _decompile_angr_subproc(path: str, target: str, timeout: int) -> tuple[bool, str]:
    script = r"""
import logging, sys, angr
for name in ("angr", "cle", "pyvex", "claripy"):
    logging.getLogger(name).setLevel(logging.ERROR)
path, target = sys.argv[1], sys.argv[2]
proj = angr.Project(path, auto_load_libs=False)
cfg = proj.analyses.CFGFast(normalize=True)
func = None
if target.lower().startswith("0x"):
    addr = int(target, 16)
    func = cfg.kb.functions.get(addr)
    if func is None:
        base = proj.loader.main_object.mapped_base
        func = cfg.kb.functions.get(base + addr)
else:
    for f in cfg.kb.functions.values():
        if f.name == target:
            func = f
            break
if func is None:
    print("ERROR: function not found: " + target)
    sys.exit(2)
dec = proj.analyses.Decompiler(func, cfg=cfg.model)
if dec.codegen is None or not dec.codegen.text:
    print("ERROR: empty decompiler output")
    sys.exit(3)
print(f"// {func.name} @ {hex(func.addr)} (size={func.size})\n")
print(dec.codegen.text)
"""
    try:
        p = subprocess.run([sys.executable, "-c", script, path, target], capture_output=True, text=True, timeout=timeout)
        if p.returncode == 0:
            return True, p.stdout.strip()
        return False, (p.stdout + "\n" + p.stderr).strip()
    except Exception as exc:
        return False, f"exec_error: {exc}"


def _find_r2_sleighhome() -> str:
    for base in (
        "/usr/lib/radare2",
        "/usr/local/lib/radare2",
        "/usr/lib/x86_64-linux-gnu/radare2",
        "/usr/lib/aarch64-linux-gnu/radare2",
    ):
        p = Path(base)
        if not p.is_dir():
            continue
        for cand in sorted(p.glob("*/r2ghidra_sleigh"), reverse=True):
            if cand.is_dir():
                return str(cand)
    return ""


def _decompile_r2ghidra(path: str, target: str, timeout: int) -> tuple[bool, str]:
    if not shutil.which("r2"):
        return False, "r2_unavailable"
    sleigh = _find_r2_sleighhome()
    if not sleigh:
        return False, "r2ghidra_unavailable"
    # Normalize angr PIE base (0x400000) to file offset when seeking in r2.
    seek_targets = [target]
    if target.lower().startswith("0x"):
        val = int(target, 16)
        if val >= 0x400000:
            seek_targets.append(hex(val - 0x400000))
    for st in seek_targets:
        cmd = [
            "r2", "-q", "-2",
            "-e", "scr.color=0",
            "-e", f"r2ghidra.sleighhome={sleigh}",
            "-c", f"aaa; s {st}; af; pdg",
            path,
        ]
        rc, out = run_cmd(cmd, timeout=min(timeout, 60))
        cleaned = out.strip()
        if rc == 0 and cleaned and "Cannot find function" not in cleaned and "Unknown command" not in cleaned and len(cleaned) >= 24:
            return True, cleaned
    return False, f"r2ghidra_no_output_for_{target}"


def tool_re_decompile(args: dict) -> dict:
    raw_path = args.get("path") or args.get("file") or ""
    p = Path(raw_path)
    if not p.is_file():
        return {"error": f"file not found: {p}"}
    target = str(args.get("target") or args.get("function") or args.get("function_addr") or args.get("addr") or "").strip()
    if not re.match(r"^(0x[0-9a-fA-F]+|[A-Za-z0-9_@.$]+)$", target):
        return {"error": "invalid target function name or hex address"}
    engine_pref = str(args.get("engine") or "auto").lower().strip()
    timeout = min(max(int(args.get("timeout_sec", 45)), 10), 120)
    digest = sha256_file(p)
    safe_t = re.sub(r"[^A-Za-z0-9_]", "_", target)

    # Primary engine (when installed): r2ghidra (native C++ Ghidra decompiler, cached per binary+target).
    ghidra_err = ""
    g_cache = CACHE_DIR / f"r2g_{digest}_{safe_t}.txt"
    if engine_pref in ("auto", "ghidra", "r2ghidra"):
        if g_cache.is_file():
            return {"engine": "r2ghidra-cached", "target": target, "code": g_cache.read_text()[:14000]}
        g_ok, g_out = _decompile_r2ghidra(str(p), target, timeout)
        if g_ok:
            try:
                g_cache.write_text(g_out)
            except Exception:
                pass
            return {"engine": "r2ghidra", "target": target, "code": g_out[:14000]}
        if g_out not in ("r2_unavailable", "r2ghidra_unavailable"):
            ghidra_err = g_out[:300]

    cache = CACHE_DIR / f"dec_{digest}_{safe_t}.txt"
    if engine_pref in ("auto", "angr") and cache.exists():
        return {"engine": "angr-cached", "target": target, "code": cache.read_text()[:14000]}

    ok, out = (False, "skipped")
    if engine_pref in ("auto", "angr"):
        ok, out = _decompile_angr_subproc(str(p), target, timeout)
        if ok:
            try:
                cache.write_text(out)
            except Exception:
                pass
            return {"engine": "angr", "target": target, "code": out[:14000]}

    # Fallback 1: radare2 pdc pseudo-C
    if shutil.which("r2"):
        r2cmd = f"aaa; s {target}; pdc"
        rc2, out2 = run_cmd(["r2", "-q", "-c", r2cmd, str(p)], timeout=25)
        if rc2 == 0 and out2.strip():
            res = {"engine": "r2-pdc", "target": target, "angr_error": out[:400], "code": out2[:14000]}
            if ghidra_err:
                res["ghidra_error"] = ghidra_err
            return res

    # Fallback 2: multiarch / cross-arch objdump disassembly around address/symbol
    objdump_bin = shutil.which("x86_64-linux-gnu-objdump") or shutil.which("objdump")
    if objdump_bin:
        # Use Intel syntax for x86/x86-64 binaries only; keep default for ARM/MIPS/other.
        _, fdesc = run_cmd(["file", "-b", str(p)], timeout=5)
        is_x86 = ("x86-64" in fdesc) or ("80386" in fdesc) or ("Intel" in fdesc)
        if not is_x86 and shutil.which("objdump"):
            objdump_bin = shutil.which("objdump")
        flags = ["-d", "-M", "intel"] if is_x86 else ["-d"]
        if target.lower().startswith("0x"):
            addr = int(target, 16)
            rc3, out3 = run_cmd([objdump_bin, *flags, f"--start-address={hex(addr)}", f"--stop-address={hex(addr + 0x400)}", str(p)], timeout=15)
        else:
            rc3, out3 = run_cmd([objdump_bin, *flags, f"--disassemble={target}", str(p)], timeout=15)
        if rc3 == 0 and out3.strip():
            res = {"engine": f"{Path(objdump_bin).name}-fallback", "target": target, "angr_error": out[:400], "code": out3[:14000]}
            if ghidra_err:
                res["ghidra_error"] = ghidra_err
            return res

    return {"error": f"decompilation failed: {out[:1200]}"}


def tool_re_read_bytes(args: dict) -> dict:
    raw_path = args.get("path") or args.get("file") or ""
    p = Path(raw_path)
    if not p.is_file():
        return {"error": f"file not found: {p}"}
    vaddr_str = str(args.get("vaddr") or args.get("offset") or args.get("addr") or "").strip()
    if not re.match(r"^(0x)?[0-9a-fA-F]+$", vaddr_str):
        return {"error": "vaddr must be hex (e.g. 0x2004)"}
    vaddr = int(vaddr_str, 16)
    length = min(max(int(args.get("length", args.get("size", 64))), 1), 4096)

    data = b""
    source = "elf-vaddr"
    try:
        from elftools.elf.elffile import ELFFile

        with p.open("rb") as f:
            elf = ELFFile(f)
            segs = [s for s in elf.iter_segments() if s["p_type"] == "PT_LOAD"]
            # Try exact vaddr, and if PIE angr-rebased (0x400000), try subtracting 0x400000.
            candidates = [vaddr]
            if vaddr >= 0x400000 and elf.header["e_type"] == "ET_DYN":
                candidates.append(vaddr - 0x400000)
            for cand in candidates:
                for seg in segs:
                    start = seg["p_vaddr"]
                    end = start + seg["p_filesz"]
                    if start <= cand < end:
                        off = seg["p_offset"] + (cand - start)
                        f.seek(off)
                        data = f.read(min(length, end - cand))
                        break
                if data:
                    break
    except Exception:
        pass

    if not data:
        source = "file-offset"
        with p.open("rb") as f:
            f.seek(vaddr)
            data = f.read(length)

    u32_le = [struct.unpack_from("<I", data, i)[0] for i in range(0, len(data) - (len(data) % 4), 4)]
    i32_le = [struct.unpack_from("<i", data, i)[0] for i in range(0, len(data) - (len(data) % 4), 4)]
    ascii_preview = "".join(chr(b) if 32 <= b < 127 else "." for b in data[:512])
    return {
        "vaddr": hex(vaddr),
        "length": len(data),
        "source": source,
        "hex": data.hex(),
        "ascii": ascii_preview,
        "u32_le_head": [hex(x) for x in u32_le[:64]],
        "i32_le_head": i32_le[:64],
    }


def tool_re_strings_and_sections(args: dict) -> dict:
    raw_path = args.get("path") or args.get("file") or ""
    p = Path(raw_path)
    if not p.is_file():
        return {"error": f"file not found: {p}"}
    filt = str(args.get("filter", "")).lower()
    limit = min(max(int(args.get("limit", 120)), 1), 300)
    _, sections = run_cmd(["readelf", "-SW", str(p)], timeout=10)
    _, strs = run_cmd(["strings", "-t", "x", "-n", "4", str(p)], timeout=10)
    lines = strs.splitlines()
    if filt:
        lines = [l for l in lines if filt in l.lower()]
    return {
        "sections": sections[:4000],
        "strings_count": len(lines),
        "strings": lines[:limit],
    }


TOOLS = [
    {
        "name": "re_list_functions",
        "description": "List defined functions (address, name, size) and arch/entry of a binary (cached by sha256).",
        "inputSchema": {
            "type": "object",
            "properties": {
                "path": {"type": "string"},
                "limit": {"type": "integer", "description": "Max functions to return (default 80)."},
            },
            "required": ["path"],
        },
    },
    {
        "name": "re_decompile",
        "description": "Decompile a binary function by symbol name or hex address (e.g. 0x12b0 or main) into pseudo-C using Ghidra headless (cached per binary) with fallback to angr, r2, and objdump.",
        "inputSchema": {
            "type": "object",
            "properties": {
                "path": {"type": "string"},
                "target": {"type": "string", "description": "Function name or hex virtual address (e.g. 0x12b0)."},
                "engine": {"type": "string", "description": "Optional backend: auto (default), ghidra, angr, or r2."},
                "timeout_sec": {"type": "integer", "description": "Optional timeout (default 45, max 120)."},
            },
            "required": ["path", "target"],
        },
    },
    {
        "name": "re_read_bytes",
        "description": "Read exact bytes at an ELF virtual address (e.g. jump tables, S-boxes, VM bytecode) returning hex, ASCII, and little-endian u32/i32 arrays.",
        "inputSchema": {
            "type": "object",
            "properties": {
                "path": {"type": "string"},
                "vaddr": {"type": "string", "description": "Hex virtual address (e.g. 0x2004)."},
                "length": {"type": "integer", "description": "Byte count (default 64, max 4096)."},
            },
            "required": ["path", "vaddr"],
        },
    },
    {
        "name": "re_strings_and_sections",
        "description": "Return ELF section headers and strings with hex offsets (optionally filtered).",
        "inputSchema": {
            "type": "object",
            "properties": {
                "path": {"type": "string"},
                "filter": {"type": "string", "description": "Optional case-insensitive substring filter."},
                "limit": {"type": "integer", "description": "Max strings to return (default 120)."},
            },
            "required": ["path"],
        },
    },
]

HANDLERS = {
    "re_list_functions": tool_re_list_functions,
    "re_decompile": tool_re_decompile,
    "re_read_bytes": tool_re_read_bytes,
    "re_strings_and_sections": tool_re_strings_and_sections,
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
