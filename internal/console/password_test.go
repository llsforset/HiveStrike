package console

import (
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// With a password set, nothing of the page is answered without it: not a
// read, not a write, and not the page itself. Without one set, the page is
// served as it always was.

// pagePassword is a password long enough for the page.
const pagePassword = "correct horse battery"

// ask makes a request with the given method, path, body and authorization.
func ask(t *testing.T, base, method, path, body, authorization string) (int, string) {
	t.Helper()
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req, err := http.NewRequest(method, base+path, reader)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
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

// pageFiles is what the page is made of: its markup, its scripts and its
// style. They carry nothing of a run, and are what a browser must be able to
// load before anyone has typed the password: the box that asks for it is one
// of them.
func pageFiles() [][2]string {
	return [][2]string{
		{"GET", "/"}, {"GET", "/app.js"}, {"GET", "/pages.js"}, {"GET", "/graph.js"}, {"GET", "/detail.js"},
		{"GET", "/range.js"}, {"GET", "/telemetry.js"}, {"GET", "/models.js"}, {"GET", "/gate.js"}, {"GET", "/style.css"},
	}
}

// isPageFile says whether a method and a path are one of the page's files.
func isPageFile(method, path string) bool {
	for _, r := range pageFiles() {
		if r[0] == method && r[1] == path {
			return true
		}
	}
	return false
}

// everyRoute is every path the page reads and the one it writes to, with the
// page's own files.
func everyRoute() [][2]string {
	return append(pageFiles(), [][2]string{
		{"GET", "/api/overview"}, {"GET", "/api/range"}, {"GET", "/api/challenges"}, {"GET", "/api/challenges/c1"},
		{"GET", "/api/challenges/c1/graph"}, {"GET", "/api/operators/b1/calls"},
		{"GET", "/api/graph"}, {"GET", "/api/rooms"}, {"GET", "/api/rooms/global"},
		{"GET", "/api/runs"}, {"GET", "/api/runs/all/telemetry"}, {"GET", "/api/runs/all/rooms"}, {"GET", "/api/runs/all/rooms/global"},
		{"GET", "/api/telemetry"}, {"GET", "/api/allowlist"}, {"GET", "/api/models"},
		{"GET", "/api/help"}, {"GET", "/api/logs"},
		{"POST", "/api/control/hold"}, {"POST", "/api/control/release"}, {"POST", "/api/control/hint"}, {"POST", "/api/control/allowlist"},
		{"POST", "/api/rooms/translate"},
		{"PUT", "/api/models"}, {"POST", "/api/models"}, {"PUT", "/api/models/m1"}, {"DELETE", "/api/models/m1"}, {"POST", "/api/models/m1/test"},
	}...)
}

// Without a password nothing is asked, and every route answers as it did.
func TestWithoutAPasswordThePageIsServedAsItWas(t *testing.T) {
	c := New(consoleBoard(t), nil)
	base := startConsoleWith(t, c)
	for _, r := range everyRoute() {
		status, _ := ask(t, base, r[0], r[1], `{}`, "")
		if status == http.StatusUnauthorized {
			t.Fatalf("%s %s asks for a password when none is set", r[0], r[1])
		}
	}
	if c.WrongPasswords() != 0 {
		t.Fatalf("nothing is counted against a page that asks for nothing, got %d", c.WrongPasswords())
	}
}

// With a password set, every read and every write answers 401 without the
// right one: a stranger gets no data and can give no order.
func TestWithAPasswordEveryReadAndWriteIsRefusedWithoutIt(t *testing.T) {
	c := New(consoleBoard(t), nil)
	c.SetPassword([]byte(pagePassword))
	base := startConsoleWith(t, c)
	before := c.WrongPasswords()
	asked := 0
	for _, r := range everyRoute() {
		if isPageFile(r[0], r[1]) {
			// The files of the page are served without the password; their own
			// test says so.
			continue
		}
		status, body := ask(t, base, r[0], r[1], `{}`, "")
		if status != http.StatusUnauthorized {
			t.Fatalf("%s %s without the password: status %d body %s", r[0], r[1], status, body)
		}
		if strings.Contains(body, pagePassword) {
			t.Fatalf("the password is not written into a refusal: %s", body)
		}
		asked++
	}
	// A wrong password is refused all the same, and is not told apart from a
	// missing one by the status.
	if status, _ := ask(t, base, "GET", "/api/overview", "", "Bearer "+pagePassword+"x"); status != http.StatusUnauthorized {
		t.Fatalf("a wrong password is refused, got %d", status)
	}
	if got := c.WrongPasswords() - before; got != asked+1 {
		t.Fatalf("each request without the password is counted, got %d", got)
	}
}

// The files the page is made of are served without the password, with one
// set: they carry nothing of a run, and the box that asks for the password
// is one of them. A browser that has no password yet must be able to load
// the page at all.
func TestTheFilesOfThePageAreServedWithoutThePassword(t *testing.T) {
	c := New(consoleBoard(t), nil)
	c.SetPassword([]byte(pagePassword))
	base := startConsoleWith(t, c)
	before := c.WrongPasswords()
	for _, r := range pageFiles() {
		status, body := ask(t, base, r[0], r[1], "", "")
		if status != http.StatusOK {
			t.Fatalf("%s %s is a file of the page and is served before the password is given, got %d: %s", r[0], r[1], status, body)
		}
		if strings.Contains(body, pagePassword) {
			t.Fatalf("a file of the page does not hold the password: %s", r[1])
		}
	}
	if got := c.WrongPasswords() - before; got != 0 {
		t.Fatalf("asking for the files of the page is not a wrong password, got %d", got)
	}
	// What the page reads still waits for the password.
	if status, _ := ask(t, base, "GET", "/api/overview", "", ""); status != http.StatusUnauthorized {
		t.Fatalf("a read of the page waits for the password, got %d", status)
	}
	// Only a file of the page, asked for the way a page asks, goes without the
	// password. The same path with another method, and a path that only looks
	// like one of them, are asked for the password like everything else: each
	// is counted as a request that came without it.
	before = c.WrongPasswords()
	for _, r := range [][2]string{{"POST", "/app.js"}, {"GET", "/app.js/x"}, {"GET", "/gate.js/"}, {"GET", "/index.html"},
		{"GET", "/web/index.html"}, {"GET", "/gate.js/../api/overview"}, {"GET", "/APP.JS"}, {"GET", "/gate.js%2f..%2fapi%2foverview"}, {"GET", "/api/overview"}} {
		ask(t, base, r[0], r[1], `{}`, "")
	}
	if got := c.WrongPasswords() - before; got != 9 {
		t.Fatalf("a path that is not one of the page's files waits for the password like every other, %d of 9 were asked for it", got)
	}
}

// With the password, every route is answered.
func TestWithThePasswordEveryRouteIsAnswered(t *testing.T) {
	c := New(consoleBoard(t), nil)
	c.SetPassword([]byte(pagePassword))
	base := startConsoleWith(t, c)
	for _, r := range everyRoute() {
		status, body := ask(t, base, r[0], r[1], `{}`, "Bearer "+pagePassword)
		if status == http.StatusUnauthorized {
			t.Fatalf("%s %s with the password is answered, got %d: %s", r[0], r[1], status, body)
		}
	}
	// The scheme is named without regard to case, as HTTP allows.
	if status, _ := ask(t, base, "GET", "/api/overview", "", "bearer "+pagePassword); status != http.StatusOK {
		t.Fatalf("the scheme is read without regard to case, got %d", status)
	}
}

// The password is read only after the word Bearer. Another scheme, or the
// bare password, is not taken for it, whatever it says. The scheme is read
// without regard to case, as HTTP schemes are.
func TestThePasswordIsReadOnlyAfterTheWordBearer(t *testing.T) {
	c := New(consoleBoard(t), nil)
	c.SetPassword([]byte(pagePassword))
	base := startConsoleWith(t, c)
	// A wrong scheme that happens to be seven characters ("Token" and two
	// spaces) lines up with the password where Bearer would: it is refused
	// because of the scheme alone, and is what tells that the scheme is
	// really looked at.
	for _, authorization := range []string{
		"Basic " + pagePassword, "Token  " + pagePassword, pagePassword, "Bearer" + pagePassword,
		"bearer " + pagePassword, "BEARER " + pagePassword, "Bearer  " + pagePassword + " ",
	} {
		want := http.StatusUnauthorized
		// The scheme is read without regard to case, and what follows it is
		// the password with the space around it taken off.
		if strings.HasPrefix(strings.ToLower(authorization), "bearer ") {
			want = http.StatusOK
		}
		if status, _ := ask(t, base, "GET", "/api/overview", "", authorization); status != want {
			t.Fatalf("%q is answered %d, want %d", authorization, status, want)
		}
	}
}

// A request without the password is told what the page wants: a refusal
// carries the scheme, so a client that knows the scheme can ask for it.
func TestARefusalSaysWhatThePageWants(t *testing.T) {
	c := New(consoleBoard(t), nil)
	c.SetPassword([]byte(pagePassword))
	base := startConsoleWith(t, c)
	req, err := http.NewRequest("GET", base+"/api/overview", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status %d", resp.StatusCode)
	}
	if want := `Bearer realm="BlackLance"`; resp.Header.Get("WWW-Authenticate") != want {
		t.Fatalf("the refusal names the scheme: %q, want %q", resp.Header.Get("WWW-Authenticate"), want)
	}
}

// The password does not travel in another header or in the query string.
func TestThePasswordIsReadFromTheAuthorizationHeaderOnly(t *testing.T) {
	c := New(consoleBoard(t), nil)
	c.SetPassword([]byte(pagePassword))
	base := startConsoleWith(t, c)
	for _, where := range []string{"/api/overview?password=" + url.QueryEscape(pagePassword), "/api/overview?token=" + url.QueryEscape(pagePassword)} {
		if status, _ := ask(t, base, "GET", where, "", ""); status != http.StatusUnauthorized {
			t.Fatalf("the password in %q is not read: %d", where, status)
		}
	}
	req, err := http.NewRequest("GET", base+"/api/overview", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-Password", pagePassword)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("the password in another header is not read: %d", resp.StatusCode)
	}
}

// A password set after the handler was built is asked for from then on, and
// taken back when it is cleared: the handler reads what the console holds.
func TestThePasswordIsReadOnEachRequest(t *testing.T) {
	c := New(consoleBoard(t), nil)
	base := startConsoleWith(t, c)
	if status, _ := ask(t, base, "GET", "/api/overview", "", ""); status != http.StatusOK {
		t.Fatalf("before a password is set the page is answered, got %d", status)
	}
	c.SetPassword([]byte(pagePassword))
	if status, _ := ask(t, base, "GET", "/api/overview", "", ""); status != http.StatusUnauthorized {
		t.Fatalf("after a password is set the page asks for it, got %d", status)
	}
	c.SetPassword(nil)
	if status, _ := ask(t, base, "GET", "/api/overview", "", ""); status != http.StatusOK {
		t.Fatalf("after the password is cleared the page is answered again, got %d", status)
	}
}
