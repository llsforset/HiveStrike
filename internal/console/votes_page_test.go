package console

import (
	"os/exec"
	"testing"
)

// A lead the operators voted on says so on the page of its challenge and on its
// card of the graph: how many operators doubt it and how many confirm it. The
// words are the page's own; the counts are the engine's.
const votesPageScript = `
const fs = require("fs");
function node(tag) {
  return {
    tagName: String(tag).toUpperCase(), children: [], style: {}, dataset: {}, classList: { add() {}, remove() {}, toggle() {} },
    set textContent(v) { this.text = String(v); }, get textContent() { return this.text || ""; },
    appendChild(c) { this.children.push(c); return c; }, prepend(c) { this.children.unshift(c); return c; },
    append(...cs) { for (const c of cs) this.children.push(c); },
    replaceChildren() { this.children = []; }, remove() {}, setAttribute(k, v) { this[k] = v; }, getAttribute(k) { return this[k]; },
    addEventListener() {}, querySelectorAll() { return []; }, querySelector() { return null; },
    get firstChild() { return this.children[0] || null; },
    set innerHTML(v) { throw new Error("innerHTML: text of a operator must go in as text, not as markup"); },
  };
}
for (const tag of ["div", "span", "a", "b", "i", "p", "h1", "h2", "h3", "button", "input", "select", "option", "table", "thead", "tbody", "tr", "th", "td", "label", "svg", "path", "g", "text", "line", "circle"]) {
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
const app = fs.readFileSync("app.js", "utf8");
const tableOf = (name) => new Function("return (" + app.split("\n").find((l) => l.indexOf("const " + name + " = {") === 2).slice(("  const " + name + " = ").length).replace(/;$/, "") + ")")();
const SIG_KIND = tableOf("SIG_KIND");
const ROLE = tableOf("ROLE");
for (const file of ["pages.js", "detail.js", "graph.js"]) {
  new Function(fs.readFileSync(file, "utf8") + "\n//# sourceURL=" + file)();
}
const textsOf = (n) => { const out = []; (function walk(x) { if (!x || typeof x !== "object") return; if (x.text) out.push(x.text); for (const c of x.children) walk(c); })(n); return out; };
const el = (tag, cls, text) => { const e = node(tag); if (cls) e.className = cls; if (text != null) e.textContent = text; return e; };
const kitFor = (state, extra) => new Proxy(Object.assign({ state, el, svgEl: (t) => node(t), SIG_KIND, ROLE }, extra || {}), { get: (t, key) => {
  if (key === "then") return undefined;
  if (key in t) return t[key];
  if (/^[A-Z_]+$/.test(String(key))) return new Proxy({}, { get: (_o, k) => (typeof k === "string" ? k : undefined) });
  return (...args) => node("span");
}, has: () => true });

// 1. The records of the challenge.
const state = { view: "challenge", challenge: "web-01", room: "web-01", tab: "records", busy: false,
  graph: { nodes: [], edges: [], operators: [], challenges: [] }, overview: { switches: {} } };
state.detail = { challenge: { id: "web-01", title: "BookHub", status: "squad", endpoints: [], flags: 0, flags_taken: 0 },
  facts: [], dead_ends: [], operators: [], room: [], links: [], artifacts: [],
  signals: [
    { id: "sig_d", kind: "vuln_lead", title: "sqli in the login form", payload: {}, at: 100, votes: { questions: 2, confirms: 1 } },
    { id: "sig_q", kind: "vuln_lead", title: "the token is predictable", payload: {}, at: 101, votes: { questions: 1, confirms: 0 } },
    { id: "sig_n", kind: "vuln_lead", title: "a lead nobody voted on", payload: {}, at: 102 },
  ] };
const root = node("div");
root.parentElement = node("main");
try { window.makeDetailPages(kitFor(state)).challenge(root); } catch (e) { console.log("the records cannot be drawn: " + (e.stack || e.message)); process.exit(1); }
const page = textsOf(root).join("\n");
for (const w of ["2 名干员质疑 · 1 名干员确认", "1 名干员质疑"]) {
  if (page.indexOf(w) < 0) { console.log("the page does not say how the operators voted:\\n" + page); process.exit(1); }
}
if (page.indexOf("0 名干员质疑") >= 0 || page.indexOf("没有干员投票") >= 0) { console.log("a lead nobody voted on says nothing of votes:\\n" + page); process.exit(1); }

// 2. The graph: the card of a doubted lead says it, and so does the side panel.
const doubted = { id: "signal:sig_d", kind: "signal", chal: "web-01", label: "sqli in the login form", t: 100, detail: { kind: "vuln_lead", voted: { questions: 2, confirms: 1 } } };
const plain = { id: "signal:sig_n", kind: "signal", chal: "web-01", label: "a lead nobody voted on", t: 102, detail: { kind: "vuln_lead" } };
const gstate = { graph: { nodes: [doubted, plain], edges: [], operators: [], challenges: [] } };
const panel = node("div");
const page2 = window.makeGraphPage(kitFor(gstate, { $: () => panel }));
if (String(page2.describe(doubted).sub).indexOf("2 名干员质疑") < 0) { console.log("the card of a doubted lead does not say so: " + page2.describe(doubted).sub); process.exit(1); }
if (String(page2.describe(plain).sub).indexOf("质疑") >= 0) { console.log("the card of a lead nobody voted on says nothing of votes: " + page2.describe(plain).sub); process.exit(1); }
panel.replaceChildren();
page2.show(doubted.id);
const panelText = textsOf(panel).join("\n");
if (panelText.indexOf("干员投票") < 0 || panelText.indexOf("2 名干员质疑") < 0 || panelText.indexOf("1 名干员确认") < 0) { console.log("the side panel does not say how the operators voted:\\n" + panelText); process.exit(1); }
panel.replaceChildren();
page2.show(plain.id);
if (textsOf(panel).join("\n").indexOf("干员投票") >= 0) { console.log("the side panel says nothing of votes for a lead nobody voted on"); process.exit(1); }
console.log("a lead says how the operators voted on it");
`

// TestALeadSaysHowTheOperatorsVotedOnIt draws the records and the graph of a
// challenge whose leads were voted on, and reads back what the page says.
func TestALeadSaysHowTheOperatorsVotedOnIt(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed: the page's scripts were not run")
	}
	if err := runPageScript(t, node, votesPageScript, "a lead says how the operators voted on it"); err != nil {
		t.Fatal(err)
	}
}
