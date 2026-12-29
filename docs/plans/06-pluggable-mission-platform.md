# BlackLance 通用多 Agent 底座与可插拔场景平台改造方案（v2.0）

- **文档版本**：v2.1（已吸收外部架构评审意见、用户产品定位修订及最新基线 `175130d` 适配）
- **适用仓库**：`HiveStrike` (`github.com/llsforset/blacklance`)
- **编写日期**：2026-12-29
- **产品定位**：
  - **底层是“日常办公与通用任务可信多 Agent 底座”**（文档/表格/分析/协作、强工作空间隔离、交付物版本管理、单一权威验收口径、可验证暂停恢复、默认不覆写原件）。
  - **上层是“可插拔的场景能力包（Mission Pack）”**：内置日常办公工作台（`workbench` / `workflow`）以及安全专项包（`ctf`、`pentest`、`audit`），未来新场景按接口注册即用。
  - **各场景并发口径独立且支持前端热配置**：不同场景（如办公 1 主写 + 7 只读、渗透按攻击面并行、CTF 多题动态池）自带默认并发策略，同时均可在控制台前端按场景与单任务粒度调整，并与全局 API 并发/Token 护栏清晰分列展示。
  - **铁律**：`-mode ctf` 竞赛链路 100% 零回归。

---

## 1. 变更摘要（v1.0 → v2.0 吸收的评审意见）

针对 v1.0 方案及当前工作树复现的架构评审，本版作出以下关键调整：

1. **调整重心与落地顺序（先修地基 P0，再铺插件化）**：
   - 优先修复评审已复现的 **4 个 P0 缺陷**：多头完成口径、多任务规则串味、停止/重启/恢复状态分裂、单写者保护依赖关键词猜测。
   - 先用真实办公任务（月报汇总 + 会议纪要）端到端验证底座交付可信度与多工作空间隔离，再接入渗透/审计专项插件。
2. **确立“单一权威验收口径”**：
   - 明确区分「运行进度（阶段 + 轮次 + 清单）」与「最终可交付/已验收（版本化的 `AcceptanceVerdict`）」，彻底消除 `manual.Range.Completed` / 黑板 `goal_met` / 清单 / WFA 评分器打架的问题。
3. **正交拆分「阶段（Phase）」与「轮次（Round）」并承接 WFA 成果**：
   - 界面与状态模型同时表达“第几轮尝试（Round）”与“当前正在做什么（Phase）”，例如 `第 2 轮 · 正在独立复核`，完整保留 `bench/collab/` 已验证的 WFA 4 轮时间安排与重启复评语义。
4. **按场景可配置的并发口径（支持前端热改）**：
   - 显式拆出「单任务/单空间并发模型（如 1 写 + 7 读 / 正交并行）」与「全局 API 护栏（`0` 表示不设额外总人数硬帽，仅受模型网关 `max_concurrency` 与 Token 上限约束）」，均支持通过前端控制台配置并持久化。
5. **收紧可插拔与安全承诺**：
   - 全面清理 4 处写死的 `pentest|audit|workflow` 固定枚举；合并重复冲突的配置开关并引入启动期 `ValidateRegistry()` 自检；将 v1.0 的 `AllowAllGate` 改为 **Safe-by-Default（保留原件、仅写版本副本、默认关闭覆写与对外发布）**。
6. **同步最新基线 `175130d` 变动适配（v2.1 新增）**：
   - **已移除 `internal/firewall`**：不再依赖内置命令/Scope 拦截围栏（HTTP/SOCKS 已换为透传中继 `egress.HTTPRelay` / `egress.SOCKSRelay`）；办公工作台的「单写者互斥 + 不覆写原件 + 版本副本」改为**只读工具/目录隔离 + 受控交付提交工具（`deliverable_commit`）**保障；
   - **异步非阻塞规划（`async_plan.go`）竞态防护**：`Stop / Resume / Delete / 退回修订 / 确认交付` 必须联动 `commander.CancelPlan(taskID)`，防止在途异步计划复活已停任务或覆盖新版本；
   - **安全战术卡隔离（`playbooks.go`）**：`BuildDynamicTacticalCards` 仅对 `ctf / pentest / audit` 安全类场景启用，日常办公/文档任务跳过，杜绝 `sql/login` 等普通词汇误注入 SQLi/PHP-FPM/flag 提示词；
   - **黑板缓存一致性**：新增的 `task_checklists` / `task_deliverables` / `task_acceptance_checks` 写入必须联动递增 `challenges.board_version`，与 `FocusedBoard` / `WideBoardTopology` 版本缓存保持一致；
   - **配置分文件解耦**：日常工作台使用独立 `config.workbench.yaml`，与比赛用 `config.tsecbench.yaml` 物理分离。

---

## 2. 当前底座必须优先解决的 4 个 P0 缺陷（已复现）

在展开大规模插件重构之前，以下 4 个当前工作树中已定位的 P0 问题作为 **Phase 0** 优先修复并补齐自动化回归测试：

### P0-1 · 完成判定多头打架，交付文件缺失仍可返回完成
- **现状源码**：[range.go:L219-L241](../../internal/manual/range.go#L219-L241)、[chat_tasks.go:L227](../../internal/app/chat_tasks.go#L227)。`manual.Range.List` 仅按 `r.goalReached(t.ID, g.ID)` 计算 `Completed: true`，完全不检查 `t.Deliverables` 要求的文件是否存在、非空或通过校验。
- **修复设计**：
  - 引入单一权威验收模型 `DeliverableVerdict`（持久化在 `task_deliverables` 与 `task_verifications` 表）：
    - 要求产出文件的任务，必须由 `CompletionEvaluator` 核验：(1) 目标交付文件真实存在且非空并记录 `sha256` + 版本号 `vN`；(2) 所有必需自动检查项通过（如表头/行数/唯一键/金额勾稽/章节完整）；(3) 若任务配置了人工确认项，必须收到针对**当前文件 `sha256`** 的人工确认。
    - 任一条件不满足时，状态最多停留在 `awaiting_review`（等待验收）或 `needs_revision`（待修订），`Range.List` 绝不返回 `Completed: true`。
    - 当交付文件被替换、源输入文件变更或必需规则变更时，旧版本验收结论仅留存于历史，当前版本自动标记为 `stale（需重新核验）` 并展示原因。

### P0-2 · 多工作空间任务规则互相污染（串味）
- **现状源码**：[range.go:L178-L204](../../internal/manual/range.go#L178-L204)、[chat_tasks.go:L44-L59](../../internal/app/chat_tasks.go#L44-L59)、[chat_tasks.go:L560-L562](../../internal/app/chat_tasks.go#L560-L562)。`LaunchTask` 与 `restorePersistedTasks` 均调用 `mr.AddRules(...)` 把单任务规则追加进全局共享的 `Scope.Rules`，导致任务 A（“保留两位小数”）与任务 B（“取整数”）互串规则。
- **修复设计**：
  - `manual.Target` 新增任务级字段：`Rules []string`、`Forbidden []string`、`WritePolicy string`、`AcceptanceMode string`。
  - `Scope.Rules` / `Scope.Forbidden` 仅存放明确声明的**工作台全局公共规则**；`descriptionFor(sc, t, ...)` 分别清晰输出 `Workspace global rules`（若有）与 `Task-specific rules`（仅来自 `t.Rules`），`LaunchTask` / `restorePersistedTasks` 严禁把单任务规则写入 `sc.Rules`。
  - 说明：因 `175130d` 已移除 `internal/firewall`，任务级 `Rules/Forbidden` 严格作为下发给对应任务干员与规划器的任务契约隔离，不再混入全局共享范围。

### P0-3 · 暂停、重启、恢复状态分裂与任务丢失
- **现状源码**：[chat_tasks.go:L34-L59](../../internal/app/chat_tasks.go#L34-L59)、[L105-L113](../../internal/app/chat_tasks.go#L105-L113)、[L168-L175](../../internal/app/chat_tasks.go#L168-L175)、[L617-L658](../../internal/app/chat_tasks.go#L617-L658)、[chat.js:L375](../../internal/console/web/chat.js#L375)。
  - **缺陷 A**：`ListSessions` 将 `ch.Status == StatusParked` 映射为 `stopped`，但 `GetSession` 遗漏同步逻辑，造成列表显示 `stopped`、详情显示 `running`、进度卡片显示 `parked`。
  - **缺陷 B**：`restorePersistedTasks` 仅重载 `status == "active"` 的任务；用户对重启前已停止的任务点「恢复执行」时，`ResumeTask` 仅改 DB 状态，未将该任务重新 `UpsertTarget` 进 `manual.Range`、未重新放行 `Scope`、未 `SyncChallenges`，导致 UI 显示运行中但底层任务列表根本不存在它。
- **修复设计**：
  - 抽出单一状态派生函数 `deriveSessionStatus(sess, ch, activeInRange)`，被 `ListSessions`、`GetSession`、按钮展示共同调用，确保列表、详情、底层状态 100% 一致；若任务未在 `manual.Range` 中活跃，绝不渲染为 `running`。
  - `ResumeTask` 必须幂等执行完整恢复链路：查 `manual_tasks` → 若已 `running` 且已在 `manual.Range` 中直接返回当前状态（防连续两次点击重复派生）→ 校验 `WorkspaceDir` 仍可访问（失败则明确返回错误，不伪造 `running`）→ 调用 `commander.CancelPlan(taskID)` 清理残留异步规划 → `mr.UpsertTarget(target)` → `SyncChallenges` → `SetStatus(StatusSquad)` → 更新 `manual_tasks` 与 `user_chat_sessions`。
  - `StopTask` / `DeleteSession` / 人工退回修订同样必须调用 `commander.CancelPlan(taskID)`，避免后台异步规划完成后通过 `PlanReady()` 复活已停任务。

### P0-4 · 共享文件单写者保护依赖关键词猜测，普通办公文件无保护
- **现状源码**：[quota.go:L606-L632](../../internal/commander/quota.go#L606-L632)。当前 `IsCoupledTransactionalWorkspace` 通过匹配描述里的 `.db / sqlite / action_log / submission/` 决定是否串行写者，普通中文描述“把两份 CSV 汇总为 `monthly.xlsx`”无法命中。
- **修复设计**：
  - 废弃对本地文件写互斥的纯关键词猜测（仅作为旧 benchmark 兼容兜底），改为**显式写入模型 `WritePolicy`**：
    - `single_writer_readonly_peers`（**日常办公/文档工作台默认**）：同一工作空间同一时刻严格最多 **1 名主写者（Writer）**，其余干员为**只读协作者（Read-Only Analysts/Reviewers）**，只读工具/目录隔离，不得直接写入正式交付文件。
    - `parallel_orthogonal`（渗透/纯读源码审计默认）：无共享写文件竞争，按正交泳道并行。
  - **物理隔离 + 版本化副本与乐观锁保护（适配无内置命令围栏架构）**：
    - 只读协作者在工具层不挂载破坏性写工具，仅操作独立只读/临时视角；
    - 所有办公交付文件默认输出到受控交付目录（如 `deliverables/v1/monthly.xlsx`、`v2/monthly.xlsx`），通过引擎侧受控提交工具落盘并计算 `sha256`，**绝不直接覆写用户原始输入文件**；
    - 前端/接口保存人工修订或元数据时携带 `expected_version`（乐观锁）；两个窗口基于同一旧版本保存时，后者返回 `409 Conflict` 并保留双方草稿，绝不静默覆盖。

---

## 3. 目标分层架构与无环包依赖

### 3.1 分层总览

```text
┌────────────────────────────────────────────────────────────────────────────┐
│                     可插拔场景包（Mission Packs）                            │
│  ┌──────────────────────┐  ┌──────────────┐  ┌─────────────┐  ┌─────────┐  │
│  │ workbench (默认办公)  │  │ ctf (竞赛)   │  │ pentest     │  │ audit   │  │
│  │ 1写+N读 · 版本交付    │  │ CTFPolicy    │  │ Engagement  │  │ 白盒审计 │  │
│  │ 自动校验+人工确认     │  │ ROI时间阶梯  │  │ 覆盖率+核验  │  │ 模块污点 │  │
│  └──────────┬───────────┘  └──────┬───────┘  └──────┬──────┘  └────┬────┘  │
│             └─────────────────────┴─────────────────┴──────────────┘       │
│                    ▲ 统一窄接口（Pack 声明 + Policy 调度 + 验收器）          │
└────────────────────┼───────────────────────────────────────────────────────┘
                     │
┌────────────────────┴───────────────────────────────────────────────────────┐
│               通用多 Agent 底座（日常办公开箱即用 · 100% 复用）               │
│  · internal/mission    场景包定义 / 并发默认值 / 校验器 / 全局注册表          │
│  · internal/commander  通用 Tick 主循环 / 按场景并发池 / 双维度(阶段×轮次)    │
│  · internal/board      黑板DAG / 证据原件 / 覆盖清单 / 交付版本与验收表       │
│  · internal/operators  主写+只读角色隔离 / 1M动态上下文 / 工具与安全策略门禁  │
│  · internal/runtime    工具循环 / fitMaxTokens / 资源限制 / 进程回收          │
│  · internal/masking + egress             敏感词脱敏 / 透传跳板代理与命令转发 │
│  · internal/console    工作台首页 / 交付物版本与验收 / 按场景并发热配置       │
└────────────────────────────────────────────────────────────────────────────┘
```

### 3.2 严格单向 Go 包依赖（防循环依赖）

```text
internal/board       (零项目内业务依赖：黑板 + task_checklists + task_deliverables + app_settings)
   ▲
   ├── internal/mission    (仅依赖 board 与标准库：Pack / ConcurrencyDefaults / Registry / Validate)
   │      ▲
   ├── internal/commander  (依赖 board, arena, llm, mission：SchedulePolicy 及各内置策略)
   │      ▲
   ├── internal/operators  (依赖 board, commander, mission, runtime, llm, mcp, rtk, arsenal)
   │      ▲
   ├── internal/console    (依赖 board, egress, masking, mission 的公开只读/配置 DTO)
   │      ▲
   └── internal/app        (总装层：注册内置 Pack & Policy、ValidateRegistry、装配与报告渲染)
```

---

## 4. 核心机制设计

### 4.1 场景包声明与单一非冲突配置（`internal/mission`）

为彻底消除 v1.0 中重复开关（如 `UsesChecklist` 与 `Tools.AllowChecklist` 并存）和 4 处硬编码 3 枚举的问题：

```go
package mission

import "github.com/llsforset/blacklance/internal/board"

type TargetInputMode string

const (
	InputPlatform  TargetInputMode = "platform"  // 比赛平台靶场（CTF）
	InputWorkspace TargetInputMode = "workspace" // 本地文档/代码工作目录
	InputNetwork   TargetInputMode = "network"   // 授权网络目标（URL/IP）
	InputHybrid    TargetInputMode = "hybrid"    // 网络目标 + 可选本地目录
)

type WritePolicy string

const (
	WriteSingleWriterCopyOnWrite WritePolicy = "single_writer_copy_on_write" // 1 主写者 + N 只读协作者，仅写新版本副本
	WriteParallelOrthogonal      WritePolicy = "parallel_orthogonal"         // 正交泳道并行（无共享写文件冲突）
)

type SliceMode string

const (
	SliceEscalatingRounds SliceMode = "escalating_rounds" // 4 轮时间切片（WFA/CTF：15m→30m→60m→复看）
	SliceLongSession      SliceMode = "long_session"      // 连续长会话（不 15m 强杀后台进程/隧道，受总时长上限约束）
)

type AcceptanceMode string

const (
	AcceptPlatformFlag       AcceptanceMode = "platform_flag"       // 平台 Flag 计分（CTF）
	AcceptDeliverableReview  AcceptanceMode = "deliverable_review"  // 交付物文件校验 + 人工确认（办公/文档）
	AcceptCoverageVerified   AcceptanceMode = "coverage_verified"   // 攻击面/模块覆盖收敛 + 独立 Verifier 复现（渗透/审计）
)

type ConcurrencyPolicy struct {
	MaxOperatorsPerTask int         `json:"max_operators_per_task"` // 单任务/单空间最高干员数（办公默认 8=1写+7读）
	MaxWritersPerTask   int         `json:"max_writers_per_task"`   // 单任务同时可写干员数（办公强制=1）
	MaxConcurrentTasks  int         `json:"max_concurrent_tasks"`   // 该场景默认同时运行的任务数
	GlobalOperatorCap   int         `json:"global_operator_cap"`    // 全局总人数软上限（0=不设额外人数硬帽，由模型网关并发与Token上限兜底）
	WritePolicy         WritePolicy `json:"write_policy"`
	SliceMode           SliceMode   `json:"slice_mode"`
	MaxTaskDurationMin  int         `json:"max_task_duration_min"`  // 单任务绝对时长保险丝（如 240 分钟）
}

type Pack struct {
	Kind           board.TaskKind    `json:"kind"`            // 任意合法 slug，不再限制 3 枚举！
	Name           string            `json:"name"`            // 中文名，如 "日常办公与文档处理"
	Summary        string            `json:"summary"`
	PolicyName     string            `json:"policy_name"`     // "workbench" | "ctf" | "engagement"
	InputMode      TargetInputMode   `json:"input_mode"`
	AcceptanceMode AcceptanceMode    `json:"acceptance_mode"`
	LauncherHidden bool              `json:"launcher_hidden"` // ctf 为 true，不出现在日常对话启动器

	// 单一权威开关（彻底消除重复字段）
	EnableChecklist     bool `json:"enable_checklist"`      // 控制黑板账本 + 自动暴露 checklist_update 工具
	RequireVerification bool `json:"require_verification"`  // 是否要求独立 Verifier 复核
	AllowSubmitFlag     bool `json:"allow_submit_flag"`     // 仅 ctf 为 true
	SkipBlitz           bool `json:"skip_blitz"`
	RoleBasedTier       bool `json:"role_based_tier"`       // true=按角色选模型档位，false=按时间阶梯

	// 安全默认策略（Safe by Default）
	PreserveOriginals bool `json:"preserve_originals"`      // 办公默认 true：只写版本副本，禁止覆盖原件
	AllowPublish      bool `json:"allow_publish"`           // 审批机制完备前默认 false：禁止对外发布

	DefaultConcurrency ConcurrencyPolicy `json:"default_concurrency"`
	Phases             []PhaseSpec       `json:"phases"`
	ChatPresets        []ChatPreset      `json:"chat_presets,omitempty"`
	EnvToolsRule       string            `json:"-"`
	PlannerMatrixHint  string            `json:"-"`
}
```

#### 启动期自检 `ValidateRegistry(missions, policies)`（在 `app.Wire` 强校验）
启动前检查以下冲突，有错立即拒绝启动并给出精确原因（不拖到运行时爆雷）：
1. 每个注册的 `Pack.PolicyName` 必须在 `commander.PolicyRegistry` 中存在对应实现；
2. `AcceptDeliverableReview` 模式必须设置 `PreserveOriginals == true` 且 `WritePolicy == WriteSingleWriterCopyOnWrite` 且 `MaxWritersPerTask == 1`；
3. `AllowSubmitFlag == true` 仅允许配合 `AcceptPlatformFlag`；
4. `MaxOperatorsPerTask >= 1`，`MaxWritersPerTask <= MaxOperatorsPerTask`；
5. 清理 `board/types.go`、`manual/range.go`、`app/chat_tasks.go`（`normalizeDraft`）、`console/web/chat.js` 中的固定 3 枚举，统一改为向 `mission.Registry` 校验与保留原 `Kind`；若历史任务关联的 `Kind` 已被卸载/禁用，界面明确提示“该模板不可用”而非静默改写。

---

### 4.2 按场景前端可配置并发口径（Per-Pack Concurrency & Guardrails）

为了满足“日常办公、渗透、CTF 并发口径各不相同，且均可由前端配置”的要求，同时避免误导用户（不把模拟上限当成实时满载承诺）：

#### 默认场景并发矩阵

| 场景包（`Kind`） | 默认单任务并发 | 写者模型 | 默认切片/轮次模式 | 全局人数上限默认 | 适用特点 |
|---|---|---|---|---|---|
| **`workbench`（日常办公/文档，默认）** | 8（**1 主写 + 最多 7 只读**） | 严格单写者 + 版本副本 | WFA 4 轮（15m → 30m → 60m → 10m/20m 复看） | `0`（不设额外总人数硬帽，受模型 `max_concurrency` 保护） | 完整继承 `bench/collab/` 已验证的每工作空间 1+7 并发与重启复评 |
| **`pentest`（授权渗透/挖洞）** | 6（按测绘攻击面弹性 2～6） | 正交泳道并行 | 长会话不断线（默认总时长 4h，不 15m 杀隧道） | 可配（默认 12） | 避免单 URL 锁死 2 人、避免中途杀代理隧道 |
| **`audit`（白盒源码审计）** | 6（按源码模块/Sink 弹性 2～6） | 正交只读审计 | 长会话不断线（默认总时长 4h） | 可配（默认 12） | 大仓库多模块并行 + `reason` 档深审 |
| **`ctf`（竞赛模式）** | 1～8（按多 Flag/拓扑动态分配） | CTF 原始配额算法 | 4 轮阶梯切片（15m → 30m → 60m → 20m） | 12～15（按 YAML `max_total_operators`） | `-mode ctf` 100% 沿用现有比赛逻辑 |

#### 前端热配置与展示规范
- **后端持久化与 API**：
  - 存入 SQLite `app_settings`（key: `mission_concurrency_overrides`），支持重启保留；
  - `GET /api/missions` 返回每个场景包的 `default_concurrency`、`effective_concurrency`（覆盖生效值）与当前全局 API 护栏；
  - `PUT /api/missions/{kind}/concurrency` 支持前端实时修改并热更新到 `Commander`（带口令门禁 + CSRF 校验 + 合法性校验，如办公类禁止将 `max_writers_per_task` 设为 `>1`）。
  - 创建单任务时，任务草案卡片也允许展开「高级并发设置」做单任务临时覆盖（例如“这份大月报只给 4 个协作者、最多跑 60 分钟”）。
- **前端展示透明化**（`#settings` 场景并发配置区 + 任务详情页）：
  - 始终分开展示三组真实数字：**当前实际在途（如 `1 写者 + 3 只读`）**、**本任务配置上限（如 `上限 8`）**、**模型网关并发与当前 Token/费用消耗**；明确标注上限为弹性天花板而非强制满载。

---

### 4.3 正交双维度进度：`Phase（阶段） × Round（轮次）`

清晰区分“**当前正在做什么（Phase）**”和“**正在跑第几轮尝试（Round）**”：
- **轮次维度（Round）**：沿用并统一 WFA 与 CTF 的多轮机制（`Round 1: 15m` → `Round 2: 30m` → `Round 3: 60m` → `Round 4+: 持续复看`；重启后自动复评当前版本交付物，若校验退化自动重入修订）。长会话策略（`SliceLongSession`）下 `Round` 记为 `1`（或用户每次点「退回修订」递增为 `Round 2 / v2`、`Round 3 / v3`）。
- **阶段维度（Phase）**：
  - 办公工作台（`workbench`）：`拆解与核对输入 (explore)` → `生成交付物 (execute)` → `独立复核 (verify)` → `等待人工验收 (awaiting_review)` → `已验收交付 (accepted)`。
  - 渗透/审计（`pentest` / `audit`）：`测绘建图 (mapping)` → `广度并行挖洞 (wide_hunt)` → `核验与串联 (verify_chain)` → `覆盖收敛 (closure)`。
  - CTF（`ctf`）：保持原 `Scout / Blitz / Squad / DualHetero / Park` 不变。
- 界面统一可读表达为：**`第 2 轮 · 正在独立复核 · 交付版本 v3`**。

---

### 4.4 交付物版本、单一验收账本与人工退回修订（办公底座核心）

新增两张轻量扩展表（挂在 [masking_store.go](../../internal/board/masking_store.go) `migrateExtensionTables`，CTF 零访问；所有写入均同步递增对应任务的 `board_version` 以保持 `FocusedBoard` / `WideBoardTopology` 缓存一致）：

1. **`task_deliverables`（交付物版本表）**：
   - 字段：`id`、`challenge_id`、`version`（自增 `1, 2, 3...`）、`rel_path`（如 `deliverables/v3/monthly.xlsx`）、`logical_name`（如 `monthly.xlsx`）、`sha256`、`size_bytes`、`change_summary`、`created_by_operator`、`status`（`draft | checking | needs_revision | awaiting_review | accepted | superseded`）、`created_at`。
   - 保证每次主写者产出或修订都生成新版本，历史版本完整可回溯、可比对差异。
2. **`task_acceptance_checks`（针对特定版本 `deliverable_version` 的验收项表）**：
   - 字段：`id`、`challenge_id`、`deliverable_version`、`deliverable_sha256`、`check_key`、`label`、`kind`（`auto | human`）、`required`（`0/1`）、`status`（`pass | fail | pending_human | stale`）、`detail`（如“汇总金额与源表相差 120 元”）、`checker`（校验脚本 / `verifier` / `human`）、`checked_at`。
   - **单一权威判定逻辑**：
     - 任一 `required=1` 的项为 `fail` 或 `stale` → 任务状态为 `needs_revision`（或重新派发修订）；
     - 所有 `required=1` 的 `auto` 项为 `pass`，但存在 `pending_human` → 状态为 `awaiting_review`（等待人工确认）；
     - 所有 `required=1` 的 `auto` 与 `human` 项均绑定最新 `deliverable_sha256` 且为 `pass` → 唯一合法地标记为 `accepted / completed`。
     - 对没有隐藏标准答案的真实任务（如月报、会议纪要）：自动检查表头、行数、唯一键、金额勾稽或章节完整性；业务口径/决议内容/责任人明确标为 `○ 等待人工确认`，**绝不生成虚假精确分数**。
3. **`task_checklists`（进度清单表，仅表达“干到哪了”，不越权代替验收）**：
   - 用于渗透攻击面覆盖与长流程步骤拆分；界面与状态分开展示 `已处理 / 已跳过 / 发现问题 / 待核验`；跳过必需项不计为通过；大表格逐行错误以“摘要 + 错误行明细文件链接”呈现，避免撑爆清单表。
4. **人工闭环操作 API（办公工作台必须）**：
   - `GET /api/tasks/{id}/deliverables`：列出全部交付版本、校验结果、差异摘要与成本用量；
   - `GET /api/tasks/{id}/deliverables/{ver}/file?name=...`：安全预览/下载指定版本交付文件（受路径穿越防护 + 口令门禁 + 不泄露隐藏答案/内部路径）；
   - `POST /api/tasks/{id}/deliverables/{ver}/review`：
     - `action: "accept"`（带 `expected_version` 与 `expected_sha256`）：人工确认当前版本，通过后任务进入 `accepted`；
     - `action: "reject"`（带 `feedback` 修订意见）：将修订指令写入任务黑板与讨论室，递增轮次/版本，自动唤醒小队产出 `v(N+1)`；
   - **安全默认（Safe by Default）**：办公任务默认只允许在受控交付目录生成新版本副本（`deliverables/vN/`），保留原始输入文件不被覆写（暂不引入复杂审批弹窗）。

---

### 4.5 调度策略接口与三类内置策略（`internal/commander/policy.go`）

`Commander` 主循环复用一套并发池、讨论室主持、黑板读写与干员派发机制，通过 `SchedulePolicy` 接口按单个任务的 `Pack.PolicyName` 路由：

- **`CTFPolicy`（`policy_ctf.go`）**：
  - 原样封装现有 `DecideStageOn`、`ComputeQuotasWithTopology`、`RoundVisitBudget`、智能提示门禁、多 Flag 计分与容器重置；`-mode ctf` 路径零变更。
- **`WorkbenchPolicy`（`policy_workbench.go`，服务 `workbench` / `workflow` 日常办公底座）**：
  - 严格执行单写者 + 只读协作者（默认 1 写 + 7 读，支持前端按场景/任务调整）；
  - 保留 WFA 4 轮时间与重启复评机制，产出新版本后自动拉起独立校验器验证交付文件并写入 `task_acceptance_checks`；
  - 若所有自动检查通过且存在人工确认项，优雅暂停等待用户在工作台点击「确认交付」或「退回修订」，绝不空转烧 Token；
  - 模型分档按角色分配：文件扫描/格式化走 `fast`，脚本与汇总生成走 `code`，复杂口径核对与独立复核直接允许 `reason`。
- **`EngagementPolicy`（`policy_engagement.go`，服务 `pentest` / `audit` 安全专项包）**：
  - 按覆盖率推进 `mapping → wide_hunt → verify_chain → closure`，跳过无计划 `Blitz` 单兵盲冲；
  - 并发按测绘出的正交攻击面/源码模块数弹性展开（受前端该场景并发配置与全局护栏约束）；
  - 默认 `SliceLongSession`（不 15m 强杀隧道与长扫描进程），默认强制开启独立 `Verifier`（`HOLDS:`/`REFUTED:`）过滤误报；
  - 模型按角色分配（规划/深审/核验随时直上 `reason`），不受 CTF 的 `easyQueueEmpty` 和 60% 时间门控限制。

---

### 4.6 控制台工作台体验升级（前端零构建 · 严格 `textContent`）

1. **首页/任务列表（`#chat` / `#overview`）**：
   - 直接突出显示：任务名称、场景标签、**运行状态**、**当前轮次 × 阶段**、**最新交付版本（如 `v3`）**、**待你处理事项（如“等待人工确认”）**、最后保存时间与成本/Token 用量；聊天记录与干员协作明细放在详情页展开。
2. **办公类任务详情卡片**（对齐真实办公交付体验）：
   - 展示：运行状态 / 当前轮次与阶段 / 交付版本 `vN` / 交付文件列表（可预览下载）/ 验收结果清单（`✓` 自动通过、`✗` 具体误差原因、`○` 等待人工确认）/ 操作栏（**查看文件 · 历史版本 · 退回修订 · 确认交付**）。
   - 创建任务草案时，显式提供 **交付文件名、必需检查条件、单任务并发覆盖** 编辑项。
3. **渗透/审计类任务详情卡片**：
   - 展示：当前阶段进度条 / 攻击面覆盖率摘要（已测/待测/已确认漏洞/已否决误报）/ 独立核验报告下载。
4. **场景并发与模型配置（`#settings` / `#models`）**：
   - 新增「场景包与并发策略」卡片，按场景（日常办公 / 授权渗透 / 源码审计 / CTF）分别配置单任务并发、最大写者数（受策略安全约束）、轮次/长会话模式、单任务最长时长与全局护栏，保存后立即热生效。

---

## 5. 分阶段实施路线与验收标准

严格采纳“**先修地基 P0 → 跑通真实办公交付闭环 → 扩充渗透/审计与通用模板**”的稳健顺序：

### Phase 0：地基 P0 修复 + 去硬编码 + 仓库基线固化（最优先）
- **改动范围**：
  - [internal/manual/scope.go](../../internal/manual/scope.go)、[internal/manual/range.go](../../internal/manual/range.go)：拆分 `Target.Rules` / `Target.Forbidden` 隔离每任务规则；修复 `Range.List` 在交付物缺失时误判完成。
  - [internal/app/chat_tasks.go](../../internal/app/chat_tasks.go)、[internal/console/chat_api.go](../../internal/console/chat_api.go)：统一状态派生函数，修复 `Stop / 重启 / Resume` 重载 `manual.Range` + `SyncChallenges` + `CancelPlan` 与幂等防重；清理 `normalizeDraft` 固定 3 枚举。
  - [internal/commander/quota.go](../../internal/commander/quota.go)、[internal/operators/playbooks.go](../../internal/operators/playbooks.go)：将单写者保护升级为显式 `WritePolicy` 字段（保留原关键词判断仅作旧 benchmark 兼容）；对非安全办公/工作流任务跳过安全战术卡 `BuildDynamicTacticalCards`。
  - 基线已由 `175130d` 纳入 Git；新增独立 `config.workbench.yaml` 与比赛用 `config.tsecbench.yaml` 解耦。
- **阶段验收标准（全部自动化单测 + `-race` 通过）**：
  1. 空目录要求生成 `monthly.csv` 且目标回调全绿时，任务绝不返回完成；
  2. 并行启动报表 A（“保留两位小数”）与报表 B（“取整数”），重启后双方描述与规则完全隔离；
  3. 停止任务 → 重建管理器与空 `Range` → 恢复任务（并连点两次恢复）：列表、详情、底层状态与 `Range.List` 完全一致，无重复派生；
  4. 普通中文描述“合并两份 CSV 生成 `monthly.xlsx`”显式命中单写者互斥保护。

### Phase 1：通用底座插件化 + 前端按场景并发配置 + 跑通办公双用例
- **改动范围**：
  - 新增 `internal/mission`（`Pack`、`ConcurrencyPolicy`、`Registry`、`ValidateRegistry`）及 `internal/board/checklists.go`、`internal/board/deliverables.go`；
  - 新增 `internal/commander/policy.go`、`policy_ctf.go`（零改动封装 CTF）、`policy_workbench.go`（承接 WFA 1写+7读、4轮与重启复评语义）；
  - 控制台新增 `GET /api/missions`、`PUT /api/missions/{kind}/concurrency`、`GET /api/tasks/{id}/deliverables*`、`POST /api/tasks/{id}/deliverables/{ver}/review` 及前端工作台交付视图与场景并发配置区。
- **阶段验收标准**：
  1. **用例 1（有确定勾稽的办公任务：月度经营报表）**：两份源 CSV → 自动生成 `v1/monthly.xlsx` + `summary.md` → 校验发现误差标 `✗` → 人工点「退回修订」→ 产出 `v2` 自动校验全绿、业务口径标 `○ 待人工确认` → 人工点「确认交付」才进入 `accepted`；验证原件零修改、两窗口同版本保存冲突提示 `409`；
  2. **用例 2（无标准答案的办公任务：会议纪要整理）**：自动检查必备章节完整性，决议与责任人交人工确认，验证模板注册通用性；
  3. **并发热配置验证**：在前端调整 `workbench` 的单任务并发（如 `8 → 4`）与全局上限，实时生效且重启保留；
  4. **CTF 全量零回归**：`go test -race ./internal/... ./cmd/blacklance ./bench/collab/...` 全部通过（含 16 项 WFA 测试与 7 题 CTF 彩排）。

### Phase 2：接入安全专项插件（`pentest` / `audit`）
- **改动范围**：
  - 新增 `internal/commander/policy_engagement.go` 与 `internal/operators/checklist_tool.go`；
  - 接入 `mapping → wide_hunt → verify_chain → closure` 4 阶段、按角色直连 `reason` 档、强制独立 Verifier 复现、长会话不断线；
  - `#chat` 任务详情按场景自动切换渲染渗透覆盖矩阵卡片，报告导出附带覆盖率与 `[VERIFIED]`/`[REFUTED]` 汇总。
- **阶段验收标准**：
  - 端到端集成测试覆盖：单 URL Web 渗透按测绘攻击面展开并发（不再锁死 2 人）、强制触发独立 Verifier、`pentest` 与 `workbench` 混跑互不污染、CTF 零退化。

### Phase 3（按需扩展）：个人模板复用与更多场景包
- 按实际需要继续插拔扩展新日常模板（数据分析、代码开发、日志排障等）与个人常用任务预设模板，暂不引入高风险审批门禁弹窗。

---

## 6. 复审核查清单（供审计 Agent 对照验收）

1. **P0 闭环完备性**：4 项已复现 P0（单一验收权威、任务级规则隔离、停止重启恢复一致性、显式单写者+副本保护）是否都给出了精确数据结构、代码定位和可执行的自动化验收标准？
2. **办公底座与 WFA 衔接**：`WorkbenchPolicy` 是否清晰承接了 `bench/collab/` 的 1 主写 + 7 只读、4 轮时间与重启复评语义，且明确区分了「阶段（Phase）」与「轮次（Round）」？
3. **并发配置合理性**：前端按场景配置（单任务上限 / 写者数 / 轮次模式）与全局 API 护栏的边界是否清晰，是否避免了虚假满载承诺与越界配置（如办公场景误设多写者）？
4. **安全默认与权限边界**：未实现审批弹窗前是否默认关闭覆写原件与对外发布；新增 `/api/missions*`、`/api/tasks/{id}/deliverables*` 是否全部落入现有口令门禁、CSRF 防护、路径穿越防护与 `c.quiet` 脱敏链？
5. **CTF 零回归与无环依赖**：`board ← mission ← commander ← operators ← app` 是否严格无环，`-mode ctf` 是否零额外表查询、零 Prompt 漂移、零调度行为退化？
