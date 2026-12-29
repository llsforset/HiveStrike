package console

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestTranslateOverviewFlagAndCrossViewCacheReuse(t *testing.T) {
	c := New(consoleBoard(t), fakeState{})
	base := startConsoleWith(t, c)

	checkCanTranslate := func(want bool) {
		t.Helper()
		resp, err := http.Get(base + "/api/overview")
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var ov struct {
			CanTranslate bool `json:"can_translate"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&ov); err != nil {
			t.Fatal(err)
		}
		if ov.CanTranslate != want {
			t.Fatalf("overview can_translate = %v, want %v", ov.CanTranslate, want)
		}
	}

	checkCanTranslate(false)
	tr := &stubTranslator{}
	c.SetTranslator(tr)
	checkCanTranslate(true)

	// Same text under two different client keys in one batch -> 1 singleflight call with 1 entry.
	var seenBatchSize int
	tr.fn = func(_ context.Context, texts map[string]string, _ string) (map[string]string, error) {
		seenBatchSize = len(texts)
		out := make(map[string]string, len(texts))
		for k, v := range texts {
			if len(k) != 32 {
				t.Errorf("expected 32-char sha256[:16] hex cache key, got %q", k)
			}
			out[k] = "[ZH] " + v
		}
		return out, nil
	}
	payload := `{"lang":"zh","items":[{"key":"msg_1","text":"Found SSRF on /proxy"},{"key":"archive:run3.db:msg_1","text":"Found SSRF on /proxy"}]}`
	code, body := doJSON(t, "POST", base+"/api/rooms/translate", payload)
	if code != http.StatusOK || tr.calls.Load() != 1 || seenBatchSize != 1 {
		t.Fatalf("expected 1 call of size 1, got code=%d calls=%d size=%d body=%s", code, tr.calls.Load(), seenBatchSize, body)
	}
	var out struct {
		Translations map[string]string `json:"translations"`
	}
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		t.Fatal(err)
	}
	if out.Translations["msg_1"] != "[ZH] Found SSRF on /proxy" || out.Translations["archive:run3.db:msg_1"] != "[ZH] Found SSRF on /proxy" {
		t.Fatalf("unexpected translations: %+v", out.Translations)
	}

	// Third view/run key with identical text hits persistent SQLite cache (calls stays 1).
	code, body = doJSON(t, "POST", base+"/api/rooms/translate", `{"lang":"zh","items":[{"key":"run_99:msg_9","text":"Found SSRF on /proxy"}]}`)
	if code != http.StatusOK || tr.calls.Load() != 1 || !strings.Contains(body, `"cached":1`) {
		t.Fatalf("expected cross-view cache hit, got code=%d calls=%d body=%s", code, tr.calls.Load(), body)
	}
}

func TestTranslateChunkingAndPartialSave(t *testing.T) {
	c := New(consoleBoard(t), fakeState{})
	var mu sync.Mutex
	var batchSizes []int
	var callNum int
	c.SetTranslator(&stubTranslator{
		fn: func(_ context.Context, texts map[string]string, _ string) (map[string]string, error) {
			mu.Lock()
			callNum++
			n := callNum
			batchSizes = append(batchSizes, len(texts))
			mu.Unlock()
			if n == 2 {
				return nil, errors.New("simulated truncation on second chunk")
			}
			out := make(map[string]string, len(texts))
			for k, v := range texts {
				out[k] = "[ZH] " + v
			}
			return out, nil
		},
	})
	base := startConsoleWith(t, c)

	// 10 distinct short items must split into chunks of 8 + 2.
	items := make([]map[string]string, 0, 10)
	for i := 0; i < 10; i++ {
		items = append(items, map[string]string{"key": fmt.Sprintf("k%d", i), "text": fmt.Sprintf("Distinct finding number %d", i)})
	}
	raw, _ := json.Marshal(map[string]any{"lang": "zh", "items": items})
	code, body := doJSON(t, "POST", base+"/api/rooms/translate", string(raw))
	if code != http.StatusOK {
		t.Fatalf("expected 200, got %d %s", code, body)
	}
	mu.Lock()
	sizes := append([]int(nil), batchSizes...)
	mu.Unlock()
	if len(sizes) != 2 || sizes[0] != 8 || sizes[1] != 2 {
		t.Fatalf("expected chunk sizes [8 2], got %v", sizes)
	}
	var out struct {
		Translations map[string]string `json:"translations"`
		Translated   int               `json:"translated"`
		Unavailable  bool              `json:"unavailable"`
	}
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		t.Fatal(err)
	}
	// First chunk's 8 translations are returned and saved; unavailable is false since translated > 0.
	if out.Translated != 8 || len(out.Translations) != 8 || out.Unavailable {
		t.Fatalf("unexpected partial response: %+v", out)
	}
}

func TestTranslateRuneChunkingAndConcurrencyCap(t *testing.T) {
	c := New(consoleBoard(t), fakeState{})
	var active, peak atomic.Int32
	var calls atomic.Int32
	c.SetTranslator(&stubTranslator{
		fn: func(_ context.Context, texts map[string]string, _ string) (map[string]string, error) {
			calls.Add(1)
			cur := active.Add(1)
			for {
				p := peak.Load()
				if cur <= p || peak.CompareAndSwap(p, cur) {
					break
				}
			}
			defer active.Add(-1)
			time.Sleep(40 * time.Millisecond)
			out := make(map[string]string, len(texts))
			for k, v := range texts {
				out[k] = "[ZH] " + v[:10]
			}
			return out, nil
		},
	})
	base := startConsoleWith(t, c)

	// Two 2500-char items exceed 4000 runes together -> 2 separate calls.
	bigA := "A" + strings.Repeat("alpha ", 420)
	bigB := "B" + strings.Repeat("bravo ", 420)
	raw, _ := json.Marshal(map[string]any{
		"lang":  "zh",
		"items": []map[string]string{{"key": "a", "text": bigA}, {"key": "b", "text": bigB}},
	})
	code, body := doJSON(t, "POST", base+"/api/rooms/translate", string(raw))
	if code != http.StatusOK || calls.Load() != 2 {
		t.Fatalf("expected 2 rune-split calls, got code=%d calls=%d body=%s", code, calls.Load(), body)
	}

	// 4 concurrent requests with distinct texts must never exceed maxTranslateConcurrency (2).
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			p := fmt.Sprintf(`{"lang":"zh","items":[{"key":"c%d","text":"Concurrent message payload %d here"}]}`, idx, idx)
			doJSON(t, "POST", base+"/api/rooms/translate", p)
		}(i)
	}
	wg.Wait()
	if peak.Load() > maxTranslateConcurrency {
		t.Fatalf("peak translate concurrency = %d, want <= %d", peak.Load(), maxTranslateConcurrency)
	}
}

const translateQueueScript = `
const fs = require("fs");
function node(tag) {
  return {
    tagName: String(tag).toUpperCase(), children: [], style: {}, dataset: {}, classList: { add() {}, remove() {}, toggle() {} },
    set textContent(v) { this.text = String(v); }, get textContent() { return this.text || ""; },
    appendChild(c) { this.children.push(c); return c; }, prepend(c) { this.children.unshift(c); return c; },
    append(...cs) { for (const c of cs) this.children.push(c); },
    replaceChildren(...cs) { this.children = cs.slice(); }, remove() {}, setAttribute(k, v) { this[k] = v; }, getAttribute(k) { return this[k]; },
    addEventListener() {}, querySelectorAll() { return []; }, querySelector() { return null; },
    set innerHTML(v) { throw new Error("innerHTML forbidden"); },
  };
}
const timers = [];
global.setTimeout = (fn) => { timers.push(fn); return timers.length; };
global.clearTimeout = () => {};
global.addEventListener = () => {};
global.window = global;
global.document = {
  createElement: (t) => node(t), createElementNS: (_ns, t) => node(t),
  createTextNode: (t) => node("#text"), querySelector: () => node("div"), querySelectorAll: () => [],
  documentElement: node("html"), addEventListener() {},
};
global.location = { hash: "#rooms/b-02" };
global.navigator = {};
global.localStorage = { getItem: (k) => (k === "lance-chat-lang" ? "zh" : null), setItem() {} };
global.matchMedia = () => ({ matches: false, addEventListener() {} });

let shared = null;
let onPaint = null;
global.makeGate = () => ({ headers: () => ({}), asks: () => false, held: () => false, take() {}, show() {}, hide() {} });
global.makeRangePage = () => ({ intoSettings() {}, rangeCard() { return node("div"); } });
global.makeGraphPage = () => ({ page() {}, renderInto() {} });
global.makeBasePages = () => ({ overview() {}, challenges() {}, logs() {}, settings() {} });
global.makeTelemetryPage = () => ({ page() {} });
global.makeModelsPage = () => ({ page() {} });
global.makeChatPage = () => ({ page() {} });
global.makeMaskPage = () => ({ page() {} });
global.makeEgressPage = () => ({ page() {} });
global.makeDetailPages = (k) => {
  shared = k;
  return { challenge() {}, rooms() { if (onPaint) onPaint(); } };
};

const posts = [];
let postHandler = async (body) => ({ translations: Object.fromEntries(body.items.map((it) => [it.key, "[ZH]" + it.text])) });
global.fetch = async (url, opts) => {
  if (url === "/api/rooms/translate") {
    const body = JSON.parse(opts.body);
    posts.push({ body, signal: opts.signal });
    const data = await postHandler(body, opts.signal);
    return { ok: true, status: 200, json: async () => data };
  }
  return { ok: false, status: 500, json: async () => ({}) };
};

new Function(fs.readFileSync("app.js", "utf8") + "\n//# sourceURL=app.js")();

(async () => {
  const { state, translateMessages, resetTranslateQueue } = shared;
  if (state.chatLang !== "zh") throw new Error("expected saved zh lang");

  // 1. can_translate false -> zero requests even when chatLang is zh.
  state.overview = { can_translate: false };
  await translateMessages([{ key: "m1", text: "Hello world" }]);
  if (posts.length !== 0) throw new Error("expected 0 posts when can_translate=false, got " + posts.length);

  // 2. Whitespace-only text -> cached immediately, zero requests.
  state.overview = { can_translate: true };
  await translateMessages([{ key: "ws", text: "   \n  " }]);
  if (posts.length !== 0) throw new Error("expected 0 posts for whitespace-only, got " + posts.length);

  // 3. Dual cap: 10 short items -> batches of 8 and 2; two 2500-char items -> batches of 1 and 1.
  const shortItems = Array.from({ length: 10 }, (_, i) => ({ key: "s" + i, text: "item " + i }));
  await translateMessages(shortItems);
  const sizes1 = posts.map((p) => p.body.items.length).join(",");
  if (sizes1 !== "8,2") throw new Error("expected 8,2 batches, got " + sizes1);
  posts.length = 0;

  await translateMessages([
    { key: "b1", text: "x".repeat(2500) },
    { key: "b2", text: "y".repeat(2500) },
    { key: "b3", text: "z".repeat(5000) }, // single oversized item still sent alone
  ]);
  const sizes2 = posts.map((p) => p.body.items.length).join(",");
  if (sizes2 !== "1,1,1") throw new Error("expected 1,1,1 batches, got " + sizes2);
  posts.length = 0;

  // 4. In-flight item must not be re-enqueued when a poll fires mid-request.
  let releaseFetch = null;
  postHandler = async (body) => {
    await new Promise((r) => { releaseFetch = r; });
    return { translations: Object.fromEntries(body.items.map((it) => [it.key, "[ZH]" + it.text])) };
  };
  const pRun = translateMessages([{ key: "inf1", text: "in flight message" }]);
  await new Promise((r) => setImmediate(r));
  await translateMessages([{ key: "inf1", text: "in flight message" }]);
  releaseFetch();
  await pRun;
  if (posts.length !== 1) throw new Error("expected 1 post for in-flight dedup, got " + posts.length);
  posts.length = 0;

  // 5. Missing key from backend must cool down instead of tight-looping when paint() re-calls translateMessages.
  let paintCalls = 0;
  onPaint = () => {
    paintCalls++;
    if (paintCalls < 20) translateMessages([{ key: "drop1", text: "dropped by llm" }]);
  };
  postHandler = async () => ({ translations: {} });
  await translateMessages([{ key: "drop1", text: "dropped by llm" }]);
  onPaint = null;
  if (posts.length !== 1) throw new Error("expected 1 post (no tight loop) for dropped key, got " + posts.length);
  posts.length = 0;

  // 6. Switching scope clears xlateUnavailable and aborts in-flight request.
  postHandler = async () => ({ translations: {}, unavailable: true, reason: "boom" });
  await translateMessages([{ key: "err1", text: "triggers error" }]);
  if (!state.xlateUnavailable) throw new Error("expected xlateUnavailable set");
  resetTranslateQueue("rooms::b-03");
  if (state.xlateUnavailable !== "") throw new Error("expected xlateUnavailable cleared on scope change");

  console.log("translate queue ok");
})().catch((e) => { console.error(e.stack || e.message); process.exit(1); });
`

func TestFrontendTranslateQueueBehavior(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed")
	}
	cmd := exec.Command(node, "-e", translateQueueScript)
	cmd.Dir = filepath.Join("web")
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Run(); err != nil {
		t.Fatalf("frontend translate queue test failed:\n%s", out.String())
	}
}
