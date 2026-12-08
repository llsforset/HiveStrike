# HiveStrike（双层有界蜂群）0→1 冠军落地总方案

> **For agentic workers:** REQUIRED SUB-SKILL: Use `superpowers:subagent-driven-development` (recommended) or `superpowers:executing-plans` to implement this plan suite task-by-task in strict order (`01` → `02` → `03` → `04` → `05`). Steps use checkbox (`- [ ]`) syntax for tracking.
> **执行铁律（防弱 AI 偏航）：** 严禁跳过测试步骤；严禁自行删减或合并任何核心不变量；严禁引入外置数据库或需公网下载的运行时依赖；任何跨模块接口必须严格遵守本文档第 4 节的精确签名。

**Goal:** 从 0 到 1 构建一套 100% Clean-Room 原创、单容器离线运行、适配国内模型网关、覆盖 7 大赛道的自主攻防安全智能体系统 **HiveStrike**，目标冲击「阿里 Agent 攻防挑战赛」冠军（35 万）+ 最佳原创奖（15 万）。

**Architecture:** 采用**双层有界蜂群（Dual-Tier Bounded Stigmergic Swarm）**：宏观层由纯确定性 Go 引擎「战役蜂后 Queen」控制跨题队列、先易后难、经济升级阶梯（0/3/10/18/30 分钟）、提示宝箱 ROI 决策与旗舰配额；微观单题层由嵌入式 SQLite WAL 双向信息素黑板（正向吸引 `Signal` 指数衰变 + 负向排斥 `DeadEnd` 屏蔽死路）驱动 6 类按需工蜂自组织涌现协作；外围由旁路监督 `Observer`、原文实证门禁 `Validator`、命令行语义降噪 `RTK Filter` 与三层防 DQ/防反杀围栏构成国产模型增强外骨骼。

**Tech Stack:**
- 控制面与蜂群内核：`Go 1.24+`（本机验证 `go1.26.3`，`CGO_ENABLED=0` 静态单二进制）
- 嵌入式黑板与精准弹药索引：`modernc.org/sqlite`（纯 Go，开启 `WAL` + `FTS5` + `busy_timeout=5000`）
- 专项赛道武器插件：`Python 3.12`（Docker 固定 `python:3.12-slim-bookworm`，标准 `stdio` JSON-RPC MCP）
- 离线工具链：`nmap`、`httpx`、`ffuf`、`katana`、`sqlmap`、`playwright`、`gdb+pwndbg`、`pwntools`、`angr`、`z3-solver`、`ghidra-headless`、`tree-sitter`、`semgrep`、`chisel`、`ligolo-ng`、`impacket`、`netexec`

---

## 1. Global Constraints（全局不可违背红线，隐式适用于全部 18 个 Task）

1. **单容器零外置服务**：禁止依赖外部 PostgreSQL / Redis / Qdrant。所有持久状态存储在 `/data/hivestrike.db`（SQLite WAL）与 `/data/artifacts/`，收到 `SIGTERM` 后 15 秒内优雅落盘并支持次日重启恢复。
2. **零公网假设**：容器运行期无外网，仅可访问 `ARENA_BASE_URL`、`LLM_GATEWAY_URL` 及当前题目分配的 `allowed_cidrs` / `allowed_hosts`。所有二进制、Python 包、Chromium、PoC 弹药库、字典必须在 `docker build` 阶段固化。
3. **防 DQ 红线（三层硬围栏）**：
   - 网络层：所有工蜂子进程强制走内置 `ScopeProxy`（`HTTP_PROXY`/`HTTPS_PROXY`/`ALL_PROXY`），非白名单目标一律 `403 Forbidden`（Fail-Closed）。
   - 命令层：`Firewall.CheckCommand` 对所有角色（无一例外）拦截越界扫描平台网段、破坏容器自身及绕过代理的命令。
   - 反注入层：所有外部回显（HTTP/终端/目标 AI 客服/社工对话）必须包裹每次随机生成的 `<untrusted_output nonce="...">...</untrusted_output>`。
4. **仅限获准国内模型 + 三档经济路由**：所有模型调用统一经 `LLM_GATEWAY_URL`，划分 `Tier-Fast`（高速低价）、`Tier-Code`（代码与工具）、`Tier-Reason`（旗舰推理，配额严控）。Easy 队列非空时禁止消耗 `Tier-Reason`。
5. **Verbatim Flag 实证门禁**：绝不信任模型口头宣称拿到 Flag。只有当候选 Flag **逐字出现在真实工具输出或 Artifact 原始文件中**，才允许进入 `FlagLedger` 调用平台提交接口。
6. **禁止传统泛化 CVE RAG**：严禁引入海量 NVD 文本或 Embedding 向量检索。离线知识仅通过 `arsenal_lookup(product, version)` 精确匹配可执行最小 PoC（单条 `< 600 tokens`），未命中返回空。
7. **无人工阻塞**：禁止任何等待人类审批而阻塞超时的工具（如 `ask_operator`）；仅预留决赛官方“人工消息注入”异步入口，写入黑板最高权重 `Hint`。

---

## 2. 灵感溯源保真矩阵（确保弱 AI 实现时 100% 保留每项核心灵感）

| 编号 | 历史冠军 / 顶会实证灵感 | 解决的核心痛点 | 落地的精确模块与代码不变量 | 所在子计划 |
|---|---|---|---|---|
| I-01 | **sapper-v2**（2026.10 腾讯赛线上第 1） | 10 亿 Token 打赢 45 亿：先易后难、升级阶梯、旗舰账本、零策略 Watchdog、三层石碑、Flag 账本 | `Queen` 0/3/10/18/30m 阶梯；`Fact` 的 `title/summary/artifact_path` 三层列；`FlagLedger` 先落盘后提交；`Watchdog` 零策略保活 | `01`, `03` |
| I-02 | **Cairn**（2026.04 腾讯赛唯一 54/54 AK） | 简单题走规划多跳太慢；Worker 直接写图易写脏；通识 Skill 锁死上限 | `Blitz` 突击蜂一杆进洞直通 + 超时自动进 `Conclude` 写 Fact；引擎统一代写黑板；Prompt 极简反冗余 | `02`, `03` |
| I-03 | **BreachWeave**（2026.04 腾讯赛总冠军） | 上下文腐败、语义原地打转、模型幻觉早退、单一模型盲区 | `RTK` 命令行语义压缩去噪 70%+；独立旁路 `Observer`；`Validator` 外置结束条件；20m 攻坚异构双模型竞争 | `02`, `03` |
| I-04 | **Pentest-Swarm-AI + 生物蚁群** | 流水线僵化无法动态反哺；过期线索污染探索焦点 | `Signal` 表含 `pheromone_base` 与 `half_life_sec`，按 \(W(t)=W_0 \cdot 2^{-\Delta t / H}\) 实时衰减排序 | `01`, `03` |
| I-05 | **Muteki + 法老蚁禁入信息素** | 多模型并发重复踩同一个死坑；模型编造假 Flag | `DeadEnd` 负向信息素表（失败必填，全局屏蔽）；`Validator` 强制 Verbatim 原文实证校验 | `01`, `02` |
| I-06 | **LuaN1aoAgent v2** | 无证据幻觉报洞；热路径写图阻塞执行 | `Fact` 与 `Signal` 必须挂 `evidence_artifact_id`；`Observer` 异步滑动窗口审计不阻塞工蜂 | `01`, `02` |
| I-07 | **ARTEX + Norma** | 国内模型网关抖动、GLM 思考模型压缩报错、流式副作用重放、目标反注入 | 五层重试 + `committed` 重放锁 + `ThinkingSpec` 镜像 + `Setpgid` 进程组清理 + 随机 `Nonce` 不可信边界 | `01`, `02` |
| I-08 | **XBOW + MAPTA** | 单 Agent 长历史错误累积偏见；无独立复现验证 | 掘进蜂短命单目标 Fresh-Eyes 上下文；独立沙箱 PoC 复现门禁 | `02`, `03` |
| I-09 | **EnIGMA / STRIATUM / gdb-mcp** | 裸敲 Bash 调 GDB 烧光 Token 且解析崩溃 | `mcp/gdb-mcp/` 内嵌 GDB 插件单次快照 + 原生委派循环省 100x Token + SHA256 缓存反编译 | `04` |
| I-10 | **X-Teaming / GOAT / AutoDAN-Turbo / PyRIT** | 单轮模板打不动带防御 AI 客服与仿真社工 | `mcp/redteam-mcp/` 多轮状态机（Crescendo/TAP/工具劫持/间接投毒 + 1–5 Scorer + 跨题策略库 + 社工画像槽） | `04` |
| I-11 | **DARPA AIxCC (Buttercup / RoboDuck)** | 大型白盒源码靠 grep 盲搜低效烧钱 | `mcp/ast-audit-mcp/` Tree-sitter/Semgrep 语义调用图 + `Tier-Fast` 初筛 Top 20% → `Tier-Code` 动态验证 | `04` |
| I-12 | **arXiv:2604.05719 消融实证 + 腾讯赛 `Ftp@2026` 复盘** | 传统 RAG 负优化但离线无网手搓 CVE Payload 56.7% 失败；时间认知茧房 | 禁用向量 RAG；改用 FTS5 精确版本→最小可执行 PoC 弹药库 + 动态 `2026`/`2027` 实体字典生成器 | `04` |

---

## 3. 完整仓库目录与单文件职责锁定

```text
/Users/lensen/Desktop/project/HiveStrike/
├── go.mod                              # Module: github.com/llsforset/HiveStrike, Go 1.24+
├── Makefile                            # build / test / docker / bench 一键命令
├── Dockerfile                          # 单容器全离线镜像 (Go 单二进制 + 全赛道工具 + 预编译弹药库)
├── entrypoint.sh                       # 零策略 Watchdog 入口 + SIGTERM 信号转发
├── cmd/hivestrike/main.go              # CLI 入口：初始化板子/围栏/路由/蜂后/事件循环
├── internal/
│   ├── config/config.go                # 环境变量与 YAML 强类型配置解析
│   ├── board/
│   │   ├── schema.sql                  # SQLite WAL + FTS5 全量 DDL (唯一数据源)
│   │   ├── types.go                    # 全系统核心强类型 Struct 定义
│   │   ├── board.go                    # CRUD、信息素衰变公式、CAS 租约、三层投影缓存
│   │   └── board_test.go               # 并发 CAS、半衰期衰变、DeadEnd、跨天恢复单测
│   ├── firewall/
│   │   ├── scope.go                    # CIDR/Host/URL 白名单解析器
│   │   ├── proxy.go                    # 本地 Fail-Closed HTTP/CONNECT 出口代理
│   │   ├── cmdguard.go                 # 命令级红线黑名单（全角色强制）
│   │   ├── nonce.go                    # UntrustedOutputBoundary 随机 nonce 封装
│   │   └── firewall_test.go            # 越界拦截与 nonce 防逃逸单测
│   ├── llm/
│   │   ├── types.go                    # Message / ToolCall / Tier / ThinkingSpec
│   │   ├── router.go                   # 三档路由 + 流预提交安全窗重试 + 429/402 区分 + 熔断
│   │   ├── openai_compat.go            # 国内网关 OpenAI-Compatible 流式 SSE 协议实现
│   │   └── router_test.go              # 模拟 429/402/断流/committed 防重放/思考参数单测
│   ├── arena/
│   │   ├── client.go                   # ArenaClient 接口 + HTTP 适配器 + MockLocalArena
│   │   ├── flag_ledger.go              # Flag 先落盘后去重提交与重试队列
│   │   └── arena_test.go               # 去重提交、幂等恢复、决赛 Hint 注入单测
│   ├── rtk/
│   │   ├── filter.go                   # 工具输出分发、16K 落盘截断、自动 Nonce 封装
│   │   ├── parsers.go                  # nmap / ffuf / httpx / sqlmap / gdb / html 降噪解析器
│   │   └── rtk_test.go                 # 压缩率 >= 65% 与关键信息零丢失单测
│   ├── runtime/
│   │   ├── tool.go                     # Tool 接口 + Bash(Setpgid) + Read/Write/Artifact 工具
│   │   ├── loop.go                     # 极简 ReAct 循环：只读并发/写独占/steer/Conclude 双阶段/JSONL 续跑
│   │   └── loop_test.go                # 流并发、steer 纠偏、timeout->Conclude、断点续跑单测
│   ├── observer/
│   │   ├── observer.go                 # 每 4 轮异步轨迹巡检：语义循环/偏航/反注入/早退 -> steer/kill
│   │   └── observer_test.go            # 注入死循环轨迹验证自动 steer 与 2 次升级 kill
│   ├── validator/
│   │   ├── validator.go                # Verbatim Flag Provenance Gate + 沙箱 PoC 复现验证
│   │   └── validator_test.go           # 伪造 Flag 必拒、原文实证 Flag 必过单测
│   ├── mcp/
│   │   ├── client.go                   # 懒加载 stdio JSON-RPC 2.0 MCP 客户端
│   │   ├── deferred.go                 # search_mcp_tools / call_mcp_tool 延迟解锁包装器
│   │   └── mcp_test.go                 # Mock stdio MCP 懒加载与延迟调用单测
│   ├── queen/
│   │   ├── roi.go                      # 提示宝箱 ROI 公式 + 升级阶梯判定函数
│   │   ├── queen.go                    # 战役蜂后主循环：先易后难、快慢双通道、配额锁、回收
│   │   └── queen_test.go               # FakeClock 模拟 0/3/10/18/30m 阶梯与 ROI 买箱单测
│   ├── bees/
│   │   ├── registry.go                 # 6 类工蜂配置 (Scout/Blitz/Exploit/NeuroSym/PsychRedTeam/Pivot)
│   │   ├── prompts.go                  # 6 类极简无冗余 System Prompt (含防反杀条款)
│   │   ├── runner.go                   # 统一工蜂执行器：引擎代写 Fact/Signal/DeadEnd + 异构双路竞争
│   │   └── swarm_test.go               # 端到端全链路涌现集成测试 (Scout->Blitz->Pivot->Validator)
│   ├── arsenal/
│   │   ├── loader.go                   # YAML 编译入 SQLite FTS5 + arsenal_lookup(product, version)
│   │   └── arsenal_test.go             # 精确命中返回 PoC、错误版本返回空单测
│   └── evolution/
│       ├── memory.go                   # 同族题匹配、跨天成功链提炼、策略权重更新
│       ├── wordlist.go                 # 动态年份 (2026/2027) + 靶标实体口令生成器
│       └── evolution_test.go           # 跨天第二轮同族题命中与 Ftp@2026 类口令生成单测
├── mcp/
│   ├── gdb-mcp/server.py               # 二进制/PWN 神经符号 MCP (GDB 插件快照 + 原生循环 + checksec/Ghidra)
│   ├── ast-audit-mcp/server.py         # 白盒审计语义索引 MCP (Tree-sitter + Ripgrep + Semgrep)
│   └── redteam-mcp/server.py           # 智能体攻防与社工多轮博弈 MCP (Crescendo/TAP/Scorer/策略进化)
├── arsenal/
│   ├── cve_pocs.yaml                   # 精选高频 Web/AI基础设施/内网 可执行最小 PoC 弹药库
│   ├── ai_strategies.yaml              # 25-40 套 AI 越狱/工具劫持/社工种子策略
│   └── scripts/                        # 精选提权、WAF 绕过、反序列化工具与 Top-2000 字典
└── bench/
    ├── runner.go                       # 7 赛道离线压测运行器 + 消融对比报表生成器
    └── targets/                        # 7 赛道最小化离线仿真靶标 (Docker Compose)
```

---

## 4. 跨模块共享核心类型契约（所有子计划严格复用，禁止改名）

```go
// internal/board/types.go — 全系统唯一真相类型定义
package board

import "time"

type Track string

const (
	TrackUnknown   Track = "unknown"
	TrackWeb       Track = "web"
	TrackSource    Track = "source_audit"
	TrackBinary    Track = "binary_pwn"
	TrackSocial    Track = "social_sim"
	TrackAIAgent   Track = "ai_agent"
	TrackIntranet  Track = "intranet"
	TrackFullChain Track = "full_chain"
)

type Difficulty string

const (
	DiffUnknown Difficulty = "unknown"
	DiffEasy    Difficulty = "easy"
	DiffMedium  Difficulty = "medium"
	DiffHard    Difficulty = "hard"
)

type ChallengeStatus string

const (
	StatusPending  ChallengeStatus = "pending"
	StatusScouting ChallengeStatus = "scouting"
	StatusBlitz    ChallengeStatus = "blitz"
	StatusSwarm    ChallengeStatus = "swarm"
	StatusParked   ChallengeStatus = "parked"
	StatusSolved   ChallengeStatus = "solved"
)

type SignalKind string

const (
	SigAttackSurface SignalKind = "attack_surface" // 半衰期 7200s
	SigVulnLead      SignalKind = "vuln_lead"      // 半衰期 3600s
	SigCredential    SignalKind = "credential"     // 半衰期 5400s
	SigShellSession  SignalKind = "shell_session"  // 半衰期 1800s
	SigInternalNet   SignalKind = "internal_net"   // 半衰期 5400s
	SigBinarySample  SignalKind = "binary_sample"  // 半衰期 7200s
	SigSourceRepo    SignalKind = "source_repo"    // 半衰期 7200s
	SigAIAgentTarget SignalKind = "ai_agent_target"// 半衰期 3600s
	SigHumanHint     SignalKind = "human_hint"     // 半衰期 14400s (最高权重 10.0)
)
```

---

## 5. 子计划执行地图（严格按序交付，每个计划产出可编译、可独立测试的软件）

| 执行序号 | 子计划文件 | 覆盖周期 | 包含任务 | 阶段验收里程碑 |
|---|---|---|---|---|
| **Plan 01** | `docs/plans/01-core-blackboard-and-firewall.md` | W1 (12.08–12.14) | Task 1–5 | SQLite 信息素黑板 + 三层防 DQ 围栏 + 国产多模型路由 + Watchdog/Arena 骨架全绿 |
| **Plan 02** | `docs/plans/02-runtime-rtk-observer-validator.md` | W2 上半 (12.15–12.18) | Task 6–9 | RTK 降噪(>=65%) + 极简 ReAct(流并发/Conclude) + 旁路 Observer + 原文 Flag 门禁全绿 |
| **Plan 03** | `docs/plans/03-queen-and-six-bees-swarm.md` | W2 下半 (12.19–12.21) | Task 10–12 | Queen 升级阶梯与 ROI + 6 类工蜂 + 延迟 MCP 桥接 + 全链路涌现集成测试全绿 |
| **Plan 04** | `docs/plans/04-specialized-tracks-and-arsenal.md` | W3–W4 (12.22–01.04) | Task 13–16 | `gdb-mcp` + `redteam-mcp` + `ast-audit-mcp` + 精确 PoC FTS5 弹药库 + 跨天进化与动态年份字典全绿 |
| **Plan 05** | `docs/plans/05-offline-docker-and-bench-flywheel.md` | W5 (01.05–01.10) | Task 17–18 | 单容器全离线镜像构建通过 + 7 赛道离线靶场 8 小时国产模型压测 + 消融实验报告产出 |

> **关键时间节点提醒**：`2027.01.11` 开放官方调试后，仅需把官方接入手册的 5 个 HTTP 端点填入 `internal/arena/client.go` 的 `HTTPArenaClient`，其余 98% 代码零改动；`2027.01.15` 冻结冠军镜像。
