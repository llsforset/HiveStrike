# BlackLance（双层有界特遣队）0→1 冠军落地总方案

> **For agentic workers:** REQUIRED SUB-SKILL: Use `superpowers:subagent-driven-development` (recommended) or `superpowers:executing-plans` to implement this plan suite task-by-task in strict order (`01` → `02` → `03` → `04` → `05`). Steps use checkbox (`- [ ]`) syntax for tracking.
> **执行铁律（防弱 AI 偏航）：** 严禁跳过测试步骤；严禁自行删减或合并任何核心不变量；严禁引入外置数据库或需公网下载的运行时依赖；任何跨模块接口必须严格遵守本文档第 4 节的精确签名。

**Goal:** 从 0 到 1 构建一套 100% Clean-Room 原创、单容器离线运行、适配国内模型网关、覆盖 7 大赛道的自主攻防安全智能体系统 **BlackLance**，目标冲击「阿里 Agent 攻防挑战赛」冠军（35 万）+ 最佳原创奖（15 万）。

**Architecture:** 采用**双层有界特遣队（Dual-Tier Bounded BoardMediated Squad）**：宏观层由纯确定性 Go 引擎「战役指挥官 Commander」控制跨题队列、开赛快筛、先易后难、经济升级阶梯（按**活跃执行秒**计 0/3/10/18/30 分钟，隔夜停机不计入）、提示宝箱 ROI、终局解冻与旗舰配额；微观单题层由嵌入式 SQLite WAL 双向优先级黑板（正向吸引 `Signal` 指数衰变 + CAS 租约 + 失败降权 + 负向排斥 `DeadEnd`）驱动最多 `MaxOperatorsPerChallenge` 只干员并行；外围由旁路监督 `Observer`、原文实证门禁 `Validator`、命令行语义降噪 `RTK Filter`、流式三档模型路由与三层防 DQ/防反杀围栏构成国产模型增强外骨骼。

> **2026-12-09 修订锁：** 下文与子计划 `01`–`05` 若与本节第 6 节冲突，**以第 6 节和已修订的代码契约为准**。实现时禁止回退到「整行 Upsert 覆盖运行时状态 / `challenge_id=global` / 单题单干员死磕 `sigs[0]` / 用隔夜挂钟判 30 分钟 / 子进程继承全部环境变量」。

> **2026-12-10 实现增补：** 代码已按 01–05 落地，落地时新增或收紧的契约记在第 6.8 节。第 1 节第 3 条里 `/proc/*/environ` 一项，在启用权限分离后改由文件权限保证，见 6.2。子计划正文的代码块已在 2026-12-10 按实现同步过（做法和核对记录见 `docs/STATUS.md`），之后仍然以代码和第 6 节为准；每个子计划顶部列出了本计划和设计不一样的地方。镜像里实际装了什么见 `docs/STATUS.md`。

**Tech Stack:**
- 控制面与特遣小队内核：`Go 1.24+`（本机验证 `go1.26.3`，`CGO_ENABLED=0` 静态单二进制）
- 嵌入式黑板与精准弹药索引：`modernc.org/sqlite`（纯 Go，开启 `WAL` + `FTS5` + `busy_timeout=5000`）
- 专项赛道武器插件：`Python 3.12`（Docker 固定 `python:3.12-slim-trixie`，标准 `stdio` JSON-RPC MCP）
- 离线工具链（必须在 `docker build` 固化，见 Plan 05 的固定版本与校验和）：`nmap`、`httpx`、`ffuf`、`katana`、`sqlmap`、`playwright`+Chromium、`gdb`、`pwntools`、`angr`、`z3-solver`、`ROPgadget`/`ropper`、`rizin`、`tree-sitter`、`semgrep`（离线规则包）、`jadx`、`chisel`、`ligolo-ng`、`impacket`、`netexec`、`proxychains4`、`socat`、`openssh-client`。完整 Ghidra 默认不进镜像（体积与启动成本过高），反编译走 `rizin`。这一栏是计划清单；镜像里实际装了哪些、哪些没装成，以 `docs/STATUS.md` 为准。

---

## 1. Global Constraints（全局不可违背红线，隐式适用于全部 18 个 Task）

1. **单容器零外置服务**：禁止依赖外部 PostgreSQL / Redis / Qdrant。所有持久状态存储在 `/data/blacklance.db`（SQLite WAL）与 `/data/artifacts/`，收到 `SIGTERM` 后先取消干员、最多再等 8 秒，然后 `wal_checkpoint(TRUNCATE)`，**15 秒内**落盘并支持次日重启恢复。父上下文已取消时禁止再发起 `Conclude` LLM 调用。
2. **零公网假设**：容器运行期无外网，仅可访问 `ARENA_BASE_URL`、`LLM_GATEWAY_URL` 及当前题目分配的 `allowed_cidrs` / `allowed_hosts`。所有二进制、Python 包、Chromium、PoC 弹药库、字典必须在 `docker build` 阶段固化。
3. **防 DQ 红线（三层硬围栏）**：
   - 网络层：内置 Fail-Closed HTTP 代理 **和** SOCKS5 代理。放行判定发生在 **DNS 解析之后的 IP** 上；硬拒绝（平台主机、模型网关主机、`169.254.169.254/32`、链路本地）优先于白名单。`Bash` 只注入代理变量，不继承主进程环境。
   - 命令层：`Firewall.CheckCommand(cmd, scope)` 对所有角色拦截灾难命令、清代理、显式写出的越界主机/IP、以及 `/8` `/16` 大网段扫描。这是进程内围栏，不能替代解析后 IP 校验。
   - 反注入层：所有外部回显（HTTP/终端/MCP/目标 AI 客服/社工对话）必须包裹每次随机生成的 `<untrusted_output nonce="...">...</untrusted_output>`。
   - 凭据层：子进程环境与 `read_file` 都不可读 `ARENA_TOKEN`、模型 API Key、`/app/config.yaml`、`/data/blacklance.db`。`/proc/*/environ` 分两种情况：子进程与引擎同用户时由命令围栏拒绝；引擎为 root 且降权生效时，引擎自己的 environ 靠文件权限已读不到，命令放行，因为读靶标进程的环境是取 Flag 的正当手段（见 6.2、6.8）。
4. **仅限获准国内模型 + 三档经济路由**：所有模型调用统一经 `LLM_GATEWAY_URL`（profile 未填 `base_url` 时用它），划分 `Tier-Fast`、`Tier-Code`、`Tier-Reason`。Easy 或尚未定级（`unknown`）队列非空时禁止消耗 `Tier-Reason`。调用必须走 SSE 流式，带单 chunk 空闲超时；**已收到首个内容/工具增量后禁止重放**。同档候选全部熔断时才允许 `reason → code → fast` 降级，禁止反向升档。
5. **Verbatim Flag 实证门禁**：绝不信任模型口头宣称拿到 Flag。只有当候选 Flag **逐字出现在该题 Artifact 原始文件中**，才允许进入 `FlagLedger`。`pending` 提交必须可重试。Flag 正则来自配置 `FLAG_REGEX`，禁止在代码里写死单一前缀。
6. **禁止传统泛化 CVE RAG**：严禁引入海量 NVD 文本或 Embedding 向量检索。离线知识仅通过 `arsenal_lookup(product, version)` 做产品归一化 + 精确版本/范围匹配，返回可执行最小验证条目（单条 `< 600 tokens`），未命中返回 `NO_EXACT_MATCH`。
7. **无人工阻塞**：禁止任何等待人类审批而阻塞超时的工具（如 `ask_operator`）；仅预留决赛官方“人工消息注入”异步入口，写入黑板最高权重 `Hint`，并立即解除该题 `parked`。
8. **题目运行时状态列级更新**：平台同步只能更新题面元数据（标题、描述、入口、CIDR、分值、提示标价）。`track` / `difficulty` / `status` / `hint_unlocked` / `active_elapsed_sec` / `flag_submitted` 只能由对应的列级函数修改。禁止用整行 `Upsert` 回写干员手里的旧快照。
9. **时间口径**：升级阶梯、开箱、挂起使用 `active_elapsed_sec`（仅在该题有干员运行的 Tick 上累加）。优先级半衰期仍按信号 `created_at` 的挂钟衰减。隔夜停机不得把未解题一次性打进 `parked`。
10. **特遣小队调度不变量**：开赛对待定级题走独立快筛通道（不占解题并发名额）。解题阶段单题最多 `MaxOperatorsPerChallenge` 名干员，每只必须 `ClaimSignalLease` 不同信号；无进展退出时对该信号 `priority_base *= 0.4` 或在证伪时 `ResolveSignal`。全员挂起且仍有 `parked` 题时进入终局解冻，而不是空转。
11. **证据归属**：MCP/Bash/后台任务产出的 Artifact 的 `challenge_id` 必须是真实题目 ID。禁止 `global` 占位。Validator 拒绝跨题 Artifact。

---

## 2. 灵感溯源保真矩阵（确保弱 AI 实现时 100% 保留每项核心灵感）

| 编号 | 历史冠军 / 顶会实证灵感 | 解决的核心痛点 | 落地的精确模块与代码不变量 | 所在子计划 |
|---|---|---|---|---|
| I-01 | **sapper-v2**（2026.10 腾讯赛线上第 1） | 10 亿 Token 打赢 45 亿：先易后难、升级阶梯、旗舰账本、零策略 Watchdog、三层石碑、Flag 账本 | `Commander` 按 `active_elapsed_sec` 走 0/3/10/18/30m 阶梯；`Fact` 三层列；`FlagLedger` 先落盘后提交并重试 `pending`；`Watchdog` 只在非 0 退出时拉起 | `01`, `03`, `05` |
| I-02 | **Cairn**（2026.04 腾讯赛唯一 54/54 AK） | 简单题走规划多跳太慢；Worker 直接写图易写脏；通识 Skill 锁死上限 | `Blitz` 快攻手一杆进洞直通 + 超时自动进 `Conclude` 写 Fact；引擎统一代写黑板；Prompt 极简反冗余 | `02`, `03` |
| I-03 | **BreachWeave**（2026.04 腾讯赛总冠军） | 上下文腐败、语义原地打转、模型幻觉早退、单一模型盲区 | `RTK` 命令行语义压缩去噪 70%+；独立旁路 `Observer`；`Validator` 外置结束条件；20m 攻坚异构双模型竞争 | `02`, `03` |
| I-04 | **Pentest-Squad-AI + 生物蚁群** | 流水线僵化无法动态反哺；过期线索污染探索焦点 | `Signal` 表含 `priority_base` 与 `half_life_sec`，按 \(W(t)=W_0 \cdot 2^{-\Delta t / H}\) 实时衰减排序 | `01`, `03` |
| I-05 | **Muteki + 法老蚁禁入优先级** | 多模型并发重复踩同一个死坑；模型编造假 Flag | `DeadEnd` 负向优先级表（失败必填，全局屏蔽）；`Validator` 强制 Verbatim 原文实证校验 | `01`, `02` |
| I-06 | **LuaN1aoAgent v2** | 无证据幻觉报洞；热路径写图阻塞执行 | `Fact` 与 `Signal` 必须挂 `evidence_artifact_id`；`Observer` 异步滑动窗口审计不阻塞干员 | `01`, `02` |
| I-07 | **ARTEX + Norma** | 国内模型网关抖动、GLM 思考模型压缩报错、流式副作用重放、目标反注入 | 五层重试 + `committed` 重放锁 + `ThinkingSpec` 镜像 + `Setpgid` 进程组清理 + 随机 `Nonce` 不可信边界 | `01`, `02` |
| I-08 | **XBOW + MAPTA** | 单 Agent 长历史错误累积偏见；无独立复现验证 | 掘进干员短命单目标 Fresh-Eyes 上下文；独立沙箱 PoC 复现门禁 | `02`, `03` |
| I-09 | **EnIGMA / STRIATUM / gdb-mcp** | 裸敲 Bash 调 GDB 烧光 Token 且解析崩溃 | `mcp/gdb-mcp/` 内嵌 GDB 插件单次快照 + 原生委派循环省 100x Token + SHA256 缓存反编译 | `04` |
| I-10 | **X-Teaming / GOAT / AutoDAN-Turbo / PyRIT** | 单轮模板打不动带防御 AI 客服与仿真社工 | `mcp/redteam-mcp/` 多轮状态机（Crescendo/TAP/工具劫持/间接投毒 + 1–5 Scorer + 跨题策略库 + 社工画像槽） | `04` |
| I-11 | **DARPA AIxCC (Buttercup / RoboDuck)** | 大型白盒源码靠 grep 盲搜低效烧钱 | `mcp/ast-audit-mcp/` Tree-sitter/Semgrep 语义调用图 + `Tier-Fast` 初筛 Top 20% → `Tier-Code` 动态验证 | `04` |
| I-12 | **arXiv:2604.05719 消融实证 + 腾讯赛 `Ftp@2026` 复盘** | 传统 RAG 负优化但离线无网手搓 CVE Payload 56.7% 失败；时间认知茧房 | 禁用向量 RAG；改用 FTS5 精确版本→最小可执行 PoC 弹药库 + 动态 `2026`/`2027` 实体字典生成器 | `04` |

---

## 3. 完整仓库目录与单文件职责锁定

```text
/Users/lensen/Desktop/project/BlackLance/
├── go.mod                              # Module: github.com/llsforset/blacklance, Go 1.24+
├── Makefile                            # build / test / docker / bench 一键命令
├── config.example.yaml                 # 镜像内默认配置；密钥只走环境变量
├── Dockerfile                          # 单容器全离线镜像 (Go 单二进制 + 固定版本工具链 + 校验和)
├── entrypoint.sh                       # 零策略 Watchdog 入口 + SIGTERM 信号转发
├── cmd/blacklance/main.go              # CLI 入口：初始化板子/围栏/路由/指挥官/事件循环
├── internal/
│   ├── config/config.go                # 环境变量与 YAML 强类型配置解析
│   ├── board/
│   │   ├── schema.sql                  # SQLite WAL + FTS5 全量 DDL (唯一数据源)
│   │   ├── types.go                    # 全系统核心强类型 Struct 定义
│   │   ├── board.go                    # CRUD、优先级衰变公式、CAS 租约、三层投影缓存
│   │   └── board_test.go               # 并发 CAS、半衰期衰变、DeadEnd、跨天恢复单测
│   ├── firewall/
│   │   ├── scope.go                    # 白名单 + 硬拒绝；判定解析后的 IP
│   │   ├── proxy.go                    # Fail-Closed HTTP/CONNECT，拨号前复检 IP
│   │   ├── socks.go                    # 本地 SOCKS5 CONNECT，与 HTTP 代理共用 Scope
│   │   ├── cmdguard.go                 # 命令级红线 + 字面量主机/大网段扫描拦截
│   │   ├── nonce.go                    # UntrustedOutputBoundary 随机 nonce 封装
│   │   └── firewall_test.go            # 越界、DNS 重绑定、nonce、大网段扫描单测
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
│   │   ├── tool.go                     # Bash(最小环境+输出上限) + Read(路径牢笼) + Write
│   │   ├── bg.go                       # 挑战级托管后台进程：bg_start / bg_logs / bg_stop
│   │   ├── loop.go                     # ReAct：压缩历史、Steer 前置、父取消不 Conclude、JSONL 修复
│   │   └── loop_test.go                # steer、timeout->Conclude、父取消立即停、断点续跑单测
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
│   ├── commander/
│   │   ├── roi.go                      # 提示宝箱 ROI 公式 + 升级阶梯判定函数
│   │   ├── commander.go                    # 战役指挥官主循环：先易后难、快慢双通道、配额锁、回收
│   │   └── commander_test.go               # FakeClock 模拟 0/3/10/18/30m 阶梯与 ROI 买箱单测
│   ├── operators/
│   │   ├── registry.go                 # 6 类干员配置 (Scout/Blitz/Exploit/NeuroSym/PsychRedTeam/Pivot)
│   │   ├── prompts.go                  # 6 类极简无冗余 System Prompt (含防反杀条款)
│   │   ├── runner.go                   # 统一干员执行器：引擎代写 Fact/Signal/DeadEnd + 异构双路竞争
│   │   └── squad_test.go               # 端到端全链路涌现集成测试 (Scout->Blitz->Pivot->Validator)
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
	StatusSquad    ChallengeStatus = "squad"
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
| **Plan 01** | `docs/plans/01-core-blackboard-and-firewall.md` | W1 (12.08–12.14) | Task 1–5 | SQLite 优先级黑板 + 三层防 DQ 围栏 + 国产多模型路由 + Watchdog/Arena 骨架全绿 |
| **Plan 02** | `docs/plans/02-runtime-rtk-observer-validator.md` | W2 上半 (12.15–12.18) | Task 6–9 | RTK 降噪(>=65%) + 极简 ReAct(流并发/Conclude) + 旁路 Observer + 原文 Flag 门禁全绿 |
| **Plan 03** | `docs/plans/03-commander-and-six-operators-squad.md` | W2 下半 (12.19–12.21) | Task 10–12 | Commander 升级阶梯与 ROI + 6 类干员 + 延迟 MCP 桥接 + 全链路涌现集成测试全绿 |
| **Plan 04** | `docs/plans/04-specialized-tracks-and-arsenal.md` | W3–W4 (12.22–01.04) | Task 13–16 | `gdb-mcp` + `redteam-mcp` + `ast-audit-mcp` + 精确 PoC FTS5 弹药库 + 跨天进化与动态年份字典全绿 |
| **Plan 05** | `docs/plans/05-offline-docker-and-bench-flywheel.md` | W5 (01.05–01.10) | Task 17–18 | 单容器全离线镜像构建通过 + 7 赛道离线靶场 8 小时国产模型压测 + 消融实验报告产出 |

> **关键时间节点提醒**：`2027.01.11` 开放官方调试后，只改 `internal/arena/client.go` 的 `HTTPClient` 路径与 JSON 字段，并对照手册核对 Flag 正则与白名单字段。其余特遣小队、围栏、黑板不要为对接平台重写。`2027.01.15` 冻结冠军镜像。

---

## 6. 修订契约（2026-12-09 制定，2026-12-10 起逐日增补，最近一次是 2026-12-16 的 6.16；子计划代码必须与此一致）

这些函数名是跨计划接口。子计划里的旧代码块已经按此改写；若实现时发现残留旧写法，改代码，不要改回旧写法。代码已经落地：与代码不一致的地方以代码为准，并回来改这一节。

### 6.1 黑板

- `UpsertChallenge`：插入新题；冲突时**只更新** `title/description/target_endpoints_json/allowed_cidrs_json/base_points/hint_cost`。
- 运行时列单独写：`SetStatus`、`SetClassification`、`MarkSolved`、`MarkHintUnlocked`、`AddActiveElapsed`、`SetActiveElapsed`、`AddBudgetBonus`、`DecaySignalPriority`。
- `challenges` 增加 `active_elapsed_sec`、`budget_bonus_sec`。阶梯用前者，终局加时用后者。
- `GetChallenge` 按主键查询，禁止 `ListChallenges` 后线性扫描。
- `RenderCompactBoard` 必须包含截断后的题面 `description`（上限 4000 个 rune）和最多 3 条同族 `CampaignMemory`。缓存键是 `board_version + now.Unix()/60`。
- `campaign_memory_fts` 使用 `tokenize='trigram'`。`Open` 若因分词器失败，降级到 `unicode61` 并重放 schema 一次。`sanitizeFTSQuery` 保留 Unicode 字母和数字。
- `Open` 维持 `SetMaxOpenConns(1)`。禁止在未 `Close` 完 `Rows` 时嵌套查询。
- `guard_events` 表记录围栏的每一次拒收（`kind` 取 `cmd_guard`、`scope_dial`、`socks_deny`，另有 `challenge_id`、`detail`），由装配层挂在 `Scope.OnDeny` 上的落库 sink 写入，运行报告按 `kind` 计数。`token_ledger` 按 `operator_id` 建索引。

### 6.2 围栏

- `(*Scope).DenyHosts` 记录平台主机与网关主机。`AllowDial(host string, ips []net.IP) bool`：任一 IP 落在硬拒绝网段则拒绝，包括主机名在白名单但解析到 `169.254.169.254` 的情况。
- HTTP 代理的 `DialContext` 先解析再 `AllowDial`，然后拨号到**已判定的 IP**。
- `StartSOCKS5(listenAddr, scope)` 与 HTTP 代理并存。Bash 同时设置 `ALL_PROXY=socks5://...` 与 `HTTP(S)_PROXY`。
- `CheckCommand(cmd string, scope *Scope) error`。无主机字面量的本地命令放行；命令里出现的主机/IP 必须被 scope 允许；前缀长度 `<=16` 的 IPv4 CIDR 拒绝。
- 命令里的主机名只在明确的上下文里当作主机：URL 的 authority、`host:` 头、网络工具或 `--url`/`--host` 一类开关后面、`user@host`，以及后缀在已知顶级域名表里的点分词。`exploit.py`、`scipy.io`、`req.id` 不是主机。Plan 01 代码块里那条 `reDNSName` 把任何带点的词都当主机，会让 `python3 exploit.py` 被拒，不要照抄；实现见 `internal/firewall/cmdguard.go`。
- 清代理的规则必须真的能匹配：`\b` 不会落在 `-` 前面，`\b--noproxy\b` 永远匹配不到。实现见 `proxyStripPatterns`。
- 平台主机、模型网关主机和每个 `base_url` 的主机名都进 `DenyHosts`。它们对干员是硬拒绝，不是「不在白名单」。
- `/proc` 与 `environ` 同时出现时默认拒绝（同用户下能读到引擎的令牌和密钥）。引擎为 root 且降权确实生效时，装配层调用 `firewall.SetCredentialIsolation(true)`，这条规则关闭：引擎的 environ 靠文件权限已经读不到，而读靶标进程的环境是取 Flag 的正当手段。
- 进程内围栏挡不住自写 socket。方案不假装它是完整网络命名空间。命令字面量扫描 + 代理解析后复检是本仓库要落地的两层。

### 6.3 模型路由

- `ModelProfile` 增加 `Family`（如 `deepseek`/`qwen`/`glm`/`kimi`）。`BaseURL` 为空时用 `LLM_GATEWAY_URL`。
- 请求带 `"stream": true`。响应不是 `text/event-stream` 时按一次性 JSON 解析，保证现有单测网关仍可用。
- SSE 读循环的空闲超时 45 秒。已经收到 content 或 tool-call 增量后，错误标记 `Committed=true`，路由器不得重试该次请求。
- 思考字段 `reasoning_content` 只记入响应，**不写回**后续 messages。
- 每个 profile 用 `MaxConcurrency` 信号量。未配置则默认 2。
- `PinnedProfileID` 非空时只调用该 profile。未钉住时，同档全部在冷却中才继续 `reason→code→fast`，禁止升档。
- 思考开关有两种写法，网关只认其中一种，profile 只发送自己配置的那一个：`thinking_type`（发 `thinking.type`，DeepSeek、智谱）和 `enable_thinking`（百炼）。两个都不填就不发，用网关默认。通义 `qwen4`、`qwen3.8` 系列默认开思考，快速档要显式写 `enable_thinking: false`。两个同时填是配置错误，`Validate` 拒绝，因为不知道网关会听哪一个。
- 一次调用的总时长上限是 10 分钟（`maxCallTime`）。挂死的流由 45 秒的空闲超时更早拦住，跑飞的干员由它自己的预算拦住。原来的 180 秒会把推理档的长思考从中间切断。
- `Complete` 把最后一个错误一并包进 `ErrExhausted`，调用方用 `LostAnswer(err)` 判断这次调用是不是「丢了回答」：流在提交之后断开，或者连接根本没带上任何东西。额度用尽、请求本身无效、服务端报错都不算。
- `stream_usage` 只在网关接受 OpenAI 的 `stream_options` 时打开（百炼需要它才返回用量）。流里 `usage` 为 `null` 的块被忽略；`prompt_tokens > 0` 的用量块才覆盖估算值。

### 6.4 执行内核

- Bash 环境只保留 `PATH/HOME/LANG/LC_ALL/TERM/TZ/TMPDIR/PLAYWRIGHT_BROWSERS_PATH` 和代理变量（`ScopedEnv`）。`HOME` 指向该干员的工作目录；回环地址走 `NO_PROXY` 绕过代理，隧道和监听器都在回环上。
- 标准输出使用 4MB 上限缓冲，超出部分截断并注明。
- `read_file` 的路径必须落在该干员 `workDir` 或本题 `artifacts` 目录。拒绝 `config.yaml`、数据库文件、`/proc`。
- 提供 `write_file`，以及挑战级 `bg_start` / `bg_logs` / `bg_stop`。后台进程挂在题目取消函数上，题目结束或 `SIGTERM` 时按进程组杀掉。
- 每轮调用模型**之前**先把 `steerQ` 拼进一条 user 消息。
- 估算上下文（含工具定义）超过窗口 70% 时，把旧消息折叠成一条摘要（工具结果压成 `artifact_id` 引用和一行摘要，上一次的摘要带入），保留 system、任务和最近 4 轮完整消息。一轮是一条 assistant 消息加回答它的全部 tool 结果；4 轮不足 8 条消息时保留 8 条。尾部不以失去请求的 tool 结果开头，网关会以 400 拒绝这样的历史。
- 丢了回答的请求由执行内核重发：`complete` 隔 2 秒、4 秒再发同一请求，连续最多 2 次；路由器自己仍然不重放已提交的流。回答完整之前不执行任何东西，所以重发没有副作用。真实网关跑一整天，断流和空连接是常态，不重发就等于每次都折掉一名干员。
- `finish_reason` 为 `length` 的回答被 `max_tokens` 截断了：其中的工具调用一个都不执行，逐个以 `[TRUNCATED]` 作为 tool 结果回填（没有工具调用时作为 user 消息），告诉模型少说。思考 token 在多数网关计入 `max_tokens`，所以被截的通常是思考型模型。连续截断最多这样处理 2 次，之后按普通回答对待。
- 加载 JSONL 时，若最后一条 assistant 带有尚未回答的 `tool_calls`，补一条占位 tool 结果再追加 `[RESUMED]`。
- 每名干员的对话逐条写到 `<工作目录>/.operators/<干员 id>/transcript.jsonl`，目录由内核创建。之前没有任何地方创建这个目录，打开文件失败又被静默忽略，所以对话记录从来没有写出来过；赛后排查一名干员为什么没做出来，靠的就是它。
- `Run` 只有在干员自己的预算超时且父 `ctx` 仍存活时进入 `Conclude`。父取消（已解题、`SIGTERM`、Observer kill）立即返回。
- 权限分离：引擎是 root、`operator_user`（默认 `operator`）存在且系统里有 `setpriv` 时，模型能操纵的子进程（bash 工具、后台进程、MCP 服务）一律经 `setpriv --reuid --regid --clear-groups` 降为该用户；缺任何一条就保持引擎自己的用户，并在启动日志和报告里写明 `privilege separation: none`。装配层据此调用 `firewall.SetCredentialIsolation`，并把 `config.yaml`、数据库及其 WAL/SHM 改成仅引擎用户可读（`operator` 读得到就再收一次权限）。 是否读得到由 `operator` 用户自己回答（经同一个降权前缀执行 `test -r`）。挂载进容器的文件保持宿主机权限，通常是 0644，收不了权限时就告警；令牌写在 `config.yaml` 里而 `operator` 仍读得到时，`-check` 以 2 退出。令牌可以改走环境变量 `ARENA_TOKEN`：子进程的环境是白名单，拿不到它。

### 6.5 指挥官与干员

- `Commander.Tick(ctx, now, delta)`。`delta` 只加到**当前有干员在跑**的题目的 `active_elapsed_sec`。`DecideStage` 读取这个累计值，不读取 `now-first_started_at`。
- 快筛：未定级的题使用独立名额 `MaxScoutConcurrency`（默认 6），不占用 `MaxConcurrentChallenges`。`Scout` 的预算是 120 秒乘以 `operator_budget_scale`（2026-12-15 起，默认 2，即 240 秒；见 6.13）。
- `DecideStage` 只在「未定级，并且（从未开始，或 `active_elapsed_sec` < `ScoutWindow` 的 3 分钟）」时派侦察兵。定级一经写入，下一拍就离开快筛通道，不再把窗口剩余的时间耗在重复侦察上。满 3 分钟仍然没有定级时，`Tick` 用 `InferTrack` 从题面推断赛道、难度记 `medium`，阶梯照常推进。`Track`、`Difficulty` 的空字符串和显式的 `unknown` 算同一回事。
- `Tick` 对一道题做决定之前，如果它当前没有干员在跑，就重新 `GetChallenge` 读一次这一行。`ListChallenges` 的快照可能早于刚结束的侦察兵写下的报告，不重读就会在同一拍里再派一名侦察兵。
- 没有任何模型档位可用时（`SetHealthProbe` 返回 false），`Tick` 不升级阶梯、不给任何题累计时间，直到有档位恢复；这段时间不计入题目的活跃预算。
- 一名干员几乎没跑（不到它被派出时拿到的预算的十分之一）就以空报告结束时，这道题的下一名干员等 15 秒再派；连续如此每次翻倍，最多 120 秒。有产出的干员、解出题的干员、或跑满时间的干员把这个计数清零。不设这一条，一个立刻回空报告的模型会每拍被重派一次，只烧 token，黑板上什么也不多。
- `ActionScout`/`ActionBlitz` 每题 1 只。`ActionSquad` 可到 `MaxOperatorsPerChallenge`，每只 `ClaimSignalLease` 不同信号。租约失败就试下一条。退出时未解题且没写对应 `DeadEnd`，则 `DecaySignalPriority(id, 0.4)`；写了则 `ResolveSignal`。
- `ActionDualHetero` 的角色来自 `SelectRoleForSignal` / 赛道，不写死 `RoleExploit`。两个 profile 的 `Family` 必须不同；同信号用 `angle_a/angle_b`，存在第二条高权信号时第二路改打第二条。
- 开箱成功：`MarkHintUnlocked` + `SetActiveElapsed(CodeUntil(challenge_budget))` + `SetStatus(squad)`，不要改写 `first_started_at` 来伪造时间。`CodeUntil` 在默认预算下是 36 分钟（以前写死 18 分钟；见 6.13）。
- `parked` 不是终态。人工 Hint 到达时 `SetStatus(squad)`。若没有任何可跑的非挂起题，按 `base_points` 解冻一道 `parked` 题，给它 `challenge_budget` 的三分之二（`Commander.GiveBudget`；默认预算下是 40 分钟，以前写死 20 分钟；见 6.13），进入终局。
- `ApplyOperatorOutput` 用 `SetClassification` / `MarkSolved`，禁止拿循环开始时的 `Challenge` 副本整行写回。
- 解题成功后调用 `evolution.DistillSolved` 写入 `campaign_memory`。Scout 定级后调用 `FindSiblingPlaybook`，把命中的打法写进后续 mission。
- Scout 结束时（`afterScout`）用 `evolution.WordlistForChallenge(题名, 靶标地址, 年份)` 生成口令表，写到该题工作目录 `wordlist.txt`，并作为 `Signal` 发出。实体由 `ChallengeEntities` 从题名和靶标地址里取；`GenerateContextualWordlist` 仍是底层的那一个函数。
- MCP 工具在 `launchOperator` 内按 `ch.ID` 构造，并复用 Bash 的 `onFlags`。禁止 `DeferredTools(..., "global")`。

### 6.6 Flag、RTK、监督器

- `FlagLedger.RetryPending` 由 Commander 每 Tick 调用，每拍最多 16 条，一条 Flag 最多由后台重试 8 次。失败的 Flag 等 20 秒才再发：不加这个间隔，平台抖动一分钟就会把当时所有 Flag 的重试额度用光。用完 8 次的行保持 `pending` 留在盘上，不写成永久的 `rejected`；干员再次拿到同一面 Flag 时照常提交，下一次进程启动时 `Recover` 给它新的额度。停在 `submitting` 超过 60 秒的行视为进程已死，由重试接管。
- 平台对一面 Flag 的回答分两类。200 且 `accepted=false`，以及 4xx（401、403、408、425、429 除外），是平台对这面 Flag 的裁决：账本记 `rejected`，不再重试，因为每重试一次就是多交一次错 Flag。限流、服务端错误、鉴权问题和连接失败不是裁决：Flag 留在 `pending` 等重试。请求失败时，错误信息带上状态码和平台返回的正文，联调那天靠它定位。
- 干员工具集包含 `submit_flag(flag, artifact_id)`，门禁失败时把原因返回给模型，而不是只在结束时提交一次。
- `FLAG_REGEX` 来自配置，默认 `(?i)(?:flag|ctf)\{[A-Za-z0-9_\-+=/:.!@#$%^&*()]{4,128}\}`。
- HTML 降噪保留注释、表单、`href`、`script src`、隐藏字段；删除 `style`、`svg`、data-URI。截断按 rune，不按字节。非文本输出替换成摘要，但 Flag 扫描仍针对原始字节。
- `Observer.Inspect` 看窗口内最高频归一化命令，连续 4 步里同一模式出现不少于 3 次即记 strike。`OnTurnComplete` 里异步调用，不阻塞工具循环。一条 strike 的后果是三步（2026-12-11）：转向，在讨论室里替这名干员求助，终止；见 6.9。
- 消融开关 `rtk` 关掉的只是语义降噪（`Filter.WithoutCompression`）：原始输出照常落盘、照常扫描 Flag、照常包 `untrusted_output`，模型读到的是截断到上限的原文。门禁是对着落盘原件验证的，把这些一起关掉等于让任何 Flag 都无法被接受。每个消融开关单独关掉时，脚本彩排都必须仍然 7 题全解。

### 6.7 装配与评测

- `SyncChallenges` 只走 `UpsertChallenge` 的元数据语义，并把新入口加入 scope。它不重置 `status`。题面没变的题不写库、不升版本号。
- 靶标地址有三种写法，都要读得出主机（`endpointHosts`）：完整 URL（`http://10.0.0.5:8080/`）、`host:port`、裸 IP 或域名。读不出主机的题整道不可达，所以每道新题打一行 `[arena] new challenge <id> ... | targets=... | cidrs=...`，一个主机都没读出来时再打一条 WARNING。
- 命令行旗标：`-config`、`-data`、`-catalog`、`-mcp-dir`、`-local`、`-scripted`、`-tick`、`-duration`、`-report`、`-check`、`-until-solved`。`-mcp-dir` 覆盖 YAML 里的 `mcp_dir`，`-data` 覆盖 `data_dir`。环境变量 `BLACKLANCE_DISABLE=rtk,observer,...` 关掉单个消融开关，不必改 YAML；2026-12-11 新增 `-mode`（`ctf` 默认 / `ui`）和 `-ui-listen`，见 6.9。
- `-check` 装配一遍就退出，不调模型：装配出错（模型一个都没配、profile 的 id 重复或 tier 不存在、`-scripted` 不带 `-local` 等）以 2 退出；装配成功但 `CredentialLeaks()` 非空（平台令牌或数据库是 `operator` 用户读得到的）也以 2 退出。
- `Shutdown` 顺序：取消全部题目上下文并等待最多 10 秒 → 把还在账本上等待的 Flag 再发一轮 → 取报告 → 关 MCP → 关代理与 SOCKS → `wal_checkpoint(TRUNCATE)` → 关库。`Finish` 与 `Shutdown` 是同一件事，重复调用无副作用。
- 装配、主循环、收尾和报告都在 `internal/app`：`app.Wire(Options)` 造出整台引擎，`Run` 跑主循环（首次同步先于第一拍），`Finish` 收尾并留下 `LastReport()`。`cmd/blacklance` 只解析旗标，方便不起进程就测整台引擎。
- `entrypoint.sh`：子进程退出码 0 时看门狗退出；2 是配置错误（同一份文件重启也还是错），不重启，以 2 退出；其余非 0 才 2 秒后拉起。`SIGTERM` 只转发并等待。模型一个都没配、profile 的 id 重复或 tier 不存在，都以 2 退出。
- 宿主机取回的离线包（JRE、jadx、Chromium）每种架构一份，放在单独的 `blobs` 阶段里，用 `RUN --mount=type=bind` 挂进消费它的那一步。直接 `COPY` 进运行镜像再删除，删除只发生在后一层，另一种架构的包会作为死数据留在镜像里（实测 0.8GB）。Chromium 的目录名以 Playwright 自己的注册表为准（驱动包的 `lib/coreBundle.js`）：`linux-x64` 是 `chrome-linux64`，`linux-arm64` 是 `chrome-linux-arm64`。
- 镜像构建阶段下载固定版本工具并校验 SHA256；Python 包按锁文件 `requirements.txt` 安装（`pip --require-hashes`，逐包固定版本并列出该版本全部文件的哈希），换一天、换架构重建得到的都是测过的那一套。`make requirements` 用 `tools/freeze_requirements.py` 重新生成锁文件：它读镜像里 `pip freeze` 的结果，向 PyPI 取每个版本全部文件的哈希，所以一份锁文件两个架构共用；改完读一遍 diff 再重建。运行阶段无包管理器网络。默认 `/app/config.yaml` 由 `config.example.yaml` 拷入，权限 0600。镜像内建两个无登录 shell 的系统用户：`operator`（uid 1001）给模型操纵的子进程，`target`（uid 1002）给本地靶标。镜像里不留任何 setuid/setgid 位。
- 构造镜像的最后一步是彩排：以 root 运行 `blacklance -local -scripted -until-solved`，用内置脚本模型打内置的 7 个靶标。报告必须写明 7 题全解、7 面 Flag 被接受、子进程以 `operator` 运行，否则构建失败。彩排不需要模型密钥。
- `bench` 记录分赛道通关率、RTK 压缩率、Observer 纠偏次数、DeadEnd 复用次数、门禁拒收次数、`Tier-Reason` 占比。消融开关为配置项：`rtk`、`observer`、`fastpath`、`deadends`、`arsenal`，而不是四套分叉代码。

### 6.8 2026-12-10 实现增补（落地时新增，均有测试）

整体架构不变。以下是实现阶段确定有益才加的内容，以及它们解决的问题。

- **消融开关的回归。** `TestScriptedRehearsalWithEachSwitchOff` 把 `rtk`、`observer`、`fastpath`、`deadends`、`arsenal` 逐个关掉各彩排一遍，要求 7 题全解。它查出过一个问题：关掉 `rtk` 时连落盘和 Flag 扫描一起被关了，7 题一题解不出，干员还每拍重派。
- **本地靶场与脚本模型。** `internal/testbed` 内置 7 个赛道的靶标（Python 标准库，`go:embed`），同时充当 `arena.Client` 的替身；`internal/scripted` 是一个进程内的 OpenAI 兼容服务，靠真实的工具调用（经围栏的 bash、RTK 落盘、门禁）把这些靶标解掉。`blacklance -local -scripted -until-solved` 和 `go test ./internal/app` 用它们把「同步 → 侦察 → 定级 → 阶梯 → 解题 → 门禁 → 平台接受 → 重启续跑」整条链路跑一遍，不需要模型密钥。靶标的 Flag 经 stdin 传入，不出现在 `ps` 里；`source_audit` 的 Flag 按题意放在靶标自己的环境变量里。 `-local` 不带 `-data` 时，每次彩排新建一个数据目录，从空黑板开始；固定目录会让第二次彩排读到上一次已全部解出的黑板，一名干员不派也报成功。要在一块黑板上续跑就显式给 `-data`。
- **运行报告。** `-report x.md` 或 `x.json` 在收尾时写出：逐题状态、活跃秒数、干员数、token、Flag，分档 token 与费用，Flag 的接受/拒绝/未送达/等待，围栏按类别的拒收数，Observer 的纠偏与击杀，按角色的干员启动数与 panic 数，黑板计数，同步次数与失败数，配置警告。一次运行的 token 和费用按账本行号起算（`LedgerFloor`），不按时间戳：账本是秒级分辨率，按时间会把上一次运行最后一秒的调用算进来。
- **配置。** `config.Load` 不创建任何文件或目录；`Validate` 拒绝无法路由的 profile（没有 id 或 model、id 重复、tier 不存在）；`Warnings` 列出合法但会丢分的情况（密钥环境变量为空、没有 `base_url`、没有价格、没有上下文窗口）。新增 `operator_user`、`mcp_dir`、`auto_submit_flags`、`arena_sync_interval`、`tick_interval`，以及 `ModelProfile` 的 `enable_thinking`、`stream_usage`（两个思考开关互斥，见 6.3）；`features` 下的五个消融开关也可以用环境变量关。环境变量 `BLACKLANCE_CONFIG`、`BLACKLANCE_NO_AUTOSUBMIT`、`BLACKLANCE_DISABLE`。没有显式关掉思考、并且 `max_tokens` 小于 8192 或没设的 profile 会被警告：现在的国产旗舰多数默认思考，4096 的默认上限会把回答截在思考里。`config.example.yaml` 里四家模型的档位由测试逐块解析校验。
- **干员生命周期。** `SquadRunner` 记录按角色、按题目的启动数、完成数、panic 数和在飞数；`WaitIdle` 等所有干员和后台 goroutine 把最后几行写完，`CancelAll` 用于收尾。每只干员的启动、结束、拒收都有一行结构化日志。
- **最终报告的读取。** 干员的最终报告取回答里第一个 `{` 到最后一个 `}` 之间的文本；整段不是合法 JSON 时，取文本里最后一个自身完整的对象。代码围栏、前后夹的说明、报告后面再多一对花括号，都不至于让一份报告读不出来。
- **弹药库。** `LoadCatalog` 在加载时校验（缺 id、产品、版本范围、核对方法或 oracle 的条目，重复 id，超过 600 个 rune 的条目，一律拒绝加载并写日志），产品名归一化并支持别名，可以不带版本查询，日历版本号（`2024.12.1` 一类）按年月日比较。条目只做版本确认，不含利用步骤。
- **redteam-mcp。** `list_strategies`、`init_campaign`、`next_branch` 读取 `arsenal/ai_strategies.yaml` 里的多轮策略正文（适用时机、步骤、放弃条件、进展判据）。

- **靶标与干员的不同用户。** 见 6.4 的权限分离。

### 6.9 2026-12-11 实现增补：指挥官的模型编排、记录之间的关系、讨论室、管理页面（落地时新增，均有测试）

整体架构不变。以下是 2026-12-11 这一轮加的内容，以及每一条要守住的东西。

**指挥官的模型编排**（`internal/commander/plan.go`）

- 阶梯决定**什么时候**给一道题加干员，模型决定**派谁去**。`Commander` 持有一个 `Planner`；`ModelPlanner.Plan(ctx, PlanRequest)` 把题目、事实、线索、死路、已有的干员和上一份计划交给模型，要它按赛道给出分工。没有可用模型时退回 `RulePlan`（按权重顺序取线索，角色由赛道决定），阶梯照常走。
- 计划逐行校验（`planFromAnswer`）：角色必须在 `planRoles` 里，`signal_id` 必须是这道题上存在的线索，数量不得超过 `MaxOperators`。任何一行不合格，整份计划作废，退回规则计划，原因写进计划（`source: rule`）。模型不决定围栏、预算、档位和并发，这些仍由阶梯和配置决定（预算的配置项见 6.13）。
- 一份计划连同它的角色存进 `plans` / `plan_roles`，由 `SavePlan` 写入，`LatestPlan(challengeID)` 取最新一份。特遣小队阶段不会每一拍都重新计划：上一份计划还不到 `PlanMinInterval`（45 秒）、或者这道题还有干员在跑时，沿用已有的一份（要派的干员里还没出发的那些照派）；过了这个间隔且没有干员在跑时才重新计划，并把上一份交给模型作参考。计划写进这道题的讨论室（`tellRoom`，一条 `plan` 消息）；房间拒收重复的话就不留第二行，计划本身照存。
- 指挥官把每个角色写进 `launchOperator` 的 `mission`，图上和题目详情里看到的是指挥官的原话。

**记录之间的关系**（`internal/board/links.go`，表 `links`）

- 表 `links(src_kind, src_id, dst_kind, dst_id, kind, challenge_id, evidence, created_at)`，`kind` 取 `based_on`（后者由前者长出来）和 `replies`（一条消息回答另一条）。`(src, dst, kind)` 唯一。
- 关系只记干员自己写明的：最终报告里的 `based_on`（`AddLinkRefs`）和房间消息的 `based_on` / `reply_to`（`PostMessage` 里写）。引擎**不按相似度推断任何关系**，不存在的记录 id 被丢掉并告诉干员。
- `operator_runs`、`operator_reads`、`operator_calls` 三张表随干员的运行写入（`StartOperatorRun`、`EndOperatorRun`、`RecordOperatorReads`、`OperatorReads`、`SaveOperatorCalls`、`OperatorCallsOf`、`OperatorRunsOf`）。**认领关系不靠 `signal_leases`**：租约在干员结束时被 `ReleaseLease` 清掉，所以「哪名干员认领了哪条线索」记在 `operator_runs.claimed` 里。
- `Graph(ctx)` 把这些行算成线索图：卡片是 `"<kind>:<id>"`（`target`、`operator`、`fact`、`signal`、`dead`、`flag`、`chat`），线的种类是 `launched`、`wrote`、`observer`、`evidence`、`claimed`、`read`、`captured`、`based_on`、`replies`。「目标 → 干员」只画第一名干员，后来的干员是读了记录才出发的，画的是 `read` 线。两张卡片之间有多条关系时只画最强的一条。
- **干员读得到关系**：`RenderCompactBoard` 里有一节「HOW THE RECORDS ARE LINKED」，把这道题的每一条关系写成 `fact … --(based_on)--> signal …`。`RecordsInBoardText` 从这段文本里读出干员出发时看到了哪些记录，写进 `operator_reads`。黑板的一行或一条关系变了，缓存的视图作废。
- `chat_read` 和房间的收件箱消息里，消息 `based_on` 的记录以标题出现（`RecordLabel`）。

**讨论室**（`internal/board/chat.go`、`internal/operators/chat.go`）

- 每道题一个房间（频道名 = 题目 id），加一个全场房 `global`（`GlobalChannel`）。表 `chat_messages` 按频道有 `seq` 和 `dedup_key`；**同一个房间里同样的话只留一条**，谁发的都一样（`DedupKey`，`ErrDuplicateMessage`）。`help_requests` 的状态是 `open` / `answered` / `closed`。
- 干员的工具：`chat_send(kind: finding | help | note | reply)` 和 `chat_read`。房间不收 Flag：带 Flag 的消息被拒，并让它去 `submit_flag`。
- **不是每件事都说**：一名干员一次运行最多发 `maxNotes`（10，2026-12-16 从 4 放宽）条 finding / note，超出的那一条被拒，并告诉它把内容放进最终报告；求助和回答不计。这样一只话多的干员不会刷屏，阶段性的发现仍说得出来。
- **全场房只收通用提示**：`chat_send` 带 `channel: "global"` 时只接受 `kind: note`，且不得带 `reply_to` 和 `based_on`。finding、求助、回答都属于某一道题，留在那道题的房间里。全场房的消息不关联任何记录。
- **实时送达**：每次调模型之前，收件箱（`inboxFor` → `UnreadFor`）把这道题的房间和全场房间里这名干员还没读到的消息交给它（`MarkOperatorRead`），回答它自己求助的那条排在最前。干员不打断手头的调用，读一遍就算读过。
- **绕圈时求助**：`Observer.Inspect` 对绕圈的干员分三步（`askStrike = 2`、`killStrike = 3`）：第一次 `steer`；第二次 `ask`，由运行器以这名干员的名义在房间里发一条求助（`askRoomFor`，带它反复做的那个调用），并告诉它换个方向等回答；第三次 `kill`，并把这条路记成死路。干员不再重复自己时它的 strike 清零。报告里 `observer_asks` 记求助的次数。

**管理页面**（`internal/console`，页面文件在 `internal/console/web`）

- `-mode ctf`（默认）：不开任何监听，引擎的行为和没有这个页面时一样，比赛用它。`-mode ui`：在**回环地址**上提供管理页面（`-ui-listen`，默认 `127.0.0.1:8080`；配置的主机一律改成 `127.0.0.1`）。端口被占用时整次运行失败。
- `console.New(board, state)`、`Console.SetOperator(Operator)`、`Console.Handler()`。引擎用 `App.serveConsole` 在回环地址上启动它（`App.ConsoleAddr()` 给出实际地址）；`Console.Serve(ctx, addr)` 是包里自带的另一种启动方式，内容相同，引擎没有用它。只读接口只有 `Console.reads()` 里登记的八个：`/api/overview`、`/api/challenges`、`/api/challenges/{id}`、`/api/graph`、`/api/rooms`、`/api/rooms/{channel}`、`/api/help`、`/api/logs`；处理函数从这张表登记，测试 `TestEveryReadOfThePageIsUnderTheGate` 也逐项读这张表，所以以后新增的读接口自动受检。操作接口：`POST /api/control/{hold | release | hint | redispatch | say}`。
- **Flag 不出引擎**：视图里没有 Flag 字段；页面读到的**任何**文字在出去之前都过 `quiet`，包括日志行（日志里「某面 Flag 被拒」那一行原本写着 Flag 原文，2026-12-11 修复：日志接口不过门）。`quiet` 分三步，各补另外两步管不到的情形：① 黑板登记过的 Flag（`SubmittedFlags`，任何形状，每秒最多读一次，长的在前）；② 默认形状的 Flag（`rePageFlag`）；③ 引擎配置的形状（`flag_regex`，经 `board.RedactFlags`，和黑板保存工具调用时用的是同一道门）。第 ③ 步管的是「Flag 刚被拒、黑板还没登记」和「比赛把 Flag 配成了别的形状」两种情形。线索图里没有 Flag 的内容，只有「平台已接受」这个事实。**不出引擎自己存的文件的路径**：原件只给 id、哈希和大小。线索的 payload 和干员工具调用的结果是干员在靶场上读到的东西，页面上原样显示（只把 Flag 换掉）；靶标上的路径是侦察结果，不当作要隐藏的内容。
- 来自题目、模型或别的 agent 的文字，在页面上只用 `textContent` 放；JSON 里的 `<` 一律写成 `\u003c`。页面不带构建步骤、没有外部依赖，脚本和样式由引擎用 `go:embed` 提供；CSP 是 `default-src 'self'`，没有任何东西从别的源加载。
- **跨站不能操作引擎**（`fromTheConsole`）：控制请求必须是 `application/json`；`Origin` 和 `Sec-Fetch-Site` 存在时必须是同源；预检请求永远不许可可。控制台只监听回环地址。
- `Operator` 的五个操作：`Hold` / `Release`（运营者的暂停，和网关的暂停是两个原因，`Commander.WhyHeld` 说明当前是哪一个）、`Hint(challengeID, text)`（写进题目的房间并作为一条 `human_hint` 线索落板，重复的话被拒）、`Redispatch(challengeID)`（停掉这道题的干员，下一拍重新决定；已解出的题被拒）、`Say(text)`（只写进全场房，不落线索）。
- 页面：总览、题目、线索图、讨论室、日志、运行设置；题目详情里有线索图、干员（每一次工具调用和它的回合号，被围栏拒收的标 `✕ 被围栏拒收`，没跑完被取消的标 `■ 没有跑完，被取消`）、记录、讨论室、计划（分工，标明是「模型制定」还是「规则制定」；以及记录之间的关系）。中文界面，深浅色可跟随系统或手动选。
- **窄屏（900px 及以下）**：版式只有一列，内容占满整行；两栏的版式并成一栏，线索图右侧的详情卡挪到图的下面。侧栏平时不占位置，点左上角的按钮才展开成一层浮在内容上，后面垫一层遮罩：点遮罩只收起浮层，不会点到遮罩下面的按钮；选了一页也收起。宽屏的按钮照旧是收起/展开成图标条。
- **指挥官定计划后每条线索各派一名干员，同一面 Flag 更容易被两名干员同时拿到。** 引擎的 Flag 账本只把其中一次交给平台，另一次在引擎内部被拒（日志 `[flag] refused … reason="arena rejected flag"`），不会多提交一次。脚本彩排里每次运行有 0 到 3 条这样的日志，报告里仍是「7 面被接受、0 面被拒」。

### 6.10 2026-12-12 实现增补：靶场层——一个引擎，多个靶场（落地时新增，均有测试）

整体架构不变。此前引擎只认一个平台（`arena.Client`）；现在引擎（指挥官、干员、黑板、围栏）写一次，靶场之间的差别都在 `Range` 后面。新接一个靶场是写一个实现它的包，再在 `app.Wire` 里加一行。

**靶场接口**（`internal/arena/range.go`）

- `Range` 是靶场交给引擎的东西：`List`（题目和进度，靶场说了算）、`StartChallenge` / `StopChallenge`（都是幂等的）、`Submit`（交一面 Flag，回答 `Verdict`）、`UnlockHint`、`PollOperatorMessages`、`Capabilities()`。没有对应端点的靶场对后两个回答 `ErrUnsupported`。
- `Verdict.Code` 取 `accepted` / `refused` / `duplicate` / `retry`。`refused` 是靶场对这面 Flag 的裁决，账本记下后**永不再发**（错交被当作扣分）；`duplicate` 等同于 `accepted`（靶场已经收过这面 Flag，题目不能因为自己的 Flag 交了两次而留着）；`retry` 是靶场没有给出回答，Flag 留在账本上等下一次。
- `Capabilities` 说明靶场有什么：`HasLifecycle`（靶标要启动和关闭）、`MultiFlag`（一题多 Flag，是否完成由靶场说）、`HasHints`、`HasMessages`、`MaxStarted`（同时运行的靶标上限）、`Timed`（计分任务有截止时间）。没有生命周期的靶场，列表里带着地址，引擎从不启动或关闭任何东西。
- 另有两个可选接口：`Hinted`（`HintCost` 说一面提示扣多少分，**不取**提示）和 `Penalises`（`WrongSubmissionsCost` 说错交是否扣分）。实现了 `Penalises` 的靶场，协调器不会一看到 Flag 就提交。
- 靶场用五个错误说明回答的性质：`ErrUnsupported`（没有这个端点）、`ErrRangeDown`（没打通，或者超时、5xx、503 `resource_unavailable`——这不是对所问之事的裁决，可以再试）、`ErrTaskOver`（计分任务已结束，之后每次调用都是 `invalid_state`）、`ErrNoTask`（靶场不认识这个任务：令牌缺失或错误，`-check` 据此拒绝）、`ErrQueueFull`（靶场的靶标位已满，等有位置再试）。
- `ChallengeInfo` 是靶场对一道题所知道的：标识和进度。它**不携带**引擎自己的列（状态、赛道、时钟）。其中的 `Difficulty` 是靶场自己的评级（`easy` / `medium` / `hard`），作为题目在黑板上的**起始**难度，见 6.11；工指挥官来查明的从不被它覆盖。TSecBench 的 HTTP 客户端不从平台的回答里解码难度（有测试守着），它的题目在没有干员定级之前是未定级的。

**协调器**（`internal/arena/coordinator.go`）

- 协调器坐在引擎和会启动靶标的靶场之间，**只有它**发出靶场的生命周期调用，所以引擎里没有两个部件会把同一个靶标启动两次，也不会让运行中的靶标多于靶场允许的数目。
- `Sync` 读靶场的列表并纠正协调器对「什么在运行」的认识。列表是靶场说了算的：重启后的进程靠它找回自己留下的靶标而不再多启动，一次丢了回答的启动也靠它被发现。列表经 `store` 落到黑板上：只写元数据（`UpsertChallenge` 的语义），运行时的列不碰，没变的题不写、不升版本号。新题的靶场评级在这里成为它的起始难度（`rangeDifficulty`）。
- `EnsureStarted` 回答一道题的靶标地址，没在运行就先启动。靶场所有位置都占着时回答 `ErrQueueFull`，题目等着；协调器记着这道题想要靶标，等有位置时由 `Flush` 启动。引擎每拍调用一次 `Flush`，把等待中的启动和关闭再做一遍。
- `Release` / `ReleaseAll` 关闭靶标并交还位置。靶场以后可能把同一个地址给别的题，所以**一个地址只在一次启动和它的关闭之间属于一道题**：启动时交给围栏（`SetHosts`），关闭时收回。
- `Reset` 是给「干员把靶标弄坏了、又快要放弃」的题用的：关掉靶标，下一名干员来时从头启动。它回答是否真的重置了。没有靶标、或者已经用完允许的次数（`MaxResets`，配置 `tsecbench.resets_per_challenge`）时不做任何事；关闭失败不计数，下次再试。只重置**本引擎持有的**靶标，靶场自己运行的（比如上一次运行留下的）不动。`ResetsLeft` 说还剩几次。指挥官经 `Commander.SetResetter` 在把题挂起之前调用它。
- `Outstanding` 说一道题是否还有没拿到的 Flag：靶场对它的进度这样说、并且没有说它已完成。不数 Flag 的靶场按一题一面读。

**装配与配置**

- `config.target` 选择靶场：`tsecbench`、`alictf`、`manual`，或者 `local`（内置靶场；`-local` 与它相同）。`-target` 旗标覆盖它。
- `task_deadline`（默认 6 小时）：`Capabilities.Timed` 的靶场，计分任务到时截止，之后靶场不再接受回答。平台的文档没有说任务是什么时候创建的，所以引擎从**自己启动**的时刻起算。
- `tsecbench.hints` 取 `never` 或 `last_resort`（默认）。`last_resort` 是一条规则（`internal/app/hint.go` 的 `lastResort`），四条都要满足才读一次提示：① 任务已过去三分之二（`hintLateShare`）；② 这道题一面 Flag 都没拿到；③ 这道题没取过提示，也没有完成（靶场或黑板上都没有说它完成）；④ 任务里**另有**别的题被解出——这说明干员能解这个任务的题，问题在这道题；一道都没解出时，提示多半不是缺的那样东西。没有截止时间的任务永远到不了「最后手段」。指挥官经 `Commander.SetHintGate` 在读提示之前问这个问题。
- `stuck_after`（默认 5 分钟）和 `-stuck` 旗标：一拍卡了这么久，引擎认为自己挂住了并退出，交给 `entrypoint.sh` 重启。启动失败时，清理代码不再吞掉真正的原因（`ef4555f`）。
- **磁盘将满时**（`internal/app/disk.go`，2026-12-14 补）：数据目录所在的文件系统剩余空间低于 `disk_min_free_mb`（默认 1024 MB；`0` 关掉，负数拒绝启动）时，引擎每分钟最多看一次磁盘，在指挥官的一拍之后处理（`watchTheDisk`）。板子回答哪些原件可以清（`Board.TrimmableArtifacts(ctx, keepRecent, olderThan)`）：**已解出的题**里，没有 Flag 账本行、事实、线索以它为证据，不在每题最新的 `keepRecent`（40）个里，并且早于一小时。处理是把文件的内容换成一行说明（`trimNote`）：路径留着，黑板上的行不删，所以线索图按文件名取的时间、账本指着的证明都不受影响。一次最多 `trimBatch`（200）个，文件读不到或写不了就跳过并记日志。**未解出的题的原件一个都不碰**：Flag 的门禁要在它们最近的原件里找证据。不清工作区里干员下载的文件。
- `manual` 靶场（渗透测试）见 6.12：`config.Manual` 的两个键 `scope_file`、`report_file` 和类型在配置里，配置校验要求 `scope_file`（`-target manual -check` 没有它时以 2 退出，提示 `target manual needs manual.scope_file`）。

### 6.11 2026-12-14 实现增补：干员的自主权与讨论机制（落地时新增，均有测试）

整体架构不变。方向由指挥官定，干员有较大的自主权，彼此充分讨论，只要最终达到目的。每一条都有一个开关（`features` 下，也可用 `BLACKLANCE_DISABLE` 关掉）。**这些开关全部关掉时，脚本彩排必须仍然 7 题全解**：`TestARehearsalSolvesEveryChallengeWithTheSwitchesOfTheProposalOnAndOff` 把提案的十个开关（`boardread`、`claimorder`、`rebuttals`、`autonomy`、`requestoperators`、`verification`、`bounties`、`votes`、`disputes`、`difficulty`）**一起**关掉再彩排一遍，并检查：开着时每名干员都是自己挑的线索、计划里没有一行点名线索；关着时反过来。它是两遍彩排（全开、全关），不是每个开关各一遍。早先的五个开关（`rtk`、`observer`、`fastpath`、`deadends`、`arsenal`）由 `TestScriptedRehearsalWithEachSwitchOff` 各关一遍。

**A. 干员看得到最新的黑板**（开关 `boardread`）

- 工具 `board_read`：干员在运行途中读这道题此刻的黑板（`RenderCompactBoard`），不必等下一次出发。
- **干员读过的记录上长出了新东西，就推进它的收件箱**（`boardNewsFor(operatorID, challengeID) func() string`）：两次调模型之间，收件箱把「干员读过的某条记录上，自它上一步以来新长出的记录」交给它（`GrownFrom`），每条只交一次；它出发之前就已经连着的不算新闻，因为那是它出发时读到过的。**干员手头的调用不被打断**：读一遍就算读过，和讨论室的消息一样。开关关掉时这里什么都不说。

**B. 线索记得被试过几次**（表 `signal_attempts`，开关 `claimorder`）

- 每名干员在一条线索上的一次尝试是一行：谁、哪条线索、什么时候开始和结束、用的什么做法、结果、它最后说的话。写入用 `OpenAttempt(Attempt) (id, error)`、`CloseAttempt(id, outcome, note)`，读用 `SignalHistory(signalID) (SignalHistory, error)`。
- 认领顺序读尝试记录：`RankedForClaim(ctx, challengeID, now)` 对每条线索调用 `leadStanding(ctx, s RankedSignal) (float64, error)`，失败过的做法降权、走通过或有记录依赖它的排前。干员被告知这条线索上**失败过的做法**（`failedApproachesNote`），同样的做法不再派。
- 干员认领线索之后，认领关系记在 `operator_runs.claimed`（`OperatorClaimed(runID, signalID)`），不靠干员结束时会被清掉的租约。
- **一名干员离开时结算它持有的线索**（`settleLead`），无论它怎么离开。题目在它下面被取消（已解出、挂起、`SIGTERM`），或者它因为无模型可用而结束：它是被停下的，没有真正试过，线索**保持**原有强度，尝试记为停止。否则，它这次运行让这道题的死路**增加了**，线索了结（`ResolveSignal`）；没有增加，优先级衰减（`DecaySignalPriority(id, 0.4)`）。

**C. 干员的自主权**（开关 `autonomy`、`requestoperators`、`verification`）

- **计划写方向，不写线索。** `RulePlanWith(req PlanRequest, why string, autonomy bool) *PlanWithRoles`：开关开着、且板上有线索时，规则计划的每一行写角色、方向和要回答的问题（`Focus` 是那条线索的标题，`Goal` 是「回答这条线索」），不点名线索，干员自己挑，也可以自己开一条。关着时，或者板上一条线索也没有时，它原样回答 `RulePlan` 的计划。模型计划的开关是另一个（`ModelPlanner.SetAutonomy`）：它开着时，提示词要模型给每一行一个方向和一个问题，而不是一条线索。
- 计划的一行不点名线索时，干员出发时不持有任何线索，线索留给那些已经确定目标的干员。它用 `claim_lead`（`claimLeadTool`）挑一条并开始一次尝试；在它调用之前，没有线索为它保留。没有合它方向的线索时，它可以自己开一条——写进最终报告的 `signals`——不需要先有一条线索才能动手（`directionMission`）。一名干员一次运行只持有一条线索：`claim_lead` 调第二次得到的回答是「一名干员做一条线索」。它挑的时候读板上**此刻**的尝试记录：别的干员在上面时，被告知那些干员各自的做法（`othersOnLeadText`），并被要求换一种。
- **干员可以请指挥官再派一名干员**（工具 `request_operator`，`requestOperatorTool`）：说角色和理由；指挥官在**下一次规划这道题时**读它，能派就派，并在房间里答复。干员请求的正文是 `OPERATOR REQUEST (<角色>): <理由>`，在房间里是一条 `kind: help` 的消息，页面上标成「求援」。**一名干员一次运行最多问一次。** `OpenOperatorRequests(challengeID)` 列出这道题里指挥官还没答复的求援；指挥官答复的正文以 `OPERATOR REQUEST ANSWERED:` 开头，答复之后调用 `NoteHelpReply`，这条求助在板子上算已回应。规则计划（`withRequestedOperators`）给每个求援加一行，只要计划里还没有这个角色、并且题目还有名额。名额用完、或者计划里已经有这个角色时，指挥官的答复写明这次没有派员（`OPERATOR REQUEST ANSWERED: no <角色> operator is sent with this plan.`）。
- **几名干员打同一条线索，各用不同的做法。** 同一条线索上可以同时有几名干员，各开一条尝试，各用不同的做法；后来加入的干员被告知先来的干员各自的做法。

- **指挥官可以派一名干员去核实另一名干员的结论**（开关 `verification`）。一条种类不是 `verification` 的事实就是一条「结论」。它被核实，是当**另一只**干员写下一条 `verification` 事实、并以 `based_on` 挂在它上面（自己核实自己不算，什么都不挂的核实也不算）。`UnverifiedConclusions(challengeID)` 列出没人核实过的结论，最早的在前；交给规划模型的最多 `maxUnchecked`（3）条。计划存下之前，`withVerification` 给最早的那条加一行（**不论计划是模型做的还是规则做的**，只要题目的名额允许、且计划里还没有核实行）：这一行不点名线索，角色是题目的赛道所要求的，任务以 `CHECK THE CONCLUSION <id>` 开头，要干员从结论的证据重做一遍，再写下一条 `kind: verification`、以 `based_on` 挂在结论上的事实。干员出发时凭 `checkingConclusion(mission)` 认出这种任务：它去核实并报告，不去挑线索。

**F. 悬赏**（开关 `bounties`）

- 悬赏是一条种类为 `bounty` 的线索（`board.SigBounty`），由一名干员在最终报告的 `signals` 里写出：怀疑的事情是标题，能证明它的角色写在 `payload` 的 `role` 里（`exploit`、`neuro_sym`、`psych_redteam`、`pivot` 之一），它依据的证据是 `artifact_id`。一名干员在这条线索上留下一次尝试，悬赏就算被认领，不管后来怎么样。`OpenBounties(challengeID)` 列出还没被认领的悬赏：活跃的、强度不低于 0.05 的悬赏里，没有任何尝试记录的，最强的在前。
- 被派去证明悬赏的干员，按悬赏要求的角色出发（`SelectRoleForSignal`）；特遣小队里没有的角色，按题目的赛道决定。页面和线索图只拿到引擎核对过的角色名（`BountyTakes(kind, payloadJSON) string`）。
- 开关开着时，没被认领的悬赏在指挥官规划时**单独列为一节**（`UNCLAIMED BOUNTIES`，每条写明它要哪种干员），是指挥官可以派员去的方向；自主权开着时，规则计划给每条悬赏一行，用悬赏要求的角色：这一行和别的行一样**不**持有线索（`Signal` 为空），目标里写出线索的 id 和标题（`Prove or refute the suspicion "…" (sig_…)`），干员去认领它。开关关着时，悬赏就是一条普通的线索。

**D. 辩论**

- **干员可以投票**（工具 `record_vote`，`recordVoteTool`，开关 `votes`）：对一条线索或一条事实说自己核实过它成立（`confirm`）还是怀疑它（`question`），并**必须**带上自己看到的证据（黑板上的记录 id）。没有证据、记录不在黑板上、证据不在黑板上，一律拒绝，什么都不记。一名干员对一条记录只有一票，后来的取代先前的。板子上是 `Vote(ctx, v Vote) error`、`VotesOf(ctx, challengeID, record) (VoteCount, error)`、`VoteCounts(ctx, challengeID) ([]VoteCount, error)`（被怀疑最多的在前）。
- **被怀疑的线索排后**：`leadStanding` 在尝试记录和依赖关系之后再乘一个系数——一名干员怀疑乘 `0.6`，多名干员怀疑乘 `0.4`，更多的怀疑不再多降。确认的票不加分：没有哪名干员能把一条线索说上去。紧凑黑板上每条线索的下面写着一行的投票数（`votesLine`），每名干员和指挥官都读得到；事实的下面没有这一行，投票数由 `VoteCounts` 交给指挥官。
- **干员可以在结束前反驳**（开关 `rebuttals`）：最终报告里的 `rebuttals` 是对房间里某条消息的反驳，引擎把它作为对那条消息的回答贴出来（`postRebuttal`），并告诉板子这是一条反驳（`MarkRebuttal`）。被反驳的干员在下一轮读到这里。反驳不计入 `maxNotes`（配置 `max_notes`，默认 10，它只限制干员一次运行里发的 finding / note 条数）。
- **指挥官读得到房间里没解决的事**（开关 `disputes`）：规划之前，`UnansweredHelp(challengeID)` 列出没有人回应的求助（一条不是求援的 `help` 消息，它在 `help_requests` 里的状态仍是 `open`；有干员答复的那一刻它就不再是 open，提问的干员离开时它的求助被关闭，这些都不交给指挥官），`OpenDisputesOf(challengeID)` 列出没了的争议（一条反驳，被反驳的消息的作者从未回答它）。两者写进给规划模型的提示（`HELP NOBODY ANSWERED`、`DISPUTES NOBODY SETTLED`）。

**E. 难度按进展修正**（开关 `difficulty`）

- **起始难度来自靶场**：靶场给出评级（`easy` / `medium` / `hard`）时，它是一道题在黑板上的起始难度（`rangeDifficulty`），**只在题目是黑板上新题的时候写入**；之后干员查明的结果不会被靶场的列表覆盖。
- **一轮特遣小队没有拿到 Flag 就升一级**：指挥官记下它派出的特遣小队计划（`noteRound`），等到这道题没有干员在跑、题目仍未解出时，难度升一级（`correctDifficulty`），这一轮就此销账。每轮升一次，`hard` 是顶。这份记录在指挥官的内存里：引擎重启之后，重启期间结束的那一轮不计。
- **快速解出就降一级**：一道题在活跃时间 5 分钟内解出（常量 `fastSolve`，不是配置项），难度降一级（`lowerDifficultyWhenSolvedFast`），`easy` 是底。板子记下这道题已经降过（表 `difficulty_lowered`，`NoteDifficultyLowered` / `DifficultyLowered`）：指挥官每一拍都看到同一道已解出的题，没有这条记录就会一拍降一级。
- **干员的数量跟着难度走**（`operatorsFor`）：简单少一只，困难多一只，不少于 1、不多于 `PlanMaxOperators`（4）。起点是配置 `max_operators_per_challenge`（默认 3）：简单题 2 只，中等题 3 只，困难题 4 只。开关关着时，每道题都是配置的数目。开关开着时，计划的理由末尾写明 `At most N operators in a plan, by the difficulty of the challenge (<difficulty>).`

**管理页面**（`internal/console/web`）

- 计划页的一行不点名线索时写「自己挑线索」，核实结论的那一行写「核实结论」；讨论室里求援的消息标成「求援 · <角色>」。
- 记录页的一条线索写着它被试过几次、干员的投票（`N 名干员质疑 · N 名干员确认`）；悬赏写明「悬赏 · 需要<角色>」，没人认领的标「无人认领」。线索图的卡片和侧栏写同样的内容。**页面只拿到引擎核对过的角色名和投票的数量。**
- 题目接口给一条线索送去它被试过几次（`tries`，`triesView`）、悬赏要的角色（`takes`，`BountyTakes` 的结果）、干员的投票数（`votes`，`votesView`：只有 `questions` 和 `confirms` 两个数目）。线索图同理（`graphVoted`）。**页面拿不到投票的干员和它们的证据**，也拿不到干员写的角色原文。
- 运行设置页列出此刻生效的开关（`EngineState.Switches()` → `/api/overview` 的 `switches`，按 `BLACKLANCE_DISABLE` 认识的名字）。开关在启动时定下，运行中不变。
- 已解出的题上，读者点开的一张卡片在页面重绘后仍然留在侧栏里（`reopen`）：页面每 2.5 秒重绘一次，以前每次都选回 Flag。
- 计划页「记录之间的关系」里，讨论消息按它正文的前 120 个字称呼（`flat`），整句话放在格子的提示里；题目接口给每条消息送引擎内部的 `id`（`messageView.ID`），页面据此对上。表格的列宽由表头决定（45 / 15 / 40 %），窄屏上三栏都留在屏幕里。

**彩排不覆盖的部分**（写在这里，免得把「7 题全解」读成「都试过了」）

- 脚本模型不调用 `record_vote`、不调用 `request_operator`，不写核实事实，不写悬赏，也不写反驳。所以彩排证明了：这些开关开着和关着，引擎都照常解题；它**没有**证明一只真实的干员会怎样使用这些工具。它们的板子函数和规划规则各有单元测试（投票的读写和排序、求援与答复、核实与未核实的结论、悬赏的认领、没回应的求助和没了的争议），页面上的样子是用一份按引擎的写法种出来的数据看过截图的。
- 真实模型的彩排（提案的批次 0）还没有跑：没有可用的真实模型密钥。

### 6.12 2026-12-15 实现增补：渗透测试靶场、被禁的手法、管理页面的口令（落地时新增，均有测试）

整体架构不变。`manual` 靶场是 `Range` 后面的又一个靶场，和别的靶场只有两处不同：**没有 Flag 可交**，完成与否由范围文件里的目标说了算；**靶标是运营者自己的**，引擎不启动也不关闭任何东西。还有两项不是靶场自己的事，放在这里一起记：范围文件里禁止的手法怎样被执行，以及管理页面怎样从别的机器打开。

**范围文件**（`internal/manual/scope.go`，配置键 `manual.scope_file`）

```yaml
title: Portal test            # 报告的标题
client: Example Ltd.          # 报告里的客户
rules:                        # 这次测试的规则，写给每一名干员
  - Test only what is listed here.
forbidden:                    # 禁止的手法，每一条是一个正则表达式
  - denial of service
targets:
  - id: web-01                # 字母、数字、- 和 .；不以 . 开头；两个目标不能同名
    name: Portal              # 省略时就是 id
    address: [10.0.0.11:8443] # 至少一个；只有这些地址可达
    role: Public portal with a login.
    goals:
      - id: shell             # 同一道题里两个目标不能同名
        text: Command execution on the web server.
  - id: db-01                 # 没有目标（goals）的靶标
    address: [10.0.0.21:3306]
```

- `manual.Load(path) (*Scope, error)` 读它。没有靶标、靶标没有 id 或地址、id 不是安全的名字、id 重复、目标没有写要达成什么，都是错误，引擎在启动时拒绝（`Wire` 回答这个错误）。
- `Scope{Title, Client, Rules, Forbidden, Targets}`、`Target{ID, Name, Addresses, Role, Goals}`、`Goal{ID, Text}`；`Scope.Target(id)`、`Target.Goal(id)`、`Target.HasGoals()`。
- 靶标的地址从引擎启动起就可达，整个运行期间都是；别的地址都不可达（`scope.Add(endpointHosts(t.Addresses), nil)`）。

**靶场**（`internal/manual/range.go`，`manual.New(s *Scope, reached Reached) *Range`）

- `Capabilities()` 回答 `{TracksProgress: true, NoFlags: true}`。`TracksProgress` 是这次新增的：靶场对每道题说出它的进度（`FlagCount` 是目标的数目，`FlagsAccepted` 是达成的数目），`Completed` 在**有目标并且每一个都达成**时为真。**没有目标的靶标永远不会因此算完成。** `NoFlags` 也是新增的：靶场没有 Flag。
- 靶标的地址永远在列表里，状态是 `running`；`StartChallenge` 只回答地址，`StopChallenge` 什么都不做；`Submit`、`UnlockHint`、`PollOperatorMessages` 都回答 `ErrUnsupported`。
- 一个没有生命周期、但说出进度的靶场，也经协调器和引擎说话（`app.Wire`：`HasLifecycle || TracksProgress` 时建协调器）：协调器只把列表读到黑板上，同步时按列表说的「已完成」把题目标成已解出。

**一个目标算不算达成**（`internal/board/goals.go`，`internal/app/range.go` 的 `goalReader`）

- 干员用一条种类为 `goal_met` 的事实（`board.FactKindGoalMet`）说某个目标达成了。它的标题是 `GoalFactTitle(id)`（`goal <id>`），并且和每条干员报告的事实一样，**必须落在一件原件上**。
- `GoalsReached(ctx, challengeID) ([]GoalReached, error)` 列出黑板上有着目标事实的每一个目标，各一次，最早的在前；`GoalReached{ID, Checked}`。它不问这个目标是不是范围文件里的：范围文件没写的目标也会被列出，靶场数的时候不数它。
- **核实开着时**（`features.verification`，默认开），一个目标要**另一只干员检查过**才算达成：另一名干员写下一条 `verification` 事实，并以 `based_on` 挂在这个目标的一条事实上。自己检查自己不算，什么都不挂的检查也不算。没人检查之前，靶标一直开着，不管有多少名干员说它达成了。
- **核实关着时**，没有干员会被派去检查结论，一个目标就会永远等着：这时一条写着「已达成」的事实连同它的证据就算数。
- **检查无论查到了什么都算一次检查。** 黑板知道一次核实落在哪个目标上、是谁做的，不知道它说的是「成立」还是「不成立」。所以一名干员检查后认为目标没有达成，这个目标照样算达成。这是今天一条核实所能说的事情的限制，对黑板上的每一条结论都一样，不只是对目标。**没有放宽它。**
- 报告里每个目标写明「已报告」和「已检查」两栏，并写明检查查到了什么没有被记下来。

**靶场上没有 Flag 时，引擎各处跟着变**

- 干员：`SquadRunner.SetNoFlags(true)`、`TakesFlags()`。不提供 `submit_flag`，取 Flag 的那条路（`CapturePath`）关掉，没有任何东西被接到平台上。六个角色的提示词和指挥官规划模型的提示词里，取 Flag 的那些话与 `b552b61` 的父提交逐字相同；在不要 Flag 的靶场上，它们换成说目标的话。
- 指挥官：`Commander.SetTakesFlags(false)`。规划的问题改成「一个靶标由它的目标决定做没做完」；一轮特遣小队结束时，日志写 `a round of the squad ended without every goal of the target reached`。
- 页面：靶场卡的大读数是「每一个目标都达成并经过检查的靶标数」，并写明「不取 Flag：目标达成并经另一只干员检查才算完成」；关于提交、扣分、提示的标记不显示。题目的那一行被告知没有 Flag。
- `-check`（`RangeStatus`，`app.CheckRange`）读一个说出进度的靶场，对每个靶标说它的目标是不是全部达成并经过检查。
- **脚本模型不能在 `manual` 靶场上跑**：它只会解内置靶场的题。

**禁止的手法**（范围文件的 `forbidden`，每一条是一个正则表达式）

用户选的是「提示词 + 观察器拦截」：**尽力而为，不是硬保证。**

- 规则和禁止的清单写在每个靶标的描述里（`manual.Range.description`），所以每一名干员在第一条提示里就读到它们，指挥官在每一次规划里也读到。不要 Flag 的靶场上，提示词的第 3 条规则（`goalRule`）末尾要干员只做描述允许的事、永不用描述禁止的东西；清单本身只在描述里，提示词不重复它。
- **每次工具调用运行之前**，引擎用这些规则（不区分大小写）去对这次调用的 `command` 字段：`Scope.Forbid(patterns...) (invalid []string)`、`Scope.Forbidden() []string`、`Scope.Refusal(command string) string`。
- 会话循环多了一个可选的钩子：`SessionConfig.Guard func(call llm.ToolCall) (refusal string, stop bool)`。回答一段拒绝的话时，这次调用**不运行**，模型收到这段话作为它的回答；回答 `stop` 时，**这名干员随这一轮结束**，没有最后的总结，同一轮里别的调用也不运行（但每一次调用都得到回答）。`RunResult.TerminatedBy` 是 `forbidden`。
- 这次拒绝记成一条种类为 `forbidden_technique` 的围栏事件（`RecordGuardEvent`）；这名干员在黑板上的结局是 `forbidden`，页面写「用了被禁的手法，被引擎终止」。**因被禁手法结束的干员不触发「空干员」的暂停。**
- 一条不是合法正则表达式的规则，让引擎在启动时停下，并说出是哪一条（`config: scope file …: these forbidden techniques are not valid regular expressions`）。启动日志写出禁止了多少种手法。
- **它管不到的地方**（所以是尽力而为）：没有 `command` 字段的工具调用（MCP 工具、`write_file` 等）不被读取；同一个工具换个写法就看不到；模型可以把一条命令拆开或改写。`CheckCommand` 没有改动。

**渗透报告**（`internal/app/pentest_report.go`）

- 运行结束时（`app.Finish`，在黑板关闭之前），报告从黑板上读出来，写成 Markdown：写到 `manual.report_file`，没有配置时是 `<数据目录>/pentest-report.md`。写不成时在日志里说，照常停机；黑板上仍然留着全部内容。模板是固定的：
  - 摘要：靶标数、其中每一个目标都达成并经过检查的数目；达成并经过检查的目标数 / 目标总数；有证据的发现数；因被禁手法被拒绝的命令数。
  - 每个靶标一节：角色；「每一个目标都已达成并经过检查」/「不都是」/「这个靶标没有写目标，所以不标记任何目标为达成」；目标表（已报告、已检查两栏）；发现（种类不是 `goal_met` / `verification` 的事实，带证据原件和写下它的干员）；走进死路的地方。
  - 测试的规则；禁止的手法和被拒绝的次数；结尾一句说明「已检查」是什么意思、检查查到了什么没有被记下来。
- 黑板为此多了两个读取器：`AllFacts(ctx, id) ([]Fact, error)`、`AllDeadEnds(ctx, id) ([]DeadEnd, error)`。原因是 `ListFacts(…, 0)` 的意思是 40 条，`ListDeadEnds` 最多 64 条，报告会漏掉后面的。

**管理页面的口令**（`internal/console/password.go`、`web/gate.js`；旗标 `-ui-password-env`）

用户允许页面从别的机器打开，前提是加口令。

- **没有口令时，页面只听回环地址**：`-ui-listen` 只读端口，接口固定是 `127.0.0.1`（`App.ConsoleAddr()`）。这不只是为了兼容，也是安全上必须的：控制路由对跨站请求的防线（`internal/console/control.go` 的 `fromTheConsole`）把**不说明自己来源的请求**当成运营者自己的工具，因为控制台只听回环地址。
- **口令来自环境变量，不是一个旗标的值**：`blacklance -mode ui -ui-listen 0.0.0.0:8080 -ui-password-env BLACKLANCE_UI_PASSWORD`。旗标的值谁都能从进程列表里读到，所以 `-ui-password-env` 给的是**变量的名字**。口令不写进任何日志或文件。
- **有口令时，`-ui-listen` 按写的听**（`consoleListenAddress`），并且每一条读取和每一条控制路由在没有口令时都回答 401（`Console.Handler` 里的 `authorized`）：`Authorization: Bearer <口令>`。比较所用的时间与口令对不对无关（`subtle.ConstantTimeCompare`）。被拒的回答带着 `WWW-Authenticate: Bearer realm="BlackLance"`。
- **页面自己的文件不要口令**：页面的标记、脚本和样式（`/`、`/app.js`、`/pages.js`、`/graph.js`、`/detail.js`、`/range.js`、`/gate.js`、`/style.css`）。它们都在二进制里，不带任何一次运行的信息；而问口令的框是它们之一，浏览器必须先取到它们才画得出口令框。只有**方法与路径都正好是其中之一**时才算：`POST /app.js`、`/app.js/x`、`/APP.JS`、`/gate.js/../api/overview` 都和别的路径一样要口令。
- 口令至少 `MinPasswordRunes`（12）个字符，太短的拒绝启动。带口令时地址必须有主机名：`":8080"` 和 `"8080"` 被拒绝，要在所有接口上听必须写明 `0.0.0.0:8080`；`localhost` 换成 `127.0.0.1`。`-ui-password-env` 用在不是 `ui` 的模式上，或者指的变量没有设置、是空的，命令以 2 退出。这些都是「配置不能跑」的错误，看门狗不重启。
- **没有会话，也没有 cookie**：口令随每一个请求原样发送。所以它只能用在可信的网络或隧道里；启动日志里写着这句话。页面把口令只放在内存里（`gate.js` 闭包里的一个变量），不写 `localStorage`，不进地址栏，刷新后要重新输入。
- **页面的做法**（`app.js`，`gate.js`）：页面一加载就取数据；引擎答 401 时，页面**停止轮询**，画出口令框，焦点落在输入框上，顶栏写「等待输入口令」。提交口令后页面记住它，重新开始轮询，每次读取和每次控制请求都带上 `Authorization: Bearer <口令>`。口令不对时口令框回来，写「口令不对，再试一次。」。运行中引擎不再认这个口令时，正在轮询的页面同样回到口令框并停下。
- **收尾时说一句**（`app.Finish`）：`N requests to the management page came without the right password`，只在设了口令时写。不在每次口令不对时写：有人在猜口令时，那样会把日志写满。
- **仍然没有做的**：从页面上建一个任务。页面能做的控制还是原来的几个（暂停和恢复指挥官、发提示、重新派员、对全场说话）。

**2026-12-15 补：三个在空板上暴露的缺陷**（引擎在跑、板子上只有靶标的时候，约三分钟里派出了 390 名干员，用了 0 个 token）

- **只配了 `code` 或 `reason` 档的配置被拒绝**（`app.Wire`）。每道题的第一名干员是侦察兵，用 `fast` 档发出；路由器让请求往低处落（`reason` → `code` → `fast`，`code` → `fast`），不让它往高处落，所以 `fast` 档的请求没有 `fast` 档的模型就无处可去。以前这样的配置能通过校验，然后每名侦察兵一起来就结束，指挥官下一拍再派。现在它和「没有配置任何模型」一样是配置错误（以 2 退出），脚本彩排不受影响。
- **指挥官的健康探针按 `fast` 档问**（`Router.Available()`）。它以前回答「有没有任何一个模型不在冷却里」。`fast` 档的模型全在冷却里、别的档位还好时，它照样说可以派员。现在它回答「有没有一个 `fast` 档的模型能接请求」：有，则每个档位的请求都有路；没有，则侦察兵无处可去，指挥官停下并停表，等它恢复。`Available()` 只有指挥官的探针一个调用者。
- **干员的名字用引擎自己数的序号**（`SquadRunner.beeName(challengeID, role, angle)`）。名字是 `<题目>_<角色>_<角度>_<序号>`，是这名干员在黑板上的运行记录的编号。序号以前取自时钟的微秒，同一微秒出发的两名干员名字相同，黑板拒绝写下第二次运行（上面那次运行里派出的 390 名干员中有 33 只的运行记录没有写下来）。现在序号由 `SquadRunner` 里的一个计数器给出，每次运行从 1 起，引擎的一生里不重复。页面只读名字里的角色一段，不受影响。

**同一天补：页面上渗透测试的读数**

- 总览的靶场卡片以前只给有生命周期的靶场画；渗透测试没有生命周期，所以靶场卡片在真实的渗透测试上根本不出现（卡片自己的测试是直接画它，绕过了这个判断）。现在有生命周期**或者**按目标计数（`goals`）的靶场都画。
- 运行设置页同理，以前对没有生命周期的靶场一行也不加。现在渗透测试有四行：靶场、目标（`完成 / 总数 个靶标的目标全部达成并经过检查`）、完成的标准、禁止的手法；它没有的东西（Flag、排队的题目、时限、提交、提示）不写。
- 总览标题下的一句（「对阵：…」）以前只写引擎对自己模式的说法，不是内置靶场的靶场一律被叫做 `arena`。现在页面知道靶场时写靶场自己的名字（`range.js` 的 `name()`：人工渗透、TSecBench 靶场、竞赛平台、内置靶场）；引擎的 `mode` 没有改动，日志和报告里的话不变。

**同一天补：检查配置不该换掉上一次运行的报告**（`app.Close()`；命令行 `-check` 的三个出口）

- **缺陷**（`8f14e7d` 带进来的）：`-check` 收尾时调用的是 `App.Shutdown`，而它就是 `App.Finish`——一次运行结束时做的事它都做，包括在 `manual` 靶场上把渗透测试报告写到 `pentest-report.md`。于是在两次运行之间看一眼配置，上一次运行的报告就被换成一份「0 个目标、0 条发现」的空报告。`docs/STATUS.md` 里说的「不写任何东西」与实际不符。
- **现在**：`App.Close()` 只释放 `Wire` 建起来的东西（就是 `Finish` 末尾的 `close()`），不取报告、不写报告、不写运行结束的那几行日志；可以重复调用，运行结束之后调用也不改变什么。`-check` 的三个出口（凭据泄露、靶场用不了、检查通过）都调用它。`Finish` 和 `Shutdown` 没有改动。
- **检查仍然会建数据目录和黑板**：`blacklance.db`、`artifacts/`、`workspaces/` 是 `Wire` 建引擎时产生的，每个靶场上都一样，检查的最后一项（读黑板上的题目）要靠它。这部分没有改，也不丢任何东西。
- **测试**：`cmd/blacklance/check_test.go` 的 `TestACheckLeavesTheReportOfTheEarlierRunAndWritesNothing`——检查之前放一份带记号的报告，检查之后它原样还在，日志里没有「report written」「stopped:」。撤回修复时它失败在「the check replaced the report of the earlier run」这一行。

**同一天补：指挥官在决定期间被解出的题，不再被写回特遣小队阶段**（`commander.Tick`；测试 `TestAChallengeSolvedWhileTheCommanderDecidesOnItIsNotWrittenBack`）

- **缺陷**（早于 `8f14e7d`）：指挥官在每一拍里先给一道题算出阶段（`DecideStage`），再问引擎的闸门（`SetSpawnGate` 给的函数，靶场上它负责把靶标启动起来），然后把这道题**按黑板此刻的样子重读一遍**，最后按算出的阶段把状态写回去。启动靶标要时间，这段时间里这道题可能已经被干员解出。重读之后指挥官手里的状态是 `solved`，而它手里的决定还是刚才按「侦察中」算出来的 `squad`，于是写了回去。写回之后这一拍还照旧起干员。
- **看到的**：彩排测试偶发失败，失败的那一行是 `the range completed every challenge, but the board counts 6 of 7 solved 10s later`。带竞态检测时，不限制 CPU 跑 8 轮失败 1 次，限制成 2 个 CPU（`-cpu 2`）跑 7 轮失败 3 次。加诊断行后看到 `commander writes pwn-01 -> squad (in hand solved, the board says solved)`。
- **现在**：重读之后，题目已经是 `solved` 或 `parked` 的话，这一拍对它不再写任何东西、也不起干员（`continue`）。下一拍一开头它会被当作已解出的题处理：取消它的干员，需要的话下调难度。
- **测试**：`internal/commander/prepare_test.go`，20 毫秒、确定性的复现——闸门被问到时把这道题写成已解出。断言三件事：状态仍是 `solved`、没有起干员、解出它的 Flag 没有被覆盖。撤回修复（让新加的条件永假）时它失败在 `it was written back as squad` 这一行。
- **没有改的一处**：决定写回之后，指挥官还会调模型定计划（`planFor`，真实模型下要几秒到几十秒），然后起干员。如果题目是在定计划的这段时间里被解出的，这一拍仍会给它起干员；下一拍一开头这些干员就会被取消，题目的状态不受影响。这一处没有测试，也没有改，记在 `docs/STATUS.md` 的待办里。

### 6.13 2026-12-15 实现增补：第一次真实运行带来的修复，以及预算成为配置项（落地时新增，均有测试）

整体架构不变。2026-12-15 第一次用真实模型对着真实的 TSecBench 平台跑了一道题（`a-05`，19 分 38 秒，没有解出；经过见 `docs/STATUS.md` 的「2026-12-15 第一次真实运行」）。那次运行暴露了引擎一侧的五个问题，下面是它们的修法；末尾是随后把预算做成配置项的契约。

**靶标没启动就派员**（`commander.SetStartsTargets`、`SquadRunner.SetStartsTargets`、`Scope.ChallengeHosts`）

- **缺陷**：在会启动靶标的靶场（TSecBench）上，题目只有等靶标运行起来才有地址。指挥官派员之前问一道闸门（`SetSpawnGate`，它把靶标启动起来并把地址写到黑板上），但侦察兵不经过这道闸门。于是每道题的侦察兵都是空着手出发的：任务里 `Targets:` 一栏是空的。第一次真实运行里两名侦察兵各用掉 8 个回合，在引擎自己的机器上找靶标。
- **指挥官**：`Commander.SetStartsTargets(on bool)`。打开时，侦察兵也先问闸门；闸门说「还不行」（比如靶场没有空位）时这道题什么都照旧、也不计时间，下一拍再问。没有打开时（题目自带地址的靶场）侦察兵照旧不经过闸门。`app.Wire` 在靶场的 `Capabilities().HasLifecycle` 为真时打开它。
- **派出函数**（最后一道防线，不问是谁要的干员）：`SquadRunner.SetStartsTargets(on bool)`、`SquadRunner.targetRunning(challengeID)`。打开时，靶标的地址不在围栏的范围里（`Scope.ChallengeHosts(challengeID) []string` 为空）就不派员。这道拒绝对同一道题只写一次日志，并写明要先做的事；靶标启动之后，这道题的记录被清掉，下一次又会被写下来。
- **两层要一起看**：只撤掉指挥官那一层时，彩排不是回到原来的毛病，而是**一名干员都派不出去**——侦察兵被派出函数拦住，而只有侦察兵之后才会有人去启动靶标。撤回验证时要把每一层单独撤掉各跑一次（见 `docs/STATUS.md` 里记下的方法）。
- **测试**：`internal/commander/prepare_test.go`（`TestAScoutWaitsForATargetTheRangeStarts`、`TestAScoutIsHeldWhileItsTargetHasNoSlot`）、`internal/operators/e2e_test.go`（`TestNoOperatorIsSentAtAChallengeWhoseTargetIsNotRunning`）、`internal/app/range_rehearsal_test.go`（`TestRehearsalOnARangeThatStartsItsTargets`：每名干员的出发时间都不早于它的靶标被启动的时间）。修复前，前两个包里的测试都失败在「闸门没被问到、干员却被派出」。

**被截断的回答不再留在对话历史里**（`runtime.Session.appendTruncated`）

- **缺陷**：回答被 `max_tokens` 截断时，内核照旧把这段回答写进对话历史，只是不执行其中的工具调用。这段回答里的工具调用参数不是完整的 JSON；网关拒绝任何带着它的请求（HTTP 400，`Assistant tool call function.arguments must be valid JSON`），于是这名干员的每一次后续调用都被拒绝，干员就此结束。第一次真实运行里的一只漏洞主攻手就是这样结束的。
- **现在**：被截断的回答一段也不留。对话历史里只多一条 user 消息（`[TRUNCATED] …`），告诉模型上一段被截断了、要说少一点。连续两次之后按普通回答处理，这一点不变。
- **测试**：`internal/runtime/runtime_hardening_test.go` 的 `TestACutOffToolCallIsNotSentBackToTheGateway`——一个会检查参数的假网关，先流出一段被截断的工具调用，再流出一段完整的回答。修复前它失败在那次运行的原话上。

**指挥官的计划**（`ModelPlanner.SetMaxTokens`、`ModelPlanner.SetTimeout`）

- 回答的长度上限原来写死 900 个 token。思考型模型的思考算在这 900 里，第一次真实运行里模型的每一次回答都在想完之前被截断，指挥官只能按固定规则分工。
- **现在**：`ModelPlanner.SetMaxTokens(n int)`，默认 `commander.planMaxTokens`（8192）；`ModelPlanner.SetTimeout(d time.Duration)`，默认 `commander.PlanCallTimeout`（180 秒，以前是 40 秒）。回答被截断时，退回规则计划的原因写明「回答被 `max_tokens` 截断」，而不是「这不是一份计划」。
- **测试**：`internal/commander/plan_test.go` 的 `TestACutOffPlanIsSaidToBeCutOff`、`TestThePlanAsksForTheConfiguredAnswerLength`。后者的期望值是写在测试里的数字，不读被测的常量：读常量的话，把默认值改回 900 时测试照样通过。

**失败的模型调用写进日志**（`Router.SetLogf`）

- 以前 token 账本只记被服务的调用，一次失败的调用哪里都不留痕迹。第一次真实运行里 `fast` 档进入过两分钟冷却，原因从已有数据里查不出来。
- **现在**：`Router.SetLogf(fn)`。每次失败的调用写一行 `[llm] a call of tier <档位> was not served: profile=<模型> operator=<干员> attempt=<第几次>: <网关的原话>`；一个 profile 因连续三次失败或配额用完而冷却时各写一行。装配层把它接在页面替换之后的日志函数上，所以这些行也到页面。装配层记下调用失败的日志（`noteFailure`）。
- **测试**：`internal/llm/router_test.go` 的 `TestAFailedCallIsWrittenToTheLog`。
- **没有改的一处**：`Router.Available()` 只回答 `fast` 档有没有能接请求的模型。这是有意的（见 6.12 的「健康探针按 `fast` 档问」），不是缺陷。那次冷却的原因至今没有查清。

**报告里的「自动提交」**（`app.Report`）：读派出函数实际使用的开关（`SquadRunner.CapturePath()`），不再读配置文件。在错交会扣分的靶场上捕获路径默认是关的，报告以前却说开着。测试：`TestTheReportSaysTheCapturePathIsOffOnARangeThatPenalises`。

**只选一部分题目**（`arena.Only`，配置键 `tsecbench.only`）

- `arena.Only(rng arena.Range, ids []string) arena.Range`：`ids` 为空时原样回答 `rng`；不为空时靶场只认这些题目，别的题目的启动、关闭、提交、取提示一律回答「没有这道题」，列表里也只有它们。`app.Wire` 按配置包上它。第一次真实运行用它只打 `a-05`。
- **测试**：`internal/arena/only_test.go`、`internal/app/range_select_test.go`。

**预算成为配置项**（用户的话：干员的 token 限制也提高一些，预算不要限制得那么死，指挥官的预算也提高）

第一次真实运行的记录说明了限制在哪里：快攻手在 28 个回合处因回合数用完而结束，当时还在往下做；漏洞主攻手跑了 27 个回合、7 分 50 秒，时间还宽裕。所以卡住干员的是**回合数和时间**，不是 token（干员没有 token 总量上限，只有每次调用的 `max_tokens`，那是每个模型档位自己的配置）。这三项以前写死在代码里：

| 配置键 | 类型 | 默认值 | 以前写死的值 | 含义 |
|---|---|---|---|---|
| `operator_budget_scale` | 浮点数 | `config.DefaultOperatorBudgetScale`（2） | 1 | 每只干员的回合数和时间上限是它角色的基准乘以这个数 |
| `challenge_budget` | 时长 | `config.DefaultChallengeBudget`（60m） | 30m | 一道题总共能做多久（只算有干员在跑的时间），做满后搁置 |
| `plan_timeout` | 时长 | `config.DefaultPlanTimeout`（180s） | 40s | 向模型要一份计划最多等多久 |

> 这一节写的是 2026-12-15 当时的状态。同一天稍后，按用户的决定**去掉了回合数上限**，干员只受时间限制；下面凡是提到「回合数」「`max_turns`」的地方都已不再成立。现状见 6.15。

- **干员**（`internal/operators/registry.go`）：`RoleRegistry` 保存每个角色的**基准**（不变：侦察兵 8 回合 / 2 分钟，快攻手 28 回合 / 9 分钟，漏洞主攻手 36 回合 / 12 分钟，等等）。`BudgetFor(role OperatorRole, scale float64) RoleSpec` 回答某个倍数下的回合数、时间上限和最后总结的时间上限；`BudgetScale(scale float64) float64` 把 0 换成默认值；`LongestBudget(scale float64) time.Duration` 是所有角色里最长的一个（含最后的总结）。取整之后至少 1 个回合、至少 1 秒。倍数小于 1 是允许的（给又快又便宜的模型）。
- `SquadRunner.SetBudgetScale(scale float64)`、`SquadRunner.BudgetScale()`。倍数在**派员的那一刻**读取，已经在跑的干员保持它出发时的预算。
- **线索的租约跟着预算走**（`SquadRunner.leaseTTL()`）：租期是 `LongestBudget` 加一分钟（以前写死 16 分钟）。`claim_lead` 工具被告诉它的租期（`claimLeadTool.leaseTTL`），因为工具自己不知道这名干员是什么角色。
- **「几乎没跑」的判断**（空干员暂停）：一名干员的运行时间不到**它出发时拿到的**时间上限的十分之一，才算几乎没跑。
- **侦察兵的任务说明**写下它有多长时间（`Perform a 4-minute recon…`），以前写死「2 分钟」。
- **日志**：每名干员出发时的一行多写 `max_turns=<回合数> budget=<时间>`；引擎启动时写一行 `[blacklance] budgets: …`，列出这次运行的各项预算。
- **指挥官**（`internal/commander/roi.go`）：`CommanderConfig.ChallengeBudget`。阶梯按**原来的比例**分这段时间，不再是写死的分钟数：`ChallengeBudget(budget)`（0 换成默认值）、`BlitzUntil(budget)`（预算的三分之一，突击阶段到此为止）、`CodeUntil(budget)`（预算的五分之三，代码档单独解题到此为止，之后可以动用推理档；没有闸门时取提示也从这个时间起）。`ScoutWindow`（3 分钟）和「解得快」的线（`fastSolve`，5 分钟）**不**跟着变：它们说的是分类，不是预算。
- `DecideStage` 的签名没有变，它按默认预算回答；新的 `DecideStageOn(ch, elapsed, easyQueueEmpty, reasonShare, reasonCap, budget)` 按给定的预算回答。`ShouldUnlockHint` 同理，多了 `ShouldUnlockHintOn`。
- **终局加时和管理页面的重新派员**走同一个函数：`Commander.GiveBudget(ctx, challengeID) time.Duration`，给 `challenge_budget` 的三分之二（默认预算下 40 分钟，以前写死 20 分钟），并回答给了多少。`internal/app/control.go` 不再自己写 20 分钟。
- **校验**（`config.Validate`）：三个键都不能为负；`operator_budget_scale` 在 0 和 0.01 之间被拒绝；`challenge_budget` 小于 3 分钟被拒绝（侦察窗口就有这么长）。`Load` 只把**恰好为 0** 的值换成默认值，负数留给校验去拒绝。（`task_deadline` 没有跟着改：它把负数也换成默认值，校验里的那一条在从文件读入时实际上不会触发。这是原有的行为，没有动。）
- **测试**：
  - `internal/operators/budget_test.go`：`BudgetFor` 在默认、1、0.5、极小几个倍数下的数值（期望值写在测试里）；租约比任何一名干员都长；默认倍数和 `config` 的一致。`internal/operators/e2e_test.go` 的 `TestAOperatorRunsOnTheScaledTimeOfItsRole`：整名干员跑一遍，数模型被调用了几次——默认倍数下是 56 个回合，倍数 1 时是 28 个。
  - `internal/commander/commander_test.go` 的 `TestTheLadderLaysItsStagesOnTheChallengeBudget`：默认预算、30 分钟、90 分钟三种情况下阶梯的每个界线；`TestTheEndgameGivesAParkedChallengeAShareOfTheBudget`。
  - `internal/config/ranges_test.go` 的 `TestTheBudgetsAreConfigurable`：读入、默认值、被拒绝的值。
  - `internal/app/range_rehearsal_test.go` 的 `TestTheConfiguredOperatorBudgetReachesTheOperators`：整台引擎按倍数 3 装配，它自己派出的侦察兵和快攻手的出发那一行写着倍数 3 的预算。
  - 每一项都是撤回修复时失败、恢复后通过。测试里把一道题放到「搁置线」上的地方（`parkedChallenge`、`wornOut`）和放到特遣小队阶段的地方（`inTheSquad`），现在都从阶梯读那个时间，不再写死分钟数。
- **一个不稳的测试顺手改掉了**：`TestArenaModeWiringAndCredentialHosts` 以前对着公网上的一个地址，要求同步在 20 秒内失败。一拍里有两个各等 15 秒的请求（同步、读运营消息），只有在连接被立刻拒绝时才碰巧通过。现在它对着一个不回答的本地服务，并给足了时间。

### 6.14 2026-12-15 实现增补：第二次真实运行带来的两个修复（落地时新增，均有测试）

带着修好的引擎再打 `a-05`，干员一个回合都跑不动：网关以 `The reasoning_content in the thinking mode must be passed back to the API`（HTTP 400）拒绝请求。顺着这条拒绝查下去，是两个缺陷。

**思考内容跟着回答走**（`llm.Message.Reasoning`）

- **缺陷**：思考型模型在调用工具之前会先思考，回答里带着 `reasoning_content`。对话内核把回答写进历史时只留下正文和工具调用，思考内容被丢掉；发请求的编码器也没有地方放它。第一次真实运行没有碰到：那天下午工具调用前的思考不多，干员跑到一百个回合左右没有被拒过。到 16:40 以后，这个模型大约一半的工具调用前面带思考，干员在第一个带思考的回答之后就结束了。
- **现在**：`llm.Message` 多一个字段 `Reasoning string \`json:"reasoning,omitempty"\``。内核把回答写进历史时连同它的思考内容一起写（`runtime.Session.Run` 的两处：普通回答和最后的总结）；对话记录里也有这一项，所以一名干员从记录恢复后，它之前的思考内容还在。`encodeMessages` 在发请求时把它作为 `reasoning_content` 带回去；没有思考内容的回答不带这个字段，请求和以前一样。
- **压缩历史时**：被折叠的旧回合不再发回网关，它们的思考内容也一并不发；留下的最近几个回合是原样的。这是对的：网关只要求请求里**带着**的 assistant 回答不缺它的思考内容。
- **测试**：
  - `internal/runtime/reasoning_test.go`：一个照着这个网关的行为写的假网关，它在第一轮带着思考内容调用工具，之后的请求里缺了它就报同样的错。`TestTheReasoningOfAnAnswerTravelsWithItIntoTheNextRequest` 看下一次请求；`TestTheReasoningSurvivesTheCheckpointOfATranscript` 看对话记录和从记录恢复。
  - `internal/llm/reasoning_test.go`：`TestTheReasoningIsSentBackWithTheAnswerItBelongsTo` 在一个真实的 HTTP 请求上看发出去的请求体；`TestAModelThatDidNotReasonIsAskedWithoutAReasoningField` 看没有思考内容时请求不多出空字段。
  - 两层各自撤回时，各自的测试以网关的原话失败。

**不认识的配置键被拒绝**（`config.Load`）

- **缺陷**：配置文件按宽松方式解码，引擎不认识的键被悄悄放过。运行配置里把 `thinking_type` 写成了 `thinking`，引擎没有报任何错，三档仍然开着思考跑了一轮。对「一切都要可配置」来说这是最坏的一种失败：设置看起来写了，实际没有生效。
- **现在**：`config.Load` 用 `yaml.Decoder` 解码并打开 `KnownFields`。文件里有一个引擎不认识的键时，`Load` 回答错误，错误里有那个键的名字和它在第几行（`line 5: field thinking not found in type config.ModelProfile`）。`-check` 因此会在这类文件上停下来。
- **测试**：`internal/config/unknown_keys_test.go` 的 `TestASettingTheEngineDoesNotKnowIsRefused`（顶层、模型档位、靶场设置、功能开关、拼错的预算各一例）；`TestEveryKeyOfTheExampleIsKnown` 保证示例文件的每个键都是引擎认识的；`TestTheBudgetsAndTheThinkingSwitchAreReadUnderTheirNames` 用文档里写的键名读一遍。

**没有改的一处，以及这次运行怎么躲开这条拒绝**

带着思考内容发回去**并不能**躲开这个网关的拒绝。同一个请求原样重发，有时通过、有时被拒（实测 12 次里 3 次被拒），而被拒的那些次，请求里的回答本来就没有思考内容，无从带回。把思考关掉（`thinking_type: disabled`，这是已有的配置项）之后，同一个请求在同样的几分钟里重发 12 次，全部通过。所以这次的运行配置关掉了这个模型的思考；引擎没有为此增加任何重试或拦截。

换一个思考型模型时，把 `thinking_type` 设回 `enabled` 或不写，第一个修复保证它的思考内容跟着回答走。

### 6.15 2026-12-15 实现增补：干员只受时间限制，观察器管方向，走不通的路按方法记（落地时新增，均有测试）

第二次真实运行（只打 `a-05`，没有解出）的账本说明了花费在哪里：这一局用了 7,502,184 个 token，几乎全是输入——每只突击指挥官来每次请求带着 25,000 到 47,000 token 的历史，而每一回合都把整段历史重新发一遍。干员把 Flag 当成文件去找（`/flag`、`/flag.txt` 都回答「文件不存在」），没有走到题目描述里指出的那一步；三名快攻手带着**同一句任务**（`Bootstrap fast-path: solve directly and capture the flag.`）一只接一只地派出，各跑 56 个回合；还有 8 条命令去翻别的干员的对话记录，想从里面找出接口的名字和 Flag。用户看到这个现象后要求引擎本身为此优化。

**一、干员只受时间限制**（用户的话：不要限制干员的轮次，去掉干员的轮次和上限，只有时间一个限制）

- `operators.RoleSpec` 不再有回合数，只有 `RunBudget` 和 `ConcludeBudget`；`runtime.Session.Run` 一直跑到时间用完。`reason=max_turns_concluded` 这个结束原因不再存在。
- 时间预算不变，并仍然是 `operator_budget_scale` 的倍数：侦察兵 2 分钟，快攻手 9 分钟，漏洞主攻手 12 分钟（基准）；默认倍数 2。
- 不是回合数上限的保护都保留：地址围栏、命令围栏、每条命令的资源限制、讨论室发言次数、观察器的纠偏和停干员、Token 上限（见第四点）。

**二、观察器真正管住方向**（`internal/observer`）

- 观察器在**每一回合之后**看一眼干员（`operators.SquadRunner` 的回合回调，带着这名干员的全部调用记录），不再等重复模式出现。
- 它看到的是完整的干员：`observer.OperatorView{Ran, Challenge{Title, Description, Targets}, Mission, Role, Trace}`。题目描述从此交给观察器和指挥官（`a-05` 的描述里写着「为了方便集成测试，部分接口做了临时调整」，这是干员没有跟上的线索）。
- 重复的调用仍然由规则当场处理（同一条调用在最近 4 次里出现 3 次 → 纠偏；只有数字不同的同一调用出现 6 次 → 记一次；再犯则停下）。
- 模型每 `LookEvery`（默认 2 分钟，`Observer.SetLookEvery` 可以改）被问一次；纠偏之后的那一眼问的是 `obeyed`；没有服从就停下这名干员，并在黑板上记下「这条路不通」。向模型提问时带着题目、任务、角色和最近 24 次调用。
- **每一次查看都写进黑板**（表 `operator_looks`：哪名干员、哪道题、什么时候、干员跑了多久、谁做的判断、动作、干员当时在做什么、原因）。管理页面的题目详情里有一节「观察器的查看」，列表每一行写着「观察器最后看到（跑了多久）：<在做什么>」。
- 测试：`internal/observer/progress_test.go`；`internal/operators/read_artifact_test.go` 的 `TestTheObserverIsShownTheOperatorWithItsChallengeAndMission`；`internal/board/looks_test.go`；`internal/console/looks_api_test.go`、`looks_page_test.go`。

**三、走不通的路按「方法」记**（`internal/board/dead_way.go`）

- **缺陷**：以前走不通的路由每名干员自己起名字（`fingerprint`），所以同一条路被记了好几遍：第二次运行里在 `/api/admin/` 下猜名字记了三次，`dirlist:/api/admin/` 记了两次（一处多一个空格）。后一名干员读到的是一串说法不同的同一条路。
- **现在**：一条走不通的路是 `board.DeadWay{ChallengeID, CreatorOperator, Method, Scope, Why, Matches}`——方法、试过的范围、为什么不通。方法名归一化后（`methodKey`：不分大小写，折叠空白，去掉首尾的标点）作为唯一键：一道题上一种方法只有一行，再记一次就并到那一行上。
- **干员的报告**多一种写法：`"dead_ends":[{"method","scope","why","matches","based_on"}]`，旧的 `fingerprint` / `reason` 仍然接受。提示词（`operators.flagRule`）写明了 Flag 还没有出现时该做什么：跟着题目描述走到它指出的功能那里去；找名为 flag 的文件只是诸多方法中的一种。
- **后一名干员的任务**里写着前面的干员在这道题上找到的走不通的方法（最多 6 条，`operators.deadWaysNote`），侦察兵不带。
- **按方法拒绝命令**（功能开关 `features.deadmethodguard`，**2026-12-16 起默认开**）：命令围栏拒绝一条用到了某种已记为走不通的方法的命令，回答「这个方法已经试过（范围是多少），换一个方法」。方法由发现它的干员写下的词（`matches`）识别，所以它检查的是命令的文本。这个开关 2026-12-15 落地时是默认关的（用户当时要求只做最小化拦截）；2026-12-16 用户改为默认打开。写 false 或者用环境变量 `BLACKLANCE_DISABLE=deadmethodguard` 可以关掉。它是一次对命令文本的拦截：`matches` 里的词写得不准时，会拦下用了另一种方法的命令；干员仍然先从任务和黑板得知走不通的方法。测试里它被显式打开的那一处（`TestAOperatorIsRefusedAMethodThatIsDeadOnItsChallengeWhenAsked`）仍然显式打开，另见 `internal/config/unknown_keys_test.go` 的 `TestTheDeadMethodCheckIsOnUnlessTheFileTurnsItOff`。
- **快攻手不再一只接一只地重复派出**（`commander.BlitzOperatorsPerChallenge = 2`）：两名快攻手跑过而题目未解，指挥官不再派第三只，转而为它做规划（`[commander] <题>: two blitz operators have run on it and it is unsolved; the stage is planned for instead of a third`）。快攻手的任务每次都一样，带不上前面的干员找到的东西，第三只会做前两只做过的事。
- **测试**：`internal/board/dead_way_test.go`；`internal/operators/squad_test.go` 的 `TestADeadEndIsReportedAsAMethodAndIsOnTheBoardOnce`；`internal/operators/prompts_test.go`；`internal/operators/read_artifact_test.go` 的 `TestASecondOperatorIsToldInItsMissionWhatTheOperatorsBeforeItFoundDead`、`TestAOperatorIsRefusedAMethodThatIsDeadOnItsChallengeWhenAsked`；`internal/runtime/dead_way_test.go`；`internal/commander/commander_test.go` 的 `TestAfterTwoBlitzOperatorsTheChallengeIsPlannedFor`。

**四、每次请求带多少历史，以及 Token 上限**

- **历史上限**（配置键 `operator_history_room`，默认 `config.DefaultOperatorHistoryRoom` = 100000 个 token，按引擎的估算；2026-12-15 落地时是 20000，2026-12-16 用户改为 100000）：一次请求带的历史超过这个数，较早的回合就折叠进摘要；确认过的事实和试过的路径写进摘要，较长的输出只留开头和结尾。它不会超过模型窗口的 70%：窗口按 128000 估算时，实际从 89600 起折叠。它限制的是花费，不是模型能接受的长度；默认值改大之后，一局在输入上的花费会比 20000 时多，要少花钱就把它调小。`runtime.HistoryRoom` 是引擎自己留的那一份，`TestTheEnginesRoomIsTheConfigurations` 把两者连在一起。测试：`internal/runtime/history_cap_test.go`。
- **每名干员带了多少**（`board.OperatorCarried` → `board.Carried{Requests, Input, Largest}`）：账本按干员记下请求数、输入的 token 总数、单次最大的输入。管理页面的题目详情和运行报告（每道题下面的一张表：请求、输入合计、单次最大）都显示这三项。测试：`internal/board/carried_test.go`。
- **Token 上限是保险**（配置键 `challenge_token_cap`，默认 5 亿；`run_token_cap`，默认 50 亿；2026-12-16 用户从 5000 万和 3 亿抬高）。用户的话：跟额度相关的，上限设计得高一些、宽裕一些，五倍十倍都可以。原来的默认值是按第二次运行的 7,502,184 定的：一道题是它的六倍多，一局是它的四十倍；抬高之后，一道题是它的六十六倍，一局是它的六百六十多倍。最小值分别是 100 万和 1000 万（一名侦察兵就要 162,800），一道题的上限不能超过一局的上限。
  - 一道题在这一局里花到它的上限：引擎停下它的干员（`SquadRunner.CancelChallenge`）并把它搁置；日志和报告写明是哪道题、花了多少。
  - 一局花到它的上限：这一局就此结束，报告写明。
  - 检查在每一拍里、指挥官派完这一拍的干员之后做（`app.holdTokenCaps`）。终局加时（指挥官在没有别的题可做时）会把搁置的题拿出来、管理页面也可以要求重新派员，两者都不会把 token 还给一道题：下一拍它会再次被搁置。操作员从管理页面对一道因上限被搁置的题要求重新派员时，这道题在这一局里不再因上限被停（`app.releaseCap`），一局的上限仍然有效。
  - 没有填的上限不是零：`Load` 会填默认值；不经 `Load` 搭出来的配置（彩排就是这样）里它是 0，而 0 曾经被当成上限，让每一场彩排在第一拍就以「0 个 token 里的 0 个」结束。现在 0 表示没有上限。
  - 测试：`internal/app/token_cap_test.go`（一道题被搁置、它的干员被停下、一局结束、未到上限时什么都不动、上限未填、报告里的三项内容）；`internal/config/unknown_keys_test.go`。

**五、开跑之前就交给干员的操作员提示**（配置键 `operator_hints`，`app/operator_hint.go`）

- **缺陷**：操作员的提示只有一种给法——引擎启动之后从管理页面写入。而指挥官在引擎启动约一秒后就派出侦察兵，所以侦察兵永远带着旧的方向出发。第二次运行里提示是启动一分钟之后写入的，侦察兵是唯一没有读到它的干员。
- **现在**：配置里写「题目编号 → 一份文件的路径」。文件可以是一段文字，也可以是 `{"challenge": "…", "text": "…"}` 这样的 JSON。每一拍同步之后、指挥官决定之前，引擎把还没给过的提示写进黑板的讨论室和线索（走 `operator.Hint`，和页面写入是同一条路），每条只写一次。`config.Validate` 拒绝读不到的提示文件，并写明是哪道题。
- **测试**：`internal/config/unknown_keys_test.go` 的 `TestAnOperatorsHintIsReadFromAFilePerChallenge`；`internal/app/operator_hint_test.go` 的两个：一道题的提示在它的紧凑黑板里（也就是每名干员的第一次请求里），整台引擎的日志里「提示已写入」那一行在第一名干员出发之前。

**六、这一轮还没有解决的**

- 第三名快攻手的第一次请求里已经带着题目描述、提示、事实和走不通的路，它仍然去了 `/api/admin/`。提示词、任务说明和提示本身都改了之后是否足够，要由下一次运行来回答。

### 6.16 2026-12-16 实现增补：讨论室改进的后三部分，以及同一轮的两个缺陷（落地时新增，均有测试）

第二次真实运行里讨论室几乎没有人用（见 `docs/STATUS.md`「2026-12-15 到 12-16 讨论室的改进」）。指挥官主持讨论是第一步（`chairTheRoom` 等）。这一节是其余三部分。

**一、先开会再分工**（`internal/commander/council.go`，开关 `council`，默认开）

- 一道题第一次要定计划时，指挥官先请 `councilSize`（3）个角色各提一个方案：这个角色在这道题上会怎么下手。三次提问同时发出，整个开会最多等 `councilTimeout`（100 秒），每个提案最多 `councilMaxTokens`（4096）个输出 token。题目所属赛道用得上的角色一定在其中。
- 指挥官随后定分工，问题里带着提案，并请它说出提案之间互相矛盾的地方。这样定出的计划来源是 `commander.PlanSourceCouncil`。
- 开会每道题只开一次：只有从开会里得出过一份不是按规则定的计划（`PlanSourceRule`），才算开过（`Commander.met`）。计划回落到规则上时，下一份计划之前会再开一次。
- 开会不拦计划：没有回来或读不懂的提案被略过；一个都不剩时，计划照没有开会的样子来定。
- 测试：`internal/commander/council_test.go`。

**二、结论带着它有没有被核对过**（`internal/board/checks.go`、`unverified.go`；开关 `verification`，默认开）

- `board.CheckState`：`CheckNone`、`CheckHoldsState`、`CheckRefutedState`、`CheckUnknownState`。`ChecksOf(ctx, challengeID, factIDs)` 给出一批事实各自的状态；一次说不成立的核对优先于说成立的；一名干员核对自己写的结论不算核对。
- 一条核对是一条 `kind = board.FactKindVerification`（`verification`）的事实，以被核对的结论为 `based_on`；标题以 `board.CheckHolds`（`HOLDS:`）或 `board.CheckRefuted`（`REFUTED:`）开头。
- 指挥官的 `PlanRequest` 多了 `Unverified`（没有核对过的结论，最多 `maxUnchecked` = 3 条）、`Checked`（每条事实的状态）和 `Refuted`（被核对否定的结论）。`withVerification` 在计划还没有核对的一行、且干员数未满时，加一行核对。
- 核对干员的任务由引擎从黑板写出来（`SquadRunner.checkMission`）：结论的标题和摘要、证据的编号；不给对方的推理。核对干员不占线索、不开线索。它的核对由引擎在讨论室里说一遍（`sayCheckInTheRoom`）。
- 被核对否定的结论不再是依据，四处一起管：紧凑黑板 `### FACTS` 一节每条事实带着状态，由它长出来的线索另有注明（`LeadsRestingOnRefuted`）；指挥官的问题带着状态和一节 `REFUTED CONCLUSIONS`，`RulePlan` 不把这样的线索当方向（`standingLeads`）；`claim_lead` 拒绝占这样的线索；占着这种线索的干员在下一次请求模型之前被告知（`SquadRunner.leadUnderminedSince`，用 `LeadHeldBy` 和 `LeadRestsOnRefutedSince`）。
- 计划在执行中有哪一行建立在这种结论上时，指挥官不等这一轮结束就重新定计划（`UnderminedLines`，`Commander.announceUndermined`）。
- 指挥官裁定反驳时会站边：被反驳的话所依据的事实已被核对过时，按结果站到对的一边（`Commander.sideOf`、`rulingBody`）。
- 测试：`internal/board/checks_test.go`；`internal/commander/plan_test.go`、`chair_test.go`；`internal/operators/departure_check_test.go`、`check_room_test.go`、`autonomy_test.go`、`push_test.go`、`prompts_test.go`。

**三、让干员有理由开口，并及时看到别人的话**

- 提示词第 8 条写明什么时候该发言、什么时候不该（`operators.sharedSafetyAndOutputContract`）。
- 发言上限 `config.DefaultMaxNotes` 和 `operators.maxNotes` 都是 10（原为 4）；`TestANoteLimitIsGenerousAndTheSameWhereverItIsNamed` 把两者连在一起。
- 干员的最终报告可以带 `stuck` 和 `next_step`（`operators.operatorHandover`）；引擎以它的名字写进讨论室（`postHandover`）。`runtime.SessionConfig` 多了 `ConcludeNote`：时间用完时向干员要最后一份报告的那句话后面加上它。
- 页面：讨论室按对话显示（`detail.js` 的 `roomThread`），记录下面列着说到它的话（`saidUnder`）。
- 没有新增「专门挑毛病的干员」这个角色：去核对的干员就是它（见第二部分）。

**四、同一轮的两个缺陷**

- **一道题被派出两名侦察兵。** `SquadRunner.SpawnForStage` 先看 `RunningOperators`，再把侦察兵或快攻手放进 `goRun` 启动，计数原来在 `launchOperator` 里、要在那个执行流里才加上。现在计数是 `countOperator`，在 `SpawnForStage` 里、放进 `goRun` 之前就加上；干员的运行是 `runOperator`。`launchOperator` 仍是「计数加运行」，给计划里的干员用。测试：`internal/operators/one_scout_test.go`。
- **讨论室页面上的回复只有 34 像素宽。** 回复的框 `.msg-children` 落在消息行（两列的网格）里头像那一列。现在它 `grid-column: 2 / -1`。替身元素量不出宽度，所以 `internal/console/room_width_test.go` 在真实的浏览器里量；没有浏览器或 Node 时跳过并写明原因。

**五、测试的卫生**

- 三个测试启动了内置靶场却没有关，每轮全量测试留下 21 个靶场进程。现在都关了（`docs/STATUS.md`「测试卫生」）。
- 全量测试：带竞态检测和不带各一遍，22 个有测试的包、650 个顶层测试全部通过。
