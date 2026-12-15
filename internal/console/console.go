// Package console is the management page of HiveStrike: what the swarm knows,
// what each bee did and what was said in the rooms, served by the engine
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

	"github.com/llsforset/HiveStrike/internal/board"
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
	// operator is the engine's hand on the swarm. Nil means the console can
	// only show.
	operator Operator
	// ranges is the engine's view of the range it fights on. Nil means the
	// page is told there is none.
	ranges RangeReader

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
	// Counts is how many bees are running and how many have ended.
	Counts() (active, done int)
	// Mode names what the engine is fighting: a platform, the built-in testbed.
	Mode() string
	// QueenState says whether the queen is holding the ladder, and why.
	QueenState() (paused bool, note string)
	// Running is the ids of the bees the engine has at work now.
	Running() []string
	// Switches is what features the swarm runs with, each by the name
	// HIVESTRIKE_DISABLE knows and whether it is on.
	Switches() map[string]bool
}

// New builds a console over a blackboard. The board is read; nothing is
// written through it. state may be nil, for a console over a board alone.
func New(b *board.Board, state EngineState) *Console {
	return &Console{board: b, state: state, since: time.Now(), logMax: 400}
}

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
		{"GET /api/graph", c.apiGraph},
		{"GET /api/rooms", c.apiRooms},
		{"GET /api/rooms/{channel}", c.apiRoom},
		{"GET /api/help", c.apiHelp},
		{"GET /api/logs", c.apiLogs},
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
	for _, name := range []string{"app.js", "pages.js", "graph.js", "detail.js", "range.js", "gate.js"} {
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
	// The ways the page acts on the engine. Each is a POST with JSON, so another
	// page cannot set them off by a link or an image.
	mux.HandleFunc("POST /api/control/{action}", c.apiControl)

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
