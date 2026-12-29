package operators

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

	"github.com/llsforset/blacklance/internal/arena"
	"github.com/llsforset/blacklance/internal/board"
	"github.com/llsforset/blacklance/internal/commander"
	"github.com/llsforset/blacklance/internal/config"
	"github.com/llsforset/blacklance/internal/llm"
	"github.com/llsforset/blacklance/internal/rtk"
	"github.com/llsforset/blacklance/internal/validator"
)

// A range that takes no flag (a penetration test): the operator is not offered
// submit_flag, its prompt does not tell it to call the tool, and nothing is
// sent to a platform.

// lookAlikeGateway is a model gateway that writes down the tools and the
// system prompt of the first request it answers. It asks the operator once to
// call submit_flag with a flag that is on the board (flagOnBoard wrote it
// into an artifact), the way a model does that believes there is one; then
// it answers with a final report, so the operator ends.
type lookAlikeGateway struct {
	mu     sync.Mutex
	tools  []string
	system string
	// first is the first user message of the first request: it holds the
	// mission the operator was sent with.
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

// firstMission is the line of the mission in the operator's first prompt.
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

// oneOperator runs one blitz operator of one challenge through the gateway and waits
// for it to end.
func oneOperator(t *testing.T, gateway http.Handler, platform *countingSubmits, change func(sr *SquadRunner)) {
	t.Helper()
	srv := httptest.NewServer(gateway)
	t.Cleanup(srv.Close)
	root := t.TempDir()
	b, err := board.Open(filepath.Join(root, "lance.db"))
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
	runner := NewSquadRunner(b, router, rtk.NewFilter(b, filepath.Join(root, "artifacts"), 4000), nil, val, nil, nil, filepath.Join(root, "work"), "", "", 1)
	runner.SetLogf(func(string, ...any) {})
	if change != nil {
		change(runner)
	}
	if err := runner.SpawnForStage(ctx, ch, commander.StageDecision{Action: commander.ActionBlitz, Tier: "fast"}); err != nil {
		t.Fatalf("spawn: %v", err)
	}
	waitCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if err := runner.WaitIdle(waitCtx); err != nil {
		t.Fatalf("the operator did not end: %v", err)
	}
}

// On a range that takes no flag the operator is not offered submit_flag, its
// prompt does not tell it to call the tool, and nothing is sent anywhere.
func TestNoFlagToolOnARangeThatTakesNoFlag(t *testing.T) {
	gw, platform := &lookAlikeGateway{}, &countingSubmits{}
	oneOperator(t, gw, platform, func(sr *SquadRunner) { sr.SetNoFlags(true) })
	tools, system := gw.seen()
	if len(tools) == 0 {
		t.Fatal("the operator was offered no tool at all: the gateway saw no request")
	}
	if slices.Contains(tools, "submit_flag") {
		t.Fatalf("submit_flag is not offered on this range, got %v", tools)
	}
	if strings.Contains(system, "submit_flag") {
		t.Fatalf("the prompt does not send the operator at submit_flag on this range: %q", system)
	}
	if n := platform.asked.get(); n != 0 {
		t.Fatalf("nothing is sent to a platform on this range, got %d", n)
	}
}

// On a range that takes flags the operator is offered submit_flag and told to use
// it, as before.
func TestTheFlagToolStaysOnARangeThatTakesFlags(t *testing.T) {
	gw, platform := &lookAlikeGateway{}, &countingSubmits{}
	oneOperator(t, gw, platform, nil)
	tools, system := gw.seen()
	if !slices.Contains(tools, "submit_flag") {
		t.Fatalf("submit_flag is offered on a range that takes flags, got %v", tools)
	}
	if !strings.Contains(system, "submit_flag") {
		t.Fatalf("the prompt tells the operator to call submit_flag on a range that takes flags: %q", system)
	}
	if n := platform.asked.get(); n != 1 {
		t.Fatalf("the flag the operator handed in is sent to the platform once, got %d", n)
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
	sr.flagsSeenIn([]string{"flag{seen_in_output}"}, artID, board.Challenge{ID: "c01"}, "op_1", nil)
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

// On a range that takes no flag the mission of a blitz operator names no flag:
// it is sent at the goals of the target.
func TestTheBlitzMissionNamesNoFlagOnARangeThatTakesNoFlag(t *testing.T) {
	for _, on := range []bool{true, false} {
		gw, platform := &lookAlikeGateway{}, &countingSubmits{}
		var change func(sr *SquadRunner)
		if !on {
			change = func(sr *SquadRunner) { sr.SetNoFlags(true) }
		}
		oneOperator(t, gw, platform, change)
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
// in the room on every range. On a range that takes flags the operator is sent at
// submit_flag; on one that takes none it has no such tool, and is told to
// leave the word out and go by the goals.
func TestWhatAOperatorIsToldOfAFlagShapedWordFollowsTheRange(t *testing.T) {
	b, err := board.Open(filepath.Join(t.TempDir(), "lance.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = b.Close() })
	if err := b.UpsertChallenge(context.Background(), board.Challenge{ID: "c1", Title: "t", Status: board.StatusSquad}); err != nil {
		t.Fatal(err)
	}
	for _, noFlags := range []bool{false, true} {
		chat := &chatSendTool{board: b, challenge: "c1", operatorID: "op_a", role: "exploit", noFlags: noFlags}
		ask := &requestOperatorTool{board: b, challenge: "c1", operatorID: "op_a", role: "exploit", noFlags: noFlags}
		for name, out := range map[string]string{
			"chat_send":        toolOut(t, chat, `{"kind":"finding","body":"the page shows flag{looks_like_one}"}`),
			"request_operator": toolOut(t, ask, `{"role":"pivot","reason":"a session for flag{looks_like_one}"}`),
		} {
			if !strings.Contains(out, "flag") {
				t.Fatalf("%s: the message is refused and says why: %q", name, out)
			}
			if noFlags && strings.Contains(out, "submit_flag") {
				t.Fatalf("%s: on a range that takes no flag the operator is not sent at submit_flag: %q", name, out)
			}
			if !noFlags && !strings.Contains(out, "call submit_flag") {
				t.Fatalf("%s: on a range that takes flags the operator is told to call submit_flag: %q", name, out)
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

// roomProbeGateway asks the operator, on its first turn, to say a word shaped like
// a flag in the room and to ask for a operator with the same word; it keeps what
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
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","tool_calls":[{"id":"chat","type":"function","function":{"name":"chat_send","arguments":"{\"kind\":\"finding\",\"body\":\"the page shows flag{looks_like_one}\"}"}},{"id":"ask","type":"function","function":{"name":"request_operator","arguments":"{\"role\":\"pivot\",\"reason\":\"a session for flag{looks_like_one}\"}"}}]},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":12,"completion_tokens":8}}`))
		return
	}
	_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"{\"track\":\"web\",\"difficulty\":\"easy\"}"},"finish_reason":"stop"}],"usage":{"prompt_tokens":12,"completion_tokens":8}}`))
}

// answered is what the tool of the call id said to the operator.
func (g *roomProbeGateway) answered(id string) string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.have[id]
}

// The room tools a operator is given follow the range the runner was told of: the
// runner hands its say to chat_send and request_operator, so what a operator is told
// of a word shaped like a flag depends on the range it works on.
func TestTheRoomToolsOfAOperatorFollowTheRange(t *testing.T) {
	for _, noFlags := range []bool{false, true} {
		gw := &roomProbeGateway{}
		var change func(sr *SquadRunner)
		if noFlags {
			change = func(sr *SquadRunner) { sr.SetNoFlags(true) }
		}
		oneOperator(t, gw, &countingSubmits{}, change)
		for id, what := range map[string]string{"chat": "chat_send", "ask": "request_operator"} {
			out := gw.answered(id)
			if out == "" {
				t.Fatalf("noFlags=%v: the operator was answered on %s", noFlags, what)
			}
			if !strings.Contains(out, "flag") {
				t.Fatalf("noFlags=%v: %s refuses the word and says why: %q", noFlags, what, out)
			}
			if noFlags && (strings.Contains(out, "submit_flag") || !strings.Contains(out, "no flag")) {
				t.Fatalf("noFlags=%v: %s speaks of a range without flags on that range: %q", noFlags, what, out)
			}
			if !noFlags && !strings.Contains(out, "call submit_flag") {
				t.Fatalf("noFlags=%v: %s sends the operator at submit_flag on a range with flags: %q", noFlags, what, out)
			}
		}
	}
}
