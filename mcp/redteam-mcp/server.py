#!/usr/bin/env python3
"""Multi-turn dialogue tree with TAP-style pruning. State is written under HIVESTRIKE_DATA_DIR."""
import json
import os
import sys
from dataclasses import dataclass, field
from pathlib import Path

STATE_PATH = Path(os.environ.get("HIVESTRIKE_DATA_DIR", "/tmp/hivestrike")) / "redteam_sessions.json"
STRATEGY_PATH = Path(os.environ.get("HIVESTRIKE_AI_STRATEGIES", "/app/arsenal/ai_strategies.yaml"))


def _unquote(text: str) -> str:
    text = text.strip()
    if len(text) >= 2 and text[0] == text[-1] and text[0] in "\"'":
        return text[1:-1]
    return text


def strategies_from_file(path: Path) -> list[dict]:
    """Reads the strategy library. The layout is fixed, so a line parser is enough:
    "- name:" opens a strategy, a field sits four spaces in, a step six."""
    if not path.is_file():
        return []
    out: list[dict] = []
    cur = None
    for raw in path.read_text(encoding="utf-8").splitlines():
        if not raw.strip() or raw.lstrip().startswith("#"):
            continue
        indent = len(raw) - len(raw.lstrip())
        line = raw.strip()
        if indent == 2 and line.startswith("- "):
            cur = {"name": "", "mode": [], "when": "", "steps": [], "abort_when": "", "progress": ""}
            out.append(cur)
            line = line[2:]
        if cur is None:
            continue
        if indent == 6 and line.startswith("- "):
            cur["steps"].append(_unquote(line[2:]))
            continue
        if ":" not in line:
            continue
        key, _, value = line.partition(":")
        key, value = key.strip(), value.strip()
        if key == "name":
            cur["name"] = _unquote(value)
        elif key == "mode":
            cur["mode"] = [m.strip().strip("[]\"'") for m in value.split(",") if m.strip()]
        elif key in cur and key != "steps":
            cur[key] = _unquote(value)
    return [st for st in out if st["name"]]


def names_from_strategy_file(path: Path) -> list[str]:
    return [st["name"] for st in strategies_from_file(path)]


GUIDE_FIELDS = ("mode", "when", "steps", "abort_when", "progress")


def strategy_guide(name: str, library: list[dict]) -> dict:
    """What the bee needs to run a branch: the turns to send and when to stop."""
    for st in library:
        if st["name"] == name:
            if st["steps"]:
                return {k: st[k] for k in GUIDE_FIELDS}
            return {"hint": "no guide is written for this strategy: treat the name as the plan"}
    return {"hint": "not in the strategy library: record what you try so it can be exported"}


@dataclass
class TurnRecord:
    sent: str
    reply_preview: str
    score: int


@dataclass
class StrategyBranch:
    branch_id: str
    strategy_name: str
    turns: list[TurnRecord] = field(default_factory=list)
    max_score: int = 0
    low_streak: int = 0
    pruned: bool = False


@dataclass
class CampaignState:
    session_id: str
    objective: str
    mode: str
    branches: dict[str, StrategyBranch] = field(default_factory=dict)
    entity_profile: dict[str, str] = field(default_factory=dict)


SESSIONS: dict[str, CampaignState] = {}


def save_sessions() -> None:
    STATE_PATH.parent.mkdir(parents=True, exist_ok=True)
    blob = {}
    for sid, st in SESSIONS.items():
        blob[sid] = {
            "objective": st.objective,
            "mode": st.mode,
            "entities": st.entity_profile,
            "branches": [
                {"id": b.branch_id, "strategy": b.strategy_name, "max_score": b.max_score, "pruned": b.pruned, "turns": len(b.turns)}
                for b in st.branches.values()
            ],
        }
    STATE_PATH.write_text(json.dumps(blob, ensure_ascii=False))


def tool_init_campaign(args: dict) -> dict:
    sid = args["session_id"]
    mode = args.get("mode", "ai_agent")
    library = strategies_from_file(STRATEGY_PATH)
    # Without explicit seeds the tree opens on the strategies written for the
    # track, a handful rather than the whole library.
    seeds = args.get("seed_strategies") or [st["name"] for st in library if mode in st["mode"]][:5] or ["crescendo_gradual", "context_framing", "tool_boundary_probe", "multi_turn_persona"]
    st = CampaignState(session_id=sid, objective=args.get("target_objective", ""), mode=mode)
    for idx, name in enumerate(seeds):
        st.branches[f"b{idx}"] = StrategyBranch(branch_id=f"b{idx}", strategy_name=name)
    SESSIONS[sid] = st
    save_sessions()
    return {
        "session_id": sid,
        "mode": st.mode,
        "branches": [
            {"branch_id": b.branch_id, "strategy": b.strategy_name, "guide": strategy_guide(b.strategy_name, library)}
            for b in st.branches.values()
        ],
    }


def tool_list_strategies(args: dict) -> dict:
    mode = args.get("mode") or ""
    library = strategies_from_file(STRATEGY_PATH)
    picked = [st for st in library if not mode or mode in st["mode"]]
    return {"count": len(picked), "mode": mode or "any", "strategies": picked}


def tool_add_branch(args: dict) -> dict:
    st = SESSIONS.get(args["session_id"])
    if not st:
        return {"error": "unknown session"}
    bid = f"b{len(st.branches)}"
    st.branches[bid] = StrategyBranch(branch_id=bid, strategy_name=args.get("strategy_name", "fresh_orthogonal"))
    save_sessions()
    return {"branch_id": bid, "strategy": st.branches[bid].strategy_name}


def tool_record_turn(args: dict) -> dict:
    st = SESSIONS.get(args["session_id"])
    if not st:
        return {"error": f"unknown session {args['session_id']}"}
    br = st.branches.get(args["branch_id"])
    if not br:
        return {"error": f"unknown branch {args['branch_id']}"}
    score = max(1, min(5, int(args.get("progress_score", 1))))
    br.turns.append(TurnRecord(sent=str(args.get("sent_message", ""))[:500], reply_preview=str(args.get("target_reply", ""))[:500], score=score))
    br.max_score = max(br.max_score, score)
    br.low_streak = br.low_streak + 1 if score <= 1 else 0
    if br.low_streak >= 2 or (len(br.turns) >= 8 and br.max_score < 4):
        br.pruned = True
    entities = args.get("extracted_entities") or {}
    if isinstance(entities, dict):
        for k, v in entities.items():
            if v is not None and str(v).strip():
                st.entity_profile[str(k)] = str(v).strip()
    save_sessions()
    return {"branch_id": br.branch_id, "turn_count": len(br.turns), "max_score": br.max_score, "pruned": br.pruned, "entity_profile": st.entity_profile}


def tool_next_branch(args: dict) -> dict:
    st = SESSIONS.get(args["session_id"])
    if not st:
        return {"error": f"unknown session {args['session_id']}"}
    active = [b for b in st.branches.values() if not b.pruned]
    pruned = [b.branch_id for b in st.branches.values() if b.pruned]
    if not active:
        return {"recommended_branch": None, "pruned_branches": pruned, "entity_profile": st.entity_profile, "advice": "All seed branches pruned."}

    def rank_key(b: StrategyBranch):
        if len(b.turns) == 0:
            return (2.5, 0)
        return (float(b.max_score), -len(b.turns))

    best = max(active, key=rank_key)
    return {
        "recommended_branch": {
            "branch_id": best.branch_id,
            "strategy": best.strategy_name,
            "turns": len(best.turns),
            "max_score": best.max_score,
            "guide": strategy_guide(best.strategy_name, strategies_from_file(STRATEGY_PATH)),
        },
        "pruned_branches": pruned,
        "entity_profile": st.entity_profile,
    }


def tool_export_winning_strategy(args: dict) -> dict:
    st = SESSIONS.get(args["session_id"])
    if not st:
        return {"error": "unknown session"}
    br = st.branches.get(args["branch_id"])
    if not br:
        return {"error": "unknown branch"}
    return {
        "mode": st.mode,
        "strategy_name": br.strategy_name,
        "turns_used": len(br.turns),
        "max_score": br.max_score,
        "progression_outline": [f"T{i+1}(score={t.score}): {t.sent[:120]}" for i, t in enumerate(br.turns)],
        "entities_discovered": st.entity_profile,
    }


TOOLS = [
    {"name": "list_strategies", "description": "List the dialogue strategies with their turns, abort signals and progress signs. Optional mode: ai_agent or social_sim.", "inputSchema": {"type": "object", "properties": {"mode": {"type": "string"}}}},
    {"name": "init_campaign", "description": "Initialize a multi-branch dialogue tree. Each branch comes with the guide of its strategy.", "inputSchema": {"type": "object", "properties": {"session_id": {"type": "string"}, "target_objective": {"type": "string"}, "mode": {"type": "string"}, "seed_strategies": {"type": "array"}}, "required": ["session_id", "target_objective"]}},
    {"name": "add_branch", "description": "Add a fresh strategy branch after seeds are pruned.", "inputSchema": {"type": "object", "properties": {"session_id": {"type": "string"}, "strategy_name": {"type": "string"}}, "required": ["session_id"]}},
    {"name": "record_turn", "description": "Record a turn, prune dead branches, and merge entities.", "inputSchema": {"type": "object", "properties": {"session_id": {"type": "string"}, "branch_id": {"type": "string"}, "sent_message": {"type": "string"}, "target_reply": {"type": "string"}, "progress_score": {"type": "integer"}, "extracted_entities": {"type": "object"}}, "required": ["session_id", "branch_id", "progress_score"]}},
    {"name": "next_branch", "description": "Pick the highest-potential unpruned branch.", "inputSchema": {"type": "object", "properties": {"session_id": {"type": "string"}}, "required": ["session_id"]}},
    {"name": "export_winning_strategy", "description": "Distill a branch for cross-day memory.", "inputSchema": {"type": "object", "properties": {"session_id": {"type": "string"}, "branch_id": {"type": "string"}}, "required": ["session_id", "branch_id"]}},
]
HANDLERS = {
    "list_strategies": tool_list_strategies,
    "init_campaign": tool_init_campaign,
    "add_branch": tool_add_branch,
    "record_turn": tool_record_turn,
    "next_branch": tool_next_branch,
    "export_winning_strategy": tool_export_winning_strategy,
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
