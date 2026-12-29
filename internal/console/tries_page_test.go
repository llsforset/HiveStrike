package console

import (
	"bytes"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// A page script is run by a browser, and a syntax check does not see a name
// that is used and never defined: the page is blank the moment the name is
// read. TestThePageScriptsLoadAndDraw draws every page empty and with data,
// but its data holds no lead that was tried, so the line that says how a lead
// was tried is never drawn there. This draws it with such a lead.
const triesPageScript = `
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
const state = { view: "challenge", challenge: "web-01", room: "web-01", tab: "records", busy: false, graph: { nodes: [], edges: [], operators: [], challenges: [] } };
// What the engine sends about a lead that was tried: two operators on it, one
// still working, one way that failed, and what the last operator said.
const tried = { id: "sig_a", kind: "vuln_lead", title: "sqli in /login", payload: {}, weight: 3, resolved: false, creator: "scout", at: 100,
  held_by: "web-01_exploit_1", tries: { tries: 2, open: 1, failed: 1, worked: false, failed_ways: ["union injection"], last_said: "the WAF blocks it" } };
const fresh = { id: "sig_b", kind: "attack_surface", title: "/admin", payload: {}, weight: 2, resolved: false, creator: "scout", at: 101 };
const worked = { id: "sig_c", kind: "vuln_lead", title: "the upload form", payload: {}, weight: 1, resolved: true, creator: "scout", at: 99,
  tries: { tries: 3, open: 0, failed: 2, worked: true, failed_ways: ["a web shell", "a large upload"], last_said: "" } };
const detail = { challenge: { id: "web-01", title: "BookHub", status: "squad", endpoints: [], flags: 0, flags_taken: 0 },
  facts: [], signals: [tried, fresh, worked], dead_ends: [], operators: [], room: [], links: [], artifacts: [] };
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
const want = ["试过 2 次", "1 名在上面", "失败过的做法：union injection", "上一名干员说：the WAF blocks it", "有一条走通了", "失败过的做法：a web shell；a large upload"];
const missing = want.filter((w) => page.indexOf(w) < 0);
if (missing.length) { console.log("not on the page: " + missing.join(" | ") + "\nthe page:\n" + page); process.exit(1); }
// A lead that was never tried carries no line of tries: nothing is said of
// tries between its title and the title of the lead drawn after it.
const from = page.indexOf("\n/admin\n");
const till = page.indexOf("sqli in /login", from);
const between = page.slice(from, till < 0 ? undefined : till);
if (/试过 /.test(between)) { console.log("a lead that was never tried says how it was tried:\n" + between); process.exit(1); }
console.log("the tries of a lead are drawn as text");
`

// TestTheTriesOfALeadAreDrawnAsText draws the records of one challenge with a
// lead that was tried, and reads back what the page holds: the line that says
// how it was tried is there, it is text, and a lead never tried says nothing.
func TestTheTriesOfALeadAreDrawnAsText(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed: the page's scripts were not run")
	}
	cmd := exec.Command(node, "-e", triesPageScript)
	cmd.Dir = filepath.Join("web")
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Run(); err != nil {
		t.Fatalf("the line of a lead's tries is not drawn:\n%s", strings.TrimSpace(out.String()))
	}
	if !strings.Contains(out.String(), "drawn as text") {
		t.Fatalf("the script ran but did not say the line was drawn:\n%s", out.String())
	}
}
