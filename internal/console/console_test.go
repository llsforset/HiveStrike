package console

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/llsforset/blacklance/internal/board"
)

// fakeState stands in for the running engine in the tests.
type fakeState struct{}

func (fakeState) Counts() (active, done int)     { return 2, 5 }
func (fakeState) Mode() string                   { return "local testbed" }
func (fakeState) CommanderState() (bool, string) { return false, "" }
func (fakeState) Running() []string              { return nil }
func (fakeState) Switches() map[string]bool      { return map[string]bool{"rtk": true} }

// startConsole serves the console on a loopback port for the test and
// returns its base URL.
func startConsole(t *testing.T, b *board.Board) string {
	t.Helper()
	srv := &http.Server{Handler: New(b, fakeState{}).Handler()}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return "http://" + ln.Addr().String()
}

// startConsoleWith serves a console that was built and written to by the
// test, so its log can be read through the page.
func startConsoleWith(t *testing.T, c *Console) string {
	t.Helper()
	srv := &http.Server{Handler: c.Handler()}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return "http://" + ln.Addr().String()
}

func get(t *testing.T, url string) (*http.Response, string) {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var sb strings.Builder
	buf := make([]byte, 4096)
	for {
		n, err := resp.Body.Read(buf)
		sb.Write(buf[:n])
		if err != nil {
			break
		}
	}
	return resp, sb.String()
}

func consoleBoard(t *testing.T) *board.Board {
	t.Helper()
	b, err := board.Open(t.TempDir() + "/lance.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = b.Close() })
	ctx := context.Background()
	if err := b.UpsertChallenge(ctx, board.Challenge{ID: "web-01", Title: "BookHub <script>alert(1)</script>", Track: board.TrackWeb, Difficulty: board.DiffEasy, Status: board.StatusSolved, BasePoints: 100, TargetEndpoints: []string{"http://10.0.0.1/"}}); err != nil {
		t.Fatal(err)
	}
	if err := b.MarkSolved(ctx, "web-01", "flag{never_shown_in_the_console}"); err != nil {
		t.Fatal(err)
	}
	art, err := b.AddArtifact(ctx, board.Artifact{ChallengeID: "web-01", Kind: "command_output", FilePath: t.TempDir() + "/a.log", SHA256: "00", SizeBytes: 1})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.AddFact(ctx, board.Fact{ChallengeID: "web-01", Kind: "vuln", Title: "SQL injection in /login", Summary: "the username is concatenated", EvidenceArtifactID: art, CreatorOperator: "web-01_exploit_primary_1", CreatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	return b
}

// The console answers with JSON, never caches, and never hands out a flag:
// what it shows about a challenge is the same the compact board shows a operator.
func TestConsoleServesJSONWithoutFlags(t *testing.T) {
	base := startConsole(t, consoleBoard(t))
	for path, wantType := range map[string]string{
		"/api/overview":   "application/json",
		"/api/challenges": "application/json",
		"/api/graph":      "application/json",
	} {
		resp, body := get(t, base+path)
		if resp.StatusCode != http.StatusOK || !strings.HasPrefix(resp.Header.Get("Content-Type"), wantType) {
			t.Errorf("%s: status=%d type=%q", path, resp.StatusCode, resp.Header.Get("Content-Type"))
		}
		if resp.Header.Get("Cache-Control") != "no-store" {
			t.Errorf("%s: the console must not be cached: %q", path, resp.Header.Get("Cache-Control"))
		}
		if strings.Contains(body, "flag{never_shown_in_the_console}") {
			t.Errorf("%s: a flag must never leave the engine through the console", path)
		}
		var v any
		if err := json.Unmarshal([]byte(body), &v); err != nil {
			t.Errorf("%s: the answer must be JSON: %v", path, err)
		}
	}
	_, body := get(t, base+"/api/challenges")
	var list []challengeView
	if err := json.Unmarshal([]byte(body), &list); err != nil || len(list) != 1 || list[0].ID != "web-01" {
		t.Fatalf("the challenge list: %v %s", err, body)
	}
	if strings.Contains(body, "flag_submitted") || strings.Contains(body, "FlagSubmitted") {
		t.Fatalf("the challenge list must not carry a flag field: %s", body)
	}
}

// The page is served as HTML, and a path that is not one of the console's is
// not found: nothing on the disk is reachable through it.
func TestConsoleServesThePageAndNothingElse(t *testing.T) {
	base := startConsole(t, consoleBoard(t))
	resp, body := get(t, base+"/")
	if resp.StatusCode != http.StatusOK || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/html") {
		t.Fatalf("the page: status=%d type=%q", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	for _, want := range []string{"BlackLance", "<!doctype html>", `lang="zh-CN"`} {
		if !strings.Contains(strings.ToLower(body), strings.ToLower(want)) {
			t.Errorf("the page should contain %q", want)
		}
	}
	// The script and the style come from the same origin, each with its type.
	for asset, wantType := range map[string]string{"/app.js": "javascript", "/style.css": "text/css"} {
		resp, _ := get(t, base+asset)
		if resp.StatusCode != http.StatusOK || !strings.Contains(resp.Header.Get("Content-Type"), wantType) {
			t.Errorf("%s: status=%d type=%q", asset, resp.StatusCode, resp.Header.Get("Content-Type"))
		}
	}
	// Every answer carries the policy that keeps the page to its own origin.
	resp, _ = get(t, base+"/api/overview")
	if csp := resp.Header.Get("Content-Security-Policy"); !strings.Contains(csp, "default-src 'self'") {
		t.Errorf("the console must keep the page to its own origin: %q", csp)
	}
	for _, path := range []string{"/../go.mod", "/api/../config.yaml", "/%2e%2e/config.yaml", "/api/nothing", "/data/blacklance.db"} {
		resp, _ := get(t, base+path)
		if resp.StatusCode != http.StatusNotFound {
			t.Errorf("%s: status=%d, want 404", path, resp.StatusCode)
		}
	}
}

// A board with a little of everything on one challenge: a fact that rests on
// an artifact, an open signal and a resolved one, a dead end, a operator that
// wrote them and whose calls were kept, a plan, a room with a finding and a
// help request that was answered.
func storyBoard(t *testing.T) *board.Board {
	t.Helper()
	b, err := board.Open(t.TempDir() + "/lance.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = b.Close() })
	ctx := context.Background()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(b.UpsertChallenge(ctx, board.Challenge{ID: "web-01", Title: "BookHub", Track: board.TrackWeb, Difficulty: board.DiffMedium, Status: board.StatusSquad, BasePoints: 200, TargetEndpoints: []string{"http://10.0.0.1/"}}))
	secret := t.TempDir() + "/web-01_1700000000123456700_aa.log"
	art, err := b.AddArtifact(ctx, board.Artifact{ChallengeID: "web-01", Kind: "command_output", FilePath: secret, SHA256: "ab12", SizeBytes: 12, CreatedAt: time.Unix(1_700_000_000, 0)})
	must(err)
	if _, err := b.AddFact(ctx, board.Fact{ChallengeID: "web-01", Kind: "endpoint", Title: "/upload", Summary: "takes a file", EvidenceArtifactID: art, CreatorOperator: "web-01_scout_primary_1", CreatedAt: time.Unix(1_700_000_000, 0)}); err != nil {
		t.Fatal(err)
	}
	open, _ := b.EmitSignal(ctx, board.Signal{ChallengeID: "web-01", Kind: board.SigVulnLead, Title: "sqli in /login", PayloadJSON: `{"param":"username"}`, PriorityBase: 4, HalfLifeSec: 60, EvidenceArtifactID: art, CreatorOperator: "web-01_scout_primary_1", CreatedAt: time.Now()})
	done, _ := b.EmitSignal(ctx, board.Signal{ChallengeID: "web-01", Kind: board.SigAttackSurface, Title: "/admin", PriorityBase: 2, HalfLifeSec: 60, CreatorOperator: "web-01_scout_primary_1", CreatedAt: time.Now()})
	must(b.ResolveSignal(ctx, done, "web-01"))
	_, err = b.RecordDeadEnd(ctx, board.DeadEnd{ChallengeID: "web-01", Fingerprint: "web:xss:/search", Reason: "the page escapes quotes", CreatorOperator: "web-01_scout_primary_1", CreatedAt: time.Unix(1_700_000_001, 0)})
	must(err)
	must(b.StartOperatorRun(ctx, board.OperatorRun{ID: "web-01_scout_primary_1", ChallengeID: "web-01", Role: "scout", Tier: "fast", StartedAt: 1_700_000_000, StartedNS: 1_700_000_000_000000000, Mission: "recon", Claimed: open}))
	must(b.EndOperatorRun(ctx, "web-01_scout_primary_1", "completed", 3))
	must(b.SaveOperatorCalls(ctx, "web-01_scout_primary_1", []board.OperatorCall{
		{Turn: 1, Tool: "bash", Arguments: `{"command":"curl -s -i http://10.0.0.1/"}`, Result: "HTTP/1.1 200 OK\nartifact_id=" + art},
		{Turn: 2, Tool: "bash", Arguments: `{"command":"curl http://example.com/"}`, Result: "[BLACKLANCE_CMD_GUARD: platform control, NOT target defense] host outside the challenge scope"},
		{Turn: 3, Tool: "bash", Arguments: `{"command":"sleep 30"}`, Result: "[command cancelled]"},
	}))
	ok, err := b.ClaimSignalLease(ctx, open, "web-01_exploit_plan0_2", "primary", time.Minute, time.Now())
	must(err)
	if !ok {
		t.Fatal("the lease must be claimed")
	}
	must(b.StartOperatorRun(ctx, board.OperatorRun{ID: "web-01_exploit_plan0_2", ChallengeID: "web-01", Role: "exploit", Tier: "code", StartedAt: 1_700_000_010, StartedNS: 1_700_000_010_000000000, Mission: "the login", Claimed: open}))
	must(b.SaveOperatorCalls(ctx, "web-01_exploit_plan0_2", []board.OperatorCall{{Turn: 1, Tool: "submit_flag", Arguments: `{"flag":"flag{never_shown_in_the_console}"}`, Result: "refused: not this challenge's flag"}}))
	must(b.SavePlan(ctx, board.Plan{ID: "plan_1", Challenge: "web-01", Action: "squad", Tier: "code", Source: "model", Rationale: "the login form is the way in", Division: []string{"exploit x1: the login"}, CreatedAt: 1_700_000_009}, []board.PlanRole{{Role: "exploit", Count: 1, Focus: "sqli", Goal: "read the admin table", Signal: open}}))
	must(b.RecordOperatorReads(ctx, "web-01_exploit_plan0_2", []board.RecordRef{{Kind: board.RecSignal, ID: open}}))
	msg, _, err := b.PostMessage(ctx, board.ChatMessage{Channel: "web-01", AuthorOperator: "web-01_scout_primary_1", AuthorRole: "scout", Kind: board.MsgFinding, Body: "the login form echoes the query"})
	must(err)
	help, _, err := b.PostMessage(ctx, board.ChatMessage{Channel: "web-01", AuthorOperator: "web-01_exploit_plan0_2", AuthorRole: "exploit", Kind: board.MsgHelp, Body: "the WAF blocks every union select, is there a way around it?", ReplyTo: msg.ID})
	must(err)
	must(b.OpenHelp(ctx, help))
	must(b.NoteHelpReply(ctx, help.ID))
	if _, _, err := b.PostMessage(ctx, board.ChatMessage{Channel: "global", AuthorOperator: "commander", AuthorRole: "commander", Kind: board.MsgFinding, Body: "flag{never_shown_in_the_console} is on no page"}); err != nil {
		t.Fatal(err)
	}
	return b
}

// One challenge is shown whole: what was found, what is open, who did what,
// what was planned and what was said. A flag is nowhere in it, and neither is
// the path of a file on the host.
func TestConsoleShowsOneChallengeWithoutFlagsOrPaths(t *testing.T) {
	b := storyBoard(t)
	base := startConsole(t, b)
	resp, body := get(t, base+"/api/challenges/web-01")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status=%d body=%s", resp.StatusCode, body)
	}
	var d challengeDetailView
	if err := json.Unmarshal([]byte(body), &d); err != nil {
		t.Fatalf("the detail must be JSON: %v %s", err, body)
	}
	if d.Challenge.ID != "web-01" || d.Challenge.Status != "squad" || len(d.Facts) != 1 || len(d.Signals) != 2 || len(d.DeadEnds) != 1 || len(d.Operators) != 2 || d.Plan == nil || len(d.Plan.Roles) != 1 || len(d.Room) != 2 || len(d.Artifacts) != 1 {
		t.Fatalf("the challenge is not shown whole: %+v", d)
	}
	if got := d.Operators[1].Claimed; got == "" {
		t.Fatalf("the operator's claimed signal must be shown")
	}
	// The open signal is held by the exploit operator; the resolved one is free.
	held := map[string]string{}
	for _, s := range d.Signals {
		held[s.ID] = s.HeldBy
	}
	if held[d.Operators[1].Claimed] != "web-01_exploit_plan0_2" {
		t.Fatalf("the holder of a lease must be shown: %+v", held)
	}
	// The marks of the fence are on the calls.
	var scout *operatorView
	for i := range d.Operators {
		if d.Operators[i].ID == "web-01_scout_primary_1" {
			scout = &d.Operators[i]
		}
	}
	if scout == nil || len(scout.Calls) != 3 || !scout.Calls[1].Refused || !scout.Calls[2].Cancelled || scout.Refused != 1 || !scout.Stopped {
		t.Fatalf("the calls with their marks: %+v", scout)
	}
	// No flag, and no path of a file on the host.
	for _, bad := range []string{"flag{never_shown_in_the_console}", secretPath(b), "/tmp/", "file_path", "FilePath"} {
		if strings.Contains(body, bad) {
			t.Fatalf("the detail must not carry %q: %s", bad, body)
		}
	}
	// An unknown challenge is not found.
	resp, _ = get(t, base+"/api/challenges/nope")
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("an unknown challenge: status=%d, want 404", resp.StatusCode)
	}
}

// A challenge the commander has not planned yet is still a challenge to read. It
// used to be answered 404: a challenge with no plan was taken for a failed
// read, so the page could not open any challenge before its first plan.
// Every list of it is empty, and none is null.
func TestAChallengeWithoutAPlanIsStillShown(t *testing.T) {
	b, err := board.Open(t.TempDir() + "/lance.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = b.Close() })
	ctx := context.Background()
	if err := b.UpsertChallenge(ctx, board.Challenge{ID: "pwn-01", Title: "Echo", Track: board.TrackBinary, Difficulty: board.DiffEasy, Status: board.StatusScouting, BasePoints: 100}); err != nil {
		t.Fatal(err)
	}
	art, err := b.AddArtifact(ctx, board.Artifact{ChallengeID: "pwn-01", Kind: "command_output", FilePath: t.TempDir() + "/pwn-01_1700000000123456700_check.log", SHA256: "cd34", SizeBytes: 20, CreatedAt: time.Unix(1_700_000_000, 0)})
	if err != nil {
		t.Fatal(err)
	}
	// A fact rests on an artifact: the board refuses one that names none.
	if _, err := b.AddFact(ctx, board.Fact{ChallengeID: "pwn-01", Kind: "binary", Title: "echo: 64-bit PIE", Summary: "reads a length then that many bytes", EvidenceArtifactID: art, CreatorOperator: "pwn-01_scout_primary_1", CreatedAt: time.Unix(1_700_000_000, 0)}); err != nil {
		t.Fatal(err)
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(b.StartOperatorRun(ctx, board.OperatorRun{ID: "pwn-01_scout_primary_1", ChallengeID: "pwn-01", Role: "scout", Tier: "fast", StartedAt: 1_700_000_000, StartedNS: 1_700_000_000_000000000, Mission: "recon"}))
	must(b.EndOperatorRun(ctx, "pwn-01_scout_primary_1", "completed", 3))
	base := startConsole(t, b)
	resp, body := get(t, base+"/api/challenges/pwn-01")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status=%d body=%s", resp.StatusCode, body)
	}
	var d challengeDetailView
	if err := json.Unmarshal([]byte(body), &d); err != nil {
		t.Fatalf("the detail must be JSON: %v %s", err, body)
	}
	if d.Challenge.ID != "pwn-01" || d.Plan != nil || len(d.Facts) != 1 || len(d.Operators) != 1 {
		t.Fatalf("the challenge is not shown: %+v", d)
	}
	// Every list is there and empty; a page reads list.length on each.
	if d.Signals == nil || d.DeadEnds == nil || d.Room == nil || d.Links == nil {
		t.Fatalf("a list with nothing in it must be empty and not null: signals=%v dead_ends=%v room=%v links=%v",
			d.Signals == nil, d.DeadEnds == nil, d.Room == nil, d.Links == nil)
	}
	// And as the page reads it: the lists are written as [], never as null.
	for _, list := range []string{`"signals":[]`, `"dead_ends":[]`, `"room":[]`, `"links":[]`, `"artifacts":[{`, `"operators":[{`} {
		if !strings.Contains(body, list) {
			t.Fatalf("the answer must carry %s: %s", list, body)
		}
	}
}

// secretPath is the directory the story put its artifact in.
func secretPath(b *board.Board) string {
	arts, _ := b.ListArtifacts(context.Background(), "web-01", 1)
	if len(arts) == 0 {
		return "NO-ARTIFACT"
	}
	return filepath.Base(arts[0].FilePath)
}

func TestConsoleShowsRoomsAndHelp(t *testing.T) {
	b := storyBoard(t)
	base := startConsole(t, b)
	resp, body := get(t, base+"/api/rooms")
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, `"help_open":1`) {
		t.Fatalf("the rooms: status=%d %s", resp.StatusCode, body)
	}
	for channel, want := range map[string]int{"web-01": 2, "global": 1} {
		resp, body := get(t, base+"/api/rooms/"+channel)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("room %s: status=%d", channel, resp.StatusCode)
		}
		var r roomView
		if err := json.Unmarshal([]byte(body), &r); err != nil || len(r.Messages) != want {
			t.Fatalf("room %s: %v %s", channel, err, body)
		}
	}
	if resp, _ := get(t, base+"/api/rooms/nope"); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("a name that is no room: status=%d, want 404", resp.StatusCode)
	}
	resp, body = get(t, base+"/api/help")
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, `"replies":1`) || !strings.Contains(body, `"status":"answered"`) {
		t.Fatalf("the help requests: status=%d %s", resp.StatusCode, body)
	}
	if strings.Contains(body, "flag{never_shown_in_the_console}") {
		t.Fatalf("a flag must never leave the engine through the console: %s", body)
	}
}

// A flag of an unusual shape is taken out too: the board knows it by name, so
// it goes whatever pattern it has.
func TestConsoleTakesOutAFlagTheBoardKnows(t *testing.T) {
	b := storyBoard(t)
	ctx := context.Background()
	if _, _, err := b.PostMessage(ctx, board.ChatMessage{Channel: "global", AuthorOperator: "op", Kind: board.MsgFinding, Body: "the key is zjctf{a_very_unusual_shape}"}); err != nil {
		t.Fatal(err)
	}
	if err := b.MarkSolved(ctx, "web-01", "zjctf{a_very_unusual_shape}"); err != nil {
		t.Fatal(err)
	}
	// A word of the pattern is not the key itself, so it stays: what is taken
	// out is the flag the board holds, and nothing else.
	if _, _, err := b.PostMessage(ctx, board.ChatMessage{Channel: "global", AuthorOperator: "op", Kind: board.MsgNote, Body: "the WAF logs every zjctf{ shaped word it sees"}); err != nil {
		t.Fatal(err)
	}
	base := startConsole(t, b)
	for _, path := range []string{"/api/rooms/global", "/api/challenges/web-01"} {
		_, body := get(t, base+path)
		if strings.Contains(body, "zjctf{a_very_unusual_shape}") {
			t.Fatalf("%s: a flag of any shape must not leave the engine: %s", path, body)
		}
	}
	_, body := get(t, base+"/api/rooms/global")
	if !strings.Contains(body, "zjctf{ shaped word") {
		t.Fatalf("a text that is not the flag must stay as it was: %s", body)
	}
	// The page is told the flag was found, not what it was.
	_, body = get(t, base+"/api/challenges")
	if !strings.Contains(body, `"solved":true`) || strings.Contains(body, "zjctf{a_very_unusual_shape}") {
		t.Fatalf("the list must say solved and nothing more: %s", body)
	}
}

// A line of the engine's log can carry a flag. The one that says a flag was
// refused names it, as the engine writes it: flag="...". The log page used to
// send its lines out as they were, and a flag could be read there. The line is
// written before the board holds the flag as a submitted one, so the gate
// must know a flag by its shape and not wait for the board.
func TestALogLineCarriesNoFlag(t *testing.T) {
	b := storyBoard(t)
	c := New(b, nil)
	// The gate's list of known flags is read once a second: make it a
	// second old, as it is when a run has just started.
	c.Logf(`[flag] refused chal=web-01 operator=web-01_exploit_1 flag=%q reason=%q`, "flag{refused_and_never_on_a_page}", "arena rejected flag")
	c.Logf("[flag] accepted chal=web-01 operator=web-01_blitz_2")
	c.Logf("[operator] web-01_blitz_2 ended: 3 turns, 512 tokens")
	c.Logf(`[operator] report names a record of another challenge: %s`, "fact_does_not_exist")
	// A flag of the default shape that the board never holds at all.
	c.Logf("[guard] refused: the command carried flag{made_up_on_the_spot_9f2}")
	base := startConsoleWith(t, c)
	// The gate reads the board's flags at most once a second. Let that second
	// pass: a refused flag is on its line before the board holds it, and the
	// test is of the gate that does not depend on the board's list.
	time.Sleep(1100 * time.Millisecond)
	_, body := get(t, base+"/api/logs")
	var lines []LogLine
	if err := json.Unmarshal([]byte(body), &lines); err != nil || len(lines) != 5 {
		t.Fatalf("the log: %v %d lines %s", err, len(lines), body)
	}
	for _, bad := range []string{"flag{refused_and_never_on_a_page}", "flag{never_shown_in_the_console}", "flag{made_up_on_the_spot_9f2}"} {
		if strings.Contains(body, bad) {
			t.Fatalf("a flag must not leave the engine on a log line: %s", body)
		}
	}
	// The line still says what happened, with the flag taken out.
	// Inside the JSON of the answer the quotes of the line are escaped.
	if !strings.Contains(body, `[flag] refused chal=web-01 operator=web-01_exploit_1 flag=\"[flag]\"`) {
		t.Fatalf("the refused line must say what it saw, without the flag: %s", body)
	}
	if !strings.Contains(body, "[flag] accepted") || !strings.Contains(body, "fact_does_not_exist") {
		t.Fatalf("the lines that carry no flag must stay as they were: %s", body)
	}
	// What the console was given is not changed: the engine's own log keeps
	// its line, and the page reads a gate put over it.
	c.logMu.Lock()
	kept := c.log[0].Text
	c.logMu.Unlock()
	if kept != `[flag] refused chal=web-01 operator=web-01_exploit_1 flag="flag{refused_and_never_on_a_page}" reason="arena rejected flag"` {
		t.Fatalf("the line the engine wrote must be kept as it was: %s", kept)
	}
}

// reConfigured stands for a flag_regex of a competition: a prefix and a key.
var reConfigured = regexp.MustCompile(`ALIBABA2026:[0-9a-f-]{36}`)

// Every read of the page is under the gate. The list is the console's own, so
// a read added later is asked the same question without anyone remembering to
// add it here: the log was not, and its lines carried the flags they named.
func TestEveryReadOfThePageIsUnderTheGate(t *testing.T) {
	b := storyBoard(t)
	c := New(b, nil)
	// A flag on a line of the log, refused, which the board need not hold yet.
	c.Logf(`[flag] refused chal=web-01 operator=web-01_exploit_1 flag=%q reason=%q`, "flag{refused_on_a_log_line}", "arena rejected flag")
	base := startConsoleWith(t, c)
	// Reads of one thing, by names that are on the board.
	one := map[string][]string{
		"GET /api/challenges/{id}":           {"/api/challenges/web-01"},
		"GET /api/challenges/{id}/graph":     {"/api/challenges/web-01/graph"},
		"GET /api/operators/{id}/calls":      {"/api/operators/web-01_exploit_plan0_2/calls"},
		"GET /api/rooms/{channel}":           {"/api/rooms/web-01", "/api/rooms/global"},
		"GET /api/runs/{id}/telemetry":       {"/api/runs/all/telemetry"},
		"GET /api/runs/{id}/rooms":           {"/api/runs/all/rooms"},
		"GET /api/runs/{id}/rooms/{channel}": {"/api/runs/all/rooms/web-01", "/api/runs/all/rooms/global"},
	}
	if len(c.reads()) < 8 {
		t.Fatalf("the console has a read that is not in its list: %d", len(c.reads()))
	}
	for _, r := range c.reads() {
		paths := one[r.Pattern]
		if len(paths) == 0 {
			paths = []string{strings.TrimPrefix(r.Pattern, "GET ")}
		}
		for _, path := range paths {
			resp, body := get(t, base+path)
			if resp.StatusCode != http.StatusOK {
				t.Errorf("%s: status=%d body=%s", path, resp.StatusCode, body)
				continue
			}
			for _, bad := range []string{"flag{never_shown_in_the_console}", "flag{refused_on_a_log_line}"} {
				if strings.Contains(body, bad) {
					t.Errorf("%s: a flag leaves the engine: %s", path, body)
				}
			}
		}
	}
	// Nothing under /api/ answers a GET that is not in the list: a read
	// nobody has looked at cannot be reached.
	for _, path := range []string{"/api/", "/api/nothing", "/api/challenges/web-01/calls", "/api/flags", "/api/operator_calls"} {
		resp, _ := get(t, base+path)
		if resp.StatusCode != http.StatusNotFound && resp.StatusCode != http.StatusMethodNotAllowed {
			t.Errorf("%s: status=%d, want 404", path, resp.StatusCode)
		}
	}
}

// A competition can configure flag_regex to a shape of its own. The page's
// gate knows that shape too, through the board's own gate, and takes a flag
// of it out of what it sends before the board holds the flag by name.
func TestTheGateKnowsTheConfiguredShapeOfAFlag(t *testing.T) {
	b := storyBoard(t)
	// The gate of a configured shape takes the whole flag out, as the one the
	// engine sets does with the candidates its pattern finds.
	old := board.SwapFlagRedactor(func(text string) string {
		return reConfigured.ReplaceAllString(text, "[flag]")
	})
	t.Cleanup(func() { board.SwapFlagRedactor(old) })
	c := New(b, nil)
	// A line that names a flag of the configured shape, which the default
	// shape does not match and the board does not hold.
	c.Logf("[flag] refused chal=web-01 flag=%q", "ALIBABA2026:7c1e5b90-d0ab-47c2-9f61-2b6a3d1c8e44")
	base := startConsoleWith(t, c)
	_, body := get(t, base+"/api/logs")
	if strings.Contains(body, "ALIBABA2026:7c1e") {
		t.Fatalf("a flag of the configured shape must not leave the engine: %s", body)
	}
	// The quotes of the line are escaped inside the JSON of the answer.
	if !strings.Contains(body, `flag=\"[flag]\"`) {
		t.Fatalf("the line must stay, with the flag taken out: %s", body)
	}
	// A text of the page that is not a flag stays as it was.
	_, rooms := get(t, base+"/api/rooms/web-01")
	if !strings.Contains(rooms, "the WAF blocks every union select") {
		t.Fatalf("the room must stay readable: %s", rooms)
	}
}

// The graph and the room carry target text and the words of models. They go
// out with "<" escaped and the flags taken out, so a text can never close a
// tag or a script element, and a flag is never on a page.
func TestConsoleTextCannotBecomeMarkup(t *testing.T) {
	b := storyBoard(t)
	ctx := context.Background()
	// A fact whose text looks like markup, and a message with a flag of the
	// default shape in it.
	if _, err := b.AddFact(ctx, board.Fact{ChallengeID: "web-01", Kind: "note", Title: "</script><img src=x onerror=alert(1)>", Summary: "<b>not bold</b>", EvidenceArtifactID: mustArtifact(t, b), CreatorOperator: "op"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := b.PostMessage(ctx, board.ChatMessage{Channel: "global", AuthorOperator: "op", Kind: board.MsgFinding, Body: "found flag{default_shape_secret} in a comment"}); err != nil {
		t.Fatal(err)
	}
	base := startConsole(t, b)
	for _, path := range []string{"/api/challenges/web-01", "/api/rooms/global", "/api/graph", "/api/help"} {
		resp, body := get(t, base+path)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s: status=%d", path, resp.StatusCode)
		}
		if strings.Contains(body, "<") {
			t.Errorf("%s: no raw \"<\" may leave the engine: %.300s", path, body)
		}
		if strings.Contains(body, "flag{default_shape_secret}") {
			t.Errorf("%s: a flag must not leave the engine: %.300s", path, body)
		}
	}
	// What the text said is still there once it is read as JSON.
	_, body := get(t, base+"/api/challenges/web-01")
	var d challengeDetailView
	if err := json.Unmarshal([]byte(body), &d); err != nil {
		t.Fatal(err)
	}
	var seen bool
	for _, f := range d.Facts {
		if f.Title == "</script><img src=x onerror=alert(1)>" {
			seen = true
		}
	}
	if !seen {
		t.Fatalf("the text must arrive whole: %+v", d.Facts)
	}
}

func mustArtifact(t *testing.T, b *board.Board) string {
	t.Helper()
	arts, err := b.ListArtifacts(context.Background(), "web-01", 1)
	if err != nil || len(arts) == 0 {
		t.Fatalf("the story's artifact: %v", err)
	}
	return arts[0].ID
}
