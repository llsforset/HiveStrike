// Command hivestrike runs the swarm.
//
//	hivestrike -config /app/config.yaml                             against a platform
//	hivestrike -check                                               wiring and keys only, then exit
//	hivestrike -local -duration 5m -report report.md                built-in testbed, real models
//	hivestrike -local -scripted -tick 300ms -duration 1m            built-in testbed, built-in model
//	hivestrike -mode ui -config /app/config.yaml                    the same, with the management page on 127.0.0.1:8080
//	hivestrike -local -scripted -mode ui -ui-listen 8090            a rehearsal watched from the page
//	hivestrike -mode ui -ui-listen 0.0.0.0:8080 -ui-password-env HIVESTRIKE_UI_PASSWORD   the page opened from another machine
//
// -mode is ctf (the default) or ui. ctf opens no listener and is what a
// competition run uses; ui serves the management page on the loopback
// interface beside the swarm. With -ui-password-env the page asks for a
// password on every read and write and listens where -ui-listen says; the
// files the page is made of are served without it, since the box that asks
// for the password is one of them.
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
	mode := flag.String("mode", "ctf", "ctf: no listener (a competition run); ui: serve the management page")
	uiListen := flag.String("ui-listen", "127.0.0.1:8080", "address of the management page in -mode ui (without -ui-password-env only the port is read, and the interface is the loopback one)")
	uiPasswordEnv := flag.String("ui-password-env", "", "name of an environment variable that holds the password of the management page. With it the page asks for the password on every request and -ui-listen is listened on as written, so the page can be opened from another machine")
	target := flag.String("target", "", "which range to fight: tsecbench, alictf, manual or local (default: target from the YAML)")
	challengesFlag := flag.String("challenges", "", "comma-separated challenge ID allowlist; overrides challenge_allowlist (empty = all; exits automatically when all are solved)")
	stuck := flag.Duration("stuck", 0, "give the engine up when one tick takes this long (default: stuck_after from the YAML, 5m)")
	flag.Parse()
	if *mode != "ctf" && *mode != "ui" {
		log.Printf("hivestrike: -mode must be ctf or ui, not %q", *mode)
		os.Exit(2)
	}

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
	// The command line decides which range, over the YAML. An unknown name
	// is refused here, before anything is built: the wiring would build a
	// range nobody wrote. -local alone is the built-in testbed; -local with
	// -target looks at a range as well, which is what -check does.
	if *target != "" {
		if !config.KnownTarget(*target) {
			log.Printf("hivestrike: -target must be one of %s, not %q", strings.Join(config.KnownTargets, ", "), *target)
			os.Exit(2)
		}
		cfg.Target = *target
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
	if *challengesFlag != "" {
		cfg.ChallengeAllowlist = config.NormalizeChallengeIDs(strings.Split(*challengesFlag, ","))
	}

	// The password of the page comes from the environment and is never a
	// flag: a flag is read by everyone who can list the processes of the host.
	var uiPassword []byte
	if *uiPasswordEnv != "" {
		if *mode != "ui" {
			log.Printf("hivestrike: -ui-password-env is for -mode ui")
			os.Exit(2)
		}
		value, set := os.LookupEnv(*uiPasswordEnv)
		if !set || value == "" {
			log.Printf("hivestrike: the environment variable %s is not set or is empty", *uiPasswordEnv)
			os.Exit(2)
		}
		uiPassword = []byte(value)
	}
	engine, err := app.Wire(app.Options{
		Config: cfg, ConfigPath: *cfgPath, CatalogPath: *catalogPath,
		Local: *local, Scripted: *scripted, TickInterval: *tick, ReportPath: *reportPath, UntilSolved: *untilSolved,
		Console: *mode == "ui", ConsoleAddr: *uiListen, ConsolePassword: uiPassword, StuckAfter: *stuck,
		Logf: log.Printf,
	})
	if err != nil {
		log.Printf("hivestrike: %v", err)
		os.Exit(2)
	}
	if *check {
		// The check is a look, not a run: it ends by closing what was built and
		// nothing more. The end of a run takes a report and, on a penetration
		// test, writes one over the report of the run before; a check that
		// ended the way a run ends replaced it with one that says nothing
		// was found.
		// A file that holds the arena token and can be read by the bees is not
		// a warning to read past: the check fails until it is fixed.
		if leaks := engine.CredentialLeaks(); len(leaks) > 0 {
			for _, leak := range leaks {
				log.Printf("hivestrike: %s", leak)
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
			log.Printf("hivestrike: the range cannot be used: %v", err)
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
		log.Printf("hivestrike: %v", err)
		os.Exit(1)
	}
	// The report closes the log of every run.
	if r := engine.LastReport(); r != nil {
		fmt.Println(r.Markdown())
	}
}
