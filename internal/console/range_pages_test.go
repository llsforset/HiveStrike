package console

import (
	"bytes"
	"encoding/json"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The overview and the settings page, drawn with a range's reading: a
// penetration test has no lifecycle, and it must be spoken of on both pages
// all the same. The range card was drawn only for a range with a lifecycle,
// so on a real penetration test nothing of the range was shown anywhere,
// while the card itself, drawn on its own, said what it should.

// rangePagesScript draws the two pages for each reading it is given and
// prints the words of each that speak of a range.
const rangePagesScript = `// Draws the overview and the settings page with a range's reading and prints
// whether the range is spoken of on each.
const fs = require("fs");
function node(tag) {
  return { tagName: String(tag).toUpperCase(), children: [], classes: [], text: "", hidden: false, dataset: {}, style: {},
    set textContent(v) { this.text = String(v); this.children = []; }, get textContent() { return this.text + this.children.map((c) => c.textContent).join(""); },
    appendChild(c) { this.children.push(c); return c; }, append(...cs) { for (const c of cs) this.children.push(c); },
    replaceChildren(...cs) { this.children = cs; }, prepend(c) { this.children.unshift(c); }, remove() {},
    setAttribute(k, v) { this[k] = v; }, getAttribute(k) { return this[k]; }, addEventListener() {}, classList: { add() {}, remove() {}, toggle() {} } };
}
global.document = { createElement: (t) => node(t), createElementNS: (_ns, t) => node(t), createTextNode: (t) => { const n = node("#text"); n.text = String(t); return n; } };
global.document.documentElement = node("html");
global.window = global;
global.location = { hash: "" };
global.setTimeout = (fn) => 0; global.clearTimeout = () => {};
const stored = {};
global.localStorage = { getItem: (k) => stored[k] ?? null, setItem(k, v) { stored[k] = String(v); } };
global.matchMedia = () => ({ matches: false, addEventListener() {} });
global.requestAnimationFrame = () => 0;
const state = {};
const kit = { state, el: (tag, cls, text, sub) => { const n = node(tag); if (cls) n.classes.push(...String(cls).split(" ")); if (text !== undefined && text !== null) n.text = String(text); return n; },
  svgEl: (t) => node(t), num: (n) => String(n), compact: (n) => String(n), clock: () => "00:00", howLong: () => "1m", flat: (t) => String(t || ""), command: (a) => String(a),
  getJSON: async () => ({}), postJSON: async () => ({}), go() {}, schedule() {}, paint() {}, toast() {} };
for (const name of ["ROLE", "TIER", "STATUS", "DIFF", "TRACK", "FACT_KIND", "SIG_KIND", "NODE", "EDGE", "MSG_KIND", "OUTCOME", "HELP"]) kit[name] = new Proxy({}, { get: (_o, k) => (typeof k === "string" ? k : undefined) });
for (const f of ["range.js", "pages.js"]) new Function(fs.readFileSync(f, "utf8") + "\n//# sourceURL=" + f)();
kit.rangePage = window.makeRangePage(kit);
const base = window.makeBasePages(kit);
const views = JSON.parse(process.argv[1]);
const out = {};
for (const [name, v] of Object.entries(views)) {
  state.overview = { mode: v.mode, now: 100, started: 0, challenges: v.challenges, challenges_solved: v.completed, operators_active: 0, operators_done: 0, tokens: 0, tokens_by_tier: { reason: 0, code: 0, fast: 0 },
    commander: "running", help_open: 0, rooms: {}, by_status: {}, by_track: {}, can_control: false, switches: {} };
  state.range = v;
  state.challenges = [];
  const root = node("div"); base.overview(root);
  // The settings page takes only its root; its rows are the dt and dd of the list it draws.
  const settingsRoot = node("div"); base.settings(settingsRoot);
  // Each name (dt) is followed by its value (dd).
  const flat = (function all(n) { return n.children.length ? n.children.flatMap(all) : (n.text ? [n.tagName + ":" + n.text] : []); })(settingsRoot);
  const rows = []; for (let i = 0; i < flat.length; i++) { if (flat[i].startsWith("DT:")) rows.push(flat[i].slice(3) + " | " + (flat[i + 1] || "").replace(/^DD:/, "")); }
  const words = (n) => (n.text ? [n.text] : []).concat(n.children.flatMap(words));
  // The nodes of the overview that hold the range card.
  const cards = (n) => n.children.flatMap((c) => (/range-card/.test(String(c.classes)) ? [c] : cards(c)));
  out[name] = { overview: words(root).filter((w) => /对阵|靶场|渗透|目标|禁止|Flag|提示|时限|排队|槽位|扣分|提交/.test(w)).map((w) => w.slice(0, 60)), settings: rows.filter((w) => /靶场|目标|禁止|Flag|提示|时限|排队|槽位|扣分|提交/.test(w)) };
}
console.log(JSON.stringify(out, null, 1));
`

// pageWords is what one page said of a range.
type pageWords struct {
	Overview []string `json:"overview"`
	Settings []string `json:"settings"`
}

// wordsOfRange draws the overview and the settings page for each reading.
func wordsOfRange(t *testing.T, readings map[string]RangeView) map[string]pageWords {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed: the pages were not run")
	}
	raw, err := json.Marshal(readings)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(node, "-e", rangePagesScript, string(raw))
	cmd.Dir = filepath.Join("web")
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Run(); err != nil {
		t.Fatalf("the pages do not draw:\n%s", strings.TrimSpace(out.String()))
	}
	var words map[string]pageWords
	if err := json.Unmarshal(bytes.TrimSpace(out.Bytes()), &words); err != nil {
		t.Fatalf("the pages said nothing it can be read from:\n%s", strings.TrimSpace(out.String()))
	}
	return words
}

func says(words []string, want string) bool {
	for _, w := range words {
		if strings.Contains(w, want) {
			return true
		}
	}
	return false
}

// A penetration test has no lifecycle, and the overview and the settings page
// speak of it: what is forbidden, and that a target is done by its goals.
func TestTheOverviewAndTheSettingsSpeakOfAPenetrationTest(t *testing.T) {
	words := wordsOfRange(t, map[string]RangeView{"goals": viewsOfTheRangeCard["goals"]})["goals"]
	for _, want := range []string{"人工渗透", "1 / 3 个目标的目标全部达成并经过检查", "禁止：denial of service"} {
		if !says(words.Overview, want) {
			t.Fatalf("the overview of a penetration test says %q: %q", want, words.Overview)
		}
	}
	// The line under the title names the range. "arena" alone is what the
	// engine calls every range that is not the built-in one, and it told the
	// operator nothing of what was being fought.
	if !says(words.Overview, "对阵：人工渗透") || says(words.Overview, "对阵：arena") {
		t.Fatalf("the line under the title of a penetration test names the range: %q", words.Overview)
	}
	for _, want := range []string{"靶场 | 人工渗透", "1 / 3 个靶标的目标全部达成并经过检查", "经另一名干员检查才算完成", "禁止的手法 | denial of service；changing data"} {
		if !says(words.Settings, want) {
			t.Fatalf("the settings page of a penetration test says %q: %q", want, words.Settings)
		}
	}
	for _, unsaid := range []string{"排队", "槽位", "扣分", "提示"} {
		if says(words.Settings, unsaid) || says(words.Overview, unsaid) {
			t.Fatalf("the pages of a penetration test do not say %q: overview %q, settings %q", unsaid, words.Overview, words.Settings)
		}
	}
}

// A range with a lifecycle is spoken of on both pages as it was.
func TestTheOverviewAndTheSettingsSpeakOfARangeWithALifecycle(t *testing.T) {
	words := wordsOfRange(t, map[string]RangeView{"flags": viewsOfTheRangeCard["flags"]})["flags"]
	// The card's big reading is read by its own test (TestTheRangeCardOfAFlagRangeIsTheOneItWas).
	for _, want := range []string{"TSecBench 靶场", "靶场判定完成 2 / 7 道", "1 道题在排队"} {
		if !says(words.Overview, want) {
			t.Fatalf("the overview of a range with a lifecycle says %q: %q", want, words.Overview)
		}
	}
	if !says(words.Settings, "TSecBench 靶场") || !says(words.Settings, "排队") {
		t.Fatalf("the settings page of a range with a lifecycle speaks of the range and of its queue: %q", words.Settings)
	}
}

// The built-in testbed is a range: the line under the title names it, and
// neither page shows the range card or the range's rows, for it has no
// progress to read.
func TestThePagesSpeakOfTheBuiltInTestbedAsTheRangeAndShowNoCard(t *testing.T) {
	words := wordsOfRange(t, map[string]RangeView{"local": RangeView{Name: "local"}})["local"]
	if !says(words.Overview, "对阵：内置靶场") {
		t.Fatalf("the line under the title names the built-in testbed: %q", words.Overview)
	}
	if says(words.Overview, "靶场判定完成") || says(words.Overview, "个目标") || len(words.Settings) != 0 {
		t.Fatalf("the built-in testbed has no progress to read, so no card and no row: overview %q, settings %q", words.Overview, words.Settings)
	}
}

// An engine without any range shows none on either page: the line under the
// title says what the engine says of itself.
func TestThePagesShowNoRangeWhereThereIsNone(t *testing.T) {
	words := wordsOfRange(t, map[string]RangeView{"none": RangeView{}})["none"]
	if len(words.Overview) != 0 && !says(words.Overview, "对阵：arena") || len(words.Settings) != 0 {
		t.Fatalf("without a range nothing of one is shown, and the line under the title is the engine's own word: overview %q, settings %q", words.Overview, words.Settings)
	}
}
