package console

import (
	"errors"
	"net"
	"net/http"
	"strings"
	"testing"
)

// fakeOperator stands in for the engine's hand and remembers what it was told.
type fakeOperator struct {
	hold, release, redispatch int
	hints                     []string
	lines                     []string
	err                       error
}

func (f *fakeOperator) Hold() error             { f.hold++; return f.err }
func (f *fakeOperator) Release() error          { f.release++; return f.err }
func (f *fakeOperator) Redispatch(string) error { f.redispatch++; return f.err }
func (f *fakeOperator) Say(text string) error {
	f.lines = append(f.lines, text)
	return f.err
}
func (f *fakeOperator) Hint(id, text string) error {
	f.hints = append(f.hints, id+"|"+text)
	return f.err
}

// post sends a control request the way the page does, and the way another
// site's page would.
func post(t *testing.T, url, contentType, body string) (*http.Response, string) {
	t.Helper()
	resp, err := http.Post(url, contentType, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	buf := make([]byte, 4096)
	n, _ := resp.Body.Read(buf)
	return resp, string(buf[:n])
}

func startControlled(t *testing.T, op Operator) string {
	t.Helper()
	srv := &http.Server{Handler: New(storyBoard(t), fakeState{}).withOperator(op).Handler()}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return "http://" + ln.Addr().String()
}

// A console with no operator can show the squad and change nothing.
func TestAConsoleWithoutAnOperatorCannotAct(t *testing.T) {
	base := startConsole(t, storyBoard(t))
	for _, action := range []string{"hold", "hint", "redispatch", "say"} {
		resp, body := post(t, base+"/api/control/"+action, "application/json", `{"challenge":"web-01","text":"x"}`)
		if resp.StatusCode != http.StatusNotImplemented || strings.Contains(body, `"ok":true`) {
			t.Errorf("a console that can only show must refuse to %s: status=%d %s", action, resp.StatusCode, body)
		}
	}
}

// The page holds and releases the commander, writes a hint to a challenge and
// sends operators at it again; each is refused when it names something that is not
// there.
func TestThePageActsOnTheEngine(t *testing.T) {
	op := &fakeOperator{}
	base := startControlled(t, op)
	for _, action := range []string{"hold", "release"} {
		resp, body := post(t, base+"/api/control/"+action, "application/json", "{}")
		if resp.StatusCode != http.StatusOK || !strings.Contains(body, `"ok":true`) {
			t.Fatalf("%s: status=%d %s", action, resp.StatusCode, body)
		}
	}
	if op.hold != 1 || op.release != 1 {
		t.Fatalf("the engine was told: hold=%d release=%d", op.hold, op.release)
	}
	resp, body := post(t, base+"/api/control/hint", "application/json", `{"challenge":"web-01","text":"try the upload endpoint"}`)
	if resp.StatusCode != http.StatusOK || len(op.hints) != 1 || op.hints[0] != "web-01|try the upload endpoint" {
		t.Fatalf("a hint: status=%d %s hints=%v", resp.StatusCode, body, op.hints)
	}
	// A hint with markup in it is stored as it was typed; the page shows it
	// as text. The console does not read it as anything.
	resp, _ = post(t, base+"/api/control/hint", "application/json", `{"challenge":"web-01","text":"<script>alert(1)</script> is worth a look"}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("a hint with markup: status=%d", resp.StatusCode)
	}
	if resp, _ := post(t, base+"/api/control/redispatch", "application/json", `{"challenge":"web-01"}`); resp.StatusCode != http.StatusOK || op.redispatch != 1 {
		t.Fatalf("redispatch: status=%d n=%d", resp.StatusCode, op.redispatch)
	}
	for _, bad := range []struct{ action, body string }{
		{"hint", `{"challenge":"nope","text":"x"}`},
		{"redispatch", `{"challenge":"nope"}`},
	} {
		if resp, _ := post(t, base+"/api/control/"+bad.action, "application/json", bad.body); resp.StatusCode != http.StatusNotFound {
			t.Errorf("%s on an unknown challenge: status=%d, want 404", bad.action, resp.StatusCode)
		}
	}
	for _, text := range []string{"", "   ", strings.Repeat("长", 2001)} {
		if resp, _ := post(t, base+"/api/control/hint", "application/json", `{"challenge":"web-01","text":"`+text+`"}`); resp.StatusCode != http.StatusBadRequest {
			t.Errorf("a hint of %d runes must be refused", len([]rune(text)))
		}
	}
	if len(op.hints) != 2 {
		t.Fatalf("a refused hint must not reach the engine: %v", op.hints)
	}
	// A line in the global room names no challenge. It is kept as short as a
	// hint, and an empty one is refused for the same reason.
	if resp, _ := post(t, base+"/api/control/say", "application/json", `{"channel":"global","text":"the platform profile is /profile"}`); resp.StatusCode != http.StatusOK || len(op.lines) != 1 || op.lines[0] != "the platform profile is /profile" {
		t.Fatalf("a line for every operator: status=%d lines=%v", resp.StatusCode, op.lines)
	}
	for _, text := range []string{"", "   ", strings.Repeat("长", 2001)} {
		if resp, _ := post(t, base+"/api/control/say", "application/json", `{"text":"`+text+`"}`); resp.StatusCode != http.StatusBadRequest {
			t.Errorf("a line of %d runes must be refused: status=%d", len([]rune(text)), resp.StatusCode)
		}
	}
	if len(op.lines) != 1 {
		t.Fatalf("a refused line must not reach the engine: %v", op.lines)
	}
	// GET is not a way to act: a link or an image cannot hold the commander.
	if resp, _ := get(t, base+"/api/control/hold"); resp.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("GET on a control endpoint: status=%d, want 405", resp.StatusCode)
	}
	if resp, _ := post(t, base+"/api/control/nothing", "application/json", "{}"); resp.StatusCode != http.StatusNotFound {
		t.Errorf("an unknown action: status=%d, want 404", resp.StatusCode)
	}
}

// An operation the engine refuses comes back with its own words and status;
// one that fails for a reason of the engine does not hand its error to a page.
func TestARefusedOperationSaysWhy(t *testing.T) {
	op := &fakeOperator{err: Refused("指挥官已经暂停了")}
	base := startControlled(t, op)
	resp, body := post(t, base+"/api/control/hold", "application/json", "{}")
	if resp.StatusCode != http.StatusConflict || !strings.Contains(body, "指挥官已经暂停了") {
		t.Fatalf("a refusal: status=%d %s", resp.StatusCode, body)
	}
	op.err = errors.New("sql: database is closed")
	resp, body = post(t, base+"/api/control/hold", "application/json", "{}")
	if resp.StatusCode != http.StatusInternalServerError || strings.Contains(body, "database is closed") {
		t.Fatalf("an error of the engine is not for a page: status=%d %s", resp.StatusCode, body)
	}
}

// A page on another site can make the browser send a POST to this address. The
// control endpoints take a request only from the console's own page: one that
// says where it is from, and one that is JSON, which a plain form cannot send
// without a preflight the console never allows.
func TestAnotherSiteCannotWorkTheControls(t *testing.T) {
	op := &fakeOperator{}
	base := startControlled(t, op)
	cross := map[string]string{"Origin": "https://evil.example", "Sec-Fetch-Site": "cross-site", "Referer": "https://evil.example/page.html"}
	// A form POST: the content type a cross-site form sends.
	for _, contentType := range []string{"text/plain", "application/x-www-form-urlencoded", "multipart/form-data"} {
		resp, _ := request(t, "POST", base+"/api/control/hold", contentType, "{}", cross)
		if resp.StatusCode != http.StatusForbidden {
			t.Errorf("a form post with %s: status=%d, want 403", contentType, resp.StatusCode)
		}
	}
	// JSON from another site's page (it got through a preflight somehow).
	resp, _ := request(t, "POST", base+"/api/control/hint", "application/json", `{"challenge":"web-01","text":"from elsewhere"}`, cross)
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("a JSON request with a foreign Origin: status=%d, want 403", resp.StatusCode)
	}
	if resp, _ := request(t, "POST", base+"/api/control/say", "application/json", `{"text":"from elsewhere"}`, cross); resp.StatusCode != http.StatusForbidden {
		t.Errorf("a line for every operator from another site: status=%d, want 403", resp.StatusCode)
	}
	// No origin at all, as a script outside a browser sends: still not JSON's
	// content type is refused above; with it, a missing Origin is read as
	// same-origin by a browser only for same-origin requests, which always
	// send Sec-Fetch-Site. One that says nothing is let in only when it is
	// JSON: a browser sends the headers, a script on the host is the operator's
	// own tool and can be asked for nothing more.
	resp, body := request(t, "POST", base+"/api/control/release", "application/json", "{}", nil)
	if resp.StatusCode != http.StatusOK || op.release != 1 {
		t.Fatalf("a JSON request from the host itself: status=%d %s", resp.StatusCode, body)
	}
	if op.hold != 0 || len(op.hints) != 0 || len(op.lines) != 0 {
		t.Fatalf("nothing from another site must reach the engine: %+v", op)
	}
	// The console's own page is let in.
	resp, _ = request(t, "POST", base+"/api/control/hold", "application/json", "{}", map[string]string{"Origin": base, "Sec-Fetch-Site": "same-origin"})
	if resp.StatusCode != http.StatusOK || op.hold != 1 {
		t.Fatalf("the console's own page: status=%d", resp.StatusCode)
	}
}

// request sends one request with given headers.
func request(t *testing.T, method, url, contentType, body string, headers map[string]string) (*http.Response, string) {
	t.Helper()
	req, err := http.NewRequest(method, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	buf := make([]byte, 8192)
	n, _ := resp.Body.Read(buf)
	return resp, string(buf[:n])
}

// The browser asks before it sends a cross-origin JSON request. The console
// answers no such question with a permission, so the request is never sent.
func TestTheConsoleGrantsNoCrossOriginPermission(t *testing.T) {
	base := startControlled(t, &fakeOperator{})
	resp, _ := request(t, "OPTIONS", base+"/api/control/hold", "application/json", "", map[string]string{"Origin": "https://evil.example", "Access-Control-Request-Method": "POST"})
	if resp.StatusCode == http.StatusOK || resp.Header.Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("a preflight must not be allowed: status=%d allow-origin=%q", resp.StatusCode, resp.Header.Get("Access-Control-Allow-Origin"))
	}
}
