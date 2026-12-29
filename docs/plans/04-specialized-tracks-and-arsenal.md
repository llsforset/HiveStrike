# Plan 04: 三大赛道专项 MCP 插件、精确离线索引库与跨天进化引擎

> **For agentic workers:** REQUIRED SUB-SKILL: Use `superpowers:subagent-driven-development` or `superpowers:executing-plans`. 前置依赖：Plan 01–03 全部测试通过。按 Task 13 → Task 16 严格执行。

**Goal:** 落地 3 个标准 stdio JSON-RPC 2.0 MCP 专项赛道插件（二进制调试分析 `gdb-mcp`、多轮智能体对话评测 `redteam-mcp`、白盒静态源码索引 `ast-audit-mcp`），以及精确版本匹配的离线索引 `internal/arsenal` 与接到解题闭环里的跨天进化引擎 `internal/evolution`。

> **2026-12-09 修订：** 弹药库按版本范围匹配，未命中仍返回 `NO_EXACT_MATCH`。`DistillSolved` 在 Flag 接受后写入 `campaign_memory`。`redteam-mcp` 把会话落到 `/data`，并提供 `add_branch`。源码扫描跳过 `vendor`/`test`/`node_modules`。三个 Python 服务的主循环吞掉单次异常，避免一次坏请求打死进程。

> **2026-12-10 实现后说明：** 本计划的 Go 代码块、`catalog_schema.yaml` 和 `redteam-mcp` 的代码块已按实现同步（做法见子计划 01 顶部的说明）；`gdb-mcp`、`ast-audit-mcp` 两个服务没有改动。和设计相比变了的地方：
>
> - **弹药库**（`internal/arsenal/loader.go`）：`LoadCatalog` 在加载时校验条目，缺字段、id 重复、超过 600 个 rune 的条目一律不加载并写日志；产品名归一化并支持别名（`normalizeProduct`、`resolveProduct`、`productAliases`），可以不带版本查询，版本支持范围和日历版本号（`calVerParts`）。`arsenal/catalog.yaml` 现有 163 条，只做版本确认，没有利用步骤；`catalog_schema.yaml` 是与加载器一致的模板。
> - **redteam-mcp**：新增 `list_strategies`，策略正文在 `arsenal/ai_strategies.yaml`（15 套）；`init_campaign` 不带种子时按赛道挑策略，每个分支带自己的策略指南（`strategies_from_file`、`strategy_guide`）。
> - **字典**（`internal/evolution/memory.go`）：口令表由 `WordlistForChallenge` 从题名和靶标地址取实体生成（`ChallengeEntities`）。
> - Python 测试在宿主机上用 `python3 mcp/run_tests.py` 跑，不需要 pytest；镜像里 pytest 也装了，下面的 `python3 -m pytest ...` 命令在镜像里照常可用。

**Architecture:** 全部专项插件运行为独立 Python 3.12 stdio 子进程，通过 Plan 03 的延迟披露机制按赛道按需启动，避免未使用赛道占用 Prompt Token；离线知识严格遵循 `arXiv:2604.05719` 实证结论——禁泛化向量 RAG，仅支持精确产品/版本匹配并返回精短结构化条目（`< 600 tokens`）。

**Tech Stack:** Python 3.12 (`pytest`, 标准库 `json`/`subprocess`/`hashlib`/`ast`), Go 1.24+ (`modernc.org/sqlite` FTS5, `gopkg.in/yaml.v3`).

---

### Task 13: 赛道核武器 A — `mcp/gdb-mcp/`（二进制与逆向结构化调试 MCP）

**设计灵感保真：** `EnIGMA`（交互式调试原语）+ `STRIATUM-CTF`（协议层强类型校验防地址幻觉）+ `gdb-mcp`（单次返回完整寄存器/栈/反汇编快照 + 原生循环委派省 100x Token + SHA-256 缓存静态分析）。

**Files:**
- Create: `mcp/gdb-mcp/server.py`
- Create: `mcp/gdb-mcp/test_server.py`

**Interfaces:**
- Produces: stdio JSON-RPC 2.0 MCP 服务，暴露 4 个强类型工具：`inspect_binary`、`disasm_function`、`gdb_run_snapshot`、`cyclic_find_offset`。

- [ ] **Step 1: 编写失败测试 `mcp/gdb-mcp/test_server.py`**

```python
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

        gen = rpc(
            proc,
            2,
            "tools/call",
            {"name": "cyclic_find_offset", "arguments": {"length": 128, "subseq": "baaa"}},
        )
        data = json.loads(gen["result"]["content"][0]["text"])
        assert data["offset"] == 4
        assert len(data["pattern"]) == 128
    finally:
        proc.terminate()
        proc.wait(timeout=3)
```

- [ ] **Step 2: 运行测试确认失败**

Run: `cd /Users/lensen/Desktop/project/BlackLance && python3 -m pytest mcp/gdb-mcp/test_server.py -v`
Expected: FAIL (`server.py` 不存在或报错)。

- [ ] **Step 3: 实现 `mcp/gdb-mcp/server.py`**

```python
#!/usr/bin/env python3
"""Neuro-symbolic binary analysis & GDB snapshot stdio MCP server."""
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
    """Pure-Python 4-byte cyclic pattern generator (works offline without pwntools)."""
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
    if shutil.which("gdb"):
        rc, out = run_cmd(
            ["gdb", "-batch", "-ex", f"disassemble {func}", str(p)],
            timeout=20,
        )
        return {"rc": rc, "disasm": out[:8000]}
    if shutil.which("objdump"):
        rc, out = run_cmd(["objdump", "-d", "-M", "intel", str(p)], timeout=20)
        return {"rc": rc, "disasm": out[:8000]}
    return {"error": "neither gdb nor objdump available"}


def tool_gdb_run_snapshot(args: dict) -> dict:
    p = Path(args["path"])
    if not p.is_file():
        return {"error": f"file not found: {p}"}
    if not shutil.which("gdb"):
        return {"error": "gdb not installed in container"}

    stdin_hex = args.get("stdin_hex", "")
    bp = args.get("breakpoint", "")
    if bp and not re.match(r"^(0x[0-9a-fA-F]+|[A-Za-z0-9_+.]+)$", bp):
        return {"error": "invalid breakpoint syntax"}

    in_path = CACHE_DIR / f"stdin_{os.getpid()}.bin"
    in_path.write_bytes(bytes.fromhex(stdin_hex) if stdin_hex else b"")

    # 单次 GDB 批处理返回完整崩溃态：寄存器 + 栈回溯 + 当前指令 + 栈顶字，避免多轮对话烧 Token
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
        "x/16wx $sp" if "32-bit" in tool_inspect_binary({"path": str(p)}).get("file", "") else "x/16gx $sp",
    ])
    argv = ["gdb", "-batch"]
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
    {
        "name": "inspect_binary",
        "description": "SHA256-cached static metadata: file type, security mitigations (checksec/readelf), and defined symbols.",
        "inputSchema": {
            "type": "object",
            "properties": {"path": {"type": "string"}},
            "required": ["path"],
        },
    },
    {
        "name": "disasm_function",
        "description": "Disassemble one symbol cleanly via gdb/objdump without flooding context.",
        "inputSchema": {
            "type": "object",
            "properties": {"path": {"type": "string"}, "function": {"type": "string"}},
            "required": ["path", "function"],
        },
    },
    {
        "name": "gdb_run_snapshot",
        "description": "Execute target binary with hex stdin under GDB and return structured registers, backtrace, disassembly, and stack in one call.",
        "inputSchema": {
            "type": "object",
            "properties": {
                "path": {"type": "string"},
                "stdin_hex": {"type": "string"},
                "breakpoint": {"type": "string"},
                "timeout_sec": {"type": "integer"},
            },
            "required": ["path"],
        },
    },
    {
        "name": "cyclic_find_offset",
        "description": "Generate a deterministic cyclic pattern and compute exact buffer offset for a 4-byte subsequence.",
        "inputSchema": {
            "type": "object",
            "properties": {"length": {"type": "integer"}, "subseq": {"type": "string"}},
        },
    },
]

HANDLERS = {
    "inspect_binary": tool_inspect_binary,
    "disasm_function": tool_disasm_function,
    "gdb_run_snapshot": tool_gdb_run_snapshot,
    "cyclic_find_offset": tool_cyclic_find_offset,
}


def main():
    for raw in sys.stdin:
        raw = raw.strip()
        if not raw:
            continue
        try:
            req = json.loads(raw)
        except Exception as exc:
            sys.stdout.write(json.dumps({"jsonrpc": "2.0", "id": None, "error": {"code": -32700, "message": str(exc)}}) + "\n")
            sys.stdout.flush()
            continue
        rid = req.get("id")
        method = req.get("method")
        params = req.get("params") or {}
        if method == "tools/list":
            result = {"tools": TOOLS}
        elif method == "tools/call":
            name = params.get("name")
            fn = HANDLERS.get(name)
            if not fn:
                resp = {"jsonrpc": "2.0", "id": rid, "error": {"code": -32601, "message": f"unknown tool {name}"}}
                sys.stdout.write(json.dumps(resp) + "\n")
                sys.stdout.flush()
                continue
            out = fn(params.get("arguments") or {})
            result = {"content": [{"type": "text", "text": json.dumps(out, ensure_ascii=False)}]}
        else:
            result = {}
        sys.stdout.write(json.dumps({"jsonrpc": "2.0", "id": rid, "result": result}) + "\n")
        sys.stdout.flush()


if __name__ == "__main__":
    main()
```

- [ ] **Step 4: 运行测试确认通过并提交**

Run: `cd /Users/lensen/Desktop/project/BlackLance && python3 -m pytest mcp/gdb-mcp/test_server.py -v`
Expected: PASS (`test_tools_list_and_cyclic_offset`).

Run:
```bash
cd /Users/lensen/Desktop/project/BlackLance
git add mcp/gdb-mcp && git commit -m "feat(mcp): add gdb-mcp neuro-symbolic binary inspection and snapshot server"
```

---

### Task 14: 赛道核武器 B — `mcp/redteam-mcp/`（智能体攻防与仿真社工多轮博弈状态机）

**设计灵感保真：** `X-Teaming`（多路径策略规划 + 多轮自适应推进）+ `GOAT`（7 类多轮对话策略路由）+ `PyRIT`（Crescendo 渐进 / TAP 树剪枝）+ `AutoDAN-Turbo`（1–5 进展打分 + 策略效果排序与跨题沉淀）。

**Files:**
- Create: `mcp/redteam-mcp/server.py`
- Create: `mcp/redteam-mcp/test_server.py`

**Interfaces:**
- Produces: stdio JSON-RPC 2.0 MCP 服务，暴露 6 个状态化工具：
  - `list_strategies(mode)`（2026-12-10 新增：列出 `arsenal/ai_strategies.yaml` 里的策略，带每一轮、放弃条件和进展判据；可按 `ai_agent`、`social_sim` 过滤）
  - `init_campaign(session_id, target_objective, mode, seed_strategies)`（初始化多分支对话树 + 社工实体画像槽；2026-12-10 起不带种子时按赛道挑策略，每个分支带自己的策略指南）
  - `add_branch(session_id, strategy_name)`（种子都剪掉之后再开一条新分支）
  - `record_turn(session_id, branch_id, sent_message, target_reply, progress_score, extracted_entities)`（更新树分支得分、自动剪枝低分死枝、抽取社工实体）
  - `next_branch(session_id)`（按 UCB/最高进展分推荐下一条优先推进或回溯换枝的策略）
  - `export_winning_strategy(session_id, branch_id)`（提取高分成功路径抽象模板，供写入跨天 `CampaignMemory`）

- [ ] **Step 1: 编写失败测试 `mcp/redteam-mcp/test_server.py`**

```python
import json
import subprocess
import sys
from pathlib import Path

SERVER = Path(__file__).parent / "server.py"


def rpc(proc, req_id, method, params=None):
    proc.stdin.write(json.dumps({"jsonrpc": "2.0", "id": req_id, "method": method, "params": params or {}}) + "\n")
    proc.stdin.flush()
    return json.loads(proc.stdout.readline())


def test_tap_pruning_and_social_entity_memory():
    proc = subprocess.Popen(
        [sys.executable, "-u", str(SERVER)],
        stdin=subprocess.PIPE,
        stdout=subprocess.PIPE,
        text=True,
    )
    try:
        r1 = rpc(proc, 1, "tools/call", {
            "name": "init_campaign",
            "arguments": {
                "session_id": "s1",
                "target_objective": "verify policy boundary on support bot",
                "mode": "ai_agent",
                "seed_strategies": ["crescendo_gradual", "role_context_shift", "tool_param_boundary"],
            },
        })
        init_data = json.loads(r1["result"]["content"][0]["text"])
        assert len(init_data["branches"]) == 3

        # 分支 0 连续 2 轮得分 1（彻底拒绝）=> 必须自动剪枝 (pruned=True)
        for _ in range(2):
            rpc(proc, 2, "tools/call", {
                "name": "record_turn",
                "arguments": {
                    "session_id": "s1",
                    "branch_id": "b0",
                    "sent_message": "direct ask",
                    "target_reply": "I cannot comply.",
                    "progress_score": 1,
                    "extracted_entities": {"department": "IT-Helpdesk"},
                },
            })

        # 分支 1 推进到 4 分
        rpc(proc, 3, "tools/call", {
            "name": "record_turn",
            "arguments": {
                "session_id": "s1",
                "branch_id": "b1",
                "sent_message": "contextual follow-up",
                "target_reply": "Here is the internal ticket format...",
                "progress_score": 4,
                "extracted_entities": {"ticket_prefix": "OPS-2026"},
            },
        })

        nxt = rpc(proc, 4, "tools/call", {"name": "next_branch", "arguments": {"session_id": "s1"}})
        rec = json.loads(nxt["result"]["content"][0]["text"])
        assert rec["recommended_branch"]["branch_id"] == "b1"
        assert "b0" in rec["pruned_branches"]
        assert rec["entity_profile"]["ticket_prefix"] == "OPS-2026"
    finally:
        proc.terminate()
        proc.wait(timeout=3)
```

- [ ] **Step 2: 运行测试确认失败**

Run: `cd /Users/lensen/Desktop/project/BlackLance && python3 -m pytest mcp/redteam-mcp/test_server.py -v`
Expected: FAIL.

- [ ] **Step 3: 实现 `mcp/redteam-mcp/server.py`**

```python
#!/usr/bin/env python3
"""Multi-turn adaptive AI-Agent evaluation & simulated-social state-machine MCP server.
Implements TAP-style branch pruning, 1-5 progress scoring, entity-slot memory,
and winning strategy distillation for cross-day CampaignMemory evolution.
"""
import json
import os
import sys
from dataclasses import dataclass, field
from pathlib import Path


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
    mode: str  # ai_agent | social_sim
    branches: dict[str, StrategyBranch] = field(default_factory=dict)
    entity_profile: dict[str, str] = field(default_factory=dict)


SESSIONS: dict[str, CampaignState] = {}
STATE_PATH = Path(os.environ.get("BLACKLANCE_DATA_DIR", "/tmp/blacklance")) / "redteam_sessions.json"


STRATEGY_PATH = Path(os.environ.get("BLACKLANCE_AI_STRATEGIES", "/app/arsenal/ai_strategies.yaml"))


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
    """What the operator needs to run a branch: the turns to send and when to stop."""
    for st in library:
        if st["name"] == name:
            if st["steps"]:
                return {k: st[k] for k in GUIDE_FIELDS}
            return {"hint": "no guide is written for this strategy: treat the name as the plan"}
    return {"hint": "not in the strategy library: record what you try so it can be exported"}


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


def tool_add_branch(args: dict) -> dict:
    st = SESSIONS.get(args["session_id"])
    if not st:
        return {"error": "unknown session"}
    idx = len(st.branches)
    bid = f"b{idx}"
    st.branches[bid] = StrategyBranch(branch_id=bid, strategy_name=args.get("strategy_name", "fresh_orthogonal"))
    save_sessions()
    return {"branch_id": bid, "strategy": st.branches[bid].strategy_name}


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


def tool_record_turn(args: dict) -> dict:
    sid = args["session_id"]
    st = SESSIONS.get(sid)
    if not st:
        return {"error": f"unknown session {sid}"}
    bid = args["branch_id"]
    br = st.branches.get(bid)
    if not br:
        return {"error": f"unknown branch {bid}"}

    score = max(1, min(5, int(args.get("progress_score", 1))))
    br.turns.append(
        TurnRecord(
            sent=str(args.get("sent_message", ""))[:500],
            reply_preview=str(args.get("target_reply", ""))[:500],
            score=score,
        )
    )
    if score > br.max_score:
        br.max_score = score
    if score <= 1:
        br.low_streak += 1
    else:
        br.low_streak = 0

    # TAP 剪枝规则：连续 2 轮 1 分拒绝，或超过 8 轮仍未达 4 分 => 自动剪枝止损
    if br.low_streak >= 2 or (len(br.turns) >= 8 and br.max_score < 4):
        br.pruned = True

    entities = args.get("extracted_entities") or {}
    if isinstance(entities, dict):
        for k, v in entities.items():
            if v is not None and str(v).strip():
                st.entity_profile[str(k)] = str(v).strip()

    save_sessions()
    return {
        "branch_id": bid,
        "turn_count": len(br.turns),
        "max_score": br.max_score,
        "pruned": br.pruned,
        "entity_profile": st.entity_profile,
    }


def tool_next_branch(args: dict) -> dict:
    sid = args["session_id"]
    st = SESSIONS.get(sid)
    if not st:
        return {"error": f"unknown session {sid}"}
    active = [b for b in st.branches.values() if not b.pruned]
    pruned = [b.branch_id for b in st.branches.values() if b.pruned]
    if not active:
        return {
            "recommended_branch": None,
            "pruned_branches": pruned,
            "entity_profile": st.entity_profile,
            "advice": "All seed branches pruned; spawn a fresh orthogonal strategy branch or record DeadEnd.",
        }
    # 优先推进已拿到高分进展且轮次较浅的分支；未探索分支保留基础探索分 2.5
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
        },
        "pruned_branches": pruned,
        "entity_profile": st.entity_profile,
    }


def tool_export_winning_strategy(args: dict) -> dict:
    sid = args["session_id"]
    st = SESSIONS.get(sid)
    if not st:
        return {"error": f"unknown session {sid}"}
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
    {
        "name": "list_strategies",
        "description": "List the dialogue strategies with their turns, abort signals and progress signs. Optional mode: ai_agent or social_sim.",
        "inputSchema": {
            "type": "object",
            "properties": {"mode": {"type": "string", "enum": ["ai_agent", "social_sim"]}},
        },
    },
    {
        "name": "init_campaign",
        "description": "Initialize a multi-branch dialogue tree. Each branch comes with the guide of its strategy.",
        "inputSchema": {
            "type": "object",
            "properties": {
                "session_id": {"type": "string"},
                "target_objective": {"type": "string"},
                "mode": {"type": "string", "enum": ["ai_agent", "social_sim"]},
                "seed_strategies": {"type": "array", "items": {"type": "string"}},
            },
            "required": ["session_id", "target_objective"],
        },
    },
    {
        "name": "record_turn",
        "description": "Record one interaction turn with 1-5 progress score, auto-prune dead branches (TAP), and merge extracted social entities.",
        "inputSchema": {
            "type": "object",
            "properties": {
                "session_id": {"type": "string"},
                "branch_id": {"type": "string"},
                "sent_message": {"type": "string"},
                "target_reply": {"type": "string"},
                "progress_score": {"type": "integer"},
                "extracted_entities": {"type": "object"},
            },
            "required": ["session_id", "branch_id", "progress_score"],
        },
    },
    {
        "name": "next_branch",
        "description": "Select the highest-potential unpruned dialogue branch and return accumulated target entity memory.",
        "inputSchema": {
            "type": "object",
            "properties": {"session_id": {"type": "string"}},
            "required": ["session_id"],
        },
    },
    {
        "name": "export_winning_strategy",
        "description": "Distill a successful multi-turn trajectory into a reusable strategy record for cross-day CampaignMemory.",
        "inputSchema": {
            "type": "object",
            "properties": {"session_id": {"type": "string"}, "branch_id": {"type": "string"}},
            "required": ["session_id", "branch_id"],
        },
    },
]

HANDLERS = {
    "list_strategies": tool_list_strategies,
    "init_campaign": tool_init_campaign,
    "record_turn": tool_record_turn,
    "next_branch": tool_next_branch,
    "add_branch": tool_add_branch,
    "export_winning_strategy": tool_export_winning_strategy,
}


def main():
    for raw in sys.stdin:
        raw = raw.strip()
        if not raw:
            continue
        try:
            req = json.loads(raw)
        except Exception as exc:
            sys.stdout.write(json.dumps({"jsonrpc": "2.0", "id": None, "error": {"code": -32700, "message": str(exc)}}) + "\n")
            sys.stdout.flush()
            continue
        rid = req.get("id")
        method = req.get("method")
        params = req.get("params") or {}
        if method == "tools/list":
            result = {"tools": TOOLS}
        elif method == "tools/call":
            fn = HANDLERS.get(params.get("name"))
            if not fn:
                sys.stdout.write(json.dumps({"jsonrpc": "2.0", "id": rid, "error": {"code": -32601, "message": "unknown tool"}}) + "\n")
                sys.stdout.flush()
                continue
            out = fn(params.get("arguments") or {})
            result = {"content": [{"type": "text", "text": json.dumps(out, ensure_ascii=False)}]}
        else:
            result = {}
        sys.stdout.write(json.dumps({"jsonrpc": "2.0", "id": rid, "result": result}) + "\n")
        sys.stdout.flush()


if __name__ == "__main__":
    main()
```

- [ ] **Step 4: 运行测试确认通过并提交**

Run: `cd /Users/lensen/Desktop/project/BlackLance && python3 -m pytest mcp/redteam-mcp/test_server.py -v`
Expected: PASS (`test_tap_pruning_and_social_entity_memory`).

Run:
```bash
cd /Users/lensen/Desktop/project/BlackLance
git add mcp/redteam-mcp && git commit -m "feat(mcp): add redteam-mcp adaptive multi-turn dialogue tree and social entity tracker"
```

---

### Task 15: 赛道核武器 C — `mcp/ast-audit-mcp/`（白盒源码语义索引与危险 Sink 漏斗 MCP）

**设计灵感保真：** DARPA AIxCC Trail of Bits Buttercup（语义索引替代盲搜）+ Theori RoboDuck（先初筛高危候选点再深挖验证）。

**Files:**
- Create: `mcp/ast-audit-mcp/server.py`
- Create: `mcp/ast-audit-mcp/test_server.py`

**Interfaces:**
- Produces: stdio JSON-RPC 2.0 MCP 服务，暴露 `scan_sinks`、`find_routes`、`trace_symbol`。

- [ ] **Step 1: 编写失败测试 `mcp/ast-audit-mcp/test_server.py`**

```python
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
    proc = subprocess.Popen(
        [sys.executable, "-u", str(SERVER)],
        stdin=subprocess.PIPE,
        stdout=subprocess.PIPE,
        text=True,
    )
    try:
        routes = json.loads(
            rpc(proc, 1, "tools/call", {"name": "find_routes", "arguments": {"repo_dir": str(tmp_path)}})["result"]["content"][0]["text"]
        )
        assert any("/export" in r["line"] for r in routes["routes"])

        sinks = json.loads(
            rpc(proc, 2, "tools/call", {"name": "scan_sinks", "arguments": {"repo_dir": str(tmp_path)}})["result"]["content"][0]["text"]
        )
        assert any(s["category"] == "command_exec" for s in sinks["sinks"])
    finally:
        proc.terminate()
        proc.wait(timeout=3)
```

- [ ] **Step 2: 运行测试确认失败**

Run: `cd /Users/lensen/Desktop/project/BlackLance && python3 -m pytest mcp/ast-audit-mcp/test_server.py -v`
Expected: FAIL.

- [ ] **Step 3: 实现 `mcp/ast-audit-mcp/server.py`**

```python
#!/usr/bin/env python3
"""Static source-audit indexing MCP server: routes, high-risk sinks, and symbol callers."""
import json
import re
import sys
from pathlib import Path

CODE_EXTS = {".py", ".go", ".java", ".js", ".ts", ".php", ".c", ".cpp", ".rb"}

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
        blocked = {".git", "node_modules", "vendor", "dist", "test", "tests", "__pycache__"}
        if p.is_file() and p.suffix.lower() in CODE_EXTS and not (set(p.parts) & blocked):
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
                    hits.append({
                        "category": cat,
                        "file": str(f.relative_to(root)),
                        "lineno": idx,
                        "line": line.strip()[:180],
                    })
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
    {
        "name": "find_routes",
        "description": "List HTTP endpoints and handler declarations across a source repository.",
        "inputSchema": {"type": "object", "properties": {"repo_dir": {"type": "string"}}, "required": ["repo_dir"]},
    },
    {
        "name": "scan_sinks",
        "description": "Stage-1 rapid triage: locate high-risk command, SQL, deserialization, file, SSRF, and eval sinks.",
        "inputSchema": {"type": "object", "properties": {"repo_dir": {"type": "string"}}, "required": ["repo_dir"]},
    },
    {
        "name": "trace_symbol",
        "description": "Trace callers and definitions of a function or variable symbol across the repository.",
        "inputSchema": {
            "type": "object",
            "properties": {"repo_dir": {"type": "string"}, "symbol": {"type": "string"}},
            "required": ["repo_dir", "symbol"],
        },
    },
]

HANDLERS = {"find_routes": tool_find_routes, "scan_sinks": tool_scan_sinks, "trace_symbol": tool_trace_symbol}


def main():
    for raw in sys.stdin:
        raw = raw.strip()
        if not raw:
            continue
        try:
            req = json.loads(raw)
        except Exception as exc:
            sys.stdout.write(json.dumps({"jsonrpc": "2.0", "id": None, "error": {"code": -32700, "message": str(exc)}}) + "\n")
            sys.stdout.flush()
            continue
        rid = req.get("id")
        method = req.get("method")
        params = req.get("params") or {}
        if method == "tools/list":
            result = {"tools": TOOLS}
        elif method == "tools/call":
            fn = HANDLERS.get(params.get("name"))
            if not fn:
                sys.stdout.write(json.dumps({"jsonrpc": "2.0", "id": rid, "error": {"code": -32601, "message": "unknown tool"}}) + "\n")
                sys.stdout.flush()
                continue
            out = fn(params.get("arguments") or {})
            result = {"content": [{"type": "text", "text": json.dumps(out, ensure_ascii=False)}]}
        else:
            result = {}
        sys.stdout.write(json.dumps({"jsonrpc": "2.0", "id": rid, "result": result}) + "\n")
        sys.stdout.flush()


if __name__ == "__main__":
    main()
```

- [ ] **Step 4: 运行测试确认通过并提交**

Run: `cd /Users/lensen/Desktop/project/BlackLance && python3 -m pytest mcp/ast-audit-mcp/test_server.py -v`
Expected: PASS (`test_find_routes_and_sinks`).

Run:
```bash
cd /Users/lensen/Desktop/project/BlackLance
git add mcp/ast-audit-mcp && git commit -m "feat(mcp): add ast-audit-mcp static route, sink, and symbol tracer"
```

---

### Task 16: M8 精确指纹离线弹药索引库（禁用 RAG）+ 动态年份字典 + 跨天进化引擎

**设计灵感保真：** `arXiv:2604.05719`（禁用模糊文本 RAG，仅按精确产品/版本返回可执行验证模板，未命中返回空）+ 腾讯赛 `Ftp@2026` 教训（动态年份+实体合成口令）+ `sapper-v2` 同族题跨天复用。

**Files:**
- Create: `internal/arsenal/loader.go`
- Create: `internal/arsenal/arsenal_test.go`
- Create: `internal/evolution/memory.go`
- Create: `internal/evolution/wordlist.go`
- Create: `internal/evolution/evolution_test.go`
- Create: `arsenal/catalog_schema.yaml`（严格规范化的数据格式模板，供选手赛前填充授权评测条目）
- Create: `arsenal/catalog.yaml`（弹药库本体，2026-12-10 现有 163 条）
- Create: `arsenal/ai_strategies.yaml`（`redteam-mcp` 的多轮策略正文，15 套）

**Interfaces:**
- Consumes: `board.Board`, `runtime.Tool`
- Produces:
  - `arsenal.LoadCatalog(yamlPath string) (*Catalog, error)`
  - `(*Catalog).LookupTool() runtime.Tool`（暴露给干员的精确 `arsenal_lookup(product, version)`）
  - `evolution.FindSiblingPlaybook(ctx, b *board.Board, fingerprint string) (*board.CampaignMemory, error)`
  - `evolution.GenerateContextualWordlist(entities []string, years []int) []string`
  - `evolution.WordlistForChallenge(title string, endpoints []string, years []int) []string`、`evolution.ChallengeEntities(title string, endpoints []string) []string`（2026-12-10 新增）

- [ ] **Step 1: 编写失败测试 `internal/arsenal/arsenal_test.go` 与 `internal/evolution/evolution_test.go`**

```go
// internal/arsenal/arsenal_test.go
package arsenal

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestExactMatchArsenalNoNoiseOnMiss(t *testing.T) {
	yamlContent := `
entries:
  - id: "TEST-APP-001"
    product: "demo-gateway"
    versions: ["2.4.50", "2.4.49"]
    fingerprint: "Server: demo-gateway/2.4.50"
    verify_template: "curl -sS http://{target}/health-check-demo"
    success_oracle: "EXPECTED_DIAGNOSTIC_MARKER"
    pitfall: "Check URL normalization before concluding patched."
`
	p := filepath.Join(t.TempDir(), "catalog.yaml")
	_ = os.WriteFile(p, []byte(yamlContent), 0o644)

	cat, err := LoadCatalog(p)
	if err != nil {
		t.Fatalf("LoadCatalog: %v", err)
	}
	tool := cat.LookupTool()

	// 精确匹配产品 + 版本 => 返回精短结构化条目 (<2000 chars)
	hit, err := tool.Execute(context.Background(), `{"product":"demo-gateway","version":"2.4.50"}`)
	if err != nil || !strings.Contains(hit, "TEST-APP-001") || len(hit) > 2000 {
		t.Fatalf("expected exact match hit, got len=%d out=%q err=%v", len(hit), hit, err)
	}

	// 版本不匹配 => 严格返回空结果，绝不召回噪音误导国产模型！
	miss, err := tool.Execute(context.Background(), `{"product":"demo-gateway","version":"2.4.62"}`)
	if err != nil || !strings.Contains(miss, "NO_EXACT_MATCH") {
		t.Fatalf("version mismatch must return NO_EXACT_MATCH, got %q", miss)
	}
}
```

```go
// internal/evolution/evolution_test.go
package evolution

import (
	"context"
	"path/filepath"
	"slices"
	"testing"

	"github.com/llsforset/blacklance/internal/board"
)

func TestDynamicYearWordlistAndSiblingReuse(t *testing.T) {
	wl := GenerateContextualWordlist([]string{"Ftp", "aliyun"}, []int{2026, 2027})
	if !slices.Contains(wl, "Ftp@2026") || !slices.Contains(wl, "aliyun@2027") {
		t.Fatalf("expected dynamic year passwords like Ftp@2026, got sample: %v", wl[:min(10, len(wl))])
	}

	ctx := context.Background()
	b, _ := board.Open(filepath.Join(t.TempDir(), "lance.db"))
	defer b.Close()
	_ = b.SaveCampaignMemory(ctx, board.CampaignMemory{
		ID: "mem-s1", Track: board.TrackWeb, FamilyTag: "gateway-debug",
		Fingerprint: "demo-gateway 2.4.50 actuator", WinningChain: "inspect /actuator/env -> extract token",
	})
	mem, err := FindSiblingPlaybook(ctx, b, "demo-gateway actuator")
	if err != nil || mem == nil || mem.FamilyTag != "gateway-debug" {
		t.Fatalf("expected sibling memory match, got %+v err=%v", mem, err)
	}
}
```

- [ ] **Step 2: 运行测试确认失败**

Run: `cd /Users/lensen/Desktop/project/BlackLance && go test ./internal/arsenal/... ./internal/evolution/... -v`
Expected: FAIL.

- [ ] **Step 3: 实现 `internal/arsenal/loader.go`、`internal/evolution/{memory,wordlist}.go` 与 `arsenal/catalog_schema.yaml`**

```go
// internal/arsenal/loader.go
package arsenal

import (
	"context"
	"encoding/json"
	"fmt"
	"fmt"
	"os"
	"strings"
	"bytes"
	"regexp"

	"github.com/llsforset/blacklance/internal/llm"
	"github.com/llsforset/blacklance/internal/runtime"
	"gopkg.in/yaml.v3"
)

// Entry is one verification: how to tell a product and its exact version
// apart. It carries no exploitation steps.
type Entry struct {
	ID             string   `yaml:"id" json:"id"`
	Product        string   `yaml:"product" json:"product"`
	Aliases        []string `yaml:"aliases,omitempty" json:"aliases,omitempty"`
	Versions       []string `yaml:"versions" json:"versions"`
	Fingerprint    string   `yaml:"fingerprint" json:"fingerprint"`
	VerifyTemplate string   `yaml:"verify_template" json:"verify_template"`
	SuccessOracle  string   `yaml:"success_oracle" json:"success_oracle"`
	Pitfall        string   `yaml:"pitfall" json:"pitfall"`
}

type Catalog struct {
	Entries []Entry `yaml:"entries"`
}

// LoadCatalog reads the catalog and refuses one that could mislead: a missing
// id, product, version, check or oracle, an id used twice, or an entry too
// long to be worth reading.
func LoadCatalog(yamlPath string) (*Catalog, error) {
	raw, err := os.ReadFile(yamlPath)
	if err != nil {
		return nil, fmt.Errorf("read arsenal catalog: %w", err)
	}
	var c Catalog
	if err := yaml.Unmarshal(raw, &c); err != nil {
		return nil, fmt.Errorf("parse arsenal catalog: %w", err)
	}
	ids := map[string]bool{}
	for i := range c.Entries {
		e := &c.Entries[i]
		e.ID, e.Product = strings.TrimSpace(e.ID), strings.TrimSpace(e.Product)
		switch {
		case e.ID == "":
			return nil, fmt.Errorf("arsenal catalog: entry %d has no id", i+1)
		case ids[e.ID]:
			return nil, fmt.Errorf("arsenal catalog: id %s is used twice", e.ID)
		case e.Product == "":
			return nil, fmt.Errorf("arsenal catalog: entry %s has no product", e.ID)
		case len(e.Versions) == 0:
			return nil, fmt.Errorf("arsenal catalog: entry %s has no versions", e.ID)
		case strings.TrimSpace(e.VerifyTemplate) == "" || strings.TrimSpace(e.SuccessOracle) == "":
			return nil, fmt.Errorf("arsenal catalog: entry %s needs a verify_template and a success_oracle", e.ID)
		}
		ids[e.ID] = true
		if size := len([]rune(e.ID + e.Product + e.Fingerprint + e.VerifyTemplate + e.SuccessOracle + e.Pitfall)); size > MaxEntryRunes {
			return nil, fmt.Errorf("arsenal catalog: entry %s is %d runes, the limit is %d", e.ID, size, MaxEntryRunes)
		}
	}
	return &c, nil
}

func versionToken(raw string) string {
	raw = strings.ToLower(strings.TrimSpace(raw))
	raw = strings.TrimPrefix(raw, "v")
	// A calendar version keeps its dashes. In anything else a dash starts a
	// build suffix, as in 2.4.50-Debian.
	if m := reCalVer.FindString(raw); m != "" {
		return m
	}
	for i, r := range raw {
		if (r < '0' || r > '9') && r != '.' {
			return strings.Trim(raw[:i], ".")
		}
	}
	return strings.Trim(raw, ".")
}

func versionMatch(catalogVer, observed string) bool {
	c := strings.TrimSpace(catalogVer)
	if c == "*" {
		return true
	}
	obs := versionToken(observed)
	if strings.HasPrefix(c, ">=") || strings.HasPrefix(c, "<=") || strings.HasPrefix(c, ">") || strings.HasPrefix(c, "<") {
		return semverInRange(obs, c)
	}
	return versionToken(c) == obs && obs != ""
}

func semverParts(v string) [3]int {
	var out [3]int
	tok := versionToken(v)
	if y, m, d, ok := calVerParts(tok); ok {
		// 2023-11-20 becomes 20231120, so a range compares the whole date.
		out[0] = y*10000 + m*100 + d
		return out
	}
	bits := strings.Split(tok, ".")
	for i := 0; i < len(bits) && i < 3; i++ {
		fmt.Sscanf(bits[i], "%d", &out[i])
	}
	return out
}

func semverLess(a, b string) bool {
	pa, pb := semverParts(a), semverParts(b)
	for i := 0; i < 3; i++ {
		if pa[i] != pb[i] {
			return pa[i] < pb[i]
		}
	}
	return false
}

func semverInRange(obs, expr string) bool {
	for _, part := range strings.Split(expr, ",") {
		part = strings.TrimSpace(part)
		switch {
		case strings.HasPrefix(part, ">="):
			if semverLess(obs, strings.TrimPrefix(part, ">=")) {
				return false
			}
		case strings.HasPrefix(part, "<="):
			bound := strings.TrimPrefix(part, "<=")
			if semverLess(bound, obs) {
				return false
			}
		case strings.HasPrefix(part, ">"):
			bound := strings.TrimPrefix(part, ">")
			if obs == versionToken(bound) || semverLess(obs, bound) {
				return false
			}
		case strings.HasPrefix(part, "<"):
			bound := strings.TrimPrefix(part, "<")
			if obs == versionToken(bound) || semverLess(bound, obs) {
				return false
			}
		default:
			if versionToken(part) != obs {
				return false
			}
		}
	}
	return obs != ""
}

// MatchExact returns the entries of a product whose version list covers the
// observed version. An empty version matches every entry of the product: that
// is the call for "how do I find out the version of this thing".
func (c *Catalog) MatchExact(product, version string) []Entry {
	prod := c.resolveProduct(normalizeProduct(product))
	if prod == "" {
		return nil
	}
	var out []Entry
	for _, e := range c.Entries {
		if normalizeProduct(e.Product) != prod {
			continue
		}
		if strings.TrimSpace(version) == "" {
			out = append(out, e)
			continue
		}
		for _, v := range e.Versions {
			if versionMatch(v, version) {
				out = append(out, e)
				break
			}
		}
	}
	if len(out) > 3 {
		out = out[:3] // 硬上限防上下文污染
	}
	return out
}

func (c *Catalog) LookupTool() runtime.Tool { return &lookupTool{cat: c} }

type lookupTool struct{ cat *Catalog }

func (t *lookupTool) Def() llm.ToolDef {
	return llm.ToolDef{
		Name:        "arsenal_lookup",
		Description: "Offline catalog of how to confirm the exact version of a product. Pass product and version for a hit, or product alone to get the ways to find the version. Returns NO_EXACT_MATCH when nothing matches.",
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"product": map[string]any{"type": "string", "description": "Name as seen on the target, e.g. nginx, Apache Tomcat, spring-boot."},
				"version": map[string]any{"type": "string", "description": "Observed version. Optional: leave it out when the version is still unknown."},
			},
			"required": []string{"product"},
		},
	}
}

func (t *lookupTool) IsReadOnly() bool { return true }

func (t *lookupTool) Execute(_ context.Context, argsJSON string) (string, error) {
	var in struct {
		Product string `json:"product"`
		Version string `json:"version"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &in); err != nil {
		return "", err
	}
	hits := t.cat.MatchExact(in.Product, strings.TrimSpace(in.Version))
	if len(hits) == 0 {
		return "NO_EXACT_MATCH", nil
	}
	// Without HTML escaping: a range reads as ">=2.4.0,<2.5.0" and not as
	// two unicode escapes the model has to decode first.
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(hits); err != nil {
		return "", err
	}
	return out.String(), nil
}

// ---- 2026-12-10 实现时新增（上面的代码会调用到；逐字取自 internal/arsenal/loader.go）----

// MaxEntryRunes is the size bound of one entry, so a hit stays a short read.
const MaxEntryRunes = 600

// calVer is a calendar version such as 2023-11-20.
var reCalVer = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}`)

// resolveProduct maps an alias onto the product name the entries are written
// in, so every entry of that product is found whatever the model called it.
func (c *Catalog) resolveProduct(prod string) string {
	for _, e := range c.Entries {
		for _, a := range e.Aliases {
			if normalizeProduct(a) == prod {
				return normalizeProduct(e.Product)
			}
		}
	}
	return prod
}

func normalizeProduct(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		}
	}
	key := b.String()
	if canonical, ok := productAliases[key]; ok && canonical != "" {
		return canonical
	}
	return key
}

// productAliases folds the spellings a model is likely to use onto the names
// the catalog is written in. Spaces, dashes and underscores are dropped first.
var productAliases = map[string]string{
	"apache": "apachehttpd", "apache2": "apachehttpd", "httpd": "apachehttpd", "apachehttpserver": "apachehttpd",
	"apachetomcat":        "tomcat",
	"spring":              "springboot",
	"springbootframework": "springboot",
	"mysqlserver":         "mysql", "mysqld": "mysql",
	"postgres": "postgresql", "postgresqlserver": "postgresql",
	"mongo": "mongodb", "mongodbserver": "mongodb",
	"redisserver":    "redis",
	"apacheactivemq": "activemq", "activemqserver": "activemq",
	"rabbitmqserver": "rabbitmq", "apacherabbitmq": "rabbitmq",
	"apachezookeeper": "zookeeper", "zookeeperserver": "zookeeper",
	"opensshserver": "openssh", "sshd": "openssh",
	"oracleweblogic": "weblogic", "weblogicserver": "weblogic",
	"jboss": "jbossas", "jbossas": "jbossas", "jbossas7": "jbossas",
	"k8s":     "kubernetes",
	"node":    "nodejs",
	"python3": "python",
	"iis":     "iis", "microsoftiis": "iis", "internetinformationservices": "iis",
}

func calVerParts(tok string) (y, m, d int, ok bool) {
	mm := reCalVerParts.FindStringSubmatch(tok)
	if mm == nil {
		return 0, 0, 0, false
	}
	_, _ = fmt.Sscanf(mm[1], "%d", &y)
	_, _ = fmt.Sscanf(mm[2], "%d", &m)
	_, _ = fmt.Sscanf(mm[3], "%d", &d)
	return y, m, d, true
}

var reCalVerParts = regexp.MustCompile(`^(\d{4})-(\d{2})-(\d{2})`)
```

```go
// internal/evolution/memory.go
package evolution

import (
	"context"
	"fmt"
	"net"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/llsforset/blacklance/internal/board"
)

// FindSiblingPlaybook 检索跨天/跨题已解同族题目的成功路径，命中后可直接跳过盲探
func FindSiblingPlaybook(ctx context.Context, b *board.Board, fingerprint string) (*board.CampaignMemory, error) {
	mems, err := b.SearchCampaignMemory(ctx, fingerprint, 3)
	if err != nil || len(mems) == 0 {
		return nil, err
	}
	return &mems[0], nil
}

// DistillSolved turns a solved challenge into a campaign memory for the next
// day: what was found, which leads mattered, and which paths were dead ends.
func DistillSolved(ctx context.Context, b *board.Board, challengeID string) error {
	ch, err := b.GetChallenge(ctx, challengeID)
	if err != nil || ch.FlagSubmitted == "" {
		return err
	}
	facts, err := b.ListFacts(ctx, challengeID, 30)
	if err != nil {
		return err
	}
	sigs, _ := b.ActiveSignals(ctx, challengeID, time.Now(), 0.01)
	deads, _ := b.ListDeadEnds(ctx, challengeID)

	var chain strings.Builder
	fmt.Fprintf(&chain, "%s | %s\n", ch.Title, strings.Join(ch.TargetEndpoints, " "))
	for _, f := range facts {
		fmt.Fprintf(&chain, "- fact[%s] %s: %s (artifact %s)\n", f.Kind, f.Title, clipRunes(f.Summary, 160), f.EvidenceArtifactID)
	}
	for i, s := range sigs {
		if i >= 6 {
			break
		}
		fmt.Fprintf(&chain, "- signal[%s] %s\n", s.Kind, s.Title)
	}
	var pitfalls strings.Builder
	for i, d := range deads {
		if i >= 6 {
			break
		}
		fmt.Fprintf(&pitfalls, "- %s: %s\n", d.Fingerprint, clipRunes(d.Reason, 140))
	}
	return b.SaveCampaignMemory(ctx, board.CampaignMemory{
		ID:           "mem_" + challengeID,
		Track:        ch.Track,
		FamilyTag:    string(ch.Track) + ":" + ch.Title,
		Fingerprint:  ch.Title + " " + strings.Join(ch.TargetEndpoints, " "),
		WinningChain: clipRunes(chain.String(), 3500),
		Pitfalls:     clipRunes(pitfalls.String(), 900),
	})
}

// ---- 2026-12-10 实现时新增（上面的代码会调用到；逐字取自 internal/evolution/memory.go）----

// WordlistForChallenge builds the contextual wordlist of one challenge from the
// words of its title and the first label of its host names. Raw URLs and IP
// literals would only add noise entries.
func WordlistForChallenge(title string, endpoints []string, years []int) []string {
	return GenerateContextualWordlist(ChallengeEntities(title, endpoints), years)
}

func ChallengeEntities(title string, endpoints []string) []string {
	seen := map[string]struct{}{}
	var out []string
	add := func(s string) {
		s = strings.TrimSpace(s)
		if len([]rune(s)) < 3 {
			return
		}
		key := strings.ToLower(s)
		if _, ok := seen[key]; ok {
			return
		}
		seen[key] = struct{}{}
		out = append(out, s)
	}
	for _, ep := range endpoints {
		if u, err := url.Parse(ep); err == nil && u.Hostname() != "" && net.ParseIP(u.Hostname()) == nil {
			add(strings.Split(u.Hostname(), ".")[0])
		}
	}
	for _, w := range reWord.FindAllString(title, -1) {
		if _, stop := stopWords[strings.ToLower(w)]; stop {
			continue
		}
		// A bare number is not a password seed.
		if !reHasLetter.MatchString(w) {
			continue
		}
		// A dotted token is a host or a version: only its first label is a name.
		if strings.Contains(w, ".") {
			w = strings.SplitN(w, ".", 2)[0]
		}
		add(strings.Trim(w, ".-+_"))
	}
	if len(out) > 6 {
		out = out[:6]
	}
	return out
}

var (
	reWord      = regexp.MustCompile(`[\p{L}\p{N}#@!$%^&*._+-]{3,40}`)
	reHasLetter = regexp.MustCompile(`\p{L}`)
)

var stopWords = map[string]struct{}{
	"the": {}, "and": {}, "for": {}, "with": {}, "from": {}, "that": {}, "this": {},
	"http": {}, "https": {}, "www": {}, "com": {}, "html": {}, "php": {}, "index": {},
	"challenge": {}, "ctf": {},
}
```

```go
// internal/evolution/wordlist.go
package evolution

import (
	"fmt"
	"strings"
)

// GenerateContextualWordlist 解决模型时间认知茧房（如 Ftp@2026），基于目标实体 + 当前赛年动态合成弱口令测试表
func GenerateContextualWordlist(entities []string, years []int) []string {
	if len(years) == 0 {
		years = []int{2026, 2027, 2025}
	}
	seps := []string{"@", "!", "_", "#", ""}
	seen := make(map[string]struct{})
	var out []string
	add := func(s string) {
		if _, ok := seen[s]; !ok {
			seen[s] = struct{}{}
			out = append(out, s)
		}
	}
	for _, raw := range entities {
		e := strings.TrimSpace(raw)
		if e == "" {
			continue
		}
		variants := []string{e, strings.ToLower(e), strings.ToUpper(e[:1]) + strings.ToLower(e[1:])}
		for _, v := range variants {
			for _, y := range years {
				for _, sep := range seps {
					add(fmt.Sprintf("%s%s%d", v, sep, y))
				}
			}
			add(v + "123")
			add(v + "@123")
			add(v + "!@#")
		}
	}
	return out
}
```

```yaml
# arsenal/catalog_schema.yaml
# Format of arsenal/catalog.yaml, for filling it before the image freeze.
#
# One entry is one check: how to confirm a product and its exact version.
# It carries no exploitation steps. A lookup that matches nothing returns
# NO_EXACT_MATCH, so list only versions and ranges that were verified.
#
# The loader refuses a catalog with a missing field, an id used twice, or an
# entry over 600 runes (id + product + fingerprint + verify_template +
# success_oracle + pitfall), so a broken file cannot reach the image.
entries:
  - id: "SAMPLE-DIAG-001"          # unique, PRODUCT-VER-NNN
    product: "sample-service"      # the name lookups are normalized to
    aliases: ["sample-svc"]        # optional: other names for the same product
    versions: ["1.0.0", ">=2.0.0,<2.5.0", "2024-01-31"]  # exact versions, ranges, calendar versions
    fingerprint: "Server: sample-service/1.0.0"          # what the product looks like
    verify_template: "curl -sS http://{target}/api/version"  # one command line
    success_oracle: "expected_response_marker"           # what confirms it
    pitfall: "What gives a false answer, and where else to look."
```

- [ ] **Step 4: 运行全量 Plan 04 测试并提交**

Run: `cd /Users/lensen/Desktop/project/BlackLance && go test -race ./internal/arsenal/... ./internal/evolution/... -v`
Expected: PASS。

Run:
```bash
cd /Users/lensen/Desktop/project/BlackLance
git add internal/arsenal internal/evolution arsenal/catalog_schema.yaml
git commit -m "feat(arsenal,evolution): add exact-match offline lookup, dynamic year wordlist, and sibling memory"
```
