package console

import (
	"bytes"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// A fact that says whether another operator's conclusion holds is drawn on the
// graph as a check, by the word the page's own table gives its kind, and the
// card says whose conclusion it checked when the graph names it.
const verificationCardScript = `
const fs = require("fs");
function node(tag) {
  return { tagName: String(tag).toUpperCase(), children: [], style: {}, dataset: {}, classList: { add() {}, remove() {}, toggle() {} },
    set textContent(v) { this.text = String(v); }, get textContent() { return this.text || ""; },
    appendChild(c) { this.children.push(c); return c; }, prepend(c) { this.children.unshift(c); return c; },
    append(...cs) { for (const c of cs) this.children.push(c); },
    replaceChildren() { this.children = []; }, remove() {}, setAttribute(k, v) { this[k] = v; }, getAttribute(k) { return this[k]; },
    addEventListener() {}, querySelectorAll() { return []; }, querySelector() { return null },
    set innerHTML(v) { throw new Error("innerHTML: text of a operator must go in as text, not as markup"); } };
}
for (const tag of ["div", "span", "a", "b", "i", "p", "svg", "path", "g", "text", "line", "circle"]) global[tag] = () => node(tag);
global.addEventListener = () => {};
global.window = global;
global.document = { createElement: (t) => node(t), createTextNode: (t) => node("#text"), querySelector: () => node("div"), querySelectorAll: () => [],
  documentElement: node("html"), addEventListener() {} };
global.location = { hash: "" }; global.navigator = {}; global.localStorage = { getItem: () => null, setItem() {} };
global.matchMedia = () => ({ matches: false, addEventListener() {} });
global.fetch = async () => ({ ok: false, status: 0, json: async () => ({}) });
// The page's own table of the words for the kinds of a fact, as it is on disk.
const app = fs.readFileSync("app.js", "utf8");
const kindLine = app.split("\n").find((l) => l.indexOf("const FACT_KIND = {") === 2);
const FACT_KIND = new Function("return (" + kindLine.slice("  const FACT_KIND = ".length).replace(/;$/, "") + ")")();
new Function(fs.readFileSync("graph.js", "utf8") + "\n//# sourceURL=graph.js")();
// A check another operator wrote of a conclusion: it rests on the fact it checked.
const check = { id: "fact:fact_v", kind: "fact", chal: "c1", label: "CONFIRMED: the login form can be injected", t: 20,
  detail: { kind: "verification", creator: "c1_exploit_plan2_1" } };
const claimed = { id: "fact:fact_9", kind: "fact", chal: "c1", label: "the login form can be injected", t: 19,
  detail: { kind: "vuln", creator: "c1_exploit_plan0_1" } };
const state = { graph: { nodes: [claimed, check], edges: [{ src: "fact:fact_9", dst: "fact:fact_v", kind: "based_on", label: "基于" }], operators: [], challenges: [] } };
const panel = node("div");
const el = (tag, cls, text) => { const e = node(tag); if (cls) e.className = cls; if (text != null) e.textContent = text; return e; };
const kit = new Proxy({ state, el, svgEl: (t) => node(t), FACT_KIND, $: () => panel }, { get: (t, key) => {
  if (key === "then") return undefined;
  if (key in t) return t[key];
  if (/^[A-Z_]+$/.test(String(key))) return new Proxy({}, { get: (_o, k) => (typeof k === "string" ? k : undefined) });
  return (...args) => node("span");
}, has: () => true });
const page = window.makeGraphPage(kit);
const textsOf = (n) => { const out = []; (function walk(x) { if (!x || typeof x !== "object") return; if (x.text) out.push(x.text); for (const c of x.children) walk(c); })(n); return out; };
const card = page.describe(check);
// The kind of a card is what names it: here the word of the page's table.
if (String(card.kind) !== "事实 · 核实") { console.log("the card of a check does not name it as one: " + card.kind); process.exit(1); }
if (String(page.describe(claimed).kind) !== "事实 · 漏洞") { console.log("a fact that is no check keeps its own kind: " + page.describe(claimed).kind); process.exit(1); }
panel.replaceChildren();
page.show(check.id);
const panelText = textsOf(panel).join("\n");
if (panelText.indexOf("核实") < 0) { console.log("the side panel of a check does not name it as one:\n" + panelText); process.exit(1); }
console.log("a check is named as one on its card and in its panel, as text");
`

// TestACheckIsNamedAsOneOnTheGraph draws the card and the side panel of a
// fact that checks another operator's conclusion, and reads back what they say.
func TestACheckIsNamedAsOneOnTheGraph(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed: the page's scripts were not run")
	}
	cmd := exec.Command(node, "-e", verificationCardScript)
	cmd.Dir = filepath.Join("web")
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Run(); err != nil {
		t.Fatalf("a check is not named as one on the graph:\n%s", strings.TrimSpace(out.String()))
	}
	if !strings.Contains(out.String(), "as one on its card") {
		t.Fatalf("the script ran but did not say the card was drawn:\n%s", out.String())
	}
}
