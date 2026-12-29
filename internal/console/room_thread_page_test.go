package console

import (
	"os/exec"
	"testing"
)

// The discussion room of a challenge is shown as a conversation, and what the
// operators said in the room of a fact or a lead is shown under it.
//
// Before, the room was one flat list in the order the messages came, and a
// reply said only "回复 msg_…" with the id inside the engine: a reader could
// not see which message it answered without hunting for that id. What the
// operators said of a fact or a lead was nowhere near it: it was in the room
// alone, and only the other way round, as a chip under a message.
const roomThreadScript = `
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
// findClass is the first element of a class, in the order the page made it.
function findClass(n, cls) {
  if (!n || typeof n !== "object") return null;
  if (String(n.className || "").split(" ").includes(cls)) return n;
  for (const c of n.children) { const r = findClass(c, cls); if (r) return r; }
  return null;
}
// allText is every text of what an element holds, in order.
function allText(n) {
  const out = [];
  (function walk(x) { if (!x || typeof x !== "object") return; if (x.text) out.push(x.text); for (const c of x.children) walk(c); })(n);
  return out.join("\n");
}
// A room with a finding, a reply to it, a reply to that reply, and a line of
// the commander's that answers nothing. The finding rests on a fact of the board.
const state = { view: "challenge", challenge: "web-01", room: "web-01", tab: "plan", busy: false,
  graph: { nodes: [], edges: [], operators: [], challenges: [] }, overview: { switches: {} } };
const factTitle = "the approval endpoint takes any employee's session";
const detail = { challenge: { id: "web-01", title: "BookHub", status: "squad", endpoints: [], flags: 0, flags_taken: 0 },
  facts: [{ id: "fact_1", kind: "vuln", title: factTitle, summary: "/api/approve answered 200", artifact: "art_1", at: 100 }],
  signals: [], dead_ends: [], operators: [],
  room: [
    { id: "msg_1", ref: "web-01#1", author: "web-01_exploit_plan0_1", role: "exploit", kind: "finding",
      body: "The approval endpoint takes any employee's session.", at: 100, based_on: [{ kind: "fact", id: "fact_1" }] },
    { id: "msg_2", ref: "web-01#2", author: "web-01_pivot_plan2_1", role: "pivot", kind: "reply",
      body: "It does not: with the intern's cookie it answers 403.", reply_to: "msg_1", at: 110 },
    { id: "msg_3", ref: "web-01#3", author: "web-01_exploit_plan0_1", role: "exploit", kind: "reply",
      body: "Nine times out of ten; the tenth answers 200.", reply_to: "msg_2", at: 120 },
    { id: "msg_4", ref: "web-01#4", author: "commander", role: "commander", kind: "plan",
      body: "PLAN for this stage (council): exploit x1.", at: 130 },
  ],
  links: [], artifacts: [], plan: { id: "plan_1", source: "council", at: 130, rationale: "two ways in", roles: [] } };
state.detail = detail;
const el = (tag, cls, text) => { const e = node(tag); if (cls) e.className = cls; if (text != null) e.textContent = text; return e; };
const svgEl = (tag) => node(tag);
const flat = (text, max) => {
  const bare = String(text == null ? "" : text).replace(/<[^>]*>/g, " ").replace(/\s+/g, " ").trim();
  return bare.length > max ? bare.slice(0, max - 1) + "…" : bare;
};
// clock is the shell's: the time as text.
const clock = (unix) => "at " + unix;
const kit = new Proxy({ state, el, svgEl, flat, clock }, { get: (t, key) => {
  if (key === "then") return undefined;
  if (key in t) return t[key];
  if (/^[A-Z_]+$/.test(String(key))) return new Proxy({}, { get: (_o, k) => (typeof k === "string" ? k : undefined) });
  return (...args) => node("span");
}, has: () => true });
const pages = window.makeDetailPages(kit);
// draw paints the challenge page on one tab, and answers its root.
function draw(tab) {
  state.tab = tab;
  const root = node("div");
  root.parentElement = node("main");
  try { pages.challenge(root); } catch (e) { console.log("the page of one challenge cannot be drawn: " + (e.stack || e.message)); process.exit(1); }
  return root;
}
// The room as the page drew it, on the tab of the room.
const root = draw("room");
const roomBox = findClass(root, "msgs");
if (!roomBox) { console.log("the page draws no room:\n" + allText(root).slice(0, 800)); process.exit(1); }
const atTop = roomBox.children.map((c) => c.getAttribute("data-msg") || "");
// A message stands at the top when it answers nothing. The two replies do
// not: each stands under the message it answers.
const wanted = ["msg_1", "msg_4"];
if (atTop.join(",") !== wanted.join(",")) {
  console.log("only messages that answer nothing stand at the top of the room. The page puts there: " + atTop.join(",") +
    "\n" + allText(roomBox).slice(0, 900));
  process.exit(1);
}
// The reply stands under the message it answers, and the reply to that reply
// under the reply: however deep a conversation goes.
const under = function (m, id) {
  const box = findClass(m, "msg-children");
  if (!box || !box.children.length || box.children[0].getAttribute("data-msg") !== id) {
    console.log("the message " + id + " is not shown under the message it answers:\n" + allText(roomBox).slice(0, 900));
    process.exit(1);
  }
  return box.children[0];
};
const second = under(roomBox.children[0], "msg_2");
under(second, "msg_3");
// A reply says what it answers by the words of that message, not by its id.
const secondText = allText(second);
if (secondText.indexOf("The approval endpoint takes any employe") < 0) {
  console.log("a reply does not say which message it answers, by its words:\n" + secondText);
  process.exit(1);
}
const pageText = allText(root);
if (pageText.indexOf("msg_1") >= 0 || pageText.indexOf("回复 msg_") >= 0) {
  console.log("the id of a message is on the page:\n" + pageText.slice(0, 600));
  process.exit(1);
}
// What the operators said in the room of a fact is shown under the fact, with who
// said it. A line that rests on nothing else is shown there and nowhere twice.
const recordsRoot = draw("records");
const recordsText = allText(recordsRoot);
const factRows = (function rows(n, found) {
  if (!n || typeof n !== "object") return found;
  const cls = String(n.className || "").split(" ");
  if (cls.includes("record") && cls.includes("fact") && allText(n).indexOf(factTitle) >= 0) found.push(n);
  for (const c of n.children) rows(c, found);
  return found;
})(recordsRoot, []);
if (factRows.length !== 1) {
  console.log("the page does not draw the fact once on the tab of the records; it draws it " + factRows.length + " times:\n" + recordsText.slice(0, 900));
  process.exit(1);
}
const said = findClass(factRows[0], "r-said");
if (!said || said.children.length !== 1) {
  console.log("what the operators said of a fact is not shown under it, once for each message:\n" + allText(factRows[0]));
  process.exit(1);
}
const saidText = allText(said.children[0]);
if (saidText.indexOf("The approval endpoint takes any employee's session") < 0 || saidText.indexOf("exploit") < 0) {
  console.log("what was said of a fact does not say who said it and what:\n" + saidText);
  process.exit(1);
}
// The commander's line answers nothing and rests on nothing: it is not a comment.
const commanderRow = roomBox.children[1];
if (findClass(commanderRow, "r-said")) {
  console.log("a message that rests on no record is shown as a comment:\n" + allText(commanderRow));
  process.exit(1);
}
console.log("a room is a conversation, and what was said of a record is shown under it");
`

// TestTheRoomIsAConversationAndWhatWasSaidOfARecordIsShownUnderIt draws one
// challenge whose room holds a finding, a reply and a reply to that reply,
// and a fact that the finding rests on, and reads back how the page drew them.
func TestTheRoomIsAConversationAndWhatWasSaidOfARecordIsShownUnderIt(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed: the page's scripts were not run")
	}
	if err := runPageScript(t, node, roomThreadScript, "a room is a conversation"); err != nil {
		t.Fatal(err)
	}
}
