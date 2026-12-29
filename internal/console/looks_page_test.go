package console

import (
	"bytes"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// A page script is run by a browser, and a syntax check does not see a name
// that is used and never defined. This opens one operator on the page of its
// challenge and reads what is drawn of the looks the observer took at it: what
// the operator was doing, whether the observer acted, and whether it changed after.
//
// The words of a look are the model's: they go in as text and never as markup.
const looksPageScript = `
const fs = require("fs");
// The box of a operator is put after its row, where the row is in the page.
function node(tag) {
  return {
    tagName: String(tag).toUpperCase(), parentElement: null, children: [], style: {}, dataset: {}, listeners: {}, classList: { add() {}, remove() {}, toggle() {} },
    set textContent(v) { this.text = String(v); }, get textContent() { return this.text || ""; },
    appendChild(c) { this.children.push(c); c.parentElement = this; return c; }, prepend(c) { this.children.unshift(c); return c; },
    append(...cs) { for (const c of cs) { this.children.push(c); c.parentElement = this; } },
    replaceChildren() { this.children = []; }, remove() {}, setAttribute(k, v) { this[k] = v; }, getAttribute(k) { return this[k]; },
    // A click is what opens a operator: the page's own listener is kept and called.
    addEventListener(name, fn) { (this.listeners[name] = this.listeners[name] || []).push(fn); },
    click() { for (const fn of this.listeners.click || []) fn({ preventDefault() {} }); },
    // The box of a operator is put after its row.
    after(box) { const p = this.parentElement; if (!p) return; const i = p.children.indexOf(this); p.children.splice(i < 0 ? p.children.length : i + 1, 0, box); },
    querySelectorAll() { return []; }, querySelector() { return null },
    get firstChild() { return this.children[0] || null; },
    set innerHTML(v) { throw new Error("innerHTML: text of a model must go in as text, not as markup"); },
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
for (const file of ["pages.js", "detail.js"]) {
  new Function(fs.readFileSync(file, "utf8") + "\n//# sourceURL=" + file)();
}
const state = { view: "challenge", challenge: "a-05", room: "a-05", tab: "operators", busy: false, graph: { nodes: [], edges: [], operators: [], challenges: [] } };
// What the engine sends of one operator the observer looked at: by a rule at its
// start, by the model twice, and the model steered it the second time.
const operator = { id: "a-05_blitz_primary_1", role: "blitz", tier: "fast", mission: "Bootstrap fast-path", outcome: "cancelled", turns: 41,
  started_at: 1797327000, ended_at: 1797327900, tokens: 1200, refused: 0, stopped: true, running: false, read: [], calls: [],
  looks: [
    { operator_id: "a-05_blitz_primary_1", challenge_id: "a-05", at: 1797327004, ran: "4s", by: "rule", action: "steer", working: "", reason: "the same call was repeated 3 times without progress" },
    { operator_id: "a-05_blitz_primary_1", challenge_id: "a-05", at: 1797327120, ran: "2m0s", by: "model", action: "ok", working: "reading the pages of the target", reason: "it is working" },
    { operator_id: "a-05_blitz_primary_1", challenge_id: "a-05", at: 1797327240, ran: "4m0s", by: "model", action: "steer", working: "guessing file names under /api/admin/<img src=x onerror=alert(1)>", reason: "every name answers 404" },
  ] };
const detail = { challenge: { id: "a-05", title: "Contract approval", status: "squad", endpoints: [], flags: 0, flags_taken: 0 },
  facts: [], signals: [], dead_ends: [], operators: [operator], room: [], links: [], artifacts: [] };
state.detail = detail;
const el = (tag, cls, text) => {
  const e = node(tag);
  if (cls) e.className = cls;
  if (text != null) e.textContent = text;
  return e;
};
const kit = new Proxy({ state, el, svgEl: (t) => node(t) }, { get: (t, key) => {
  if (key === "then") return undefined;
  if (key in t) return key === "state" ? state : t[key];
  // LOOK is read out of the shell's own file: the page is checked against the
  // names the shell really hands it.
  const lookLine = fs.readFileSync("app.js", "utf8").match(/const LOOK = (\{[^\n]*\});/);
  if (key === "LOOK") return lookLine ? JSON.parse(lookLine[1].replace(/([a-z]+):/g, '"$1":')) : {};
  if (/^[A-Z_]+$/.test(String(key))) return new Proxy({}, { get: (_o, k) => (typeof k === "string" ? k : undefined) });
  // The kit's tools answer an element; the clock answers a fixed word, so
  // that the time of a look can be read back. flat is the shell's own
  // algorithm, so that the words of a look are read back as the page writes
  // them.
  if (key === "clock") return (sec) => "T" + sec;
  if (key === "howLong") return (sec) => sec + "s long";
  if (key === "flat") return (text, max) => { const s = String(text == null ? "" : text).replace(/<[^>]*>/g, " ").replace(/\s+/g, " ").trim(); return s.length > max ? s.slice(0, max - 1) + "…" : s; };
  return (...args) => node("span");
}, has: () => true });
const pages = window.makeDetailPages(kit);
const root = node("div");
root.parentElement = node("main");
pages.challenge(root);
// The row of the operator is the one the page made a button of.
let row = null;
(function find(n) { if (!n || typeof n !== "object") return; if (n.getAttribute("role") === "button" && !row) row = n; for (const c of n.children) find(c); })(root);
if (!row) { console.log("the page draws no row for the operator"); process.exit(1); }
// Clicking the row draws the box of the operator. The page is redrawn by the
// click, as it is in the browser: the second drawing finds the operator open.
row.click();
pages.challenge(root);
const texts = [];
(function walk(n) { if (!n || typeof n !== "object") return; if (n.text) texts.push(n.text); for (const c of n.children) walk(c); })(root);
const page = texts.join("\n");
const want = ["观察器的查看", "T1797327004", "4s", "规则", "纠偏", "the same call was repeated 3 times without progress",
  "T1797327120", "模型", "reading the pages of the target", "T1797327240", "guessing file names under /api/admin/<img src=x onerror=alert(1)>"];
const missing = want.filter((w) => page.indexOf(w) < 0);
if (missing.length) { console.log("not on the page: " + missing.join(" | ") + "\nthe page:\n" + page); process.exit(1); }
// The row of the operator itself, before it is opened, says what the observer last
// saw it doing and when: a person watching the squad sees at a glance which
// operator is working and which is off course. The row's own words are read, and
// not the box that is drawn under it once it is open.
const rowTexts = [];
(function walkRow(n) { if (!n || typeof n !== "object") return; if (n.text) rowTexts.push(n.text); for (const c of n.children) walkRow(c); })(row);
const rowPage = rowTexts.join("\n");
const rowWant = ["观察器最后看到（4m0s）：guessing file names under /api/admin/<img src=x onerror=alert(1)>"];
const rowMissing = rowWant.filter((w) => rowPage.indexOf(w) < 0);
if (rowMissing.length) { console.log("not on the row of the operator: " + rowMissing.join(" | ") + "\nthe row:\n" + rowPage); process.exit(1); }
// A operator the observer never looked at says nothing of the observer on its row.
const unlooked = Object.assign({}, operator, { id: "a-05_blitz_primary_2", looks: [] });
detail.operators = [unlooked];
const root2 = node("div");
root2.parentElement = node("main");
state.detail = { challenge: detail.challenge, facts: [], signals: [], dead_ends: [], operators: [unlooked], room: [], links: [], artifacts: [] };
pages.challenge(root2);
const plain = [];
(function walk2(n) { if (!n || typeof n !== "object") return; if (n.text) plain.push(n.text); for (const c of n.children) walk2(c); })(root2);
if (plain.some((t) => t.indexOf("观察器") >= 0)) { console.log("a operator the observer never looked at speaks of the observer:\n" + plain.join("\n")); process.exit(1); }
console.log("the looks of a operator are drawn as text");
`

// TestTheLooksOfAOperatorAreDrawnAsText opens one operator on the page and reads back
// the looks the observer took at it.
func TestTheLooksOfAOperatorAreDrawnAsText(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed: the page's scripts were not run")
	}
	cmd := exec.Command(node, "-e", looksPageScript)
	cmd.Dir = filepath.Join("web")
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Run(); err != nil {
		t.Fatalf("the looks of a operator are not drawn:\n%s", strings.TrimSpace(out.String()))
	}
	if !strings.Contains(out.String(), "drawn as text") {
		t.Fatalf("the script ran but did not say the looks were drawn:\n%s", out.String())
	}
}
