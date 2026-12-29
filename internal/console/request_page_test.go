package console

import (
	"os/exec"
	"testing"
)

// A operator's request for another operator is a line of the room. The page tells it
// apart from a request for help and names the role asked for.
const requestPageScript = `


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
const state = { view: "challenge", challenge: "web-01", room: "web-01", tab: "room", busy: false, graph: { nodes: [], edges: [], operators: [], challenges: [] } };
// A room with a operator's request for another operator, the commander's answer to it, and
// an ordinary request for help.
const detail = { challenge: { id: "web-01", title: "BookHub", status: "squad", endpoints: [], flags: 0, flags_taken: 0 },
  facts: [], signals: [], dead_ends: [], operators: [], links: [], artifacts: [], plan: null,
  room: [
    { author: "web-01_exploit_1", role: "exploit", kind: "help", body: "OPERATOR REQUEST (pivot): a credential for the internal host was found", at: 100, reply_to: "" },
    { author: "commander", kind: "reply", body: "A pivot operator is sent with this plan.", at: 101, reply_to: "msg_1" },
    { author: "web-01_exploit_2", role: "exploit", kind: "help", body: "how do I get past the WAF?", at: 102, reply_to: "" },
  ] };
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
// A request for a operator is told apart from a request for help, and says which role.
for (const w of ["增援 · pivot", "OPERATOR REQUEST (pivot): a credential for the internal host was found", "A pivot operator is sent with this plan."]) {
  if (page.indexOf(w) < 0) { console.log("not on the page: " + w + "\nthe page:\n" + page); process.exit(1); }
}
// Only the one request for a operator is marked as one. The ordinary request for
// help keeps the label the page always gave it: the word of its kind, which
// this stand-in of the page's word tables hands back as the kind's own name.
const asked = page.split("增援 · ").length - 1;
const helpAt = page.indexOf("how do I get past the WAF?");
const helpHead = page.slice(Math.max(0, helpAt - 40), helpAt);
if (asked !== 1 || helpAt < 0 || helpHead.indexOf("\nhelp\n") < 0) {
  console.log("one request for a operator and one for help, each marked as what it is (增援 " + asked + " times):\n" + page); process.exit(1);
}
console.log("a request for a operator is drawn as text, apart from a request for help");
`

// TestARequestForAOperatorIsDrawnApartFromARequestForHelp draws the room of one
// challenge with both kinds of request, and reads back what the page holds.
func TestARequestForAOperatorIsDrawnApartFromARequestForHelp(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed: the page's scripts were not run")
	}
	if err := runPageScript(t, node, requestPageScript, "apart from a request for help"); err != nil {
		t.Fatal(err)
	}
}
