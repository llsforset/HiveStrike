package console

import (
	"bytes"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// A plan of the commander names directions, and its operators choose their leads. The
// page says of a line that names no lead that the operator chooses its own, where
// it used to say that the operator reads the board.
const planPageScript = `

const fs = require("fs");
function node(tag) {
  return {
    tagName: String(tag).toUpperCase(), children: [], style: {}, dataset: {}, classList: { add() {}, remove() {}, toggle() {} },
    set textContent(v) { this.text = String(v); }, get textContent() { return this.text || ""; },
    appendChild(c) { this.children.push(c); return c; }, prepend(c) { this.children.unshift(c); return c; },
    append(...cs) { for (const c of cs) this.children.push(c); },
    replaceChildren() { this.children = []; }, remove() {}, setAttribute(k, v) { this[k] = v; }, getAttribute(k) { return this[k]; },
    addEventListener() {}, querySelectorAll() { return []; }, querySelector() { return null },
    // The icon of a chip is put inside the SVG the page makes, by its first child.
    get firstChild() { return this.children[0] || null; },
    set innerHTML(v) { throw new Error("innerHTML: text of a operator must go in as text, not as markup"); },
  };
}
for (const tag of ["div", "span", "a", "b", "i", "p", "h1", "h2", "h3", "button", "input", "select", "option", "table", "thead", "tbody", "tr", "th", "td", "label"]) {
  global[tag] = () => node(tag);
}
global.addEventListener = () => {};
global.window = global;
global.document = {
  createElement: (t) => node(t), createTextNode: (t) => node("#text"), querySelector: () => node("div"), querySelectorAll: () => [],
  documentElement: node("html"), addEventListener() {},
};
global.location = { hash: "" };
global.navigator = {};
global.localStorage = { getItem: () => null, setItem() {} };
global.matchMedia = () => ({ matches: false, addEventListener() {} });
global.fetch = async () => ({ ok: false, status: 0, json: async () => ({}) });
for (const file of ["pages.js", "detail.js"]) {
  new Function(fs.readFileSync(file, "utf8") + "\n//# sourceURL=" + file)();
}
// The graph is already in hand: a page that has none fetches it before it draws.
const state = { view: "challenge", challenge: "web-01", room: "web-01", tab: "plan", busy: false, graph: { nodes: [], edges: [], operators: [], challenges: [] },
  overview: { switches: { autonomy: true } } };
// A plan whose lines name directions; the second names a lead too.
const detail = { challenge: { id: "web-01", title: "BookHub", status: "squad", endpoints: [], flags: 0, flags_taken: 0 },
  facts: [], signals: [], dead_ends: [], operators: [], room: [], links: [], artifacts: [],
  plan: { id: "plan_1", source: "model", at: 100, rationale: "two ways in", roles: [
    { role: "exploit", count: 1, focus: "the login form: cross-site scripting", goal: "prove that the error parameter runs script" },
    { role: "pivot", count: 1, focus: "the credential", goal: "reach the internal host", signal_id: "sig_1" },
    { role: "exploit", count: 1, focus: "check a conclusion", goal: "CHECK THE CONCLUSION fact_9 (the login form can be injected — a quote breaks it). Report whether it holds." },
  ] } };
state.detail = detail;
// el is the one of app.js: an element with a class and a text placed by
// textContent. A class is kept on the node, so that the page can be read by
// what it drew and not only by what it says.
const el = (tag, cls, text) => {
  const e = node(tag);
  if (cls) e.className = cls;
  if (text != null) e.textContent = text;
  return e;
};
// svgEl is the shell's maker of an SVG element.
const svgEl = (tag) => node(tag);
const kit = new Proxy({ state, el, svgEl }, { get: (t, key) => {
  if (key === "then") return undefined;
  if (key in t) return t[key];
  if (/^[A-Z_]+$/.test(String(key))) return new Proxy({}, { get: (_o, k) => (typeof k === "string" ? k : undefined) });
  return (...args) => node("span");
}, has: () => true });
const pages = window.makeDetailPages(kit);
const root = node("div");
// A page reads the scroll place of what holds it.
root.parentElement = node("main");
let out;
try { out = pages.challenge(root); } catch (e) { console.log("the page of one challenge cannot be drawn: " + (e.stack || e.message)); process.exit(1); }
// Every text of the page, in order.
const texts = [];
(function walk(n) { if (!n || typeof n !== "object") return; if (n.text) texts.push(n.text); for (const c of n.children) walk(c); })(root);
const page = texts.join("\n");
// With autonomy on, a line that names no lead sends its operator to choose one.
for (const w of ["the login form: cross-site scripting：prove that the error parameter runs script", "自己挑线索", "the credential：reach the internal host", "线索 sig_1", "check a conclusion：CHECK THE CONCLUSION fact_9", "核实结论"]) {
  if (page.indexOf(w) < 0) { console.log("not on the page: " + w + "\nthe page:\n" + page); process.exit(1); }
}
if (page.indexOf("读板子") >= 0) { console.log("with autonomy on no line says the operator reads the board:\n" + page); process.exit(1); }
console.log("a line of a plan says whether its operator chooses its lead");
`

// TestALineOfAPlanSaysWhetherItsOperatorChoosesItsLead draws the plan of one
// challenge with the autonomy switch on and with it off, and reads back what
// the page holds: the line says that the operator chooses its lead only when the
// operators do.
func TestALineOfAPlanSaysWhetherItsOperatorChoosesItsLead(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed: the page's scripts were not run")
	}
	// With the switch off the operator takes the strongest lead that is free when
	// it leaves, and the line says what it said before.
	off := strings.Replace(planPageScript, "overview: { switches: { autonomy: true } }", "overview: { switches: { autonomy: false } }", 1)
	off = strings.Replace(off, `const want`, `const wantOff`, 1)
	offScript := strings.Replace(off, "// With autonomy on, a line that names no lead sends its operator to choose one.", "// With autonomy off, a line that names no lead is sent as it was.", 1)
	offScript = strings.Replace(offScript, `"自己挑线索"`, `"读板子"`, 1)
	// A line that sends a operator to check a conclusion says so with the switch off too.
	offScript = strings.Replace(offScript, `"读板子", "线索 sig_1"`, `"读板子", "线索 sig_1", "核实结论"`, 1)
	offScript = strings.Replace(offScript, `if (page.indexOf("读板子") >= 0) { console.log("with autonomy on no line says the operator reads the board:\n" + page); process.exit(1); }`, `if (page.indexOf("自己挑线索") >= 0) { console.log("with autonomy off no line says the operator chooses its lead:\n" + page); process.exit(1); }`, 1)
	for name, script := range map[string]string{"on": planPageScript, "off": offScript} {
		if err := runPageScript(t, node, script, "chooses its lead"); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
}

// runPageScript runs one page script and says whether it drew what it should.
// A script that drew what it should ends by saying said.
func runPageScript(t *testing.T, node, script, said string) error {
	t.Helper()
	cmd := exec.Command(node, "-e", script)
	cmd.Dir = filepath.Join("web")
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("the page is not drawn as it should be:\n%s", strings.TrimSpace(out.String()))
	}
	if !strings.Contains(out.String(), said) {
		return fmt.Errorf("the script ran but did not say it drew: %s", strings.TrimSpace(out.String()))
	}
	return nil
}

// A plan has three sources: the model's, the rules' (when no model answered)
// and the meeting's, when the commander heard proposals of other roles before it
// divided the work. The page says which one a plan came from. It used to
// know two: a plan made after a meeting was shown as made by rule.
func TestThePageSaysThatAPlanWasMadeAfterAMeeting(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed: the page's scripts were not run")
	}
	// The plan of the page is one made after a meeting, and what the page
	// must say of it.
	after := strings.Replace(planPageScript, `source: "model", at: 100, rationale: "two ways in"`, `source: "council", at: 100, rationale: "After a meeting with exploit, neuro_sym, pivot. two ways in"`, 1)
	// The stand-in for the page's maker of elements takes three arguments; the
	// page's own takes a fourth, the muted second half of a title, and puts it
	// in a child. The source of a plan is in that half, so the stand-in is
	// given the fourth argument here as the page has it (app.js, el).
	after = strings.Replace(after, `const el = (tag, cls, text) => {
  const e = node(tag);
  if (cls) e.className = cls;
  if (text != null) e.textContent = text;
  return e;
};`, `const el = (tag, cls, text, sub) => {
  const e = node(tag);
  if (cls) e.className = cls;
  if (text != null) e.textContent = text;
  if (sub != null) e.appendChild(el("span", "muted", sub));
  return e;
};`, 1)
	after = strings.Replace(after, `for (const w of ["the login form: cross-site scripting`, `if (page.indexOf("开会制定") < 0) { console.log("the page does not say that the plan was made after a meeting:\n" + page); process.exit(1); }
for (const w of ["the login form: cross-site scripting`, 1)
	after = strings.Replace(after, `console.log("a line of a plan says whether its operator chooses its lead");`, `console.log("the page says a plan was made after a meeting");`, 1)
	if err := runPageScript(t, node, after, "made after a meeting"); err != nil {
		t.Fatal(err)
	}
	// And it does not say of such a plan that the rules made it.
	stray := strings.Replace(after, `if (page.indexOf("开会制定") < 0)`, `if (page.indexOf("规则制定") >= 0) { console.log("a plan made after a meeting is shown as made by rule:\n" + page); process.exit(1); }
if (page.indexOf("开会制定") < 0)`, 1)
	if err := runPageScript(t, node, stray, "made after a meeting"); err != nil {
		t.Fatal(err)
	}
}
