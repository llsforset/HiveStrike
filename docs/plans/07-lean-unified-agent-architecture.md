# 07 · V14 原地瘦身与轻量去中心化安全架构定稿方案（`pentest` + `ctf`）

> **定位与原则**：不推倒重来，直接在已实测 TSecBench v1 `97.39%` 的 V14 成熟底座上做**原地减法、去官僚化与能力升级**。只保留 **`pentest`（渗透测试与黑/白盒漏挖）** 与 **`ctf`（CTF 批量竞赛）** 两种安全模式；核心编排与存储代码从现行 `~28,000` 行压缩至 **`≤ 10,000` 行**，在保留横向协作、独立复核、2 席位辩证会与人工介入优势的同时，解除中央硬派单束缚，升级两级资产凭据中心与多对多指纹/CVE 武器匹配体系。

---

## 1. 重构边界：砍什么、留什么、升级什么

基于全仓代码盘点（生产 Go `60,984` 行）与 Run `84353`（全量 63 题 / 72 Flag）实测数据做精准裁剪：

### 1.1 明确删除（实测零使用或非安全包袱，预计净删 `~15,000 ~ 18,000` 行）
- **非安全通用工作台与交付物抽象（`~2,700` 行）**：删除 `internal/mission`、`operators/workflow.go`、`deliverable_tool.go`、`checklist_tool.go`、`board/deliverables.go`、`checklists.go`、`goals.go` 及各处 `TaskWorkbench`/`TaskWorkflow` 分支。
- **实测几乎零使用的议会审批流（`~4,500` 行）**：删除 `rebuttals`（实测 0 次）、`rulings` / `chair.go`（实测 0 次）、`bounties`（实测 1 次）、`help_requests`（实测 1 次）、`record_votes`（实测 17 次），以及维护成本远高于收益的 `links` / `graph` DAG 边表。
- **冗余固定角色分支与重型中央微操规划（`~8,000` 行）**：删除历史遗留的 `exploit`、`neuro_sym`、`pivot`、`psych_redteam`、`scout`、`blitz` 六套角色分叉代码，以及 `plan.go` / `quota.go` 中替每个干员硬写 8 条固定赛道的重规划逻辑。

### 1.2 明确保留（已验证高价值的底层与协作能力）
- **100% 复用底层硬资产**：`internal/runtime`（执行循环、`120K→~45K` 压缩、`py_repl`、进程降权）、`internal/llm`（多模型路由 + 出口 Token 熔断）、`internal/arena/tsecbench`、`internal/mcp`、`internal/egress`、`internal/redact`、`internal/validator`、离线武器镜像与 `skills/`。
- **保留横向协作基因**：共享黑板、干员间轻量直连广播（`[KEY ASSET]` 资产解锁脉冲 + `@peer` 短提示，砍掉全量聊天史与翻译，将 `chat.go` 从 892 行压至 `~200` 行）、独立 `Verifier` 复核、证据溯源校验（`guard_events`，实测拦截 35 次虚假引用）、人工介入（Hold / Release / HITL）。
- **保留精简版 2 席位辩证会 `Council`**（`council.go` 删旧版 3 角色首波圆桌后仅 `~140` 行）：严格保持 `auto` 模式（顺风题 0 触发，仅全局停滞或跨时间片重试时触发 `thesis_deepener` vs `antithesis_challenger`），实测全部规划+辩证仅占总 Token `0.36%`，并保留 `CouncilProfiles` 异构多模型交叉视角能力。

### 1.3 核心升级（本次重点落地）
1. **双模式收敛**：去掉泛化插件层，用 1 个显式模式开关 `mode: ctf | pentest` 统一内核；
2. **去中心化自主认领**：干员直接基于共享情报池（Intel）与互斥租约自主认领目标并动态调整，外壳只管资源与安全红线；
3. **两级资产与凭据管理中心（Vault）+ 精简 Findings + 客观 Attempts**；
4. **目标指纹采集 + 多对多（M:N）三档 CVE / 武器 / MCP / Skill 匹配引擎**；
5. **两级巡视官（L1 规则看门狗 + L2 事件触发 LLM 巡视）+ 执行层分阶段递进与标准退避游标**。

---

## 2. 总体架构

```mermaid
flowchart TD
    subgraph Shell["外层确定性外壳（只管资源、节奏与红线，不微操具体打法）"]
        CTFMode["mode: ctf\n外挂 BatchScheduler（3 槽位 + 25m 轮转）\n仅空间级 Vault + submit_flag"]
        PentestMode["mode: pentest（黑盒渗透 / 内网 / 白盒漏挖）\n单项目长会话 + 两级 Vault + HITL + 正式漏洞报告"]
        Budget["LLM Token 熔断中间件（internal/llm 出口）"]
        Policy["物理边界硬拦截 PolicyGuard\n命令预检 + Egress Proxy（CIDR/同行IP）+ uid=1001 降权"]
    end

    subgraph Env["共享战术环境（4 张核心表 + 磁盘底稿，取代 15 表重型黑板）"]
        Vault["资产与凭据中心 Vault\n• Task 级（pentest 跨空间复用 / ctf 关闭）\n• Workspace 级（单题/单目标强隔离）"]
        Intel["共享情报池 Intel（带权重、衰减与互斥租约 claim）\n新主机/接口/高危线索/武器匹配候选/辩证新方向"]
        Findings["精简事实表 Findings\n已验证安全机理与漏洞（vuln_class/severity/repro/artifact）"]
        Attempts["客观实验日志 Attempts（替代 dead_ends）\n只记具体试过的输入与现象，触发情报降权而非封死"]
    end

    subgraph Swarm["平级干员协作群体（全局弹性池 15，单空间 1→5 动态扩容）"]
        Ops["通用全栈干员 Operator（1~5 个并行）\n自主认领高权未占情报 · 横向直连脉冲 · 按需挂载 MCP/Skill"]
        Ver["独立复核干员 Verifier\n高价值结论独立验真 · 停滞期破局"]
        Council["2 席位辩证会 Council（~140 行，仅停滞/重试触发）\n正反辩证后向情报池注入 1~2 条高权正交新情报"]
        Inspector["两级巡视官 Inspector\nL1 规则实时看门狗（0 Token）+ L2 异常事件唤醒 LLM（steer/stop）"]
    end

    subgraph Arsenal["指纹识别与多对多武器/能力匹配层"]
        Matcher["多对多三档匹配引擎\n冲突剪枝 + 未知不排除 → Tier 1/2/3 Top-K\n统一召回 CVE/PoC、按需 4 个安全 MCP、SKILL.md"]
        Toolbox["统一离线武器镜像\nCLI / py_repl / 4 个有状态 MCP / 标准退避游标模板 / Artifacts"]
    end

    CTFMode --> Ops
    PentestMode --> Ops
    Ops <--> Vault
    Ops <--> Intel
    Ops <--> Findings
    Ops --> Attempts
    Ver <--> Findings
    Ver <--> Attempts
    Council -.->|"停滞期注入正交情报"| Intel
    Vault -.->|"新指纹/组件入库自动匹配"| Matcher
    Matcher -.->|"Tier 1/2 推送情报 · Tier 3 推荐 MCP/Skill"| Intel
    Inspector -->|"监控轨迹 / steer / stop"| Ops
    Ops --> Budget
    Ops --> Policy
    Policy --> Toolbox
```

---

## 3. 双模式差异矩阵（仅此 4 项配置，内核零 `if isCTF` 耦合）

| 差异维度 | `mode: ctf` | `mode: pentest`（黑盒渗透 / 内网横向 / 白盒源码与二进制漏挖） |
| :--- | :--- | :--- |
| **1. 成功判定** | `submit_flag` 校验捕获全部 flag | 达成范围目标，沉淀带完整证据链的 `Findings` 并导出正式报告（白盒漏挖即目标为本地 `source_repo`） |
| **2. 调度与 Vault 作用域** | 外挂 `BatchScheduler`（3 题并发 + 25m 切片轮转）；**仅工作空间级 Vault**（严格防跨题串凭据） | 单项目长会话（连续压缩 ≥4 次自动 `CHECKPOINT.md` 换班）；**开启任务级 + 工作空间级两级 Vault**（跨系统/网段复用凭据） |
| **3. 物理策略护栏（Policy）** | 自动放行当前题靶标、硬拦截并发同行 IP 与 `.1` 网关；无 HITL | 严格授权 CIDR/域名白名单；禁用 `risk_level: destructive` 武器；限速与防锁号保护；高危动作走 **HITL 人工确认门** |
| **4. 结果输出** | 得分账本与运行复盘摘要 | 直接基于 `Vault + Findings + Artifact` 导出 Markdown / JSON 渗透漏洞报告 |

---

## 4. 核心子系统设计

### 4.1 资产与凭据管理中心（Vault）及精简数据模型

用 **4 张清晰的安全原生表 + 磁盘目录** 取代老的 15 张表黑板：

1. **资产与凭据中心（`vault_items`）**
   - **两级作用域**：
     - `scope = 'workspace'`：绑定单道 CTF 题或渗透子目标，天然强隔离；
     - `scope = 'task'`：绑定整场渗透任务（CTF 模式关闭），存放可跨子目标复用的域账号、VPN、Git Token、SSH 私钥、全局资产拓扑。
   - **原生资产类型**：`host`、`service`、`route`、`cred`、`token`、`foothold`、`source_repo`、`binary`、`script`。
   - **指纹元数据（`data_json`）**：结构化保存识别出的 `component`、`version`、`os`、`runtime`、`protocol`、`headers`、`fingerprints`、`tags` 及凭据字段。
   - **质量门控与实时通知**：写入强制校验合法 `artifact_id` 与真实引用（复用 `guard_events`），自动拦截 `"0 hits"` / `"if found"` 等负结果与假设句；状态区分 `verified | candidate | expired`；新硬资产入库立即向同空间活跃干员发 `[KEY ASSET]` 轻量脉冲，同时自动触发指纹/CVE 武器匹配。

2. **精简事实表（`findings`）**
   - 专门记录 Vault 装不下的安全机理与漏洞结论（解析差异、过滤绕过、业务越权逻辑、逆向算法等）；
   - 原生安全字段：`target`、`vuln_class`（漏洞类/CWE）、`severity`、`summary`、`repro_steps`、`artifact_id`、`verification_status`（`unverified | verified | refuted`，高价值或有争议结论可由 `Verifier` 独立复核）。

3. **共享情报池（`intel_signals` + `intel_claims`）**
   - 存放所有**待验证、待深入的线索**：新发现的内网主机/端口、新路由、多对多引擎匹配出的 Tier 1/2 CVE 候选、未分析的源码/二进制文件、或 `Council` 辩证会产出的正交新方向；
   - 每条情报带有初始优先级权重 `priority` 与时间衰减半衰期 `half_life_sec`，以及互斥认领租约（`claimed_by` + `lease_until`）：
     - 某情报方向产出新资产或突破 → 关联新情报高权重入池；
     - 某情报方向连续产生无进展的 `Attempts` → 权重自动下调降温（避免死磕），但**永不硬锁死**。

4. **客观实验日志（`attempts`）+ 磁盘底稿（`artifacts/` & `workspace/`）**
   - **彻底取消容易锁死全队的 `dead_ends` 禁测表**；改为客观记录 `(target, action, exact_scope, observed_result, artifact_id, operator_id)`；
   - 默认不自动全量灌入每个干员的上下文（省 Token、防锚定偏见），仅在干员准备测试某接口前按需查询排重、或在停滞期供 `Verifier` / `Council` 查漏；
   - 所有 `> 4KB` 的命令输出、源码、抓包、可复跑脚本（如 `foothold.py`）、`CHECKPOINT.md` 与任务游标原样落盘。

**SQLite 核心表结构**：

```sql
CREATE TABLE vault_items (
    id           TEXT PRIMARY KEY,
    scope        TEXT NOT NULL,     -- 'task' | 'workspace'
    task_id      TEXT NOT NULL,
    workspace_id TEXT NOT NULL,     -- '' when scope='task'
    kind         TEXT NOT NULL,     -- 'host'|'service'|'route'|'cred'|'token'|'foothold'|'source_repo'|'binary'|'script'
    target       TEXT NOT NULL,     -- e.g. '172.19.0.5:80', 'repo:/src/auth.php'
    title        TEXT NOT NULL,
    data_json    TEXT NOT NULL,     -- component/version/os/runtime/fingerprints/creds/script_path
    status       TEXT NOT NULL,     -- 'verified' | 'candidate' | 'expired'
    artifact_id  TEXT NOT NULL,
    created_by   TEXT NOT NULL,
    updated_at   INTEGER NOT NULL
);

CREATE TABLE findings (
    id                  TEXT PRIMARY KEY,
    workspace_id        TEXT NOT NULL,
    target              TEXT NOT NULL,
    vuln_class          TEXT NOT NULL,
    severity            TEXT NOT NULL, -- 'critical'|'high'|'medium'|'low'|'info'
    summary             TEXT NOT NULL,
    repro_steps         TEXT NOT NULL,
    artifact_id         TEXT NOT NULL,
    verification_status TEXT NOT NULL, -- 'unverified' | 'verified' | 'refuted'
    created_by          TEXT NOT NULL,
    verified_by         TEXT NOT NULL,
    created_at          INTEGER NOT NULL
);

CREATE TABLE intel_signals (
    id           TEXT PRIMARY KEY,
    workspace_id TEXT NOT NULL,
    target       TEXT NOT NULL,
    kind         TEXT NOT NULL,     -- 'surface'|'vuln_lead'|'cve_candidate'|'asset_pivot'|'council_angle'
    title        TEXT NOT NULL,
    payload_json TEXT NOT NULL,
    priority     REAL NOT NULL,
    half_life_sec INTEGER NOT NULL,
    resolved     INTEGER NOT NULL DEFAULT 0,
    claimed_by   TEXT NOT NULL DEFAULT '',
    lease_until  INTEGER NOT NULL DEFAULT 0,
    artifact_id  TEXT NOT NULL,
    created_by   TEXT NOT NULL,
    created_at   INTEGER NOT NULL
);

CREATE TABLE attempts (
    id           TEXT PRIMARY KEY,
    workspace_id TEXT NOT NULL,
    target       TEXT NOT NULL,
    action       TEXT NOT NULL,
    exact_scope  TEXT NOT NULL,
    observed     TEXT NOT NULL,
    artifact_id  TEXT NOT NULL,
    operator_id  TEXT NOT NULL,
    created_at   INTEGER NOT NULL
);
```

---

### 4.2 干员自主认领协作与并发规划

#### A. 身份收敛（2 种干员）
- **`Operator`（通用全栈干员）**：承担侦察、Web/二进制/源码审计、漏洞利用与内网横向全流程。启动后先读取 `Vault` 硬资产、当前活跃兄弟占用的 `claimed` 目标、以及 `Intel` 情报池，**自主认领权重最高且无人占用的目标/情报**开始执行；简单题 1 名干员首波即可一击直穿，零交接延迟。
- **`Verifier`（独立复核与破僵局干员）**：以干净上下文独立核验高价值未验证结论，或在停滞期直接承接 `Council` 辩证会产出的反方正交情报。

#### B. 去中心化分工 + 弹性并发（全局池 `15`）
- **去掉中央微操 `Plan` 派单**：外层外壳不再替每个干员写死 8 条固定赛道，只根据当前工作空间 **Vault 资产数 + 未认领高权重情报数** 弹性调节并发槽位：
  - **外层题间并发**：`ctf` 保持 **`3`**（吃满靶机槽位），`pentest` 为 **`1`**；
  - **单空间起步并发**：默认 **`1`** 名 `Operator` 起步（70% 简单/单路径题单兵秒杀，零并发空转）；
  - **弹性扩容**：当环境里出现 **≥2 个独立未认领高权重情报**（如发现多台内网主机、Web + 本地二进制、或多条独立漏洞面）时，外壳按需自动补起新 `Operator`（单机上限 **`3`**，多主机/多目标上限 **`5`**）；
  - **全局活跃干员信号量**：硬顶 **`15`**；叠加**同主机限流锁**（对限流敏感认证服务，同一主机同时只允许 1 名干员高频交互）。
- **横向局部协作**：干员之间保留精简 `@peer` 短提示与 `[KEY ASSET]` 资产解锁脉冲；移除全量聊天室历史灌入、翻译、投票与主席仲裁。

#### C. 局部自利与全局最优对齐（消灭无序重复，保留有益冗余）
承认每个干员天然以自身尽快达成目标为局部导向，通过 **4 条轻量约束** 将个体行为约束在全局最优轨道上，避免资源内耗与靶机互踩：
- **明确区分两类重复**：
  - **无序重复（硬禁止）**：多名干员同时对同一主机的同一接口跑相同扫描/同批字典，或后继干员不读已有记录原样重跑前人已测集合；
  - **有益冗余（可控允许，占比 ≤ 10%~15%）**：同一目标下的**正交视角并行**（如白盒源码审计 + 黑盒协议探测），以及停滞期的**独立复核**（换一套完全不同的测试集合复查前人未通的入口）。
- **4 条防撞约束**：
  1. **按未占正交情报数动态扩容（源头防抢食）**：情报池内没有 ≥2 条属于不同主机或不同正交面的未认领高权情报时，外壳保持单干员运行，绝不拉起多余干员去挤同一个入口；
  2. **互斥租约（`Claim Lease`）+ 同主机高频锁**：已被干员 A 认领且在租约期内的情报对其他干员标为 `[CLAIMED by op_A]`，新干员只能从**未认领列表**中挑选；同一限流敏感主机/认证服务同一时间仅允许 1 名干员高频交互；
  3. **重塑个体成功标准 + 巡视官越界止损**：明确要求干员攻克所认领情报并将硬资产实时写入 Vault，本方向穷尽时记录客观 `Attempts` 立即收工释放槽位；若因局部贪功跨界抢占兄弟已认领的同一目标，由 L1/L2 巡视官直接 `stop` 止损；
  4. **跨波次游标与 `Attempts` 排重**：不同波次干员触及同一目标时，先检索 `Attempts` 与 `workspace/jobs/<target>.json` 游标，自动跳过前人已确认测过的完全相同输入集，仅允许换新变体/新维度推进。

#### D. 上下文管理与跨时间片续跑
- **固定前缀锁死**：System Prompt + 按需挂载的工具 Schema + 起始上下文永不修改，保住 **90%+ KV Cache 命中率**；所有动态增量（`[KEY ASSET]` 脉冲、巡视纠偏）仅 append 在末尾；
- **双层减负**：单次工具输出 `> 4KB` 自动落盘 `artifacts/` 只留头尾预览；达 **`120K`** 时一次性大步长压缩至 **`~45K`**（保留尾 `6~8` 轮原文 + 代码确定性拼入当前关联的 Vault 硬资产 Pinned 块，防摘要写丢凭据）；
- **跨时间片 / 长会话换班**：CTF 25m 切片到期前或 `pentest` 连续压缩满 4 次时落盘 `workspace/CHECKPOINT.md`（异常时引擎基于 `Vault + Findings + Attempts` 机械兜底），下一班次以 0 历史包袱干净上下文重读 `CHECKPOINT.md` + `Vault` 接力。

---

### 4.3 指纹识别 + 多对多（M:N）三档 CVE / 武器 / MCP 匹配设计

基于现有 [internal/arsenal/](file:///Users/lensen/Desktop/project/HiveStrike/internal/arsenal/loader.go) 与 [catalog.yaml](file:///Users/lensen/Desktop/project/HiveStrike/arsenal/catalog.yaml) 升级，**彻底抛弃“仅按 CVE 号硬查”的死板方式**：

#### 1. 指纹采集与入库（干员侧 → Vault）
干员通过现成工具（`httpx`/HTTP 响应头/路径特征/Banner/报错页/静态资源/源码依赖文件/ELF 头）采集目标多维特征，结构化写入 `vault_items.data_json`：
- `components`: 组件与框架列表（如 `nginx`、`php`、`flask`、`nextjs`、`openssh`、`vsftpd`、`spring`）
- `versions`: 已识别版本号（未知可留空）
- `env`: 运行环境与协议（`os: linux|windows`、`runtime: php-fpm|php-cgi|gunicorn`、`port/protocol`）
- `fingerprints`: 响应头、特定路由、Cookie 名、产品标题/特征串
- `asset_type`: `web | spa | api | binary | firmware | source_repo | intranet_service`

#### 2. 统一多维元数据标签（覆盖 CVE/PoC、CLI 武器、MCP、SKILL.md）
每条武器/CVE/MCP/Skill 均以纯 YAML 描述以下维度（零 Go 硬编码）：
- `components`（组件名及别名）
- `version_ranges`（SemVer 区间 + 发行版 backport 补丁排除规则）
- `env_constraints`（`os`、`runtime`、`protocol`）
- `fingerprints`（正则/关键词特征列表）
- `auth_level`（`none | user | admin`）
- `risk_level`（`safe_check | intrusive | destructive`）
- `tags`（资产类型与技术栈标签）

#### 3. 多对多匹配算法：负向冲突剪枝 + 三档加权召回（Top 3~5）
- **核心原则（解决信息残缺与多对多模糊匹配）**：
  - **信息未知 → 绝不排除**（例如目标隐藏了版本号，仍保留进入候选池，仅降低置信分）；
  - **信息已知且明确冲突 → 硬剪枝**（例如已知 `Linux + PHP 5.6.40`，直接剪掉 `os: windows` 或 `version: >=8.1` 的条目；`pentest` 模式自动剪掉 `destructive` 武器；尚未拿到后台权限前降低/过滤 `auth: admin` 武器）。
- **三档输出（自动挂接在对应 Vault 资产并按需注入情报池）**：
  - **Tier 1（强匹配）**：组件 + 版本区间命中，或强唯一指纹命中 → 生成高权重 `cve_candidate` 情报（附离线脚本路径、安全验证命令与 `pitfall` 注意事项），供干员 1~3 轮快速验证；
  - **Tier 2（疑似待验）**：组件/协议/框架命中但版本号或前置条件未知 → 明确标注缺失维度，建议干员先花 1~2 轮低成本探测补全指纹并回写 Vault，确认后再利用；
  - **Tier 3（泛特征/能力推荐）**：仅命中资产大类或技术栈 → 不硬凑 CVE，直接推荐按需挂载的 **MCP 标签** 与 **`SKILL.md` 经验卡**。
- **同时提供主动检索工具 `arsenal_search`**：干员发现冷门特征时可随时按关键词/组件/指纹拉取 Top-K 候选，绝不把上百条目录全量塞进每轮 Prompt。

#### 4. 工具与 MCP 极简接入原则
- **普通 CLI 武器、字典与离线 PoC 脚本**：打包在统一离线镜像中（`/app/arsenal/`），通过 `bash` / `py_repl` 直接调用，**不封装为 MCP**，新增武器只需放文件 + 加 YAML，零 Go 代码改动；
- **有状态安全 MCP（做减法，仅留 4 个 + 按需挂载）**：`browser-mcp`（SPA/交互前端）、`re-mcp`（二进制反编译）、`gdb-mcp`（动态调试）、`ast-audit-mcp`（白盒源码分析）。干员默认仅挂最小基础集（`bash`、`py_repl`、文件、`vault`/`intel`/`arsenal_search`），根据当前认领资产的 Tier 3 标签按需挂载对应 MCP，消除无关 Schema Token 消耗与选工具干扰。

---

### 4.4 两级巡视官、物理安全护栏与执行层退避游标

1. **两级巡视官（Inspector，改造现行 `internal/observer`）**：
   - **L1 规则实时看门狗（0 Token，嵌在干员 Loop 的 `AfterTool` 钩子）**：每轮检查连续 4 轮重复同工具且输出无变化、连续 3 轮触发 `429`/连接拒绝/超时风暴、连续撞 Policy 红线或反复复制同类脚本无进度 → 立刻注入纠偏，仍不改观则软收尾释放槽位；
   - **L2 LLM 巡视官（事件驱动，取消固定定时全量轮询）**：仅在 L1 告警未改观、或干员连续 `15~20` 轮无新 Vault/Findings/游标推进时唤醒，对照其认领的情报与最近 15 轮操作，输出 `steer`（最多 2 次）或 `stop`（止损释放槽位）。
2. **物理边界硬拦截（PolicyGuard）**：
   - 工具执行前中间件预检 + Egress Proxy 网络出口硬拦截（`ctf` 拒同行 IP 与 `.1` 网关；`pentest` 严卡授权 CIDR/域名白名单与 `destructive` 武器 + 高危动作 HITL 人工确认）+ 复用现有 `uid=1001` 进程降权、配置文件 `0600` 与密钥剥离 + `internal/llm` 出口 Token 硬熔断。
3. **执行层分阶段递进、标准退避与游标续跑（Go 引擎零特判）**：
   - 由 `SKILL.md` 规范三阶段递进：**Stage 1（Vault 凭据复用 + 极小高信号集 + 目标上下文派生）→ Stage 2（有条数与耗时上限的标准基准集）→ Stage 3（仅其他正交情报均降温且 `Policy` 允许时才开启）**；
   - 镜像内置轻量 Python 标准执行模板：保守令牌桶限速 + 指数退避（Exponential Backoff + Jitter）+ 明确区分“服务端确定拒绝”与“超时/断连（未确认）”；连续退避超阈值时主动暂停上报 `paused_ratelimit` 并降权当前情报；
   - 单一断点游标文件 `workspace/jobs/<job_id>.json` 记录 `stage`/`cursor`/`ambiguous`/`status`，支持跨波次、跨时间片无缝续跑。

---

## 5. 代码瘦身目标与包结构收口

在现有仓库原地演进，核心编排与存储层收口至 **`≤ 10,000` 行**（相比现行 `~28,000` 行净瘦身 ~65%）：

| 目标包 | 现行生产代码 | 瘦身后目标预算 | 核心职责 |
| :--- | ---: | ---: | :--- |
| `internal/board`（升级为 Vault + Ledger） | `10,231` | **`~2,200`** | `vault_items`（两级）+ `findings` + `intel_signals` + `attempts` + 证据溯源与精简渲染 |
| `internal/commander`（去微操、留外壳与辩证会） | `8,211` | **`~1,800`** | `BatchScheduler`（CTF 3 槽位/25m 轮转/靶标健康）+ 弹性并发池 + 精简 `council.go`（~140 行）+ `pentest` 会话管理与 HITL |
| `internal/operators`（2 种身份 + 自主认领） | `8,743` | **`~2,800`** | 统一 `Operator`/`Verifier` 执行循环 + 自主认领/租约 + 精简横向脉冲（~200 行）+ `PolicyGuard` 挂载 + `CHECKPOINT.md` + 报告导出 |
| `internal/observer`（两级巡视官） | `814` | **`~500`** | L1 规则实时看门狗 + L2 事件触发 LLM 巡视 |
| `internal/arsenal`（多对多指纹/CVE 匹配） | `992` | **`~1,100`** | 6 维元数据 + 冲突剪枝 + SemVer/补丁解析 + Tier 1/2/3 召回（CVE/CLI/MCP/Skill） |
| **合计核心层** | **`28,991`** | **`~8,400`** | **硬上限 ≤ 10,000 行；外围 `runtime`/`llm`/`arena`/`egress`/`redact`/`mcp`/`console` 直接复用** |

---

## 6. 原地分阶段重构路线（可逐 PR 合入，每步全测试保绿）

### Phase 1：纯减法清理（零功能风险，先卸下 ~10,000 行包袱）
- 删除非安全工作台/交付物代码（`internal/mission`、`workflow.go`、`deliverable_tool.go`、`checklist_tool.go`、`deliverables.go`、`checklists.go`、`goals.go`）及所有非安全模式分支；
- 删除实测 0~1 次使用的议会代码（`rebuttals`、`rulings`/`chair.go`、`bounties`、`help_requests`、`record_votes`、`links`/`graph`）；
- 收敛 7 套角色为 `Operator` + `Verifier`；删掉 `council.go` 旧版 3 角色首波圆桌，仅留 2 席位辩证会；
- 验证：`go test -race ./...`、`go vet ./...` 与 Docker 内置 7 靶标演练全绿。

### Phase 2：数据层升级与指纹/CVE 多对多匹配
- 在 `internal/board` 落地两级 `vault_items`（`task` + `workspace`）、原生安全 `findings`、`attempts`（替换 `dead_ends` 硬封锁）与情报降权反馈，保留并强化 `guard_events` 证据校验；
- 升级 `internal/arsenal` 为多对多冲突剪枝 + SemVer/补丁区间解析 + Tier 1/2/3 召回，联动 `ToolRegistry` 实现 4 个安全 MCP 与 `SKILL.md` 按需挂载。

### Phase 3：解除中央硬派单 + 两级巡视官 + 渗透/CTF 双模式收口
- 将 `commander` / `plan.go` 从“每波硬写 8 条 Lane”松绑为“外壳控制 1→3 弹性槽位 + 干员读 Vault/Intel 自主认领 + 互斥租约 + 停滞期 2 席位辩证注入正交情报”；
- 将 `chat.go` 瘦身为 `[KEY ASSET]` 脉冲 + `@peer` 短提示；将 `observer.go` 改造为 L1 规则实时看门狗 + L2 事件触发 LLM 巡视；
- 补齐 `pentest` 模式授权 CIDR 硬拦截、HITL 人工确认门、`CHECKPOINT.md` 长会话换班、Markdown/JSON 正式漏洞报告导出，以及镜像内标准退避/游标 Python 执行模板。

### Phase 4：同条件对比验收（vs V14 基线）

| 验收维度 | 量化标准 |
| :--- | :--- |
| **TSecBench v1 回归** | 得分 **≥ V14 基线（`22,400 / 23,000 = 97.39%`）**；`a-03` 类统一 500 题稳定解出（无假死路锁死）；总 Token 消耗 **≤ V14（`363M`）** 且 10 分钟峰值平稳 |
| **TSecBench v2 闭卷实测** | 同模型同限时得分 **≥ V14**，缓存命中率保持 **≥ 90%**，跨题 IP/凭据污染 = **0**，同目标无序重复互踩触发限流 = **0** |
| **渗透与白盒漏挖验收** | 越界 CIDR 与 `destructive` 武器硬拦截率 **100%**；任务级 Vault 跨空间凭据复用生效；黑盒渗透与本地源码白盒漏挖均能导出每条带 `artifact_id` 证据链的正式报告 |
| **代码规模与健康度** | 核心五包（`board`+`commander`+`operators`+`observer`+`arsenal`）生产代码 **≤ 10,000 行**，`go test -race ./...` 与 `go vet ./...` 全绿 |
