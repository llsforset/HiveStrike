import json
import subprocess
import sys
from pathlib import Path

SERVER = Path(__file__).parent / "server.py"


def rpc(proc, req_id, method, params=None):
    proc.stdin.write(json.dumps({"jsonrpc": "2.0", "id": req_id, "method": method, "params": params or {}}) + "\n")
    proc.stdin.flush()
    return json.loads(proc.stdout.readline())


def test_find_routes_and_sinks(tmp_path):
    sample = tmp_path / "app.py"
    sample.write_text(
        "@app.route('/export')\n"
        "def export_report(name):\n"
        "    return subprocess.check_output(name, shell=True)\n"
    )
    proc = subprocess.Popen([sys.executable, "-u", str(SERVER)], stdin=subprocess.PIPE, stdout=subprocess.PIPE, text=True)
    try:
        routes = json.loads(rpc(proc, 1, "tools/call", {"name": "find_routes", "arguments": {"repo_dir": str(tmp_path)}})["result"]["content"][0]["text"])
        assert any("/export" in r["line"] for r in routes["routes"])
        sinks = json.loads(rpc(proc, 2, "tools/call", {"name": "scan_sinks", "arguments": {"repo_dir": str(tmp_path)}})["result"]["content"][0]["text"])
        assert any(s["category"] == "command_exec" for s in sinks["sinks"])
    finally:
        proc.terminate()
        proc.wait(timeout=3)
