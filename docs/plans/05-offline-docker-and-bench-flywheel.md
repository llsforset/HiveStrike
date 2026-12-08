# Plan 05: 总装入口、单容器离线镜像与 7 赛道消融压测飞轮

> **For agentic workers:** REQUIRED SUB-SKILL: Use `superpowers:subagent-driven-development` or `superpowers:executing-plans`. 前置依赖：Plan 01–04 全部测试通过。按 Task 17 → Task 18 严格执行。

**Goal:** 将所有 8 大模块总装为单一可执行入口 `cmd/hivestrike/main.go` + 零策略看门狗 `entrypoint.sh` + 全离线单容器 `Dockerfile`，并搭建 7 赛道离线模拟压测与消融实验框架 `bench/`（直接为 15 万最佳原创奖输出量化指标报表）。

**Architecture:** 容器 PID 1 运行 `entrypoint.sh`（零策略 Watchdog：进程异常退出自动拉起、收到 `SIGTERM` 转发给 Go 进程等待 15s 优雅落盘 SQLite WAL）；`bench/runner.go` 离线驱动多组配置（Base / +FastPath / +RTK / +Observer / Full HiveStrike）自动输出对比指标。

**Tech Stack:** Go 1.24+, Docker (`python:3.12-slim-bookworm`), Bash Watchdog.

---

### Task 17: 总装 `cmd/hivestrike/main.go`、零策略看门狗与全离线 `Dockerfile`

**设计灵感保真：** `sapper-v2` 零策略看门狗 + 阿里赛单容器离线 & 8 小时跨天 `SIGTERM` 无损续跑。

**Files:**
- Create: `cmd/hivestrike/main.go`
- Create: `entrypoint.sh`
- Create: `Dockerfile`
- Create: `cmd/hivestrike/main_test.go`

**Interfaces:**
- Consumes: 全部 `internal/*` 包（`config`, `board`, `firewall`, `llm`, `arena`, `rtk`, `observer`, `validator`, `mcp`, `arsenal`, `bees`, `queen`）
- Produces: 静态单二进制 `/app/hivestrike` 与单容器离线镜像 `hivestrike:competition`

- [ ] **Step 1: 编写端到端冒烟测试 `cmd/hivestrike/main_test.go`**

```go
package main

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/llsforset/HiveStrike/internal/config"
)

func TestBuildAndShutdownCleanly(t *testing.T) {
	cfg := &config.Config{
		DataDir:                 filepath.Join(t.TempDir(), "data"),
		ProxyListenAddr:         "127.0.0.1:0",
		MaxConcurrentChallenges: 2,
		MaxBeesPerChallenge:     2,
		ReasonTokenBudgetRatio:  0.25,
		DailyRunDuration:        8 * time.Hour,
	}
	app, err := wireApp(cfg, "")
	if err != nil {
		t.Fatalf("wireApp failed: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	if err := app.Shutdown(ctx); err != nil {
		t.Fatalf("Shutdown failed: %v", err)
	}
}
```

- [ ] **Step 2: 运行测试确认失败**

Run: `cd /Users/lensen/Desktop/project/HiveStrike && go test ./cmd/hivestrike/... -v`
Expected: FAIL.

- [ ] **Step 3: 实现 `cmd/hivestrike/main.go`、`entrypoint.sh` 与 `Dockerfile`**

```go
// cmd/hivestrike/main.go
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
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
	"github.com/llsforset/HiveStrike/internal/validator"
)

type boardTokenRecorder struct{ b *board.Board }

func (r boardTokenRecorder) RecordTokens(ctx context.Context, chalID, beeID, modelID, tier string, pTok, cTok int, cost float64) {
	_ = r.b.RecordTokenUsage(ctx, board.TokenUsageEntry{
		ChallengeID: chalID, BeeID: beeID, ModelID: modelID, Tier: tier,
		PromptTokens: pTok, CompletionTokens: cTok, CostUSD: cost,
	})
}

type App struct {
	cfg     *config.Config
	board   *board.Board
	scope   *firewall.Scope
	proxy   *firewall.ScopeProxy
	mcpMgr  *mcp.Manager
	arena   arena.Client
	queen   *queen.Queen
	spawner *bees.SwarmRunner
}

func wireApp(cfg *config.Config, catalogPath string) (*App, error) {
	if err := os.MkdirAll(filepath.Join(cfg.DataDir, "artifacts"), 0o755); err != nil {
		return nil, err
	}
	b, err := board.Open(filepath.Join(cfg.DataDir, "hivestrike.db"))
	if err != nil {
		return nil, err
	}
	scope, err := firewall.NewScope(nil, nil)
	if err != nil {
		_ = b.Close()
		return nil, err
	}
	proxy, err := firewall.StartScopeProxy(cfg.ProxyListenAddr, scope)
	if err != nil {
		_ = b.Close()
		return nil, err
	}

	var arenaClient arena.Client
	var forbidden []string
	if cfg.ArenaBaseURL != "" {
		arenaClient = arena.NewHTTPClient(cfg.ArenaBaseURL, cfg.ArenaToken)
		if u, err := url.Parse(cfg.ArenaBaseURL); err == nil && u.Hostname() != "" {
			forbidden = append(forbidden, u.Hostname())
		}
	}

	router := llm.NewRouter(cfg.Models, boardTokenRecorder{b: b})
	filter := rtk.NewFilter(b, filepath.Join(cfg.DataDir, "artifacts"), 16000)
	obs := observer.New(router, b)
	val := validator.New(b, arena.NewFlagLedger(b, arenaClient))

	mcpMgr := mcp.NewManager(map[string]mcp.ServerSpec{
		"gdb-mcp":       {Command: "python3", Args: []string{"-u", "/app/mcp/gdb-mcp/server.py"}},
		"redteam-mcp":   {Command: "python3", Args: []string{"-u", "/app/mcp/redteam-mcp/server.py"}},
		"ast-audit-mcp": {Command: "python3", Args: []string{"-u", "/app/mcp/ast-audit-mcp/server.py"}},
	})

	extraTools := mcpMgr.DeferredTools(filter, "global")
	if catalogPath != "" {
		if cat, err := arsenal.LoadCatalog(catalogPath); err == nil {
			extraTools = append(extraTools, cat.LookupTool())
		}
	}

	spawner := bees.NewSwarmRunner(
		b, router, filter, obs, val, extraTools,
		filepath.Join(cfg.DataDir, "workspaces"),
		"http://"+proxy.Addr(), forbidden,
	)
	q := queen.New(b, arenaClient, spawner, queen.QueenConfig{
		MaxConcurrentChallenges: cfg.MaxConcurrentChallenges,
		ReasonBudgetRatio:       cfg.ReasonTokenBudgetRatio,
	})
	return &App{
		cfg: cfg, board: b, scope: scope, proxy: proxy, mcpMgr: mcpMgr,
		arena: arenaClient, queen: q, spawner: spawner,
	}, nil
}

func (a *App) SyncChallenges(ctx context.Context) error {
	if a.arena == nil {
		return nil
	}
	chals, err := a.arena.ListChallenges(ctx)
	if err != nil {
		return err
	}
	for _, c := range chals {
		var hosts []string
		for _, ep := range c.TargetEndpoints {
			if u, err := url.Parse(ep); err == nil && u.Hostname() != "" {
				hosts = append(hosts, u.Hostname())
			}
		}
		_ = a.scope.Add(hosts, c.AllowedCIDRs)
		_ = a.board.UpsertChallenge(ctx, c)
	}
	return nil
}

func (a *App) Shutdown(ctx context.Context) error {
	a.mcpMgr.Close()
	_ = a.proxy.Close()
	// SQLite WAL checkpoint 确保每日 8 小时停机断电前全量刷盘
	_, _ = a.board.DB().ExecContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE);`)
	return a.board.Close()
}

func main() {
	cfgPath := flag.String("config", "/app/config.yaml", "path to HiveStrike YAML config")
	catalogPath := flag.String("catalog", "/app/arsenal/catalog_schema.yaml", "path to offline exact-match catalog")
	flag.Parse()

	cfg, err := config.Load(*cfgPath)
	if err != nil {
		log.Fatalf("load config: %v", err)
	}
	app, err := wireApp(cfg, *catalogPath)
	if err != nil {
		log.Fatalf("wire app: %v", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	log.Printf("[hivestrike] online | proxy=%s | data=%s", app.proxy.Addr(), cfg.DataDir)
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()

	for {
		_ = app.SyncChallenges(ctx)
		if err := app.queen.Tick(ctx, time.Now()); err != nil {
			log.Printf("[queen] tick error: %v", err)
		}
		select {
		case <-ctx.Done():
			log.Println("[hivestrike] SIGTERM received, flushing state for next-day resume...")
			shutCtx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
			_ = app.Shutdown(shutCtx)
			cancel()
			fmt.Println("[hivestrike] clean shutdown complete")
			return
		case <-ticker.C:
		}
	}
}
```

```bash
#!/usr/bin/env bash
# entrypoint.sh — 零策略 Watchdog（参考 sapper-v2：只做保活与 SIGTERM 优雅转发，零策略耦合）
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
  echo "[watchdog] hivestrike exited code=$CODE; restarting in 2s..."
  sleep 2
done
```

```dockerfile
# Dockerfile — 单容器全离线镜像（零运行时公网依赖）
FROM golang:1.26-bookworm AS builder
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -ldflags="-s -w" -o /out/hivestrike ./cmd/hivestrike

FROM python:3.12-slim-bookworm
RUN apt-get update && apt-get install -y --no-install-recommends \
      ca-certificates curl wget git jq unzip ripgrep file binutils gdb \
      dnsutils iputils-ping netcat-openbsd nmap patchelf \
    && rm -rf /var/lib/apt/lists/*

# 离线固化 Python 专项武器依赖（白盒/PWN/分析）
RUN pip install --no-cache-dir pwntools z3-solver pyyaml pytest

WORKDIR /app
COPY --from=builder /out/hivestrike /app/hivestrike
COPY entrypoint.sh /app/entrypoint.sh
COPY mcp/ /app/mcp/
COPY arsenal/ /app/arsenal/
RUN chmod +x /app/hivestrike /app/entrypoint.sh

# 离线自检门禁：构建阶段验证所有 MCP 与二进制无需外网即可运行
RUN python3 -m pytest /app/mcp/ -q

VOLUME ["/data"]
ENTRYPOINT ["/app/entrypoint.sh"]
```

- [ ] **Step 4: 运行测试确认通过并提交**

Run: `cd /Users/lensen/Desktop/project/HiveStrike && go test -race ./... -v`
Expected: PASS（全仓库全部测试通过）。

Run:
```bash
cd /Users/lensen/Desktop/project/HiveStrike
git add cmd/hivestrike entrypoint.sh Dockerfile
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
}

type Summary struct {
	Total             int
	Solved            int
	SolveRate         float64
	AvgSolveSec       float64
	TokensPerSolve    float64
	FirstHourSolved   int
	ScopeViolations   int
}

func ComputeSummary(runs []ChallengeRun) Summary {
	var s Summary
	s.Total = len(runs)
	var sumSec, sumTokens int64
	for _, r := range runs {
		sumTokens += r.TotalTokens
		s.ScopeViolations += r.ScopeViolations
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
