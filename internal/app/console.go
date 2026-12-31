package app

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/llsforset/blacklance/internal/board"
	"github.com/llsforset/blacklance/internal/config"
	"github.com/llsforset/blacklance/internal/console"
	"github.com/llsforset/blacklance/internal/llm"
	"github.com/llsforset/blacklance/internal/rtk"
)

// The management page. It is part of the engine and served by it, on the
// loopback interface of its own host; with a password it is served on the
// interface the address names, so it can be opened from another machine.
//
// ctf mode, the default, opens no listener for it: the engine does exactly
// what it did before the page existed. ui mode serves it beside the squad.
// view mode serves the read-only page over a local data directory without
// starting the commander, operators, proxy, or range client.

// consoleState is what the page reads of the running engine besides the
// blackboard.
type consoleState struct {
	app *App
}

func (s consoleState) Counts() (active, done int) {
	st := s.app.Runner().Stats()
	return st.Active, st.Done
}

func (s consoleState) Mode() string { return s.app.mode }

func (s consoleState) CommanderState() (paused bool, note string) {
	return s.app.Commander().Paused(), ""
}

// Running is the ids of the operators the engine has at work now.
func (s consoleState) Running() []string { return s.app.Runner().RunningOperatorIDs() }

var _ console.EngineState = consoleState{}

// Switches is what features the squad runs with, by the name
// BLACKLANCE_DISABLE knows. A switch that was switched off at start-up is
// off for the whole run.
func (s consoleState) Switches() map[string]bool {
	f := s.app.Runner().Features()
	return map[string]bool{
		"rtk": f.RTK, "observer": f.Observer, "fastpath": f.FastPath, "deadends": f.DeadEnds, "arsenal": f.Arsenal,
		"boardread": f.BoardRead, "claimorder": f.ClaimOrder, "rebuttals": f.Rebuttals,
		"autonomy": f.Autonomy, "requestoperators": f.RequestOperators, "verification": f.Verification, "bounties": f.Bounties, "votes": f.Votes, "disputes": f.Disputes, "difficulty": f.Difficulty,
		"council": f.Council, "boardsync": f.BoardSync, "llmcompaction": f.LLMCompaction,
	}
}

type viewState struct{}

func (viewState) Counts() (active, done int)     { return 0, 0 }
func (viewState) Mode() string                   { return "view (read-only)" }
func (viewState) CommanderState() (bool, string) { return true, "read-only view" }
func (viewState) Running() []string              { return nil }
func (viewState) Switches() map[string]bool      { return nil }

var _ console.EngineState = viewState{}

// ViewOptions configures the standalone read-only console (-mode view).
type ViewOptions struct {
	Config              *config.Config
	ConsoleAddr         string
	ConsolePassword     []byte
	ConsoleTranslate    bool
	TranslateStandalone StandaloneTranslateConfig
	CheckOnly           bool
	Logf                func(format string, args ...any)
	// OnListen is called with the actual bound address once the listener is up.
	OnListen func(addr string)
}

func resolveConsoleAddr(rawAddr string, password []byte) (string, error) {
	addr, err := consoleListenAddress(Options{ConsoleAddr: rawAddr, ConsolePassword: password})
	if err != nil {
		return "", err
	}
	if len(password) > 0 {
		return addr, nil
	}
	_, port, splitErr := net.SplitHostPort(rawAddr)
	if splitErr != nil || port == "" {
		port = "8080"
	}
	return net.JoinHostPort("127.0.0.1", port), nil
}

// ServeView serves the management console over an existing (or fresh) data
// directory without starting the engine, commander, operators, proxy, or arena client,
// and without mutating recorded run rows. The only writes performed are schema
// migration of blacklance.db (so message_translations exists) and caching
// optional translations when translation is explicitly enabled.
func ServeView(ctx context.Context, opts ViewOptions) error {
	logf := opts.Logf
	if logf == nil {
		logf = log.Printf
	}
	cfg := opts.Config
	if cfg == nil {
		var err error
		cfg, err = config.Load("")
		if err != nil {
			return err
		}
	}
	if err := opts.TranslateStandalone.Validate(); err != nil {
		return fmt.Errorf("translation: %w", err)
	}
	addr, err := resolveConsoleAddr(opts.ConsoleAddr, opts.ConsolePassword)
	if err != nil {
		return fmt.Errorf("management page: %w", err)
	}
	dataDir := strings.TrimSpace(cfg.DataDir)
	if dataDir == "" {
		return errors.New("data_dir is required in view mode (pass -data)")
	}
	if err := rtk.SetFlagPattern(cfg.FlagRegex); err != nil {
		return fmt.Errorf("flag_regex: %w", err)
	}
	board.SetFlagRedactor(func(text string) string {
		for _, flag := range rtk.ExtractCandidateFlags(text) {
			text = strings.ReplaceAll(text, flag, "[flag]")
		}
		return text
	})

	var router *llm.Router
	if opts.ConsoleTranslate && !opts.TranslateStandalone.Configured() {
		profiles := append([]config.ModelProfile(nil), cfg.Models...)
		if overlay, ok, oerr := config.LoadModelsOverlay(dataDir); oerr != nil {
			logf("[blacklance] WARNING: could not read models.yaml overlay: %v", oerr)
		} else if ok && len(overlay) > 0 {
			profiles = overlay
		}
		if len(profiles) > 0 {
			router = llm.NewRouter(profiles, nil)
			router.SetLogf(logf)
			if secrets, serr := config.LoadModelSecrets(dataDir); serr == nil {
				for id, k := range secrets {
					router.SetAPIKey(id, k)
				}
			}
		}
		if router == nil || len(router.ProfilesByTier("fast")) == 0 {
			router = nil
			logf("[blacklance] WARNING: -ui-translate requested in view mode, but no fast-tier model is configured (pass -config or set %s and %s); translation stays disabled",
				EnvTranslateBaseURL, EnvTranslateModel)
		}
	}
	tr, trDesc, err := buildTranslator(opts.ConsoleTranslate, opts.TranslateStandalone, router)
	if err != nil {
		return fmt.Errorf("translation: %w", err)
	}
	if opts.CheckOnly {
		logf("[blacklance] view mode check: listen=%s data=%s translation=%s", addr, dataDir, trDesc)
		return nil
	}

	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return fmt.Errorf("create data_dir %q: %w", dataDir, err)
	}
	dbPath := filepath.Join(dataDir, "blacklance.db")
	b, err := board.Open(dbPath)
	if err != nil {
		return err
	}
	defer func() { _ = b.Close() }()

	c := console.New(b, viewState{})
	historyDir := filepath.Join(dataDir, "history")
	c.SetHistoryDir(historyDir)
	c.SetPassword(opts.ConsolePassword)
	if tr != nil {
		c.SetTranslator(tr)
	}
	combinedLog := func(format string, args ...any) {
		logf(format, args...)
		c.Logf(format, args...)
	}
	if router != nil {
		router.SetLogf(combinedLog)
	}

	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("management page on %s: %w", addr, err)
	}
	srv := &http.Server{Handler: c.Handler(), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdown)
	}()
	if len(opts.ConsolePassword) > 0 {
		combinedLog("[blacklance] read-only management page on http://%s (it asks for its password on every request; data=%s, history=%s)", ln.Addr(), dataDir, historyDir)
	} else {
		combinedLog("[blacklance] read-only management page on http://%s (loopback only; data=%s, history=%s)", ln.Addr(), dataDir, historyDir)
	}
	combinedLog("[blacklance] console translation: %s", trDesc)
	if opts.OnListen != nil {
		opts.OnListen(ln.Addr().String())
	}
	err = srv.Serve(ln)
	if len(opts.ConsolePassword) > 0 {
		logf("[blacklance] %d requests to the management page came without the right password", c.WrongPasswords())
	}
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}
