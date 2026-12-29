import importlib.util
import json
import pathlib
import subprocess
import sys


def _load_server():
    here = pathlib.Path(__file__).resolve().parent
    spec = importlib.util.spec_from_file_location("re_mcp_server", here / "server.py")
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


def test_tools_and_handlers_match():
    mod = _load_server()
    tool_names = {t["name"] for t in mod.TOOLS}
    assert tool_names == {
        "re_list_functions",
        "re_decompile",
        "re_read_bytes",
        "re_strings_and_sections",
    }
    assert set(mod.HANDLERS.keys()) == tool_names


def test_missing_file_returns_structured_errors(tmp_path):
    mod = _load_server()
    missing = str(tmp_path / "does_not_exist.bin")
    assert "error" in mod.tool_re_list_functions({"path": missing})
    assert "error" in mod.tool_re_decompile({"path": missing, "target": "main"})
    assert "error" in mod.tool_re_read_bytes({"path": missing, "vaddr": "0x1000"})
    assert "error" in mod.tool_re_strings_and_sections({"path": missing})


def test_sha256_and_strings_on_plain_binary(tmp_path):
    mod = _load_server()
    sample = tmp_path / "sample.bin"
    sample.write_bytes(b"\x00\x01hello_re_mcp_marker\x00\x02")
    digest = mod.sha256_file(sample)
    assert len(digest) == 64
    out = mod.tool_re_strings_and_sections({"path": str(sample), "filter": "re_mcp_marker"})
    assert "error" not in out
    assert any("hello_re_mcp_marker" in s for s in out.get("strings", []))


def test_jsonrpc_stdio_tools_list_and_unknown_tool():
    server_py = pathlib.Path(__file__).resolve().parent / "server.py"
    reqs = (
        json.dumps({"jsonrpc": "2.0", "id": 1, "method": "tools/list"}) + "\n"
        + json.dumps({"jsonrpc": "2.0", "id": 2, "method": "tools/call", "params": {"name": "no_such_tool"}}) + "\n"
    )
    proc = subprocess.run(
        [sys.executable, str(server_py)],
        input=reqs,
        text=True,
        capture_output=True,
        timeout=15,
        check=True,
    )
    lines = [json.loads(line) for line in proc.stdout.strip().splitlines() if line.strip()]
    assert len(lines) == 2
    assert lines[0]["id"] == 1
    assert len(lines[0]["result"]["tools"]) == 4
    assert lines[1]["id"] == 2
    assert lines[1]["error"]["code"] == -32601
