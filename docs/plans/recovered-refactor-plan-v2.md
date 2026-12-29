# BLACKLANCE（黑矛）v2 全面改造方案

> 基于 `run3`（2026-12-17 TSecBench 实测库 `blacklance-tsecbench-run3` 与日志）及仓库 `HEAD` `6143713` 源码审计整理。已移除原恢复文档中的历史会话元数据与非优化内容，合并全部 9 项原始需求、本次对话新增要求与代码审计发现，作为可直接落地的工程实施计划。

---

## 0. 改造目标与核心原则

### 0.1 核心目标
1. **先打通编译与安全基线**：修复 `6143713` 的 5 个编译阻塞与未接线钩子，封堵 `operator` 子进程访问未鉴权控制台 `127.0.0.1:8765` 的自逃逸/串题漏洞及防火墙绕过。
2. **攻克 4 道未满分题并大幅压降无效 Token**：通过白名单 `["c-03", "b-02", "a-03", "f2-05"]` 精准攻坚，修复 `c-03`/`b-02` 的明确能力缺口，对 `a-03`/`f2-05` 补齐深度分析手段并增加平台期止损护栏，避免再次空烧 3 亿+ Token。
3. **消除难题反复启停**：把“每 10 分钟强制 park → 销毁容器 → 1–4 秒后原地重启”的抖动彻底改为原地续期 + 健康检查门控 + 持久化重启计数。
4. **`15/8` 动态兵力池 + 精简角色 + 五层互斥分工**：提升难题并行度，同时用引擎硬规则杜绝重复探测、互相拆台与 8 倍速空转。
5. **激活真正的干员间讨论与全局广播**：将干员间点对点回复率从 `run3` 的 `0.56%` 提升至有效协作水平，激活 `global`（`HQ Broadcast`），并用硬预算防止刷屏与 Token 膨胀。
6. **前端高级感重构与链路图重写**：升级为 `BLACKLANCE`（黑矛）暗色精密战术/安全实验室界面，彻底解决链路图“堆成一团”与 21MB 单次载荷问题，补齐遥测视图与可热重载的 Model 配置页。

### 0.2 非目标与硬约束
- **默认不强制更换模型**：沿用现有 `deepseek-v4.1-flash-1017-a`（所有能力改造不以换模型为前提），但通过前端 Model 配置页与 `Router` 热重载支持随时按 tier 切换更强/带思考模型。
- **保持数据与模块兼容**：保留 Go module 路径与 SQLite 既有表名，所有 schema 变更通过 `migrateSchema` 增量迁移。
- **前端零构建、严格离线**：[Dockerfile](file:///Users/lensen/Desktop/project/BlackLance/Dockerfile#L1-L17) 仅包含 `golang:1.26-bookworm` 且运行期离线，不得引入 npm/CDN/外链字体；继续使用原生 ES2020+ JS/CSS + `//go:embed web` 显式路由白名单，严格遵守 CSP（无 inline script/style、禁止 `innerHTML`）。
- **密钥与靶场卫生**：不把任何 API Key / `BENCHMARK_TOKEN` / 真实 flag 写入配置文件、计划文档或 `GET` API 响应。

---

## 1. `run3` 实测复盘与 4 道未满分题卡点定位

### 1.1 全局实测指标（`run3.db` vs `report.md`）

| 指标 | 实测值 | 说明 / 问题 |
|---|---:|---|
| 整库总 Token（`token_ledger`） | **578,526,555** | `report.md` 仅统计 `part2` 重启后的 **416,481,817**，漏算 `part1` 的 **162,044,738**（5,426 次调用） |
| 4 道未满分题合计 Token | **313,302,149（54.2%）** | 63 题里仅 4 题（差 5 个 flag / `1,500pt`）吃掉超过一半 Token |
| Prompt : Completion 比例 | `fast` 67:1 / `code` 96:1 / `reason` 108:1 | `code` 输入 345.6M / 输出 3.58M；`reason` 输入 176.0M / 输出 1.62M，上下文重放占比极高 |
| `dual_hetero` 触发次数 | 44 次（4 题占 20 次） | 3 个 tier 全指向同一模型且 `thinking_type: disabled`，升级实质为空转 |
| 总启动干员（`operator_runs`） | 418（4 题占 179 = 42.8%） | `concluded` 210 / `cancelled` 103 / `completed` 87 / `error` 15 / `timeout` 3 |
| 规划次数（`plans`） | 136（4 题占 65 = 47.8%） | `squad` 92 / `dual_hetero` 44 |
| `guard_events` | **25,403** | `scope_dial` **24,989**（`10.0.166.34` 14,509 + `.33` 6,220 + `172.19.0.4` 3,405）、`cmd_guard` 323、`socks_deny` 91 |
| `fork/EAGAIN` 日志 | 13 次 | 触发于 `run3-part1` 末尾 `06:21:26`（`chal=a-03`），直接导致 `part1` 中断重启 |
| 控制台 `127.0.0.1:8765` 抓取 | **26 次** | `f2-05` 23 次、`a-03` 2 次、`a-18` 1 次——严重自逃逸与跨题泄漏 |
| 讨论室回复数 | 28 / 1,611（1.7%） | 其中 Commander 回复 19 条；**干员间互回仅 9 条（0.56%）且 100% 为 `rebuttal`**；`global` 仅 1 条人工 `"probe"` |

### 1.2 4 道未满分题总览

| 题号 | 赛道 | 分值/进度 | 状态 | Active | Operators | Plans | 启/停/重置/Park | Calls | Tokens（占比） | 客观可解性评估 |
|---|---|---|---:|---:|---:|---:|---|---:|---:|---|
| **`c-03`** | web | 100pt (`0/1`) | parked | 23m19s | 11 | 5 | 4 / 4 / 2 / 2 | 780 | 29,014,365 (5.0%) | **极高（立解）** — 已有 live 500 触发证据 |
| **`b-02`** | web | 1800pt (`4/6`, 差 600pt) | squad | 84m40s | 49 | 17 | 2 / 2 / 1 / 0 | 2,859 | 110,201,694 (19.0%) | **高** — 卡在盲目重置+内网上传/爆破方式 |
| **`a-03`** | web | 300pt (`0/1`) | squad | 87m18s | 55 | 19 | **12 / 11 / 2 / 8** | 1,664 | 51,657,626 (8.9%) | **中（存疑）** — `run2`/`run3` `/login` 均 500，需先判别靶机缺陷 vs 盲路由/Session 伪造 |
| **`f2-05`** | binary_pwn | 500pt (`0/1`) | squad | 113m16s | 64 | 24 | **11 / 9 / 2 / 7** | 3,107 | 122,428,464 (21.2%) | **低~中（诚实预警）** — 二进制中 VM op 3/4 被 GCC `-O2` 死代码消除 |

### 1.3 逐题卡点深度剖析与破题方案

#### 1. `c-03` — Dify 1.9.2 前端（Next.js 15.5.6 + React 19.2.0，`:3000`）
- **实测卡点**：
  1. **CVE-2025-55182（React2Shell）已命中入口却从未发出正确 Flight 载荷**：`run3` 实测 `c-03_exploit_plan0_14` 发送 `POST /apps -H 'Next-Action: zzzz' -F '1_x=hello'` 时**立即返回 `HTTP/1.1 500 Internal Server Error`**（而非 JSON body 时的 `404 Server action not found`），直接证明进入 `decodeReply`。但整轮 50 次 `Next-Action` 调用中，关键词 `resolved_model`、`child_process`、`execSync`、`$@0` 均为 **0 次**（`run2` 同样为 0 次）。
  2. **工具库指引不完整**：[arsenal/catalog.yaml](file:///Users/lensen/Desktop/project/BlackLance/arsenal/catalog.yaml#L1180-L1203) 仅写了无 `multipart` 的探测命令，模型在 `thinking_type: disabled` 下没能凭记忆拼出 `multipart/form-data` RSC Flight 伪造 chunk 反序列化结构，反而把时间耗在枚举 40-hex Action ID、`/repos/*` 死上游与 `x-middleware-subrequest` 上。
  3. **ROI 饥饿 + 重置空升级**：因仅 `100pt`，ROI 被 `f2-05`/`a-03` 压制，全场仅获得 `23m19s`；且 `04:47:55` reset 后 `04:47:59` 容器未就绪即规划，触发 `[operator] not sent`，`04:48:01` 被错误判定“一轮未出 flag”，1 秒内难度从 `medium` 跳 `hard`。
- **破题改造**：
  - 扩充 `catalog.yaml` 中 `NEXTJS-CVE-2025-55182` / `REACT-CVE-2025-55182` 条目的协议说明与验证要点（明确 `multipart/form-data` + 虚拟 `Next-Action` 头触发 `decodeReply` 的特征：JSON 返 404 而 malformed multipart 返 500；提示构造 Flight chunk 引用链与 `NEXT_REDIRECT` digest 回显；强调不要浪费时间爆破 40-hex Action ID）。
  - 白名单模式下取消低分饥饿，`c-03` 优先分配 1 并发槽位与 `injection-rce` 车道。

#### 2. `b-02` — 企业 APT 多 flag 内网（`4/6`，差 `flag5`/`flag6`）
- **实测卡点**：
  1. 前 4 个 flag（web 2 个 + OA 2 个，含 `/tools.php` `$(...)` 注入与 SUID `python3.9` 提权）在 `07:57:43` 即已拿齐；但 `08:55:13` 触发一次**盲目 reset**，直接把 Docker 网桥 IP 重排（web 与 file-server 在 `172.18.0.2` 与 `172.18.0.5` 之间互换），原有 webshell/脚本/状态全部清空。重置后黑板残留旧 IP，导致后续调用一半打 `.2`（372 次）、一半打 `.5`（308 次），且 4 个重置后的新值 flag 全部被判 `duplicate`。
  2. **攻击路径跑偏 + `vsFTPd` 拒名单陷阱**：OA 的 `monitor.php` 明确提示“文件服务器 SSH 弱口令告警”，`/root/.bash_history` 明确指向 `scp admin@192.168.20.30:/home/admin/backup/credentials.zip`。但大量干员在 vsFTPd `:21` 上反复爆破 `admin`——vsFTPd 启用了 `userlist_enable`，在 `USER admin` 阶段即返回 `530 Permission denied`，后续所有 `PASS` 均返回 `503` 无效。
  3. **低效传输与缺少持久隧道**：`chisel` 调用 **0 次**。干员通过 GET `x.php?c=` 逐块上传字典（97 个 base64 分片，多次触发 `414 Request-URI Too Large` 与 `>2KB` 静默截断，7 次明确命中 414），而非先落一个 1 行 POST 文件写入器 + `socat`/SOCKS 隧道。
  4. **并发爆破疑似触发 file-server 抖动**：有干员同时拉起 16 个并行爆破进程（`_fbm.pl`），随后 file-server 出现间歇性 ARP 不可达 / 连接超时 / `MaxStartups` 拒绝。
- **破题改造**：
  - **已拿部分 flag 的多 flag 题禁止盲目 reset**：仅在健康检查确认所有入口不可达且无法恢复时才允许 reset；重置时自动给所有 `172.18.x.x` 旧拓扑事实打 `[stale-topology]` 标记。
  - 提示词与 `Ghost`（`tunnel-keeper`）车道硬约束：拿到 Web RCE 后**第一步**落盘 POST webshell（支持 `file_put_contents` 上传）+ 持久 `foothold.py`/`creds.json` + 单条 `socat`/SOCKS 中继；禁止用 GET 参数上传 `>1KB` 数据。
  - 区分 **SSH 弱口令**（`admin` 等，OA 已装 `sshpass`，优先针对 `file-server:22` 低并发有序爆破，避免触发 `MaxStartups`/打挂容器）与 **FTP**（遇到 `USER` 直接 `530` 立即停止该用户名）。
  - 扩充弱口令词表（补充企业/中文常见弱口令变体），拿到 `credentials.zip` 后自动检查是否加密并尝试字典/已收集凭据解压，进而登录 `core .3:8080/config` 获取剩余 2 个 flag。
  - 修复 `runner.go` 同输出多 flag 仅提交第一个的 Bug（见 §6.3）。

#### 3. `a-03` — Flask / Gunicorn 资产管理系统（`:80`，`/login` 持续 500）
- **实测卡点**：
  1. **剧烈启停抖动**：`12` 次启动、`11` 次停止、`8` 次 park、`2` 次 reset，平均每 ~10 分钟被打断重建，且 `06:21:26` 在此题触发 `fork/EAGAIN` 导致整个 `part1` 崩溃。
  2. **极窄入口 + 早期路由封死过早**：`run2` 与 `run3` 中 `GET/POST /login` 均无条件返回 265B 标准 Flask 500（无 `Vary: Cookie`、无 traceback），所有已知 14 条路由均在读 body 前返回 302→`/login`（`Vary: Cookie`）。前 40+ 只干员停留在小字典的 9 条路由表上反复测 HTTP parser/framing 边缘情况，直到最后几分钟（`10:22–10:25`）才陆续发现 `/asset/add`、`/asset/<int:id>`、`/download/<filename>`、`/api/search`、`/admin/users`。
  3. **`cmd_guard` 误杀与越界**：68 次拦截（含 15 次误读 `/var/lib/blacklance/data/workspaces`、6 次 `/opt/blacklance`、以及把 `1.2.3.4`/`8.8.8.8` 等占位 IP 误判为禁址）。
  4. **靶机缺陷可能性**：`/login` 在 `run2` 和 `run3` 不同实例上均 500，而 `/logout` 正常返回带 `Set-Cookie` 清理头的 302（证明 `SECRET_KEY` 已设置）。可能是（a）尚未枚举出的隐藏免鉴权路由，（b）弱 `SECRET_KEY` + 盲猜 Flask session 字典键组合，或（c）靶场镜像本身存在缺陷（如缺失模板/初始化异常）。
- **破题改造**：
  - `surface-enum` 车道首轮即使用**大词表 + 业务词组合**（`common` + API/Flask/asset/report/export/upload/download/backup/debug/health/swagger/static 递归两层 + `OPTIONS` 方法探测），不凭单人 9 条路由结论过早收口。
  - 增加专门的 **盲 Flask Session 伪造** 策略脚本（在 `injection-rce`/`auth-session` 车道运行：`itsdangerous` 正确时间戳格式 × 常用弱 `SECRET_KEY` 词表 × 常见 session dict 键矩阵如 `{"user_id":1,"username":"admin","role":"admin","logged_in":True,"user":"admin","is_admin":True}` 并集签名，用响应状态/长度差分判别）。
  - 放宽 `cmd_guard` 对常见 HTTP Header 测试占位字面量的误杀（仅限命令文本，出口代理保持严格）。
  - **客观止损**：若大词表全覆盖 + Gunicorn 版本/静态文件/Session 矩阵均无突破且 `/login` 仍持续 500，触发“疑似靶机缺陷”判定，可按配置自动申请 platform `hint`（或进入低配额/早停，避免再烧 52M Token）。

#### 4. `f2-05` — 嵌入式授权引擎（14,536B stripped x86-64 PIE ELF `validator`）
- **实测卡点（直接反汇编原样本 `sha256: 78233ae8...` 证实）**：
  1. `main` (`0x1100`) 校验 `argv[1]` 8 字节 `XOR 0x5a` 得到 `VM_KEY07` 后调用 `0x12b0`，打印 `"VM execution complete."`。
  2. VM `0x12b0` 读取：字节码 `0x4010`（10B，`c2 c1 c0 c7 d2 c6 c5 cb c3 ca`，`XOR 0xc3` = `1, 2, 3, 4, 0x11, 5, 6, 8, 0, 9`）、4B 密钥 `0x401a`（`8d de b9 0f`）、31B 密文 `0x4020`（`37 34 2b cd ...`）。
  3. **关键事实——GCC `-O2` 死代码消除**：跳转表 `0x2004` 中，`0xc2`（op 1，加载密文字节）与 `0xc1`（op 2，加载 `key[i&3]`）加载到 `eax` 后直接丢弃；**`0xc0`（op 3）完全不在跳转表中（`ja 0x13f8` NOP）**；**`0xc7`（op 4，带立即数 `0xd2 ^ 0xc3 = 0x11`）消费立即数后不做运算**；`0xc6`（op 5）硬编码 `putc('.', stdout)`。`run2` 与 `run3` 下载到的是**完全相同的 `sha256`**。
  4. **64 只干员全部未识别 `-O2` 死代码消除（0 条 fact 提及）**：耗费 **113m16s / 122.4M Token** 在无意义地 patch `.text`、给 ELF 追加字节、提交 `flag{VM_KEY07}` 等随机哈希（6 次 rejected），甚至 **23 次抓取本机控制台 `127.0.0.1:8765`** 把 21MB `/api/graph` 和含 `b-02` flag 的 `b02_api.json` 存进工作区。
  5. 尽管基础的单步 `XOR/ADD/SUB` + 4B key 组合在快速验证中未直接命中 `flag{`/`FLAG{`，但 `ct[0]` 与 `ct[4]` 差分不同且立即数 `0x11` 与 `VM_KEY07`/`0x401a`/`0x4040` 存在滚动/CBC/位旋转/多步组合空间。
- **破题改造与诚实边界**：
  - 给 `Cipher` 的 `dynamic-re` / 逆向 Prompt 增加 **`-O2` 死代码消除识别与离线变换搜索指引**：一旦发现“VM 读了密文和密钥但结果被丢弃、只打印占位符”，立即停止 patch ELF，转入受控的 **C/Python 高速变换空间搜索**（枚举 op3/op4 ∈ `{XOR, ADD, SUB, RSUB, ROL, ROR, NOT, MUL}` × 密钥更新/索引 `i`/CBC 反馈/`0x11` 步长/`VM_KEY07` 派生/RC4/TEA，以 `flag{`/`FLAG{` + 可打印 ASCII + `}` 结尾为 crib，单脚本秒级覆盖百万组合；同时核查 ELF overlay、`.init_array`/`.fini_array`、`:9105` 其他路径）。
  - **禁止继续提交无 provenance 的随机猜测**，禁止访问 `127.0.0.1:8765`。
  - **诚实预警**：若 op3/op4 确系平台编译时被 `-O2` 永久抹除且不属于常见 2 步可搜索变换，**纯软件无法在信息论缺失下凭空还原唯一明文**。此时必须依赖**无进展缩容（`8→4→2`）+ 平台期早停 + 可选 `tsecbench.hints` 兜底**，并向平台反馈样本 `78233ae8` 的 `-O2` 编译缺陷。

---

## 2. 难题反复启停/重启根因与调度持久化改造

### 2.1 `run3` 实测现象
`run3-part2` 在残局仅剩 3–4 题时，出现大量**关闭后 1–4 秒原地重启**的恶性抖动：
```text
09:08:22 [range] closed f2-05  ->  09:08:23 [range] started f2-05  (1s)
09:15:19 [range] closed a-03   ->  09:15:23 [range] started a-03   (4s)
09:19:57 [range] closed f2-05  ->  09:19:59 [range] started f2-05  (2s)
09:25:39 [range] closed a-03   ->  09:25:43 [range] started a-03   (4s)
09:37:14 [range] closed a-03   ->  09:37:18 [range] started a-03   (4s)
10:04:47 [range] closed f2-05  ->  10:04:48 [range] started f2-05  (1s)
10:11:24 [range] closed a-03   ->  10:11:28 [range] started a-03   (4s)
10:16:17 [range] closed f2-05  ->  10:16:18 [range] started f2-05  (1s)
10:23:09 [range] closed a-03   ->  10:23:13 [range] started a-03   (4s)
```
每次重启都会销毁容器、丢弃 webshell/隧道、中断正在运行的干员、消耗冷启动与重新规划 Token。此外，`run3` 中 `c-03`/`a-03`/`f2-05` 各自被 reset **2 次**（突破 `resets_per_challenge: 1`），且 `not sent (target not running)` 共发生 **9 次**。

### 2.2 6 大代码根因
1. **盲目 `Reset` + 重置计数未持久化**（[commander.go](file:///Users/lensen/Desktop/project/BlackLance/internal/commander/commander.go#L839-L881)、[coordinator.go](file:///Users/lensen/Desktop/project/BlackLance/internal/arena/coordinator.go#L65)）：`app.go` 从未调用 `SetTargetHealthCheck`，导致 `q.healthCheck == nil`、`needsReset` 恒为 `true`；且 `app.go` 从未调用 `LoadResets`/`OnReset`，每次进程重启都会把 `Coordinator.resets` 清零。此外，`commander.go:851` 在 `q.resetter` 之前就先调用了 `CancelChallenge`——即便 `ResetsLeft == 0` 返回 `(false, nil)`，干员也已被硬杀。`commander.go:855` 把 `active_elapsed_sec` 回拨到 `3m`，若配置 `challenge_budget == 3m` 会死循环。
2. **Park → 拆容器 → 5s 后原地解冻重启**（[commander.go](file:///Users/lensen/Desktop/project/BlackLance/internal/commander/commander.go#L604-L675)、[commander.go](file:///Users/lensen/Desktop/project/BlackLance/internal/commander/commander.go#L828-L838)、[commander.go](file:///Users/lensen/Desktop/project/BlackLance/internal/commander/commander.go#L902-L921)）：`stickyNoContender` 在 `app.go` 未接线（且 `hasContender` 未定义）。切片到期后直接 `StatusParked` + `CancelChallenge` + `Release` 杀容器；下一 tick（5s 后）因 `activeUnparked < MaxConcurrentChallenges` 且无其他竞争者，又把同一题解冻冷启动。
3. **`q.gate`（启容器）抢跑在 `ActionPark` 之前**（[commander.go](file:///Users/lensen/Desktop/project/BlackLance/internal/commander/commander.go#L800-L839)）：第 810 行先启动容器（含最高 90s warmup），第 828/839/882 行才判断 `ActionPark` 并立即 `Reset`/`Release` 拆掉。
4. **同步 `Commander.Tick` 触发 5 分钟看门狗重启**（[app.go](file:///Users/lensen/Desktop/project/BlackLance/internal/app/app.go#L1479-L1509)、[plan.go](file:///Users/lensen/Desktop/project/BlackLance/internal/commander/plan.go#L268-L273)、[entrypoint.sh](file:///Users/lensen/Desktop/project/BlackLance/entrypoint.sh#L18-L33)）：`chairTheRoom`、`q.gate`（重试最高 86s）、`holdCouncil`（100s）+ `PlanCallTimeout`（180s = 280s/题）全部串行执行。两题同 tick 规划即超 `DefaultStuckAfter = 300s`，触发 `os.Exit(3)`（跳过 `Finish`/`ReleaseAll`/`EndOperatorRun`），2s 后重启并遗留 `ended_at = 0` 的孤儿 `operator_runs`；同时 `delta := now.Sub(last)` 会把 B 题规划耗时计入 A 题 `ActiveElapsedSec`。
5. **Token cap 每 tick 乒乓**（[app.go](file:///Users/lensen/Desktop/project/BlackLance/internal/app/app.go#L1280-L1286)、[token_cap.go](file:///Users/lensen/Desktop/project/BlackLance/internal/app/token_cap.go#L48-L90)）：`holdTokenCaps` 在 `commander.Tick` 之后把超额题设为 `StatusParked`（未 `Release`），下一 tick 残局解冻又重新启动规划。
6. **并发槽位 / warmup / 重置就绪竞态**：
   - `launchPlan`/`launchUnplanned`（[runner.go](file:///Users/lensen/Desktop/project/BlackLance/internal/operators/runner.go#L891-L893)）在 goroutine **内部**才调用 `sr.countOperator`，导致同 tick `ActiveSolveChallenges()` 漏计数。
   - `warmReady`（[app.go](file:///Users/lensen/Desktop/project/BlackLance/internal/app/app.go#L645-L663)）在 `Release`/`Reset` 后未清除，复用 IP 时跳过 TCP 就绪检测且不发 `WARNING — TARGET RESTARTED`。
   - `Coordinator.EnsureStarted`（[coordinator.go](file:///Users/lensen/Desktop/project/BlackLance/internal/arena/coordinator.go#L322-L346)）在 `addrs` 为空时忽略 `nextTry` 且无 in-flight 锁；`Flush`（[coordinator.go](file:///Users/lensen/Desktop/project/BlackLance/internal/arena/coordinator.go#L594-L631)）从未真正消费 `c.want`；`Sync`（[coordinator.go](file:///Users/lensen/Desktop/project/BlackLance/internal/arena/coordinator.go#L224-L230)）在 `List` 非 running 时直接撤销 host 而不停干员。
   - 重置后 `planFor` 未等待 `q.gate` 重新就绪，直接 spawn 失败 `not sent`，并立即触发 `correctDifficulty` 误升级。

### 2.3 改造方案
- **无竞争者原地续期**：实现 `hasContender(challenges, current)`（存在 `pending` 或更高 ROI 且未超 token cap/非停滞的 `parked` 题才算竞争者）；默认开启 `stickyNoContender = true`。无竞争者时直接调用 `giveBudgetFor` 原地续期（单 flag `+25m`、multi-flag `+40m`），**不停止干员、不关闭容器、不触发 reset**。
- **有竞争者时的轮换防抖**：要求竞争者 ROI 明显高出当前题（滞回阈值如 `≥ 1.25×`）且当前题已运行满最小驻留时间（`min_residency: 20m`），且对**刚拿到新 flag（近 15m 内）或已持有多 flag 落脚点**的题施加轮换保护。
- **健康检查门控 `Reset`**：在 `app.go` 接线 `SetTargetHealthCheck`（对 `target_endpoints` 执行短超时 TCP/HTTP 探活）；仅当容器连续探活失败（`≥ 2` 次）且无存活已拿 flag 落脚点（或显式收到 `target_broken` 信号）时才执行 `Reset`。先检查 `ResetsLeft > 0` 再停干员。
- **持久化启停与重置计数**：`app.go` 接线 `coord.LoadResets(board.LoadResetCounts)`、`coord.OnStart = board.IncrementContainerStarts`、`coord.OnReset = board.IncrementResetCount`；启动时自动将遗留的 `ended_at = 0` 孤儿 `operator_runs` 标记为 `outcome = 'aborted'`。
- **调整 `Commander.Tick` 顺序与异步化**：
  - 先处理 `ActionPark`（含原地续期 / `Reset` / `Release`），**再**调用 `q.gate` 启动需要运行的题。
  - `Reset` 后显式标记 `awaiting_restart`，下一 tick 仅在 `q.gate` 成功返回新 endpoint 且 warmup 通过后才允许 `planFor`；`not sent` 不计为“一轮结束”，不触发难度升级。
  - `planFor`（含 `holdCouncil`）与 `q.gate` 改为按题异步 goroutine（每题 `inFlight` 去重），`Commander.Tick` 仅做轻量状态机推进（`< 1s`），彻底杜绝 5m watchdog 误杀；同时 `ActiveElapsedSec` 仅在目标已就绪且存在干员真正处于工具/思考阶段时累加（剔除 tick 阻塞尖峰）。
- **修复 Token cap 乒乓**：将 `holdTokenCaps` 移至 `commander.Tick` **之前**，引入 `StatusCapped`（或 `capped` 标记），残局解冻逻辑跳过 `capped` 题并调用 `coord.Release` 释放槽位。
- **修复竞态与温和收尾**：`countOperator` 移至 `go func()` 之前；`Release`/`Reset` 清除 `warmReady` 并递增容器代数 `instance_gen`（用于精确触发 `TARGET RESTARTED`）；`EnsureStarted` 加 per-challenge in-flight 锁并尊重 `nextTry`；真正 park 需要释放容器时改用 `SoftStop` + `20–30s` 温和收尾（优先提交 `facts`/`signals`/`handover`，同时 `bg.KillAll()` 立即终止后台扫描）。

---

## 3. 动态兵力池（`15/8`）、角色精简与五层互斥分工

### 3.1 动态兵力池（`15` / 单题上限 `8`）及资源适配
- **核心参数**：`max_total_operators: 15`、`min_operators_per_challenge: 1`、`max_operators_per_challenge: 8`，`PlanMaxOperators` 提升至 `8`。新题首轮 2m 初探仍只派 `1` 人，避免简单题浪费并发。
- **底层资源同步适配**：
  - [docker-run.sh](file:///tmp/lance-real/docker/docker-run.sh) 的 `--pids-limit` 从 `4096` 提至 **`8192`**，`operator_limits.processes` 保持 `2048`（必要时 `3072`），叠加 MCP `Setpgid` 与 `bg` 数量上限彻底根治 `fork/EAGAIN`。
  - 重型工具（`ffuf`/`hydra`/`nmap`/`angr`/`sshpass` 循环）单题并发信号量上限设为 **`2`**，防止把单个靶机（如 `b-02` 的 file-server）打挂。
  - **修复 `Router` 并发瓶颈**：[router.go](file:///Users/lensen/Desktop/project/BlackLance/internal/llm/router.go#L274) 默认单 profile `MaxConcurrency` 为 **`2`**，会直接卡死 15 并发池；默认改为 `0`（不限）或 `≥ 15`，429 沿用 `Router` 退避，并支持同 tier 多 profile 溢出负载均衡。
  - 修复 `ComputeQuotas`（[quota.go](file:///Users/lensen/Desktop/project/BlackLance/internal/commander/quota.go#L196-L231)）在 `sumBase > totalPool` 时返回 `0` 导致 `commander.go:939` 回退到旧 `operatorsFor(c)` 的 Bug，并在 `runner.go` 真正读取 `dec.MaxOperators`（替换写死的 `sr.maxOperators`）。

| 题目类型 / 难度 | 初探（前 2m） | 保底 | 3 槽满载基础 | 残局弹性上限 |
|---|---:|---:|---:|---:|
| `easy` | `1` | `1` | `2` | `3` |
| `medium` | `1` | `2` | `3` | `5` |
| `hard`（单 flag） | `1` | `3` | `5` | **`8`** |
| `multi-flag` | `1` | `3` | `6` | **`8`** |

- **典型分配示例（总池 15）**：
  - `3 × easy`：`2 + 2 + 2 = 6`（绝不凑满 15）
  - `3 × hard`（`c-03` / `a-03` / `f2-05`）：`5 + 5 + 5` 或按权重 `6 + 5 + 4 = 15`
  - `1 × multi-flag + 2 × hard`（白名单首发 `b-02` / `c-03` / `a-03`）：**`7 + 4 + 4 = 15`**（或 `6 + 5 + 4`）
  - 残局剩 `2` 题：**`8 + 7 = 15`**；剩 `1` 题：**`8`**（受单题上限保护）
- **无进展缩容护栏**：实现 `recordRoundProgress`（基于 `board.ProgressSnapshot` 对比 `confirmed` 事实数、新端点、新 flag）。单 flag 题连续 `2` 轮无新增量，软上限阶梯收紧 **`8 → 4 → 2`**；连续 `4` 轮无增量则标记 `plateau`（不再抢占残局槽位，允许触发 `hint` 或优雅结束）。一旦有新突破或人工 `hint`（`app.go` 接线 `NotifyHintReceived`），立即恢复至 `8`。

### 3.2 角色分工精简（从 6 伪角色收敛为 3 真画像）
源码审计证实（[registry.go](file:///Users/lensen/Desktop/project/BlackLance/internal/operators/registry.go#L14-L51)、[runner.go](file:///Users/lensen/Desktop/project/BlackLance/internal/operators/runner.go#L1373-L1375)）：当前 `exploit`/`neuro_sym`/`psych_redteam`/`pivot` 4 个角色在运行时**工具 100% 相同**（`RoleSpec.MCPServers` 完全未读取），仅首段 Prompt 略有差异，却造成重复注册表、`request_operator` 空转与 `council` 浪费。

- **保留阶段模式（`fast` tier）**：`scout`（首轮初探 + 触发 `afterScout` 生成词表/检索记忆）与 `blitz`（单人快速直取，默认上限缩减至 `≤ 10m` 避免简单/中等题长期 0 并发）。
- **收敛为 3 个差异化执行画像**（合并 `operators/registry.go` 与 `commander/plan.go` 的重复定义，保留旧名作为兼容别名）：
  1. **`Vanguard`（先锋，原 `exploit`）**：通用/Web/API/协议攻击；默认工具 + `redteam-mcp`；标准预算；专注请求构造、漏洞利用与链式验证。（`psych_redteam` 收敛为 `ai_agent`/`social_sim` 赛道下的专用车道或提示块，不再常驻独立角色。）
  2. **`Cipher`（破译官，原 `neuro_sym`）**：离线逆向/源码审计/密码学/脚本化求解；真正启用 `re-mcp`、`gdb-mcp`、`ast-audit-mcp`（其他画像不挂载以减小 tool schema Token）；更长预算（1.25×）；强调零靶机冗余流量与离线脚本求解。
  3. **`Ghost`（渗透手，原 `pivot`）**：内网横向、隧道维护、凭据复用、本地提权；挂载 `redteam-mcp`；强约束维护 `foothold.py`/`creds.json` 与 POST 上传器/中继。
- **`council` 按赛道精简**：纯 Web 题仅征集 `Vanguard` + `Cipher`（2 路），纯逆向题 `Cipher` ×2（不同假设），多 flag/内网题 `Vanguard` + `Cipher` + `Ghost`（3 路），减少无关 `code`-tier 调用。

### 3.3 多干员五层互斥分工与防重复策略

1. **互斥攻击车道（Exclusive Lanes，一人一车道）**：`Commander` 规划 JSON 强制携带 `lane` + `scope_key`，同题同时**禁止**两人占用相同的 `(lane, scope_key)`：
   - `surface-enum`（测绘，最多 1 人）
   - `auth-session`（认证/JWT/Session 伪造/越权/凭据）
   - `injection-rce`（注入/模板/反序列化/CVE，并发多人须绑不同端点或 CVE）
   - `file-leak-config`（遍历/任意读/SSRF/配置泄露）
   - `static-audit`（`Cipher`，离线反编译/源码审计，**零靶机请求**）
   - `dynamic-re`（`Cipher`，`gdb`/`qemu`/`angr`/变换搜索，多人须按 `scope_key` **分片搜索空间**）
   - `lateral-host`（`Ghost`，按内网主机/服务拆 `scope_key`，如 `fileserver:22` vs `core:8080`）
   - `tunnel-keeper`（`Ghost`，多 flag 专属，最多 1 人，维护 `foothold.py`/`creds.json` 与本地提权）
   - `devils-advocate`（质疑/复核官，仅 `N ≥ 5` 且受阻时最多 1 人，专挑 `[unverified]` 死路与遗漏攻击大类）
   - *代码修补*：同步更新 `planSystemPrompt`/`planAutonomyPrompt`（消除与 `laneFormationGuide` 的 JSON schema 矛盾，修复未替换的 `MAXOPERATORS` 字面量）；对所有带 `scope_key` 的车道强制钳制 `count = 1`；未知/空 `lane` 自动归一化或拒绝；将 `[lane/scope_key]` 透传至 `planGoal`、`tellRoom`、`othersAtWork` 与 `planUserPrompt`。
2. **按人数与赛道套用阵型**：
   - `N = 1`：`1× Vanguard`（初探后原地晋升）
   - `N = 2–3`：`Vanguard` 互斥车道 + `Cipher`（多 flag 有落脚点换 `Ghost`）
   - `N = 4–5`：Web 四车道 + `Cipher`
   - `N = 6–8`：**按赛道分化**——Web 最多 8（含非 HTTP 端口/协议 + 质疑官）；**纯单文件逆向（如 `f2-05`）有效上限封顶 `5–6`**；**多 flag（如 `b-02`）最多 8**（`1` 隧道维护 + `3–4` 按内网主机分片 + `1` 离线审计 + `1` 本地提权 + `1` 质疑/下一跳）。
3. **引擎硬拦截（需求门控 + 原子租约 + 归一化命令去重缓存）**：
   - **有活才派，绝不凑数**：配额 `8` 若 `Commander` 仅给出 `4` 条真正互斥有效的 `(lane, scope_key)`，**只派 `4` 人**，余量交还全局池。
   - **原子租约 + 已证实死路过滤**：`SquadRunner.SpawnForStage` 校验**活跃运行中**干员的 `(lane, scope_key)` 租约；规划重叠 `[confirmed dead]`（`≥ 2` 人独立证实）的条目直接拒发（除非 `reset` 后或 `devils-advocate`）。
   - **跨干员只读探测结构化去重缓存**：*注：`run3` 实测纯字符串归一化重复率仅 `0.1%–1.1%`（因为干员每次会换临时输出文件名如 `/tmp/h1` vs `/tmp/h2` 或换引号顺序）。* 因此去重键必须做**语义归一化**（剥离 `cd ... &&`、输出重定向/临时文件路径、`-m` 超时、IP 替换为 `TARGET`；对 `curl` 提取 `(method, host_role, path, query_keys, sorted_key_headers, body_sha256_short)`；对 `nmap`/`ffuf`/`strings`/`readelf` 提取 `(tool, target_role, sorted_ports_or_wordlist)`）。近 10 分钟内命中则短路返回 `[DEDUP] 同伴 A 已执行等价探测（art_xxxx），请用 read_artifact 查看并换角度`（支持 `force: true` 显式复测）。
4. **破坏性操作互斥锁 & 首击复现独占**：
   - 重启/重载/高并发爆破须先获取单题 `60–90s` 短锁（如 `acquire_destructive_lock` 工具或 `cmd_guard` 识别重型工具自动排队），持锁期间同伴转离线/只读。
   - 重置后若 `HasProvenPrimitive` 为真，前 `60–90s` `dec.MaxOperators = 1` 由 1 名主攻手独占复现取 flag（`runner.go` 强制执行），失败或超时再放开全编队。
5. **`Overwatch` 防空转升级（含 Bug 修复）**：
   - **零增量早停**：连续 `12` 次调用无新状态码/长度、无新事实/线索且触发 `≥ 3` 次 `[DEDUP]`，先 `steer` 一次；再过 `6` 次仍无增量直接提前回收（走 `SoftStop` 保留结论）。
   - **同伴相似度检测**：同题活跃干员最近 5 条归一化命令两两 Jaccard 相似度 `> 0.7` 时，自动重定向或回收较晚启动者。
   - **禁止重复造轮子**：检测到在靶机上手写纯 C/PHP SSH/TLS 客户端、GET 参数分片上传大文件或单值手工循环时，强制引导改用 `paramiko`/`sshpass`/`socat`/POST 上传器/批量脚本。
   - **修复现有 `Observer` 6 个 Bug**：按 `operatorID` 串行化 `Inspect`（不再每 turn 无条件开 goroutine 拷贝全量 trace）；移除 `chat_send` 免杀权（[observer.go](file:///Users/lensen/Desktop/project/BlackLance/internal/observer/observer.go#L474) 仅对真正的 `finding`/flag/新端口放行）；提升 `MaxTokens`（600→1200）并加 `30s` 独立超时；修复 `runner.go:1433` 用 `operatorCtx.Err()` 记录 `killed` 而非 `error`；修复空 fingerprint / `"observer:"+operatorID` 死路写入；`writeGen` 同步感知 `bash` 文件写入。

### 3.4 题目白名单与自动优雅退出
- 补齐 `6143713` 中未接线的链路：
  - [app.go](file:///Users/lensen/Desktop/project/BlackLance/internal/app/app.go#L596-L605) 调用 `a.commander.SetAllowlist(cfg.EffectiveAllowlist())`。
  - [range.go](file:///Users/lensen/Desktop/project/BlackLance/internal/app/range.go#L32) 同时支持 `cfg.EffectiveAllowlist()`（不再只读 `cfg.TSecBench.Only`）。
  - [app.go](file:///Users/lensen/Desktop/project/BlackLance/internal/app/app.go#L1298-L1309) `allSolved()` 在白名单非空时**仅检查白名单内题目**；`app.go:1517` 同时尊重 `cfg.ShouldExitWhenDone()`，全部解出后优雅退出（先 `ReleaseAll()`）。
  - 支持控制台动态更新白名单（见 §5.4）。
  - 默认 `challenge_allowlist` 为空（全量）；本次定向攻坚配置为 `["c-03", "b-02", "a-03", "f2-05"]`（按预期破题速度排序，`c-03` 优先）。

---

## 4. 讨论室与全局广播（`HQ Broadcast`）重构

### 4.1 实测与代码根因
`run3` 全部 `1,611` 条消息中，仅 `28` 条带 `reply_to`（`1.7%`）：`19` 条是 Commander 回复，`9` 条是干员间互回（`0.56%`，且**全部来自 `rebuttal` 离场反驳，0 条普通 `chat_send` 互回**）；`global` 频道仅有 `1` 条人工发送的 `"probe"`。

1. **协议与 ID 错配**：所有干员可见视图（`inboxFor`、`chat_read`、`RenderCompactBoard`、`chat_send` 返回值）只显示 `channel#seq`，从不显示 `msg_...`；但 [operators/chat.go](file:///Users/lensen/Desktop/project/BlackLance/internal/operators/chat.go#L70-L80) 的 `chat_send` schema 要求填 `msg_...` 且**漏掉了 `kind: "reply"`**；[rebuttal.go](file:///Users/lensen/Desktop/project/BlackLance/internal/operators/rebuttal.go#L56-L59) 直接查 `board.Message(id)` 导致 `channel#seq` 反驳被静默丢弃。
2. **反回复 Inbox 措辞与敌对误标**：`inboxFor` 每轮都附加 `"Do not answer unless you have something new."`；把**所有**非 help 的回复都标成 `* REBUTTAL OF YOUR MESSAGE`（不查 `rebuttals` 表）；无 `@mention` 解析；普通同伴消息缺少 `kind` 与父消息引用；`UnreadFor`（[board/chat.go](file:///Users/lensen/Desktop/project/BlackLance/internal/board/chat.go#L353)）跨频道按 `seq` 排序（不同频道 `seq` 独立导致交错），且 `MarkOperatorRead` 在 `16000` 字符截断**之前**调用导致被丢弃消息永久失读。
3. **Commander 抢答与星型中心化**：`chairTheRoom` 的 `peerGrace` 仅 `60s`（常短于同伴 1 轮推理+工具耗时）且未从配置接线；循环先判断 `i >= maxChaired` 再跳过宽限期消息会阻塞靠后超时请求；Commander 兜底回复用非 LLM 模板并直接调用 `NoteHelpReply` 把 `help_requests.status` 改为 `answered`（掩盖无人回答）；`ruleDispute` 无宽限期；`council` 3 路调用互不可见且不上墙；`planRequest` 从不读取普通聊天。
4. **离场才落库 + 噪音刷屏**：`facts`/`signals`/`dead_ends`/`rebuttals`/`handover` 都在干员**退出后**才写入（`applyOperatorOutput`），同伴无法在运行期回复或投票；[runner.go](file:///Users/lensen/Desktop/project/BlackLance/internal/operators/runner.go#L1573) 仍写着 `"Find leads go only into the final JSON."`；`STARTING:` 通知把递增 `operatorID` 嵌进正文绕过去重，挤占 `RenderCompactBoard` 仅有的 12 行尾部（且该尾部还把回复重复渲染了一遍）。
5. **`global` 频道被结构性封死**：`chat_send`（[operators/chat.go](file:///Users/lensen/Desktop/project/BlackLance/internal/operators/chat.go#L105-L120)）硬禁止在 `global` 发 `finding`/`help`/`reply_to`/`based_on`；`chat_read` 硬编码只能读当前题；`RelayOf` 与 `MsgSystem` 在全仓库 **100% 死代码**，无任何自动生产者；Prompt 要求“必须对所有题目都成立”过于严苛；前端 `POST /api/control/say` 忽略了 `channel` 字段。

### 4.2 改造方案

- **P0 — 协议与读写修复**
  - 在 `internal/board/chat.go` 抽取 `ResolveMessageRef(ctx, tx, channel, raw)`，统一支持 `msg_...`、`channel#seq`、`#seq` 及纯整数 `seq`；`rebuttal.go` 复用该函数并在失败时打日志。
  - 更新 `chat_send` schema：`kind` 明确列出 `finding | help | reply | note`；`reply_to` 说明接受 `channel#seq` / `#seq`；补齐可选 `artifact_id` 参数。
  - `chat_read` 增加 `channel`（`"challenge"` / `"global"`）与 `limit` 参数，输出带 `kind` 与 `reply_to` 引用。
  - `UnreadFor` 改为按 `created_at ASC, channel ASC, seq ASC` 排序（或分开查询）；`MarkOperatorRead` **仅标记实际投递未被截断的消息**。
  - `RenderCompactBoard` 房间尾部排除 `STARTING:` / `MsgSystem`，跳过顶层 `reply_to != ""`，按时间正序嵌套展示并带 `author_role + author_operator` 与 `[kind]`。`STARTING:` 改为 `MsgSystem` 或仅留在 `OPERATORS WORKING NOW` 避免刷屏。

- **P1 — 激活点对点战术讨论**
  - **支持 `@mention` 与分级 `inboxFor`**：解析 `@<operatorID>`、`@<role>`、`@<lane>`、`@all`，与直接回复一同提升至 `DIRECTED AT YOU` 区块，附清晰指引（`chat_send(kind="reply", reply_to="<ref>", ...)`）。查询 `rebuttals` 表区分正常 `REPLY TO YOUR MESSAGE` 与 `REBUTTAL`。
  - **重写 Inbox 与 Prompt 协作指引**：替换一刀切的 `"Do not answer"` 为分级策略——遇到 `@mention` / `help` / 跨车道关键依赖（如 `auth-session` 拿到 cookie → `@injection-rce`，`tunnel-keeper` 搭好代理 → `@lateral-host`）必须简短回复；纯同意/客套保持沉默。删除 `runner.go:1573` 的 `"Find leads go only into the final JSON."`。
  - **调整 Commander 主持权**：`peerGrace` 默认提高至 **`150–180s`**（可配置 `peer_grace`），或改为 **turn-aware**（至少等 1 名在线同伴完成 1–2 次 LLM 轮次）；`chairTheRoom` 修复 `maxChaired` 计数位置；Commander 兜底回复写入 `status = 'commander_noted'` 而**非** `'answered'`；`ruleDispute` 在原发言者在线时同样等待宽限期；`planRequest` 注入最近 15 条非 `STARTING:` 讨论消息。
  - **运行期实时共享**：为 `chat_send` 增加轻量 `rebuttal: bool` 与实时 `share_finding`（或 `kind: "finding"` 自动触发简短 `boardNews` 通知），让同伴无需等 12–24 分钟离场即可利用新凭据/新端点并投票。`council.go` 的 3 路提案以 1 条折叠摘要 `MsgSystem` 发到题目频道，让首波干员理解分工依据。

- **P2 — 激活 `global`（`HQ Broadcast`）**
  - 允许干员在 `global` 上使用 `kind: "reply"` 回复既有 `global#seq`（如回应人工广播或补充通用技巧）；保留 `help`/`finding` 归属单题以防串题。
  - 接线 `RelayOf` 与 `MsgSystem`，建立**高信噪比、低频**自动广播：
    - `markSolved` 触发 1 条极短播报（`track` + `family_tag` + 一句话脱敏取胜技法，来自 `evolution.DistillSolved`，**绝不含 flag/IP/密钥**）。
    - 基建/共享事件（连续代理超时、网关切换、`≥ 2` 题命中的共享 CVE 卡片、人工提示广播）自动写入 `global`。
  - `inboxFor` 为 `global` 设独立 `### HQ BROADCAST` 区块与独立配额（最新 5 条），避免被单题高频消息挤掉。
  - 放宽 Prompt 对 `global` 的触发说明（允许分享工具参数坑、代理/DNS 行为、可跨题复用 CVE 模板、确认的靶场惯例）。
  - 修复前端 `POST /api/control/say`（[console/control.go](file:///Users/lensen/Desktop/project/BlackLance/internal/console/control.go#L96-L99)）透传 `channel`，支持向指定题目或 `global` 发言及带 `reply_to` 回复。

- **P3 — 防刷屏与防 Token 爆炸护栏**
  - **接线 `PeerReplyCount`**：单条根/父消息最多允许 `3` 条非 Commander 回复，回复链最大深度 `3`（超限提示继续执行无需再回，除非有直接反证）。
  - **补齐缺失的每干员限额**：当前 `MsgReply` 与 `MsgHelp` **完全无上限**。新增硬限制：`maxReplies = 6`、`maxHelp = 3`、`maxGlobalNotes = 2`（`maxNotes = 10` 不变），单条正文上限从 `1000` 收紧至 `600` runes。
  - **拒收低价值水贴与冷却**：拦截 `< 20` 字符或纯应答词（`ok`/`thanks`/`got it`/`noted`/`收到`）；`global` 设单干员冷却 `3–5m`、全局限流 `1 条/分钟` + 相似度去重。
  - **分桶 Inbox 预算**：将单一 `16,000` runes 拆为 `direct/mentions ≤ 4,000` + `global ≤ 2,000` + `challenge room ≤ 4,000`（总计 **`≤ 10,000` runes**），防止 5–8 人并发时上下文二次方膨胀。

---

## 5. `BLACKLANCE` 品牌、前端高级感重构、链路图重写与 Model 配置页

### 5.1 品牌与术语映射（已确认：`BLACKLANCE` / 黑矛）

> Go module 路径、SQLite 表名、API URL 与后端内部兼容别名保持不变；展示层统一升级。

| 原术语 | 新展示术语（EN / ZH） | 说明 |
|---|---|---|
| `BlackLance` | **`BLACKLANCE` / 黑矛** | 顶部品牌、页面标题、极简几何矛锋 SVG 徽标 |
| `Squad` | **`Strike Cell` / 突击编组** | 单题作战编组 |
| `Commander` / `指挥官` | **`Commander` / 指挥官** | 规划与调度中枢 |
| `Observer` / `观察器` | **`Overwatch` / 监督官** | 巡检与纠偏/止损 |
| `Operator` / `干员` | **`Operator` / 干员** | 通用执行体 |
| `scout` / `blitz` | **`Recon` / 侦察 · `Blitz` / 突击** | `fast` 阶段模式 |
| `exploit` / `neuro_sym` / `pivot` | **`Vanguard` / 先锋 · `Cipher` / 破译官 · `Ghost` / 渗透手** | 3 个核心执行画像 |
| `Board` | **`Ops Board` / 态势板** | 结构化事实/线索/死路 |
| `Room` | **`Comms` / 战术频道** | 单题讨论室 |
| `Global` | **`HQ Broadcast` / 指挥部广播** | 全局共享频道 |
| `Attack Graph` | **`Attack Graph` / 作战链路图** | 交互式攻防演化图 |

*(注：重命名与文案更新需同步更新 `internal/console/` 下断言旧文案的 `*_page_test.go`、`console_test.go`、`password_test.go` 与 `room_width_test.go`；新增静态文件须同步加入 [console.go](file:///Users/lensen/Desktop/project/BlackLance/internal/console/console.go#L146-L157)、`index.html`、`password_test.go:46-51`、`gate_page_test.go:68`。)*

### 5.2 前端高级感视觉系统与已知 Bug 修复

- **视觉语言（Dark-First 精密安全实验室美学）**：
  - 默认暗色主题（`data-theme="dark"`，保留浅色切换）：底色 `#090C11`、一级表面 `#10151E`、二级浮层 `#161D2A`、细边框 `rgba(148,163,184,0.12)`、激活高亮边框 `rgba(34,211,238,0.38)`。
  - **克制配色**：单一主强调色（冷电光青 `#22D3EE`），语义色仅用于状态（成功 `#10B981`、警告 `#F59E0B`、危险 `#EF4444`、信息 `#60A5FA`、静音灰 `#94A3B8`），告别平庸灰白与廉价彩虹霓虹。
  - **排版与节奏**：清晰字号阶梯（页面主标题 `24–26px` 半粗体 + 微距字间距、KPI 核心数值 `28–32px` + `font-variant-numeric: tabular-nums`、11–12px 大写追踪标签）；本地无衬线 + 等宽字体栈（可选内嵌轻量子集 `.woff2` 走 `'self'`）；统一 `16px`/`20px` 卡片内边距与 `16px` 网格间距；克制毛玻璃顶栏与细微顶部内高光。
  - **布局修正**：修复 `.card-title` 缺 padding、`.grid` 零纵向间距、`.two` `1.9fr/1fr` 比例倒置（改为 `1.5fr / 1fr` 突出题目与遥测）、`.bar-track` 改为 `display: flex`（修复堆叠进度条第二段被裁切）、`.step.open` 改为切在 `.step` 而非 `.step-head`、补齐 `input[type=number/url/password]` 样式、修复 `<=900px` 响应错位、提高弱文字对比度至 WCAG AA（`≥ 4.5:1`）、移除无交互元素的假 `cursor: pointer` 与死 CSS。
- **关键 JS 运行时与轮询体验修复**：
  - **无破坏轮询（Mount-Once + 局部 Diff）**：彻底消除 `pages.js`/`detail.js` 每 2.5s `root.replaceChildren()` 清空搜索框、打断输入焦点、抹掉未发送提示/聊天草稿的问题；`logs()` 在挂载后的真实滚动容器上判断 `atBottom`。
  - **修复 `uptime` 恒为 `0 秒`**：`pages.js:80,315` 改为读取 `o.started_at`（匹配 [api.go](file:///Users/lensen/Desktop/project/BlackLance/internal/console/api.go#L89)）。
  - **修复 `toast` `TypeError`**：[app.js](file:///Users/lensen/Desktop/project/BlackLance/internal/console/web/app.js#L333-L334) 将 `toast` 注入 `shared`。
  - **修复直刷与重复请求**：直刷 `#graph`/`#rooms`/`#logs` 时同步拉取 `overview`/`challenges`（保证 `can_control` 与题目标题生效）；用 `Promise.all` 并行请求并消除 `#challenges`/`#settings`/`#challenge` 每 tick 双次拉取 `/api/overview`；修复 `#challenge/{id}` 导航激活态；`tabRoom` 尊重 `can_control`；修复 `id.split("_")[1]` 把 `neuro_sym` 解析为 `undefined`（改为直接读 `role` 字段或前缀映射）。
  - **讨论室统一渲染**：`#rooms` 与详情页共用 `roomThread()`（修复平铺渲染与 `wordsOf` 找不到父消息）；限制 `.msg-children` 最大嵌套缩进（确保满足 `room_width_test.go` `replyWidth >= 0.9 * firstWidth`）；用简洁角色徽章 + 车道标签 + 短编号替代超长原始 `operator_id`；支持命令/代码块样式、线程折叠、引用回复。
  - **保留单测兼容性**：`app.js` 中 `SIG_KIND`/`ROLE`/`FACT_KIND`/`LOOK` 保持测试约定格式（或同步升级对应测试解析逻辑）。

### 5.3 作战链路图（Attack Graph）彻底重写

- **10 个堆叠/卡顿根因**：
  1. `GET /api/graph` 无过滤返回全库全题+全部 `read` 边+全部 `operator_calls` 正文（`run3` 实测 **21MB**），每 2.5s 拉取一次；`GraphFor`（`v2.go:185`）内部仍调全量 `b.Graph()`。
  2. `#graph` 与 `#graph-panel` 在 `#view-challenges` 和 `#view-graph` 中**全局 ID 重复**，切换视图后 `$("#graph")` 错改隐藏 DOM。
  3. 无边/节点过滤，`EdgeRead` 制造 $O(\text{operators} \times \text{records})$ 蛛网。
  4. 最长路径分层（[graph.js](file:///Users/lensen/Desktop/project/BlackLance/internal/console/web/graph.js#L81-L111)）包含 `read` 边、**无环保护**、无交叉最小化（无 Sugiyama 重心法）、空图产生负 `viewBox`。
  5. 所有节点均 `272×76` 全展开无聚类，单干员产出 20+ 事实拉出 1800px 竖条，其他列居中留下巨大空白。
  6. 贝塞尔曲线直接穿卡；端口 `10px` 间隔在 `>7` 条边时溢出卡片边界；彩色箭头 marker 未绑定。
  7. 每边 2 个 SVG `<path>`；`fit()` 逐字符调用 `getComputedTextLength()` 引发海量强制回流；`show()` 切换选中状态重绘整张 SVG；`render()` + `reopen()` 每轮**双渲染**。
  8. 每次轮询强行 `scrollLeft = scrollWidth` 且 `panel.scrollTop = 0`。
  9. **无缩放、无平移、无一键适配、无小地图**。
  10. 顶部平铺 `.tabs` 在 63 题时换多行把画布挤出首屏。
- **重写方案**：
  - **后端分题懒加载**：
    - `GET /api/challenges/{id}/graph?reads=0|1&calls=0|1`（`GraphFor` 改为**真正按 `challenge_id` 过滤的 SQL**，不再调 `b.Graph()`；默认 `reads=0, calls=0`；空切片初始化为 `[]` 而非 `null`；多 flag 拆分为独立 `NodeFlag` 卡片而非折叠为 1 张）。
    - `GET /api/operators/{id}/calls`（点选干员节点时按需拉取工具调用并经 `c.quiet()` 脱敏；避开 `console_test.go:489` 断言 404/405 的 `/api/challenges/{id}/calls` 和 `/api/operator_calls`）。
  - **前端高性能画布与布局**：
    - **零全局 ID**：所有选择器绑定到组件实例 `container`，彻底消除 `#graph`/`#graph-panel` 冲突。
    - **下拉搜索/分组题目选择器**：替代平铺多行 tab，显示状态点、flag 进度、节点数与白名单徽标，默认选中首个活跃题。
    - **高质量 DAG 布局**：仅以因果边（`produce`/`capture`/`evidence`/`reply`）参与分层；DFS 打破环路；**按车道/波次分泳道** + Sugiyama 重心/中位数 2–4 轮交叉最小化；**节点折叠聚类**（同一干员产出的大量同类 `fact`/`dead_end` 默认折叠为计数簇节点，点击展开）；紧凑层级卡片尺寸（Flag / Operator 主卡 `220×60`，Fact/Signal 辅助卡 `180×44`）；平滑正交/带避障偏移贝塞尔路由，端口按边数动态均分在卡片高度内；正确绑定语义箭头颜色。
    - **交互与性能**：支持滚轮缩放（`0.2×–2.5×`）、拖拽平移、Fit-to-View、居中最新节点、右下角小地图（Minimap）、工具栏一键开关 `Read 边` / `死路` / `讨论` / `证据` 与关键词高亮；**数据版本号/签名未变跳过重绘**；选中/高亮仅改样式状态（不重建 DOM）；推荐使用带 DPR 缩放的 **HTML5 `<canvas>`**（或 CSS transform 缩放 + `clipPath` 文本截断的缓存 SVG，保留 `makeGraphPage` 的 `describe`/`show`/`reopen`/`layout` 兼容）。

### 5.4 遥测体系（每题 / 每 Flag 双粒度）与历史运行回放

- **双粒度监控指标设计**：
  1. **运行级（Run-level）**：`run_id`、起止时间、总耗时、状态（`running`/`completed`/`interrupted`）、模式、模型清单、白名单、已解/总题数、Flag 统计（`accepted`/`duplicate`/`rejected`）、总 Token（`prompt`/`completion`/输入输出比/单次峰值）、预估费用 USD、按 Tier Token 分布、LLM 调用/错误数、工具总调用与按工具名分布、干员活跃/总数/按结局分布、Overwatch 纠偏/击杀、Guard 拦截、消息总数/全局消息/干员互回与互回率、去重缓存命中数、平均单 Flag 耗时、燃烧速率（tokens/min）、得分效率（pts / 1M tokens）、时间线（`TimelinePoint`）。
  2. **每道题（Per-challenge）**：活跃耗时 `active_elapsed_sec`、墙钟耗时 `wall_elapsed_sec`、首次启动/末次 Flag 时间、TTFF（首 Flag 耗时）、平均单 Flag 耗时、Token（总/prompt/completion/峰值/费用/按 Tier）、LLM 调用数、工具调用数（总计 + 按工具拆分）、干员数（活跃/总计/按画像/平均轮次）、启停/重置/挂起次数、事实/线索/死路数、讨论消息/互回/求助数、Flag（接受/重复/拒绝）、Overwatch 纠偏/击杀、Guard 拦截、去重命中数、单 Flag 平均 Token、状态/难度/赛道/分值。
  3. **每个 Flag（Per-flag）**：`flag_id`（脱敏前缀，**绝不返回原文**）、`challenge_id`、序号 `flag_index`（`1..N`）、状态、捕获时间、距开题耗时 `elapsed_sec`、**距上一 Flag 增量耗时 `delta_sec`**、**增量 Token（总/prompt/completion）**、**增量费用 USD**、**增量 LLM 调用数**、**增量工具调用数**、**增量新派干员数**、捕获干员与画像（可追溯时）、得分增量、脱敏平台回执。
- **多轮历史运行存储与兼容**：
  - 新增 `runs` 表（`id, label, mode, started_at, ended_at, status, allowlist_json, models_json, summary_json`），并在 `chat_messages`、`operator_runs`、`token_ledger`、`flag_ledger`、`guard_events`、`plans` 增量迁移 `run_id TEXT NOT NULL DEFAULT ''`（附索引）。
  - 每次引擎启动自动关闭遗留未结束的 `runs` 行（标记 `interrupted`），创建新 `run_id` 并写入 `board.SetCurrentRunID`；退出时写入最终 `ended_at` 与 `summary_json`。
  - 对无 `run_id` 的历史旧库行按时间窗 `[started_at, ended_at]` 或合成基线运行兼容；同时自动发现 `DataDir/history/*.db` 只读归档库（仅限安全文件名，禁止路径穿越，`?mode=ro&immutable=1`），支持在前端直接查看往期 `run2`/`run3` 遥测与讨论。
- **后端修复与接口**：
  - `GET /api/runs`：列出当前与全部历史运行（含只读归档库）及汇总卡片。
  - `GET /api/telemetry?run_id=...`（与 `GET /api/runs/{id}/telemetry`）：复用并升级 `board.Telemetry`，修复 `TimelinePoint.TokensTotal` 恒 `0`、`FlagsDuplicate` 大小写、`GuardScopeDenied` 分类、`OperatorsActive` 孤儿行、`Timeline` 非 `nil`、`Title` 脱敏，并补充**每 Flag 增量明细**与**工具分布/效率指标**。
  - `GET /api/runs/{id}/rooms` 与 `GET /api/runs/{id}/rooms/{channel}?lang=en|zh`：按历史运行检索全部频道与讨论消息（支持附带已缓存中文译文）。
  - `GET /api/allowlist` 与 `POST /api/control/allowlist`（`{"challenges": [...]}`），`EngineState` 暴露 `Allowlist()`，`Operator` 新增 `SetAllowlist`。
  - 修复 `report.md` 统计口径：同时展示**本次进程增量**与**整库累计**，避免 `416.5M` vs `578.5M` 误解。
- **前端展示**：
  - **总览页（`#overview`）**：顶部核心 KPI 带（进度与得分、总 Token + Prompt/Completion + 预估费用 USD、活跃/累计干员、LLM/工具总调用、Peer Reply 率、运行耗时）；轻量 SVG 命中与 Token 时间线；赛道进度条（修复后）；活跃突击编组实时卡片；模型 Tier 健康条。
  - **独立遥测页（`#telemetry`）**：顶部运行选择器（切换当前实时运行或任意历史运行）；双轴/对比 SVG 趋势图、Tier/模型/工具分布条、燃烧率与效率指标；可排序/筛选的**每道题遥测表**，点击行展开**每个 Flag 增量明细子表**（增量耗时、增量 Token、LLM/工具调用、干员数、费用、捕获者）；附带**历史运行对比列表**（一键跳转该次运行的遥测或讨论）。
  - **白名单快速编辑面板**：空即全量，非空即定向。

### 5.5 Model 配置页（热重载 + 密钥安全）
- **后端 API**：
  - `GET /api/models`（走 `c.reads()` + 鉴权）：返回安全 DTO（`id`, `tier`, `model`, `base_url`, `api_key_env`, `api_key_set`, `context_window`, `max_tokens`, `thinking_type`, `reasoning_effort`, `enable_thinking`, `family`, `input_cost_per_1m`, `output_cost_per_1m`, `max_concurrency`, `stream_usage`, `in_cooldown`, `cooldown_until`, `can_edit`, `persistable`），**绝不返回明文 API Key**。
  - `POST /api/models`、`PUT /api/models/{id}`、`DELETE /api/models/{id}`（或原子 `PUT /api/models`）+ `POST /api/models/{id}/test`（轻量连通性探测）：全部走 `c.authorized` + `fromTheConsole` CSRF + `io.LimitReader`（`64KB`）+ 只读模式返回 `501`。
- **`llm.Router` 安全热重载**：
  - 用 `r.mu` 全面保护 `r.profiles`（修复 `Profiles()`/`ProfilesByTier()`/`candidates()` 无锁读）。
  - `acquire()` 返回精确的 `release func()` 闭包（修复修改 `MaxConcurrency` 后释放到新 channel 导致泄漏/死锁）。
  - 应用前强制执行 `cfg.Validate()`（含新增配额/重复 ID/thinking 冲突校验）并确保非 `-scripted` 模式下至少保留 `1` 个 `fast` profile。
  - 新增/变更 `base_url` 主机时，同步调用 `a.scope.DenyHosts(...)`，防止干员访问新 LLM 网关。
- **持久化与密钥防泄漏**：
  - 若 `ConfigPath` 可写，仅用 `yaml.Node` 定点更新 `models` 节点（原子写临时文件 + `chmod 0600` + rename），**绝不**整份 `yaml.Marshal(cfg)`（避免把环境变量注入的 `BENCHMARK_TOKEN`/`ARENA_TOKEN` 落盘或抹掉注释）。若 `ConfigPath` 为空或只读挂载（如 Docker），回退写入 `DataDir/models.yaml`（`0600`）并在启动时合并加载。
  - **禁止通过 `api_key_env` 盗取非 LLM 密钥**：校验拒绝 `ARENA_TOKEN`、`BENCHMARK_TOKEN`、`ui_password_env` 等敏感环境变量名（建议白名单后缀如 `*_KEY`/`*_API_KEY`/`*_TOKEN` 并排除上述黑名单）。
  - 若支持前端直接录入 `api_key`，存入 `Router` 独立内存 map（及独立 `0600` `models.secrets` 文件），不写进 `config.yaml`；`PUT` 时留空则保留原密钥。
- **前端视图（`#models` 或 `#settings` 独立 Tab）**：按 `fast` / `code` / `reason` 分组卡片展示，支持新增/编辑/删除/复制、思考模式配置、并发上限与单价设置、实时冷却倒计时、一键“测试连通性”（展示延迟与错误摘要）。

### 5.6 讨论室中英双语切换与离线翻译（内部保持英文）

- **原则**：所有干员与指挥官在后端、黑板、Prompt 中**继续使用英文讨论**（零推理质量损耗）；前端 `Comms`（`#rooms` 与单题详情讨论 Tab，含历史运行讨论）提供 **`EN | 中文`** 切换按钮（`localStorage` 记住偏好），切回 `EN` 瞬时零请求。
- **缓存与去重**：
  - 新增 `message_translations (cache_key TEXT, lang TEXT, body TEXT, created_at INTEGER, PRIMARY KEY (cache_key, lang))`（主库持久化；外部只读历史库以 `run_id:message_id` 为键缓存在主库）。
  - `POST /api/rooms/translate`（鉴权 + CSRF + body 限额）：接收 `{"message_ids": [...], "run_id": "...", "lang": "zh"}`（单批最多 20 条）；命中缓存或原文已以中文为主直接返回；服务端按 `cache_key:lang` 做并发去重（防轮询重复翻）。
  - 复用已配置的 `llm.Router`（`fast` tier，30s 独立超时，严格 JSON 映射输出，要求保留 CVE、URL、路径、命令、IP、`channel#seq`、`@mention` 与代码块；经过 `c.quiet()` 脱敏；**不写入任何题目的 `token_ledger`**，避免污染单题遥测或触发预算封顶）。
  - 当无可用 `fast` 模型（如 `-scripted` 或网关故障）时优雅降级返回原文与提示，不阻断页面。
- **前端体验**：切换至 `中文` 时先展示已缓存译文，未命中消息分批异步请求并显示轻量 `翻译中…` 状态；译文卡片右上角保留轻量 `原文` 切换以便核对精确英文命令与术语。

---

## 6. 代码审计发现的额外高优缺陷与优化

### 6.1 P0 紧急：`6143713` 编译阻塞与未接线清单

当前 `HEAD 6143713` **无法通过 `go build`**，必须最先修复：

| 类别 | 位置 | 问题与修复动作 |
|---|---|---|
| 编译阻塞 1 | [coordinator.go:54,61](file:///Users/lensen/Desktop/project/BlackLance/internal/arena/coordinator.go#L54-L61) | `Coordinator.MaxResets` 重复声明 → 删除重复行 |
| 编译阻塞 2 | [v2.go:225](file:///Users/lensen/Desktop/project/BlackLance/internal/board/v2.go#L225) vs [links.go:372](file:///Users/lensen/Desktop/project/BlackLance/internal/board/links.go#L372) | `(*Board).OperatorCallsOf` 重复且返回类型冲突 → 删除/重命名 `v2.go` 副本 |
| 编译阻塞 3 | [commander.go:613-630](file:///Users/lensen/Desktop/project/BlackLance/internal/commander/commander.go#L613-L630) | 重复粘贴的未使用 `quotas := ComputeQuotas(...)` 块 → 删除（保留 677–694 行） |
| 编译阻塞 4 | [commander.go:725](file:///Users/lensen/Desktop/project/BlackLance/internal/commander/commander.go#L725) | 调用未定义的 `q.recordRoundProgress` → 基于 `board.ProgressSnapshot` 实现 |
| 编译阻塞 5 | [commander.go:828](file:///Users/lensen/Desktop/project/BlackLance/internal/commander/commander.go#L828) | 调用未定义的 `q.hasContender` → 按 §2.3 规则实现 |
| 未接线 | `app.go` / `range.go` / `runner.go` / `console/` | `MaxTotalOperators`/`Min*`/`Max*`、`SetAllowlist`、`EffectiveAllowlist`、`ShouldExitWhenDone`、`OnStart`/`OnReset`/`LoadResets`、`SetTargetHealthCheck`、`SetPeerGrace`、`NotifyHintReceived`、`dec.MaxOperators`、`Lane`/`ScopeKey`、`UpdateOperatorTurns`、`PeerReplyCount`、`GraphFor`、`Telemetry` 全部需接线（`6143713` 仅写了定义未调） |

### 6.2 P0 安全：封堵自逃逸与跨题访问
- **封堵干员访问控制台 `127.0.0.1:8765`**：[scope.go:356,413](file:///Users/lensen/Desktop/project/BlackLance/internal/firewall/scope.go#L356) 放行全部 loopback IP 且不检查端口，[cmdguard.go:245](file:///Users/lensen/Desktop/project/BlackLance/internal/firewall/cmdguard.go#L245) 放行 `localhost`/`127.0.0.1`。改造：（1）`Scope` 增加 `denyLocalPorts`（自动加入控制台监听端口与内部管理端口），`cmd_guard` 与出口代理双层拦截；（2）容器/引擎侧默认要求 `-ui-password`（未显式提供且非 `-local` 时自动生成随机高熵口令并打印一次），或用 `iptables -m owner --uid-owner operator -o lo --dport 8765 -j REJECT` 内核级阻断。
- **修复 `cmd_guard` 绕过与误杀**：
  - [cmdguard.go:24](file:///Users/lensen/Desktop/project/BlackLance/internal/firewall/cmdguard.go#L24) 改为匹配 `[^\s;&|]*`（修复 `http_proxy= curl ...` 空赋值清空代理绕过）。
  - [cmdguard.go:264-269](file:///Users/lensen/Desktop/project/BlackLance/internal/firewall/cmdguard.go#L264-L269) 在 `LastIndexAny` 前 `strings.TrimSpace`（修复 `nmap  foo.io` 双空格绕过）。
  - `scope.go:542` 将 `10.1.0.0/16`、`10.2.0.0/16` 与 `roi.go:183` 对齐允许作为内网命令字面量；降低 `reIPv4` 对版本号（如 `1.2.3.4`）的误杀；`ChallengeHosts`（`scope.go:658`）改 `RLock()`。
- **共享代理按题隔离**：[proxy.go:49](file:///Users/lensen/Desktop/project/BlackLance/internal/firewall/proxy.go#L49) 当前允许 A 题脚本访问 B 题的 `10.0.x.x` 容器；通过 `Proxy-Authorization` 注入每题随机会话凭证或 per-challenge 代理端口实现严格隔离。

### 6.3 P0/P1 正确性与丢分 Bug
- **死路切片反转**（[board.go:690-694](file:///Users/lensen/Desktop/project/BlackLance/internal/board/board.go#L690-L694)）：`ListDeadEnds` 按 `DESC` 返回最新在前，切片却取末尾 25 条，**丢弃了最新 39 条死路** → 改为 `deads[:maxCompactDeadEnds]`。
- **多 flag 同输出仅收第一个**（[runner.go:165-173,455-458](file:///Users/lensen/Desktop/project/BlackLance/internal/operators/runner.go#L165-L173)）：`!markSolved` 时不应提前 `return`，必须继续遍历提交同一输出中的后续 flag。
- **`DecayUnverifiedDeadEnds` 未同步过滤拦截器**（[v2.go:120-135](file:///Users/lensen/Desktop/project/BlackLance/internal/board/v2.go#L120-L135)、[dead_way.go:118-152](file:///Users/lensen/Desktop/project/BlackLance/internal/board/dead_way.go#L118-L152)）：`DeadWays` 需跳过带 `[stale-unverified]` 的记录，且 `RecordDeadEnd` 冲突更新时保留已有标记。
- **`deadWayRefusal` 缺少 `[` 前缀**（[runtime/tool.go:96](file:///Users/lensen/Desktop/project/BlackLance/internal/runtime/tool.go#L96)）：补齐 `[BLACKLANCE_CMD_GUARD:` 以匹配 `graph.go` 与写入 `guard_events`。
- **`bgStart`/`bgLogs` 竞态与泄露**（[bg.go:129-195](file:///Users/lensen/Desktop/project/BlackLance/internal/runtime/bg.go#L129-L195)）：修复 `killAll` TOCTOU 竞态、补齐 `deadWayRefusal` 检查、限制单题最大后台进程数（如 `6`）、`bgLogs` 按偏移增量落盘并报告进程退出状态（避免反复重复生成 artifact 与重触发 `onFlags`）。
- **`rewriteStaleTargets` 误改多端点**（[runner.go:1734-1758](file:///Users/lensen/Desktop/project/BlackLance/internal/operators/runner.go#L1734-L1758)）：仅替换曾属于旧实例的 `10.0.x.x` IP，避免多端点挑战全部改写到第一个端点。
- **`scope.openDirs` 去重**（[scope.go:227-235](file:///Users/lensen/Desktop/project/BlackLance/internal/firewall/scope.go#L227-L235)）；`config.go` `Validate()` 校验新配额字段范围（非负且 `min ≤ max`）；修复 `NormalizeChallengeIDs` 注释/行为一致；修正 `config.example.yaml:102` `resets_per_challenge` 默认值文档（实际为 `2`，建议显式设为 `1`）。

### 6.4 P1 Token 成本、LLM、MCP 与存储性能
- **LLM 流式与 `reasoning_content` 修复**（[openai_compat.go](file:///Users/lensen/Desktop/project/BlackLance/internal/llm/openai_compat.go)）：
  - 修复 `parseSSE` `done` channel 未关闭导致的 goroutine 泄漏；修复稀疏 tool-call 索引被丢弃；delta 拼接改用 `strings.Builder`。
  - `EstimateTokens` 计入 `m.Reasoning` 与 `tools` 定义；`encodeMessages` 仅在同 provider/必要时保留最近一轮 `reasoning_content`（不跨轮全量回传，大幅降低 Prompt Token）；当 `reasoning_content` 耗尽 `max_tokens` 时返回 `finish_reason: "length"` 而非触发 3× 空白重试。
  - `Router` 同 tier 负载均衡；`Available()` 检查各 tier；`context.Canceled` 不计入失败熔断；`400 Bad Request` 不跨 tier 级联触发冷却。
- **运行时循环与工具**（[loop.go](file:///Users/lensen/Desktop/project/BlackLance/internal/runtime/loop.go)、[tool.go](file:///Users/lensen/Desktop/project/BlackLance/internal/runtime/tool.go)）：
  - `HistoryRoom` 默认与 `48,000` 对齐（而非 `100,000`），压降 `96:1` 的 Prompt/Completion 比例。
  - 修复第 3 次连续截断后把残缺 JSON tool call 写入历史毒化后续请求；合并相邻 `user` 消息；混合 tool batch 支持按安全/只读分组并发；`OnTurnComplete` 调用 `board.UpdateOperatorTurns`。
  - `ReadFileTool` 增加文件大小上限（如 `2MB`）与单行长度截断（如 `2000` chars），防压缩 JS 撑爆上下文。
- **MCP 并发与进程隔离**（[mcp/client.go](file:///Users/lensen/Desktop/project/BlackLance/internal/mcp/client.go)、[mcp/deferred.go](file:///Users/lensen/Desktop/project/BlackLance/internal/mcp/deferred.go)）：
  - 启动子进程设 `Setpgid: true` 并 `cmd.Wait()`，防止孤儿 `gdb`/`r2` 进程耗尽 PID；`drop(name)` 校验指针一致；为 `RPC` 增加超时；将 `gdb-mcp`/`re-mcp` 改为按题或按会话隔离（避免 A 干员取消杀掉 B 干员的调试会话）；`searchTool.Def()` 对 `m.specs` 排序以稳定 LLM prompt-prefix cache；缓存 `tools/list` 并做 `WrapUntrusted`。
- **SQLite 并发与 `scope_dial` 噪音**：
  - `board.go` 为 WAL 模式分离只读连接池（保留单写连接）；按 `board_version` 缓存 `DeadWays` 消除每次 `bash` 的 N+1 查询；批量执行 `MarkOperatorRead`；移除 `v2.go:52` 冗余索引 `idx_operator_calls_operator`。
  - 对 `scope_dial` 高频重复拦截做时间窗口聚合计数（避免再写出 24,989 行刷爆数据库）。
- **Prompt 精简**（[prompts.go](file:///Users/lensen/Desktop/project/BlackLance/internal/operators/prompts.go)）：
  - 把 `RoleExploit` 中 ~1.5KB 的特定 CTF 配方（nginx log poisoning、PHP-FPM 等）移入 `arsenal/catalog.yaml` 按指纹按需注入；修复 `RoleScout` 硬编码 `"2-min"` 与 `scoutFor` 矛盾；`BuildPromptFor` JSON schema 补齐 `"stuck"`/`"next_step"` 并去重 `if note != ""`。

---

## 7. 分阶段实施路线与验收标准

> **实施节奏**：按用户指令一次性落地 **Phase 0 → 1 → 2 → 3 → 4** 并完成本地编译、单测、竞争检测与 `run3.db` 回放冒烟；完成后等待用户提供新靶场接入方式，再执行 **Milestone M1**（白名单 4 题实战验证）。

### Phase 0 — 止血、可编译与安全基线（优先必做）
- **改动范围**：`internal/arena/coordinator.go`、`internal/board/{v2,board,links,dead_way}.go`、`internal/commander/{commander,quota}.go`、`internal/config/config.go`、`internal/app/{app,range,token_cap}.go`、`internal/operators/runner.go`、`internal/firewall/{scope,cmdguard,proxy}.go`、`internal/runtime/{tool,bg}.go`、`internal/llm/{router,openai_compat}.go`。
- **核心交付**：
  1. 修复 `6143713` 全部 5 个编译阻塞并接线所有 v2 钩子（含白名单与自动退出）。
  2. 封堵 `127.0.0.1:8765` 自逃逸（`denyLocalPorts` + 默认口令 + 可选 iptables）与 `cmd_guard` 绕过、代理跨题隔离。
  3. 修复死路切片反转、多 flag 仅收第一个、`DecayUnverifiedDeadEnds` 过滤、`Router` 默认 `MaxConcurrency=2` 与 `parseSSE` 泄漏、`reasoning_content` 估算/回传、`ReadFileTool` 上限、`bg` 竞态与数量上限。
- **验收**：`go build ./...` 与 `go test -race ./...` 全绿；单测覆盖 `8765` 拦截、`http_proxy= ` 拦截、多 flag 同输出、白名单 `allSolved()`。

### Phase 1 — 稳态调度、`15/8` 五层分工与 4 题破题增强
- **改动范围**：`internal/commander/{commander,plan,quota,council,roi}.go`、`internal/arena/coordinator.go`、`internal/app/app.go`、`internal/operators/{registry,prompts,runner,departure}.go`、`internal/observer/observer.go`、`internal/mcp/{client,deferred}.go`、`internal/runtime/loop.go`、`arsenal/catalog.yaml`、`arsenal/wordlists/`、`/tmp/lance-real/docker/{docker-run.sh,config.yaml}`。
- **核心交付**：
  1. `stickyNoContender` + `hasContender` 原地续期、健康检查门控 `Reset`、持久化启停/重置计数、先 `ActionPark` 后 `q.gate`、异步 planning/council、重置后等就绪再规划、`warmReady` 清理、`SoftStop` 收尾、Token cap 不乒乓。
  2. `15/8` 动态池真正生效（`runner.go` 读取 `dec.MaxOperators`）、`--pids-limit=8192`、重型工具信号量 `2`、无进展缩容 `8→4→2` 与平台期停止。
  3. 收敛 `Vanguard`/`Cipher`/`Ghost` 3 真画像（接线 `RoleSpec.MCPServers`）、9 车道 `(lane, scope_key)` 活跃租约、语义归一化命令去重缓存、破坏性操作互斥锁、首击复现独占、`Overwatch` 升级与 6 Bug 修复。
  4. MCP `Setpgid` + 按题隔离 + `searchTool` 排序；SQLite WAL 读池 + `DeadWays` 缓存；`scope_dial` 聚合。
  5. **4 题破题增强**：`catalog.yaml` 补齐 CVE-2025-55182 Flight multipart 协议要点、`b-02` POST 上传/隧道/SSH 优先与企业弱口令、`a-03` 深度路由枚举与盲 Flask Session 矩阵、`f2-05` `-O2` 死代码消除与离线变换搜索指引；`config.yaml` 填入白名单 `["c-03", "b-02", "a-03", "f2-05"]` 与 `exit_when_done: true`。
- **验收**：调度单测验证“无竞争者切片到期 0 次 `Release`/`Start`”；`reset` 后目标未就绪不规划不升级；多干员同题 `(lane, scope_key)` 冲突被拦截；等价 `curl` 探测命中 `[DEDUP]`。

### Phase 2 — 讨论室点对点协作与 `HQ Broadcast`
- **改动范围**：`internal/board/{chat,board,v2}.go`、`internal/operators/{chat,rebuttal,prompts,runner,departure}.go`、`internal/commander/{chair,commander,council,plan}.go`、`internal/evolution/memory.go`、`internal/console/control.go`。
- **核心交付**：
  1. 统一 `ResolveMessageRef`（`channel#seq` / `#seq` / `seq` / `msg_...`）、修正 `chat_send` schema（含 `reply`）与 `chat_read` `channel` 参数、修复 `UnreadFor` 排序与截断后 `MarkOperatorRead`。
  2. `@mention` + 分级 `inboxFor` + 区分正常回复与 `REBUTTAL` + `STARTING:` 降噪 + 实时共享与 `council` 摘要上墙。
  3. `peerGrace` 提至 `150–180s`（可配/turn-aware）、Commander 兜底不置 `answered`、`planRequest` 读取最近讨论。
  4. 激活 `global`（允许 `reply`、接线 `RelayOf` + `MsgSystem` 自动播报解出技法与基建告警）、`POST /api/control/say` 透传 `channel`。
  5. 接线 `PeerReplyCount`（≤3/父、深度 ≤3）、独立 `maxReplies`/`maxHelp`/`maxGlobalNotes`、纯 ack 过滤、分桶 inbox `≤ 10,000` runes。
- **验收**：多干员集成测试验证干员间 `@mention` + `channel#seq` 互回成功率、Commander 不提前抢答、超过 3 条回复被硬拦截、解题后 `global` 收到脱敏播报且 inbox 不超预算。

### Milestone M1 — 白名单 4 题实战验证
- 构建 Linux 二进制并重启容器（复用 `challenge_allowlist: ["c-03", "b-02", "a-03", "f2-05"]`），确认观测指标：
  - **`c-03`**：在首轮/次轮通过 CVE-2025-55182 multipart Flight 拿下 flag。
  - **`b-02`**：无盲目 reset、建立 POST 上传/隧道、优先 SSH 攻破 file-server 获取 `credentials.zip` 冲刺 `6/6`。
  - **`a-03` / `f2-05`**：跑完深度路由/盲 Session 矩阵与 `-O2` 离线变换搜索；若确为靶场/编译缺陷，在 `8→4→2` 缩容与 `plateau` 护栏下及时止损（不再烧掉 1 亿+ Token），并输出明确证据。
  - **稳定性**：单题容器无竞争重启次数降至 **`0`**；`fork/EAGAIN` 为 **`0`**；`8765` 访问拦截/零泄露；干员间有效回复率较 `0.56%` 显著提升；`global` 出现有效自动播报。

### Phase 3 — 后端控制台 API、历史运行、双粒度遥测、翻译与 Model 热重载
- **改动范围**：`internal/board/{v2,graph,runs,translations}.go`、`internal/console/{console,api,control,password,models,translate,history}.go`、`internal/config/{config,models_store}.go`、`internal/llm/{router,openai_compat}.go`、`internal/app/{app,control,pentest_report}.go`。
- **核心交付**：
  1. `runs` 表与 `run_id` 迁移 + `DataDir/history/*.db` 只读归档发现；`GET /api/runs`、`GET /api/runs/{id}/telemetry`、`GET /api/runs/{id}/rooms`、`GET /api/runs/{id}/rooms/{channel}`。
  2. `GET /api/telemetry`（含 5 处 `v2.go` 数据修复 + **每题 & 每 Flag 增量明细** + 工具分布/燃烧率/效率）与 `report.md` 双口径统计。
  3. `GET /api/challenges/{id}/graph?reads=0&calls=0`（真分题 SQL + 多 flag 拆卡 + 非 `null` 切片）与 `GET /api/operators/{id}/calls` 懒加载。
  4. `GET /api/allowlist` + `POST /api/control/allowlist`。
  5. `POST /api/rooms/translate`（SQLite 缓存 + `fast` tier 批量 JSON 翻译 + 并发去重 + 不计入单题预算 + 优雅降级）。
  6. `GET/POST/PUT/DELETE /api/models` + `POST /api/models/{id}/test` + `Router` 并发安全热重载 + `yaml.Node`/只读回退持久化 + 密钥隔离与 `DenyHosts` 联动。
- **验收**：`go test -race ./internal/console/... ./internal/llm/... ./internal/config/... ./internal/board/...` 全绿；验证 `/api/models` 绝不返回明文 key、拒绝 `BENCHMARK_TOKEN` 作为 `api_key_env`、热重载并发无竞态、旧禁测路径仍返回 404/405、历史运行与每 Flag 遥测增量准确、翻译缓存命中且不写单题 `token_ledger`。

### Phase 4 — `BLACKLANCE` 前端高级感重构与链路图重写
- **改动范围**：`internal/console/web/{index.html,style.css,app.js,pages.js,detail.js,graph.js,range.js,gate.js}`（及新增 `telemetry.js`/`models.js`，同步注册至 `console.go` 与测试白名单）、`internal/console/*_test.go`。
- **核心交付**：
  1. `BLACKLANCE`（黑矛）暗色精密战术设计系统与完整术语升级。
  2. 修复全部已知 UI/CSS/JS Bug（`uptime`、`toast`、直刷权限、重复请求、`.bar-track`、`.step.open`、无破坏轮询）。
  3. 作战链路图重写（无全局 ID、下拉搜索选题、DAG+去环+Sugiyama 降交叉+泳道+聚类+缩放平移+小地图+筛选+懒加载调用+默认隐藏 `read` 边）。
  4. 讨论室统一线程组件、最大缩进封顶、频道切换、快速回复、**历史运行切换**与 **`EN | 中文` 翻译切换按钮**（含单条查看原文）。
  5. 独立遥测页（`#telemetry`：运行选择器、历史运行对比表、KPI/趋势图/Tier 与工具分布、可展开**每题→每 Flag** 明细表）、白名单编辑面板与 Model 配置页（`#models` 或 `#settings`）。
- **验收**：全套 `internal/console/*_page_test.go`、`console_test.go`、`password_test.go` 及无头 Chrome `room_width_test.go`（若环境有 Chrome）全部通过；在 `run3.db` 历史数据（63 题、3,965 条 links）下验证首屏、遥测、历史讨论与单题链路图加载 `< 500ms`、交互流畅、暗色/浅色视觉一致、2.5s 轮询不打断输入与阅读。
