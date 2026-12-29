package console

import (
	"bytes"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The settings page says which switches the squad runs with. It is drawn by a
// browser, so the line is drawn here in Node and read back: what is on, what
// is off, and nothing at all when the engine tells of no switches.
const switchesPageScript = `
const fs = require("fs");
function node(tag) {
  return {
    tagName: String(tag).toUpperCase(), children: [], style: {}, dataset: {}, classList: { add() {}, remove() {}, toggle() {} },
    set textContent(v) { this.text = String(v); }, get textContent() { return this.text || ""; },
    appendChild(c) { this.children.push(c); return c; }, prepend(c) { this.children.unshift(c); return c; },
    append(...cs) { for (const c of cs) this.children.push(c); },
    replaceChildren() { this.children = []; }, remove() {}, setAttribute(k, v) { this[k] = v; }, getAttribute(k) { return this[k]; },
    addEventListener() {}, querySelectorAll() { return []; }, querySelector() { return null },
    set innerHTML(v) { throw new Error("innerHTML: text goes in as text, not as markup"); },
  };
}
for (const tag of ["div", "span", "a", "b", "i", "p", "h1", "h2", "h3", "button", "input", "select", "option", "table", "thead", "tbody", "tr", "th", "td", "label", "dl", "dt", "dd"]) {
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
new Function(fs.readFileSync("pages.js", "utf8") + "\n//# sourceURL=pages.js")();
const el = (tag, cls, text) => { const e = node(tag); if (cls) e.className = cls; if (text != null) e.textContent = text; return e; };
const state = { overview: null, range: null };
// The lines of the range are drawn by the range page, which is not loaded
// here: it says nothing.
const kit = new Proxy({ state, el, rangePage: { intoSettings() {} } }, { get: (t, key) => {
  if (key === "then") return undefined;
  if (key in t) return t[key];
  if (/^[A-Z_]+$/.test(String(key))) return new Proxy({}, { get: (_o, k) => (typeof k === "string" ? k : undefined) });
  return (...args) => node("span");
}, has: () => true });
const pages = window.makeBasePages(kit);
const textsOf = (n) => { const out = []; (function walk(x) { if (!x || typeof x !== "object") return; if (x.text) out.push(x.text); for (const c of x.children) walk(c); })(n); return out; };
const missing = [];

// Two switches on and one off.
state.overview = { mode: "tsecbench", now: 100, started: 0, challenges: 7, challenges_solved: 2, operators_active: 1, operators_done: 3,
  tokens: 10, tokens_by_tier: {}, commander: "running", help_open: 0, rooms: {}, by_status: {}, by_track: {}, can_control: false,
  switches: { boardread: true, claimorder: false, rebuttals: true } };
const root = node("div");
pages.settings(root);
const page = textsOf(root).join("\n");
for (const want of ["开关", "开：boardread、rebuttals", "关：claimorder"]) {
  if (page.indexOf(want) < 0) missing.push(want + " is not on the settings page");
}
// A console over a board alone tells of no switches: the page says nothing of them.
state.overview.switches = {};
const bare = textsOf((() => { const r = node("div"); pages.settings(r); return r; })()).join("\n");
if (bare.indexOf("开关") >= 0) missing.push("a line of switches is drawn when there are none:\n" + bare);
if (missing.length) { console.log(missing.join("\n") + "\nthe page:\n" + page); process.exit(1); }
console.log("the switches are on the settings page, as text");
`

// TestTheSettingsPageSaysWhichSwitchesAreOn draws the settings page with two
// switches on and one off, and reads back the line that says so.
func TestTheSettingsPageSaysWhichSwitchesAreOn(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed: the page's scripts were not run")
	}
	cmd := exec.Command(node, "-e", switchesPageScript)
	cmd.Dir = filepath.Join("web")
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Run(); err != nil {
		t.Fatalf("the switches are not on the settings page:\n%s", strings.TrimSpace(out.String()))
	}
	if !strings.Contains(out.String(), "as text") {
		t.Fatalf("the script ran but did not say the line was drawn:\n%s", out.String())
	}
}
