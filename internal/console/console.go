// Package console is the management page of BlackLance: what the squad knows,
// what each operator did and what was said in the rooms, served by the engine
// itself. It listens on the loopback interface of its own host, and on
// another interface only when a password is set: every read and every write
// then waits for it.
//
// It shows, and it offers the engine's few controls to the operator. Nothing
// here writes to the blackboard or sends anything to a target on its own. A
// page loads from the engine and asks it for JSON; no script, font or style
// is fetched from anywhere else.
//
// Text of a target, of a model or of another agent goes out as JSON and is
// put on the page as text (textContent), never as markup.
package console

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/llsforset/blacklance/internal/board"
)

//go:embed web
var web embed.FS

// LogLine is one line of the engine's log, as the page shows it.
type LogLine struct {
	At   string `json:"at"`
	Text string `json:"text"`
}

// Console serves the management page and its data.
type Console struct {
	board *board.Board
	state EngineState
	// operator is the engine's hand on the squad. Nil means the console can
	// only show.
	operator Operator
	// ranges is the engine's view of the range it fights on. Nil means the
	// page is told there is none.
	ranges RangeReader
	// historyDir optionally holds read-only archived SQLite snapshots (*.db).
	historyDir string
	// models provides hot-reloadable model profile management when wired.
	models ModelStore
	// egress provides jump-host SSH proxy & command-forwarding management when wired.
	egress EgressManager
	// chat provides interactive non-CTF chat task launching when wired.
	chat ChatTaskManager
	// missions provides pluggable scenario packs, per-pack concurrency editing,
	// deliverable review, and coverage checklist inspection when wired.
	missions MissionManager
	// translator provides cached LLM-backed EN/ZH chat translation when wired.
	translator Translator
	// dedupHits reports live semantic bash-dedup cache hits when wired.
	dedupHits func() int64

	xlateMu       sync.Mutex
	xlateInflight map[string]*xlateFlight
	xlateSem      chan struct{}

	logMu  sync.Mutex
	log    []LogLine
	since  time.Time
	logMax int

	// password is what every request carries when the page is served
	// beyond the loopback interface; empty asks for nothing. wrong counts
	// the requests that came without it.
	passwordMu sync.Mutex
	password   string
	wrong      int

	// What the board holds as flags, for the gate on the way to a page. It is
	// read at most once a second.
	flagMu sync.Mutex
	flags  []string
	flagAt time.Time
}

// EngineState is what the console reads of the running engine besides the
// blackboard.
type EngineState interface {
	// Counts is how many operators are running and how many have ended.
	Counts() (active, done int)
	// Mode names what the engine is fighting: a platform, the built-in testbed.
	Mode() string
	// CommanderState says whether the commander is holding the ladder, and why.
	CommanderState() (paused bool, note string)
	// Running is the ids of the operators the engine has at work now.
	Running() []string
	// Switches is what features the squad runs with, each by the name
	// BLACKLANCE_DISABLE knows and whether it is on.
	Switches() map[string]bool
}

// New builds a console over a blackboard. The board is read; nothing is
// written through it. state may be nil, for a console over a board alone.
func New(b *board.Board, state EngineState) *Console {
	return &Console{
		board:         b,
		state:         state,
		since:         time.Now(),
		logMax:        400,
		xlateInflight: make(map[string]*xlateFlight),
		xlateSem:      make(chan struct{}, maxTranslateConcurrency),
	}
}

// SetHistoryDir enables discovery of read-only archived SQLite blackboards (*.db).
func (c *Console) SetHistoryDir(dir string) { c.historyDir = dir }

// SetModelStore attaches the live model configuration & hot-reload handler.
func (c *Console) SetModelStore(s ModelStore) { c.models = s }

// SetEgressManager attaches the live egress proxy & jump-host manager.
func (c *Console) SetEgressManager(m EgressManager) { c.egress = m }

// SetChatTaskManager attaches the interactive non-CTF chat task launcher.
func (c *Console) SetChatTaskManager(m ChatTaskManager) { c.chat = m }

// SetMissionManager attaches the pluggable mission pack, concurrency config,
// and deliverable/checklist manager.
func (c *Console) SetMissionManager(m MissionManager) { c.missions = m }

// SetTranslator attaches the fast-tier batch translator for EN/ZH room toggle.
func (c *Console) SetTranslator(t Translator) { c.translator = t }

// SetDedupHits attaches a callback returning live semantic probe dedup hits.
func (c *Console) SetDedupHits(fn func() int64) { c.dedupHits = fn }

// Logf is a log function the engine can write its lines with, so the page can
// show the last of them.
func (c *Console) Logf(format string, args ...any) {
	line := LogLine{At: time.Now().Format("15:04:05"), Text: strings.TrimRight(strings.TrimSpace(fmt.Sprintf(format, args...)), "\n")}
	c.logMu.Lock()
	defer c.logMu.Unlock()
	c.log = append(c.log, line)
	if len(c.log) > c.logMax {
		c.log = c.log[len(c.log)-c.logMax:]
	}
}

func (c *Console) recentLogs() []LogLine {
	c.logMu.Lock()
	defer c.logMu.Unlock()
	out := make([]LogLine, len(c.log))
	copy(out, c.log)
	return out
}

// readRoute is one read of the page: a pattern and what the console answers
// it with.
type readRoute struct {
	Pattern string
	Answer  func(http.ResponseWriter, *http.Request)
}

// reads is every read of the page. The handler is registered from it, and a
// test asks each read of this list for a flag: a read that is not named here
// cannot be served, and so cannot be one nobody has looked at.
func (c *Console) reads() []readRoute {
	return []readRoute{
		{"GET /api/overview", c.apiOverview},
		{"GET /api/range", c.apiRange},
		{"GET /api/challenges", c.apiChallenges},
		{"GET /api/challenges/{id}", c.apiChallenge},
		{"GET /api/challenges/{id}/graph", c.apiChallengeGraph},
		{"GET /api/operators/{id}/calls", c.apiOperatorCalls},
		{"GET /api/graph", c.apiGraph},
		{"GET /api/rooms", c.apiRooms},
		{"GET /api/rooms/{channel}", c.apiRoom},
		{"GET /api/runs", c.apiRuns},
		{"GET /api/runs/{id}/telemetry", c.apiRunTelemetry},
		{"GET /api/runs/{id}/rooms", c.apiRunRooms},
		{"GET /api/runs/{id}/rooms/{channel}", c.apiRunRoom},
		{"GET /api/telemetry", c.apiTelemetry},
		{"GET /api/allowlist", c.apiAllowlist},
		{"GET /api/models", c.apiModels},
		{"GET /api/help", c.apiHelp},
		{"GET /api/logs", c.apiLogs},
		{"GET /api/data-mask", c.apiDataMaskGet},
		{"GET /api/data-mask/hits", c.apiDataMaskHitsGet},
		{"GET /api/data-mask/sessions", c.apiDataMaskSessionsGet},
		{"GET /api/servers", c.apiServersList},
		{"GET /api/egress", c.apiEgressGet},
		{"GET /api/egress/profiles", c.apiEgressProfilesList},
		{"GET /api/egress/command-lists", c.apiEgressCommandListsGet},
		{"GET /api/chat/sessions", c.apiChatSessionsList},
		{"GET /api/missions", c.apiMissionsList},
	}
}

// Handler is the console over HTTP.
//
// The page is made of two kinds of answer. Its files — the markup, the
// scripts and the style — are served to anyone: they carry nothing of a run,
// and the box that asks for the password is one of them, so a browser must
// be able to load them before the password is typed. Everything it reads
// and every way it acts waits for the password when one is set: nothing of
// a run is answered without it, and no order can be given.
func (c *Console) Handler() http.Handler {
	// The page's files come out of the binary. Each is named, so nothing else
	// in the binary is reachable through the console.
	files := http.NewServeMux()
	files.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		http.ServeFileFS(w, r, web, "web/index.html")
	})
	for _, name := range []string{"app.js", "pages.js", "graph.js", "detail.js", "range.js", "telemetry.js", "models.js", "chat.js", "mask.js", "egress.js", "gate.js"} {
		files.HandleFunc("GET /"+name, func(w http.ResponseWriter, r *http.Request) {
			http.ServeFileFS(w, r, web, "web/"+name)
		})
	}
	files.HandleFunc("GET /style.css", func(w http.ResponseWriter, r *http.Request) {
		http.ServeFileFS(w, r, web, "web/style.css")
	})

	mux := http.NewServeMux()
	for _, r := range c.reads() {
		mux.HandleFunc(r.Pattern, r.Answer)
	}
	// The ways the page acts on the engine. Each is a JSON request checked by
	// fromTheConsole and (when configured) the console password.
	mux.HandleFunc("POST /api/control/{action}", c.apiControl)
	mux.HandleFunc("POST /api/rooms/translate", c.apiTranslate)
	mux.HandleFunc("PUT /api/models", c.apiModelsPut)
	mux.HandleFunc("POST /api/models", c.apiModelsPost)
	mux.HandleFunc("PUT /api/models/{id}", c.apiModelPut)
	mux.HandleFunc("DELETE /api/models/{id}", c.apiModelDelete)
	mux.HandleFunc("POST /api/models/{id}/test", c.apiModelTest)
	mux.HandleFunc("PUT /api/data-mask", c.apiDataMaskPut)
	mux.HandleFunc("POST /api/data-mask/preview", c.apiDataMaskPreview)
	mux.HandleFunc("DELETE /api/data-mask/hits", c.apiDataMaskHitsDelete)
	mux.HandleFunc("POST /api/servers", c.apiServerCreate)
	mux.HandleFunc("PUT /api/servers/{id}", c.apiServerUpdate)
	mux.HandleFunc("DELETE /api/servers/{id}", c.apiServerDelete)
	mux.HandleFunc("POST /api/servers/test", c.apiServerTest)
	mux.HandleFunc("POST /api/servers/{id}/test", c.apiServerTest)
	mux.HandleFunc("PUT /api/egress", c.apiEgressPut)
	mux.HandleFunc("POST /api/egress/profiles", c.apiEgressProfileCreate)
	mux.HandleFunc("PUT /api/egress/profiles/{id}", c.apiEgressProfileUpdate)
	mux.HandleFunc("POST /api/egress/profiles/{id}/activate", c.apiEgressProfileActivate)
	mux.HandleFunc("DELETE /api/egress/profiles/{id}", c.apiEgressProfileDelete)
	mux.HandleFunc("POST /api/egress/command-lists", c.apiEgressCommandListCreate)
	mux.HandleFunc("PUT /api/egress/command-lists/{id}", c.apiEgressCommandListUpdate)
	mux.HandleFunc("DELETE /api/egress/command-lists/{id}", c.apiEgressCommandListDelete)
	mux.HandleFunc("POST /api/chat/sessions", c.apiChatSessionCreate)
	mux.HandleFunc("GET /api/chat/sessions/{id}", c.apiChatSessionGet)
	mux.HandleFunc("POST /api/chat/sessions/{id}/send", c.apiChatSessionSend)
	mux.HandleFunc("POST /api/chat/sessions/{id}/launch", c.apiChatSessionLaunch)
	mux.HandleFunc("POST /api/chat/sessions/{id}/stop", c.apiChatSessionStop)
	mux.HandleFunc("POST /api/chat/sessions/{id}/resume", c.apiChatSessionResume)
	mux.HandleFunc("DELETE /api/chat/sessions/{id}", c.apiChatSessionDelete)
	mux.HandleFunc("GET /api/tasks/{id}/report.md", c.apiTaskReportMarkdown)
	mux.HandleFunc("PUT /api/missions/{kind}/concurrency", c.apiMissionConcurrencyPut)
	mux.HandleFunc("GET /api/tasks/{id}/deliverables", c.apiTaskDeliverablesGet)
	mux.HandleFunc("GET /api/tasks/{id}/deliverables/{ver}/file", c.apiTaskDeliverableFileGet)
	mux.HandleFunc("POST /api/tasks/{id}/deliverables/{ver}/review", c.apiTaskDeliverableReviewPost)
	mux.HandleFunc("GET /api/tasks/{id}/checklist", c.apiTaskChecklistGet)

	return headers(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// A file of the page is told by its handler being registered for
		// exactly its method and path.
		if _, pattern := files.Handler(r); pattern != "" {
			files.ServeHTTP(w, r)
			return
		}
		// With a password set, nothing else is answered without it: not a
		// read, and not a write. It is what lets the page be served on another
		// interface than the loopback one.
		if !c.authorized(r) {
			c.askPassword(w, r)
			return
		}
		mux.ServeHTTP(w, r)
	}))
}

// headers is what every answer carries. The page is a console of a running
// engine: nothing of it is cached, and nothing is loaded from another origin.
func headers(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Cache-Control", "no-store")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self'; connect-src 'self'; img-src 'self' data:; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
		h.Set("X-Frame-Options", "DENY")
		next.ServeHTTP(w, r)
	})
}

// Serve listens on the address until the context ends. The address is the
// loopback one unless the engine set a password, which is what lets it be
// another.
func (c *Console) Serve(ctx context.Context, addr string) error {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	srv := &http.Server{Handler: c.Handler(), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdown)
	}()
	err = srv.Serve(ln)
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}
