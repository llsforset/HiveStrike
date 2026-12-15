package app

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/llsforset/HiveStrike/internal/config"
)

// The management page with a password: it asks for it on every request, and
// listens where the address says. Without one it is the loopback page it
// always was.

// consolePassword is long enough for the page.
const consolePassword = "correct horse battery"

// wiredPage wires an engine that serves the page with the given listen
// address and password. The lines the engine writes are kept, so a test can
// read the address the page really listens on when the port is chosen by the
// system.
func wiredPage(t *testing.T, listen string, password []byte) (*App, error) {
	t.Helper()
	cfg := testConfig(t)
	cfg.Models = []config.ModelProfile{{ID: "fast", Tier: "fast", Model: "none", BaseURL: "http://127.0.0.1:1/v1", APIKeyEnv: "HIVESTRIKE_TEST_KEY"}}
	var mu sync.Mutex
	pageLines = nil
	logf := func(format string, args ...any) {
		mu.Lock()
		defer mu.Unlock()
		pageLines = append(pageLines, fmt.Sprintf(format, args...))
	}
	app, err := Wire(Options{Config: cfg, Console: true, ConsoleAddr: listen, ConsolePassword: password,
		CatalogPath: "../../arsenal/no-catalog.yaml", Logf: logf})
	if app != nil {
		t.Cleanup(func() { _ = app.Shutdown(context.Background()) })
	}
	return app, err
}

// pageLines is what the engine wrote since the last engine was wired.
var pageLines []string

// servedPort is the port the page really listens on, as the engine said it
// when it started listening.
func servedPort(t *testing.T) string {
	t.Helper()
	for _, line := range pageLines {
		if i := strings.Index(line, "management page on http://"); i >= 0 {
			rest := line[i+len("management page on http://"):]
			// The address ends at the space before what the line says of it.
			if end := strings.IndexByte(rest, ' '); end > 0 {
				rest = rest[:end]
			}
			_, port, err := net.SplitHostPort(rest)
			if err != nil {
				t.Fatalf("the engine did not say where the page listens: %q", line)
			}
			return port
		}
	}
	t.Fatalf("the engine did not say where the page listens:\n%s", strings.Join(pageLines, "\n"))
	return ""
}

// askOnce makes one request of the address.
func askOnce(t *testing.T, addr, path, authorization string) (int, string) {
	t.Helper()
	req, err := http.NewRequest("GET", "http://"+addr+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	if authorization != "" {
		req.Header.Set("Authorization", authorization)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(raw)
}

// Without a password only the port is read and the interface is the loopback
// one, whatever the address names: the page is never reached from another
// host without a password.
func TestWithoutAPasswordThePageListensOnTheLoopbackInterface(t *testing.T) {
	app, err := wiredPage(t, "0.0.0.0:0", nil)
	if err != nil {
		t.Fatalf("wire: %v", err)
	}
	if host, _, splitErr := net.SplitHostPort(app.ConsoleAddr()); splitErr != nil || host != "127.0.0.1" {
		t.Fatalf("the page listens on the loopback interface without a password, got %q", app.ConsoleAddr())
	}
	if err := app.serveConsole(context.Background()); err != nil {
		t.Fatalf("serve: %v", err)
	}
	if status, _ := askOnce(t, "127.0.0.1:"+servedPort(t), "/api/overview", ""); status != http.StatusOK {
		t.Fatalf("the page is served as it was, got %d", status)
	}
	// And the line of the log says it is the loopback page.
	if !strings.Contains(strings.Join(pageLines, "\n"), "(loopback only)") {
		t.Fatalf("the log says the page is on the loopback interface:\n%s", strings.Join(pageLines, "\n"))
	}
}

// With a password the page listens where the address says, and asks for the
// password on every request.
func TestWithAPasswordThePageListensWhereToldAndAsksForIt(t *testing.T) {
	app, err := wiredPage(t, "0.0.0.0:0", []byte(consolePassword))
	if err != nil {
		t.Fatalf("wire: %v", err)
	}
	if host, _, splitErr := net.SplitHostPort(app.ConsoleAddr()); splitErr != nil || host != "0.0.0.0" {
		t.Fatalf("the page listens on the interface the address names, got %q", app.ConsoleAddr())
	}
	if err := app.serveConsole(context.Background()); err != nil {
		t.Fatalf("serve: %v", err)
	}
	port := servedPort(t)
	if status, _ := askOnce(t, "127.0.0.1:"+port, "/api/overview", ""); status != http.StatusUnauthorized {
		t.Fatalf("the page asks for its password, got %d", status)
	}
	if status, _ := askOnce(t, "127.0.0.1:"+port, "/api/overview", "Bearer "+consolePassword); status != http.StatusOK {
		t.Fatalf("the page is answered with the password, got %d", status)
	}
	// The line of the log says the page is reachable from other machines, and
	// that the password travels as it is.
	said := strings.Join(pageLines, "\n")
	if !strings.Contains(said, "reachable from other machines") || !strings.Contains(said, "use it over a network you trust") || strings.Contains(said, consolePassword) {
		t.Fatalf("the log says what opening the page means, and never the password:\n%s", said)
	}
}

// The end of a run says how many requests came to the page without the right
// password: someone may have been trying to find it.
func TestTheEndOfTheRunSaysHowManyPasswordsWereWrong(t *testing.T) {
	app, err := wiredPage(t, "0.0.0.0:0", []byte(consolePassword))
	if err != nil {
		t.Fatalf("wire: %v", err)
	}
	if err := app.serveConsole(context.Background()); err != nil {
		t.Fatalf("serve: %v", err)
	}
	addr := "127.0.0.1:" + servedPort(t)
	for i := 0; i < 3; i++ {
		if status, _ := askOnce(t, addr, "/api/overview", ""); status != http.StatusUnauthorized {
			t.Fatalf("without the password the page asks for it, got %d", status)
		}
	}
	if status, _ := askOnce(t, addr, "/api/overview", "Bearer "+consolePassword); status != http.StatusOK {
		t.Fatalf("with the password the page is answered, got %d", status)
	}
	// What the engine wrote when it stopped. The lines from here on are kept
	// apart from those of the start-up.
	pageLines = nil
	if err := app.Finish(); err != nil {
		t.Fatalf("finish: %v", err)
	}
	said := strings.Join(pageLines, "\n")
	if !strings.Contains(said, "3 requests to the management page came without the right password") {
		t.Fatalf("the end of the run says how many requests came without the right password:\n%s", said)
	}
}

// A page without a password refuses no request for a password, so its end says
// nothing of one.
func TestTheEndOfARunWithoutAPagePasswordSaysNothingOfOne(t *testing.T) {
	app, err := wiredPage(t, "0.0.0.0:0", nil)
	if err != nil {
		t.Fatalf("wire: %v", err)
	}
	if err := app.serveConsole(context.Background()); err != nil {
		t.Fatalf("serve: %v", err)
	}
	if status, _ := askOnce(t, "127.0.0.1:"+servedPort(t), "/api/overview", ""); status != http.StatusOK {
		t.Fatalf("the page is served as it was, got %d", status)
	}
	pageLines = nil
	if err := app.Finish(); err != nil {
		t.Fatalf("finish: %v", err)
	}
	if strings.Contains(strings.Join(pageLines, "\n"), "without the right password") {
		t.Fatalf("a page without a password says nothing of a wrong one:\n%s", strings.Join(pageLines, "\n"))
	}
}

// A password too short to protect the page, or an address with no host to
// listen on, is refused before anything listens, and the reason is said.
func TestAPageThatCannotBeProtectedIsRefused(t *testing.T) {
	for _, tc := range []struct {
		listen, password, want string
	}{
		{"0.0.0.0:8080", "short", "at least 12 characters"},
		{":8080", consolePassword, "no host was named"},
		{"8080", consolePassword, "host and port"},
		{"0.0.0.0:0", "", ""},
	} {
		app, err := wiredPage(t, tc.listen, []byte(tc.password))
		if tc.want == "" {
			if err != nil || app == nil {
				t.Fatalf("%q with no password is wired as the loopback page: %v", tc.listen, err)
			}
			continue
		}
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("%q with %q is refused and the reason says %q, got %v", tc.listen, tc.password, tc.want, err)
		}
		if app != nil {
			_ = app.Shutdown(context.Background())
			t.Fatalf("%q: nothing is left wired after a refusal", tc.listen)
		}
	}
}
