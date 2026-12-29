package console

import (
	"context"
	"errors"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/llsforset/blacklance/internal/board"
)

// A reply in the discussion room stands under the message it answers, and it
// is as wide as the room. How wide anything is cannot be read on stand-in
// elements: the box of the replies was placed in the column of the avatar,
// 34px wide, and every word of a reply stood under the one before it, while
// the page tests on stand-in elements passed. This opens the page the engine
// serves in a real browser and measures.
//
// The browser is spoken to through its debugging port; the words are sent
// over the WebSocket that Node has built in, so that nothing is downloaded.
const roomWidthDriver = `
const port = process.argv[1];
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
async function main() {
  const list = await (await fetch("http://127.0.0.1:" + port + "/json/list")).json();
  const page = list.find((t) => t.type === "page");
  if (!page) throw new Error("the browser opened no page: " + JSON.stringify(list.map((t) => t.type)));
  const ws = new WebSocket(page.webSocketDebuggerUrl);
  await new Promise((ok, no) => { ws.onopen = ok; ws.onerror = no; });
  let n = 0;
  const waiting = new Map();
  ws.onmessage = (ev) => {
    const m = JSON.parse(ev.data);
    if (m.id && waiting.has(m.id)) { waiting.get(m.id)(m); waiting.delete(m.id); }
  };
  const send = (method, params) => new Promise((ok) => { const id = ++n; waiting.set(id, ok); ws.send(JSON.stringify({ id, method, params: params || {} })); });
  const read = async (expression) => {
    const r = await send("Runtime.evaluate", { expression, returnByValue: true });
    if (!r.result || r.result.exceptionDetails) throw new Error("the page could not be read: " + JSON.stringify(r).slice(0, 300));
    return r.result.result.value;
  };
  await send("Runtime.enable");
  // The page is up when the tab of the room is drawn, after the challenge was read.
  for (let i = 0; i < 60; i++) {
    if (await read("Array.from(document.querySelectorAll('button.tab')).some((b) => b.textContent.indexOf('讨论室') === 0)")) break;
    await sleep(250);
  }
  // The tab is chosen by a click on its button, as a reader chooses it.
  if (!await read("Array.from(document.querySelectorAll('button.tab')).some((b) => b.textContent.indexOf('讨论室') === 0 && (b.click(), true))")) throw new Error("no tab of the room");
  await sleep(400);
  // The widths of the words: of the first message and of the reply under it.
  // The expression is a string of double quotes with single quotes inside:
  // the script itself is kept in a Go string between back quotes.
  const widths = await read("(() => {" +
    "const box = document.querySelector('.msgs');" +
    "if (!box) return null;" +
    "const first = box.querySelector(':scope > .msg');" +
    "const reply = first.querySelector(':scope > .msg-children > .msg');" +
    "if (!reply) return null;" +
    "const wide = (m) => Math.round(m.querySelector('.msg-body').getBoundingClientRect().width);" +
    "return [wide(first), wide(reply)];" +
    "})()");
  if (!widths) throw new Error("the room does not hold a message and the reply under it");
  console.log(widths.join(" "));
  ws.close();
}
main().then(() => process.exit(0), (e) => { console.log("the browser could not be driven: " + (e && e.message)); process.exit(1); });
`

// TestAReplyInTheRoomIsAsWideAsTheMessageItAnswers opens a challenge whose
// room holds a finding and a reply to it in a browser, and measures.
func TestAReplyInTheRoomIsAsWideAsTheMessageItAnswers(t *testing.T) {
	chrome, err := browserPath()
	if err != nil {
		t.Skipf("no browser to open the page in: %v", err)
	}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed: the page was not opened")
	}
	b, err := board.Open(t.TempDir() + "/lance.db")
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	ctx := context.Background()
	if err := b.UpsertChallenge(ctx, board.Challenge{ID: "web-01", Title: "BookHub", Track: board.TrackWeb, Difficulty: board.DiffMedium, Status: board.StatusSquad, BasePoints: 100}); err != nil {
		t.Fatal(err)
	}
	post := func(m board.ChatMessage) string {
		t.Helper()
		posted, _, err := b.PostMessage(ctx, m)
		if err != nil {
			t.Fatal(err)
		}
		return posted.ID
	}
	first := post(board.ChatMessage{Channel: "web-01", Kind: board.MsgFinding, AuthorOperator: "web-01_exploit_plan0_1", AuthorRole: "exploit",
		Body: "The approval endpoint takes any employee's session: /api/approve answered 200 with the intern's cookie."})
	post(board.ChatMessage{Channel: "web-01", Kind: board.MsgReply, AuthorOperator: "web-01_pivot_plan2_1", AuthorRole: "pivot",
		Body:    "It does not: with the intern's cookie /api/approve answers 403 nine times out of ten; the 200 came from the cache.",
		ReplyTo: first})

	srv := httptest.NewServer(New(b, nil).Handler())
	defer srv.Close()
	// The browser is given a profile of its own: it opens nothing of the one
	// its user works in.
	profile := filepath.Join(t.TempDir(), "profile")
	cmd := exec.Command(chrome, "--headless=new", "--disable-gpu", "--hide-scrollbars", "--remote-debugging-port=0",
		"--window-size=1440,1100", "--user-data-dir="+profile, srv.URL+"/#challenge/web-01")
	if err := cmd.Start(); err != nil {
		t.Skipf("the browser could not be started: %v", err)
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	// The port the browser listens on is written into its profile.
	var port string
	for i := 0; i < 60 && port == ""; i++ {
		time.Sleep(250 * time.Millisecond)
		raw, _ := os.ReadFile(filepath.Join(profile, "DevToolsActivePort"))
		if i := strings.IndexAny(string(raw), "\n\r"); i >= 0 {
			port = strings.TrimSpace(string(raw)[:i])
		}
	}
	if port == "" {
		t.Fatal("the browser did not open its debugging port in time")
	}
	out, err := exec.Command(node, "-e", roomWidthDriver, port).CombinedOutput()
	if err != nil {
		t.Fatalf("the page could not be measured:\n%s", strings.TrimSpace(string(out)))
	}
	measured := strings.Fields(strings.TrimSpace(string(out)))
	if len(measured) != 2 {
		t.Fatalf("the driver did not say two widths:\n%s", strings.TrimSpace(string(out)))
	}
	firstWidth, err1 := strconv.Atoi(measured[0])
	replyWidth, err2 := strconv.Atoi(measured[1])
	if err1 != nil || err2 != nil {
		t.Fatalf("the driver did not say two widths:\n%s", strings.TrimSpace(string(out)))
	}
	// The reply stands a little to the right of the message it answers; most
	// of the width of the room is left to it. The numbers are of a window of
	// 1440: the page leaves about 1100 to a message.
	if replyWidth*10 < firstWidth*9 {
		t.Fatalf("the reply is %dpx wide where the message it answers is %dpx: its words stand in a narrow column", replyWidth, firstWidth)
	}
}

// browserPath is the browser the page is opened in, when one is installed.
func browserPath() (string, error) {
	for _, name := range []string{"chromium", "chromium-browser", "google-chrome", "chrome"} {
		if p, err := exec.LookPath(name); err == nil {
			return p, nil
		}
	}
	for _, p := range []string{"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome", "/Applications/Chromium.app/Contents/MacOS/Chromium"} {
		if _, err := os.Stat(p); err == nil {
			return p, nil
		}
	}
	return "", errors.New("no browser is installed")
}
