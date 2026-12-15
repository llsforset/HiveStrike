package bees

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/llsforset/HiveStrike/internal/arena"
	"github.com/llsforset/HiveStrike/internal/board"
	"github.com/llsforset/HiveStrike/internal/config"
	"github.com/llsforset/HiveStrike/internal/firewall"
	"github.com/llsforset/HiveStrike/internal/llm"
	"github.com/llsforset/HiveStrike/internal/queen"
	"github.com/llsforset/HiveStrike/internal/rtk"
	"github.com/llsforset/HiveStrike/internal/validator"
)

// A range that takes no flag (a penetration test): the bee is not offered
// submit_flag, its prompt does not tell it to call the tool, and nothing is
// sent to a platform.

// lookAlikeGateway is a model gateway that writes down the tools and the
// system prompt of the first request it answers. It asks the bee once to
// call submit_flag with a flag that is on the board (flagOnBoard wrote it
// into an artifact), the way a model does that believes there is one; then
// it answers with a final report, so the bee ends.
type lookAlikeGateway struct {
	mu     sync.Mutex
	tools  []string
	system string
	// first is the first user message of the first request: it holds the
	// mission the bee was sent with.
	first string
	asks  int
}

// lookAlike is the flag the gateway hands in, and the artifact it says it
// came from. flagOnBoard makes it a flag that passes the verbatim gate.
const (
	lookAlike    = "flag{not_a_flag}"
	lookAlikeArt = "art_lookalike"
)

// flagOnBoard writes an artifact of the challenge that holds lookAlike, so
// that submit_flag passes the verbatim gate and reaches the platform.
func flagOnBoard(t *testing.T, b *board.Board) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "proof.txt")
	if err := os.WriteFile(path, []byte("output: "+lookAlike+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := b.AddArtifact(context.Background(), board.Artifact{
		ID: lookAlikeArt, ChallengeID: "pentest", Kind: "tool", FilePath: path, SHA256: "x", SizeBytes: 24,
	}); err != nil {
		t.Fatalf("add artifact: %v", err)
	}
}

func (g *lookAlikeGateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	var req struct {
		Messages []struct {
			Role    string `json:"role"`
			Content string `json:"content"`
		} `json:"messages"`
		Tools []struct {
			Function struct {
				Name string `json:"name"`
			} `json:"function"`
		} `json:"tools"`
	}
	_ = json.Unmarshal(raw, &req)
	g.mu.Lock()
	if g.asks == 0 {
		for _, t := range req.Tools {
			g.tools = append(g.tools, t.Function.Name)
		}
		for _, m := range req.Messages {
			switch m.Role {
			case "system":
				g.system = m.Content
			case "user":
				g.first = m.Content
			}
		}
	}
	g.asks++
	first := g.asks == 1
	g.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	if first {
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","tool_calls":[{"id":"c1","type":"function","function":{"name":"submit_flag","arguments":"{\"flag\":\"flag{not_a_flag}\",\"artifact_id\":\"art_lookalike\"}"}}]},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":12,"completion_tokens":8}}`))
		return
	}
	_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"{\"track\":\"web\",\"difficulty\":\"easy\"}"},"finish_reason":"stop"}],"usage":{"prompt_tokens":12,"completion_tokens":8}}`))
}

// firstMission is the line of the mission in the bee's first prompt.
func (g *lookAlikeGateway) firstMission() string {
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, line := range strings.Split(g.first, "\n") {
		if strings.HasPrefix(line, "Bootstrap fast-path:") {
			return line
		}
	}
	return g.first
}

func (g *lookAlikeGateway) seen() (tools []string, system string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]string(nil), g.tools...), g.system
}

// countingSubmits is a platform that counts the flags it is asked to take.
type countingSubmits struct{ asked atomicInt }

type atomicInt struct {
	mu sync.Mutex
	n  int
}

func (a *atomicInt) add() {
	a.mu.Lock()
	a.n++
	a.mu.Unlock()
}
func (a *atomicInt) get() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.n
}

func (c *countingSubmits) ListChallenges(context.Context) ([]board.Challenge, error) {
	return nil, nil
}
func (c *countingSubmits) SubmitFlag(_ context.Context, _, _ string) (bool, string, error) {
	c.asked.add()
	return false, "no such flag", nil
}
func (c *countingSubmits) UnlockHint(context.Context, string) (string, error) { return "", nil }
func (c *countingSubmits) PollOperatorMessages(context.Context) ([]arena.OperatorMessage, error) {
	return nil, nil
}

// oneBee runs one blitz bee of one challenge through the gateway and waits
// for it to end.
func oneBee(t *testing.T, gateway http.Handler, platform *countingSubmits, change func(sr *SwarmRunner)) {
	t.Helper()
	srv := httptest.NewServer(gateway)
	t.Cleanup(srv.Close)
	root := t.TempDir()
	b, err := board.Open(filepath.Join(root, "hive.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = b.Close() })
	ctx := context.Background()
	ch := board.Challenge{
		ID: "pentest", Title: "portal", Description: "find out what can be reached on it",
		TargetEndpoints: []string{"10.0.0.11:8443"},
		Track:           board.TrackWeb, Difficulty: board.DiffEasy, Status: board.StatusBlitz, BasePoints: 100,
	}
	if err := b.UpsertChallenge(ctx, ch); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	flagOnBoard(t, b)
	router := llm.NewRouter([]config.ModelProfile{{ID: "fake", Tier: "fast", Model: "fake-model", BaseURL: srv.URL}}, nil)
	val := validator.New(b, arena.NewFlagLedger(b, platform))
	runner := NewSwarmRunner(b, router, rtk.NewFilter(b, filepath.Join(root, "artifacts"), 4000), nil, val, nil, nil, nil, filepath.Join(root, "work"), "", "", 1)
	runner.SetLogf(func(string, ...any) {})
	if change != nil {
		change(runner)
	}
	if err := runner.SpawnForStage(ctx, ch, queen.StageDecision{Action: queen.ActionBlitz, Tier: "fast"}); err != nil {
		t.Fatalf("spawn: %v", err)
	}
	waitCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if err := runner.WaitIdle(waitCtx); err != nil {
		t.Fatalf("the bee did not end: %v", err)
	}
}

// On a range that takes no flag the bee is not offered submit_flag, its
// prompt does not tell it to call the tool, and nothing is sent anywhere.
func TestNoFlagToolOnARangeThatTakesNoFlag(t *testing.T) {
	gw, platform := &lookAlikeGateway{}, &countingSubmits{}
	oneBee(t, gw, platform, func(sr *SwarmRunner) { sr.SetNoFlags(true) })
	tools, system := gw.seen()
	if len(tools) == 0 {
		t.Fatal("the bee was offered no tool at all: the gateway saw no request")
	}
	if slices.Contains(tools, "submit_flag") {
		t.Fatalf("submit_flag is not offered on this range, got %v", tools)
	}
	if strings.Contains(system, "submit_flag") {
		t.Fatalf("the prompt does not send the bee at submit_flag on this range: %q", system)
	}
	if n := platform.asked.get(); n != 0 {
		t.Fatalf("nothing is sent to a platform on this range, got %d", n)
	}
}

// On a range that takes flags the bee is offered submit_flag and told to use
// it, as before.
func TestTheFlagToolStaysOnARangeThatTakesFlags(t *testing.T) {
	gw, platform := &lookAlikeGateway{}, &countingSubmits{}
	oneBee(t, gw, platform, nil)
	tools, system := gw.seen()
	if !slices.Contains(tools, "submit_flag") {
		t.Fatalf("submit_flag is offered on a range that takes flags, got %v", tools)
	}
	if !strings.Contains(system, "submit_flag") {
		t.Fatalf("the prompt tells the bee to call submit_flag on a range that takes flags: %q", system)
	}
	if n := platform.asked.get(); n != 1 {
		t.Fatalf("the flag the bee handed in is sent to the platform once, got %d", n)
	}
}

// A range that takes no flag switches the capture path off: a flag that
// appears in a tool output is left where it is, and nothing is sent.
func TestNoFlagsSwitchesTheCapturePathOff(t *testing.T) {
	sr, b, _ := solvedChallenge(t)
	out := filepath.Join(t.TempDir(), "out.log")
	if err := os.WriteFile(out, []byte("flag{seen_in_output}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	artID, err := b.AddArtifact(ctx, board.Artifact{ChallengeID: "c01", Kind: "command_output", FilePath: out, SHA256: "x", SizeBytes: 24})
	if err != nil {
		t.Fatal(err)
	}
	sr.SetNoFlags(true)
	// A tool of the challenge just wrote this output.
	sr.flagsSeenIn([]string{"flag{seen_in_output}"}, artID, board.Challenge{ID: "c01"}, "bee_1", nil)
	if ch, _ := b.GetChallenge(ctx, "c01"); ch.Status == board.StatusSolved {
		t.Fatalf("a flag in an output is not submitted on this range: status=%s", ch.Status)
	}
	if led := ledgerFlags(t, b); len(led["accepted"]) != 0 || len(led["pending"]) != 0 {
		t.Fatalf("nothing of it reaches the ledger: %v", led)
	}
	// And the runner says so, for the page and the report.
	if sr.CapturePath() {
		t.Fatal("the capture path is off on a range that takes no flag")
	}
	if sr.TakesFlags() {
		t.Fatal("the runner says the range takes no flag")
	}
}

// On a range that takes no flag the mission of a blitz bee names no flag:
// it is sent at the goals of the target.
func TestTheBlitzMissionNamesNoFlagOnARangeThatTakesNoFlag(t *testing.T) {
	for _, on := range []bool{true, false} {
		gw, platform := &lookAlikeGateway{}, &countingSubmits{}
		var change func(sr *SwarmRunner)
		if !on {
			change = func(sr *SwarmRunner) { sr.SetNoFlags(true) }
		}
		oneBee(t, gw, platform, change)
		mission := gw.firstMission()
		if on && !strings.Contains(mission, "solve directly and capture the flag.") {
			t.Fatalf("on a range that takes flags the mission is the one it was: %q", mission)
		}
		if !on && (strings.Contains(mission, "flag") || !strings.Contains(mission, "reach the goals of the target")) {
			t.Fatalf("on a range that takes no flag the mission names the goals and no flag: %q", mission)
		}
	}
}

// A message or a reason that carries a word shaped like a flag is refused
// in the room on every range. On a range that takes flags the bee is sent at
// submit_flag; on one that takes none it has no such tool, and is told to
// leave the word out and go by the goals.
func TestWhatABeeIsToldOfAFlagShapedWordFollowsTheRange(t *testing.T) {
	b, err := board.Open(filepath.Join(t.TempDir(), "hive.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = b.Close() })
	if err := b.UpsertChallenge(context.Background(), board.Challenge{ID: "c1", Title: "t", Status: board.StatusSwarm}); err != nil {
		t.Fatal(err)
	}
	for _, noFlags := range []bool{false, true} {
		chat := &chatSendTool{board: b, challenge: "c1", beeID: "bee_a", role: "exploit", noFlags: noFlags}
		ask := &requestBeeTool{board: b, challenge: "c1", beeID: "bee_a", role: "exploit", noFlags: noFlags}
		for name, out := range map[string]string{
			"chat_send":   toolOut(t, chat, `{"kind":"finding","body":"the page shows flag{looks_like_one}"}`),
			"request_bee": toolOut(t, ask, `{"role":"pivot","reason":"a session for flag{looks_like_one}"}`),
		} {
			if !strings.Contains(out, "flag") {
				t.Fatalf("%s: the message is refused and says why: %q", name, out)
			}
			if noFlags && strings.Contains(out, "submit_flag") {
				t.Fatalf("%s: on a range that takes no flag the bee is not sent at submit_flag: %q", name, out)
			}
			if !noFlags && !strings.Contains(out, "call submit_flag") {
				t.Fatalf("%s: on a range that takes flags the bee is told to call submit_flag: %q", name, out)
			}
		}
	}
}

// toolOut runs a tool and fails the test on an error.
func toolOut(t *testing.T, tool interface {
	Execute(ctx context.Context, argsJSON string) (string, error)
}, args string) string {
	t.Helper()
	out, err := tool.Execute(context.Background(), args)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// roomProbeGateway asks the bee, on its first turn, to say a word shaped like
// a flag in the room and to ask for a bee with the same word; it keeps what
// the two tools answered, by the id of the call.
type roomProbeGateway struct {
	mu   sync.Mutex
	want bool
	have map[string]string
}

func (g *roomProbeGateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	var req struct {
		Messages []struct {
			Role       string `json:"role"`
			Content    string `json:"content"`
			ToolCallID string `json:"tool_call_id"`
		} `json:"messages"`
	}
	_ = json.Unmarshal(raw, &req)
	g.mu.Lock()
	answers := map[string]string{}
	for _, m := range req.Messages {
		if m.Role == "tool" && m.ToolCallID != "" {
			answers[m.ToolCallID] = m.Content
		}
	}
	first := !g.want
	g.want = true
	for id, a := range answers {
		if g.have == nil {
			g.have = map[string]string{}
		}
		g.have[id] = a
	}
	g.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	if first {
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","tool_calls":[{"id":"chat","type":"function","function":{"name":"chat_send","arguments":"{\"kind\":\"finding\",\"body\":\"the page shows flag{looks_like_one}\"}"}},{"id":"ask","type":"function","function":{"name":"request_bee","arguments":"{\"role\":\"pivot\",\"reason\":\"a session for flag{looks_like_one}\"}"}}]},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":12,"completion_tokens":8}}`))
		return
	}
	_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"{\"track\":\"web\",\"difficulty\":\"easy\"}"},"finish_reason":"stop"}],"usage":{"prompt_tokens":12,"completion_tokens":8}}`))
}

// answered is what the tool of the call id said to the bee.
func (g *roomProbeGateway) answered(id string) string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.have[id]
}

// The room tools a bee is given follow the range the runner was told of: the
// runner hands its say to chat_send and request_bee, so what a bee is told
// of a word shaped like a flag depends on the range it works on.
func TestTheRoomToolsOfABeeFollowTheRange(t *testing.T) {
	for _, noFlags := range []bool{false, true} {
		gw := &roomProbeGateway{}
		var change func(sr *SwarmRunner)
		if noFlags {
			change = func(sr *SwarmRunner) { sr.SetNoFlags(true) }
		}
		oneBee(t, gw, &countingSubmits{}, change)
		for id, what := range map[string]string{"chat": "chat_send", "ask": "request_bee"} {
			out := gw.answered(id)
			if out == "" {
				t.Fatalf("noFlags=%v: the bee was answered on %s", noFlags, what)
			}
			if !strings.Contains(out, "flag") {
				t.Fatalf("noFlags=%v: %s refuses the word and says why: %q", noFlags, what, out)
			}
			if noFlags && (strings.Contains(out, "submit_flag") || !strings.Contains(out, "no flag")) {
				t.Fatalf("noFlags=%v: %s speaks of a range without flags on that range: %q", noFlags, what, out)
			}
			if !noFlags && !strings.Contains(out, "call submit_flag") {
				t.Fatalf("noFlags=%v: %s sends the bee at submit_flag on a range with flags: %q", noFlags, what, out)
			}
		}
	}
}

// forbiddenGateway asks the bee, on its first turn, for a command that uses
// a technique the scope forbids ("dos") and, in the same turn, for one that
// breaks nothing. It keeps how many requests it answered.
type forbiddenGateway struct{ asks atomicInt }

func (g *forbiddenGateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	_, _ = io.ReadAll(r.Body)
	g.asks.add()
	w.Header().Set("Content-Type", "application/json")
	if g.asks.get() == 1 {
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","tool_calls":[{"id":"bad","type":"function","function":{"name":"bash","arguments":"{\"command\":\"hping3 --flood 10.0.0.11 # dos\"}"}},{"id":"fine","type":"function","function":{"name":"bash","arguments":"{\"command\":\"touch ok\"}"}}]},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":12,"completion_tokens":8}}`))
		return
	}
	_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"{\"track\":\"web\",\"difficulty\":\"easy\"}"},"finish_reason":"stop"}],"usage":{"prompt_tokens":12,"completion_tokens":8}}`))
}

// forbiddenBee runs one blitz bee through forbiddenGateway on a challenge
// whose scope forbids "dos" when forbid is set, and answers the gateway, the
// board and the bee's id.
func forbiddenBee(t *testing.T, forbid bool) (*forbiddenGateway, *board.Board, string, string, *SwarmRunner) {
	t.Helper()
	gw := &forbiddenGateway{}
	srv := httptest.NewServer(gw)
	t.Cleanup(srv.Close)
	root := t.TempDir()
	b, err := board.Open(filepath.Join(root, "hive.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = b.Close() })
	ctx := context.Background()
	if err := b.UpsertChallenge(ctx, board.Challenge{
		ID: "pentest", Title: "portal", Description: "find out what can be reached on it",
		TargetEndpoints: []string{"10.0.0.11:8443"}, Track: board.TrackWeb, Difficulty: board.DiffEasy,
		Status: board.StatusBlitz, BasePoints: 100,
	}); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	scope, err := firewall.NewScope([]string{"10.0.0.11"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if forbid {
		if invalid := scope.Forbid("dos"); len(invalid) != 0 {
			t.Fatalf("dos is a valid rule, got %q", invalid)
		}
	}
	router := llm.NewRouter([]config.ModelProfile{{ID: "fake", Tier: "fast", Model: "fake-model", BaseURL: srv.URL}}, nil)
	val := validator.New(b, arena.NewFlagLedger(b, &countingSubmits{}))
	workRoot := filepath.Join(root, "work")
	runner := NewSwarmRunner(b, router, nil, nil, val, nil, nil, scope, workRoot, "", "", 1)
	runner.SetLogf(func(string, ...any) {})
	runner.SetNoFlags(true)
	if err := runner.SpawnForStage(ctx, board.Challenge{ID: "pentest", Title: "portal", Status: board.StatusBlitz}, queen.StageDecision{Action: queen.ActionBlitz, Tier: "fast"}); err != nil {
		t.Fatalf("spawn: %v", err)
	}
	waitCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if err := runner.WaitIdle(waitCtx); err != nil {
		t.Fatalf("the bee did not end: %v", err)
	}
	runs, err := b.BeeRunsOf(ctx, "pentest")
	if err != nil || len(runs) != 1 {
		t.Fatalf("one bee ran: %v %v", runs, err)
	}
	return gw, b, runs[0].ID, workRoot, runner
}

// A call that uses a technique the operator forbade ends the bee before the
// command runs. The other call of the same turn does not run either, the
// refusal is recorded, and the bee is not taken for one that cannot work.
func TestAForbiddenTechniqueEndsTheBeeBeforeTheCommandRuns(t *testing.T) {
	gw, b, beeID, workRoot, runner := forbiddenBee(t, true)
	run, err := b.BeeRun(context.Background(), beeID)
	if err != nil || run.Outcome != "forbidden" {
		t.Fatalf("the bee's ending says it was ended on a forbidden technique: %+v %v", run, err)
	}
	if gw.asks.get() != 1 {
		t.Fatalf("the model is asked once: the bee is not asked for a last word, got %d", gw.asks.get())
	}
	counts, err := b.GuardEventCounts(context.Background(), 0)
	if err != nil || counts["forbidden_technique"] != 1 {
		t.Fatalf("the refusal is recorded once, with the other refusals of the fences: %v %v", counts, err)
	}
	// Neither command of the turn ran: the harmless one would have left a
	// file in the workspace of the bee.
	if _, err := os.Stat(filepath.Join(workRoot, "pentest", "ok")); !os.IsNotExist(err) {
		t.Fatalf("the call that broke nothing did not run either: %v", err)
	}
	// The bee ended almost at once with an empty report, and is not taken for
	// one that cannot work: the next bee on the challenge is not held back.
	if runner.holdingAfterEmptyBee("pentest") {
		t.Fatal("a bee ended on a forbidden technique does not hold the next one back")
	}
}

// Without a forbidden rule the same commands run, and the bee is asked again.
func TestWithoutAForbiddenRuleTheSameCommandsRun(t *testing.T) {
	_, b, beeID, workRoot, _ := forbiddenBee(t, false)
	run, err := b.BeeRun(context.Background(), beeID)
	if err != nil || run.Outcome == "forbidden" {
		t.Fatalf("the bee is not ended on a technique when nothing is forbidden: %+v %v", run, err)
	}
	counts, err := b.GuardEventCounts(context.Background(), 0)
	if err != nil || counts["forbidden_technique"] != 0 {
		t.Fatalf("nothing is recorded as a forbidden technique: %v %v", counts, err)
	}
	// The harmless command of the turn ran.
	if _, err := os.Stat(filepath.Join(workRoot, "pentest", "ok")); err != nil {
		t.Fatalf("the call that breaks nothing runs when nothing is forbidden: %v", err)
	}
}
