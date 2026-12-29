package console

import (
	"bytes"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The graph says on a lead's card how many operators were sent at it. The graph is
// drawn by a browser, and a name used and never defined leaves the page blank
// the moment the card is read, so the two places that say it are drawn here
// in Node and read back.
const graphTriesScript = `
const fs = require("fs");
function node(tag) {
  return {
    tagName: String(tag).toUpperCase(), children: [], style: {}, dataset: {}, attrs: {}, classList: { add() {}, remove() {}, toggle() {} },
    set textContent(v) { this.text = String(v); }, get textContent() { return this.text || ""; },
    appendChild(c) { this.children.push(c); return c; }, prepend(c) { this.children.unshift(c); return c; },
    append(...cs) { for (const c of cs) this.children.push(c); },
    replaceChildren() { this.children = []; }, remove() {}, setAttribute(k, v) { this.attrs[k] = v; }, getAttribute(k) { return this.attrs[k]; },
    addEventListener() {}, querySelectorAll() { return []; }, querySelector() { return null },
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
// A lead three operators were sent at: one is on it now, one came to nothing, and
// one got somewhere; and a lead nobody was sent at.
const tried = { id: "signal:sig_a", kind: "signal", chal: "c1", label: "sqli in /login", t: 12,
  detail: { kind: "vuln_lead", creator: "c1_scout_primary_1", tried: { tries: 3, open: 1, failed: 1, worked: true } } };
const fresh = { id: "signal:sig_b", kind: "signal", chal: "c1", label: "/admin", t: 13, detail: { kind: "attack_surface", creator: "c1_scout_primary_1" } };
const state = { graph: { nodes: [tried, fresh], edges: [], operators: [], challenges: [] } };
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

// What the card says.
const card = page.describe(tried);
const want = "试过 3 次，1 名在上面，1 次没成，有一条走通了";
const missing = [];
if (String(card.sub).indexOf(want) < 0) missing.push("the card's line: " + card.sub);
if (String(card.tip).indexOf(want) < 0) missing.push("the card's hover text: " + card.tip);
// A lead nobody was sent at says nothing of tries.
const untried = page.describe(fresh);
if (/试过/.test(String(untried.sub)) || /试过/.test(String(untried.tip))) missing.push("a lead nobody was sent at: " + untried.sub + " / " + untried.tip);
// What the side panel says when the card is opened.
panel.replaceChildren();
page.show(tried.id);
const panelText = textsOf(panel).join("\n");
if (panelText.indexOf("被试过") < 0 || panelText.indexOf(want) < 0) missing.push("the side panel:\n" + panelText);
if (missing.length) { console.log(missing.join("\n")); process.exit(1); }
console.log("the tries of a lead are on its card and in its panel, as text");
`

// TestTheGraphCardOfALeadSaysHowItWasTried draws a lead's card and its side
// panel with the counts of its attempts, and reads back what they say.
func TestTheGraphCardOfALeadSaysHowItWasTried(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed: the page's scripts were not run")
	}
	cmd := exec.Command(node, "-e", graphTriesScript)
	cmd.Dir = filepath.Join("web")
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Run(); err != nil {
		t.Fatalf("the tries of a lead are not said on its card:\n%s", strings.TrimSpace(out.String()))
	}
	if !strings.Contains(out.String(), "as text") {
		t.Fatalf("the script ran but did not say the card was drawn:\n%s", out.String())
	}
}
