package console

import (
	"bytes"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The page's scripts are run by a browser, not by Go, and a syntax check
// does not see a name that is used and never defined: the page loads without
// an error and is blank the moment the name is read. These tests run each
// script in Node, in the smallest stand-in for a browser page, so that such a
// name fails here and not on the operator's screen.

// pageScript is run by Node with the web directory as its working directory.
// It loads each file the page loads, in the page's order, then calls every
// factory the files define and every function the factories return.
//
// The stand-ins for the page are as small as the loading needs: an element
// that accepts children, classes and text. A function that needs a real
// layout answers nothing here; what is tried is whether a name is defined.
const pageScript = `
const fs = require("fs");
(async () => {
function node(tag) {
  return {
    tagName: String(tag).toUpperCase(), children: [], style: {}, dataset: {}, classList: { add() {}, remove() {}, toggle() {} },
    set textContent(v) { this.text = String(v); }, get textContent() { return this.text || "" },
    appendChild(c) { this.children.push(c); return c; }, prepend(c) { this.children.unshift(c); return c; },
    append(...cs) { for (const c of cs) this.children.push(c); },
    replaceChildren() { this.children = []; }, remove() {}, setAttribute(k, v) { this[k] = v; }, getAttribute(k) { return this[k]; },
    addEventListener() {}, querySelectorAll() { return []; }, querySelector() { return null; },
    set innerHTML(v) { throw new Error("innerHTML: text of a target must go in as text, not as markup"); },
  };
}
const failures = [];
const made = [];
for (const tag of ["div", "span", "a", "b", "i", "p", "h1", "h2", "h3", "svg", "path", "circle", "rect", "line", "g", "text",
  "button", "input", "select", "option", "textarea", "dl", "dt", "dd", "table", "thead", "tbody", "tr", "th", "td", "label"]) {
  global[tag] = () => node(tag);
}
global.addEventListener = () => {};
global.window = global;
global.document = {
  createElement: (t) => node(t), createElementNS: (_ns, t) => node(t),
  createTextNode: (t) => node("#text"), querySelector: () => node("div"), querySelectorAll: () => [],
  documentElement: node("html"), addEventListener() {},
};
global.location = { hash: "" };
global.navigator = {};
global.localStorage = { getItem: () => null, setItem() {} };
global.matchMedia = () => ({ matches: false, addEventListener() {} });
global.fetch = async () => ({ ok: false, status: 0, json: async () => ({}) });

// Every name a file defines on window is a factory: it takes the shared
// kit and answers the page's drawing functions.
const factories = [];
const before = new Set(Object.getOwnPropertyNames(global));
// app.js, the shell, is not loaded: it wires the page to its elements and
// polls the engine from the moment it loads, so it never comes to an end
// here. What it hands the factories is the kit below.
for (const file of ["pages.js", "graph.js", "detail.js", "range.js", "telemetry.js", "models.js", "chat.js", "mask.js", "egress.js"]) {
  try {
    new Function(fs.readFileSync(file, "utf8") + "\n//# sourceURL=" + file)();
  } catch (e) {
    failures.push(file + " does not load: " + e.message);
    continue;
  }
  for (const name of Object.getOwnPropertyNames(global)) {
    if (!before.has(name) && typeof global[name] === "function" && /^make/.test(name) && !factories.includes(name)) factories.push(name);
  }
}
// The shared kit is what app.js hands the factories: the tools and the
// tables of names, by the keys the factories read.
const shared = {};
const kit = new Proxy(shared, { get: (t, key) => {
  if (key === "then") return undefined;
  if (key in t) return t[key];
  // A tool of the kit answers an element for whatever it is asked, and its
  // tables of names answer the name they are asked about.
  if (/^[A-Z_]+$/.test(String(key))) return new Proxy({}, { get: (_o, k) => (typeof k === "string" ? k : undefined) });
  return (...args) => node("span");
}, has: () => true, set: (t, key, value) => { t[key] = value; return true; } });
// Every list the page reads is there, empty, as the engine sends it: a page
// reads length and filter on each before it looks at what is in it.
const emptyState = () => ({ view: "overview", challenge: null, room: "global", tab: "graph", overview: null, range: null,
  challenges: [], detail: null, graph: { nodes: [], edges: [], operators: [], challenges: [] }, roomData: { channel: "global", messages: [] },
  rooms: [], logs: [], help: [], runs: [], runID: "all", telemetry: null, allowlist: [], models: [], modelsCanControl: false,
  chatAvailable: true, chatCanLaunch: true, chatReason: "", chatSessions: [], chatSessionID: "", chatDetail: null,
  maskConfig: null, maskCatalog: null, maskHits: [],
  egressAvailable: true, egressActive: null, egressServers: [], egressProfiles: [], egressCommandLists: [],
  translations: {}, chatLang: "en", busy: false });
kit.state = emptyState();
// The factories are built once and answer their real functions, and each
// is handed the others' real ones: a page calls the range card and the graph
// through them, and a name that is missing is missing in that call.
// The range card and the graph are built first, and what they answer is put
// on the kit before the pages that draw are built: the pages take it from
// the kit when they are built, as they do in the page's shell.
const built = {};
const order = ["makeRangePage", "makeGraphPage", ...factories.filter((n) => n !== "makeRangePage" && n !== "makeGraphPage")];
for (const name of order) {
  try { built[name] = global[name](kit); } catch (e) { failures.push(name + " cannot be built: " + e.message); }
  // What a factory answers is on the kit before the next one is built.
  if (name === "makeRangePage") shared.rangePage = built.makeRangePage || {};
  if (name === "makeGraphPage") shared.graphPage = built.makeGraphPage || {};
}
for (const name of factories) {
  const pages = built[name];
  if (!pages || typeof pages !== "object") { failures.push(name + " answers nothing to draw with"); continue; }
  for (const [fn, draw] of Object.entries(pages)) {
    if (typeof draw !== "function") continue;
    // Each drawing function is asked to draw an empty page and a page with
    // something in it: both are read on every poll, and one of the two is
    // what the operator sees first.
    for (const filled of [false, true]) {
      // The same state object throughout: the factories took a reference to
      // it when they were built, and read its fields when they draw.
      Object.assign(kit.state, emptyState());
      kit.state.overview = filled ? { mode: "tsecbench", now: 100, started: 0, challenges: 7, challenges_solved: 2, operators_active: 1,
        operators_done: 3, tokens: 10, tokens_by_tier: {}, commander: "running", help_open: 0, rooms: {}, by_status: {}, by_track: {} } : null;
      kit.state.range = filled ? { name: "tsecbench", lifecycle: true, challenges: 7, completed: 2, flags: 9, flags_taken: 4, slots: 3,
        started: 2, waiting: 1, targets: [{ id: "c1", title: "t", state: "available", addresses: ["http://127.0.0.1:1/"] },
          { id: "c2", title: "t", state: "waiting", addresses: [] }], deadline_sec: 21600, ends_at: 1900000000, seconds_left: 500, hints: "last_resort" } : null;
      kit.state.challenges = filled ? [{ id: "c1", title: "t", status: "squad", track: "web", difficulty: "easy", points: 100,
        endpoints: ["http://127.0.0.1:1/"], active_sec: 60, solved: false, flags: 3, flags_taken: 1, range_state: "waiting" }] : [];
      // The range card is drawn by the overview of a page whose range
      // starts targets; with no range there is nothing for it to draw.
      if (fn === "rangeCard" && !filled) continue;
      // A drawing function that never returns is a page that never paints.
      const alarm = setTimeout(() => { console.log("HANGS: " + name + "." + fn + (filled ? " (with data)" : " (empty)")); process.exit(3); }, 4000);
      try {
        const root = node("div");
        // What the page hands each function: the pages a root element, the
        // range card the overview and the range, the settings the list and
        // the row writer, and the graph its element and a node of the graph.
        const nodeOfGraph = { id: "n1", kind: "target", label: "t", detail: "{}" };
        const args = { rangeCard: [kit.state.overview, kit.state.range], intoSettings: [node("dl"), () => {}],
          render: [node("svg"), { id: "c1", nodes: [], edges: [], operators: [], challenges: [] }],
          layout: [{ id: "c1", nodes: [], edges: [], operators: [], challenges: [] }], describe: [nodeOfGraph], show: ["n1"],
          // A graph with nothing in it: no card, no Flag and no operator to open.
          reopen: ["c1"] }[fn] || [root];
        const out = draw(...args);
        if (out && typeof out.then === "function") await out;
        clearTimeout(alarm);
      } catch (e) {
        clearTimeout(alarm);
        const where = String(e.stack || e.message);
        if (/is not defined|Cannot read propert|is not a function/.test(where)) failures.push(name + "." + fn + (filled ? " (with data): " : " (empty): ") + e.message);
      }
    }
  }
}
if (failures.length) { console.log(failures.join("\n")); process.exit(1); }
console.log("factories " + factories.length + " loaded and drew");
})().catch((e) => { console.log("the stand-in for the page failed: " + (e.stack || e.message)); process.exit(2); });
`

// TestThePageScriptsLoadAndDraw runs the page's scripts in Node.
func TestThePageScriptsLoadAndDraw(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed: the page's scripts were not run")
	}
	cmd := exec.Command(node, "-e", pageScript)
	cmd.Dir = filepath.Join("web")
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Run(); err != nil {
		t.Fatalf("the page's scripts do not run:\n%s", strings.TrimSpace(out.String()))
	}
	if !strings.Contains(out.String(), "factories ") {
		t.Fatalf("the page's scripts ran but said nothing of what they drew:\n%s", out.String())
	}
	t.Log(strings.TrimSpace(out.String()))
}
