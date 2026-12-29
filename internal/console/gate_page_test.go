package console

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The page with a password, run. app.js is the shell of the page and polls
// the engine from the moment it loads, so it is run here whole, against an
// engine that answers 401 until the right password is sent. The password is
// typed into the box the markup holds; what is read back is what the page
// asked of the engine and what it showed at each step.

// gatePassword is the password the stand-in engine accepts.
const gatePassword = "correct horse battery"

// shellScript runs the page's shell in Node with a stand-in for a page and
// for fetch, and prints what the page did at each step. The password it
// accepts comes as the first argument.
const shellScript = `// Runs the real page shell (app.js) in a stand-in page, against an engine that
// answers 401 until a password is given. Reads what the page does at each step.
const PASSWORD = process.argv[1];
const fs = require("fs");
(async () => {
const calls = [];            // every request the page made, with its Authorization header
let status = 401;            // what the engine answers now
const store = {};            // what the page tried to keep in localStorage
function node(id) {
  const n = { id, children: [], hidden: true, value: "", handlers: {}, textContent: "", className: "", dataset: {}, style: {}, title: "",
    classList: { add() {}, remove() {}, toggle() {} },
    appendChild(c) { this.children.push(c); return c; }, append(...cs) { for (const c of cs) this.children.push(c); },
    replaceChildren(...cs) { this.children = cs; }, remove() {}, insertBefore(c) { this.children.unshift(c); }, contains() { return false; },
    addEventListener(kind, fn) { (this.handlers[kind] = this.handlers[kind] || []).push(fn); },
    setAttribute() {}, querySelectorAll() { return []; }, querySelector() { return null; }, focus() { n.focused = true; } };
  return n;
}
const ids = ["gate", "gate-form", "gate-password", "gate-error", "poll-note", "engine-dot", "engine-chip", "engine-word",
  "crumb", "pause-btn", "toast", "theme-word", "theme-btn", "menu-btn", "sidebar", "nav-active", "nav-unsolved", "nav-help",
  "view-chat", "view-overview", "view-challenges", "view-graph", "view-rooms", "view-telemetry", "view-logs", "view-models", "view-egress", "view-mask", "view-settings"];
const byId = {}; for (const id of ids) byId[id] = node(id);
global.document = {
  createElement: () => node(""), createElementNS: () => node("svg"), createTextNode: () => node("#text"),
  querySelector: (sel) => (sel[0] === "#" ? (byId[sel.slice(1)] || null) : node(sel)),
  querySelectorAll: () => [], documentElement: node("html"), addEventListener() {},
};
global.window = global;
global.addEventListener = () => {};
global.requestAnimationFrame = () => 0;
global.location = { hash: "" };
global.navigator = {};
global.localStorage = { getItem: (k) => store[k] ?? null, setItem: (k, v) => { store[k] = String(v); } };
global.matchMedia = () => ({ matches: false, addEventListener() {} });
global.clearTimeout = () => {};
const timers = [];
global.setTimeout = (fn) => { timers.push(fn); return timers.length; };
const overview = { mode: "local", now: 0, started: 0, challenges: 0, challenges_solved: 0, operators_active: 0, operators_done: 0, tokens: 0,
  tokens_by_tier: { reason: 0, code: 0, fast: 0 }, commander: "running", help_open: 0, rooms: {}, by_status: {}, by_track: {}, can_control: false };
const bodies = { "/api/overview": overview, "/api/challenges": [], "/api/range": {} };
global.fetch = async (path, opts) => {
  calls.push({ path, auth: (opts.headers || {}).Authorization || "" });
  return { ok: status === 200, status, json: async () => bodies[path] || {} };
};
for (const f of ["pages.js", "graph.js", "detail.js", "range.js", "telemetry.js", "models.js", "chat.js", "mask.js", "egress.js", "gate.js", "app.js"]) {
  new Function(fs.readFileSync(f, "utf8") + "\n//# sourceURL=" + f)();
}
const settle = () => new Promise((r) => setImmediate(r));
const drain = async () => { for (let i = 0; i < 8; i++) await settle(); };
const tick = async () => { const fn = timers.shift(); if (fn) fn(); await drain(); };
const submit = (value) => { byId["gate-password"].value = value; for (const fn of byId["gate-form"].handlers.submit || []) fn({ preventDefault() {} }); };
const look = () => ({ requests: calls.length, gateHidden: byId.gate.hidden, errorHidden: byId["gate-error"].hidden,
  error: byId["gate-error"].textContent, timersLeft: timers.length, focused: !!byId["gate-password"].focused, note: byId["poll-note"].textContent });
// Each step is read once the page has had time to settle.
const out = {};
await drain();
out.first = look();
await tick(); await tick();
out.stopped = { further: calls.length - 1, gateHidden: byId.gate.hidden };
submit("wrong password here"); await drain();
out.wrong = Object.assign(look(), { sent: [calls[calls.length - 1].auth] });
await tick(); await tick();
out.wrongStaysStopped = calls.length - 2;
status = 200;
submit(PASSWORD); await drain();
out.right = Object.assign(look(), { sent: calls.slice(-3).map((c) => c.path + " " + c.auth) });
const before = calls.length;
await tick();
out.pollsAgain = { requests: calls.length - before, auth: calls[calls.length - 1].auth, timersLeft: timers.length };
// A write of the page: the pause button. What it sends carries the password too.
{
  const wrote = calls.length;
  for (const fn of byId["pause-btn"].handlers.click || []) fn();
  await drain();
  out.wrote = { requests: calls.length - wrote, sent: calls.slice(wrote, wrote + 1).map((c) => c.path + " " + c.auth) };
}
out.kept = { store: JSON.stringify(store), hash: location.hash };
status = 401;
await tick(); await drain();
const had = calls.length;
await tick(); await tick();
out.revoked = Object.assign(look(), { further: calls.length - had, sent: [calls[had - 1].auth] });
console.log(JSON.stringify(out));
})().catch((e) => { console.log("the stand-in failed: " + (e.stack || e.message)); process.exit(2); });
`

// gateRun is what shellScript prints.
type gateRun struct {
	First   gateReading
	Stopped struct {
		Further    int
		GateHidden bool
	}
	Wrong             gateReading
	WrongStaysStopped int
	Right             gateReading
	PollsAgain        struct {
		Requests   int
		Auth       string
		TimersLeft int
	}
	Kept struct {
		Store string
		Hash  string
	}
	Wrote struct {
		Requests int
		Sent     []string
	}
	Revoked gateReading
}

// gateReading is the page at one moment. Sent is what the last request of
// the step carried, or the last three.
type gateReading struct {
	Requests int
	// Further is how many requests the page sent after the step, while it
	// should have been waiting.
	Further     int
	GateHidden  bool
	ErrorHidden bool
	Error       string
	TimersLeft  int
	Focused     bool
	Note        string
	Sent        []string
}

// runTheShell runs the page's shell and reads what it did.
func runTheShell(t *testing.T) gateRun {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed: the page's shell was not run")
	}
	cmd := exec.Command(node, "-e", shellScript, gatePassword)
	cmd.Dir = filepath.Join("web")
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Run(); err != nil {
		t.Fatalf("the page's shell does not run:\n%s", strings.TrimSpace(out.String()))
	}
	var run gateRun
	if err := json.Unmarshal(bytes.TrimSpace(out.Bytes()), &run); err != nil {
		t.Fatalf("the shell said nothing it can be read from:\n%s", strings.TrimSpace(out.String()))
	}
	return run
}

// A 401 stops the page: it shows the box, sends nothing more, and sends the
// password on every request once one is given.
func TestThePageAsksForThePasswordAndStopsUntilItIsGiven(t *testing.T) {
	run := runTheShell(t)
	// The first answer is a refusal: the page shows the box, with no word of a
	// wrong password yet, and asks nothing more.
	first := run.First
	if first.GateHidden || !first.ErrorHidden || first.Error != "" || !first.Focused {
		t.Fatalf("on the first refusal the box is shown without a word of a wrong password, with the input focused: %+v", first)
	}
	if first.Requests != 1 || first.TimersLeft != 0 || run.Stopped.Further != 0 || run.Stopped.GateHidden {
		t.Fatalf("the page stops polling while it waits for the password: first %+v, after two ticks %+v", first, run.Stopped)
	}
	if first.Note != "等待输入口令" {
		t.Fatalf("the top bar says the page waits for the password, and not that it retries: %q", first.Note)
	}
	if run.WrongStaysStopped != 0 {
		t.Fatalf("a wrong password does not start the polling again: %d more requests", run.WrongStaysStopped)
	}
	if run.Wrong.GateHidden || run.Wrong.ErrorHidden || run.Wrong.Error != "口令不对，再试一次。" || len(run.Wrong.Sent) != 1 || run.Wrong.Sent[0] != "Bearer wrong password here" {
		t.Fatalf("a wrong password is sent as it was typed and the box says it was refused: %+v", run.Wrong)
	}
	if !run.Right.GateHidden || !run.Right.ErrorHidden || run.Right.Error != "" {
		t.Fatalf("with the right password the box goes away, and no word of a refusal stays behind it: %+v", run.Right)
	}
	want := []string{"/api/overview Bearer " + gatePassword, "/api/challenges Bearer " + gatePassword, "/api/range Bearer " + gatePassword}
	if fmt.Sprint(run.Right.Sent) != fmt.Sprint(want) {
		t.Fatalf("every read carries the password: %v", run.Right.Sent)
	}
	if run.PollsAgain.Requests != 3 || run.PollsAgain.Auth != "Bearer "+gatePassword || run.PollsAgain.TimersLeft != 1 {
		t.Fatalf("the page polls again with the password: %+v", run.PollsAgain)
	}
	// The one write the shell itself sends is the pause button's.
	if run.Wrote.Requests < 1 || len(run.Wrote.Sent) != 1 || run.Wrote.Sent[0] != "/api/control/hold Bearer "+gatePassword {
		t.Fatalf("a write of the page carries the password: %+v", run.Wrote)
	}
	if strings.Contains(run.Kept.Store, gatePassword) || strings.Contains(run.Kept.Store, "wrong password") || strings.Contains(run.Kept.Hash, gatePassword) {
		t.Fatalf("the password is kept in memory only: store %s, hash %q", run.Kept.Store, run.Kept.Hash)
	}
	if run.Revoked.GateHidden || run.Revoked.ErrorHidden || run.Revoked.Further != 0 {
		t.Fatalf("when the engine stops accepting the password the box comes back and the page stops: %+v", run.Revoked)
	}
}
