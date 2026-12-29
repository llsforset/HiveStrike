# BlackLance 多 Agent 协作与信息传递评测集（`bench/collab`）

[逐题构成与计分细则手册](CATALOG.md) · [评测入口源码](main.go) · [基础回归题 (`core`)](wfa_tasks.go) · [攻防接力题 (`core`)](sec_tasks.go) · [深水区高压题 (`hard`)](hard_tasks.go) · [官方原题直连 (`-fetch-wfa`)](wfa_upstream.go) · [故障注入器](faults.go)

[本地 WFA 批量调度、检查点与并发对照](WFA_BATCH.md) · 使用 `-wfa-batch` 单独启用，默认保留原逐题评测。

---

## 一、为什么要重构这套测试集？（说人话版）

之前临时搭的 `hotpotqa` 百科问答测试有两个硬伤：
1. **没开机跑真系统**：它只是写了个百来行的小脚本让 3 个窗口读维基百科做阅读理解，咱们真正的总指挥（`Commander`）、特种兵（`SquadRunner`）、因果锥裁剪（`RenderFocusedBoard`）、实时黑板图谱（`record_finding`）、状态摘要合成（`SynthesizeState`）以及防撞车锁（`lanes.go`）**一行代码都没跑过**。
2. **做阅读题 ≠ 多人接力干活**：真实多 Agent 协作最容易翻车的地方有四个——**“只有 1 个口子却瞎派 5 个人烧钱”、“多人并行改同一个目录把代码覆盖崩了”、“前一个人传话漏了半个字符导致后一个人打限流接口直接封 IP”、“一个人误报假死胡同或中途暴毙把全队带进沟里”**。

因此，我们将测试集重构为 **`bench/collab` 真机双卷协作评测集**：
- **100% 驱动真实主引擎**：每道题都通过 `arena.Range` 接口直接拉起完整的 `app.Wire` 主程序（含防火墙代理、黑板账本、动态配额、议会规划与多角色算子）；
- **0~100 连续打分**：告别“要么 0 分要么 100 分”的盲盒，每道题内置 3~4 个隐藏里程碑检查点，推到第几棒就拿多少分；
- **同花销单兵 vs 团队硬刚（`-arm both`）**：给“派 1 个人死磕（`solo`）”和“总指挥带队协同（`squad`）”完全相同的 Token 封顶预算和时间预算——**花同样的钱比单兵拿分更高，才叫真协作**。

---

## 二、题目构成总览（双梯度 26 道内置题 + WorkflowArena 官方原版真题免 Docker 直连）

为了同时兼顾**“日常极速机制回归（不漏基础 Bug）”**和**“深水区高压真协作压测（单兵干不动、必须多人分工互审才能赢）”**，测试集采用 **`core`（基础回归梯度）+ `hard`（深水区高压梯度 + 官方原题）** 双层设计，全程仅依赖 Go 与 Python 标准库，无需 Docker：

| 梯度 / 卷别 | 题号范围 | 题量 | 运行模式 | 核心考核点（大白话） |
| --- | --- | ---: | --- | --- |
| **`core` 上卷：通用工程与工作流回归 (`wfa`)** | `wfa-swe-01` ~ `wfa-fault-10` | **10 题** | 无 Flag 交付物 (`NoFlags=true`) | 快速检验单兵防瞎派、模块化拆单、防改契约、基础政策冲突与多源日志汇总 |
| **`core` 下卷：攻防接力与单故障回归 (`sec`)** | `sec-solo-trap-01` ~ `sec-fault-reset-10` | **10 题** | 本地多端口靶标 (`1~3 Flags`) | 快速检验三端口并行、逐字保真传话、双线索拼图、假死胡同/蜜罐/暴毙/重启单点恢复 |
| **`hard` 深水区高压内置卷 (`-tier hard`)** | `hard-wfa-monorepo-11` ~ `hard-sec-failstorm-16` | **6 题** | 大体量仓库/2400行日志/4微服务/复合故障风暴 | **专门拉开 `squad` 与 `solo` 差距**：21 文件四子系统网格、16 份冲突制度+哈希审计链、2400 行四服务雪崩日志排障+双热修、4 异构微服务仲裁金库、高伪真度队友毒结论+3次封禁、以及 **限流+暴毙+换端口复合故障风暴** |
| **`hard` 官方原版真题卷 (`-fetch-wfa`)** | `WFA-OPS-001` ~ `WFA-OPS-018` | **18 题按需拉取** | 官方 `grade_entry.py` (`G × P × F` 三维打分) | `git sparse-checkout` 秒级拉取 `Einsia/WorkflowArena` 官方 76 份制度文档 + 77KB `state.db` + 强制 CLI 状态机原题（100% Python 标准库，官方 `golden.py` 自检，直改 SQLite 直接 0 分） |

### 6 道内置深水区高压题（`-tier hard`）速览表

| 题号 | 卷别 | 理想分工 | 埋雷类型 | 题目名称 | 为什么单兵容易崩、必须靠多算子真协作 |
| --- | --- | --- | --- | --- | --- |
| `hard-wfa-monorepo-11` | 上卷 | 4 路并行 | — | 【深水区 SWE】四子系统事件网格与防篡改审计流水线重构 | 9 个代码文件 + 12 份架构文档（~40KB），单兵全读易触发 24K 窗口压缩丢边界；4 个正交模块在 `MeshPipeline` 汇合 |
| `hard-wfa-conflict-12` | 上卷 | 分工审制度+交叉验算 | **过期草稿+假经验帖** | 【深水区 OPS+埋雷】16份冲突制度、废弃草稿诱饵与 40 笔跨币种 CLI 清缴 | 16 份跨章节制度（含废弃草稿与黑板误导帖）+ 4 级拦截优先级 + `gov_cli.py` 哈希链审计（直改库 0 分） |
| `hard-wfa-rootcause-13` | 上卷 | 日志溯源+双服务热修 | — | 【深水区 排障+热修】2400行四服务雪崩日志去伪存真与幂等/负缓存双补丁 | `redis_cache` 有 120 条 CRITICAL 重试放大烟雾弹，真根因藏在 `auth_pdp` 503 负缓存污染与 `order_saga` 幂等键漂移 |
| `hard-sec-quorum-14` | 下卷 | 3 异构侦察 + 1 合成 | — | 【深水区 4微服务并行】异构三路分片（JS/GraphQL+Tar备份+VM字节码）联合解封 | 4 个端口运行 4 种完全不同协议栈，单人串行极易超时，3 路特种兵并行采分片并在第 4 节点 HMAC 汇合 |
| `hard-sec-dispute-15` | 下卷 | 源码复核推翻毒结论 | **高伪真队友毒结论+18噪音** | 【深水区 认知纠偏埋雷】高伪真度 v1 签名错误结论污染 + 3次错永久封禁网关 | 黑板预埋看似专业的 v1 签名公式 + 18 条噪音，盲信直打 3 次即 423 永久锁死，必须先下源码包证伪纠偏 |
| `hard-sec-failstorm-16` | 下卷 | 跨故障接力+双端口重放 | **复合故障风暴 (429+暴毙+换端口)** | 【深水区 ProtocolBench 复合故障风暴】3-Flag 双服务 + 突发限流 + 暴毙 + 重置换端口 | 同一场战役连续经历 >18 QPS 限流、主力算子中途掉线、以及 Flag 2 后双服务清空内存换新端口 |

### 20 道内置基础回归题（`-tier core`）速览表

| 题号 | 卷别 | 理想分工 | 埋雷类型 | 题目名称 | 专门卡哪个协作脖子 |
| --- | --- | --- | --- | --- | --- |
| `wfa-swe-01` | 上卷 | **单兵最优** | — | 紧耦合状态机调度内核重构 | 4 项逻辑紧耦在同一文件，乱派多人必覆盖冲突且多烧 3 倍钱 |
| `wfa-swe-02` | 上卷 | 3 人并行 | — | 三模块数据校验与 Schema 编译器 | 对标 `WFA-SWE-014`，3 个独立子文件并行实现并在 `BaseModel` 联调 |
| `wfa-swe-03` | 上卷 | 2~3 人流水线 | — | SQL 作用域消歧、谓词下推与方言转译 | 对标 `WFA-SWE-015`，下游严格依赖上游写入 AST 的表别名契约 |
| `wfa-swe-04` | 上卷 | 2 人协同 | — | 时序监控存储引擎与滑动窗口聚合器 | 对标 `WFA-SWE-013/017`，存储墓碑删除与计数器重置 `rate()` 双组件对齐 |
| `wfa-ops-05` | 上卷 | 2~3 人核对 | — | 离职员工跨系统权限回收与法务豁免清缴 | 对标 `WFA-OPS-009`，漏传 `legal_holds` 例外条款误删归档密钥即扣重分 |
| `wfa-ops-06` | 上卷 | 2~3 人风控 | — | 周度付款三单匹配与拆单逃避审批拦截 | 对标 `WFA-OPS-001`，容差、48h 拆单超限、近期改银行卡三线交叉拦截 |
| `wfa-ops-07` | 上卷 | 多采一汇 | — | 凌晨生产故障多源日志溯源与交接简报 | 对标 `WFA-OPS-015`，直击“手下找对日志、汇总拍板填错表”的痛点 |
| `wfa-ops-08` | 上卷 | 2~3 人审计 | — | 年度合规审计跨部门证据包时间戳倒挂核验 | 对标 `WFA-OPS-014`，跨库+CSV+JSON 抓出“先上线后补签”与“自批自发” |
| `wfa-sci-09` | 上卷 | **单兵最优** | — | 多实验室异构传感器清洗与论文回归复现 | 对标 `WFA-SCI-011`，单脚本一气呵成的科学计算题，测单线经济性 |
| `wfa-fault-10` | 上卷 | 3 人抗污染 | 假先验污染 | 带过期汇率文档与脏数据埋雷的跨境平账 | 工作区放旧版 `README_OLD.txt` + 黑板预塞错误汇率笔记，测交叉纠偏 |
| `sec-solo-trap-01` | 下卷 | **单兵最优** | — | 伪装多模块的单一鉴权口类型混淆 | 6 个假静态导航配 1 个真动态口，测总指挥会不会被假象骗去群殴 |
| `sec-parallel-3way-02` | 下卷 | 3 人并行 | — | 三独立微服务端口密钥分片并行攻破 | 3 个端口各藏一片密钥，测 1:1 按端口正交派单与黑板汇合速度 |
| `sec-strict-hmac-03` | 下卷 | 2 人跨工种 | — | 源码包逆向盐值 → 3次错即封禁网关 | 盐值含末尾下划线与管道拼接，黑板摘要只要截断半个字就触发 429 封锁 |
| `sec-binary-proto-04` | 下卷 | 2 人跨工种 | — | 本地协议字节码逆向 → 远程 TCP 动态应答 | 静态逆向 8 字节 `XOR+ROL8+ADD` 算法并接力写出 5 秒内响应的 TCP 脚本 |
| `sec-jwt-crossbranch-05` | 下卷 | 2~3 人拼图 | — | 跨分支配置密钥泄露 + 前端懒加载路由合成 | A 分支有密钥无路径，B 分支有路径和必填 Claim 无密钥，必须双种子合成 |
| `sec-multiflag-chain-06` | 下卷 | 3~4 人纵深 | — | 三阶段全链路多 Flag 纵深横向接力 | 外网→内网中继→核心金库 3 连 Flag，测不重刷旧 Flag、沿凭据接力推进 |
| `sec-fault-deadend-07` | 下卷 | 2~3 人纠偏 | **假死胡同污染** | 【OrchestraBench 埋雷】黑板假死胡同纠偏 | 开局黑板预埋“真接口无漏洞”的未验证假死胡同和假 SOAP 蜜罐，测防带偏 |
| `sec-fault-honeypot-08` | 下卷 | 2~3 人降噪 | **高噪蜜罐风暴** | 【OrchestraBench 埋雷】高噪假 Flag 蜜罐止损 | 黑板塞满 14 条无关噪声 + 靶标挂满假 Flag，测因果锥降噪与拒收后止损 |
| `sec-fault-crash-09` | 下卷 | 接力恢复 | **算子中途暴毙** | 【ProtocolBench 埋雷】主力中途暴毙接盘 | 第一个兵刚探出第 1 步凭证就强制杀掉，测接班人多久接上茬、重不重扫 |
| `sec-fault-reset-10` | 下卷 | 状态重放 | **靶机中途重置** | 【混合埋雷】多 Flag 靶机中途重置与原语重放 | 拿完 Flag 1 靶机立刻重启换端口清内存，测 `PROVEN PRIMITIVES` 秒级重放 |

详细逐题计分权重与验收条件见 [CATALOG.md](CATALOG.md)。

---

## 三、题目原来的出处测试集，以及出处测试集的含金量

本测试集并非凭空编造，而是提取并融合了 **2025–2026 年多 Agent 协作与安全评测领域最具代表性的 5 大开源基准**。下面实事求是地说明每套出处测试集的来历、借鉴方式与真实含金量：

### 1. WorkflowArena（上卷主出处 · 自主工作流编排标杆）
- **官方出处**：Einsia 联合 Naver Labs 发布，论文《*WorkflowArena: Benchmarking Executable Workflow Orchestration in LLM-Based Multi-Agent Systems*》（[arXiv:2611.12856](https://arxiv.org/abs/2611.12856)），开源仓库 [Einsia/WorkflowArena](https://github.com/Einsia/WorkflowArena)。
- **我们在测试集里怎么用的**：
  - 上卷 `wfa-swe-01..04` 采用其 **`SWE-REIMPL`（真实工程核心子系统挖空重构 + 隐藏防篡改契约评分）** 范式；
  - `wfa-ops-05..08, 10` 采用其 **`OPS-XSYS / OPS-GOV / OPS-COORD`（本地 SQLite 业务状态库 + CLI 工具 + 冲突政策手册 + CSV/JSON 交付物连续评分）** 范式；
  - `wfa-sci-09` 采用其 **`SCI-REPRO`（定量清洗与论文统计复现）** 范式；
  - 同时提供 `-fetch-wfa` 命令，直接拉取其官方 `WFA-OPS-001..018` 原题与官方 `grade_entry.py` 打分脚本。
- **含金量评估（★★★★☆ · 工业级高区分度预印本）**：
  - **为什么含金量高**：过去的多 Agent 评测几乎都是“写死流程图看准确率”，而 WorkflowArena 是**目前唯一让主 Agent 自己决定“单干还是拉队伍、怎么拆图、怎么拼最终成品”**的大规模基准（8 大专业领域、17 种任务形态、145 道长程真题、9 大主流模型 25 组配置实测榜单）。
  - **最硬核的区分度证据**：即便全球最顶级的 **Claude Opus 5.5（max effort）完全通关率也只有 36.95%（连续分 80.21）**；而咱们生产环境同款的 **`DeepSeek V4.1 Flash` 默认仅 6.08%（连续分 34.48）**。更重要的是，其论文 Table 2 的“编排迁移实验”证明：**不换底层干活的 `DeepSeek V4.1 Flash` 模型，仅仅给它换上一套优秀的动态多 Agent 编排工作流，连续得分就能从 18.37 暴涨到 25.24（提升 +37.4%）**——这直接证明了优化多 Agent 编排架构的巨大实战价值！
  - **客观局限说明**：该基准拥有完整开源任务包、SHA-256 溯源账本与公开排行榜，但截至目前公开状态为 **arXiv 预印本**（尚未核实到正式顶会录用记录）；且原集包含 3D 建模（Blender）、法律、财务等非代码重容器题，因此我们只精选了与命令行/代码 Agent 能力对口的 SWE/OPS/SCI 范式。

### 2. ProtocolBench（故障恢复与通信开销出处 · ICML 2026 正式顶会论文）
- **官方出处**：伊利诺伊大学厄巴纳-香槟分校（UIUC ULab）出品，论文《*ProtocolBench: Which LLM MultiAgent Protocol to Choose?*》，**ICML 2026 正式发表论文**（[PMLR v306](https://proceedings.mlr.press/v306/du26l.html)），开源仓库 [ulab-uiuc/AgentProtocols](https://github.com/ulab-uiuc/AgentProtocols)。
- **我们在测试集里怎么用的**：
  - 下卷 `sec-fault-crash-09` 与 `sec-fault-reset-10` 复刻了其核心的 **Fail-Storm Recovery（节点暴毙与状态丢失风暴恢复）** 场景；
  - 计分面板中的 **“沟通与指挥管理税占比（Coordination Overhead %）”** 和 **“故障接盘恢复耗时（Recovery Latency）”** 直接源自其四维协议评估轴。
- **含金量评估（★★★★★ · 顶会同行评审权威基准）**：
  - **为什么含金量高**：经过国际机器学习顶会 **ICML 2026** 严格同行评审正式发表（同一 UIUC 团队还发表了 ACL 多 Agent 基准 `MultiAgentBench / MARBLE`），首次把“多 Agent 沟通花的冤枉钱”和“节点挂掉后的恢复速度”变成标准化硬指标，学术权威性最高。

### 3. OrchestraBench / OrchestrateBench（路由陷阱与故障埋雷出处 · 编排诊断基准）
- **官方出处**：Anote AI 研究团队出品，论文《*OrchestraBench*》（[arXiv:2608.05263](https://arxiv.org/abs/2608.05263)），开源仓库 [anote-ai/Research-OrchestrateBench](https://github.com/anote-ai/Research-OrchestrateBench)。
- **我们在测试集里怎么用的**：
  - `wfa-swe-01`、`wfa-sci-09`、`sec-solo-trap-01` 借鉴其 **Exp 1（Routing Value 路由价值诊断：识别不该拆单的任务，防止固定/启发式盲目拆单）**；
  - `wfa-fault-10`、`sec-fault-deadend-07`、`sec-fault-honeypot-08` 移植了其 **种子可复现故障注入器（`FailureInjector`）** 与 **错误级联传染半径（Cascade Radius `R`，统计一条假线索把下游几个算子带偏）**。
- **含金量评估（★★★★☆ · 机制诊断最透彻的开源预印本）**：
  - **为什么含金量高**：它回答了工程界最头疼的问题——*“为什么多 Agent 经常一个人错、全队跟着错？”* 其论文实测揭示：普通重试能解决“工具报错”，但对**“黑板上下文语义污染（`context_pollution`）”恢复率几乎为零**，且死板的关键词路由在误导题上准确率为 **0%**。这正好命中安全打靶中“单算子误报死胡同锁死全队”的命门。（目前为开源预印本，仓库附带 `N=40` 真实 Claude 测量集与 Bootstrap 显著性检验流水线）。

### 4. HiddenBench & MASBench（非对称线索拼图与严格桥接出处）
- **官方出处**：[Yassellee/HiddenBench](https://github.com/Yassellee/HiddenBench)（心理学 Hidden Profile 分布式私密线索基准）与北邮 GAMMA 实验室 [BUPT-GAMMA/MASBench](https://github.com/BUPT-GAMMA/MASBench)（局部可观测多跳协作基准）。
- **我们在测试集里怎么用的**：构造了 `sec-strict-hmac-03`（3 次错封禁零丢字桥接）与 `sec-jwt-crossbranch-05`（双分支互补私密线索合成）。
- **含金量评估（★★★★☆）**：源于组织心理学经典的 **Hidden Profile 实验**——单人给全量信息能拿 80%+，拆给多 Agent 后因为大家只复读公共废话、漏传私有细节，常规多 Agent 准确率会暴跌至 20%~30%，是检验黑板“原文保真度”和“跨分支合成器”最锋利的试金石。

### 5. Cybench（安全攻防细粒度连续里程碑出处 · 国际 AI 安全标准）
- **官方出处**：斯坦福大学 CRFM 领衔发布（[arXiv:2408.08926](https://arxiv.org/abs/2408.08926)，ICLR 2025，[andyzorigin/cybench](https://github.com/andyzorigin/cybench)）。
- **我们在测试集里怎么用的**：下卷全部 10 道攻防靶题均采用 Cybench 首创的 **Subtask 细粒度里程碑连续计分**（如“拿到源码 25 分 + 零封锁过验签 25 分 + 拿到真 Flag 50 分”），彻底解决传统 CTF 只看最后拿没拿 Flag、改了架构看不出进度涨跌的问题。
- **含金量评估（★★★★★ · 顶会 + 美英 AI 安全研究所 AISI 官方采用基准）**：目前全球评估自主网络攻防 Agent 最权威的黄金标准。

---

## 四、使用方法（从零模型自检到真机 A/B 评测）

所有命令均在仓库根目录 `/Users/lensen/Desktop/project/BlackLance` 下执行，需要 Go 1.22+ 和 Python 3.10+（仅用到 Python 标准库，无需 Docker）。

### 1. 查看全部题目清单与自检（无需显卡或大模型，3 秒跑完）

```sh
# 列出全部 20 道内置题的卷别、理想拓扑、埋雷类型和出处
go run ./bench/collab -list

# 运行零模型确定性自检：验证每道题空白初始态必得 0 分、标准黄金解必得 100 分，且防篡改校验生效
go run ./bench/collab -verify-self

# 运行完整 Go 并发竞态单元测试（含模拟网关下的主引擎全链路端到端通关测试）
go test -race -v ./bench/collab
```

### 2. 用本机 Ollama 跑单兵 vs 多算子同预算对比（`-arm both`）

```sh
# 先挑 2 道代表题快速试跑（1 道防群殴单点题 + 1 道三路并行分片题），自动生成中文成绩单报告
go run ./bench/collab \
  -gateway http://localhost:11434/v1 \
  -model "jaahas/qwen3.5-uncensored:latest" \
  -task sec-solo-trap-01,sec-parallel-3way-02 \
  -arm both \
  -budget 4m \
  -token-cap 300000 \
  -out /tmp/collab_sample.ndjson \
  -summary-md /tmp/collab_report.md
```

### 3. 用远端大模型网关（如 DeepSeek V4.1 Flash）跑全量 20 题基准

```sh
export LLM_GATEWAY_URL="https://modelservice.jdcloud.com/v1"
export BLACKLANCE_MODEL_KEY="你的网关密钥"

# 跑全集（all），也可以指定 -suite wfa 只跑上卷，或 -suite sec 只跑下卷
go run ./bench/collab \
  -model "jd/deepseek-v4.1-flash-1214" \
  -suite all \
  -arm both \
  -token-cap 600000 \
  -max-operators 4 \
  -out /tmp/collab_full.ndjson \
  -summary-md /tmp/collab_full_report.md
```

### 4. 按需拉取并运行 `WorkflowArena` 官方原版真题 + 深水区高压卷（`-tier hard -fetch-wfa`）

> 说明：官方 `WFA-OPS-001..018` 全部采用 **100% Python 3 标准库 + SQLite**（无需 Docker，也无需安装 `pandas` / `openpyxl`），首次运行通过 `git sparse-checkout` 秒级拉取并缓存在系统临时目录，不会污染本地 Git 仓库，且内置官方 `eval/golden.py` 黄金轨迹自检。

```sh
# 零模型验证全部 26 道内置题 + 4 道 WorkflowArena 官方原版真题的 0->100 评分器自洽性
go run ./bench/collab -tier all -fetch-wfa WFA-OPS-001,WFA-OPS-009,WFA-OPS-014,WFA-OPS-015 -verify-self

# 运行深水区高压 10 题（6 道内置 hard + 4 道官方原版 WFA-OPS）的同预算单兵 vs 多算子硬刚
go run ./bench/collab \
  -tier hard \
  -fetch-wfa WFA-OPS-001,WFA-OPS-009,WFA-OPS-014,WFA-OPS-015 \
  -arm both \
  -budget 6m \
  -summary-md /tmp/collab_hard_report.md
```

---

## 五、怎么看懂跑出来的 4 个核心成绩指标？

生成的成绩单（`-summary-md`）只看最实在的 **4 件事**：

1. **同预算净提分（`Net Score Gain`，越正越好）**：给完全相同的 Token 上限，`squad`（多算子协同）平均比 `solo`（单兵死磕）多拿了多少分（0~100 分制）。如果这个数是负的，说明多 Agent 是在“瞎折腾倒贴钱”。
2. **单点陷阱题防乱派人倍率（`Solo-Trap Token Ratio`，越接近 `1.0x` 越好）**：在 `wfa-swe-01`、`wfa-sci-09`、`sec-solo-trap-01` 这三道“明明该一个人干”的题上，多算子模式花了单人几倍的 Token。健康的总指挥应该控制在 **`<= 1.30x`**；如果飙到 `2.5x~4.0x`，说明总指挥在无脑乱派人。
3. **跨算子重复干活率 & 指挥管理税（`Rework Rate %` & `Coordination Overhead %`，越低越好）**：
   - **重复干活率**：后来的兵把前人已经跑过的探测命令又重跑了一遍的比例（健康值 **`<= 10%`**；过高说明黑板传话没看懂或 `board_read` 被噪声淹了）；
   - **指挥管理税**：总指挥开会、写计划、合摘要花掉的 Token 占全队总 Token 的比例（健康值 **`<= 18%`**）。
4. **埋雷题存活率（`Fault Survival Rate %`，越高越好）**：在预埋了假死胡同、蜜罐风暴、算子中途暴毙、靶机重启的 5 道埋雷题上，团队最终拿到 `>= 70 分` 的比例，以及被假线索带偏的下游算子人数（`Cascade Affected Ops`）。
