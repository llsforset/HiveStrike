// Package app wires the engine together and owns its life cycle: the start-up
// checks, the sync and tick loop, the shutdown order and the run report. The
// main package only parses flags.
package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/llsforset/HiveStrike/internal/arena"
	"github.com/llsforset/HiveStrike/internal/arsenal"
	"github.com/llsforset/HiveStrike/internal/bees"
	"github.com/llsforset/HiveStrike/internal/board"
	"github.com/llsforset/HiveStrike/internal/config"
	"github.com/llsforset/HiveStrike/internal/console"
	"github.com/llsforset/HiveStrike/internal/firewall"
	"github.com/llsforset/HiveStrike/internal/llm"
	"github.com/llsforset/HiveStrike/internal/manual"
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
	// CheckOnly validates configuration and wiring without mutating persisted
	// run history (no CloseStaleRuns or StartRun).
	CheckOnly bool
	// Console serves the management page beside the swarm. Without it the
	// engine opens no listener at all, which is what a competition run needs.
	Console bool
	// ConsoleAddr is where the management page listens. Only the port of
	// this address is read, and the interface is the loopback one, unless a
	// ConsolePassword is given.
	ConsoleAddr string
	// ConsolePassword is the password of the management page. With one, the
	// page asks for it on every request, and ConsoleAddr is listened on as
	// it is written, so the page can be reached from another machine. With
	// none, the page is served on the loopback interface only, as it always
	// was: a request from another machine could not be told from the
	// operator's own tools then.
	ConsolePassword []byte
	// ConsoleTranslate enables online chat translation over the router's fast
	// tier when Console is true and TranslateStandalone is not configured.
	// Defaults to false so competition runs never spend platform tokens on UI
	// translation unless explicitly requested.
	ConsoleTranslate bool
	// TranslateStandalone, when configured, routes console chat translation to
	// a dedicated OpenAI-compatible endpoint instead of the primary LLM router.
	TranslateStandalone StandaloneTranslateConfig
	// Range is a range built by the caller, in place of the one the
	// configuration names. It is for a test that brings its own.
	Range arena.Range
	// StuckAfter overrides stuck_after from the configuration: how long one
	// tick may take before the engine is given up. Negative switches the
	// watch off; zero is the configuration's.
	StuckAfter time.Duration
	// Exit ends the process when the engine is found hung. Nil is os.Exit;
	// a test hands something that does not end it.
	Exit func(code int)
	// ProcRoot is where the process table is read when the children of an
	// earlier run are looked for. Empty is /proc; a test brings its own.
	ProcRoot string
	Logf     func(format string, args ...any)
}

const (
	shutdownGrace = 10 * time.Second
	summaryEvery  = 60 * time.Second
	guardQueueLen = 256
)

type guardEvent struct{ kind, challengeID, detail string }

type App struct {
	cfg   *config.Config
	opts  Options
	logf  func(format string, args ...any)
	mode  string
	runID string
	start time.Time

	board  *board.Board
	scope  *firewall.Scope
	proxy  *firewall.ScopeProxy
	socks  *firewall.SOCKS5Proxy
	mcpMgr *mcp.Manager
	arena  arena.Client
	// rng is the range the engine talks to; nil when there is none.
	rng arena.Range
	// coord owns the lifecycle calls of a range that starts its targets;
	// nil for a range that has nothing to start.
	coord    *arena.Coordinator
	ledger   *arena.FlagLedger
	router   *llm.Router
	filter   *rtk.Filter
	observer *observer.Observer
	queen    *queen.Queen
	spawner  *bees.SwarmRunner
	gateway  *scripted.Gateway
	testbed  *testbed.Testbed
	// console is the management page; nil unless the engine runs in ui mode.
	console *console.Console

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
	// caps is what the token caps did in this run; see token_cap.go.
	caps capState
	// hintsGiven holds the challenges whose operator hint (OperatorHints)
	// is on the board, so that it is put there once. See operator_hint.go.
	hintsGiven map[string]bool

	mu          sync.Mutex
	lastSync    time.Time
	syncs       int
	syncErrors  int
	known       int
	lastSummary time.Time
	// lastTrim is when the disk under the data directory was last looked at.
	lastTrim time.Time
	report   *Report
	finished bool
	// closed is set by Close, for an engine that was never run. Finish
	// closes the engine its own way and does not look at it.
	closed bool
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
	// The first bee of every challenge is a scout of the fast tier, and no
	// request of that tier can fall back to another: without a fast profile
	// every scout would end at once, and the queen would send the next.
	if !opts.Scripted && len(cfg.Models) > 0 && !hasFastModel(cfg) {
		return nil, errors.New("no model profile of the fast tier: the scout of every challenge is sent with it. Add a profile with tier: fast under `models:` in the YAML (see config.example.yaml)")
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
	// The engine's own directory is closed to the bees: the records of other
	// bees, the files of other challenges, the logs. Each bee has the
	// workspace of its challenge and the artifacts opened when it is sent.
	// (On a machine where the engine and the bees share a user, this is a
	// check of the commands' text and not a boundary of the system; in the
	// container that is the bee user.)
	scope.CloseToBees(cfg.DataDir)
	scope.WorkspacesAreIn(filepath.Join(cfg.DataDir, "workspaces"))
	// The engine's home is closed too: the directory the catalogue was read
	// from lies in it (/app/arsenal in the image, the repository outside
	// it). The engine's program, its configuration and whatever the key and
	// the token were read from are there. Nothing a bee works with is: its
	// workspace and the artifacts lie under the data directory.
	if home := engineHome(opts.CatalogPath); home != "" {
		scope.CloseToBees(home)
	}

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
	case cfg.Target == config.TargetManual:
		// The penetration test of the scope file. It is built here and not
		// by rangeFor: whether a goal was reached is read from the board,
		// which is open by now. It answers no platform: there is no flag.
		if rng, err = manualRange(cfg, b); err != nil {
			return fail(fmt.Errorf("config: %w", err))
		}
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
	scope.SetCallbackIPs(localCallbackIPs())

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
	//
	// A range that says of its targets how far they are, and starts none
	// (a penetration test), is spoken to through it as well: the
	// coordinator then reads the list onto the board and nothing more, and
	// the sync acts on what the list says is complete.
	if rng != nil && (rng.Capabilities().HasLifecycle || rng.Capabilities().TracksProgress) {
		a.coord = arena.NewCoordinator(rng, b)
		a.coord.SetHosts = func(id string, hosts []string) { scope.SetChallengeHosts(id, hosts) }
		a.coord.Logf = logf
		// A target the bees left unusable is closed and started again, at
		// most this many times per challenge. The setting is named for the
		// TSecBench range, the one range today whose targets are started by
		// the engine; it holds for any range with a lifecycle. A range that
		// starts nothing holds no target to reset.
		if n, err := b.AbortOrphanBeeRuns(context.Background()); err == nil && n > 0 {
			logf("[hivestrike] closed %d orphaned running operator row(s) from prior exit", n)
		}
		if counts, err := b.LoadResetCounts(context.Background()); err == nil && len(counts) > 0 {
			a.coord.LoadResets(counts)
		}
		a.coord.OnStart = func(id string) { _ = b.IncrementContainerStarts(context.Background(), id) }
		a.coord.OnReset = func(id string) { _ = b.IncrementResetCount(context.Background(), id) }
		a.coord.MaxResets = cfg.TSecBench.ResetsPerChallenge
		if a.coord.MaxResets > 0 && rng.Capabilities().HasLifecycle {
			logf("[hivestrike] a challenge's target is reset at most %d times after its bees leave it unusable", a.coord.MaxResets)
		} else if rng.Capabilities().HasLifecycle {
			logf("[hivestrike] a challenge's target is never reset (tsecbench.resets_per_challenge is 0)")
		}
	}
	// The addresses of a penetration test's targets are the operator's own,
	// in the scope file: they are reachable from the start and for the whole
	// run. Nothing else is, and nothing is started for them.
	if mr, ok := rng.(*manual.Range); ok {
		for _, t := range mr.Scope().Targets {
			if err := scope.Add(endpointHosts(t.Addresses), nil); err != nil {
				return fail(fmt.Errorf("scope: %w", err))
			}
		}
		// What the operator forbade on this test is told to every bee (it is
		// in the description of each target) and read against every command
		// before it runs: a command that uses a forbidden technique is not
		// run, and the bee that asked for it is ended.
		if invalid := scope.Forbid(mr.Scope().Forbidden...); len(invalid) > 0 {
			return fail(fmt.Errorf("config: scope file %s: these forbidden techniques are not valid regular expressions: %q", cfg.Manual.ScopeFile, invalid))
		}
		if n := len(mr.Scope().Forbidden); n > 0 {
			logf("[hivestrike] %d technique(s) are forbidden on this test: a bee that uses one is ended", n)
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
		if overlay, ok, oerr := config.LoadModelsOverlay(cfg.DataDir); oerr != nil {
			logf("[models] WARNING: could not read models.yaml overlay: %v", oerr)
		} else if ok && len(overlay) > 0 {
			llmGatewayEnv := strings.TrimSpace(os.Getenv("LLM_GATEWAY_URL"))
			if cfg.LLMGatewayURL != "" {
				for i := range overlay {
					if llmGatewayEnv != "" || strings.TrimSpace(overlay[i].BaseURL) == "" {
						overlay[i].BaseURL = cfg.LLMGatewayURL
					}
				}
			}
			profiles = overlay
			cfg.Models = overlay
			scope.DenyHosts(a.credentialHosts())
			logf("[models] loaded %d profile(s) from models.yaml overlay", len(overlay))
		}
	}
	a.router = llm.NewRouter(profiles, tokenRecorder{b: b})
	if !opts.Scripted {
		if secrets, serr := config.LoadModelSecrets(cfg.DataDir); serr == nil && len(secrets) > 0 {
			for id, k := range secrets {
				a.router.SetAPIKey(id, k)
			}
			a.sealCredentials(filepath.Join(cfg.DataDir, "models.secrets"))
		}
	}
	// Close any orphaned runs from a prior crash and start tracking this run.
	if !opts.CheckOnly {
		_, _ = b.CloseStaleRuns(context.Background())
		if !opts.Local || opts.Console || opts.ReportPath != "" {
			allowJSON, _ := json.Marshal(cfg.EffectiveAllowlist())
			modelIDs := make([]string, 0, len(profiles))
			for _, p := range profiles {
				modelIDs = append(modelIDs, p.ID)
			}
			modelsJSON, _ := json.Marshal(modelIDs)
			if rec, rerr := b.StartRun(context.Background(), board.RunRecord{
				Mode:          a.mode,
				StartedAt:     a.start.Unix(),
				Status:        "running",
				AllowlistJSON: string(allowJSON),
				ModelsJSON:    string(modelsJSON),
			}); rerr == nil {
				a.runID = rec.ID
			}
		}
	}
	a.filter = rtk.NewFilter(b, filepath.Join(cfg.DataDir, "artifacts"), 6000)
	a.observer = observer.New(a.router, b)
	a.observer.SetLookEvery(4 * time.Minute)
	val := validator.New(b, a.ledger)
	if cfg.FlagRegex != "" {
		if re, err := regexp.Compile(cfg.FlagRegex); err == nil {
			val.SetFlagRegex(re)
		}
	}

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
	var cat *arsenal.Catalog
	if catalogPath := opts.CatalogPath; catalogPath != "" {
		if loaded, err := arsenal.LoadCatalog(catalogPath); err != nil {
			logf("[arsenal] catalog not loaded (%v): no arsenal_lookup tool", err)
		} else {
			cat = loaded
			extraTools = append(extraTools, cat.LookupTool())
		}
	}

	a.spawner = bees.NewSwarmRunner(
		b, a.router, a.filter, a.observer, val, extraTools, a.mcpMgr, scope,
		filepath.Join(cfg.DataDir, "workspaces"),
		"http://"+proxy.Addr(), "socks5://"+socks.Addr(), cfg.EffectiveMaxOperatorsPerChallenge(),
	)
	a.spawner.SetFeatures(cfg.Features)
	a.spawner.SetMaxNotes(cfg.MaxNotes)
	// What a bee may spend is the base time of its role times this.
	a.spawner.SetBudgetScale(cfg.BeeBudgetScale)
	// How much history one request of a bee carries at most.
	a.spawner.SetHistoryRoom(cfg.BeeHistoryRoom)
	// The budgets of the run are written once, so that a bee seen to end can
	// be read against the time it was sent with, and a challenge seen parked
	// against the time it was given. A bee is bound by its time alone.
	var budget strings.Builder
	for _, role := range []bees.BeeRole{bees.RoleScout, bees.RoleBlitz, bees.RoleExploit} {
		spec := bees.BudgetFor(role, cfg.BeeBudgetScale)
		fmt.Fprintf(&budget, " %s %s,", role, spec.RunBudget)
	}
	planTimeout := cfg.PlanTimeout
	if planTimeout <= 0 {
		planTimeout = queen.PlanCallTimeout
	}
	logf("[hivestrike] budgets: a bee is bound by its time alone and spends %v times the base time of its role (%s); one request of a bee carries at most %d tokens of history; a challenge is worked for %s before it is parked; a plan is waited for up to %s",
		a.spawner.BudgetScale(), strings.TrimSuffix(budget.String(), ","), a.spawner.HistoryRoom(),
		queen.ChallengeBudget(cfg.ChallengeBudget), planTimeout)
	// The caps are repeated here as they were read. Zero is a configuration
	// built without Load, which has no cap (holdTokenCaps says the same).
	switch {
	case cfg.ChallengeTokenCap > 0 && cfg.RunTokenCap > 0:
		logf("[hivestrike] token caps, as insurance: challenge_token_cap %s, run_token_cap %s", thousands(cfg.ChallengeTokenCap), thousands(cfg.RunTokenCap))
	default:
		logf("[hivestrike] token caps: none, challenge_token_cap and run_token_cap were left at 0 in this configuration")
	}
	// On a range where a wrong submission costs score, the capture path is
	// off unless the YAML chose otherwise: only the flags a bee hands in are
	// sent there. The log says so, because a run that sends nothing on its
	// own looks like a run that found nothing.
	_, penalises := rng.(arena.Penalises)
	capture := cfg.CapturePath(penalises)
	a.spawner.SetAutoSubmit(capture)
	if rng != nil && rng.Capabilities().NoFlags {
		// A penetration test has no flag: no bee is offered submit_flag or
		// told to look for one, and nothing is sent anywhere, whatever the
		// YAML chose for the capture path.
		a.spawner.SetNoFlags(true)
		capture = false
		a.logf("[hivestrike] this range takes no flag: no bee is offered submit_flag, and nothing is submitted anywhere")
	}
	if !capture {
		// The second sentence speaks of submit_flag only where a bee has it.
		if rng != nil && rng.Capabilities().NoFlags {
			a.logf("[hivestrike] the capture path is off: nothing is taken from a tool output on its own")
		} else {
			a.logf("[hivestrike] the capture path is off: a flag seen in a tool output is not submitted on its own; only what a bee hands in through submit_flag")
		}
	}
	a.spawner.SetLogf(logf)
	// The management page shows the last lines of the engine's log. It is
	// built over the board after the board is open, and every later line of
	// the engine is written to it too.
	if opts.Console {
		// A password that cannot protect the page, or an address the page
		// cannot be opened from another machine on, is refused before the
		// engine exists.
		if _, err := consoleListenAddress(opts); err != nil {
			return fail(fmt.Errorf("management page: %w", err))
		}
		tr, trDesc, err := buildTranslator(opts.ConsoleTranslate, opts.TranslateStandalone, a.router)
		if err != nil {
			return fail(fmt.Errorf("translation: %w", err))
		}
		a.console = console.New(a.board, consoleState{app: a})
		a.console.SetRange(consoleState{app: a})
		a.console.SetOperator(&operator{app: a})
		a.console.SetHistoryDir(filepath.Join(cfg.DataDir, "history"))
		a.console.SetModelStore(&appModelStore{app: a})
		if tr != nil {
			a.console.SetTranslator(tr)
		}
		a.console.SetDedupHits(a.spawner.DedupHits)
		a.console.SetPassword(opts.ConsolePassword)
		// Block bees from reaching the engine's own management console port via
		// loopback (prevents self-scraping /api/graph and cross-challenge leaks).
		if _, port, err := net.SplitHostPort(a.ConsoleAddr()); err == nil && port != "" {
			scope.DenyLocalPorts(port)
		}
		c := a.console
		a.logf = func(format string, args ...any) {
			logf(format, args...)
			c.Logf(format, args...)
		}
		a.spawner.SetLogf(a.logf)
		a.logf("[hivestrike] console translation: %s", trDesc)
	}
	// A call the gateway did not serve is in no other record. The log says
	// which profile, for which bee, and what the gateway answered: it is how
	// a profile that was put into cooldown is told from a model that is down.
	// The runner's log was set above, after the page's own writer replaced
	// the engine's; the router's is set here for the same reason, so that its
	// lines reach the page too.
	a.router.SetLogf(a.logf)

	a.sealFile(opts.ConfigPath, a.cfg.TokenInFile)
	a.sealCredentials(dbPath, dbPath+"-wal", dbPath+"-shm")

	a.queen = queen.New(b, a.arena, a.spawner, queen.QueenConfig{
		MaxConcurrentChallenges:  cfg.MaxConcurrentChallenges,
		MaxScoutConcurrency:      cfg.MaxScoutConcurrency,
		ReasonBudgetRatio:        cfg.ReasonTokenBudgetRatio,
		DisableFastPath:          !cfg.Features.FastPath,
		MaxBeesPerChallenge:      cfg.EffectiveMaxOperatorsPerChallenge(),
		MaxTotalOperators:        cfg.MaxTotalOperators,
		MinOperatorsPerChallenge: cfg.MinOperatorsPerChallenge,
		MaxOperatorsPerChallenge: cfg.MaxOperatorsPerChallenge,
		ChallengeBudget:          cfg.ChallengeBudget,
	})
	if allow := cfg.EffectiveAllowlist(); len(allow) > 0 {
		a.queen.SetAllowlist(allow)
		a.logf("[commander] challenge allowlist active (%d): %s", len(allow), strings.Join(allow, ", "))
	}
	if cfg.PeerGrace > 0 {
		a.queen.SetPeerGrace(cfg.PeerGrace)
	}
	// The queen asks a model how to divide the work of a swarm stage. When no
	// profile answers, or the answer is not usable, it divides by rule.
	planner := queen.NewModelPlanner(a.router)
	// How long the plan may be is the configuration's to say: a thinking
	// model's reasoning counts toward it, and so does the time it takes.
	planner.SetMaxTokens(cfg.PlanMaxTokens)
	planner.SetTimeout(cfg.PlanTimeout)
	a.queen.SetPlanner(planner)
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
	// Deliberation council policy: adaptive stall-triggered heterogeneous mode
	// ("auto") by default in live runs, classic "first" in scripted rehearsals.
	councilMode := queen.CouncilAuto
	rawMode := strings.ToLower(strings.TrimSpace(cfg.Features.CouncilMode))
	switch {
	case !cfg.Features.Council || rawMode == "off":
		councilMode = queen.CouncilOff
	case rawMode == "first" || (opts.Scripted && rawMode == ""):
		councilMode = queen.CouncilFirst
	}
	a.queen.SetCouncilPolicy(councilMode, a.router.DistinctPlanningProfiles)
	if councilMode == queen.CouncilAuto {
		distinct := a.router.DistinctPlanningProfiles()
		if len(distinct) < 2 {
			a.logf("[queen] council mode=auto (%d distinct planning model configured -> bypassed on fresh waves; 2-seat dialectic on deep stall or 0-pt retry)", len(distinct))
		} else {
			a.logf("[queen] council mode=auto (armed with %d distinct planning models: %s)", len(distinct), strings.Join(distinct, ", "))
		}
	}
	// The difficulty of a challenge is corrected as the work goes.
	a.queen.SetAdaptiveDifficulty(cfg.Features.Difficulty)
	// On a range that takes no flag the queen's question says that a target
	// is done by its goals.
	if rng != nil && rng.Capabilities().NoFlags {
		a.queen.SetTakesFlags(false)
	}
	a.queen.BindFlagRetry(func(ctx context.Context) error { return a.ledger.RetryPending(ctx, 16) })
	if a.coord != nil {
		// No bee is sent at a challenge before its target is started and (on
		// live remote ranges) accepting TCP connections. Heavy Java/AI
		// containers can take 30-90s after start before listening; holding the
		// scout until the port accepts prevents false "connection refused" dead
		// ends from poisoning the blackboard.
		var warmMu sync.Mutex
		warmSince := map[string]time.Time{}
		warmReady := map[string]string{}
		clearWarm := func(id string) {
			warmMu.Lock()
			delete(warmReady, id)
			delete(warmSince, id)
			warmMu.Unlock()
		}
		prevReset := a.coord.OnReset
		a.coord.OnReset = func(id string) {
			clearWarm(id)
			if prevReset != nil {
				prevReset(id)
			}
		}
		a.coord.OnRelease = func(id string) { clearWarm(id) }
		const maxWarmup = 90 * time.Second
		a.queen.SetSpawnGate(func(ctx context.Context, id string) error {
			if a.coord.Over() {
				return arena.ErrTaskOver
			}
			addrs, err := a.coord.EnsureStarted(ctx, id)
			if err != nil {
				return err
			}
			if opts.Local || opts.Scripted || len(addrs) == 0 {
				return nil
			}
			key := strings.Join(addrs, ",")
			warmMu.Lock()
			if warmReady[id] == key {
				warmMu.Unlock()
				return nil
			}
			since, seen := warmSince[id]
			if !seen {
				since = time.Now()
				warmSince[id] = since
			}
			warmMu.Unlock()
			if anyTCPReady(addrs, time.Second) {
				warmMu.Lock()
				warmReady[id] = key
				delete(warmSince, id)
				warmMu.Unlock()
				return nil
			}
			if time.Since(since) >= maxWarmup {
				warmMu.Lock()
				warmReady[id] = key
				delete(warmSince, id)
				warmMu.Unlock()
				a.logf("[range] %s target %s did not open TCP within %s; releasing scout anyway", id, key, maxWarmup)
				return nil
			}
			return errors.New("target container warming up")
		})
		// A range that starts its targets gives a challenge no address until
		// its target is running. So a scout is sent through the gate as well,
		// and it is told where the target is instead of being sent to look for
		// one. The runner refuses on its own to send a bee at a challenge
		// whose target is not running.
		if rng != nil && rng.Capabilities().HasLifecycle {
			a.queen.SetStartsTargets(true)
			a.spawner.SetStartsTargets(true)
		}
		// A challenge with several flags stays open until every flag of it
		// was taken. What counts is the range's own count, and what this run
		// had accepted so far when the range's list is older than that.
		a.spawner.SetFlagsOutstanding(func(id string) bool { return a.flagsOutstanding(id) })
		a.spawner.SetFlagProgress(func(id string) (int, int) {
			taken, total, _, _ := a.flagProgress(id)
			return taken, total
		})
		a.queen.SetFlagCount(func(id string) int {
			_, total, _, _ := a.flagProgress(id)
			return total
		})
		a.queen.SetFlagProgress(func(id string) (int, int) {
			taken, total, _, _ := a.flagProgress(id)
			return taken, total
		})
		a.spawner.SetMultiFlagBonus(a.queen.MultiFlagBonus)
	}
	if cfg.Target == config.TargetTSecBench {
		// A hint on this range costs score by a share the range does not
		// name until the hint is read. The queen asks before it reads one.
		a.queen.SetHintGate(a.hintGate(cfg))
	}
	if a.coord != nil {
		// Before a challenge is parked, its target may be started again; once
		// parked, its target is released so waiting challenges get the slot.
		a.queen.SetResetter(a.coord.Reset)
		a.queen.SetCanReset(a.coord.CanReset)
		a.queen.SetReleaser(a.coord.Release)
		if !opts.Local && !opts.Scripted {
			a.queen.SetTargetHealthCheck(func(hctx context.Context, endpoints []string) bool {
				for attempt := 0; attempt < 3; attempt++ {
					if anyTCPReady(endpoints, 2*time.Second) {
						return true
					}
					select {
					case <-hctx.Done():
						return false
					case <-time.After(1 * time.Second):
					}
				}
				return false
			})
		}
	}
	// While no profile can take a request the queen holds the ladder: bees
	// spawned into an outage would only burn every challenge's active budget.
	a.queen.SetHealthProbe(a.router.Available)

	if cat != nil {
		matcher := func(text string) string {
			hits := cat.MatchText(text, 4)
			if len(hits) == 0 {
				return ""
			}
			var sb strings.Builder
			for _, h := range hits {
				fmt.Fprintf(&sb, "- [%s] %s (%s): %s | verify: %s | oracle: %s\n",
					h.ID, h.Product, strings.Join(h.Versions, ", "), h.Pitfall, h.VerifyTemplate, h.SuccessOracle)
			}
			return sb.String()
		}
		a.queen.SetArsenalMatcher(matcher)
		if a.observer != nil {
			a.observer.SetArsenalMatcher(matcher)
		}
	}
	a.guardWG.Add(1)
	go a.writeGuardEvents()
	var denyMu sync.Mutex
	denyLast := map[string]time.Time{}
	denySuppressed := map[string]int{}
	scope.OnDenyWithChallenge(func(challengeID, kind, host, detail string) {
		if host != "" {
			detail = host + ": " + detail
		}
		if kind == "scope_dial" {
			key := challengeID + "|" + host
			now := time.Now()
			denyMu.Lock()
			if prev, ok := denyLast[key]; ok && now.Sub(prev) < 10*time.Second {
				denySuppressed[key]++
				denyMu.Unlock()
				return
			}
			if sup := denySuppressed[key]; sup > 0 {
				detail = fmt.Sprintf("%s (+%d suppressed in 10s)", detail, sup)
				denySuppressed[key] = 0
			}
			if len(denyLast) > 2048 {
				denyLast = map[string]time.Time{}
				denySuppressed = map[string]int{}
			}
			denyLast[key] = now
			denyMu.Unlock()
		}
		if challengeID != "" {
			a.logf("[guard] refused %s chal=%s: %s", kind, challengeID, detail)
		} else {
			a.logf("[guard] refused %s: %s", kind, detail)
		}
		select {
		case a.guard <- guardEvent{kind: kind, challengeID: challengeID, detail: detail}:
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
	// What was closed is said once, so that a run can be read against it.
	if home := engineHome(opts.CatalogPath); home != "" {
		logf("[hivestrike] the engine's home is closed to the bees: %s", home)
	}
	return a, nil
}

// engineHome answers the directory the engine's own files live in, as told
// by where its catalogue was read from: the catalogue lies in a directory
// named arsenal inside it. The catalogue was not named, or lies directly in
// the root: no home is answered, and nothing more is closed.
func engineHome(catalogPath string) string {
	if catalogPath == "" {
		return ""
	}
	abs, err := filepath.Abs(catalogPath)
	if err != nil || filepath.Base(filepath.Dir(abs)) != "arsenal" {
		return ""
	}
	home := filepath.Dir(filepath.Dir(abs))
	if home == string(filepath.Separator) {
		return ""
	}
	return home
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
// localCallbackIPs collects non-loopback, non-link-local IPv4 addresses on
// local interfaces (e.g. VPN tun0) so bees can embed their own callback IP in
// reverse-shell or OOB payloads without cmd_guard rejecting it.
func localCallbackIPs() []string {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return nil
	}
	var out []string
	for _, a := range addrs {
		ipNet, ok := a.(*net.IPNet)
		if !ok || ipNet.IP == nil {
			continue
		}
		ip := ipNet.IP.To4()
		if ip == nil || ip.IsLoopback() || ip.IsLinkLocalUnicast() {
			continue
		}
		out = append(out, ip.String())
	}
	return out
}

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

// anyTCPReady reports whether at least one endpoint accepts a TCP connection
// within timeout. Endpoints without an explicit port are treated as ready.
func anyTCPReady(endpoints []string, timeout time.Duration) bool {
	checked := false
	for _, ep := range endpoints {
		ep = strings.TrimSpace(ep)
		hostPort := ep
		if u, err := url.Parse(ep); err == nil && u.Host != "" && strings.Contains(ep, "://") {
			hostPort = u.Host
			if _, _, err := net.SplitHostPort(hostPort); err != nil {
				switch strings.ToLower(u.Scheme) {
				case "https":
					hostPort = net.JoinHostPort(u.Hostname(), "443")
				case "http":
					hostPort = net.JoinHostPort(u.Hostname(), "80")
				}
			}
		}
		if _, _, err := net.SplitHostPort(hostPort); err != nil {
			continue
		}
		checked = true
		conn, err := net.DialTimeout("tcp", hostPort, timeout)
		if err == nil {
			_ = conn.Close()
			return true
		}
	}
	return !checked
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
		add(a.cfg.BenchmarkBaseURL)
	}
	add(a.cfg.LLMGatewayURL)
	add(a.opts.TranslateStandalone.BaseURL)
	for _, p := range a.cfg.Models {
		add(p.BaseURL)
	}
	return hosts
}

func describeModels(profiles []config.ModelProfile) string {
	byTier := map[string][]string{}
	for _, p := range profiles {
		byTier[p.Tier] = append(byTier[p.Tier], p.ID)
	}
	var parts []string
	for _, tier := range []string{"fast", "code", "reason"} {
		if ids := byTier[tier]; len(ids) > 0 {
			parts = append(parts, tier+"="+strings.Join(ids, "+"))
		} else {
			parts = append(parts, tier+"=none")
		}
	}
	return strings.Join(parts, " ")
}

// mcpSpecs lists the servers under dir: one sub-directory holding server.py.
func mcpSpecs(dir string) map[string]mcp.ServerSpec {
	if dir == "" {
		return nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var specs map[string]mcp.ServerSpec
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		script := filepath.Join(dir, e.Name(), "server.py")
		if _, err := os.Stat(script); err != nil {
			continue
		}
		if specs == nil {
			specs = map[string]mcp.ServerSpec{}
		}
		specs[e.Name()] = mcp.ServerSpec{Command: "python3", Args: []string{"-u", script}}
	}
	return specs
}

func (a *App) writeGuardEvents() {
	defer a.guardWG.Done()
	write := func(ev guardEvent) {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if err := a.board.RecordGuardEvent(ctx, ev.kind, ev.challengeID, ev.detail); err != nil {
			a.logf("[guard] could not record a refusal: %v", err)
		}
	}
	for {
		select {
		case ev := <-a.guard:
			write(ev)
		case <-a.guardStop:
			for {
				select {
				case ev := <-a.guard:
					write(ev)
				default:
					return
				}
			}
		}
	}
}

// Board, Scope, Queen, Runner, Router and Testbed expose the wired parts to
// tests and to the run report.
func (a *App) Board() *board.Board       { return a.board }
func (a *App) Scope() *firewall.Scope    { return a.scope }
func (a *App) Queen() *queen.Queen       { return a.queen }
func (a *App) Runner() *bees.SwarmRunner { return a.spawner }
func (a *App) Router() *llm.Router       { return a.router }
func (a *App) Testbed() *testbed.Testbed { return a.testbed }
func (a *App) Arena() arena.Client       { return a.arena }
func (a *App) Mode() string              { return a.mode }

// Targets is what the range runs for this engine: the ids of the challenges
// whose target is started, and of those that asked for one and wait for a
// slot. Both are empty for a range that starts nothing, or before the first
// list was read.
func (a *App) Targets() (started, waiting []string) {
	if a.coord == nil {
		return nil, nil
	}
	return a.coord.Started()
}
func (a *App) Warnings() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]string(nil), a.warnings...)
}

// SyncChallenges pulls the challenge list into the board and the scope. A
// challenge that comes back unchanged keeps its runtime state: no status
// writes, no version bump, so running bees are not interrupted.
func (a *App) SyncChallenges(ctx context.Context) error {
	a.mu.Lock()
	a.syncs++
	a.mu.Unlock()
	if a.arena == nil && a.coord == nil {
		// No platform and no range that is read through the coordinator:
		// there is nothing to sync.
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

// syncThroughCoordinator reads the list of a range that starts its targets.
// The coordinator reads it onto the board and makes the addresses reachable
// of the targets that run; here the engine acts on what the list says about
// progress:
//
//   - a challenge the range says is complete has nothing left to do. Its
//     target is released, which frees a slot for a challenge still waiting,
//     and it is recorded as solved if a flag of it was never the last one.
//   - a challenge whose target the range no longer runs is out of reach for
//     its bees, and nothing is written for it: it waits for its next start.
//
// A challenge with several flags stays open for as long as the range lists
// flags of it that were not taken.
func (a *App) syncThroughCoordinator(ctx context.Context) error {
	err := a.coord.Sync(ctx)
	if err != nil {
		a.mu.Lock()
		a.syncErrors++
		a.mu.Unlock()
	}
	chals, listErr := a.board.ListChallenges(ctx)
	if listErr != nil {
		return listErr
	}
	if err != nil {
		return err
	}
	var released []string
	for _, c := range chals {
		ci, listed := a.coord.Progress(c.ID)
		if !listed {
			continue
		}
		if c.Status == board.StatusParked && !ci.Completed {
			if ci.State != arena.ChStopped {
				if relErr := a.coord.Release(ctx, c.ID); relErr != nil && !errors.Is(relErr, arena.ErrTaskOver) {
					a.logf("[range] could not release parked %s: %v", c.ID, relErr)
				} else if relErr == nil {
					released = append(released, c.ID)
				}
			}
			continue
		}
		if c.Status == board.StatusSolved && !ci.Completed {
			// Guard against stale/false local solved status (e.g. rotated-UUID
			// duplicate flags on a multi-flag challenge) leaking a slot or
			// abandoning remaining flags.
			if ci.FlagCount > 1 && ci.FlagsAccepted < ci.FlagCount {
				a.logf("[range] %s is solved locally but platform reports %d/%d flags; reopening", c.ID, ci.FlagsAccepted, ci.FlagCount)
				_ = a.board.SetStatus(ctx, c.ID, board.StatusSwarm)
				a.spawner.UnfinalizeChallenge(c.ID)
			} else if ci.State != arena.ChStopped {
				if relErr := a.coord.Release(ctx, c.ID); relErr != nil && !errors.Is(relErr, arena.ErrTaskOver) {
					a.logf("[range] could not release solved %s: %v", c.ID, relErr)
				} else if relErr == nil {
					released = append(released, c.ID)
				}
			}
			continue
		}
		if !ci.Completed {
			continue
		}
		if c.Status != board.StatusSolved {
			// The last flag of the challenge was taken, by this run or by an
			// earlier one. What closed it is the range's word, not a flag
			// in hand, so no flag is written as the one that solved it.
			_ = a.board.SetStatus(ctx, c.ID, board.StatusSolved)
			if ci.FlagCount > 0 {
				a.logf("[range] %s is complete on the range (%d of %d)", c.ID, ci.FlagsAccepted, ci.FlagCount)
			} else {
				a.logf("[range] %s is complete on the range", c.ID)
			}
		}
		if ci.State != arena.ChStopped {
			if relErr := a.coord.Release(ctx, c.ID); relErr != nil && !errors.Is(relErr, arena.ErrTaskOver) {
				a.logf("[range] could not release %s: %v", c.ID, relErr)
			} else if relErr == nil {
				released = append(released, c.ID)
			}
		}
	}
	if len(released) > 0 {
		a.logf("[range] released %s", strings.Join(released, " "))
	}
	a.mu.Lock()
	changed := len(chals) != a.known
	a.known = len(chals)
	a.mu.Unlock()
	if changed {
		a.logf("[range] %d challenges on the board", len(chals))
	}
	return nil
}

// flagsOutstanding says whether a challenge still holds flags that were not
// captured. It is asked when a flag of the challenge was accepted, to decide
// whether the challenge closes.
//
// How many flags were taken is the larger of what the range's last list said
// and what this process had accepted since: a flag that was just accepted
// closes a challenge whose last flag it was, without waiting for the next
// list, and a flag the range took in an earlier run is not forgotten after
// a restart. A challenge the range does not list has nothing left to take.
func (a *App) flagsOutstanding(id string) bool {
	taken, total, listed, complete := a.flagProgress(id)
	return listed && !complete && taken < total
}

// flagProgress is what the engine holds about the flags of one challenge: how
// many were taken, how many it has, whether the range lists it, and whether the
// range says it is complete. It is the one count of taken flags, for the
// queen's closing of a challenge, for the page and for the hint gate.
func (a *App) flagProgress(id string) (taken, total int, listed, complete bool) {
	if a.coord == nil {
		return 0, 1, false, false
	}
	ci, listed := a.coord.Progress(id)
	if !listed {
		return 0, 1, false, false
	}
	taken = ci.FlagsAccepted
	if n, err := a.board.AcceptedFlagCount(context.Background(), id); err == nil && n > taken {
		taken = n
	}
	total = ci.FlagCount
	if total <= 0 {
		total = 1
	}
	// For a single-flag challenge, if the platform returned "duplicate" (the
	// sole flag was already submitted in an earlier run) before the next list
	// sync caught up, treat it as taken so the challenge does not stay open.
	// Multi-flag challenges NEVER count duplicates toward taken.
	if total == 1 && taken == 0 {
		if dup, err := a.board.HasDuplicateFlag(context.Background(), id); err == nil && dup {
			taken = 1
		}
	}
	return taken, total, true, ci.Completed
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
	// The operator's hints go on the board before the queen decides, so that
	// no bee of this tick leaves without the one written for its challenge.
	if err := a.giveOperatorHints(ctx); err != nil {
		a.logf("[operator] %v", err)
	}
	if a.coord != nil {
		if err := a.coord.Flush(ctx); err != nil && !errors.Is(err, arena.ErrQueueFull) {
			a.logf("[range] %v", err)
		}
	}
	// Evaluate token caps BEFORE queen.Tick so a capped challenge is marked
	// capped and released rather than unfreezing every tick.
	if capErr := a.holdTokenCaps(ctx); capErr != nil {
		a.logf("[hivestrike] the token caps could not be read: %v", capErr)
	}
	err := a.queen.Tick(ctx, now, delta)
	if summaryDue {
		a.logf("[run] %s", a.summary())
	}
	// The disk is looked at after the queen has had its tick: a nearly full
	// disk is seen to without taking the time of a decision.
	a.watchTheDisk(ctx, now)
	return err
}

// allSolved reports whether every in-scope challenge (the allowlist when set,
// otherwise all synced challenges) is solved.
func (a *App) allSolved(ctx context.Context) bool {
	chals, err := a.board.ListChallenges(ctx)
	if err != nil || len(chals) == 0 {
		return false
	}
	allow := a.cfg.EffectiveAllowlist()
	if a.queen != nil {
		if qa := a.queen.Allowlist(); len(qa) > 0 {
			allow = qa
		}
	}
	var allowSet map[string]bool
	if len(allow) > 0 {
		allowSet = make(map[string]bool, len(allow))
		for _, id := range allow {
			allowSet[id] = true
		}
	}
	matched := 0
	for _, c := range chals {
		if allowSet != nil && !allowSet[c.ID] {
			continue
		}
		matched++
		if c.Status != board.StatusSolved {
			return false
		}
	}
	if allowSet != nil {
		return matched == len(allowSet)
	}
	return matched > 0
}

// hasFastModel says whether a profile of the fast tier is configured. The
// router lets a request fall to a lower tier (reason to code to fast, code to
// fast) and never to a higher one, so a request of the fast tier has nowhere
// to go without one.
func hasFastModel(cfg *config.Config) bool {
	for _, p := range cfg.Models {
		if p.Tier == "fast" {
			return true
		}
	}
	return false
}

// defaultConsoleAddr is where the management page listens unless another port
// is named.
const defaultConsoleAddr = "127.0.0.1:8080"

// ConsoleAddr is the address the management page is served on, or "" when the
// engine runs without one. Without a password only the port of the configured
// address is read, and the interface is the loopback one whatever that
// address names, so the page is never reachable from another host. With a
// password the address is listened on as it is written: Wire has refused one
// that names no host to listen on.
func (a *App) ConsoleAddr() string {
	if a.console == nil {
		return ""
	}
	if len(a.opts.ConsolePassword) > 0 {
		return a.opts.ConsoleAddr
	}
	// Only the port is kept. A host named in the address is not listened on.
	_, port, err := net.SplitHostPort(a.opts.ConsoleAddr)
	if err != nil || port == "" {
		port = "8080"
	}
	return net.JoinHostPort("127.0.0.1", port)
}

// consoleListenAddress is the address the page listens on, as the options
// name it. A password that is too short, or an address without a host when
// the page is to be opened from another machine, is refused here, before
// anything listens.
func consoleListenAddress(opts Options) (addr string, err error) {
	if len(opts.ConsolePassword) == 0 {
		return "", nil
	}
	if len([]rune(string(opts.ConsolePassword))) < console.MinPasswordRunes {
		return "", fmt.Errorf("the password of the management page is too short: it must be at least %d characters", console.MinPasswordRunes)
	}
	host, port, splitErr := net.SplitHostPort(opts.ConsoleAddr)
	if splitErr != nil || port == "" {
		return "", fmt.Errorf("the management page with a password needs an address to listen on, host and port: %q is not one", opts.ConsoleAddr)
	}
	if host == "localhost" {
		// The name of the loopback interface is not the only spelling of it,
		// and "localhost" may resolve to an address a listener cannot bind.
		host = "127.0.0.1"
	}
	if host == "" {
		return "", fmt.Errorf("the management page with a password is to listen on every interface, and no host was named in %q: write the interface, or 0.0.0.0 for all of them", opts.ConsoleAddr)
	}
	return net.JoinHostPort(host, port), nil
}

// serveConsole starts the management page and returns once it is listening.
// It is the only listener the engine opens for a page, and it fails the run
// when the port is taken: an operator who asked for the page must be told at
// once, not find an empty one.
func (a *App) serveConsole(ctx context.Context) error {
	if a.console == nil {
		return nil
	}
	ln, err := net.Listen("tcp", a.ConsoleAddr())
	if err != nil {
		return fmt.Errorf("management page on %s: %w", a.ConsoleAddr(), err)
	}
	srv := &http.Server{Handler: a.console.Handler(), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdown)
	}()
	go func() { _ = srv.Serve(ln) }()
	if len(a.opts.ConsolePassword) > 0 {
		a.logf("[hivestrike] management page on http://%s (it asks for its password on every request, and is reachable from other machines; the password travels as it is, so use it over a network you trust or through a tunnel)", ln.Addr())
	} else {
		a.logf("[hivestrike] management page on http://%s (loopback only)", ln.Addr())
	}
	return nil
}

func (a *App) summary() string {
	chals, _ := a.board.ListChallenges(context.Background())
	counts := map[board.ChallengeStatus]int{}
	solved := 0
	for _, c := range chals {
		counts[c.Status]++
		if c.Status == board.StatusSolved {
			solved++
		}
	}
	total, _, _ := a.board.TokenTotalsAfter(context.Background(), a.floor.Token)
	stats := a.spawner.Stats()
	state := "running"
	if a.queen.Paused() {
		state = "held (" + a.queen.WhyHeld() + ")"
	}
	return fmt.Sprintf("%s | %d challenges, %d solved | scouting=%d blitz=%d swarm=%d parked=%d | bees active=%d done=%d panics=%d | tokens=%d",
		state, len(chals), solved, counts[board.StatusScouting], counts[board.StatusBlitz], counts[board.StatusSwarm],
		counts[board.StatusParked], stats.Active, stats.Done, stats.Panics, total.Tokens)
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
	// Reap orphaned zombie descendants when running directly as container PID 1
	// (without --init/tini) so they cannot exhaust the bee UID's RLIMIT_NPROC.
	runtime.StartZombieReaper(runCtx, a.logf)

	var watch tickWatch
	go a.watchTicks(runCtx, &watch, stuckAfter)

	// The first sync happens before the first tick, so the very first decision
	// already sees the challenge list. In hosted sandboxes the platform API or
	// task state may take a few seconds to become ready right after container
	// boot, so retry briefly before falling back to the periodic sync interval.
	a.mu.Lock()
	a.lastSync = time.Now()
	a.lastSummary = time.Now()
	a.lastTrim = time.Now()
	a.mu.Unlock()
	var firstSyncErr error
	for attempt := 0; attempt < 6; attempt++ {
		watch.begin(time.Now())
		firstSyncErr = a.SyncChallenges(runCtx)
		watch.end()
		if firstSyncErr == nil {
			break
		}
		if a.coord != nil && a.coord.Over() {
			break
		}
		if a.opts.Local || attempt == 5 {
			break
		}
		a.logf("[arena] startup sync attempt %d/6 failed, retrying in 5s: %v", attempt+1, firstSyncErr)
		select {
		case <-runCtx.Done():
			break
		case <-time.After(5 * time.Second):
		}
		if runCtx.Err() != nil {
			break
		}
	}
	if err := firstSyncErr; err != nil {
		a.logf("[arena] first sync failed, retrying every %s: %v", a.cfg.ArenaSyncInterval, err)
	}
	if a.coord != nil && a.coord.Over() {
		a.logf("[hivestrike] stopping: the scoring task has already ended on the range")
		return a.Finish()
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
		if a.coord != nil && a.coord.Over() {
			a.logf("[hivestrike] stopping: the scoring task has ended on the range")
			return a.Finish()
		}
		if a.cfg.ShouldExitWhenDone(a.opts.UntilSolved) && a.allSolved(runCtx) {
			a.logf("[hivestrike] stopping: every target challenge is solved")
			return a.Finish()
		}
		if a.runCapped() {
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
	if a.board != nil && a.runID != "" {
		sumMap := map[string]any{
			"solved":       report.Solved,
			"total":        len(report.Challenges),
			"tokens":       report.Tokens.Tokens,
			"cost_usd":     report.Tokens.CostUSD,
			"llm_calls":    report.Tokens.Calls,
			"flags_valid":  report.Flags.Accepted,
			"duration_sec": int64(report.EndedAt.Sub(report.StartedAt).Seconds()),
		}
		sumJSON, _ := json.Marshal(sumMap)
		status := "completed"
		if report.Capped == "run" {
			status = "capped"
		}
		_ = a.board.EndRun(context.Background(), a.runID, status, string(sumJSON))
	}
	a.mu.Lock()
	a.report = report
	a.mu.Unlock()
	// The report of a penetration test is read off the board, so it is
	// written before the board is closed.
	a.writePentestReport()
	a.close()
	if a.console != nil && len(a.opts.ConsolePassword) > 0 {
		// Said once at the end, and not on each wrong password: a stranger
		// trying passwords would otherwise fill the log.
		a.logf("[hivestrike] %d requests to the management page came without the right password", a.console.WrongPasswords())
	}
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

// Close releases everything the engine holds and does nothing else: no
// report is taken, none is written, and the log of the end of a run is not
// written. It is for an engine that was built and never run, as one that
// only had its configuration checked. Closing it again, or after a run
// ended, changes nothing.
func (a *App) Close() {
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return
	}
	a.closed = true
	a.mu.Unlock()
	a.close()
}

// close releases everything Wire built, in reverse order. It is safe to call
// twice.
func (a *App) close() {
	a.mu.Lock()
	closed := a.guardStop == nil
	a.mu.Unlock()
	if closed {
		return
	}
	// This also runs when the engine could not be built: whatever made Wire
	// fail calls it with the rest still missing. A part that was never built
	// has nothing to close, and nothing here may fail, or the reason Wire
	// failed is lost behind a panic.
	if a.spawner != nil {
		a.spawner.CancelAll()
	}
	close(a.guardStop)
	a.guardWG.Wait()
	a.mu.Lock()
	a.guardStop = nil
	a.mu.Unlock()
	if a.mcpMgr != nil {
		a.mcpMgr.Close()
	}
	if a.socks != nil {
		_ = a.socks.Close()
	}
	if a.proxy != nil {
		_ = a.proxy.Close()
	}
	if a.gateway != nil {
		_ = a.gateway.Close()
	}
	if a.testbed != nil {
		a.testbed.Close()
	}
	if a.board != nil {
		_, _ = a.board.DB().ExecContext(context.Background(), `PRAGMA wal_checkpoint(TRUNCATE);`)
		_ = a.board.Close()
	}
}

// LastReport is the report taken when the run finished, or nil before that.
// It stays readable after the board is closed.
func (a *App) LastReport() *Report {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.report
}

// Report builds a report from the live board. After a run has finished use
// LastReport: the board is closed by then.
func (a *App) Report() *Report {
	if a.board == nil {
		return nil
	}
	r := &Report{
		Mode:      a.mode,
		StartedAt: a.start,
		EndedAt:   time.Now(),
	}
	if a.opts.Duration > 0 {
		r.Duration = a.opts.Duration.String()
	} else {
		r.Duration = a.cfg.DailyRunDuration.String()
	}
	if runtime.DropActive() {
		r.PrivilegeSeparation = "subprocesses run as " + a.cfg.BeeUser
	} else {
		r.PrivilegeSeparation = "none"
	}
	// What the runner was told is what the run did. The YAML alone does not
	// say: on a range where a wrong submission costs score the capture path
	// is off unless the YAML chose otherwise.
	r.AutoSubmit = a.spawner.CapturePath()
	r.QueenPaused = a.queen.Paused()
	for _, p := range a.router.Profiles() {
		r.Models = append(r.Models, p.ID)
	}

	ctx := context.Background()
	chals, _ := a.board.ListChallenges(ctx)
	stats := a.spawner.Stats()
	for _, c := range chals {
		tok, _ := a.board.ChallengeTokensAfter(ctx, c.ID, a.floor.Token)
		cr := ChallengeReport{
			ID: c.ID, Title: c.Title, Track: string(c.Track), Difficulty: string(c.Difficulty),
			Status: string(c.Status), Points: c.BasePoints, ActiveSec: c.ActiveElapsedSec,
			Bees: stats.LaunchedByChallenge[c.ID], Tokens: tok.Tokens, Cost: tok.CostUSD,
			HintUnlocked: c.HintUnlocked,
		}
		if c.FlagSubmitted != "" {
			cr.Flag = maskFlag(c.FlagSubmitted)
		}
		if nFacts, err := a.board.CountFacts(ctx, c.ID); err == nil {
			cr.Facts = int(nFacts)
		}
		if dead, err := a.board.CountDeadEnds(ctx, c.ID); err == nil {
			cr.DeadEnds = int(dead)
		}
		// What each bee of the challenge was asked to carry, for the bees that
		// are on the board for it. A bee of an earlier run is not named: its
		// requests are not counted in this one.
		runs, err := a.board.BeeRunsOf(ctx, c.ID)
		if err != nil {
			return nil
		}
		for _, run := range runs {
			carried, err := a.board.BeeCarried(ctx, run.ID)
			if err != nil {
				return nil
			}
			if carried.Requests == 0 {
				continue
			}
			cr.Carried = append(cr.Carried, CarriedReport{Bee: run.ID, Role: run.Role, Requests: carried.Requests, Input: carried.Input, Largest: carried.Largest})
		}
		r.Challenges = append(r.Challenges, cr)
		if c.Status == board.StatusSolved {
			r.Solved++
		}
	}
	r.Runner = stats
	r.Tokens, r.ByTier, _ = a.board.TokenTotalsAfter(ctx, a.floor.Token)
	r.AllTimeTokens, _, _ = a.board.TokenTotalsAfter(ctx, 0)
	r.Guard, _ = a.board.GuardEventCounts(ctx, a.floor.GuardEvent)
	r.GuardDropped = int(a.guardDrops.Load())
	r.ObserverSteers, r.ObserverKills = a.observer.Stats()
	r.ObserverAsks = a.observer.Asks()
	r.Board, _ = a.board.Counts(ctx)
	if a.counts != nil {
		r.Flags.Accepted, r.Flags.Refused, r.Flags.Failed = a.counts.Stats()
	}
	// Flags on the ledger that no run got through yet deserve a look.
	for _, status := range []string{"pending", "submitting"} {
		n, _ := a.board.CountFlagLedger(ctx, status)
		r.Flags.Waiting += int(n)
	}
	a.mu.Lock()
	r.Warnings = append(r.Warnings, a.warnings...)
	r.Syncs, r.SyncErrors = a.syncs, a.syncErrors
	a.mu.Unlock()
	// The caps the run was given, and whether it reached them.
	r.ChallengeTokenCap, r.RunTokenCap = a.cfg.ChallengeTokenCap, a.cfg.RunTokenCap
	r.Parked = append([]capNote(nil), a.caps.spent...)
	if a.caps.runEnded {
		r.Capped = "run"
	}
	return r
}

// maskFlag keeps a report printable: enough to recognise a flag, not enough to
// copy one.
func maskFlag(flag string) string {
	r := []rune(flag)
	if len(r) <= 10 {
		return flag
	}
	return string(r[:12]) + "…"
}
