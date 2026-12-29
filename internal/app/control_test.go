package app

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/llsforset/blacklance/internal/board"
	"github.com/llsforset/blacklance/internal/console"
)

// wired is an engine on the built-in testbed with the built-in model, with its
// challenges on the board and not yet run: the operator is tried on it before
// the commander has sent a single operator.
func wired(t *testing.T) *App {
	t.Helper()
	app, err := Wire(Options{
		Config: testConfig(t), Local: true, Scripted: true,
		TickInterval: 250 * time.Millisecond, CatalogPath: filepath.Join("..", "..", "arsenal", "catalog.yaml"),
		Logf: func(format string, args ...any) { t.Logf(format, args...) },
	})
	if err != nil {
		t.Fatalf("wire: %v", err)
	}
	t.Cleanup(func() { _ = app.Shutdown(context.Background()) })
	if err := app.SyncChallenges(context.Background()); err != nil {
		t.Fatalf("sync: %v", err)
	}
	return app
}

func oneChallenge(t *testing.T, app *App) board.Challenge {
	t.Helper()
	all, err := app.Board().ListChallenges(context.Background())
	if err != nil || len(all) == 0 {
		t.Fatalf("the challenges of the testbed: %v %d", err, len(all))
	}
	return all[0]
}

// A hint from the page reaches the operators twice over: a line in the room of the
// challenge, which a operator at work reads before its next turn, and a lead on the
// board, which a operator that leaves after it reads. The words are kept as they
// were typed, and a challenge that is not on the board is refused in words.
func TestAHintReachesTheOperators(t *testing.T) {
	app := wired(t)
	ctx := context.Background()
	op := app.Operator()
	first := oneChallenge(t, app)
	text := "the search box is the way in; look at the error page"
	if err := op.Hint(first.ID, text); err != nil {
		t.Fatalf("hint: %v", err)
	}
	msgs, err := app.Board().MessagesOf(ctx, first.ID, 0)
	if err != nil || len(msgs) != 1 || msgs[0].AuthorOperator != "operator" || msgs[0].Kind != board.MsgNote || msgs[0].Body != text {
		t.Fatalf("the room must hold the operator's line as it was typed: %v %+v", err, msgs)
	}
	sigs, err := app.Board().SignalsOf(ctx, first.ID, time.Now())
	if err != nil || len(sigs) != 1 || sigs[0].Kind != board.SigHumanHint || !strings.HasPrefix(sigs[0].Title, "OPERATOR_HINT:") {
		t.Fatalf("the board must hold a lead for the hint: %v %+v", err, sigs)
	}
	// The same words again are refused: the room keeps one line and the board
	// one lead, so no operator is sent twice at the same hint.
	var dup *console.ControlError
	if err := op.Hint(first.ID, text); !errors.As(err, &dup) || dup.Status != 409 {
		t.Fatalf("the same hint again must be refused: %v", err)
	}
	if msgs, _ = app.Board().MessagesOf(ctx, first.ID, 0); len(msgs) != 1 {
		t.Fatalf("the same line is not posted twice: %+v", msgs)
	}
	if sigs, _ = app.Board().SignalsOf(ctx, first.ID, time.Now()); len(sigs) != 1 {
		t.Fatalf("the same hint is not a second lead: %+v", sigs)
	}
	var ce *console.ControlError
	if err := op.Hint("no-such-challenge", text); !errors.As(err, &ce) || ce.Status != 409 {
		t.Fatalf("an unknown challenge must be refused in words: %v", err)
	}
}

// While the operator holds the commander nothing is sent at a challenge and the
// clocks of the challenges stand still; released, the commander moves again.
func TestTheOperatorHoldsTheCommander(t *testing.T) {
	app := wired(t)
	ctx := context.Background()
	op := app.Operator()
	if err := op.Hold(); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		if err := app.Tick(ctx, time.Now(), 30*time.Second); err != nil {
			t.Fatal(err)
		}
	}
	if !app.Commander().Paused() {
		t.Fatalf("the commander must be held")
	}
	if st := app.Runner().Stats(); st.Active != 0 || st.LaunchedByChallenge != nil && len(st.LaunchedByChallenge) != 0 {
		t.Fatalf("a held commander sends no operator: %+v", st)
	}
	for _, c := range mustList(t, app) {
		if c.Status != board.StatusPending || c.FirstStartedAt != 0 {
			t.Fatalf("%s must be untouched while the commander is held: %+v", c.ID, c)
		}
	}
	if err := op.Release(); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 4 && app.Runner().Stats().Active == 0; i++ {
		if err := app.Tick(ctx, time.Now(), 250*time.Millisecond); err != nil {
			t.Fatal(err)
		}
	}
	if app.Commander().Paused() || app.Runner().Stats().Active == 0 {
		t.Fatalf("a released commander sends operators: paused=%v %+v", app.Commander().Paused(), app.Runner().Stats())
	}
	// A redispatch stops them.
	if err := op.Redispatch(oneChallenge(t, app).ID); err != nil {
		t.Fatalf("redispatch: %v", err)
	}
}

// A line for every operator goes into the global room and nowhere else: every operator
// reads it at its next turn, no challenge gets a lead from it, and the same
// words are not handed to a operator twice.
func TestALineForEveryOperatorGoesToTheGlobalRoomOnly(t *testing.T) {
	app := wired(t)
	ctx := context.Background()
	op := app.Operator()
	text := "the platform resets every shell after five minutes; keep your payload short"
	if err := op.Say(text); err != nil {
		t.Fatalf("say: %v", err)
	}
	msgs, err := app.Board().MessagesOf(ctx, board.GlobalChannel, 0)
	if err != nil || len(msgs) != 1 || msgs[0].AuthorOperator != "operator" || msgs[0].Kind != board.MsgNote || msgs[0].Body != text {
		t.Fatalf("the global room must hold the operator's line as it was typed: %v %+v", err, msgs)
	}
	// No lead is left on any challenge.
	for _, c := range mustList(t, app) {
		if sigs, _ := app.Board().SignalsOf(ctx, c.ID, time.Now()); len(sigs) != 0 {
			t.Fatalf("a line for every operator is a lead on no challenge: %s %+v", c.ID, sigs)
		}
	}
	var dup *console.ControlError
	if err := op.Say(text); !errors.As(err, &dup) || dup.Status != 409 {
		t.Fatalf("the same line again must be refused: %v", err)
	}
	if msgs, _ = app.Board().MessagesOf(ctx, board.GlobalChannel, 0); len(msgs) != 1 {
		t.Fatalf("the same line is not posted twice: %+v", msgs)
	}
	// It is the operator's own words; a line that is not is refused with the
	// words of the refusal and nothing of the engine's.
	if err := op.Say("  "); err == nil {
		t.Fatalf("an empty line is refused")
	}
}

func mustList(t *testing.T, app *App) []board.Challenge {
	t.Helper()
	all, err := app.Board().ListChallenges(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return all
}

// A solved challenge is not sent operators again, and a challenge that is not on
// the board is refused in words.
func TestRedispatchRefusesWhatCannotBeSentAgain(t *testing.T) {
	app := wired(t)
	op := app.Operator()
	first := oneChallenge(t, app)
	if err := app.Board().MarkSolved(context.Background(), first.ID, "flag{not_shown}"); err != nil {
		t.Fatal(err)
	}
	var ce *console.ControlError
	if err := op.Redispatch(first.ID); !errors.As(err, &ce) || ce.Status != 409 {
		t.Fatalf("a solved challenge must be refused: %v", err)
	}
	if err := op.Redispatch("no-such-challenge"); !errors.As(err, &ce) || ce.Status != 409 {
		t.Fatalf("an unknown challenge must be refused: %v", err)
	}
}

// ui mode serves the management page beside the squad, on the loopback
// interface; ctf mode, the default, opens no listener for it at all.
func TestTheManagementPageIsServedOnlyInUIMode(t *testing.T) {
	cfg := testConfig(t)
	// A port that is free for this test.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()

	app, err := Wire(Options{
		Config: cfg, Local: true, Scripted: true, Console: true,
		ConsoleAddr:  net.JoinHostPort("0.0.0.0", strconv.Itoa(port)), // a host that is not loopback is not listened on
		TickInterval: 250 * time.Millisecond, CatalogPath: filepath.Join("..", "..", "arsenal", "catalog.yaml"),
		Logf: func(format string, args ...any) { t.Logf(format, args...) },
	})
	if err != nil {
		t.Fatalf("wire: %v", err)
	}
	t.Cleanup(func() { _ = app.Shutdown(context.Background()) })
	if want := net.JoinHostPort("127.0.0.1", strconv.Itoa(port)); app.ConsoleAddr() != want {
		t.Fatalf("the page listens on the loopback interface only: %s, want %s", app.ConsoleAddr(), want)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- app.Run(ctx) }()
	// The page is up before the first decision, and it answers.
	var resp *http.Response
	for i := 0; i < 40 && resp == nil; i++ {
		resp, err = http.Get("http://" + app.ConsoleAddr() + "/api/overview")
		if err != nil {
			resp = nil
			time.Sleep(50 * time.Millisecond)
		}
	}
	if resp == nil {
		t.Fatalf("the management page did not answer: %v", err)
	}
	raw, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(raw), `"mode":"local testbed, scripted model"`) {
		t.Fatalf("the page answers with the state of the engine: status=%d %s", resp.StatusCode, raw)
	}
	// An operator on the page works the engine: the commander is held.
	req, _ := http.NewRequest("POST", "http://"+app.ConsoleAddr()+"/api/control/hold", strings.NewReader("{}"))
	req.Header.Set("Content-Type", "application/json")
	if resp, err = http.DefaultClient.Do(req); err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("hold from the page: %v %v", err, resp)
	}
	_ = resp.Body.Close()
	if !app.Commander().Paused() {
		t.Fatalf("the page holds the commander")
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("run: %v", err)
	}
	// The listener is gone with the run.
	if resp, err := http.Get("http://" + app.ConsoleAddr() + "/"); err == nil {
		_ = resp.Body.Close()
		t.Fatalf("the management page must not outlive the run")
	}

	// ctf mode: no console, and nothing listens.
	plain := wired(t)
	if plain.ConsoleAddr() != "" {
		t.Fatalf("ctf mode names no address for a page: %q", plain.ConsoleAddr())
	}
}

// A port that is already taken is said at once: an operator who asked for the
// page is told, not left with an empty one.
func TestAManagementPageOnATakenPortFailsTheRun(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	app, err := Wire(Options{
		Config: testConfig(t), Local: true, Scripted: true, Console: true, ConsoleAddr: ln.Addr().String(),
		TickInterval: time.Second, CatalogPath: filepath.Join("..", "..", "arsenal", "catalog.yaml"),
		Logf: func(format string, args ...any) { t.Logf(format, args...) },
	})
	if err != nil {
		t.Fatalf("wire: %v", err)
	}
	t.Cleanup(func() { _ = app.Shutdown(context.Background()) })
	err = app.Run(context.Background())
	if err == nil || !strings.Contains(err.Error(), "management page") {
		t.Fatalf("a taken port must fail the run: %v", err)
	}
}
