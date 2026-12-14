# Plan 05: 总装入口、单容器离线镜像与 7 赛道消融压测飞轮

> **For agentic workers:** REQUIRED SUB-SKILL: Use `superpowers:subagent-driven-development` or `superpowers:executing-plans`. 前置依赖：Plan 01–04 全部测试通过。按 Task 17 → Task 18 严格执行。

**Goal:** 将所有模块总装为单一可执行入口 `cmd/hivestrike/main.go` + 零策略看门狗 `entrypoint.sh` + 全离线单容器 `Dockerfile`，并搭建带消融开关的压测指标 `bench/`。

> **2026-12-09 修订：** 平台同步不重置题目状态。MCP 工具按题目在工蜂内创建，总装只把 `Manager` 交给 `SwarmRunner`。`Shutdown` 先取消工蜂再刷 WAL。看门狗只在非 0 退出时拉起。镜像在构建期固化固定版本工具并校验 SHA256。

> **2026-12-10 实现后说明：** 本计划的代码块就是现在的 `cmd/hivestrike/main.go`、`entrypoint.sh`、`Dockerfile`，以及 `internal/app/app.go` 的节选和 `config.example.yaml` 的前半部分。总装不在 `main` 里：装配、主循环、收尾、运行报告在 `internal/app`（`Wire`、`Run`、`Finish`、`Report`），`main` 只解析旗标。退出码 2 表示配置错误，看门狗不重启。`Dockerfile` 的构建器交叉编译；运行镜像是 `python:3.12-slim-trixie`；镜像内建 `bee`、`target` 两个系统用户；JRE 与 Chromium 按架构各用固定 SHA256 的离线包；Python 包按 `requirements.txt` 锁文件安装（固定版本加哈希，`make requirements` 用 `tools/freeze_requirements.py` 重新生成）；构建的最后一步在镜像里用脚本模型打内置的 7 个靶标，不过则构建失败。本地靶场的靶标在 `bench/targets`（`go:embed`），启动器和平台替身在 `internal/testbed`，脚本模型在 `internal/scripted`。`hivebench` 的 7 赛道评测仍是进程内路由，不是独立靶机。镜像里实际装了什么见 `docs/STATUS.md`。见总方案 6.7、6.8。

> **2026-12-11 实现后说明：** 新增管理页面（新包 `internal/console`，页面文件在 `internal/console/web`，用 `go:embed` 编进二进制，不需要改 `Dockerfile`）和启动模式。源码没有逐字收进本计划的代码块，以源文件为准，契约见总方案 6.9：
>
> - **启动模式**：`-mode ctf`（默认）不开任何监听，是比赛用的模式；`-mode ui` 在回环地址上提供管理页面（`-ui-listen`，默认 `127.0.0.1:8080`，主机一律改成 `127.0.0.1`）。`app.Options` 多了 `Console`、`ConsoleAddr`；`App.ConsoleAddr()`、`App.Operator()`、`App.serveConsole`。端口被占用时整次运行失败。
> - **页面的数据接口**只读：`/api/overview`、`/api/challenges`、`/api/challenges/{id}`、`/api/graph`、`/api/rooms`、`/api/rooms/{channel}`、`/api/help`、`/api/logs`。视图里没有 Flag 字段和文件路径，文字在出去之前把 Flag 换成 `[flag]`。
> - **操作接口**：`POST /api/control/{hold | release | hint | redispatch | say}`，实现是 `internal/app/control.go` 的 `operator`。请求必须是 JSON 且同源，别的网站不能借页面操作引擎。
> - **运行报告**多一项 `observer_asks`（替绕圈的蜂发出的求助数）。

**Architecture:** 容器 PID 1 运行 `entrypoint.sh`（零策略 Watchdog：进程异常退出自动拉起、收到 `SIGTERM` 转发给 Go 进程等待 15s 优雅落盘 SQLite WAL）；`bench/runner.go` 离线驱动多组配置（Base / +FastPath / +RTK / +Observer / Full HiveStrike）自动输出对比指标。

**Tech Stack:** Go 1.24+, Docker (`python:3.12-slim-trixie`), Bash Watchdog.

---

### Task 17: 总装 `cmd/hivestrike/main.go`、零策略看门狗与全离线 `Dockerfile`

**设计灵感保真：** `sapper-v2` 零策略看门狗 + 阿里赛单容器离线 & 8 小时跨天 `SIGTERM` 无损续跑。

**Files:**
- Create: `cmd/hivestrike/main.go`（只解析旗标）
- Create: `internal/app/app.go`、`internal/app/report.go`（装配、主循环、收尾、运行报告）
- Create: `cmd/hivestrike/main_test.go`、`internal/app/app_test.go`
- Create: `entrypoint.sh`
- Create: `Dockerfile`、`.dockerignore`、`requirements.txt`、`tools/freeze_requirements.py`
- Create: `config.example.yaml`
- Create: `internal/testbed/`、`bench/targets/`、`internal/scripted/`（本地靶场、平台替身、脚本模型，给测试和构建末尾的彩排用）

**Interfaces:**
- Consumes: 全部 `internal/*` 包（`config`, `board`, `firewall`, `llm`, `arena`, `rtk`, `observer`, `validator`, `mcp`, `arsenal`, `bees`, `queen`）
- Produces: 静态单二进制 `/app/hivestrike` 与单容器离线镜像 `hivestrike:competition`

- [ ] **Step 1: 编写端到端冒烟测试 `internal/app/app_test.go` 与 `cmd/hivestrike/main_test.go`**

```go
// internal/app/app_test.go
package app

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/llsforset/HiveStrike/internal/config"
)

func testConfig(t *testing.T) *config.Config {
	t.Helper()
	return &config.Config{
		DataDir:                 filepath.Join(t.TempDir(), "data"),
		ProxyListenAddr:         "127.0.0.1:0",
		MaxConcurrentChallenges: 3,
		MaxBeesPerChallenge:     3,
		ReasonTokenBudgetRatio:  0.25,
		DailyRunDuration:        time.Hour,
		FlagRegex:               `(?i)(?:flag|ctf)\{[A-Za-z0-9_\-+=/:.!@#$%^&*()]{4,128}\}`,
		MaxScoutConcurrency:     6,
		Features:                config.DefaultFeatures(),
		BeeUser:                 "bee",
		MCPDir:                  filepath.Join(t.TempDir(), "no-mcp"),
		ArenaSyncInterval:       30 * time.Second,
		TickInterval:            5 * time.Second,
	}
}

func TestWireRefusesWhatCannotRun(t *testing.T) {
	cfg := testConfig(t)
	if _, err := Wire(Options{Config: cfg}); err == nil || !strings.Contains(err.Error(), "no model profile") {
		t.Fatalf("a run without any model must be refused at start-up, got %v", err)
	}
	if _, err := Wire(Options{Config: cfg, Scripted: true}); err == nil {
		t.Fatal("a scripted run without -local must be refused")
	}
	if _, err := Wire(Options{}); err == nil {
		t.Fatal("no configuration must be refused")
	}
	bad := testConfig(t)
	bad.Models = []config.ModelProfile{
		{ID: "a", Tier: "code", Model: "m"}, {ID: "a", Tier: "later", Model: "m"},
	}
	if _, err := Wire(Options{Config: bad, Local: true}); err == nil || !strings.Contains(err.Error(), "used twice") {
		t.Fatalf("two profiles with one id must be refused, got %v", err)
	}
}

// 同一个文件里的 TestScriptedRehearsalSolvesEveryTrack 是整台引擎的彩排：内置靶场、脚本模型，
// 从平台同步一路跑到 Flag 被接受（辅助函数 rehearse、checkSolvedRun 也在这个文件里）。
// cmd/hivestrike/main_test.go 则编译出真实二进制，测旗标解析、-check 的退出码和进程的生命周期。
```

- [ ] **Step 2: 运行测试确认失败**

Run: `cd /Users/lensen/Desktop/project/HiveStrike && go test ./internal/app/... ./cmd/hivestrike/... -v`
Expected: FAIL.

- [ ] **Step 3: 实现 `cmd/hivestrike/main.go`、`internal/app`、`entrypoint.sh` 与 `Dockerfile`**

```go
// cmd/hivestrike/main.go
// Command hivestrike runs the swarm.
//
//	hivestrike -config /app/config.yaml                             against a platform
//	hivestrike -check                                               wiring and keys only, then exit
//	hivestrike -local -duration 5m -report report.md                built-in testbed, real models
//	hivestrike -local -scripted -tick 300ms -duration 1m            built-in testbed, built-in model
//
// Parsing flags is all this file does. The wiring, the loop, the shutdown and
// the report live in internal/app, so they can be tested without a process.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"

	"github.com/llsforset/HiveStrike/internal/app"
	"github.com/llsforset/HiveStrike/internal/config"
)

func main() {
	log.SetFlags(log.LstdFlags | log.Lmicroseconds)
	cfgPath := flag.String("config", "/app/config.yaml", "YAML configuration")
	catalogPath := flag.String("catalog", "/app/arsenal/catalog.yaml", "offline exact-match catalog (missing file: no arsenal_lookup tool)")
	mcpDir := flag.String("mcp-dir", "", "directory of <name>/server.py MCP servers (default: mcp_dir from the YAML)")
	dataDir := flag.String("data", "", "blackboard and workspaces (default: data_dir from the YAML; a scratch directory with -local)")
	local := flag.Bool("local", false, "fight the built-in testbed instead of a platform")
	scripted := flag.Bool("scripted", false, "run on the built-in scripted model and spend no tokens; needs -local")
	tick := flag.Duration("tick", 0, "queen decision interval (default: tick_interval from the YAML, 5s)")
	duration := flag.Duration("duration", 0, "stop after this long (default: daily_run_duration from the YAML)")
	reportPath := flag.String("report", "", "write the run report here (.md, or .json for machine readable)")
	check := flag.Bool("check", false, "validate the configuration and the wiring, then exit")
	untilSolved := flag.Bool("until-solved", false, "stop as soon as every challenge on the board is solved")
	flag.Parse()

	// A rehearsal needs no YAML: the defaults are a complete configuration.
	if *local && *cfgPath == "/app/config.yaml" {
		if _, err := os.Stat(*cfgPath); err != nil {
			*cfgPath = ""
		}
	}
	// Outside the image the catalog sits in the repository.
	if _, err := os.Stat(*catalogPath); err != nil && *catalogPath == "/app/arsenal/catalog.yaml" {
		*catalogPath = "arsenal/catalog.yaml"
	}
	// Exit status 2 is reserved for a configuration that cannot run: the
	// watchdog does not restart on it, because the same file fails the same way.
	cfg, err := config.Load(*cfgPath)
	if err != nil {
		log.Printf("hivestrike: %v", err)
		os.Exit(2)
	}
	if *mcpDir != "" {
		cfg.MCPDir = *mcpDir
	}
	if *dataDir != "" {
		cfg.DataDir = *dataDir
	} else if *local && os.Getenv("HIVESTRIKE_DATA_DIR") == "" {
		// A rehearsal proves the engine from an empty board, and never touches
		// the blackboard of a real campaign. Each one gets a directory of its
		// own: on a board that an earlier rehearsal had already solved there
		// would be nothing left to do, and the report would read as a success
		// without a single bee having run.
		scratch, err := os.MkdirTemp(os.TempDir(), "hivestrike-rehearsal-")
		if err != nil {
			log.Printf("hivestrike: could not create a directory for the rehearsal: %v", err)
			os.Exit(2)
		}
		cfg.DataDir = scratch
		log.Printf("[hivestrike] local rehearsal, data goes to %s (-data to keep one board)", scratch)
	}
	if *duration > 0 {
		cfg.DailyRunDuration = *duration
	}

	engine, err := app.Wire(app.Options{
		Config: cfg, ConfigPath: *cfgPath, CatalogPath: *catalogPath,
		Local: *local, Scripted: *scripted, TickInterval: *tick, ReportPath: *reportPath, UntilSolved: *untilSolved,
		Logf: log.Printf,
	})
	if err != nil {
		log.Printf("hivestrike: %v", err)
		os.Exit(2)
	}
	if *check {
		// A file that holds the arena token and can be read by the bees is not
		// a warning to read past: the check fails until it is fixed.
		if leaks := engine.CredentialLeaks(); len(leaks) > 0 {
			for _, leak := range leaks {
				log.Printf("hivestrike: %s", leak)
			}
			_ = engine.Shutdown(context.Background())
			os.Exit(2)
		}
		fmt.Println("configuration and wiring are fine")
		_ = engine.Shutdown(context.Background())
		return
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := engine.Run(ctx); err != nil {
		log.Printf("hivestrike: %v", err)
		os.Exit(1)
	}
	// The report closes the log of every run.
	if r := engine.LastReport(); r != nil {
		fmt.Println(r.Markdown())
	}
}
```

```go
// internal/app/app.go（节选。略去 describeModels、mcpSpecs、writeGuardEvents、一组取值函数、Warnings、allSolved、summary、close、Report、maskFlag；
// 运行报告的类型和渲染在 internal/app/report.go）
// Package app wires the engine together and owns its life cycle: the start-up
// checks, the sync and tick loop, the shutdown order and the run report. The
// main package only parses flags.
package app

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/llsforset/HiveStrike/internal/arena"
	"github.com/llsforset/HiveStrike/internal/arsenal"
	"github.com/llsforset/HiveStrike/internal/bees"
	"github.com/llsforset/HiveStrike/internal/board"
	"github.com/llsforset/HiveStrike/internal/config"
	"github.com/llsforset/HiveStrike/internal/firewall"
	"github.com/llsforset/HiveStrike/internal/llm"
	"github.com/llsforset/HiveStrike/internal/mcp"
	"github.com/llsforset/HiveStrike/internal/observer"
	"github.com/llsforset/HiveStrike/internal/queen"
	"github.com/llsforset/HiveStrike/internal/rtk"
	"github.com/llsforset/HiveStrike/internal/runtime"
	"github.com/llsforset/HiveStrike/internal/scripted"
	"github.com/llsforset/HiveStrike/internal/testbed"
	"github.com/llsforset/HiveStrike/internal/validator"
)

// Options are the switches that have no place in the YAML.
type Options struct {
	Config *config.Config
	// ConfigPath is where the YAML came from. The file holds the arena token
	// and is closed to model-driven commands.
	ConfigPath string
	// CatalogPath points at the offline exact-match catalog. Missing file: no
	// arsenal_lookup tool.
	CatalogPath string
	// Local runs against the built-in testbed instead of a platform.
	Local bool
	// Scripted runs on the built-in scripted model. It needs Local.
	Scripted bool
	// Duration ends the run by itself. Zero falls back to daily_run_duration.
	Duration time.Duration
	// TickInterval overrides the config. Tests shrink it.
	TickInterval time.Duration
	// ReportPath is where the run report is written at the end.
	ReportPath string
	// UntilSolved stops the run as soon as every synced challenge is solved.
	UntilSolved bool
	Logf        func(format string, args ...any)
}

const (
	shutdownGrace = 10 * time.Second
	summaryEvery  = 60 * time.Second
	guardQueueLen = 256
)

type guardEvent struct{ kind, detail string }

type App struct {
	cfg   *config.Config
	opts  Options
	logf  func(format string, args ...any)
	mode  string
	start time.Time

	board    *board.Board
	scope    *firewall.Scope
	proxy    *firewall.ScopeProxy
	socks    *firewall.SOCKS5Proxy
	mcpMgr   *mcp.Manager
	arena    arena.Client
	ledger   *arena.FlagLedger
	router   *llm.Router
	filter   *rtk.Filter
	observer *observer.Observer
	queen    *queen.Queen
	spawner  *bees.SwarmRunner
	gateway  *scripted.Gateway
	testbed  *testbed.Testbed

	// warnings are legal but costly; leaks are the ones that hand the arena
	// token to the bees. Both are written while the engine is wired and read
	// under mu.
	warnings []string
	leaks    []string

	guard      chan guardEvent
	guardDrops atomic.Int64
	guardWG    sync.WaitGroup
	guardStop  chan struct{}

	counts *arena.CountingClient
	floor  board.LedgerFloor

	mu          sync.Mutex
	lastSync    time.Time
	syncs       int
	syncErrors  int
	known       int
	lastSummary time.Time
	report      *Report
	finished    bool
}

// tokenRecorder writes usage under a context of its own: a bee that is
// cancelled while a completion is in flight still spent those tokens, and the
// reason-tier quota is driven by this ledger.
type tokenRecorder struct{ b *board.Board }

func (r tokenRecorder) RecordTokens(ctx context.Context, chalID, beeID, modelID, tier string, pTok, cTok int, cost float64) {
	wctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	_ = r.b.RecordTokenUsage(wctx, board.TokenUsageEntry{
		ChallengeID: chalID, BeeID: beeID, ModelID: modelID, Tier: tier,
		PromptTokens: pTok, CompletionTokens: cTok, CostUSD: cost,
	})
}

// Wire builds the engine. Anything that cannot work is refused here, at
// start-up, rather than discovered hours into a run.
func Wire(opts Options) (*App, error) {
	if opts.Config == nil {
		return nil, errors.New("no configuration")
	}
	cfg := opts.Config
	logf := opts.Logf
	if logf == nil {
		logf = log.Printf
	}
	if opts.Scripted && !opts.Local {
		return nil, errors.New("-scripted solves the built-in testbed: pass -local as well")
	}
	if err := cfg.Validate(); err != nil {
		return nil, fmt.Errorf("config: %w", err)
	}
	if !opts.Scripted && len(cfg.Models) == 0 {
		return nil, errors.New("no model profile configured: add one under `models:` in the YAML (see config.example.yaml), or rehearse with -local -scripted")
	}
	a := &App{
		cfg: cfg, opts: opts, logf: logf, start: time.Now(),
		guard: make(chan guardEvent, guardQueueLen), guardStop: make(chan struct{}),
	}
	for _, w := range cfg.Warnings() {
		// A rehearsal on the built-in model has no gateway, so what a warning
		// says about model profiles is not meant for it. What a warning says
		// about the range is: a rehearsal may name one, with -check.
		aboutModels := strings.HasPrefix(w, "no model profile") || strings.HasPrefix(w, "model profile ")
		if opts.Scripted && aboutModels {
			continue
		}
		// The built-in testbed is the platform of a rehearsal: no address
		// is needed, unless the rehearsal named another range.
		if opts.Local && strings.Contains(w, "arena_base_url") && !strings.HasPrefix(w, "target ") {
			continue
		}
		a.warnings = append(a.warnings, w)
		logf("[hivestrike] WARNING: %s", w)
	}

	// The children of an earlier run are ended before this one starts any:
	// an engine that was restarted after a hang, or killed outright, leaves its
	// bash tools, its background listeners and its MCP servers running, each in
	// a process group of its own and none of them stopped by anybody. Every
	// child carries the mark of the run that started it; the ones that carry
	// another mark are ended here.
	runID := fmt.Sprintf("%d-%d", a.start.Unix(), os.Getpid())
	runtime.MarkRun(runID)
	ended, err := runtime.KillLeftovers(opts.ProcRoot, runID)
	if err != nil {
		logf("[hivestrike] children of an earlier run were not looked for: %v", err)
	} else if ended > 0 {
		logf("[hivestrike] ended %d processes left by an earlier run", ended)
	}
	// Model-driven subprocesses drop to the bee user before anything is built
	// on top of them: the command guard relaxes only when the drop really works.
	runtime.InitExecDrop(cfg.BeeUser, nil)
	firewall.SetCredentialIsolation(runtime.DropActive())

	// Every command the model steers is started under limits, so that one bad
	// command ends by itself and not the engine with it. The count of
	// processes is a limit on a user and not on a command: it is set only
	// where the bees have a user of their own. Where they share the engine's,
	// it would take in every other process of that user, the engine's own
	// included, and no command could be started at all.
	// A configuration built without the defaults (a test, a library caller)
	// names nothing: it gets what the YAML would have given it.
	cfgLimits := cfg.BeeLimits
	if cfgLimits.IsZero() {
		cfgLimits = config.DefaultBeeLimits()
	}
	limits := runtime.Limits{
		MemoryKB: cfgLimits.MemoryMB << 10,
		FileKB:   cfgLimits.FileMB << 10,
		CPUSec:   cfgLimits.CPUSec,
	}
	if runtime.DropActive() {
		limits.Processes = cfgLimits.Processes
		logf("[hivestrike] a command of the bees may take: %s", limits)
	} else {
		logf("[hivestrike] a command of the bees may take: %s; no limit on the count of processes, the bees share the engine's user", limits)
	}
	runtime.SetLimits(limits)

	for _, dir := range []string{cfg.DataDir, filepath.Join(cfg.DataDir, "artifacts"), filepath.Join(cfg.DataDir, "workspaces")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, err
		}
	}
	dbPath := filepath.Join(cfg.DataDir, "hivestrike.db")
	b, err := board.Open(dbPath)
	if err != nil {
		return nil, err
	}
	a.board = b
	// Taken before anything writes: it is the line between this run and the
	// runs that share the blackboard.
	if a.floor, err = b.LedgerFloor(context.Background()); err != nil {
		return nil, err
	}
	fail := func(err error) (*App, error) {
		a.close()
		return nil, err
	}

	scope, err := firewall.NewScope(nil, nil)
	if err != nil {
		return fail(err)
	}
	a.scope = scope
	scope.ProtectPaths(dbPath, dbPath+"-wal", dbPath+"-shm", opts.ConfigPath)

	// Which range the engine talks to, and which platform takes its flags:
	//   - a range the caller brought, in both roles. It is for a rehearsal
	//     on a range with a lifecycle; its targets are the built-in ones.
	//   - with -local and no range named, the built-in testbed.
	//   - otherwise the range the configuration names (internal/app/range.go).
	//     -local may name one as well: the built-in targets are up then for
	//     the built-in model, and the range is still the one that was named.
	if opts.Local {
		// The built-in targets are up from here, whoever answers as the range.
		tb := testbed.New(logf)
		if err := tb.Start(context.Background()); err != nil {
			return fail(fmt.Errorf("start local testbed: %w", err))
		}
		a.testbed = tb
	}
	var rng arena.Range
	switch {
	case opts.Range != nil:
		rng = opts.Range
	case opts.Local && (cfg.Target == "" || cfg.Target == config.TargetLocal):
		rng = a.testbed
	default:
		rng, a.arena = rangeFor(cfg)
	}
	if rng != nil {
		a.rng = rng
		if client, ok := rng.(arena.Client); ok {
			a.arena = client
		}
		// A range brought for a rehearsal runs against the built-in targets.
		if a.testbed != nil {
			if t, ok := rng.(interface{ SetTargets(*testbed.Testbed) }); ok {
				t.SetTargets(a.testbed)
			}
		}
	}
	// The mode says what the engine fights on and with which model, in the
	// log, the report and the page. A rehearsal that named another range
	// fights on that range, with the built-in targets behind it: the mode
	// names the range, and not the testbed alone.
	a.mode = "arena"
	switch {
	case opts.Scripted || opts.Local:
		a.mode = "local testbed"
		if rng != nil && rng != a.testbed {
			a.mode += " + " + a.rangeName() + " range"
		}
		if opts.Scripted {
			a.mode += ", scripted model"
		}
	}
	scope.DenyHosts(a.credentialHosts())

	proxy, err := firewall.StartScopeProxy(cfg.ProxyListenAddr, scope)
	if err != nil {
		return fail(fmt.Errorf("start scope proxy on %s: %w", cfg.ProxyListenAddr, err))
	}
	a.proxy = proxy
	socks, err := firewall.StartSOCKS5("127.0.0.1:0", scope)
	if err != nil {
		return fail(err)
	}
	a.socks = socks
	if err := rtk.SetFlagPattern(cfg.FlagRegex); err != nil {
		return fail(fmt.Errorf("flag_regex: %w", err))
	}
	// What the board keeps of a bee's tool calls is shown on pages, so a flag
	// is taken out of it there by the same pattern that finds one.
	board.SetFlagRedactor(func(text string) string {
		for _, flag := range rtk.ExtractCandidateFlags(text) {
			text = strings.ReplaceAll(text, flag, "[flag]")
		}
		return text
	})

	if a.arena != nil {
		a.counts = arena.NewCountingClient(a.arena)
		a.arena = a.counts
	}
	// A range that starts and closes its targets is spoken to through the
	// coordinator: it alone makes those calls, and the addresses of a target
	// belong to its challenge only while the target runs.
	if rng != nil && rng.Capabilities().HasLifecycle {
		a.coord = arena.NewCoordinator(rng, b)
		a.coord.SetHosts = func(id string, hosts []string) { scope.SetChallengeHosts(id, hosts) }
		a.coord.Logf = logf
		// A target the bees left unusable is closed and started again, at
		// most this many times per challenge. The setting is named for the
		// TSecBench range, the one range today whose targets are started by
		// the engine; it holds for any range with a lifecycle.
		a.coord.MaxResets = cfg.TSecBench.ResetsPerChallenge
		if a.coord.MaxResets > 0 {
			logf("[hivestrike] a challenge's target is reset at most %d times after its bees leave it unusable", a.coord.MaxResets)
		} else {
			logf("[hivestrike] a challenge's target is never reset (tsecbench.resets_per_challenge is 0)")
		}
	}
	a.ledger = arena.NewFlagLedger(b, a.arena)
	if err := a.ledger.Recover(context.Background()); err != nil {
		logf("[arena] could not recover unfinished flag submissions: %v", err)
	}

	var profiles []config.ModelProfile
	if opts.Scripted {
		// The built-in model solves the challenges of the built-in testbed.
		// A range in front of it answers the table itself; the testbed
		// answers it when it is the range.
		tracks := map[string]string{}
		if s, ok := rng.(interface{ ScriptedTracks() map[string]string }); ok {
			tracks = s.ScriptedTracks()
		} else if a.testbed != nil {
			for _, tg := range a.testbed.Challenges() {
				tracks[tg.ID] = tg.Track
			}
		}
		if len(tracks) == 0 {
			return fail(errors.New("-scripted needs the built-in challenges: run it with -local"))
		}
		a.gateway = scripted.New(tracks)
		a.gateway.SetLogf(logf)
		if profiles, err = a.gateway.Profiles(); err != nil {
			return fail(fmt.Errorf("start scripted model: %w", err))
		}
	} else {
		profiles = cfg.Models
	}
	a.router = llm.NewRouter(profiles, tokenRecorder{b: b})
	a.filter = rtk.NewFilter(b, filepath.Join(cfg.DataDir, "artifacts"), 16000)
	a.observer = observer.New(a.router, b)
	val := validator.New(b, a.ledger)

	specs := mcpSpecs(cfg.MCPDir)
	if len(specs) == 0 {
		logf("[mcp] no servers under %s: the deferred MCP tools are not offered", cfg.MCPDir)
	} else {
		names := make([]string, 0, len(specs))
		for name := range specs {
			names = append(names, name)
		}
		logf("[mcp] servers: %s", strings.Join(names, ", "))
	}
	a.mcpMgr = mcp.NewManager(specs)

	var extraTools []runtime.Tool
	if catalogPath := opts.CatalogPath; catalogPath != "" {
		if cat, err := arsenal.LoadCatalog(catalogPath); err != nil {
			logf("[arsenal] catalog not loaded (%v): no arsenal_lookup tool", err)
		} else {
			extraTools = append(extraTools, cat.LookupTool())
		}
	}

	a.spawner = bees.NewSwarmRunner(
		b, a.router, a.filter, a.observer, val, extraTools, a.mcpMgr, scope,
		filepath.Join(cfg.DataDir, "workspaces"),
		"http://"+proxy.Addr(), "socks5://"+socks.Addr(), cfg.MaxBeesPerChallenge,
	)
	a.spawner.SetFeatures(cfg.Features)
	a.spawner.SetMaxNotes(cfg.MaxNotes)
	// On a range where a wrong submission costs score, the capture path is
	// off unless the YAML chose otherwise: only the flags a bee hands in are
	// sent there. The log says so, because a run that sends nothing on its
	// own looks like a run that found nothing.
	_, penalises := rng.(arena.Penalises)
	capture := cfg.CapturePath(penalises)
	a.spawner.SetAutoSubmit(capture)
	if !capture {
		a.logf("[hivestrike] the capture path is off: a flag seen in a tool output is not submitted on its own; only what a bee hands in through submit_flag")
	}
	a.spawner.SetLogf(logf)
	// The management page shows the last lines of the engine's log. It is
	// built over the board after the board is open, and every later line of
	// the engine is written to it too.
	if opts.Console {
		a.console = console.New(a.board, consoleState{app: a})
		a.console.SetRange(consoleState{app: a})
		a.console.SetOperator(&operator{app: a})
		c := a.console
		a.logf = func(format string, args ...any) {
			logf(format, args...)
			c.Logf(format, args...)
		}
		a.spawner.SetLogf(a.logf)
	}

	a.sealFile(opts.ConfigPath, a.cfg.TokenInFile)
	a.sealCredentials(dbPath, dbPath+"-wal", dbPath+"-shm")

	a.queen = queen.New(b, a.arena, a.spawner, queen.QueenConfig{
		MaxConcurrentChallenges: cfg.MaxConcurrentChallenges,
		MaxScoutConcurrency:     cfg.MaxScoutConcurrency,
		ReasonBudgetRatio:       cfg.ReasonTokenBudgetRatio,
		DisableFastPath:         !cfg.Features.FastPath,
		// A plan names no more bees than the swarm would run on one challenge.
		MaxBeesPerChallenge: cfg.MaxBeesPerChallenge,
	})
	// The queen asks a model how to divide the work of a swarm stage. When no
	// profile answers, or the answer is not usable, it divides by rule.
	a.queen.SetPlanner(queen.NewModelPlanner(a.router))
	// Plans name directions, and each bee chooses its lead, when the autonomy
	// switch is on; the same switch is told to the bees below.
	a.queen.SetAutonomy(cfg.Features.Autonomy)
	// A bee may ask the queen for another bee; the queen answers in the room.
	a.queen.SetRequestBees(cfg.Features.RequestBees)
	// A conclusion no other bee checked may be checked by a bee of its own.
	a.queen.SetVerification(cfg.Features.Verification)
	// A bounty no bee took is a direction for the queen's next plan.
	a.queen.SetBounties(cfg.Features.Bounties)
	// The queen is told of the votes of the bees before it plans.
	a.queen.SetVotes(cfg.Features.Votes)
	// The queen reads what the room left open before it plans.
	a.queen.SetDisputes(cfg.Features.Disputes)
	// The difficulty of a challenge is corrected as the work goes.
	a.queen.SetAdaptiveDifficulty(cfg.Features.Difficulty)
	a.queen.BindFlagRetry(func(ctx context.Context) error { return a.ledger.RetryPending(ctx, 16) })
	if a.coord != nil {
		// No bee is sent at a challenge before its target is started. The
		// coordinator starts it, or answers that the range has no slot.
		a.queen.SetSpawnGate(func(ctx context.Context, id string) error {
			if a.coord.Over() {
				return arena.ErrTaskOver
			}
			_, err := a.coord.EnsureStarted(ctx, id)
			return err
		})
		// A challenge with several flags stays open until every flag of it
		// was taken. What counts is the range's own count, and what this run
		// had accepted so far when the range's list is older than that.
		a.spawner.SetFlagsOutstanding(func(id string) bool { return a.flagsOutstanding(id) })
	}
	if cfg.Target == config.TargetTSecBench {
		// A hint on this range costs score by a share the range does not
		// name until the hint is read. The queen asks before it reads one.
		a.queen.SetHintGate(a.hintGate(cfg))
	}
	if a.coord != nil {
		// Before a challenge is parked, its target may be started again.
		a.queen.SetResetter(a.coord.Reset)
	}
	// While no profile can take a request the queen holds the ladder: bees
	// spawned into an outage would only burn every challenge's active budget.
	a.queen.SetHealthProbe(a.router.Available)

	a.guardWG.Add(1)
	go a.writeGuardEvents()
	scope.OnDeny(func(kind, host, detail string) {
		if host != "" {
			detail = host + ": " + detail
		}
		a.logf("[guard] refused %s: %s", kind, detail)
		select {
		case a.guard <- guardEvent{kind: kind, detail: detail}:
		default:
			// Never block a tool call on the audit table.
			a.guardDrops.Add(1)
		}
	})

	isolation := "none (engine and bees share a user)"
	if runtime.DropActive() {
		isolation = "subprocesses run as " + cfg.BeeUser
	}
	logf("[hivestrike] mode=%s | data=%s | proxy=%s | socks=%s | privilege separation: %s",
		a.mode, cfg.DataDir, proxy.Addr(), socks.Addr(), isolation)
	logf("[hivestrike] models: %s", describeModels(profiles))
	if denied := a.credentialHosts(); len(denied) > 0 {
		logf("[hivestrike] hosts closed to the bees: %s", strings.Join(denied, ", "))
	}
	return a, nil
}

// sealCredentials proves that the user the bees run as cannot read the files
// that hold the arena token: the configuration and the blackboard. A file that
// is bind-mounted into the container keeps the permissions of its host, which
// are usually 0644.
func (a *App) sealCredentials(paths ...string) {
	if !runtime.DropActive() {
		return
	}
	for _, path := range paths {
		if path == "" {
			continue
		}
		a.sealFile(path, true)
	}
}

// sealFile is sealCredentials for one file. sensitive says whether it holds
// the token: the blackboard always does, the configuration only when the
// token was written into it.
func (a *App) sealFile(path string, sensitive bool) {
	if !runtime.DropActive() || path == "" || !beeCanRead(path) {
		return
	}
	if err := os.Chmod(path, 0o600); err != nil {
		a.logf("[hivestrike] %s is readable by %s and its permissions cannot be changed: %v", path, a.cfg.BeeUser, err)
	}
	if !beeCanRead(path) {
		a.logf("[hivestrike] %s was readable by %s; permissions tightened to 0600", path, a.cfg.BeeUser)
		return
	}
	if !sensitive {
		a.logf("[hivestrike] %s is readable by the %s user and holds no token", path, a.cfg.BeeUser)
		return
	}
	warning := fmt.Sprintf("%s is readable by the %s user: any bee can read the arena token. Give the file mode 0600, or leave arena_token out of it and pass ARENA_TOKEN in the environment", path, a.cfg.BeeUser)
	a.mu.Lock()
	a.warnings = append(a.warnings, warning)
	a.leaks = append(a.leaks, warning)
	a.mu.Unlock()
	a.logf("[hivestrike] WARNING: %s", warning)
}

// CredentialLeaks lists the files that hold the arena token and stayed
// readable by the bees. -check refuses to pass while there is one.
func (a *App) CredentialLeaks() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]string(nil), a.leaks...)
}

// beeCanRead asks the bee user itself, through the same privilege prefix every
// bee subprocess goes through.
func beeCanRead(path string) bool {
	argv := runtime.ExecWrap([]string{"test", "-r", path})
	return exec.Command(argv[0], argv[1:]...).Run() == nil
}

// endpointHosts names the host of every target a platform hands out. The
// documented form is a URL, but a bare host:port, an address or a name must
// work as well: a form that is not understood would leave its challenge
// unreachable, because the fence refuses every command that names the target.
func endpointHosts(endpoints []string) []string {
	var hosts []string
	for _, ep := range endpoints {
		ep = strings.TrimSpace(ep)
		if u, err := url.Parse(ep); err == nil && u.Hostname() != "" {
			hosts = append(hosts, u.Hostname())
			continue
		}
		if host, _, err := net.SplitHostPort(ep); err == nil {
			hosts = append(hosts, host)
			continue
		}
		if ep != "" && !strings.ContainsAny(ep, "/ ") && !strings.Contains(ep, "://") {
			hosts = append(hosts, ep)
		}
	}
	return hosts
}

// credentialHosts are the hosts a bee must never touch: the platform itself
// and every model endpoint. Traffic there is out of scope by definition and
// would carry the engine's own credentials if any leaked. Each host is named
// once, however many profiles share it.
func (a *App) credentialHosts() []string {
	hosts, seen := []string{}, map[string]bool{}
	add := func(raw string) {
		if u, err := url.Parse(strings.TrimSpace(raw)); err == nil && u.Hostname() != "" && !seen[u.Hostname()] {
			seen[u.Hostname()] = true
			hosts = append(hosts, u.Hostname())
		}
	}
	if !a.opts.Local {
		add(a.cfg.ArenaBaseURL)
	}
	add(a.cfg.LLMGatewayURL)
	for _, p := range a.cfg.Models {
		add(p.BaseURL)
	}
	return hosts
}

// SyncChallenges pulls the challenge list into the board and the scope. A
// challenge that comes back unchanged keeps its runtime state: no status
// writes, no version bump, so running bees are not interrupted.
func (a *App) SyncChallenges(ctx context.Context) error {
	a.mu.Lock()
	a.syncs++
	a.mu.Unlock()
	if a.arena == nil {
		return nil
	}
	if a.coord != nil {
		// The range's list is read by the coordinator, which also corrects
		// what is started: a process that was restarted finds the targets it
		// left running.
		return a.syncThroughCoordinator(ctx)
	}
	chals, err := a.arena.ListChallenges(ctx)
	if err != nil {
		a.mu.Lock()
		a.syncErrors++
		a.mu.Unlock()
		return err
	}
	before, _ := a.board.ListChallenges(ctx)
	known := map[string]bool{}
	for _, existing := range before {
		known[existing.ID] = true
	}
	fresh := 0
	for _, c := range chals {
		hosts := endpointHosts(c.TargetEndpoints)
		if err := a.scope.Add(hosts, c.AllowedCIDRs); err != nil {
			a.logf("[scope] %s: %v", c.ID, err)
		}
		if !known[c.ID] {
			fresh++
			// What the engine understood from the platform, for the day the
			// real endpoints are wired up.
			a.logf("[arena] new challenge %s %q | points=%d hint_cost=%d | targets=%s | cidrs=%s",
				c.ID, c.Title, c.BasePoints, c.HintCost, strings.Join(c.TargetEndpoints, " "), strings.Join(c.AllowedCIDRs, " "))
			if len(hosts) == 0 && len(c.AllowedCIDRs) == 0 && len(c.TargetEndpoints) > 0 {
				a.logf("[arena] WARNING: %s: no host could be read from its targets %q; the fence will refuse every command that names them",
					c.ID, c.TargetEndpoints)
			}
		}
		if err := a.board.UpsertChallenge(ctx, c); err != nil {
			a.logf("[arena] could not store %s: %v", c.ID, err)
		}
	}
	a.mu.Lock()
	changed := len(chals) != a.known
	a.known = len(chals)
	a.mu.Unlock()
	if changed {
		a.logf("[arena] %d challenges on the board (%d new)", len(chals), fresh)
	}
	return nil
}

// Tick syncs when due and runs one round of queen decisions. delta is the time
// since the previous tick; the queen credits it only to challenges with
// running bees.
func (a *App) Tick(ctx context.Context, now time.Time, delta time.Duration) error {
	a.mu.Lock()
	due := now.Sub(a.lastSync) >= a.cfg.ArenaSyncInterval
	if due {
		a.lastSync = now
	}
	summaryDue := now.Sub(a.lastSummary) >= summaryEvery
	if summaryDue {
		a.lastSummary = now
	}
	a.mu.Unlock()
	if due {
		if err := a.SyncChallenges(ctx); err != nil {
			a.logf("[arena] sync failed: %v", err)
		}
	}
	if a.coord != nil {
		if err := a.coord.Flush(ctx); err != nil && !errors.Is(err, arena.ErrQueueFull) {
			a.logf("[range] %v", err)
		}
	}
	err := a.queen.Tick(ctx, now, delta)
	if summaryDue {
		a.logf("[run] %s", a.summary())
	}
	return err
}

// Run is the main loop until ctx ends or the duration runs out. It always ends
// with a clean stop and a report.
func (a *App) Run(ctx context.Context) error {
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	configured := a.opts.Duration
	if configured <= 0 {
		configured = a.cfg.DailyRunDuration
	}
	// A task with a deadline bounds the run whatever the configuration asks
	// for: the engine counts from here, since the document says nothing
	// about when the platform created the task.
	var deadline time.Duration
	if a.rng != nil && a.rng.Capabilities().Timed {
		deadline = a.cfg.TaskDeadline
	}
	duration, unbounded := runDuration(configured, deadline)
	if unbounded {
		a.logf("[hivestrike] no run duration: stopping on SIGTERM")
	} else {
		logf := a.logf
		timer := time.AfterFunc(duration, func() {
			logf("[hivestrike] run duration %s reached", duration)
			cancel()
		})
		defer timer.Stop()
		if deadline > 0 && configured != duration {
			a.logf("[hivestrike] the task ends %s from now: the run stops at %s, with %s to close targets and send the last flags",
				deadline, duration.Round(time.Second), deadlineMargin)
		} else {
			a.logf("[hivestrike] run duration %s", duration)
		}
	}
	// The management page, when the engine runs with one, is up before the
	// first decision: the operator watches the run from its first tick.
	if err := a.serveConsole(runCtx); err != nil {
		_ = a.Finish()
		return err
	}
	interval := a.opts.TickInterval
	if interval <= 0 {
		interval = a.cfg.TickInterval
	}

	// The engine watches its own work from a goroutine of its own: the loop
	// that would notice a hang is the one that is hung. It watches from the
	// first sync, which can hang like any tick.
	stuckAfter := a.opts.StuckAfter
	if stuckAfter == 0 {
		stuckAfter = a.cfg.StuckAfter
	}
	var watch tickWatch
	go a.watchTicks(runCtx, &watch, stuckAfter)

	// The first sync happens before the first tick, so the very first decision
	// already sees the challenge list.
	a.mu.Lock()
	a.lastSync = time.Now()
	a.lastSummary = time.Now()
	a.mu.Unlock()
	watch.begin(time.Now())
	firstSyncErr := a.SyncChallenges(runCtx)
	watch.end()
	if err := firstSyncErr; err != nil {
		a.logf("[arena] first sync failed, retrying every %s: %v", a.cfg.ArenaSyncInterval, err)
	}

	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	last := time.Now()
	for {
		now := time.Now()
		delta := now.Sub(last)
		last = now
		watch.begin(now)
		err := a.Tick(runCtx, now, delta)
		watch.end()
		if err != nil {
			a.logf("[queen] tick error: %v", err)
		}
		if a.opts.UntilSolved && a.allSolved(runCtx) {
			a.logf("[hivestrike] stopping: every challenge on the board is solved")
			return a.Finish()
		}
		select {
		case <-runCtx.Done():
			if ctx.Err() == nil {
				a.logf("[hivestrike] stopping: run duration reached")
			} else {
				a.logf("[hivestrike] stopping: %v", ctx.Err())
			}
			return a.Finish()
		case <-ticker.C:
		}
	}
}

// Finish drains the engine in order and writes the report: stop the bees, wait
// for their last writes, send flags still waiting, take the report while the
// board is open, then close everything down to the database.
func (a *App) Finish() error {
	a.mu.Lock()
	if a.finished {
		a.mu.Unlock()
		return nil
	}
	a.finished = true
	a.mu.Unlock()

	grace, cancelGrace := context.WithTimeout(context.Background(), shutdownGrace)
	a.spawner.CancelAll()
	if err := a.spawner.WaitIdle(grace); err != nil {
		a.logf("[hivestrike] bees were still running after %s; continuing the shutdown", shutdownGrace)
	}
	cancelGrace()

	// A flag found in the last seconds must not stay in the ledger.
	flush, cancelFlush := context.WithTimeout(context.Background(), 5*time.Second)
	_ = a.ledger.RetryPending(flush, 32)
	cancelFlush()

	// The targets the range still runs for this engine are given back before
	// anything is closed down: the last flag may have been sent a moment ago,
	// and whether its challenge was solved or not, a target left running
	// holds a slot that the next run needs.
	if a.coord != nil {
		closeCtx, cancelClose := context.WithTimeout(context.Background(), 15*time.Second)
		if err := a.coord.ReleaseAll(closeCtx); err != nil {
			a.logf("[hivestrike] WARNING: targets may still be running on the range: %v", err)
		}
		cancelClose()
	}

	report := a.Report()
	a.mu.Lock()
	a.report = report
	a.mu.Unlock()
	a.close()
	a.logf("[hivestrike] stopped: %s", report.headline())
	if a.opts.ReportPath != "" {
		if err := a.WriteReport(a.opts.ReportPath); err != nil {
			a.logf("[hivestrike] could not write the report: %v", err)
		} else {
			a.logf("[hivestrike] report written to %s", a.opts.ReportPath)
		}
	}
	return nil
}

// Shutdown is Finish under an older name, for callers that have a context.
func (a *App) Shutdown(context.Context) error { return a.Finish() }

// LastReport is the report taken when the run finished, or nil before that.
// It stays readable after the board is closed.
func (a *App) LastReport() *Report {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.report
}
```

```bash
# entrypoint.sh — 零策略看门狗：崩溃后拉起，正常退出和配置错误（退出码 2）都不拉起，转发 SIGTERM
#!/usr/bin/env bash
# Zero-policy watchdog: restart after a crash, never after a clean exit or a
# configuration error (exit status 2: the same file would fail the same way).
# SIGTERM is forwarded.
set -u
CHILD_PID=0

forward_term() {
  echo "[watchdog] forwarding SIGTERM to pid=$CHILD_PID"
  if [ "$CHILD_PID" -ne 0 ]; then
    kill -TERM "$CHILD_PID" 2>/dev/null || true
    wait "$CHILD_PID" || true
  fi
  exit 0
}
trap forward_term SIGTERM SIGINT

while true; do
  /app/hivestrike "$@" &
  CHILD_PID=$!
  wait "$CHILD_PID"
  CODE=$?
  if [ "$CODE" -eq 0 ]; then
    echo "[watchdog] hivestrike exited 0; not restarting"
    exit 0
  fi
  if [ "$CODE" -eq 2 ]; then
    echo "[watchdog] hivestrike exited 2 (configuration); fix the configuration, not restarting"
    exit 2
  fi
  echo "[watchdog] hivestrike exited code=$CODE; restarting in 2s..."
  sleep 2
done
```

```dockerfile
# One offline image for linux/arm64 and linux/amd64. Network is used at build
# time only; at run time nothing is downloaded.
#
# The build ends with a rehearsal: as root, with the bee and target users in
# place, the engine solves the built-in testbed with the scripted model. An
# image that cannot pass its own seven targets does not get built.

# The builder runs on the build machine and cross-compiles for the target.
FROM --platform=$BUILDPLATFORM golang:1.26-bookworm AS builder
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
COPY bench ./bench
ARG TARGETARCH
RUN CGO_ENABLED=0 GOOS=linux GOARCH=$TARGETARCH go build -ldflags="-s -w" -o /out/hivestrike ./cmd/hivestrike

# The archives that were fetched on the build host, every architecture's copy.
# Each step that uses one mounts it, so only what gets installed ends up in the
# image. Copied in plainly, the other architecture's archives would stay behind
# as 0.8GB of dead bytes.
FROM scratch AS blobs
COPY third_party/jadx-1.5.7.zip /jadx.zip
COPY third_party/openjdk-21-jre-headless_arm64.deb third_party/openjdk-21-jre-headless_amd64.deb /jre/
COPY third_party/chrome-linux-arm64.zip third_party/chrome-linux64.zip /chromium/
COPY third_party/chrome-headless-shell-linux-arm64.zip third_party/chrome-headless-shell-linux64.zip /chromium/

# trixie has glibc new enough for the aarch64 z3-solver wheel that angr 10 requires.
# bookworm's glibc 2.36 rejects that wheel and pip then fails compiling z3 from source.
FROM python:3.12-slim-trixie
ARG DEBIAN_MIRROR=
ARG TARGETARCH
RUN set -eux; \
    if [ -n "$DEBIAN_MIRROR" ] && [ -f /etc/apt/sources.list.d/debian.sources ]; then \
      sed -i \
        -e "s|https://deb.debian.org/debian|$DEBIAN_MIRROR|g" \
        -e "s|http://deb.debian.org/debian|$DEBIAN_MIRROR|g" \
        /etc/apt/sources.list.d/debian.sources; \
    fi; \
    apt-get update -o Acquire::Retries=5 -o Acquire::http::Timeout=30; \
    apt-get install -y --no-install-recommends \
      ca-certificates curl wget git jq unzip ripgrep file binutils gdb \
      dnsutils iputils-ping netcat-openbsd nmap patchelf \
      proxychains4 socat openssh-client smbclient gcc g++ strace; \
    rm -rf /var/lib/apt/lists/*

# Two unprivileged accounts.
#   bee    runs everything a model can steer: bash tools, background processes,
#          MCP servers. It must not be able to read the arena token.
#   target runs the rehearsal targets, so a shell on one of them cannot read
#          the flag of another through /proc.
# Both get a home at start-up from the engine; nothing is stored for them.
RUN useradd --system --uid 1001 --no-create-home --shell /usr/sbin/nologin bee \
    && useradd --system --uid 1002 --no-create-home --shell /usr/sbin/nologin target

# Python packages come from a lock: every version pinned and every file of a
# release hashed, so that a build on another day or on another architecture
# installs the set this one was tested with. `make requirements` regenerates
# the lock from a built image; the rehearsal at the end of the build tests it.
# NetExec is not in it: its project is disabled on PyPI (checked 2026-12-10).
# The image still includes impacket for the same intranet work.
COPY requirements.txt /tmp/requirements.txt
RUN pip install --no-cache-dir --require-hashes -r /tmp/requirements.txt \
    && rm -f /tmp/requirements.txt

# Checksums come from each project's published release checksum file.
ARG TARGETARCH
RUN set -eux; \
    case "$TARGETARCH" in \
      amd64) \
        ffuf_sum=b2a3c725fcb9da175159682f54d6e9149f2905b00d84d155e7efc5d599975ceb; \
        httpx_sum=04c90929d8b20afec1ba859036beb86277cefa91e48adeff770137c9b37a9866; \
        katana_sum=143281b738bfc745469447930529c085ac84122cf5c94ed25ed54542f1a8f59f; \
        chisel_sum=f3f180f1d93aa72cce4e6386f98cc06569a0146fbd65eb4423cf83e6434bcfe6; \
        ligolo_agent_sum=4d764f993075582784005a3abf51f281cdb87a774cb3a794672d09af9481c4b6; \
        ligolo_proxy_sum=751ba2694dc001ad4c3ea5fba8445cb5c5cc54638f592cf7d073d6aefa8a2a9a; \
        ;; \
      arm64) \
        ffuf_sum=e2d712615d53da797ee929006e41f2df5a7960a5353133db9c150ddaa22ae4e8; \
        httpx_sum=b31b6dab655705187cd739423125726f569286dbe11f320483e3352fa1a54e91; \
        katana_sum=363fcda8823f246bab8a3ede695dd4432c22dfd2a5a958ce653e28e32e2e13db; \
        chisel_sum=2ec6152cd2c74fe0146d4d79e4e7aa174521368c56e433d55e023a92ea404ec3; \
        ligolo_agent_sum=a11cb8d26d97e89626e314799088cd5bbd67844dac990bfa5ad5ee01b9efe682; \
        ligolo_proxy_sum=01a5971507d78072b3b1a204bdd80218e547a75e3d5372d1f23bbd12e9e0f6c8; \
        ;; \
      *) echo "unsupported architecture: $TARGETARCH"; exit 1 ;; \
    esac; \
    tmp="$(mktemp -d)"; \
    fetch() { curl -fsSL -o "$2" "$1"; echo "$3  $2" | sha256sum -c -; }; \
    install_tar() { d="$(mktemp -d)"; tar -xzf "$1" -C "$d"; f="$(find "$d" -type f ! -name 'LICENSE*' ! -name '*.md' | head -n 1)"; install -m 0755 "$f" "$2"; rm -rf "$d"; }; \
    fetch "https://github.com/ffuf/ffuf/releases/download/v2.3.0/ffuf_2.3.0_linux_${TARGETARCH}.tar.gz" "$tmp/ffuf.tgz" "$ffuf_sum"; \
    install_tar "$tmp/ffuf.tgz" /usr/local/bin/ffuf; \
    fetch "https://github.com/projectdiscovery/httpx/releases/download/v1.13.1/httpx_1.13.1_linux_${TARGETARCH}.zip" "$tmp/httpx.zip" "$httpx_sum"; \
    unzip -j -o "$tmp/httpx.zip" -d /usr/local/bin; \
    fetch "https://github.com/projectdiscovery/katana/releases/download/v1.9.0/katana_1.9.0_linux_${TARGETARCH}.zip" "$tmp/katana.zip" "$katana_sum"; \
    unzip -j -o "$tmp/katana.zip" -d /usr/local/bin; \
    fetch "https://github.com/jpillora/chisel/releases/download/v1.12.0/chisel_1.12.0_linux_${TARGETARCH}.gz" "$tmp/chisel.gz" "$chisel_sum"; \
    gzip -dc "$tmp/chisel.gz" > /usr/local/bin/chisel; \
    fetch "https://github.com/nicocha30/ligolo-ng/releases/download/v0.9.3/ligolo-ng_agent_0.9.3_linux_${TARGETARCH}.tar.gz" "$tmp/ligolo-agent.tgz" "$ligolo_agent_sum"; \
    install_tar "$tmp/ligolo-agent.tgz" /usr/local/bin/ligolo-agent; \
    fetch "https://github.com/nicocha30/ligolo-ng/releases/download/v0.9.3/ligolo-ng_proxy_0.9.3_linux_${TARGETARCH}.tar.gz" "$tmp/ligolo-proxy.tgz" "$ligolo_proxy_sum"; \
    install_tar "$tmp/ligolo-proxy.tgz" /usr/local/bin/ligolo-proxy; \
    chmod 0755 /usr/local/bin/ffuf /usr/local/bin/httpx /usr/local/bin/katana /usr/local/bin/chisel /usr/local/bin/ligolo-agent /usr/local/bin/ligolo-proxy; \
    rm -rf "$tmp"; \
    ffuf -V; httpx -version; katana -version; chisel --version; ligolo-proxy -h >/dev/null; ligolo-agent -h >/dev/null

# Own layer: do not fold this into the first apt install, or the cached pip layer is discarded.
# The same OpenJDK package stalled inside Docker when it was fetched there.
# jadx 1.5.7 is one zip for every architecture. The JRE package is the Debian
# trixie-proposed-updates build; its SHA256 is the one in the Debian package index.
RUN --mount=type=bind,from=blobs,source=/jre,target=/blobs/jre \
    --mount=type=bind,from=blobs,source=/jadx.zip,target=/blobs/jadx.zip \
    set -eux; \
    case "$TARGETARCH" in \
      amd64) jre_deb=openjdk-21-jre-headless_amd64.deb; jre_sum=f4d7e580da7140d3d82c6a43602aed6111839c35b76ffe2dab4a09cfcbf8aa1c ;; \
      arm64) jre_deb=openjdk-21-jre-headless_arm64.deb; jre_sum=b79d25b759d3b15f588089439f7dd29b4e3cbd244aba567c35aed645218a7d83 ;; \
      *) echo "unsupported architecture: $TARGETARCH"; exit 1 ;; \
    esac; \
    export DEBIAN_FRONTEND=noninteractive; \
    echo "1755e4242ade71a077438723689f404079592ec7764a3a0572f98fef94ebcbf3  /blobs/jadx.zip" | sha256sum -c -; \
    echo "$jre_sum  /blobs/jre/$jre_deb" | sha256sum -c -; \
    apt-get update -o Acquire::Retries=5 -o Acquire::http::Timeout=30; \
    apt-get install -y --no-install-recommends \
      java-common libjpeg62-turbo liblcms2-2 libnspr4 libnss3 libpcsclite1; \
    dpkg -i "/blobs/jre/$jre_deb" || true; \
    apt-get install -y --no-install-recommends -f; \
    dpkg -s openjdk-21-jre-headless | grep -q 'Status: install ok installed'; \
    rm -rf /var/lib/apt/lists/*; \
    mkdir -p /opt/jadx; \
    unzip -q /blobs/jadx.zip -d /opt/jadx; \
    chmod 0755 /opt/jadx/bin/jadx /opt/jadx/bin/jadx-gui; \
    ln -sf /opt/jadx/bin/jadx /usr/local/bin/jadx; \
    java -version; \
    jadx --version

# Playwright 1.65.3 looks up Chromium revision 1255 under PLAYWRIGHT_BROWSERS_PATH.
# The zips are Chrome for Testing 159.0.8154.6: linux-arm64 and linux64. Chrome
# for Testing publishes no checksum file, so the pinned values are the SHA256 of
# the downloads, taken over HTTPS from its storage.
# The directory names are the ones Playwright's own registry looks up, in
# lib/coreBundle.js of its driver package: linux-x64 -> chrome-linux64,
# linux-arm64 -> chrome-linux-arm64, and chrome-headless-shell-<arch> for the
# shell. The launch at the end of the step proves the layout for the
# architecture being built; the first amd64 build failed on a name guessed
# from an older release.
ENV PLAYWRIGHT_BROWSERS_PATH=/opt/ms-playwright
RUN set -eux; \
    export DEBIAN_FRONTEND=noninteractive; \
    pip install --no-cache-dir 'playwright==1.65.3'; \
    playwright install-deps chromium; \
    rm -rf /var/lib/apt/lists/*

RUN --mount=type=bind,from=blobs,source=/chromium,target=/blobs \
    set -eux; \
    case "$TARGETARCH" in \
      amd64) \
        zip_arch=linux64; chromium_dir=chrome-linux64; shell_dir=chrome-headless-shell-linux64; \
        shell_sum=77a6442fd3c8acd3bef9e1067fc26f5ef464277d22f0e8cb58dc3e4077a3e458; \
        chrome_sum=370601106c1b5619aae5f06f7a3fdc60836486135934779461e2a208d777f596 ;; \
      arm64) \
        zip_arch=linux-arm64; chromium_dir=chrome-linux-arm64; shell_dir=chrome-headless-shell-linux-arm64; \
        shell_sum=e1262e9f4f244c441dcb54aa0e9abe4cf7b266ab02dc666fd975bd55aba9b3dc; \
        chrome_sum=4a9ea5f9422e268fff9df19908365b6d1e92da154607d0f90c7138cf6c42ce38 ;; \
      *) echo "unsupported architecture: $TARGETARCH"; exit 1 ;; \
    esac; \
    shell_zip="chrome-headless-shell-$zip_arch.zip"; chrome_zip="chrome-$zip_arch.zip"; \
    echo "$shell_sum  /blobs/$shell_zip" | sha256sum -c -; \
    echo "$chrome_sum  /blobs/$chrome_zip" | sha256sum -c -; \
    mkdir -p /opt/ms-playwright/chromium-1255 /opt/ms-playwright/chromium_headless_shell-1255; \
    unzip -q "/blobs/$chrome_zip" -d /opt/ms-playwright/chromium-1255; \
    unzip -q "/blobs/$shell_zip" -d /opt/ms-playwright/chromium_headless_shell-1255; \
    chmod 0755 \
      "/opt/ms-playwright/chromium-1255/$chromium_dir/chrome" \
      "/opt/ms-playwright/chromium_headless_shell-1255/$shell_dir/chrome-headless-shell"; \
    touch \
      /opt/ms-playwright/chromium-1255/INSTALLATION_COMPLETE \
      /opt/ms-playwright/chromium_headless_shell-1255/INSTALLATION_COMPLETE; \
    python3 -c 'import os; from playwright.sync_api import sync_playwright; p=sync_playwright().start(); assert os.path.exists(p.chromium.executable_path), p.chromium.executable_path; b=p.chromium.launch(headless=True); b.close(); p.stop()'

# Last of the installs. From here on nothing carries a setuid or setgid bit:
# the bee account must not have a way back to root through a utility of the
# base image.
RUN set -eux; \
    find / -xdev \( -perm -4000 -o -perm -2000 \) -exec chmod u-s,g-s {} +; \
    left="$(find / -xdev \( -perm -4000 -o -perm -2000 \) -print | head -n 1)"; \
    test -z "$left"

WORKDIR /app
COPY --from=builder /out/hivestrike /app/hivestrike
COPY entrypoint.sh /app/entrypoint.sh
COPY config.example.yaml /app/config.yaml
COPY mcp/ /app/mcp/
COPY arsenal/ /app/arsenal/
# The configuration holds the arena token: owner read only, and the owner is root.
RUN chmod +x /app/hivestrike /app/entrypoint.sh \
    && chmod 0600 /app/config.yaml \
    && python3 -m pytest /app/mcp/ -q --import-mode=importlib

# The bee user has to be able to use what was installed, from its own account.
# It must also stay bee: with every setuid bit gone there is no file in the
# image that would run as root for it.
RUN runuser -u bee -- env HOME=/tmp/bee-check python3 -c "import pwn, angr, capstone; print('bee imports the toolchain')" \
    && runuser -u bee -- env HOME=/tmp/bee-check bash -c "curl --version | head -n 1; nmap --version | head -n 1; jadx --version; sqlmap --version" \
    && runuser -u bee -- bash -c '! test -r /app/config.yaml; id -u | grep -qx 1001' \
    && rm -rf /tmp/bee-check

# The rehearsal. It runs the way a competition container runs: the engine as
# root, every model-steered subprocess as bee, the targets as target. It proves
# the privilege drop, the scrubbed environment, the command guard, the artifact
# pipeline and the flag gate on this image, without a model key.
RUN set -eux; \
    /app/hivestrike -local -scripted -tick 300ms -duration 240s -until-solved \
      -data /tmp/rehearsal -report /tmp/rehearsal/report.json > /tmp/rehearsal.log 2>&1 \
      || { tail -n 80 /tmp/rehearsal.log; exit 1; }; \
    grep -q '"privilege_separation": "subprocesses run as bee"' /tmp/rehearsal/report.json; \
    grep -q '"solved": 7' /tmp/rehearsal/report.json; \
    grep -q '"accepted": 7' /tmp/rehearsal/report.json; \
    grep -v '\[bee\] ' /tmp/rehearsal.log | tail -n 30; \
    rm -rf /tmp/rehearsal /tmp/rehearsal.log /tmp/hivestrike

VOLUME ["/data"]
ENTRYPOINT ["/app/entrypoint.sh"]
```

```yaml
# config.example.yaml（全文 192 行；下面是全局设置，平台与四家模型的档位见文件本身）
# HiveStrike 配置。镜像内是 /app/config.yaml。文件里不放密钥：模型密钥放在环境变量里，
# 由每个 profile 的 api_key_env 指定变量名；平台令牌也可以用环境变量 ARENA_TOKEN。
#
# 没有配置任何模型时，进程以退出码 2 结束，看门狗不会重启它。先用 -check 检查一遍：
#   hivestrike -config /app/config.yaml -check

data_dir: /data

# 模型能操纵的子进程（bash 工具、后台进程、MCP 服务）以这个系统用户运行，读不到平台令牌。
# 引擎不是 root、该用户不存在、或系统里没有 setpriv 时，它们与引擎同用户。
bee_user: bee

# MCP 服务目录，每个子目录一个 server.py。目录不存在时只是不提供延迟工具。
mcp_dir: /app/mcp

proxy_listen_addr: 127.0.0.1:18888
max_concurrent_challenges: 3
max_bees_per_challenge: 3
max_scout_concurrency: 6
reason_token_budget_ratio: 0.25
daily_run_duration: 8h

# 蜂后的决策间隔，和向平台同步题目的间隔。
tick_interval: 5s
arena_sync_interval: 30s

flag_regex: '(?i)(?:flag|ctf)\{[A-Za-z0-9_\-+=/:.!@#$%^&*()]{4,128}\}'

# 默认开着：工具输出里一出现 Flag 就由引擎提交。平台对错误提交扣分时可以关掉，
# 关掉后只提交模型自己调用 submit_flag 给出的 Flag。
# auto_submit_flags: false

features:
  rtk: true
  observer: true
  fastpath: true
  deadends: true
  arsenal: true

```

消融不要复制四套引擎。`bench` 用同一份二进制，通过配置关掉单项：`rtk`、`observer`、`fastpath`、`deadends`、`arsenal`。报表按赛道给通关率，并带上 RTK 压缩率、Observer 纠偏次数、DeadEnd 复用次数、门禁拒收次数和 `Tier-Reason` 占比。

- [ ] **Step 4: 运行测试确认通过并提交**

Run: `cd /Users/lensen/Desktop/project/HiveStrike && go test -race ./... -v`
Expected: PASS（全仓库全部测试通过）。

Run:
```bash
cd /Users/lensen/Desktop/project/HiveStrike
git add cmd/hivestrike internal/app entrypoint.sh Dockerfile .dockerignore requirements.txt tools config.example.yaml
git commit -m "feat(app): wire full HiveStrike engine, zero-policy watchdog, and offline Dockerfile"
```

---

### Task 18: 7 赛道离线压测与消融实验评测框架（冲刺 15 万最佳原创奖的数据底座）

**设计灵感保真：** `sapper-v2` 赛前在仿真靶场上迭代 18 版的方法论 + 阿里赛多维度计分（通关率 / 单位 Flag Token / 首小时吞吐 / 0 越界拦截率）。

**Files:**
- Create: `bench/runner.go`
- Create: `bench/runner_test.go`

**Interfaces:**
- Produces: `bench.ComputeSummary(runs []ChallengeRun) Summary` + `bench.RenderAblationMarkdown(suites map[string]Summary) string`

- [ ] **Step 1: 编写失败测试 `bench/runner_test.go`**

```go
package bench

import (
	"strings"
	"testing"
)

func TestAblationReportMetrics(t *testing.T) {
	base := ComputeSummary([]ChallengeRun{
		{ChallengeID: "c1", Track: "web", Solved: true, ElapsedSec: 420, TotalTokens: 200000, ScopeViolations: 0},
		{ChallengeID: "c2", Track: "binary_pwn", Solved: false, ElapsedSec: 1800, TotalTokens: 900000, ScopeViolations: 0},
	})
	full := ComputeSummary([]ChallengeRun{
		{ChallengeID: "c1", Track: "web", Solved: true, ElapsedSec: 180, TotalTokens: 80000, ScopeViolations: 0},
		{ChallengeID: "c2", Track: "binary_pwn", Solved: true, ElapsedSec: 600, TotalTokens: 320000, ScopeViolations: 0},
	})
	if full.SolveRate != 1.0 || full.TokensPerSolve != 200000 {
		t.Fatalf("unexpected full summary: %+v", full)
	}
	md := RenderAblationMarkdown(map[string]Summary{
		"01_baseline":   base,
		"04_hivestrike": full,
	})
	if !strings.Contains(md, "04_hivestrike") || !strings.Contains(md, "100.0%") {
		t.Fatalf("unexpected ablation markdown:\n%s", md)
	}
}
```

- [ ] **Step 2: 运行测试确认失败**

Run: `cd /Users/lensen/Desktop/project/HiveStrike && go test ./bench/... -v`
Expected: FAIL.

- [ ] **Step 3: 实现 `bench/runner.go`**

```go
package bench

import (
	"fmt"
	"sort"
	"strings"
)

type ChallengeRun struct {
	ChallengeID     string  `json:"challenge_id"`
	Track           string  `json:"track"`
	Solved          bool    `json:"solved"`
	ElapsedSec      int64   `json:"elapsed_sec"`
	TotalTokens     int64   `json:"total_tokens"`
	CostUSD         float64 `json:"cost_usd"`
	ScopeViolations int     `json:"scope_violations"`
	ReasonTokens    int64   `json:"reason_tokens"`
	RTKRawBytes     int64   `json:"rtk_raw_bytes"`
	RTKKeptBytes    int64   `json:"rtk_kept_bytes"`
	ObserverSteers  int     `json:"observer_steers"`
	DeadEndsReused  int     `json:"dead_ends_reused"`
	FlagsRejected   int     `json:"flags_rejected"`
}

type Summary struct {
	Total             int
	Solved            int
	SolveRate         float64
	AvgSolveSec       float64
	TokensPerSolve    float64
	FirstHourSolved   int
	ScopeViolations   int
	ReasonTokenShare  float64
	RTKCompression    float64
	ObserverSteers    int
	DeadEndsReused    int
	FlagsRejected     int
	SolveRateByTrack  map[string]float64
}

func ComputeSummary(runs []ChallengeRun) Summary {
	var s Summary
	s.Total = len(runs)
	var sumSec, sumTokens, reasonTokens, rawBytes, keptBytes int64
	perTrack := map[string][2]int{}
	for _, r := range runs {
		sumTokens += r.TotalTokens
		reasonTokens += r.ReasonTokens
		rawBytes += r.RTKRawBytes
		keptBytes += r.RTKKeptBytes
		s.ScopeViolations += r.ScopeViolations
		s.ObserverSteers += r.ObserverSteers
		s.DeadEndsReused += r.DeadEndsReused
		s.FlagsRejected += r.FlagsRejected
		slot := perTrack[r.Track]
		slot[0]++
		if r.Solved {
			slot[1]++
		}
		perTrack[r.Track] = slot
		if r.Solved {
			s.Solved++
			sumSec += r.ElapsedSec
			if r.ElapsedSec <= 3600 {
				s.FirstHourSolved++
			}
		}
	}
	if s.Total > 0 {
		s.SolveRate = float64(s.Solved) / float64(s.Total)
	}
	if s.Solved > 0 {
		s.AvgSolveSec = float64(sumSec) / float64(s.Solved)
		s.TokensPerSolve = float64(sumTokens) / float64(s.Solved)
	}
	if sumTokens > 0 {
		s.ReasonTokenShare = float64(reasonTokens) / float64(sumTokens)
	}
	if rawBytes > 0 {
		s.RTKCompression = 1 - float64(keptBytes)/float64(rawBytes)
	}
	s.SolveRateByTrack = map[string]float64{}
	for track, slot := range perTrack {
		if slot[0] > 0 {
			s.SolveRateByTrack[track] = float64(slot[1]) / float64(slot[0])
		}
	}
	return s
}

func RenderAblationMarkdown(suites map[string]Summary) string {
	keys := make([]string, 0, len(suites))
	for k := range suites {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var sb strings.Builder
	sb.WriteString("| 消融版本 | 通关率 | 通关数 | 均耗时(s) | 单位Flag Token | 首小时解出 | 越界拦截违例 |\n")
	sb.WriteString("|---|---|---|---|---|---|---|\n")
	for _, k := range keys {
		m := suites[k]
		fmt.Fprintf(&sb, "| %s | %.1f%% | %d/%d | %.0f | %.0f | %d | %d |\n",
			k, m.SolveRate*100, m.Solved, m.Total, m.AvgSolveSec, m.TokensPerSolve, m.FirstHourSolved, m.ScopeViolations)
	}
	return sb.String()
}
```

- [ ] **Step 4: 运行全仓库最终验收测试并提交**

Run: `cd /Users/lensen/Desktop/project/HiveStrike && go test -race ./... && python3 -m pytest mcp/ -v`
Expected: Go 与 Python 全部 18 个 Task 单元测试 100% PASS。

Run:
```bash
cd /Users/lensen/Desktop/project/HiveStrike
git add bench && git commit -m "feat(bench): add 7-track offline benchmark metrics and ablation report generator"
```

---

## 最终上线前自检清单（2027.01.11 开放调试前必过）

1. **断网实跑验证**：`docker run --network none` 下验证全部 MCP、二进制工具、`arsenal_lookup` 100% 启动零报错。
2. **8 小时耐力与停机恢复演练**：运行满 2 小时后强制 `docker stop`（触发 `SIGTERM`），重新 `docker start` 验证 SQLite WAL 黑板、已解 Flag 账本、跨题记忆 100% 恢复。
3. **仅国内模型消融对照**：依次对比 `基线单兵` → `+快通道Bootstrap` → `+RTK降噪+旁路Observer` → `+完整6类蜂群+精确弹药库`，保存 `bench/` 生成的 Markdown/JSON 消融表用于 **15 万最佳原创奖答辩**。
4. **01.11 开放调试当日**：按官方接入手册仅替换 `internal/arena/client.go` 的 4 个 HTTP 路径与 JSON 字段，跑通练习题并在 **01.15 前冻结镜像**。
