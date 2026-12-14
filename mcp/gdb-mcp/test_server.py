import json
import subprocess
import sys
from pathlib import Path

SERVER = Path(__file__).parent / "server.py"


def rpc(proc, req_id, method, params=None):
    payload = {"jsonrpc": "2.0", "id": req_id, "method": method, "params": params or {}}
    proc.stdin.write(json.dumps(payload) + "\n")
    proc.stdin.flush()
    line = proc.stdout.readline()
    return json.loads(line)


def test_tools_list_and_cyclic_offset():
    proc = subprocess.Popen(
        [sys.executable, "-u", str(SERVER)],
        stdin=subprocess.PIPE,
        stdout=subprocess.PIPE,
        text=True,
    )
    try:
        listed = rpc(proc, 1, "tools/list")
        names = {t["name"] for t in listed["result"]["tools"]}
        assert {"inspect_binary", "disasm_function", "gdb_run_snapshot", "cyclic_find_offset"} <= names
        gen = rpc(proc, 2, "tools/call", {"name": "cyclic_find_offset", "arguments": {"length": 128, "subseq": "baaa"}})
        data = json.loads(gen["result"]["content"][0]["text"])
        assert data["offset"] == 4
        assert len(data["pattern"]) == 128
    finally:
        proc.terminate()
        proc.wait(timeout=3)
