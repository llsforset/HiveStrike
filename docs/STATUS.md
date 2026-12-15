# HiveStrike 当前进度与下一步

更新日期：2026-12-15（已经用真实模型对着真实的 TSecBench 平台跑过一次，没有解出；它暴露的问题已修好，预算也放宽了。剩下的按顺序记在「没做完的事」里，第一件是用修好的引擎再打一次。最后一次全量测试带竞态检测通过是 12-15：22 个有测试的包，537 个测试）

设计契约以 `docs/plans/00-MASTER-PLAN.md` 第 6 节为准，其中 6.8 节是 2026-12-10 实现时新增的部分，6.9 节是 2026-12-11 新增的部分（蜂后的模型编排、记录之间的关系、讨论室、管理页面），6.10 节是靶场层（一个引擎，多个靶场），6.11 节是工蜂的自主权与讨论机制。本文只记录仓库里已经落地、已经验证、以及还没做完的部分。接手的人先读下一节。

## 交接须知（给下一个接手的人）

- **代码都在分支 `feat/multi-range` 的提交里（设计文档那一次之后约 30 次，全在本地），没有推送到任何远端。** 提交是每一批改动做完、测试通过之后打的存档，分支还没有合并到 `main`。动手之前先 `git status` 看一眼有没有未提交的东西。
- **这一轮（2026-12-12 到 12-14）的顺序和原计划不同。** 原计划是：靶场层 → 磁盘将满时清理 → 渗透测试模式（`manual`）→ 文档和镜像。做到靶场层之后，另一会话转来了用户已同意的《工蜂自主权与讨论机制提案》，并说明「先把这些改动做完，再去修现在没有修的 bug」，所以先做了提案（总方案 6.11），文档排在其后。`manual` 靶场（渗透测试）、禁止的手法、渗透报告和管理页面的口令在 2026-12-15 做完（总方案 6.12）。
- **用真实模型对着真实的 TSecBench 平台跑过一次（2026-12-15，题目 `a-05`，19 分 38 秒），没有解出，没有拿到 Flag。** 这次运行暴露了引擎一侧的几个问题，都已修好（见「2026-12-15 第一次真实运行」）。所以「引擎能对着真实平台跑通」是有证据的，「真实模型能解出题」还没有证据：所有解出题的记录都来自内置的脚本模型。提案里的「批次 0」（真实模型跑一遍拿基线）做了一半：有了一次的 token 和时间，还没有解出的记录。
- **文档和代码是对齐的，留有 20 处节选**（怎么核对的见「文档和代码的对应」）。之后改到哪个函数，就把 `docs/plans/` 里对应的代码块换成新的源码，契约写进总方案第 6 节。
- **镜像没有重建。** `hivestrike:dev`（arm64，`9332ba3849bb`）和 `hivestrike:dev-amd64`（`a48203085ef3`）都是 2026-12-10 构建的，里面没有管理页面、靶场层和这一轮的任何改动；用户原来的镜像保留为 `hivestrike:before-2026-12-10`。重建之前，要从源码构建才能用这些。
- **管理页面怎么打开**：`hivestrike -mode ui`（默认 `127.0.0.1:8080`，可用 `-ui-listen` 改端口；没有口令时监听地址固定是回环地址，别的机器打不开）。要从别的机器打开，把口令放进一个环境变量，再用 `-ui-listen 0.0.0.0:8080 -ui-password-env <变量名>`：每一次读取和每一个操作都要带口令，口令随请求原样发送，所以只在可信的网络或隧道里这样用（总方案 6.12）。比赛用默认的 `-mode ctf`，不开任何监听。彩排时想看页面：`bin/hivestrike -local -scripted -mode ui -tick 300ms -duration 2m`（先 `go build -o bin/hivestrike ./cmd/hivestrike`）。
- **动手前的备份**：`/Users/lensen/Desktop/project/.hivestrike-snapshot-2026-12-11-pre-ui/`（12-11 那一轮之前的代码，不含 `.git`）。
- **`/tmp` 下的临时目录重启会清空**：改造前的代码快照 `/tmp/hivestrike-baseline-2026-12-10/`、这一轮的截图脚本和输出 `/tmp/hive-shots/`、带页面的彩排目录 `/tmp/hive-page-run/`。

## 结论

引擎能在三类靶场上跑同一套蜂群：内置靶场（不需要密钥，脚本模型约 3 秒解完 7 道题）、会启动和关闭靶标的靶场（TSecBench，引擎经一个协调器和它对话）、以及渗透测试（`manual`：靶标是运营者自己的，没有 Flag，完成与否由范围文件里的目标说了算）。蜂后定方向，工蜂有较大的自主权：自己挑线索、请蜂后加派、投票、反驳、发悬赏；这些每一条都有开关，全关掉时彩排仍然 7 题全解。

还有三个缺口：

1. **还没有用真实模型解出过任何一道题。** 2026-12-15 用真实模型对着真实的 TSecBench 平台跑过一次（题目 `a-05`，见「2026-12-15 第一次真实运行」），没有解出。那次运行里引擎一侧的问题（靶标没启动就派蜂、回答被截断后蜂就结束、计划被截断）都已修好，修好之后还没有再跑。所有「能解出题」的证据仍然来自内置的脚本模型，它证明的是引擎这一侧（调度、围栏、落盘、门禁、提交、续跑、靶场层的协调）没有断点，证明不了真实模型的解题能力。TSecBench 接口的字段已经对着真实平台走过一遍：读题目列表、启动和关闭靶标、读题目进度都得到了预期的回答；提交 Flag 这一条还没有被真实调用过（那次运行没有拿到 Flag）。**`manual` 靶场也没有用真实模型从头跑过一次**：脚本模型不会在它上面跑，它的测试是引擎装配和黑板上的目标规则。
2. **镜像重建之后还没有在原生 amd64 机器上构建过**（见「没做完的事」）。
3. **`manual` 靶场的禁止手法是尽力而为**：只读工具调用里的 `command` 字段，模型换个写法就看不到（总方案 6.12）。

## 三条命令

不需要密钥的彩排，7 题全解。每次都从空黑板开始，数据目录写在日志第一行；要在一块黑板上续跑就加 `-data`：

```bash
go build -o bin/hivestrike ./cmd/hivestrike
bin/hivestrike -local -scripted -tick 300ms -duration 60s -until-solved -report /tmp/report.md
```

配置和装配的检查，不调模型：

```bash
bin/hivestrike -config config.yaml -check        # 退出码 0 可用，2 配置有错
bin/hivestrike -config config.yaml -target tsecbench -check
```

带生命周期的靶场上，`-check` 还会读一次靶场的列表（不启动、不关闭任何靶标），打印一行 `range answers: N challenges, N complete, N of N flags taken | targets running N of N slots`；令牌不对、任务已结束时以 2 退出，看门狗不会拿同一个令牌把它重启回来。

`-check` 是看一眼，不是一次运行。它会像启动时一样建好数据目录和黑板（`hivestrike.db`、`artifacts/`、`workspaces/`），但不会做一次运行结束时做的事：不取报告、不写报告。在 `manual` 靶场上，上一次运行写下的 `pentest-report.md` 在检查之后原样还在。（2026-12-15 之前，检查是按「运行结束」收尾的，会把上一次运行的报告换成一份「0 个目标、0 条发现」的空报告。）

腾讯 TSecBench 靶场（托管运行，全程无人干预）：

```bash
# 1. config.yaml 里写 target: tsecbench，填 benchmark_base_url；task_deadline 默认 6h
# 2. 令牌走环境变量，不写进挂载进容器的文件（原因见「镜像」一节）
docker run --rm -e BENCHMARK_TOKEN=... -e DEEPSEEK_API_KEY=... \
  -v "$PWD/config.yaml:/app/config.yaml:ro" -v hivestrike-data:/data \
  hivestrike:dev -config /app/config.yaml -report /data/report.md
```

上面用到的镜像是重建之后的；现在本机上的两个镜像都没有靶场层，这个命令要等镜像重建（见「没做完的事」）。

## 这次改造改了什么

对比的是改造前的快照，不含文档：51 个文件修改、33 个新增、没有删除，+14435 / −782 行；测试从 28 个增加到 117 个。按位置：

| 位置 | 文件 | 改了什么 |
|---|---|---|
| `internal/app` | 3 个新文件 | 装配、主循环、收尾、运行报告（`Wire`、`Run`、`Finish`、`Report`）。靶标地址三种写法的解析（`endpointHosts`）；平台和模型网关的主机对蜂硬拒绝（`credentialHosts`）；把配置和数据库改成仅引擎可读，并检查 `bee` 用户是否读得到（`sealCredentials`、`CredentialLeaks`）；围栏拒收落库。`app_test.go` 是整台引擎的脚本彩排和消融矩阵。 |
| `internal/testbed`、`bench/targets`、`internal/scripted` | 20 个新文件 | 本地靶场：7 个赛道的靶标（Python 标准库，`go:embed`，Flag 经 stdin 传给靶标）、平台替身、进程内的脚本模型（OpenAI 兼容）。不需要密钥就能把整台引擎跑一遍。 |
| `internal/config` | 2 改 1 新 | `ModelProfile` 加 `enable_thinking`、`stream_usage`；`Config` 加 `bee_user`、`mcp_dir`、`auto_submit_flags`、`arena_sync_interval`、`tick_interval`。`Load` 不再建目录；新增 `Validate`、`Warnings`、`ThinkingOff`。`example_test.go` 逐块校验配置示例。 |
| `internal/board` | 2 改 1 新 | `UpsertChallenge` 在题面没变时不写库、不升版本号；`RenderCompactBoard` 按题名查同族记忆。运行计量：`LedgerFloor`、`TokenTotalsAfter`、`ChallengeTokensAfter`、`BeeTokenTotal`。新增 `guard_events` 表、`RecordGuardEvent`、`GuardEventCounts`，以及给报告用的 `ListArtifacts`、`ListFacts`、`Counts`、`CountDeadEnds`、`CountFlagLedger`。 |
| `internal/firewall` | 5 改 | 命令围栏重写：主机名只在明确的上下文里才算主机，清代理的规则原来永远匹配不到，`/8`、`/16` 网段按规则解析。`SetCredentialIsolation`。`Scope` 新增 `ProtectPaths`、`OnDeny`，放行判定统一在解析之后（`prepare`、`allowDialLocked`），加了 DNS 缓存，硬拒绝加上 `100.100.100.200` 和 `fe80::/10`。 |
| `internal/llm` | 3 改 | 请求带上 `enable_thinking` 和 `stream_options`；SSE 解析重写（`sseState.feed`）；一次调用的上限从 180 秒改成 10 分钟；`EstimateTokens`。路由：`ErrExhausted`、`LostAnswer`、同档并发满时排队（`waitForCandidate`）、用量估算。 |
| `internal/arena` | 3 改 2 新 | 平台返回 4xx 时错误带状态码和正文（`httpError`），4xx 算对 Flag 的裁决（`judgesTheFlag`）。账本：失败后 20 秒退避，用完额度的行保持 `pending`，启动时 `Recover`，在事务里认领（`claim`）。`counting.go` 统计提交结果。 |
| `internal/rtk` | 3 改 | `WithoutCompression`（消融开关 `rtk` 关掉时只关语义降噪）；回显在命令里的 Flag 不算捕获；文件名清洗；内联脚本和事件处理器的降噪规则。 |
| `internal/runtime` | 3 改 2 新 | 上下文按轮压缩；断了流的请求重发（`complete`）；被截断的回答不执行（`appendTruncated`）；对话记录落盘（`appendMsg`）。`ScopedEnv`（原 `scopedEnv`）、`bashTimeout`。后台进程改成每题一个 `BackgroundRegistry`。`read_file` 跟随符号链接判断路径、二进制文件给提示、标出行号。`exec.go`（新）：模型能操纵的子进程的降权前缀。 |
| `internal/observer` | 2 改 | `Inspect` 分两种环（完全相同的调用、只改数字的调用），翻页类工具不计入后一种；新增 `Stats`。 |
| `internal/validator` | 2 改 | 门禁挪进 `VerifyAndSubmitArtifact`：模型给的 `artifact_id` 不含这面 Flag 时，在本题最近的其它原件里找证据。`VerifyAndSubmitFlag` 是它的薄封装。 |
| `internal/queen` | 3 改 | 侦察蜂只在题目未定级时派出；决策前重读题目行；没有可用模型档位时整条阶梯暂停（`SetHealthProbe`、`Paused`）；`InferTrack` 从题面推断赛道。 |
| `internal/bees` | 3 改 1 新 | 空报告的蜂让下一只等一等（`noteBeeEnd`、`holdingAfterEmptyBee`）；生命数（`RunnerStats`、`Stats`、`WaitIdle`、`CancelAll`、`goRun`，蜂 panic 不拖垮进程）；`applyBeeOutput` 返回写入的行数；最终报告的提取更宽容；侦察蜂定级后的收尾（`afterScout`）。 |
| `internal/mcp` | 2 改 | 子进程环境过滤（`scopedServerEnv`）和独立的 HOME；`RPC` 跳过 stdout 上的非应答行；`DeferredTools` 多一个 `onFlags`。 |
| `internal/arsenal`、`internal/evolution`、`arsenal/` | 7 改 | 弹药库加载时校验、产品别名、不带版本查询、日历版本号；`catalog.yaml` 从 16 条扩到 163 条；`ai_strategies.yaml` 从一组名字扩成 15 套策略正文；`WordlistForChallenge`、`ChallengeEntities`。 |
| `mcp/redteam-mcp` | 2 改 1 新 | 新增 `list_strategies`，`init_campaign` 的每个分支带策略指南。`mcp/run_tests.py` 不依赖 pytest。 |
| `cmd/hivestrike` | 2 改 | `main` 只解析旗标；`-local` 每次新建数据目录；`-check` 遇到凭据泄露以 2 退出。 |
| 根目录 | 6 改 1 新 | `Dockerfile`（交叉编译、`python:3.12-slim-trixie`、离线包按架构挂载、按锁文件安装、两个系统用户、去掉 setuid、构建末尾彩排）；`entrypoint.sh`（退出码 2 不重启）；`Makefile`（14 个目标）；`config.example.yaml`；`requirements.txt`（142 个包带哈希）；`.dockerignore`、`.gitignore`。 |
| `tools/freeze_requirements.py`、`bench/harness.go` | 1 新 1 改 | 生成锁文件的脚本；`hivebench` 里 Observer 那一项的样本换成 8 条只改编号的命令。 |

## 2026-12-11 这一轮改了什么

用户在 2026-12-11 提了三件事：一个管理前端（照 ARTEX 的排版，功能是自己的）、蜂后调用模型来编排、工蜂之间实时讨论；随后又要求把线索图做进前端和数据库，并让工蜂读得到记录之间的关系。相对动手前的备份（`/Users/lensen/Desktop/project/.hivestrike-snapshot-2026-12-11-pre-ui/`），不含文档：17 个文件修改、24 个新增、没有删除；测试从 117 个增加到 173 个。契约写在总方案 6.9。

| 位置 | 文件 | 改了什么 |
|---|---|---|
| `internal/console`（新包） | `console.go`、`api.go`、`control.go`，`web/` 下 6 个文件 | 管理页面，由引擎自己提供（没有口令时只在回环地址上）。总览、题目、线索图、讨论室、日志、运行设置；题目详情里有线索图、每一只工蜂和它的工具调用、记录、讨论室、计划。视图里没有 Flag 和引擎自己存的文件的路径，页面读到的所有文字（日志行也在内）出去之前都把 Flag 换成 `[flag]`。操作接口五个：暂停/恢复蜂后、发提示、重新派蜂、给全体工蜂说一句话；请求必须是同源的 JSON。页面没有构建步骤，也不依赖任何外部资源。 |
| `internal/app` | `console.go`、`control.go`、`control_test.go`（新），`app.go`、`report.go`、`app_test.go` | `-mode ctf`（默认，不开监听）/ `-mode ui`；页面随引擎启动和关闭，端口被占用时运行失败。`operator` 是页面对引擎的手：提示写进题目的房间并落一条人工线索，重新派蜂停掉这道题的蜂，给全体工蜂的话只写进全场讨论室。报告多一项「替绕圈的蜂发出的求助数」。 |
| `cmd/hivestrike` | `main.go` | 旗标 `-mode`、`-ui-listen`、`-ui-password-env`。 |
| `internal/queen` | `plan.go`、`plan_test.go`（新），`queen.go`、`roi.go`、`queen_test.go` | 蜂后的模型编排：模型按题目和黑板上的线索决定派哪些角色、各打哪条线索；计划逐行校验，不合格就退回规则计划。计划落库（`plans`、`plan_roles`），并写进题目的讨论室。运营者的暂停和网关的暂停是两个原因，分开记。 |
| `internal/board` | `links.go`、`chat.go`、`graph.go`、`schema_knowledge.sql`（新），`board.go` | 记录之间的关系（表 `links`）：只记工蜂自己写明的「基于哪几条记录」，引擎不推断。蜂的运行记录（`bee_runs`、`bee_reads`、`bee_calls`）。讨论室（`chat_messages`、`chat_reads`、`help_requests`），同一个房间不留同样的话。线索图由这些表算出来。蜂出发时读的板子里多了「记录之间的关系」和「讨论室」两节，死路一行也带上了自己的编号（`[de_xxx]`）。老的数据库文件在启动时自动补上这些表。 |
| `internal/bees` | `chat.go`、`chat_test.go`（新），`runner.go`、`prompts.go`、`swarm_test.go` | 工蜂的讨论工具 `chat_send` / `chat_read`；每次调模型之前，把房间里没读到的消息交给它。一只蜂一次运行最多发 4 条发现或备注，求助和回答不限；全场讨论室只收对所有题都成立的提示。绕圈的蜂由引擎替它在房间里求助（`askRoomFor`）。报告里写的「基于哪几条记录」（`based_on`）由引擎核对后记成关系，编号不属于这道题的就丢掉并记日志。 |
| `internal/runtime` | `loop.go`、`loop_test.go` | 执行内核在每次调模型之前问一次收件箱（`Inbox`），有的话把消息作为一条用户消息交给蜂，这一轮的工具调用照常执行；每次工具调用之后把这一条记录交给引擎（`OnToolCall`、`ToolCallRecord`），页面上的「工蜂」标签用它，不用去读对话记录。 |
| `internal/scripted` | `scripted.go` | 脚本模型也会回答蜂后的编排问题（每个未解的线索派一只 exploit 蜂，最多三只），所以彩排走的是和真实模型同一条编排、校验、派蜂的路。 |
| `bench` | `runner.go` | 汇总里带上求助数。 |
| `docs/plans` | 六份 | 总方案加 6.9；子计划 01、02、03、05 顶部各加一条本轮说明；子计划 02 里 `observer.go` 的代码块按源码更新。 |

几条有意为之的取舍：

- **线索图上「目标 → 工蜂」只画第一只蜂。** 后来的蜂是读了记录才出发的，画的是「出发时读到」的线。
- **认领关系记在 `bee_runs.claimed`，不靠 `signal_leases`。** 租约在蜂结束时会被清掉，靠它画不出「谁认领了什么」。
- **图比容器宽时，打开时停在右端。** 故事在右端收尾（Flag 和拿到它的那只蜂），左边是它的来龙去脉，往左滚动看。卡片最多缩小到 62%，再窄就滚动，不把字缩到看不清。
- **全场讨论室不让工蜂发求助和发现。** 求助和发现都属于某一道题，留在那道题的房间里，打那道题的蜂才读得到。
- **页面上不能改引擎的配置。** 配置改了要重启才生效，而且配置文件里可能有令牌。运行设置页只放页面自己的设置（深浅色）和引擎此刻的读数。

## 2026-12-12 到 12-14 这一轮改了什么

用户提了两件事。一是让工具既能用于正常的渗透、又能跑腾讯的 TSecBench 靶场，要能托管着全程无人干预地跑，以后还要跑别的靶场（契约在总方案 6.10）。二是一份《工蜂自主权与讨论机制提案》：蜂后定方向，工蜂有较大的自主权，充分讨论，只要达到目的（契约在总方案 6.11）；这份提案是另一个会话转来的，它说用户已过目并同意。相对上一次的进度记录（提交 `16842ad`），不含文档：145 个文件，其中 109 个新增、36 个修改、没有删除，+17353 / −212 行；测试从 173 个增加到 412 个。

| 位置 | 文件 | 改了什么 |
|---|---|---|
| `internal/arena`（靶场层） | `range.go`、`coordinator.go`（新） | 一个接口 `Range`，每个靶场实现它：列题目、启动和关闭靶标、交 Flag、取提示、读运营消息、说明自己有什么（`Capabilities`）。协调器是引擎里**唯一**发出启动和关闭调用的部件：靶场的位置满了时排队，重启后靶场的列表让它找回自己留下的靶标，靶标地址只在一次启动和它的关闭之间属于一道题。靶标被蜂弄坏时重置，每题有限定的次数。靶场的评级成为题目的起始难度。 |
| `internal/arena/tsecbench`（新包） | `client.go`、`calls.go`、`client_bridge.go` | 腾讯 TSecBench 的 HTTP 客户端。五个错误说明靶场的回答是什么性质（没有这个端点、没打通、任务已结束、令牌不对、位置已满），引擎对它们的处理各不相同。字段是按平台文档写的；这一轮结束时还没有对着真实平台跑过（12-15 跑过一次，见「2026-12-15 第一次真实运行」）。 |
| `bench/tsecbench-sim`（新） | 4 个文件 | TSecBench 的替身：一个 HTTP 服务，按同一份文档回答，用来在没有平台时彩排。 |
| `internal/app` | `range.go`、`hint.go`、`deadline.go`、`stuck.go`、`console_range.go`（新），`app.go` | `-target` 选择靶场；`-check` 读一次靶场的列表。计分任务有截止时间，到点前停下来。提示默认是「最后手段」：四条都满足才取（任务过去三分之二、这道题一面 Flag 都没拿到、没取过提示、别的题解出过）。一拍卡住太久，引擎自己退出，由看门狗重启。一题多面 Flag 的靶场上，一面 Flag 不再把题目写成已解出。错交会扣分的靶场上，捕获路径默认关闭，只提交蜂自己交的。 |
| `internal/runtime` | `children.go`、`limits.go`（新），`bg.go`、`tool.go` | 引擎启动时结束上一次运行留下的子进程；模型写出的每条命令在限额下运行（内存、进程数、文件大小、处理器时间，`bee_limits`）。 |
| `internal/board` | 12 个新文件（10 个 Go、2 个建表文件），`board.go`、`graph.go` | 线索的尝试记录（`signal_attempts`）；投票（`record_votes`）；反驳（`rebuttals`）；难度已下调的记录（`difficulty_lowered`）；求蜂、悬赏、未核实的结论、没回应的求助和没了的争议的查询。 |
| `internal/bees` | 9 个新文件，`runner.go`、`registry.go`、`prompts.go` | 工蜂的新工具：`board_read`、`claim_lead`、`request_bee`、`record_vote`。工蜂读过的记录上长出新东西时，收件箱告诉它一次。一只蜂无论怎么离开，它持有的线索都会被结算（`settleLead`）。最终报告里可以写反驳和悬赏。 |
| `internal/queen` | `difficulty.go`（新）、`plan.go`、`queen.go` | 规则计划可以只写方向不点名线索；给求蜂加一行；派一只蜂去核实别人的结论；没被认领的悬赏是候选方向；规划前读到投票、没回应的求助和没了的争议；难度按进展修正，每份计划的蜂数跟着难度走。 |
| `internal/console` | `range.go`、`web/range.js`（新），`console.go`、`api.go`，页面文件 6 个 | 总览多一张靶场卡片（`/api/range`）；线索写着被试过几次和票数；悬赏写明要哪种蜂；求蜂和核实结论在计划页有标记；运行设置页列出开关。修了四个缺陷：难度被反复下调、蜂后的答复不算已回应、线索图侧栏在页面重绘时跳回 Flag、计划的关系表在窄屏上撑破。 |
| `internal/config` | `ranges.go`、`bee_limits.go`（新） | `target`、`task_deadline`、`stuck_after`、`benchmark_base_url` / `benchmark_token`、`tsecbench.hints` / `resets_per_challenge`、`manual.*`、`bee_limits`、`max_notes`。 |

这一轮里有意为之的取舍：

- **提示默认只在最后手段时取。** 平台没说一面提示扣多少分，取了才知道。一道题都没解出时不取：那时缺的多半不是提示里的那样东西。
- **错交的 Flag 当作扣分处理。** 用户说「就当做会扣分处理先」。所以靶场拒绝过的 Flag 永不再发，捕获路径在这类靶场上默认关闭。
- **需要靶标之外东西的题（比如要交一份报告）当作不存在。** 用户这样说。引擎只处理「在靶标上拿 Flag」这一种题。
- **`manual`（渗透测试）的一个目标算不算达成。** 核实开着时，要另一只工蜂检查过才算；检查无论查到了什么都算一次检查——黑板不知道检查说的是「成立」还是「不成立」。所以一只蜂检查后认为目标没有达成，这个目标照样算达成。这是核实所能说的事情的限制，对黑板上的每一条结论都一样，没有为了目标放宽它。没有写目标的靶标永远不会因此算完成。
- **被禁的手法是尽力而为，不是硬保证。** 用户选的是「提示词 + 观察器拦截」。
- **渗透报告的模板是固定的**（用户说「你自己先固定一个」）：每个目标写「已报告」「已检查」两栏，并写明检查查到了什么没有被记下来。

## 2026-12-15 第一次真实运行，和它带来的修复

用户给了一个网关和一把密钥（只允许用其中一个模型）、一个 TSecBench 计分任务的地址和令牌，要求这些都做成可配置的（走配置文件和环境变量）、拿其中一道题真跑一遍、输出解题细节。密钥和令牌只在环境变量里，不进仓库里的任何文件；运行的配置放在仓库之外（`/tmp/hive-real/config.yaml`，权限 0600，里面没有密钥）。靶标在 VPN 后面，用 OpenVPN 连（配置文件里带密钥，内容不打印）。

**这次运行本身（14:35:03 → 14:54:41，共 19 分 38 秒，题目 `a-05`，没有解出）：** 6 只蜂，1,872,887 个 token，没有拿到 Flag，向平台提交 0 次。平台上的记录是 `a-05` 已停止、Flag 0 / 1。

- 两只侦察蜂各跑了 8 个回合，是在靶标启动**之前**派出去的，拿到的 `Targets:` 是空的。它们把回合花在引擎自己的机器上找靶标，没有碰到过目标。
- 第 3、4 只蜂（突击蜂）到达了靶标：PHP 7.4.33 / Apache 2.4.54，测试账号 `employee / employee123`，`download.php?id=` 上有一处路径穿越能读站点源码，管理员账号 `admin / admin123`。它们找了 Flag 文件，没有找到。
- 第 6 只蜂（漏洞利用蜂）在网关的 400 上结束：上一段回答被 `max_tokens` 截断，截断的工具调用留在了对话历史里，网关拒绝带它的每一次请求。
- 蜂后的计划是按固定规则分工的：模型的回答在 900 个 token 处被截断。
- 第 5 只蜂（漏洞利用蜂）跑了 27 个回合，是被用户叫停的。

**这次运行暴露的问题，和它们现在的状态：**

| 问题 | 修法 | 怎么证明的 |
|---|---|---|
| **靶标没启动就派蜂**（`Targets:` 为空）。在会启动靶标的靶场上，题目只有等靶标运行起来才有地址；蜂后派侦察蜂时没有经过「启动靶标」这一步。 | 两层：蜂后让侦察蜂也先经过「启动靶标」（`Queen.SetStartsTargets`）；派出函数在靶标没运行时自己拒绝派蜂（`SwarmRunner.SetStartsTargets`），同一条题只写一次日志，并写明要先做什么。 | `internal/queen/prepare_test.go` 两个测试、`internal/bees/e2e_test.go` 一个测试，修复前都失败（派出了没有靶标的蜂）。整台引擎对着一个会启动靶标的彩排靶场跑：7 题全解，每只蜂都在它的靶标启动之后派出。 |
| **回答被截断后蜂就结束**（网关 400）。被截断的那段回答留在对话历史里，里面的工具调用参数不是完整的 JSON，网关拒绝之后的所有请求。 | 被截断的回答不进入对话历史，只告诉模型「上一段被截断了，说少一点」。 | `internal/runtime/runtime_hardening_test.go`：一个会检查参数的假网关，复现了那次运行的原话。 |
| **蜂后的计划被截断**（上限 900 个 token，思考也算在内）。 | 默认 8192，可配置（`plan_max_tokens`）；被截断时如实写明原因。 | `internal/queen/plan_test.go` 两个测试。 |
| **模型调用失败没有任何记录。** 那次运行里 `fast` 档在 14:49 进入了两分钟冷却，原因查不出来。 | 每次失败的调用和每次冷却都写一行日志（模型、蜂、档位、网关的原话）。 | `internal/llm/router_test.go` 一个测试，修复前失败。 |
| **报告里的「自动提交」写的是配置文件，不是这次运行实际用的。** | 读派出函数实际使用的开关。 | `internal/app/range_rehearsal_test.go` 一个测试，修复前失败。 |

没有查清的一件事：**那次运行里 `fast` 档为什么在 14:49 冷却。** 已经排除「回答被截断」和「一次 400」（一次 400 不会让一个 profile 冷却）；当时失败的调用没有记录，所以从已有的数据里找不到答案。路由器「只看 `fast` 档有没有可用」是有意的正确设计，没有改。下一次运行如果再出现，新的日志会写出原因。

**按用户的话没有改的两件事**：一是工蜂会读引擎自己机器上的文件（用户选择只做最小的拦截）；二是后面的蜂会重复黑板上已经记下的死路、方向不变。后者要等模型能参与计划之后再看。

**预算放宽（用户的话：工蜂的 token 限制也提高一些，预算不要限制得那么死，蜂后的预算也提高）。** 那次运行的记录说明了限制在哪里：突击蜂在 28 个回合处因回合数用完而结束，当时还在往下做；漏洞利用蜂跑了 27 个回合、7 分 50 秒，时间还宽裕。所以真正的限制是回合数和时间，不是 token。原来这些数写死在代码里，现在做成三个配置项，默认值都放宽了：

| 配置项 | 原来 | 现在的默认值 | 含义 |
|---|---|---|---|
| `bee_budget_scale` | 1（写死） | 2 | 每只工蜂的回合数和时间上限是它角色的基准乘以这个数。侦察蜂 8 回合 / 2 分钟 → 16 回合 / 4 分钟；突击蜂 28 回合 / 9 分钟 → 56 回合 / 18 分钟；漏洞利用蜂 36 回合 / 12 分钟 → 72 回合 / 24 分钟。 |
| `challenge_budget` | 30 分钟（写死） | 60 分钟 | 一道题总共能做多久（只算有工蜂在跑的时间），做满后搁置。阶梯按原来的比例分这段时间。 |
| `plan_timeout` | 40 秒（写死） | 180 秒 | 向模型要一份计划最多等多久。实测这个模型开了思考时约每秒 100 个 token，16384 个 token 要两分多钟，40 秒不够。 |

工蜂的 token 上限本来就是每个模型档位的 `max_tokens`（那次运行里是 16384）。线索的租约时长跟着工蜂的预算走，总比最长的一只蜂多一分钟，所以租约不会在蜂还在干活时到期。每只蜂出发时，日志写下它拿到的回合数和时间上限；引擎启动时写一行这次运行的各项预算。


## 文档和代码的对应（2026-12-10 晚补做）

**起因。** 用户问「你改动的地方，文档对应改了吗」。核对下来的答案是：总方案第 6 节和本文改了，五份子计划只在顶部加了一段说明，正文里的代码块没改。改造前，子计划的代码块和代码几乎逐字一致（按结构体字段和函数签名比对只有 7 处差异）；改造后有 28 处对不上，97 处声明停在旧代码，实现时新增的声明计划里一个都没有。

**现在。**

| 核对项 | 结果 |
|---|---|
| 停在旧代码的声明 | 99 处已同步：97 处在代码块里，2 处是示例测试 |
| 实现时新增的声明（`internal/app`、`internal/testbed`、`internal/scripted`、`bench` 之外） | 174 个，161 个已收进对应的代码块，逐字取自源文件；13 个没收进去，名字列在子计划 01、03 的顶部 |
| 没受影响的声明 | 176 处逐字未变 |
| 新文件 | `internal/runtime/exec.go`、`internal/arena/counting.go` 整个进了计划；`cmd/hivestrike/main.go`、`entrypoint.sh`、`Dockerfile` 在子计划 05 里就是现在的文件 |
| 非 Go 的代码块 | 建表 SQL、`Makefile`、弹药库模板、`redteam-mcp` 的草图已同步 |
| 示例测试 | 计划里 15 段示例测试就是真实测试文件的原文，逐段放进仓库副本对应的包里编译并运行，全部通过 |
| 语法 | 52 个 Go 代码块全部能解析；`entrypoint.sh` 代码块过 `bash -n`；YAML 代码块能解析 |

**做法。** 三方合并：基线代码、当前代码、计划里的代码块。计划块和基线代码逐字相同的，换成当前代码；计划块是带中文说明的草图的，只把「基线 → 当前」的差异套上去，冲突一律取当前代码、保留计划自己的注释。声明用 `go/parser` 切分。追加的新增声明放在各块末尾的「2026-12-10 实现时新增」标题下。这次用的脚本在 `/tmp/hive-docaudit/`，重启会没有。

**有意没有同步的：**

- `gdb-mcp`、`ast-audit-mcp` 的 Python 代码块是设计草图，改造前就和代码不逐行一致；这两个服务这次没有改。
- `internal/app/app.go` 在子计划 05 里是节选；`internal/testbed`、`internal/scripted`、`bench/targets` 没有写进计划，只在子计划 05 顶部和总方案 6.8 里说明。
- 改造时新增的 89 个测试没有写进计划。
- 总方案第 1 到 5 节的正文没有逐句复核，只改了和权限分离有关的两处（凭据层那一条、技术栈那两行）。

**2026-12-14 的核对。** 做法：把五份子计划代码块里的每个函数，和源码里同名函数的正文逐行比（不看注释和空行）。结果分三类：

- **签名**：五份子计划的代码块里有 197 个函数。196 个在源码里有同名、同参数、同返回值的声明。剩下 1 个是子计划 02 里的一段示例测试 `TestObserverDetectsLoopAndEscalatesToKill`：仓库里没有这个名字的测试（observer 包里的测试是别的名字），这段示例测试过时了，**没有改**。
- **正文和源码不逐行一致**：核对前 30 个函数。这一轮改过的 15 个（`launchBee`、`claimNext`、`SpawnForStage`、`Tick`、`Paused`、`SelectRoleForSignal`、`BeeOutput`、`ApplyBeeOutput`、`queen.New`、`Wire`、`Run`、`SyncChallenges`、`App.Tick`、`Finish`，以及黑板的 `ListChallenges`、`GetChallenge`、`SetStatus`、`bumpVersion`）已换成源码的正文。
- **剩下 20 个**各差 1 到 3 行：`Board.Open`、`RenderCompactBoard`、`Scope` 的四个方法、`NewRouter`、`Router.Complete`、`HTTPClient.doJSON`、`BashTool.Execute`、三个工具的 `Def`、`bgStart` / `bgStop`、`StdioClient.RPC`、弹药库的三个函数。它们是计划里带中文说明的节选，或者把长字符串折了行，以源文件为准。核对用的脚本在 `/tmp/hive-doc*.py`，重启会没有。

这一轮新增的声明（靶场层、工蜂的自主权）没有逐字收进代码块，按子计划 01 和 03 顶部 2026-12-14 的说明列出，契约在总方案 6.10 和 6.11。

## 已经完成

| 计划 | 内容 | 怎么验证的 |
|---|---|---|
| Plan 01 | 黑板、围栏、模型路由、Flag 账本 | `go test ./internal/board ./internal/firewall ./internal/llm ./internal/arena` |
| Plan 02 | RTK、执行内核、Observer、Flag 门禁 | `go test ./internal/rtk ./internal/runtime ./internal/observer ./internal/validator` |
| Plan 03 | 蜂后、六类工蜂、MCP 桥 | `go test ./internal/queen ./internal/bees ./internal/mcp` |
| Plan 04 | 三个 MCP 服务、弹药库、策略库、跨题记忆 | Go 测试，`make py-test` |
| Plan 05 | 装配与命令行、看门狗、双架构镜像 | `go test ./internal/app ./cmd/hivestrike`，镜像构建末尾的彩排 |
| 管理页面（总方案 6.9） | 页面、读接口、五个操作、Flag 不出页面 | `go test ./internal/console ./internal/app ./internal/bees`，无头 Chrome 里打开各个页面 |
| 靶场层（总方案 6.10） | 一个接口、协调器、TSecBench 客户端、提示规则、截止时间、卡住自退、命令限额 | `go test -race ./internal/arena/... ./internal/app ./internal/runtime`；在 TSecBench 替身上的彩排（启动靶标、关闭靶标、重置靶标、到点停下）。这一轮结束时还没有对着真实平台跑过（12-15 跑过一次，见「2026-12-15 第一次真实运行」）。 |
| 工蜂的自主权与讨论（总方案 6.11） | 十个开关和它们的规则 | 每条规则各有单元测试；提案的开关全开和全关各彩排一遍，都是 7 题全解 |

## 验证记录（2026-12-10）

| 检查 | 命令 | 结果 |
|---|---|---|
| 格式与静态检查 | `gofmt -l .`、`go vet ./...` | 无输出，通过 |
| 全量测试，带竞态检测 | `go test -race -count=1 ./...` | 19 个有测试的包全部通过（20:46 重跑） |
| MCP 服务测试 | `python3 mcp/run_tests.py` | 4 项通过 |
| 真实命令行彩排 | `hivestrike -local -scripted -tick 300ms -duration 60s -until-solved` | 2 秒，7 题全解，7 面 Flag 被接受，0 面被拒，15 只蜂，命令围栏拒收 7 次 |
| 每个消融开关单独关掉 | `TestScriptedRehearsalWithEachSwitchOff` | 5 种配置各 7 题全解 |
| 并发全部压到 1 | `TestScriptedRehearsalWithTightLimits` | 7 题全解 |
| 只走模型自己的 `submit_flag` | `TestScriptedRehearsalWithTheModelsOwnSubmitCall` | 7 题全解 |
| 同一块黑板重启 | `TestSecondRunOnTheSameBoardResubmitsNothing` | 不重发任何 Flag，不花 token |
| 连续两次彩排 | `TestEachRehearsalStartsFromAnEmptyBoard`，真实二进制 | 两次都从头解出 7 题，不会被上一次的黑板 |
| 运行中 `SIGTERM` | 真实二进制，彩排开始 4 秒后发信号 | 同一秒内退出，退出码 0，报告落盘，黑板保留 |
| arm64 镜像 | `make image` | 构建成功，4.78GB，构建末尾的镜像内彩排通过 |
| arm64 容器彩排 | `make rehearsal`，最终镜像连续 5 次（定稿前另跑过 8 次） | 每次 1 到 3 秒，7 题全解，7 面 Flag 被接受、0 面被拒，14 只蜂，每次完全一致 |
| amd64 镜像 | `make image-amd64`（本机模拟 amd64） | 构建成功，4.79GB，镜像内彩排通过；容器里连续 4 次 7 题全解，0 面被拒，每次 3 到 4 秒（第一次 16 秒，含首次解包） |
| 镜像内权限 | 进入镜像检查 | 没有任何 setuid/setgid 位；`bee` 读不到 `/app/config.yaml` |
| 镜像内依赖 | `pip check`、与 `requirements.txt` 逐行比对 | 没有冲突，142 个包的版本与锁文件完全一致 |
| 镜像内浏览器 | 以 `bee` 用户启动无头 Chromium | 启动成功，能读标题、正文和链接 |
| 配置检查 | 真实二进制与两个镜像里各跑 `-check` | 没配模型、或平台令牌写在 bee 读得到的文件里：退出码 2；其余退出码 0 |
| 计划里的代码块 | 逐声明三方核对（基线代码、当前代码、计划） | 五份子计划 0 处停在旧代码 |
| 计划里的示例测试 | 15 段逐段放进仓库副本对应的包里编译并运行 | 15 段全部通过 |
| 计划里的代码能解析 | Go 解析器解析 52 个 Go 代码块，`bash -n`，YAML 解析 | 全部通过 |

2026-12-11 这一轮：

| 检查 | 命令 | 结果 |
|---|---|---|
| 格式与静态检查 | `gofmt -l cmd internal bench`、`go vet ./...` | 无输出，通过 |
| 全量测试，带竞态检测 | `go test -race -count=1 ./...` | 20 个有测试的包全部通过（新增 `internal/console`）；共 173 个测试 |
| 彩排（默认的 ctf 模式） | 真实二进制 `-local -scripted -tick 300ms -duration 60s -until-solved`，连跑 7 次 | 每次 7 题全解、17 只蜂、7 面 Flag 被接受、0 面被平台拒收，命令围栏拒收 7 次。token 在 53,730 到 56,250 之间。**比这一轮之前多约四分之一**（动手前的引擎连跑 6 次：42,690 到 43,530）：每只蜂出发时读的板子多了两节，蜂后多了一次编排调用 |
| 带管理页面的彩排 | 真实二进制 `-local -scripted -mode ui -ui-listen 127.0.0.1:8765` | 7 题全解；页面逐页核对，见下面「管理页面逐页核对」 |
| Flag 不出页面 | `internal/console` 的 4 个测试，加上对运行中引擎的扫描 | 视图里没有 Flag；黑板登记过的 Flag、默认形状的 Flag、配置形状（`flag_regex`）的 Flag 都换成 `[flag]`；日志行同样过门；8 个读接口逐个查过。对一次彩排里出现过的 2 面 Flag 扫描全部读接口：0 处泄露 |
| 别的网站不能操作引擎 | `internal/console` 的测试 | 表单提交、带外来 `Origin` 的 JSON 请求都是 403；预检请求一律不许可 |
| 绕圈的蜂 | `internal/observer`、`internal/bees` 的测试 | 转向 → 求助 → 终止三步；运行器以蜂的名义在房间里发出求助，同题在飞的另一只蜂在下一步之前读到它 |
| 全场讨论室 | `internal/bees` 的测试 | 只收通用提示；发现、求助、回答被拒；同样的话第二个蜂发也被拒 |
| 计划里的代码块 | `gofmt -e` 逐块解析 | 52 个 Go 代码块全部能解析 |

管理页面逐页核对（2026-12-11，无头 Chrome，1440px 和 820px 两种宽度，深色和浅色两种主题）：总览、题目、线索图、讨论室、日志、运行设置；题目详情的线索图、工蜂（展开一只蜂看它的工具调用，含被围栏拒收和被取消两种标记）、记录、讨论室、计划（有计划的题和没计划的题）。浏览器控制台没有报错。窄屏下侧栏的展开、点遮罩收起、点导航收起，都用真实鼠标点击试过。

这一轮的测试和逐页核对查出来、已经修掉的问题。前三条是这一轮新加的页面带进来的，影响最大：

- **日志页面把 Flag 原文显示了出来。** 引擎日志里「某面 Flag 被拒」那一行写着 Flag 原文，日志接口没有过 flag 门。开着管理页面时，在日志页就能看到 Flag。现在页面读到的所有文字都过门；8 个读接口登记在同一张表里，测试逐个检查（`TestEveryReadOfThePageIsUnderTheGate`），以后新增的接口自动受检。
- **flag 门原来不认配置形状的 Flag。** 只认「黑板登记过的」和「默认形状的」两种。比赛把 `flag_regex` 配成别的形状，或者 Flag 刚被拒、黑板还没登记，就会漏。现在多了第三步：按引擎配置的形状（`board.RedactFlags`）。
- **蜂后还没定过计划的题，在页面上打不开（404）。** 彩排的 7 道题里有 4 道打不开。之前的截图碰巧用的都是有计划的题，没发现。现在返回「没有计划」，计划标签显示「蜂后还没有为这道题定过计划」。
- **窄屏（900px 及以下）下页面不能用。** 内容被挤成 64px 宽的一条。现在内容占满一行，侧栏点按钮才展开成浮层。
- 记录标签里有记录时是空白的（建行的循环里少了把行放进列表那一步）。
- 页面上的副标题全部不显示，其中计划标签上的「时间 · 模型制定 / 规则制定」是判断蜂后有没有在用模型编排的依据。
- 工具调用的回合号显示成「第 undefined 回合」；计划每行末尾的「→ 线索」被挤成两行。
- 记录标签把线索的 payload 整段 JSON 原样显示，其中带着引擎工作目录的绝对路径。现在排成一行，路径只显示文件名。
- 页面在数据还没取到时就数题目的工蜂和消息条数，题目详情页报错。
- 题目详情里的线索图，点卡片时重画的是线索图页上选中的那道题，不是当前这道题。
- 被警告过的蜂如果不再重复自己，它的 strike 不会清零，下次一绕圈就直接被终止。
- 同一条提示发两次，会在黑板上留下两条一样的线索，把两只蜂派去同一个提示（现在第二次被拒）。
- 页面可以从别的网站被操作（表单提交和带外来来源的请求都曾被接受）。

这一轮带来、不是缺陷、但要知道的两件事：

- **token 多了约四分之一**（见上面的彩排一行）。
- **同一面 Flag 更容易被两只蜂同时拿到。** 蜂后定计划后每条线索各派一只蜂，两只蜂可能几乎同时交同一面 Flag。Flag 账本只把其中一次交给平台，另一次在引擎内部被拒，日志里是 `[flag] refused … reason="arena rejected flag"`，不会多提交一次。脚本彩排每次运行有 0 到 3 条这样的日志（动手前是 0 到 1 条）。真实平台怎么算重复提交，见文末的联调清单。

没有验证的：

- **真实模型下的讨论室和模型编排。** 彩排用的是脚本模型，它只报告、不讨论，也不请求模型计划。所以「工蜂在阶段性发现时发言」「绕圈时求助后被同伴回答」「蜂后按题目定分工」这三件事只有单元测试和脚本模型的证据，没有真实模型下的效果数据（发言是否克制、回答是否有用、计划是否比规则计划好）。
- 管理页面只在无头 Chrome 里看过，没有在 Safari、Firefox 和真实手机上看过。窄屏只在 820px 一种宽度下核对过，手机竖屏（约 390px）没有看。
- **页面脚本没有自动测试。** 测试查的是引擎的接口；页面上的问题是靠逐页截图发现的，以后改了页面，要重新截图看一遍。

测试和构建过程抓到并已修掉的问题：

- 关掉 `rtk` 时，落盘和 Flag 扫描被一起关掉了，7 题一题解不出，蜂还每拍重派。现在这个开关只关语义降噪。
- 上下文压缩固定保留最后 8 条消息，并发调工具的蜂只剩 2 轮。现在按轮保留 4 轮。
- 模型调用的总时长上限是 180 秒，思考型模型的长回答会被从中间切断。现在是 10 分钟。
- 平台用 4xx 回答一面错 Flag 时，账本把它当成网络故障重试 8 次。现在 4xx 是终局。
- 命令围栏里 `--noproxy` 的规则永远匹配不到。
- 靶标地址写成 `host:port` 或裸 IP 时，围栏读不出主机，整道题不可达。
- 蜂的对话记录从未写出来过（目录不存在，打开失败被静默忽略）。
- amd64 镜像里 Chromium 的目录名写错了，在 amd64 机器上会构建失败。是模拟 amd64 构建查出来的，现在以 Playwright 自己的注册表为准。
- 离线包先 `COPY` 再删除，另一种架构的包作为死数据留在镜像里，0.8GB。现在按架构挂载，镜像从 6.45GB 降到 4.78GB。
- 挂载进容器的 `config.yaml` 保持宿主机权限，`bee` 读得到里面的平台令牌。引擎收不了权限时原本只告警，现在 `-check` 直接以 2 退出。
- 脚本模型对二进制靶标只读了一次 socket，容器里横幅和回显常分两段到达，彩排结果时好时坏（最多一次派出 141 只蜂）。改成读到连接关闭后，容器里的彩排 8 次完全一致。

2026-12-12 到 12-14 这一轮：

| 检查 | 命令 | 结果 |
|---|---|---|
| 格式与静态检查 | `gofmt -l cmd internal bench`、`go vet ./...` | 无输出，通过 |
| 全量测试，带竞态检测 | `go test -race -count=1 ./...` | 21 个有测试的包全部通过，412 个测试；最慢的 `internal/app` 约 7 分钟（里面是几遍完整的彩排） |
| 彩排，提案的开关全开（现在的默认值） | 真实二进制 `-local -scripted -tick 300ms -duration 60s -until-solved`，连跑 7 次 | 每次 2 秒，7 题全解、20 只蜂、7 面 Flag 被接受、0 面被拒，命令围栏拒收 7 次。token 在 72,660 到 76,920 之间，模型调用 79 到 83 次 |
| 彩排，提案的十个开关全关 | 同上，加 `HIVESTRIKE_DISABLE=boardread,claimorder,…,difficulty`，连跑 7 次 | 每次 2 到 3 秒，7 题全解、17 只蜂、7 面 Flag 被接受、0 面被拒。token 在 53,730 到 56,250 之间，模型调用 57 到 60 次——**和上一轮的数字一样** |
| 开关全开和全关各彩排一遍 | `TestARehearsalSolvesEveryChallengeWithTheSwitchesOfTheProposalOnAndOff` | 两遍都 7 题全解；开着时每只蜂自己挑线索、计划不点名线索，关着时反过来 |
| 会启动靶标的靶场上的彩排 | `TestRehearsalOnARangeThatStartsItsTargets`、`TestARunThatEndsClosesTheTargetsItLeftStarted`、`TestARunStopsBeforeTheTaskEnds`、`TestAChallengeTheBeesCannotSolveHasItsTargetResetThenIsParked` | 在 TSecBench 的替身上：靶标由引擎启动，运行结束时全部关闭，到点之前停下，蜂弄坏靶标后重置。没有对着真实平台跑过 |
| 启动失败时说出原因 | `TestAnEngineWhoseProxyPortIsTakenSaysSoAndDoesNotPanic`、`TestTheTeardownDoesNothingOnAnEngineThatWasNotBuilt`（`wire_failure_test.go`） | 页面的端口被占用时，引擎以 2 退出并说出原因，不 panic |
| 管理页面 | 无头 Chrome，脚本模型，一块种了数据的黑板；1440 / 820 / 390 三种宽度，深色和浅色 | 总览、题目、题目详情的五个标签、线索图、讨论室、日志、运行设置都看过；控制台没有报错，没有失败的网络请求，文档本身没有横向溢出。**用的是种出来的数据，不是真实模型写下的记录** |
| Flag 不出页面 | `internal/console` 的测试（读接口登记在同一张表里逐个检查） | 通过。报告文件（`-report`，引擎写给操作者的）里有每面 Flag 的开头，这是有意的：它不是页面 |

这一轮的测试和核对查出来、已经修掉的问题。前四条是先写一个会失败的测试、看着它失败，再修的：

- **难度被一拍降一级。** 一道题很快解出后，蜂后每一拍都看到同一道已解出的题，于是 `hard → medium → easy`。现在板子记下这道题已经降过（表 `difficulty_lowered`）。
- **蜂后对求蜂的答复不算「已回应」。** 蜂后答复了，总览上「N 条求助待回应」却不减。现在答复之后板子把它记成已回应。
- **线索图的侧栏在页面重绘时跳回 Flag。** 读者点开一张卡片，2.5 秒后被换掉。现在读者点开的卡片留着。
- **计划页的关系表把讨论消息显示成内部编号，窄屏上撑破表格。** 现在按消息正文的开头称呼，列宽固定。
- **引擎启动失败时，清理代码会崩掉，真正的原因没有打印出来。**

这一轮带来、不是缺陷、但要知道的三件事：

- **提案的开关全开时，脚本彩排多花约四成的 token、多派 3 只蜂**（20 只对 17 只，约 74,500 对约 55,000）。多出的 3 只全部来自难度修正：三道中等难度的题在一轮蜂群结束还没拿到 Flag 时被上调为困难，困难题的名额多一只。它们解出之后又因为「解得快」降回中等。**真实的蜂一轮要跑好几分钟，不会像脚本彩排这样在两秒内触发上调**；所以这个差值是脚本彩排的放大，不是真实运行的预期，但方向是对的——难度修正在一道题上花得更多。托管运行要省 token 的话，关掉 `difficulty` 这一个开关就回到原来的花费。
- **彩排没有覆盖到的新东西**：脚本模型不投票、不求蜂、不写核实事实、不写悬赏、不写反驳。这几样的板子函数和规划规则各有单元测试，页面的样子用种出来的数据看过，但「真实的蜂会不会用、用得好不好」没有证据。
- **上报难度被记在蜂后的内存里**，引擎重启后，重启期间结束的那一轮不计。

## 实现与设计不同的地方

总方案第 6 节和 6.8 节有完整表述。架构没有变：蜂后、黑板、六类工蜂、三档路由、三层围栏、原文门禁、RTK、Observer、MCP 都按设计落地。下面是有意偏离的地方和原因：

1. **侦察蜂定级后立刻退出**，不再把 3 分钟窗口耗在重复侦察上。
2. **蜂后决策前重读题目行**。不重读，刚写完报告的侦察蜂会在同一拍里被再派一只。
3. **Flag 提交 20 秒退避**，用完额度的 Flag 留在盘上，重启后拿到新额度。原来的快速重试会在平台抖动一分钟时把所有 Flag 的额度用光。
4. **平台对 Flag 的 4xx 是裁决**，不重试。
5. **`/proc/*/environ`**：同用户时由命令围栏拒绝；权限分离生效后放行，因为引擎的环境变量靠文件权限已经读不到，而读靶标进程的环境是取 Flag 的正当手段。
6. **一次调用的总上限 10 分钟**，断流的请求由执行内核重发，最多 2 次。
7. **空报告的蜂会让下一只等一等**，15 秒起每次翻倍。
8. **没有加的东西**：NetExec（PyPI 上该项目已被禁用，2026-12-10 核实）、rizin、tree-sitter（代码里没有任何地方用到，gdb、objdump、angr、ROPgadget 已覆盖二进制分析）。

## 镜像

镜像名 `hivestrike:dev`（arm64）和 `hivestrike:dev-amd64`，基础系统 `python:3.12-slim-trixie`（bookworm 的 glibc 装不上 angr 需要的 z3 预编译包）。构建器交叉编译，两个架构用同一条 `Dockerfile`。

```bash
make image                                    # arm64
make image-amd64                              # amd64
make image MIRROR=https://mirrors.tuna.tsinghua.edu.cn/debian
```

构建的最后一步是彩排：以 root 运行 `hivestrike -local -scripted -until-solved`，报告必须写明 7 题全解、7 面 Flag 被接受、子进程以 `bee` 运行，否则构建失败。

镜像里的东西：

- 系统包：`nmap` 7.95、`gdb` 16.3、`socat`、`proxychains4`、`smbclient`、`gcc` 14.2、`strace` 等。
- 按发布校验和安装：ffuf 2.3.0、httpx 1.13.1、katana 1.9.0、chisel 1.12.0、ligolo-ng 0.9.3、jadx 1.5.7、OpenJDK 21.0.13.1、Playwright 1.65.3 与 Chromium 159。
- Python 包按锁文件 `requirements.txt` 安装：142 个包，逐个固定版本并列出哈希，其中有 pwntools、angr、semgrep、impacket、ROPgadget、ropper、sqlmap 1.10.12。两个架构的构建都通过了哈希校验，换一天重建装到的也是同一套。
- 两个系统用户：`bee`（uid 1001）给模型操纵的子进程，`target`（uid 1002）给靶标。镜像里不留 setuid/setgid 位。
- `/app/config.yaml` 权限 0600。

关于平台令牌：把 `config.yaml` 挂载进容器时，文件保持宿主机的权限，通常是 0644，容器里改不了。令牌写在这样一个文件里，`bee` 用户就读得到。所以令牌走环境变量：阿里比赛平台是 `ARENA_TOKEN`，腾讯 TSecBench 是 `BENCHMARK_TOKEN`（子进程的环境是白名单，拿不到它们）；令牌确实在文件里时，`-check` 以 2 退出，并说明怎么改。

**这两个镜像现在是旧的。** 它们是 2026-12-10 构建的，之后的三轮改动（管理页面、靶场层、工蜂的自主权）都不在里面。重建之前，上面的 TSecBench 命令跑不起来。

构建时遇到的事：

- Debian 软件源：阿里云镜像在 Playwright 依赖那一层只有约 50KB/s，86 个包 16 分钟下了 13 个；换清华镜像后那一层 5 分钟完成。
- PyPI 很慢：142 个包的锁文件层在 arm64 上用了 28 分钟，在 amd64 上 27 分钟。
- 53MB 的 playwright wheel 有一次下载到的是坏字节，pip 自带的索引哈希校验拦下了，重试即好。大包下载失败先重试一次再查别的原因。
- 本机的 amd64 是模拟出来的（Apple Silicon 上的 Docker Desktop）。镜像能用（4.79GB）、彩排能过，但在原生 amd64 机器上没有构建过。

## 没做完的事

按先后：

**现在按这个顺序做（2026-12-15，用户的话：先调到可以打靶场，其余记在这里，晚点给一个网关、用其中一道题真实跑一遍）：**

1. **用修好的引擎再打一次 `a-05`。** 第一次真实运行（2026-12-15）没有解出，它暴露的引擎一侧的问题已经修好、预算也放宽了（见「2026-12-15 第一次真实运行，和它带来的修复」）。再跑时要记下：解没解出来、花了多少 token 和时间；蜂后的计划是不是模型定的（日志里 `[queen] plan for a-05 … by model`）；`fast` 档有没有再冷却、新日志写的原因是什么；后面的蜂是否还重复黑板上记下的死路；日志里有没有 `[guard] refused`、`[flag] refused`，以及下面第 7 条说的那种「定计划期间被解出」有没有出现。
2. **重建两个镜像**（`make image`、`make image-amd64`），然后在镜像里核对：上一次运行留下的子进程会被结束；一条命令的限额生效。镜像里现在是 12 月 10 日的代码，没有渗透测试靶场、管理页面的口令，也没有第一次真实运行之后的修复。从源码构建的二进制（`go build -o bin/hivestrike ./cmd/hivestrike`）是新的。
3. **空板截图重拍一遍并逐张看。** 之前那 42 张是在三个修复之前拍的，而且当时引擎正在每秒空派蜂。修复之后总览的靶场卡片、运行设置页的四行，都没有在浏览器里看过（只有页面脚本的测试）。
4. **子计划 01 / 02 / 03 / 05 里改过的函数，代码块换成现在的**：`Wire`、`SyncChallenges`、`syncThroughCoordinator`、`rangeView`、`CheckRange`、`Session` 的循环和 `SessionConfig`、`launchBee`、`beeOutcome`、`Scope`、`Queen.SetPlanner` / `SetAutonomy` / `SetVerification` / `SetTakesFlags`、规划器的 `Plan`、工蜂的提示词、`Console.Handler`、`Router.Available`。
5. **`config.example.yaml` 里加一段带 `forbidden` 的范围文件示例。**
6. ~~**整树带竞态检测再跑一遍，把包数和测试数写进这份文件的开头。**~~ 2026-12-15 做了：22 个有测试的包、537 个测试全部通过，带竞态检测，数已写在开头。
7. **蜂后定计划期间被解出的题，这一拍仍会起蜂。** 决定写回之后蜂后要调模型定计划（`planFor`），真实模型下要几秒到几十秒；题目如果在这段时间里被解出，这一拍还是会给它派蜂。下一拍一开头这些蜂就会被取消，题目的状态不受影响，代价是可能多花一点 token。没有测试，没有改。

**2026-12-15 已经修掉、不用再做的：**

- **蜂后把一道已经解出的题写回「蜂群」阶段。** 蜂后先算出一道题的阶段，再让引擎把靶标启动起来，然后把题目重读一遍，最后按算出的阶段写回。启动靶标要时间，这段时间里题目可能已经被解出；重读之后它手里是 `solved`，却仍按之前的决定写成了 `swarm`。现在重读之后题目已经解出或挂起的话，这一拍对它不写任何东西，也不派蜂（提交 `fa1b4bd`，总方案 6.12 末尾）。
  - 怎么发现的：彩排测试 `TestARehearsalSolvesEveryChallengeWithTheSwitchesOfTheProposalOnAndOff` 偶发失败，失败的那一行是 `the range completed every challenge, but the board counts 6 of 7 solved 10s later`。都带竞态检测：不限制 CPU 时 8 轮失败 1 次，限制成 2 个 CPU 时 7 轮失败 3 次。
  - 怎么证明的：`internal/queen/prepare_test.go` 的 `TestAChallengeSolvedWhileTheQueenDecidesOnItIsNotWrittenBack`，20 毫秒、确定性的复现；修复前和撤回修复时都失败在 `it was written back as swarm` 这一行。
  - 修复之后：同样限制成 2 个 CPU、带竞态检测，6 轮全部通过（12 个半场，每个 61.7 到 62.0 秒），没有数据竞争。

**停下之前就在的：**

1. **重建两个镜像**（`make image`、`make image-amd64`），然后在镜像里核对两件事：上一次运行留下的子进程会被结束；一条命令的限额生效。构建要很久（锁文件那一层在 arm64 上 28 分钟），所以留到最后，等代码不再动。
2. **用一把真实密钥把内置靶场跑通**（约半小时），也就是提案的「批次 0」。2026-12-15 已经用真实密钥对着真实的 TSecBench 题目跑过一次（见上面），但那是靶场上的题，不是内置靶场，而且没有解出。还没有实测的：提示词好不好、解出一道题要花多少 token、真实的蜂会不会用 `record_vote` / `request_bee` / 悬赏 / 核实。
3. **对着真实的 TSecBench 平台把剩下的接口走完**，然后按文末的清单联调。读题目列表、启动和关闭靶标、读题目进度已经对着真实平台走过（2026-12-15）；提交 Flag 和取提示还没有被真实调用过。
4. **2027-01-11 对着平台手册改 `internal/arena/client.go`**（阿里比赛平台），按文末的清单联调。
5. **在原生 amd64 机器上 `make image-amd64` 构建一次。** 本机的 amd64 是模拟的。
6. **`manual` 靶场用真实模型跑一次**，对着一份真的范围文件：看蜂会不会写下 `goal_met` 事实、另一只蜂会不会去核实、被禁的手法被拒绝时蜂群怎样继续。脚本模型不会在它上面跑，所以这一条只能用真实密钥做。
7. **从页面上建一个任务**（给 `manual` 靶场上传范围文件并开始）。用户没有要求过，没有做。
8. 赛前如果要升级 Python 包，见「下一步」第 4 条。

上一轮留下、这一轮没有变的：

- **真实模型下试一次讨论和编排**（约半小时，需要一把密钥）。看四件事：讨论室里一道题的房间有多少条消息、有没有 `help` 和 `reply`；运行报告里的 `observer_asks`；题目详情的「计划」里模型的计划和规则计划各占多少、分工是否合理；真实模型下 token 比脚本模型多多少。
- **页面脚本有一部分自动测试了。** 这些测试把页面脚本放进一个简化的文档模型里真跑：每个脚本都能加载、能画（`page_scripts_test.go`）；计划页的标记、悬赏和票数怎么写、求蜂、侧栏里点开的卡片，各有自己的测试（`plan_page_test.go`、`bounty_page_test.go`、`votes_page_test.go`、`request_page_test.go`、`graph_reopen_page_test.go`）。这个模型只实现了页面用到的那几个接口，脚本引用了模型里没有的名字时会整页白屏而测试抓不到，所以每次改完页面还要在浏览器里打开一遍。页面本身的样子靠逐页截图核对，以后改了页面要重新截图看一遍。
- **管理页面只在无头 Chrome 里核对过**，Safari、Firefox 和真实手机没有看。宽度这一轮看到了 1440 / 820 / 390 三种。
- **引擎空着时的页面看过一遍**（2026-12-15，`manual` 靶场上引擎在跑、板子上只有靶标）：七个页面、明暗两种、1440 / 820 / 390 三种宽度，共 42 张。它暴露了三个问题，都已修好：只配了 `code` 档的配置会让蜂后每秒空派蜂、`fast` 档的模型全在冷却里时蜂后照样派蜂、同一微秒出发的两只蜂名字相同（见总方案 6.12 末尾）。这些截图是修复之前拍的，修复之后没有重拍（见上面「现在按这个顺序做」第 3 条）。

代码上已知、没有做的：

- **自写 socket 绕得过进程内代理。** 命令字面量扫描和代理解析后复检是落地的两层，不是网络命名空间。比赛容器如果能直连靶标，`nmap`、`nc` 这类工具走的是直连。要补得在镜像里加网络命名空间或 iptables，属于架构级改动，没有动。
- **`hivebench` 不是真正的消融评测**，token 一栏是 0。真正的消融靠配置里的 `features` 开关加 `-report`，并且需要真实模型。
- **弹药库 163 条的事实来自公开资料**，没有逐条对着官方公告核对。条目只给版本确认方法，不提供利用步骤。
- NetExec、rizin、tree-sitter 没有进镜像。赛题需要的话再加。
- **难度每轮上调的记录在蜂后的内存里**，引擎重启之后，重启期间结束的那一轮不计（总方案 6.11）。下调的记录在黑板上，不受重启影响。
- **`beesWord`（「N 只蜂」）在黑板和蜂后两个包里各有一份**，意思相同。

文档上有意没有同步的，见「文档和代码的对应」。

## 下一步

按这个顺序，做完一步再进下一步。前两步都不需要密钥。

1. **重建两个镜像**，并在镜像里核对子进程清理和命令限额。代码还在改的时候不建：建一次要很久。
2. **用一把真实密钥跑通本地靶场**（约半小时）。把 `config.example.yaml` 里一家的档位去掉注释，然后：

   ```bash
   hivestrike -config config.yaml -local -duration 20m -report /tmp/real.md
   ```

   要看的：报告里有没有解出的题；Flag 有没有被拒；token 的量级；日志里 `[guard] refused`、`[flag] refused`、`[swarm]` 开头的行；工蜂有没有用投票、求蜂、悬赏、核实。哪只蜂没做出来，看它工作目录下 `.bees/<蜂 id>/transcript.jsonl`。
4. **对着真实的 TSecBench 平台跑一次**，按文末的清单联调。
5. 赛前如果要升级 Python 包：在容器里装好新版本，用 `make requirements` 重新生成锁文件，读一遍 diff，再重建。

## 腾讯 TSecBench 联调清单

客户端是按平台文档写的（`internal/arena/tsecbench`），只在替身（`bench/tsecbench-sim`）上跑过。第一次对着真实平台跑时逐条核对：

- [ ] `target: tsecbench`，`benchmark_base_url` 填平台为计分任务签发的地址，令牌放环境变量 `BENCHMARK_TOKEN`。
- [ ] `-check`：它读一次靶场的列表，打印 `range answers: N challenges, N complete, N of N flags taken | targets running N of N slots`。数字和平台页面上看到的一致吗？令牌不对、任务已结束时它以 2 退出。
- [ ] 启动后看日志里 `[range]` 开头的行：每道题的靶标启动成功了吗（`[range] started <id> at <地址>`）？靶场说位置已满时，引擎是排队等待（`[range] could not start … trying again in …`）而不是报错退出吗？
- [ ] 靶标地址：`started <id> at` 后面是 `IP:端口` 的形式吗？为空或者格式不对，整道题不可达。
- [ ] 第一面 Flag 提交后看 `[flag]` 的日志。**平台表示「正确」的字段如果不是客户端预期的那个，所有 Flag 都会被记成被拒，并且不再重发**（用户要求把错交当作扣分）。
- [ ] `flag_regex`：平台的文档没有说 Flag 长什么样，现在是通用的 `flag{...}` 形状。对着平台上真实的 Flag 核对一次。
- [ ] 平台说「重复提交」时，引擎把它当作已接受（题目不因为同一面 Flag 交了两次而留着），账本自己也保证同一面 Flag 只发一次。确认平台对重复提交的真实处理和这个假设一致。
- [ ] **提示**：`tsecbench.hints` 默认 `last_resort`。第一次跑建议设成 `never`，免得在还没核对扣分规则时取了提示；核对过一面提示扣多少分之后再放开。
- [ ] 任务时长：`task_deadline` 默认 6 小时，从**引擎启动**的时刻起算。平台的计时起点如果不同，按实际差多少调这个值。
- [ ] 引擎重启一次（`SIGTERM`，再启动）：日志里有 `[range] <id> is running on the range; taking it over` 一类的行，它找回了自己留下的靶标，没有多启动；已解的题保持已解。
- [ ] 运行结束（到点、`-duration`、全部解出）后，平台页面上还有没有留着的靶标？引擎应该在退出前把自己启动的都关掉（`[range] closed <id>`）。
- [ ] `tsecbench.resets_per_challenge`：默认 0（从不重置）。想允许「蜂把靶标弄坏后重来」就设成 2 左右，看日志里 `[range] reset <id>` 的行。
- [ ] 一题多面 Flag 的题：拿到第一面之后题目还在继续（没有被写成已解出），直到平台说这道题完成。

## 2027-01-11 联调清单（阿里比赛平台）

- [ ] `arena_base_url` 填好，令牌放环境变量 `ARENA_TOKEN`，`-check` 退出码 0。
- [ ] 改 `challengeDTO` 的字段名和四个路径（题目、提交 Flag、开提示、运营消息）。
- [ ] 启动后看日志里每个 `[arena] new challenge <id> ... | targets=... | cidrs=...` 一行：`targets` 和 `cidrs` 为空或明显不对，说明靶标地址的写法没被认出来，题会整道不可达。
- [ ] 对着手册核对 `flag_regex`。
- [ ] 第一面 Flag 提交后看 `[arena]` 与 `[flag]` 的日志：**如果平台表示「正确」的字段名不是 `accepted`，所有 Flag 都会被记成 `rejected` 并且不再重试**。改完字段名后删掉 `/data` 再跑。
- [ ] 平台对错 Flag 的回答如果是 4xx，确认它不是限流（401、403、408、425、429 会被当成可重试，其余 4xx 当成裁决）。
- [ ] 确认平台怎么算**重复提交同一面 Flag**。引擎的账本保证同一面 Flag 只提交一次；如果平台还按「错误提交」扣分，看日志里 `[flag] refused` 之外的提交有没有被判错的。
- [ ] `SIGTERM` 一次，确认 15 秒内退出，重启后已解的题保持已解。
