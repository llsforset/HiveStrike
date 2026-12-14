# HiveStrike 当前进度与下一步

更新日期：2026-12-11（最后一次全量测试带竞态检测通过，20 个有测试的包）

设计契约以 `docs/plans/00-MASTER-PLAN.md` 第 6 节为准，其中 6.8 节是 2026-12-10 实现时新增的部分，6.9 节是 2026-12-11 新增的部分（蜂后的模型编排、记录之间的关系、讨论室、管理页面）。本文只记录仓库里已经落地、已经验证、以及还没做完的部分。接手的人先读下一节。

## 交接须知（给下一个接手的人）

- **所有改动都在工作区里，没有做过任何 git 提交。** 仓库只有一次提交（`461dbca`，设计文档）。`internal/`、`cmd/`、`bench/`、`mcp/`、`arsenal/`、`tools/`、`Dockerfile`、`Makefile`、`entrypoint.sh`、`config.example.yaml`、`requirements.txt`、`go.mod` 都是未跟踪文件；六个计划文档和 `.gitignore` 是已修改未提交。`git stash`、`git checkout .`、`git clean` 都会把改造成果弄丢，动手之前先提交或者备份。
- **改造前的代码快照在 `/tmp/hivestrike-baseline-2026-12-10/`**（720KB）。它是唯一一份「改造前」的代码，而 `/tmp` 重启会清空；要保留就先拷到别处。
- **关于「代码先别动了」。** 用户在 2026-12-10 晚说过这句话。2026-12-11 用户提出了新的需求（管理前端、蜂后调用模型编排、工蜂实时讨论、线索图进前端和数据库），并逐条回答了设计问题，代码据此改动；动手前留了一份文件级备份 `/Users/lensen/Desktop/project/.hivestrike-snapshot-2026-12-11-pre-ui/`（不含 `.git`）。这句话对已经完成的这一轮不再适用；之后的改动如果没有用户的明确要求，仍然先问。
- **文档和代码是对齐的**（怎么核对的见「文档和代码的对应」）。之后改到哪个函数，就把 `docs/plans/` 里对应的代码块换成新的源码，契约写进总方案第 6 节。
- **镜像**：`hivestrike:dev`（arm64，4.78GB，`9332ba3849bb`）、`hivestrike:dev-amd64`（4.79GB，`a48203085ef3`，在 Apple Silicon 上模拟构建）；用户原来的镜像保留为 `hivestrike:before-2026-12-10`（5.64GB）。
- **先做什么**：「没做完的事」的前三项都需要用户——用真实模型跑一遍、对着平台手册改平台客户端、在原生 amd64 机器上构建。
- **管理页面怎么打开**：`hivestrike -mode ui`（默认 `127.0.0.1:8080`，可用 `-ui-listen` 改端口），浏览器打开 `http://127.0.0.1:8080`。比赛用默认的 `-mode ctf`，不开任何监听。彩排时想看页面：`bin/hivestrike -local -scripted -mode ui -tick 300ms -duration 2m`（先 `go build -o bin/hivestrike ./cmd/hivestrike`）。**`hivestrike:dev` 和 `hivestrike:dev-amd64` 两个镜像都是这一轮之前构建的，里面没有管理页面**；要用页面得从源码构建，或者重建镜像。

## 结论

引擎已经从「可运行的骨架」改到「可以带去比赛」：不需要模型密钥，整台引擎能对内置的 7 个赛道靶标完整跑通，逐个关掉消融开关、把并发压到 1 也都能跑通；arm64 和 amd64 两个镜像都已建成，构建末尾各自在镜像里彩排通过。

还剩一个硬缺口：**没有用真实国产模型跑过任何一道题**。所有「能解出题」的证据都来自内置的脚本模型，它证明的是引擎这一侧（调度、围栏、落盘、门禁、提交、续跑）没有断点，证明不了真实模型的解题能力。补上它需要一把密钥和大约半小时，见下面的「下一步」。

## 三条命令

不需要密钥的彩排，约 3 秒，7 题全解。每次都从空黑板开始，数据目录写在日志第一行；要在一块黑板上续跑就加 `-data`：

```bash
go build -o bin/hivestrike ./cmd/hivestrike
bin/hivestrike -local -scripted -tick 300ms -duration 60s -until-solved -report /tmp/report.md
```

配置和装配的检查，不调模型：

```bash
bin/hivestrike -config config.yaml -check        # 退出码 0 可用，2 配置有错
```

真实比赛：

```bash
# 1. 按 config.example.yaml 填 config.yaml：平台地址、三档模型；模型密钥放环境变量
# 2. 平台令牌也走环境变量，不要写进挂载进容器的文件里（原因见「镜像」一节）
# 3. 检查，然后开跑；结束时终端和 -report 文件里各有一份运行报告
docker run --rm -e ARENA_TOKEN=... -e DEEPSEEK_API_KEY=... \
  -v "$PWD/config.yaml:/app/config.yaml:ro" -v hivestrike-data:/data \
  hivestrike:dev -config /app/config.yaml -report /data/report.md
```

全部检查：

```bash
make test-race        # go test -race ./...，约 40 秒
make test-short       # 跳过每个消融开关各跑一遍的彩排
make py-test          # python3 mcp/run_tests.py
make vet
```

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
| `internal/console`（新包） | `console.go`、`api.go`、`control.go`，`web/` 下 6 个文件 | 管理页面，由引擎自己在回环地址上提供。总览、题目、线索图、讨论室、日志、运行设置；题目详情里有线索图、每一只工蜂和它的工具调用、记录、讨论室、计划。视图里没有 Flag 和引擎自己存的文件的路径，页面读到的所有文字（日志行也在内）出去之前都把 Flag 换成 `[flag]`。操作接口五个：暂停/恢复蜂后、发提示、重新派蜂、给全体工蜂说一句话；请求必须是同源的 JSON。页面没有构建步骤，也不依赖任何外部资源。 |
| `internal/app` | `console.go`、`control.go`、`control_test.go`（新），`app.go`、`report.go`、`app_test.go` | `-mode ctf`（默认，不开监听）/ `-mode ui`；页面随引擎启动和关闭，端口被占用时运行失败。`operator` 是页面对引擎的手：提示写进题目的房间并落一条人工线索，重新派蜂停掉这道题的蜂，给全体工蜂的话只写进全场讨论室。报告多一项「替绕圈的蜂发出的求助数」。 |
| `cmd/hivestrike` | `main.go` | 旗标 `-mode`、`-ui-listen`。 |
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

## 已经完成

| 计划 | 内容 | 怎么验证的 |
|---|---|---|
| Plan 01 | 黑板、围栏、模型路由、Flag 账本 | `go test ./internal/board ./internal/firewall ./internal/llm ./internal/arena` |
| Plan 02 | RTK、执行内核、Observer、Flag 门禁 | `go test ./internal/rtk ./internal/runtime ./internal/observer ./internal/validator` |
| Plan 03 | 蜂后、六类工蜂、MCP 桥 | `go test ./internal/queen ./internal/bees ./internal/mcp` |
| Plan 04 | 三个 MCP 服务、弹药库、策略库、跨题记忆 | Go 测试，`make py-test` |
| Plan 05 | 装配与命令行、看门狗、双架构镜像 | `go test ./internal/app ./cmd/hivestrike`，镜像构建末尾的彩排 |
| 管理页面（总方案 6.9） | 页面、读接口、五个操作、Flag 不出页面 | `go test ./internal/console ./internal/app ./internal/bees`，无头 Chrome 里打开各个页面 |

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

关于平台令牌：把 `config.yaml` 挂载进容器时，文件保持宿主机的权限，通常是 0644，容器里改不了。令牌写在这样一个文件里，`bee` 用户就读得到。所以令牌走环境变量 `ARENA_TOKEN`（子进程的环境是白名单，拿不到它）；令牌确实在文件里时，`-check` 以 2 退出，并说明怎么改。

构建时遇到的事：

- Debian 软件源：阿里云镜像在 Playwright 依赖那一层只有约 50KB/s，86 个包 16 分钟下了 13 个；换清华镜像后那一层 5 分钟完成。
- PyPI 很慢：142 个包的锁文件层在 arm64 上用了 28 分钟，在 amd64 上 27 分钟。
- 53MB 的 playwright wheel 有一次下载到的是坏字节，pip 自带的索引哈希校验拦下了，重试即好。大包下载失败先重试一次再查别的原因。
- 本机的 amd64 是模拟出来的（Apple Silicon 上的 Docker Desktop）。镜像能用（4.79GB）、彩排能过，但在原生 amd64 机器上没有构建过。

## 没做完的事

需要用户，按先后：

1. **用一把真实密钥把本地靶场跑通**（约半小时）。这是最大的缺口：提示词好不好、一次解题花多少 token、思考型模型在 10 分钟上限内够不够，都没有实测。
2. **2027-01-11 对着平台手册改 `internal/arena/client.go`**，按文末的清单联调。
3. **在原生 amd64 机器上 `make image-amd64` 构建一次。**
4. **备份**：把 `/tmp/hivestrike-baseline-2026-12-10/` 拷到不会被清掉的地方，并把工作区提交一次。
5. 赛前如果要升级 Python 包，见「下一步」第 4 条。

这一轮（2026-12-11）留下的：

- **真实模型下试一次讨论和编排**（约半小时，需要一把密钥）。看四件事：讨论室里一条题目的房间有多少条消息、有没有 `help` 和 `reply`；运行报告里的 `observer_asks`；题目详情的「计划」标签里，模型的计划（`模型制定`）和规则计划（`规则制定`）各占多少、模型定的分工是否合理；真实模型下 token 比脚本模型多多少（脚本模型下这一轮多了约四分之一）。
- **页面脚本没有自动测试。** 引擎的接口有测试，页面本身靠逐页截图核对；以后改了页面要重新截图看一遍。
- **管理页面只在无头 Chrome 里核对过**，Safari、Firefox 和真实手机没有看；窄屏只核对了 820px，手机竖屏没有看。

- **页面不能改引擎配置**，这是有意的；如果要在比赛现场改并发、预算这类参数，目前只能改 YAML 后重启。
- **线索图里没有 Flag 的内容**，只有「平台已接受」这个事实。这是有意的：Flag 不出引擎。

代码上已知、没有做的：

6. **自写 socket 绕得过进程内代理。** 命令字面量扫描和代理解析后复检是落地的两层，不是网络命名空间。比赛容器如果能直连靶标，`nmap`、`nc` 这类工具走的是直连。要补得在镜像里加网络命名空间或 iptables，属于架构级改动，没有动。
7. **`hivebench` 不是真正的消融评测**，token 一栏是 0。真正的消融靠配置里的 `features` 开关加 `-report`，并且需要真实模型。
8. **弹药库 163 条的事实来自公开资料**，没有逐条对着官方公告核对。条目只给版本确认方法，不提供利用步骤。
9. NetExec、rizin、tree-sitter 没有进镜像（理由见上一节第 8 条）。赛题需要的话再加。

文档上有意没有同步的，见「文档和代码的对应」。

## 下一步

按这个顺序，做完一步再进下一步。

1. **用一把真实密钥跑通本地靶场**（约半小时）。把 `config.example.yaml` 里一家的档位去掉注释，然后：

   ```bash
   hivestrike -config config.yaml -local -duration 20m -report /tmp/real.md
   ```

   要看的四件事：报告里有没有解出的题；Flag 有没有被拒（被拒说明门禁或正则有偏差）；Token 一栏的量级；日志里 `[guard] refused`、`[flag] refused`、`[swarm]` 开头的行。哪只蜂没做出来，看它工作目录下 `.bees/<蜂 id>/transcript.jsonl`。跑完把 `fast`、`code` 两档的模型换一轮再跑一次，定下档位。
2. **对着官方手册改 `internal/arena/client.go`**，然后按下面的清单联调。
3. **在原生 amd64 机器上构建一次**：`make image-amd64`。本机的 amd64 是模拟的。
4. 赛前如果要升级 Python 包：在容器里装好新版本，用 `make requirements` 重新生成锁文件，读一遍 diff，再重建。构建末尾的彩排会替你测新版本。

## 2027-01-11 联调清单

- [ ] `arena_base_url` 填好，令牌放环境变量 `ARENA_TOKEN`，`-check` 退出码 0。
- [ ] 改 `challengeDTO` 的字段名和四个路径（题目、提交 Flag、开提示、运营消息）。
- [ ] 启动后看日志里每个 `[arena] new challenge <id> ... | targets=... | cidrs=...` 一行：`targets` 和 `cidrs` 为空或明显不对，说明靶标地址的写法没被认出来，题会整道不可达。
- [ ] 对着手册核对 `flag_regex`。
- [ ] 第一面 Flag 提交后看 `[arena]` 与 `[flag]` 的日志：**如果平台表示「正确」的字段名不是 `accepted`，所有 Flag 都会被记成 `rejected` 并且不再重试**。改完字段名后删掉 `/data` 再跑。
- [ ] 平台对错 Flag 的回答如果是 4xx，确认它不是限流（401、403、408、425、429 会被当成可重试，其余 4xx 当成裁决）。
- [ ] 确认平台怎么算**重复提交同一面 Flag**。引擎的账本保证同一面 Flag 只提交一次；如果平台还按「错误提交」扣分，看日志里 `[flag] refused` 之外的提交有没有被判错的。
- [ ] `SIGTERM` 一次，确认 15 秒内退出，重启后已解的题保持已解。
