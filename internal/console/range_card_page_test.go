package console

import (
	"bytes"
	"encoding/json"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The range card of the page, run: what it says on a range that counts goals
// is not what it says on a range that counts flags. The scripts are run in
// Node with the smallest stand-in for a page that keeps the text, and the
// words of the card are read back here.

// rangeCardScript loads range.js, draws the card for each view it is given,
// and prints the text of every node of each card.
const rangeCardScript = `
const fs = require("fs");
function node(tag) {
  return { tagName: String(tag).toUpperCase(), children: [], style: {}, classes: [], text: "",
    set textContent(v) { this.text = String(v); this.children = []; }, get textContent() { return this.text + this.children.map((c) => c.textContent).join(""); },
    appendChild(c) { this.children.push(c); return c; }, append(...cs) { for (const c of cs) this.children.push(c); },
    setAttribute() {}, addEventListener() {} };
}
global.document = { createElement: (t) => node(t), createTextNode: (t) => { const n = node("#text"); n.text = String(t); return n; } };
global.window = global;
global.location = { hash: "" };
global.setTimeout = (fn) => 0;
global.clearTimeout = () => {};
const kit = { state: {}, el: (tag, cls, text) => { const n = node(tag); if (cls) n.classes.push(cls); if (text !== undefined && text !== null) n.text = String(text); return n; },
  howLong: () => "1h", clock: () => "00:00" };
new Function(fs.readFileSync("range.js", "utf8") + "\n//# sourceURL=range.js")();
const page = window.makeRangePage(kit);
const views = JSON.parse(process.argv[1]);
const out = {};
for (const [name, view] of Object.entries(views)) {
  const card = page.rangeCard({ mode: view.name, now: 0 }, view);
  out[name] = [];
  // Every node is listed twice: its own words, and the words of it with those
  // of its children, which is what a reader sees on the card.
  (function walk(n) { if (n.text) out[name].push(n.classes.join(".") + "|" + n.text); if (n.children.length) out[name].push(n.classes.join(".") + "|" + n.textContent); for (const c of n.children) walk(c); })(card);
}
console.log(JSON.stringify(out));
`

// viewsOfTheRangeCard is what the engine sends for a penetration test and
// for a capture-the-flag range.
var viewsOfTheRangeCard = map[string]RangeView{
	"goals": {Name: "manual", Challenges: 3, Completed: 1, Flags: 0, FlagsTaken: 0, Goals: true,
		Forbidden: []string{"denial of service", "changing data"},
		Targets:   []RangeTarget{{ID: "web-01", Title: "Portal", State: "available", Addresses: []string{"10.0.0.11:8443"}}}},
	"flags": {Name: "tsecbench", Lifecycle: true, Challenges: 7, Completed: 2, Flags: 9, FlagsTaken: 4, Slots: 3, Started: 2, Waiting: 1,
		Targets:  []RangeTarget{{ID: "c1", Title: "t", State: "available", Addresses: []string{"10.0.0.5:80"}}, {ID: "c2", Title: "t", State: "waiting"}},
		Deadline: 21600, EndsAt: 1900000000, SecondsLeft: 500, Hints: "last_resort", CapturePath: false, Penalises: true},
}

// cardsText runs the script and answers the text of each card.
func cardsText(t *testing.T) map[string][]string {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed: the range card was not run")
	}
	views, err := json.Marshal(viewsOfTheRangeCard)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(node, "-e", rangeCardScript, string(views))
	cmd.Dir = filepath.Join("web")
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Run(); err != nil {
		t.Fatalf("the range card does not draw:\n%s", strings.TrimSpace(out.String()))
	}
	var cards map[string][]string
	if err := json.Unmarshal(bytes.TrimSpace(out.Bytes()), &cards); err != nil {
		t.Fatalf("the script said nothing it can be read from:\n%s", strings.TrimSpace(out.String()))
	}
	return cards
}

func has(t *testing.T, card []string, want string) bool {
	t.Helper()
	for _, line := range card {
		if strings.Contains(line, want) {
			return true
		}
	}
	return false
}

// readingIs says whether the big reading of the card is what it should be.
// It is read by its class, so that a caption with the same numbers in it
// does not stand in for it.
func readingIs(t *testing.T, card []string, want string) bool {
	t.Helper()
	for _, line := range card {
		if strings.HasPrefix(line, "range-num|") {
			return strings.Contains(line, want)
		}
	}
	t.Fatalf("the card has no big reading:\n%s", strings.Join(card, "\n"))
	return false
}

// On a penetration test the card speaks of targets and of what is forbidden,
// and of no flag, submission, score or hint.
func TestTheRangeCardOfAPenetrationTestSpeaksOfGoals(t *testing.T) {
	card := cardsText(t)["goals"]
	if !readingIs(t, card, "1 / 3 个目标") {
		t.Fatalf("the big reading counts the targets whose goals are all reached and checked:\n%s", strings.Join(card, "\n"))
	}
	for _, want := range []string{"人工渗透", "1 / 3 个目标的目标全部达成并经过检查", "不取 Flag：目标达成并经另一名干员检查才算完成",
		"禁止：denial of service", "禁止：changing data", "用了被禁手法的干员会被终止", "Portal"} {
		if !has(t, card, want) {
			t.Fatalf("the card says %q:\n%s", want, strings.Join(card, "\n"))
		}
	}
	for _, unsaid := range []string{"面", "提交", "扣分", "提示", "排队", "槽位"} {
		if has(t, card, unsaid) {
			t.Fatalf("the card of a penetration test does not say %q:\n%s", unsaid, strings.Join(card, "\n"))
		}
	}
}

// On a range that counts flags the card is the one it was.
func TestTheRangeCardOfAFlagRangeIsTheOneItWas(t *testing.T) {
	card := cardsText(t)["flags"]
	if !readingIs(t, card, "4 / 9 面") {
		t.Fatalf("the big reading counts the flags on a range that takes them:\n%s", strings.Join(card, "\n"))
	}
	for _, want := range []string{"TSecBench 靶场", "靶场判定完成 2 / 7 道", "靶场判定完成 2 / 7 道", "错交或重复提交按扣分处理", "只由干员主动提交 Flag", "提示只在最后关头读", "任务时限", "1 道题在排队"} {
		if !has(t, card, want) {
			t.Fatalf("the card says %q:\n%s", want, strings.Join(card, "\n"))
		}
	}
	for _, unsaid := range []string{"目标的目标", "禁止：", "被终止"} {
		if has(t, card, unsaid) {
			t.Fatalf("the card of a flag range does not say %q:\n%s", unsaid, strings.Join(card, "\n"))
		}
	}
}
