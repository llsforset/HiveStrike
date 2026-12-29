package console

import (
	"bytes"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// A card a reader opened stays open in the side panel when the graph is
// drawn again: the page refreshes its data every few seconds, and on a solved
// challenge the panel used to jump back to the Flag each time, whatever card
// the reader had clicked.
const graphReopenScript = `
const fs = require("fs");
function node(tag) {
  return {
    tagName: String(tag).toUpperCase(), children: [], style: {}, dataset: {}, attrs: {}, classList: { add() {}, remove() {}, toggle() {} },
    set textContent(v) { this.text = String(v); }, get textContent() { return this.text || ""; },
    appendChild(c) { this.children.push(c); return c; }, prepend(c) { this.children.unshift(c); return c; },
    append(...cs) { for (const c of cs) this.children.push(c); },
    replaceChildren() { this.children = []; }, remove() {}, setAttribute(k, v) { this.attrs[k] = v; }, getAttribute(k) { return this.attrs[k]; },
    addEventListener() {}, querySelectorAll() { return []; }, querySelector() { return null; },
    get firstChild() { return this.children[0] || null; },
    set innerHTML(v) { throw new Error("innerHTML: text goes in as text, not as markup"); },
  };
}
for (const tag of ["div", "span", "a", "b", "i", "p", "h1", "h2", "h3", "svg", "path", "circle", "rect", "line", "g", "text",
  "button", "input", "select", "option", "table", "thead", "tbody", "tr", "th", "td", "label"]) {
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
new Function(fs.readFileSync("graph.js", "utf8") + "\n//# sourceURL=graph.js")();
// A solved challenge: a operator, a lead and the Flag.
const operator = { id: "operator:c1_exploit_plan0_1", kind: "operator", chal: "c1", label: "c1_exploit_plan0_1", t: 5, detail: { role: "exploit" } };
const lead = { id: "signal:sig_a", kind: "signal", chal: "c1", label: "sqli in /login", t: 12, detail: { kind: "vuln_lead", creator: "c1_scout_primary_1" } };
const flag = { id: "flag:c1", kind: "flag", chal: "c1", label: "Flag", t: 400, detail: { artifact: "art_1" } };
const other = { id: "signal:sig_b", kind: "signal", chal: "c2", label: "another challenge's lead", t: 12, detail: { kind: "vuln_lead" } };
const state = { graph: { nodes: [operator, lead, flag, other], edges: [], operators: [], challenges: [] } };
const panel = node("div");
const el = (tag, cls, text) => { const e = node(tag); if (cls) e.className = cls; if (text != null) e.textContent = text; return e; };
const kit = new Proxy({ state, el, svgEl: (t) => node(t), $: () => panel }, { get: (t, key) => {
  if (key === "then") return undefined;
  if (key in t) return t[key];
  if (/^[A-Z_]+$/.test(String(key))) return new Proxy({}, { get: (_o, k) => (typeof k === "string" ? k : undefined) });
  return (...args) => node("span");
}, has: () => true });
const page = window.makeGraphPage(kit);
const textsOf = (n) => { const out = []; (function walk(x) { if (!x || typeof x !== "object") return; if (x.text) out.push(x.text); for (const c of x.children) walk(c); })(n); return out; };
const shown = () => textsOf(panel).join("\n");

const missing = [];
// Drawn the first time: the Flag closes the story.
page.reopen("c1");
if (shown().indexOf("Flag") < 0 || shown().indexOf("sqli in /login") >= 0) missing.push("drawn the first time the panel shows the Flag:\n" + shown());
// The reader opens the lead; the data refreshes and the graph is drawn again.
page.show(lead.id, true);
page.reopen("c1");
if (shown().indexOf("sqli in /login") < 0) missing.push("after the reader opened the lead and the graph was drawn again, the panel still shows it:\n" + shown());
// The card that was opened is gone from the graph (the challenge was changed): the Flag is shown again.
state.graph.nodes = [operator, flag, other];
page.reopen("c1");
if (shown().indexOf("Flag") < 0 || shown().indexOf("sqli in /login") >= 0) missing.push("when the opened card is gone the panel goes back to the Flag:\n" + shown());
// An unsolved challenge: nothing was opened, the first operator is shown.
page.reopen("c2");
if (shown().indexOf("c1_exploit_plan0_1") >= 0) missing.push("a card of another challenge is not opened for this one:\n" + shown());
if (missing.length) { console.log(missing.join("\n\n")); process.exit(1); }
console.log("the card a reader opened stays open while the graph is drawn again, as text");
`

// TestACardAReaderOpenedStaysOpenAfterTheGraphIsDrawnAgain opens a card of a
// solved challenge in the side panel, has the graph drawn again, and reads
// that the card is still the one shown.
func TestACardAReaderOpenedStaysOpenAfterTheGraphIsDrawnAgain(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed: the page's scripts were not run")
	}
	cmd := exec.Command(node, "-e", graphReopenScript)
	cmd.Dir = filepath.Join("web")
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Run(); err != nil {
		t.Fatalf("the side panel does not keep the card that was opened:\n%s", strings.TrimSpace(out.String()))
	}
	if !strings.Contains(out.String(), "as text") {
		t.Fatalf("the script ran but did not say the panel was drawn:\n%s", out.String())
	}
}
