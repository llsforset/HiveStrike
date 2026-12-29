package console

import (
	"os/exec"
	"testing"
)

// A bounty is a lead with the role that could prove it. The page of the
// challenge says of such a lead that it is a bounty and what role it takes,
// where other leads say only that they are free; the graph card and its side
// panel say the same.
const bountyPageScript = `
const fs = require("fs");
function node(tag) {
  return {
    tagName: String(tag).toUpperCase(), children: [], style: {}, dataset: {}, classList: { add() {}, remove() {}, toggle() {} },
    set textContent(v) { this.text = String(v); }, get textContent() { return this.text || ""; },
    appendChild(c) { this.children.push(c); return c; }, prepend(c) { this.children.unshift(c); return c; },
    append(...cs) { for (const c of cs) this.children.push(c); },
    replaceChildren() { this.children = []; }, remove() {}, setAttribute(k, v) { this[k] = v; }, getAttribute(k) { return this[k]; },
    addEventListener() {}, querySelectorAll() { return []; }, querySelector() { return null },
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
// The page's own tables of words, as they are on disk.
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

// 1. The records of the challenge: a bounty says what role it takes; a plain
//    lead says that it is free, as before.
const state = { view: "challenge", challenge: "web-01", room: "web-01", tab: "records", busy: false,
  graph: { nodes: [], edges: [], operators: [], challenges: [] }, overview: { switches: {} } };
state.detail = { challenge: { id: "web-01", title: "BookHub", status: "squad", endpoints: [], flags: 0, flags_taken: 0 },
  facts: [], dead_ends: [], operators: [], room: [], links: [], artifacts: [],
  // The detail as the engine sends it: a bounty that names a role of the
  // squad carries its name in takes; one that names no role the squad has
  // carries none.
  signals: [
    { id: "sig_b", kind: "bounty", title: "the shipped binary trusts a header length field", payload: { role: "neuro_sym" }, takes: "neuro_sym", at: 100 },
    { id: "sig_p", kind: "vuln_lead", title: "sqli in the login form", payload: { role: "exploit" }, at: 101 },
    { id: "sig_n", kind: "bounty", title: "something is off about the reset token", payload: { role: "wizard" }, at: 102 },
  ] };
const root = node("div");
root.parentElement = node("main");
try { window.makeDetailPages(kitFor(state)).challenge(root); } catch (e) { console.log("the records cannot be drawn: " + (e.stack || e.message)); process.exit(1); }
const page = textsOf(root).join("\n");
const roleWord = ROLE.neuro_sym;
if (page.indexOf("悬赏 · 需要" + roleWord) < 0) { console.log("a bounty does not say what role it takes:\n" + page); process.exit(1); }
if (page.indexOf("悬赏 · 没有写需要哪种干员") < 0) { console.log("a bounty that names no role of the squad says so:\n" + page); process.exit(1); }
// A plain lead says it is free and takes no role, even when its payload holds a role's name: the page reads takes, not what a operator wrote.
const plainAt = page.indexOf("sqli in the login form");
if (plainAt < 0 || page.slice(plainAt, plainAt + 80).indexOf("空闲") < 0 || page.indexOf("悬赏 · 需要尖兵") >= 0) { console.log("a plain lead is not drawn as a bounty:\n" + page); process.exit(1); }
if (page.indexOf("无人认领") < 0) { console.log("a bounty that nobody works on says so:\n" + page); process.exit(1); }

// 2. The graph: the card of a bounty names it and the role, and so does the
//    side panel.
const bounty = { id: "signal:sig_b", kind: "signal", chal: "web-01", label: "the shipped binary trusts a header length field", t: 100,
  detail: { kind: "bounty", creator: "web-01_scout_1", takes: "neuro_sym" } };
const plain = { id: "signal:sig_p", kind: "signal", chal: "web-01", label: "sqli in the login form", t: 101, detail: { kind: "vuln_lead", takes: "" } };
const gstate = { graph: { nodes: [bounty, plain], edges: [], operators: [], challenges: [] } };
const panel = node("div");
const page2 = window.makeGraphPage(kitFor(gstate, { $: () => panel }));
if (String(page2.describe(bounty).kind) !== "线索 · 悬赏") { console.log("the card of a bounty does not name it as one: " + page2.describe(bounty).kind); process.exit(1); }
if (String(page2.describe(plain).kind) !== "线索 · 漏洞线索") { console.log("a plain lead keeps its own kind: " + page2.describe(plain).kind); process.exit(1); }
if (String(page2.describe(bounty).sub).indexOf("需要" + roleWord) !== 0) { console.log("the card of a bounty says first what role it takes: " + page2.describe(bounty).sub); process.exit(1); }
if (String(page2.describe(plain).sub).indexOf("需要") >= 0) { console.log("the card of a plain lead takes no role: " + page2.describe(plain).sub); process.exit(1); }
panel.replaceChildren();
page2.show(bounty.id);
const panelText = textsOf(panel).join("\n");
if (panelText.indexOf("悬赏") < 0 || panelText.indexOf(roleWord) < 0) { console.log("the side panel does not say what the bounty takes:\n" + panelText); process.exit(1); }
console.log("a bounty says what role it takes");
`

// TestABountySaysWhatRoleItTakes draws the records and the graph of a
// challenge that holds a bounty, and reads back what the page says of it.
func TestABountySaysWhatRoleItTakes(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed: the page's scripts were not run")
	}
	if err := runPageScript(t, node, bountyPageScript, "a bounty says what role it takes"); err != nil {
		t.Fatal(err)
	}
}
