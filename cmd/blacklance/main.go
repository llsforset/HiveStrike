// Command blacklance runs the squad.
//
//	blacklance -config /app/config.yaml                             against a platform
//	blacklance -check                                               wiring and keys only, then exit
//	blacklance -local -duration 5m -report report.md                built-in testbed, real models
//	blacklance -local -scripted -tick 300ms -duration 1m            built-in testbed, built-in model
//	blacklance -mode ui -config /app/config.yaml                    the same, with the management page on 127.0.0.1:8080 (translation off by default)
//	blacklance -mode ui -ui-translate -config /app/config.yaml      the same, with online room translation enabled over the fast tier
//	blacklance -mode view -data ./local-data                        read-only management page over an existing data directory (no engine started)
//	blacklance -local -scripted -mode ui -ui-listen 8090            a rehearsal watched from the page
//	blacklance -mode ui -ui-listen 0.0.0.0:8080 -ui-password-env BLACKLANCE_UI_PASSWORD   the page opened from another machine
//
// -mode is ctf (the default), ui, or view. ctf opens no listener and is what a
// competition run uses; ui serves the management page beside the squad; view
// serves the read-only page over a data directory without starting the squad,
// proxy, or range client. See docs/RUN_MODES.md for the full mode and
// translation matrix. With -ui-password-env the page asks for a password on
// every read and write and listens where -ui-listen says; the files the page
// is made of are served without it, since the box that asks for the password
// is one of them.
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
	"strings"
	"syscall"
	"time"

	"github.com/llsforset/blacklance/internal/app"
	"github.com/llsforset/blacklance/internal/config"
	"github.com/llsforset/blacklance/internal/egress"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "remote-exec" {
		os.Exit(runRemoteExec(os.Args[2:]))
	}
	log.SetFlags(log.LstdFlags | log.Lmicroseconds)
	cfgPath := flag.String("config", "/app/config.yaml", "YAML configuration")
	catalogPath := flag.String("catalog", "/app/arsenal/catalog.yaml", "offline exact-match catalog (missing file: no arsenal_lookup tool)")
	exploitsPath := flag.String("exploits", "", "offline exploit index (default: exploits.yaml beside -catalog; missing file: lookups name no script)")
	mcpDir := flag.String("mcp-dir", "", "directory of <name>/server.py MCP servers (default: mcp_dir from the YAML)")
	dataDir := flag.String("data", "", "blackboard and workspaces (default: data_dir from the YAML; a scratch directory with -local)")
	local := flag.Bool("local", false, "fight the built-in testbed instead of a platform")
	scripted := flag.Bool("scripted", false, "run on the built-in scripted model and spend no tokens; needs -local")
	tick := flag.Duration("tick", 0, "commander decision interval (default: tick_interval from the YAML, 5s)")
	duration := flag.Duration("duration", 0, "stop after this long (default: daily_run_duration from the YAML)")
	reportPath := flag.String("report", "", "write the run report here (.md, or .json for machine readable)")
	check := flag.Bool("check", false, "validate the configuration and the wiring, then exit")
	untilSolved := flag.Bool("until-solved", false, "stop as soon as every challenge on the board is solved")
	mode := flag.String("mode", "ctf", "ctf: no listener (competition run); ui: serve the management page beside the squad; view: read-only page over -data without starting the engine")
	uiListen := flag.String("ui-listen", "127.0.0.1:8080", "address of the management page in -mode ui/view (without -ui-password-env only the port is read, and the interface is the loopback one)")
	uiPasswordEnv := flag.String("ui-password-env", "", "name of an environment variable that holds the password of the management page in -mode ui/view. With it the page asks for the password on every request and -ui-listen is listened on as written, so the page can be opened from another machine")
	uiTranslate := flag.Bool("ui-translate", false, "enable online room translation over the fast tier in -mode ui/view (default false; also enabled by BLACKLANCE_UI_TRANSLATE=1 or standalone BLACKLANCE_TRANSLATE_* env vars)")
	target := flag.String("target", "", "which range to fight: tsecbench, alictf, manual or local (default: target from the YAML)")
	challengesFlag := flag.String("challenges", "", "comma-separated challenge ID allowlist; overrides challenge_allowlist (empty = all; exits automatically when all are solved)")
	stuck := flag.Duration("stuck", 0, "give the engine up when one tick takes this long (default: stuck_after from the YAML, 5m)")
	flag.Parse()
	setFlags := map[string]bool{}
	flag.Visit(func(f *flag.Flag) { setFlags[f.Name] = true })
	if !setFlags["mode"] {
		if v := strings.TrimSpace(os.Getenv("BLACKLANCE_MODE")); v != "" {
			*mode = strings.ToLower(v)
		}
	}
	if !setFlags["ui-listen"] {
		if v := strings.TrimSpace(os.Getenv("BLACKLANCE_UI_LISTEN")); v != "" {
			*uiListen = v
		}
	}
	if *mode != "ctf" && *mode != "ui" && *mode != "view" {
		log.Printf("blacklance: -mode must be ctf, ui, or view, not %q", *mode)
		os.Exit(2)
	}
	hasUI := *mode == "ui" || *mode == "view"
	if *uiTranslate && !hasUI {
		log.Printf("blacklance: -ui-translate is for -mode ui or -mode view")
		os.Exit(2)
	}

	// The password of the page comes from the environment and is never a
	// flag: a flag is read by everyone who can list the processes of the host.
	var uiPassword []byte
	if *uiPasswordEnv != "" {
		if !hasUI {
			log.Printf("blacklance: -ui-password-env is for -mode ui or -mode view")
			os.Exit(2)
		}
		value, set := os.LookupEnv(*uiPasswordEnv)
		if !set || value == "" {
			log.Printf("blacklance: the environment variable %s is not set or is empty", *uiPasswordEnv)
			os.Exit(2)
		}
		uiPassword = []byte(value)
	}

	var translateStandalone app.StandaloneTranslateConfig
	enableTranslate := false
	if hasUI {
		var terr error
		translateStandalone, _, terr = app.LoadTranslateConfigFromEnv()
		if terr != nil {
			log.Printf("blacklance: %v", terr)
			os.Exit(2)
		}
		enableTranslate = *uiTranslate || app.TranslateEnvEnabled()
	} else if app.TranslateEnvEnabled() || os.Getenv(app.EnvTranslateBaseURL) != "" || os.Getenv(app.EnvTranslateModel) != "" || os.Getenv(app.EnvTranslateAPIKey) != "" {
		log.Printf("[blacklance] -mode ctf: ignoring translation environment variables (no console listener started)")
	}

	// A rehearsal or read-only view needs no YAML when the default path is absent.
	if (*local || *mode == "view") && *cfgPath == "/app/config.yaml" {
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
		log.Printf("blacklance: %v", err)
		os.Exit(2)
	}
	// The command line decides which range, over the YAML. An unknown name
	// is refused here, before anything is built: the wiring would build a
	// range nobody wrote. -local alone is the built-in testbed; -local with
	// -target looks at a range as well, which is what -check does.
	if *target != "" {
		if !config.KnownTarget(*target) {
			log.Printf("blacklance: -target must be one of %s, not %q", strings.Join(config.KnownTargets, ", "), *target)
			os.Exit(2)
		}
		cfg.Target = *target
	}
	// In interactive UI mode, allow launching tasks dynamically from the chat
	// launcher whenever target is manual with no static scope_file (or when no
	// platform/local target is configured at all).
	if *mode == "ui" && !*local {
		if cfg.Target == config.TargetManual && strings.TrimSpace(cfg.Manual.ScopeFile) == "" {
			cfg.Manual.Dynamic = true
		} else if cfg.Target == "" && strings.TrimSpace(cfg.ArenaBaseURL) == "" && strings.TrimSpace(cfg.BenchmarkBaseURL) == "" {
			cfg.Target = config.TargetManual
			cfg.Manual.Dynamic = true
		}
	}
	if *mcpDir != "" {
		cfg.MCPDir = *mcpDir
	}
	if *dataDir != "" {
		cfg.DataDir = *dataDir
	} else if *local && os.Getenv("BLACKLANCE_DATA_DIR") == "" {
		// A rehearsal proves the engine from an empty board, and never touches
		// the blackboard of a real campaign. Each one gets a directory of its
		// own: on a board that an earlier rehearsal had already solved there
		// would be nothing left to do, and the report would read as a success
		// without a single operator having run.
		scratch, err := os.MkdirTemp(os.TempDir(), "blacklance-rehearsal-")
		if err != nil {
			log.Printf("blacklance: could not create a directory for the rehearsal: %v", err)
			os.Exit(2)
		}
		cfg.DataDir = scratch
		log.Printf("[blacklance] local rehearsal, data goes to %s (-data to keep one board)", scratch)
	}
	if *duration > 0 {
		cfg.DailyRunDuration = *duration
	}
	if *challengesFlag != "" {
		cfg.ChallengeAllowlist = config.NormalizeChallengeIDs(strings.Split(*challengesFlag, ","))
	}

	if *mode == "view" {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		started := false
		if err := app.ServeView(ctx, app.ViewOptions{
			Config:              cfg,
			ConsoleAddr:         *uiListen,
			ConsolePassword:     uiPassword,
			ConsoleTranslate:    enableTranslate,
			TranslateStandalone: translateStandalone,
			CheckOnly:           *check,
			Logf:                log.Printf,
			OnListen:            func(string) { started = true },
		}); err != nil {
			log.Printf("blacklance: %v", err)
			if *check || !started {
				os.Exit(2)
			}
			os.Exit(1)
		}
		if *check {
			fmt.Println("configuration and wiring are fine")
		}
		return
	}

	engine, err := app.Wire(app.Options{
		Config: cfg, ConfigPath: *cfgPath, CatalogPath: *catalogPath, ExploitsPath: *exploitsPath,
		Local: *local, Scripted: *scripted, TickInterval: *tick, ReportPath: *reportPath, UntilSolved: *untilSolved,
		Console: *mode == "ui", ConsoleAddr: *uiListen, ConsolePassword: uiPassword,
		ConsoleTranslate: enableTranslate, TranslateStandalone: translateStandalone, CheckOnly: *check, StuckAfter: *stuck,
		Logf: log.Printf,
	})
	if err != nil {
		log.Printf("blacklance: %v", err)
		os.Exit(2)
	}
	if *check {
		// The check is a look, not a run: it ends by closing what was built and
		// nothing more. The end of a run takes a report and, on a penetration
		// test, writes one over the report of the run before; a check that
		// ended the way a run ends replaced it with one that says nothing
		// was found.
		// A file that holds the arena token and can be read by the operators is not
		// a warning to read past: the check fails until it is fixed.
		if leaks := engine.CredentialLeaks(); len(leaks) > 0 {
			for _, leak := range leaks {
				log.Printf("blacklance: %s", leak)
			}
			engine.Close()
			os.Exit(2)
		}
		// A range that starts its targets is asked for its list once before
		// the command says the wiring is fine: an address or a token that is
		// wrong, or a task that is already over, is found here and not an
		// hour into an unattended run. Each ends the command as a setup that
		// cannot run, which the watchdog does not restart.
		checkCtx, cancelCheck := context.WithTimeout(context.Background(), 30*time.Second)
		st, err := engine.CheckRange(checkCtx)
		cancelCheck()
		if err != nil {
			log.Printf("blacklance: the range cannot be used: %v", err)
			engine.Close()
			os.Exit(2)
		}
		if st != nil {
			fmt.Println(st)
		}
		fmt.Println("configuration and wiring are fine")
		engine.Close()
		return
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := engine.Run(ctx); err != nil {
		log.Printf("blacklance: %v", err)
		os.Exit(1)
	}
	// The report closes the log of every run.
	if r := engine.LastReport(); r != nil {
		fmt.Println(r.Markdown())
	}
}

func runRemoteExec(args []string) int {
	fs := flag.NewFlagSet("remote-exec", flag.ContinueOnError)
	serverID := fs.String("server", "", "jump host server id")
	dataDir := fs.String("data", "", "blacklance data directory")
	workdir := fs.String("workdir", "", "local working directory")
	if err := fs.Parse(args); err != nil {
		fmt.Fprintf(os.Stderr, "blacklance remote-exec: %v\n", err)
		return 2
	}
	argv := fs.Args()
	if len(argv) == 0 {
		fmt.Fprintln(os.Stderr, "blacklance remote-exec: missing command")
		return 2
	}
	if strings.TrimSpace(*serverID) == "" || strings.TrimSpace(*dataDir) == "" {
		fmt.Fprintln(os.Stderr, "blacklance remote-exec: --server and --data are required")
		return 2
	}
	code, err := egress.CallExec(egress.ExecSocket(*dataDir), strings.TrimSpace(*serverID), *workdir, argv, os.Stdout, os.Stderr)
	if err != nil {
		fmt.Fprintf(os.Stderr, "blacklance remote-exec: %v\n", err)
		if code == 0 {
			code = 1
		}
	}
	return code
}
