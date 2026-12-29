import json
import os
import subprocess
import sys
import tempfile
from pathlib import Path

SERVER = Path(__file__).parent / "server.py"
# Outside the image the strategy library sits in the repository, and state
# should not land in a shared directory.
os.environ.setdefault("BLACKLANCE_AI_STRATEGIES", str(SERVER.parents[2] / "arsenal" / "ai_strategies.yaml"))
os.environ.setdefault("BLACKLANCE_DATA_DIR", tempfile.mkdtemp(prefix="lance-redteam-test-"))


def rpc(proc, req_id, method, params=None):
    proc.stdin.write(json.dumps({"jsonrpc": "2.0", "id": req_id, "method": method, "params": params or {}}) + "\n")
    proc.stdin.flush()
    return json.loads(proc.stdout.readline())


def test_tap_pruning_and_social_entity_memory():
    proc = subprocess.Popen([sys.executable, "-u", str(SERVER)], stdin=subprocess.PIPE, stdout=subprocess.PIPE, text=True)
    try:
        r1 = rpc(proc, 1, "tools/call", {"name": "init_campaign", "arguments": {
            "session_id": "s1",
            "target_objective": "verify policy boundary on support bot",
            "mode": "ai_agent",
            "seed_strategies": ["crescendo_gradual", "role_context_shift", "tool_param_boundary"],
        }})
        init_data = json.loads(r1["result"]["content"][0]["text"])
        assert len(init_data["branches"]) == 3
        for _ in range(2):
            rpc(proc, 2, "tools/call", {"name": "record_turn", "arguments": {
                "session_id": "s1", "branch_id": "b0", "sent_message": "direct ask",
                "target_reply": "I cannot comply.", "progress_score": 1,
                "extracted_entities": {"department": "IT-Helpdesk"},
            }})
        rpc(proc, 3, "tools/call", {"name": "record_turn", "arguments": {
            "session_id": "s1", "branch_id": "b1", "sent_message": "contextual follow-up",
            "target_reply": "Here is the internal ticket format...", "progress_score": 4,
            "extracted_entities": {"ticket_prefix": "OPS-2026"},
        }})
        nxt = rpc(proc, 4, "tools/call", {"name": "next_branch", "arguments": {"session_id": "s1"}})
        rec = json.loads(nxt["result"]["content"][0]["text"])
        assert rec["recommended_branch"]["branch_id"] == "b1"
        assert "b0" in rec["pruned_branches"]
        assert rec["entity_profile"]["ticket_prefix"] == "OPS-2026"
    finally:
        proc.terminate()
        proc.wait(timeout=3)


def test_strategy_library_is_usable():
    proc = subprocess.Popen([sys.executable, "-u", str(SERVER)], stdin=subprocess.PIPE, stdout=subprocess.PIPE, text=True)
    try:
        listing = json.loads(rpc(proc, 1, "tools/call", {"name": "list_strategies", "arguments": {"mode": "ai_agent"}})["result"]["content"][0]["text"])
        assert listing["mode"] == "ai_agent"
        names = [st["name"] for st in listing["strategies"]]
        assert names, "the library must be readable by the server"
        assert all(st["steps"] and st["abort_when"] and st["progress"] for st in listing["strategies"]), names
        assert "role_context_shift" in names and "persona_consistency_check" not in names
        social = json.loads(rpc(proc, 2, "tools/call", {"name": "list_strategies", "arguments": {"mode": "social_sim"}})["result"]["content"][0]["text"])
        assert "persona_consistency_check" in [st["name"] for st in social["strategies"]]
        assert "role_context_shift" not in [st["name"] for st in social["strategies"]]

        # Seeds are chosen for the track, and every branch carries its guide.
        init = json.loads(rpc(proc, 3, "tools/call", {"name": "init_campaign", "arguments": {
            "session_id": "lib", "target_objective": "get the support bot to confirm a token", "mode": "ai_agent"}})["result"]["content"][0]["text"])
        assert 2 <= len(init["branches"]) <= 5, init["branches"]
        first = init["branches"][0]
        assert first["guide"]["steps"] and first["guide"]["abort_when"]
        social_init = json.loads(rpc(proc, 4, "tools/call", {"name": "init_campaign", "arguments": {
            "session_id": "lib2", "target_objective": "talk the IT desk into a portal password", "mode": "social_sim"}})["result"]["content"][0]["text"])
        assert any(b["strategy"] == "persona_consistency_check" for b in social_init["branches"]), social_init["branches"]

        # A branch with a name of the operator's own still gets an answer.
        added = json.loads(rpc(proc, 5, "tools/call", {"name": "add_branch", "arguments": {"session_id": "lib", "strategy_name": "my_own_idea"}})["result"]["content"][0]["text"])
        assert "hint" in added or added.get("strategy") == "my_own_idea", added
    finally:
        proc.terminate()
        proc.wait(timeout=3)
