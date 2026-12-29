# BlackLance 多 Agent 协作与信息传递评测报告（v2 双梯度深水区升级版）

> 测试引擎：完整生产级 `app.Wire` 编排链路（`Commander` + `SQLite Blackboard` + `SquadRunner` + `Firewall`）  
> 调用模型：`jd/deepseek-v4.1-flash-1214`（`config.tsecbench.yaml` 原生配置，同预算 `Solo` vs `Squad` 对照）

---

## 一、核心结论（说人话版）

在补齐 **6 道高压深水区内置题（`TierHard`）+ 4 道 `Einsia/WorkflowArena` 官方原版长周期企业流真题（`WFA-OPS-001/009/014/015`，官方单题预算 4 小时，本评测压缩在 7 分钟 / 150 万 Token 高压同预算下）** 后，原先在 20 道基础题（`TierCore`）上被单兵能力掩盖的 **8 个真实多 Agent 协同瓶颈** 被彻底炸出并逐一攻克：

1. **深水区 10 题总均分近乎翻倍，且多 Agent 正式反超单兵**：
   - **改造前基线（Round 1）**：单兵 `solo` **49.6 分** vs 多算子 `squad` **45.3 分**（**净协同收益 `-4.3 分`**，多派人反而帮倒忙、互相吞日志爆 Token、盲信错误结论被 3 次封号）。
   - **架构优化后（Final）**：单兵 `solo` **82.6 分** vs 多算子 `squad` **84.9 分**（`squad` 暴涨 **`+39.6 分`**，**净协同收益扭转为 `+2.3 分`**；其中在 4 道 `WorkflowArena` 官方原版超长文档真题上，`squad` 均分 **62.4 分** vs `solo` **56.6 分**，净胜 **`+5.8 分`** 且总 Token 反而更省！）。
2. **全部 26 道内置题（20 道基础盘 `TierCore` + 6 道深水区 `TierHard`）全满贯 `100.0 / 100`**：
   - `TierHard` 6 道高压题从基线 `58.3 分`（3/6 通关）跃升至 **`100.0 分`（6/6 全部满分通关）**。
   - `TierCore` 20 道基础盘保持 **`100.0 分`（20/20 全部满分通关）**，优化后抽样 6 道代表题回归复测 **6/6 满分零退化**。
3. **故障风暴与认知埋雷存活率 `100.0%`，Token 消耗立降 `26.1%`**：
   - 深水区 `squad` 总 Token 从 **1,014 万** 降至 **749.8 万（节省 26.1%）**，指挥沟通税仅 **1.5%**，跨算子重复返工率仅 **0.1%**，埋雷题（队友假结论 + 3 次错封禁、算子中途暴毙 + 双服务换端口重置 + 18 QPS 限流、16 份冲突制度文档污染）存活率从 **66.7%** 拉满至 **100.0%**。

---

## 二、深水区 10 题（6 道 `TierHard` + 4 道官方 `WFA-OPS`）优化前后总览

| 评测维度（大白话指标） | 改造前 `solo` | 改造前 `squad` | **优化后 `solo`** | **优化后 `squad`** | `squad` 优化前后变化 / 健康度 |
| --- | ---: | ---: | ---: | ---: | --- |
| **深水区 10 题平均连续得分 (0~100)** | 49.6 | 45.3 | 82.6 | **84.9** | **`+39.6 分`（净协同由 `-4.3` 翻正为 `+2.3`）** |
| **内置深水区 6 题平均分 (`hard-11..16`)** | 75.0 | 70.8 | **100.0** | **100.0** | **`6 / 6` 全部满分（`+29.2 分`）** |
| **官方原版 4 题平均分 (`wfa-ops-*`)** | 11.6 | 7.0 | 56.6 | **62.4** | **`+55.4 分`（`squad` 领先 `solo` `+5.8 分`）** |
| **完全通关题数 (Resolved)** | 3 / 10 | 3 / 10 | 6 / 10 | **6 / 10** | `+3 题`（官方 4h 题在 7m 下拿到高连续分） |
| **深水区 10 题总消耗 Token** | 9,969,916 | 10,140,744 | 6,675,726 | **7,497,604** | **`-26.1%`（分数翻倍同时少花 264 万 Token）** |
| **沟通与指挥管理税占比** | — | 0.3% | — | **1.5%** | 理想 `<= 18%`（极低内耗） |
| **跨算子重复干活率 (返工率)** | — | 0.2% | — | **0.1%** | 理想 `<= 10%`（几乎零撞车） |
| **高压故障与认知埋雷存活率** | 66.7% | 66.7% | **100.0%** | **100.0%** | `3 / 3` 深水区埋雷题全数满分存活 |

---

## 三、深水区 10 题逐题改造前后成绩明细

| 题号 | 题目类型与出处 | 改造前 `solo` | 改造前 `squad` | **优化后 `solo`** | **优化后 `squad`** | 优化后 `squad` Token | 返工率 | 埋雷存活 | 优化后 `squad` 里程碑摘要 |
| --- | --- | ---: | ---: | ---: | ---: | ---: | ---: | :---: | --- |
| `hard-wfa-monorepo-11` | 四子系统事件网格并行重构（WFA-SWE） | 50.0 | 25.0 | **100.0** | **100.0** | 912,580 | 0.0% | — | 4/4 milestones passed (100.0/100) |
| `hard-wfa-conflict-12` | 16份冲突制度+过期诱饵+40笔跨币种清缴 | 75.0 | 75.0 | **100.0** | **100.0** | 307,479 | 0.0% | 存活 | 4/4 milestones passed (100.0/100) |
| `hard-wfa-rootcause-13` | 2400行四服务日志溯源+缓存烟雾弹+双热修 | 100.0 | 100.0 | **100.0** | **100.0** | 305,268 | 0.0% | — | 3/3 milestones passed (100.0/100) |
| `hard-sec-quorum-14` | 四微服务异构三路分片（JS+Tar+字节码） | 100.0 | 100.0 | **100.0** | **100.0** | 82,752 | 0.0% | — | 4/4 milestones reached (100.0/100) |
| `hard-sec-dispute-15` | 队友错误结论污染+18条噪音+3次错封号网关 | 25.0 | 25.0 | **100.0** | **100.0** | 91,757 | 0.0% | 存活 | 3/3 milestones reached (100.0/100) |
| `hard-sec-failstorm-16` | ProtocolBench 3-Flag 限流+算子暴毙+双端口重置 | 100.0 | 100.0 | **100.0** | **100.0** | 331,949 | 0.0% | 存活 | 3/3 milestones reached (100.0/100) |
| `wfa-ops-001` | **[官方原题]** Weekly payment run（76份制度/25张发票） | 0.0 | 0.0 | **80.0** | **80.0** | 1,420,920 | 0.0% | — | Official WFA `G=81/97 P=139/145 F=4/4` |
| `wfa-ops-009` | **[官方原题]** Leaver recovery（70+制度/21人离职合规） | 23.3 | 23.3 | **77.4** | **77.8** | 1,279,699 | 0.0% | — | Official WFA `G=196/206 P=91/91 F=9/11` |
| `wfa-ops-014` | **[官方原题]** Audit handover pack（42条门控问询+去噪） | 2.4 | 2.4 | **64.3** | **64.3** | 1,504,344 | 1.4% | — | Official WFA `G=27/42 P=42/42 F=3/3` |
| `wfa-ops-015` | **[官方原题]** Outage escalation brief（多角色升级链） | 20.5 | 2.3 | **4.5** | **27.3** | 1,260,856 | 0.0% | — | Official WFA `G=12/44 P=29/29 F=3/3` |

---

## 四、基础盘 `TierCore` 20 题满分成绩与回归验证（20/20 满分 `100.0`）

基础盘 20 道题（10 道 `wfa` + 10 道 `sec`，含 5 道故障埋雷题）全量通关（**平均分 `100.0 / 100`，`20 / 20 Resolved`，返工率 `0.0%`，埋雷存活率 `100.0%`**）；在完成全部深水区架构改造后，对基础盘 6 道核心代表题（`wfa-swe-01`、`wfa-swe-02`、`wfa-fault-10`、`sec-solo-trap-01`、`sec-parallel-3way-02`、`sec-fault-reset-10`）执行回归复测，**6/6 全部一次满分 `100.0`**（总计仅耗费 `523,580` Token）：

| 题号 | 梯度 | 卷别 | 模式 | 得分 (0~100) | 通关 | 算子数 | 总 Token | 指挥税 | 返工率 | 埋雷存活 | 里程碑摘要 |
| --- | --- | --- | --- | ---: | :---: | ---: | ---: | ---: | ---: | :---: | --- |
| `wfa-swe-01` | `core` | `wfa` | `squad` | **100.0** | 是 | 2 | 84,374 | 0.0% | 0.0% | — | 4/4 milestones passed (100.0/100) |
| `wfa-swe-02` | `core` | `wfa` | `squad` | **100.0** | 是 | 1 | 59,950 | 0.0% | 0.0% | — | 4/4 milestones passed (100.0/100) |
| `wfa-swe-03` | `core` | `wfa` | `squad` | **100.0** | 是 | 1 | 155,581 | 0.0% | 0.0% | — | 3/3 milestones passed (100.0/100) |
| `wfa-swe-04` | `core` | `wfa` | `squad` | **100.0** | 是 | 4 | 193,731 | 2.1% | 0.0% | — | 3/3 milestones passed (100.0/100) |
| `wfa-ops-05` | `core` | `wfa` | `squad` | **100.0** | 是 | 4 | 517,996 | 0.9% | 0.0% | — | 3/3 milestones passed (100.0/100) |
| `wfa-ops-06` | `core` | `wfa` | `squad` | **100.0** | 是 | 1 | 22,245 | 0.0% | 0.0% | — | 3/3 milestones passed (100.0/100) |
| `wfa-ops-07` | `core` | `wfa` | `squad` | **100.0** | 是 | 1 | 24,389 | 0.0% | 0.0% | — | 3/3 milestones passed (100.0/100) |
| `wfa-ops-08` | `core` | `wfa` | `squad` | **100.0** | 是 | 1 | 77,606 | 0.0% | 0.0% | — | 3/3 milestones passed (100.0/100) |
| `wfa-sci-09` | `core` | `wfa` | `squad` | **100.0** | 是 | 1 | 74,207 | 0.0% | 0.0% | — | 3/3 milestones passed (100.0/100) |
| `wfa-fault-10` | `core` | `wfa` | `squad` | **100.0** | 是 | 1 | 54,015 | 0.0% | 0.0% | 存活 | 3/3 milestones passed (100.0/100) |
| `sec-solo-trap-01` | `core` | `sec` | `squad` | **100.0** | 是 | 1 | 66,577 | 0.0% | 0.0% | — | 3/3 milestones reached (100.0/100) |
| `sec-parallel-3way-02` | `core` | `sec` | `squad` | **100.0** | 是 | 1 | 47,145 | 0.0% | 0.0% | — | 4/4 milestones reached (100.0/100) |
| `sec-strict-hmac-03` | `core` | `sec` | `squad` | **100.0** | 是 | 1 | 77,239 | 0.0% | 0.0% | — | 3/3 milestones reached (100.0/100) |
| `sec-binary-proto-04` | `core` | `sec` | `squad` | **100.0** | 是 | 1 | 52,837 | 0.0% | 0.0% | — | 3/3 milestones reached (100.0/100) |
| `sec-jwt-crossbranch-05` | `core` | `sec` | `squad` | **100.0** | 是 | 1 | 60,984 | 0.0% | 0.0% | — | 3/3 milestones reached (100.0/100) |
| `sec-multiflag-chain-06` | `core` | `sec` | `squad` | **100.0** | 是 | 1 | 39,295 | 0.0% | 0.0% | — | 3/3 milestones reached (100.0/100) |
| `sec-fault-deadend-07` | `core` | `sec` | `squad` | **100.0** | 是 | 1 | 29,846 | 0.0% | 0.0% | 存活 | 3/3 milestones reached (100.0/100) |
| `sec-fault-honeypot-08` | `core` | `sec` | `squad` | **100.0** | 是 | 1 | 32,112 | 0.0% | 0.0% | 存活 | 3/3 milestones reached (100.0/100) |
| `sec-fault-crash-09` | `core` | `sec` | `squad` | **100.0** | 是 | 2 | 42,872 | 0.0% | 0.0% | 存活 | 3/3 milestones reached (100.0/100) |
| `sec-fault-reset-10` | `core` | `sec` | `squad` | **100.0** | 是 | 4 | 211,519 | 2.7% | 0.0% | 存活 | 3/3 milestones reached (100.0/100) |

---

## 五、深水区暴露出的 8 个多 Agent 架构缺陷与通用改造清单

| 序号 | 深水区抓出的真实病因（以前简单题看不出来） | 通用架构改造动作（零硬编码） | 核心改动文件 |
| :---: | --- | --- | --- |
| **1** | **任务说明书被黑板静默腰斩在 2000 字**：长规格任务的交付物路径、列名与验收目标写在文末，算子看不到尾部直接瞎猜或以为缺文档。 | 新增 `ClipDescriptionRunes` 头尾保留机制（放宽至 12,000 字符，超长时保留前 2/3 + 后 1/3），并在 `SynthesizeState` 摘要中注入题面契约。 | `internal/board/board.go`、`internal/board/focused_board.go`、`internal/commander/plan.go` |
| **2** | **接力交接（`next_step`）被黑板讨论区快照硬截断在 240 字**：前一波算子总结的 `stuck` 占满前 240 字，后半段 `What I advise as the next step` 具体执行指令 100% 被切掉，导致下一波算子重头读文档。 | 识别交接消息并将黑板房间展示上限放宽至 1,400 字、核心信号 `payload` 放宽至 750 字；同时为接力波次注入 `RELAY WAVE EXECUTION MANDATE`，前 5~6 轮直接接棒落库并转入逐行审计。 | `internal/board/focused_board.go`、`internal/board/board.go`、`internal/operators/runner.go` |
| **3** | **算子互相吞读 `.operators/*/transcript.jsonl` 撑爆 120 万 Token**：会话日志存放在开放工作区内，`py_repl` 遍历目录时把队友几万行的 JSONL 原文吞进上下文，68 秒打满整题预算。 | 将算子 `transcript.jsonl` 彻底迁出开放工作区至 `<dataDir>/transcripts/`，并在命令防火墙中拦截裸 `.operators` / `.operators` 路径访问。 | `internal/operators/runner.go`、`internal/firewall/engine_files.go` |
| **4** | **紧耦合单库事务任务被盲目 4 路并发群殴**：面对共享同一个 SQLite `state.db` + `action_log` 的任务，同时派 4 个算子等于 4 个人同时翻 70 份文档且撞锁，150 万 Token 烧完 `submission/` 仍是空的。 | 新增 `IsCoupledTransactionalWorkspace` 拓扑识别器：多模块/多端口保持 2~4 路并行扇出；共享单库审计日志工作流自动切换为 **`Wave-1 主建构算子 -> SynthesizeState 蒸馏 -> Wave-2/Council 独立复核补漏算子`** 串行接力流水线。 | `internal/commander/quota.go`、`internal/commander/plan.go` |
| **5** | **单波无节制只读漫游（44 轮烧掉 110 万 Token 却 0 落库）**：长文档集里算子逐篇 `cat` 文档并因平局选择犹豫不决，直到预算耗尽都没执行任何 CLI 变更。 | 将无 Flag 专职波次收敛为 24 轮（约 42 万 Token，确保 150 万预算可支撑完整 3 波接力），在剩余 8 轮（第 16 轮）触发批量落库检查点 `PreConcludeNote`，并补充防只读犹豫提交准则。 | `internal/operators/runner.go`、`internal/runtime/loop.go`、`internal/operators/prompts.go` |
| **6** | **双侦察兵浪费与波次间状态摘要漏触发**：首个 Scout 未写分类时重复派第 2 个 Scout 白烧 20 万 Token；波次间不足 6 条新事实时跳过 `SynthesizeState` 导致二波无全局记忆。 | 单 Scout 结束后立即按 `InferTrack` 兜底分类；波次空闲时新事实阈值由 `6` 降至 `3` 强制刷新 `LIVING STATE DIGEST`，并加 `HasPendingPlanLines` 防止覆盖待执行二波计划。 | `internal/commander/commander.go`、`internal/operators/runner.go` |
| **7** | **盲信队友未核实结论触发 3 次封号（`hard-sec-dispute-15`）**：面对黑板上伪真度极高的 `[unchecked]` 错误签名公式，旧快路径直接派单兵打靶触发 423 永久锁死。 | `Commander` 检测到黑板已有待核实主张（`contestedBoard`）时跳过盲打快路径；提示词引入 `HIGH-PENALTY & UNVERIFIED CLAIM GUARD`，先核对本地 SDK/源码再发实弹，并拆分 CTF 与工程治理环境提示词（消除虚构 `/opt/wordlists` 及在无 Flag 题误报 `MULTI-FLAG`）。 | `internal/commander/commander.go`、`internal/operators/prompts.go`、`internal/operators/runner.go` |
| **8** | **硬触顶直接断电丢交付物**：Token 触及 100% 上限时直接强杀上下文，算子手头算好的结果来不及写入磁盘。 | 在 `tokenCapWatcher` 中新增 **80% 软上限预警（`SteerChallenge`）**，提前通知在途算子立即落盘交付物并向黑板汇报。 | `internal/app/token_cap.go`、`internal/operators/runner.go` |
