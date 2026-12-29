package console

import (
	"os/exec"
	"testing"
)

// The plan of a challenge shows the relations between the records of its
// board. A relation that starts or ends at a message of the room used to be
// named by the id inside the engine (msg_…); the page now names it by the
// first words of the message, as the graph does, and the id stays out of it.
const linkNamesScript = `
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
    set innerHTML(v) { throw new Error("innerHTML: text goes in as text, not as markup"); },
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
// A room with a note that rests on a lead, and a reply to the note.
const state = { view: "challenge", challenge: "web-01", room: "web-01", tab: "plan", busy: false,
  graph: { nodes: [], edges: [], operators: [], challenges: [] }, overview: { switches: {} } };
const detail = { challenge: { id: "web-01", title: "BookHub", status: "squad", endpoints: [], flags: 0, flags_taken: 0 },
  facts: [], signals: [{ id: "sig_1", kind: "vuln_lead", title: "the login form can be injected" }], dead_ends: [], operators: [],
  room: [
    { id: "msg_note1", ref: "web-01#1", author: "web-01_exploit_plan0_1", role: "exploit", kind: "note", body: "the upload takes a web shell, but the folder does not run it", based_on: [{ kind: "signal", id: "sig_1" }] },
    { id: "msg_reply1", ref: "web-01#2", author: "web-01_pivot_plan2_1", role: "pivot", kind: "reply", body: "that is wrong: the folder does run it, I just did", reply_to: "msg_note1" },
  ],
  links: [
    { src_kind: "signal", src_id: "sig_1", dst_kind: "chat", dst_id: "msg_note1", kind: "based_on" },
    { src_kind: "chat", src_id: "msg_reply1", dst_kind: "chat", dst_id: "msg_note1", kind: "replies" },
  ],
  artifacts: [], plan: { id: "plan_1", source: "rule", at: 100, rationale: "work the board", roles: [] } };
state.detail = detail;
const el = (tag, cls, text) => { const e = node(tag); if (cls) e.className = cls; if (text != null) e.textContent = text; return e; };
const svgEl = (tag) => node(tag);
// flat is the one of app.js: a text put on one line and cut to its length.
const flat = (text, max) => {
  const bare = String(text == null ? "" : text)
    .replace(/<\/?untrusted_output[^>]*>/g, " ")
    .replace(/\[exit_code: ?-?\d+\]/g, " ");
  const s = bare.replace(/<[^>]*>/g, " ").replace(/\s+/g, " ").trim();
  return s.length > max ? s.slice(0, max - 1) + "…" : s;
};
const kit = new Proxy({ state, el, svgEl, flat }, { get: (t, key) => {
  if (key === "then") return undefined;
  if (key in t) return t[key];
  if (/^[A-Z_]+$/.test(String(key))) return new Proxy({}, { get: (_o, k) => (typeof k === "string" ? k : undefined) });
  return (...args) => node("span");
}, has: () => true });
const pages = window.makeDetailPages(kit);
const root = node("div");
root.parentElement = node("main");
let out;
try { out = pages.challenge(root); } catch (e) { console.log("the page of one challenge cannot be drawn: " + (e.stack || e.message)); process.exit(1); }
const texts = [];
(function walk(n) { if (!n || typeof n !== "object") return; if (n.text) texts.push(n.text); for (const c of n.children) walk(c); })(root);
const page = texts.join("\n");
const missing = [];
// A relation is named by what the records say. A message is named by the
// first words of its body. A message whose id is not in the room is named by
// its id: there is nothing else to call it.
for (const w of ["the upload takes a web shell, but the folder does not run it", "that is wrong: the folder does run it, I just did"]) {
  if (page.indexOf(w) < 0) missing.push("a message is named by its words, not by its id: " + w);
}
if (missing.length) { console.log("not on the page: " + missing.join("; ") + "\nthe page:\n" + page.slice(0, 600)); process.exit(1); }
if (page.indexOf("msg_note1") >= 0) { console.log("the id of a message is on the page:\n" + page.slice(0, 600)); process.exit(1); }
console.log("a message in the relations of a plan is named by its words");
`

// TestAMessageInTheRelationsOfAPlanIsNamedByItsWords draws the plan of one
// challenge whose room holds two messages that other records rest on, and
// reads that the table names them by what they say.
func TestAMessageInTheRelationsOfAPlanIsNamedByItsWords(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed: the page's scripts were not run")
	}
	if err := runPageScript(t, node, linkNamesScript, "named by its words"); err != nil {
		t.Fatal(err)
	}
}
