package bees

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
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

type countingArena struct {
	submits int
	flag    string
}

func (a *countingArena) ListChallenges(context.Context) ([]board.Challenge, error) { return nil, nil }
func (a *countingArena) SubmitFlag(_ context.Context, _, flag string) (bool, string, error) {
	a.submits++
	a.flag = flag
	return flag == "flag{e2e_local_ok}", "ok", nil
}
func (a *countingArena) UnlockHint(context.Context, string) (string, error) { return "", nil }
func (a *countingArena) PollOperatorMessages(context.Context) ([]arena.OperatorMessage, error) {
	return nil, nil
}

// A bee is never sent at a challenge that has no target to work on. On a
// range that starts its targets the address exists only once the target is
// running. In the first real run two scouts were sent before their target
// was started; each was told "Targets: " and nothing else, and spent its
// eight turns looking for a target on the engine's own machine.
//
// The queen asks for the target before it sends a bee (queen.SetStartsTargets).
// This is the last fence behind it: the runner itself sends no bee of a range
// that starts targets at a challenge whose target is not running, whoever
// asks and for whatever reason.
func TestNoBeeIsSentAtAChallengeWhoseTargetIsNotRunning(t *testing.T) {
	// asked is how many times the model was called. It is written from the
	// server's goroutine and read from the test's.
	var mu sync.Mutex
	asked := 0
	llmSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		asked++
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"{}"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1}}`)
	}))
	defer llmSrv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	root := t.TempDir()
	b, err := board.Open(filepath.Join(root, "hive.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer b.Close()
	// The challenge as the range lists it before its target is started:
	// no address.
	ch := board.Challenge{ID: "a-05", Title: "unclassified", Status: board.StatusPending, BasePoints: 100}
	if err := b.UpsertChallenge(ctx, ch); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	scope, err := firewall.NewScope(nil, nil)
	if err != nil {
		t.Fatalf("scope: %v", err)
	}
	var logged strings.Builder
	router := llm.NewRouter([]config.ModelProfile{{ID: "fake", Tier: "fast", Model: "fake-model", BaseURL: llmSrv.URL}}, nil)
	runner := NewSwarmRunner(b, router, rtk.NewFilter(b, filepath.Join(root, "artifacts"), 4000), nil, validator.New(b, arena.NewFlagLedger(b, &countingArena{})), nil, nil, scope, filepath.Join(root, "work"), "", "", 1)
	runner.SetStartsTargets(true)
	runner.SetLogf(func(format string, args ...any) { fmt.Fprintf(&logged, format, args...) })

	for i := 0; i < 6; i++ {
		for _, action := range []string{"scout", "blitz"} {
			if err := runner.SpawnForStage(ctx, ch, queen.StageDecision{Action: queen.StageAction(action), Tier: "fast"}); err != nil {
				t.Fatalf("spawn %s: %v", action, err)
			}
		}
	}
	if err := runner.WaitIdle(ctx); err != nil {
		t.Fatalf("wait: %v", err)
	}
	mu.Lock()
	askedBefore := asked
	mu.Unlock()
	runs, err := b.BeeRunsOf(ctx, "a-05")
	if err != nil {
		t.Fatalf("bee runs: %v", err)
	}
	if len(runs) != 0 || askedBefore != 0 {
		t.Fatalf("no bee may be sent at a challenge whose target is not running: %d bees were started and the model was asked %d times", len(runs), askedBefore)
	}
	if n := strings.Count(logged.String(), "a-05 has no target to work on"); n != 1 {
		t.Fatalf("the refusal is written to the log once, however many times a bee is asked for, got %d times:\n%s", n, logged.String())
	}

	// The target is started: its address is on the board and in the scope.
	// The same scout goes out now.
	started, err := b.GetChallenge(ctx, "a-05")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	started.TargetEndpoints = []string{"10.0.167.224:80"}
	if err := b.SetTargetEndpoints(ctx, "a-05", started.TargetEndpoints); err != nil {
		t.Fatalf("set endpoints: %v", err)
	}
	scope.SetChallengeHosts("a-05", []string{"10.0.167.224"})
	if err := runner.SpawnForStage(ctx, *started, queen.StageDecision{Action: queen.ActionScout, Tier: "fast"}); err != nil {
		t.Fatalf("spawn after the start: %v", err)
	}
	if err := runner.WaitIdle(ctx); err != nil {
		t.Fatalf("wait: %v", err)
	}
	runs, err = b.BeeRunsOf(ctx, "a-05")
	if err != nil {
		t.Fatalf("bee runs after the start: %v", err)
	}
	mu.Lock()
	askedAfter := asked
	mu.Unlock()
	if len(runs) != 1 || askedAfter == 0 {
		t.Fatalf("once its target runs, a scout of the challenge is sent: %d bees were started and the model was asked %d times", len(runs), askedAfter)
	}
}

func TestBlitzSolvesLocalTargetOnce(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "flag{e2e_local_ok}\n")
	}))
	defer target.Close()
	targetURL, err := url.Parse(target.URL)
	if err != nil {
		t.Fatalf("target url: %v", err)
	}

	llmSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{
			"choices":[{"message":{"role":"assistant","tool_calls":[{"id":"c1","type":"function","function":{"name":"bash","arguments":"{\"command\":\"curl -fsS %s\"}"}}]},"finish_reason":"tool_calls"}],
			"usage":{"prompt_tokens":12,"completion_tokens":8}
		}`, target.URL)
	}))
	defer llmSrv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	root := t.TempDir()
	b, err := board.Open(filepath.Join(root, "hive.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer b.Close()
	ch := board.Challenge{
		ID: "e2e", Title: "local", Description: "read the flag",
		TargetEndpoints: []string{target.URL}, AllowedCIDRs: []string{targetURL.Hostname() + "/32"},
		Track: board.TrackWeb, Difficulty: board.DiffEasy, Status: board.StatusBlitz, BasePoints: 100,
	}
	if err := b.UpsertChallenge(ctx, ch); err != nil {
		t.Fatalf("upsert: %v", err)
	}

	scope, err := firewall.NewScope([]string{targetURL.Hostname()}, nil)
	if err != nil {
		t.Fatalf("scope: %v", err)
	}
	proxy, err := firewall.StartScopeProxy("127.0.0.1:0", scope)
	if err != nil {
		t.Fatalf("proxy: %v", err)
	}
	defer proxy.Close()

	arenaFake := &countingArena{}
	router := llm.NewRouter([]config.ModelProfile{{
		ID: "fake", Tier: "fast", Model: "fake-model", BaseURL: llmSrv.URL,
	}}, nil)
	filter := rtk.NewFilter(b, filepath.Join(root, "artifacts"), 4000)
	val := validator.New(b, arena.NewFlagLedger(b, arenaFake))
	runner := NewSwarmRunner(b, router, filter, nil, val, nil, nil, scope, filepath.Join(root, "work"), "http://"+proxy.Addr(), "", 1)
	if err := runner.SpawnForStage(ctx, ch, queen.StageDecision{Action: queen.ActionBlitz, Tier: "fast"}); err != nil {
		t.Fatalf("spawn: %v", err)
	}

	deadline := time.Now().Add(15 * time.Second)
	var got *board.Challenge
	for time.Now().Before(deadline) {
		got, err = b.GetChallenge(ctx, "e2e")
		if err == nil && got.Status == board.StatusSolved {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if got == nil || got.Status != board.StatusSolved || got.FlagSubmitted != "flag{e2e_local_ok}" {
		t.Fatalf("challenge not solved: %+v err=%v", got, err)
	}
	if arenaFake.submits != 1 || arenaFake.flag != "flag{e2e_local_ok}" {
		t.Fatalf("flag submit count=%d flag=%q", arenaFake.submits, arenaFake.flag)
	}
}

// A bee runs on the budget of its role as the swarm scaled it, and not on
// the base budget of the registry. A fake model asks for one tool after
// another and never reports, so the bee ends on its turns: how many it ran
// is the turn limit it was sent with. At the default scale a blitz bee has
// twice the turns it had at first (twenty-eight), which on a real target it
// used up while it was still working through what it had found.
// A bee is bound by its time alone. It used to be stopped by its number of
// turns, which was the base of its role times the budget scale: in the second
// real run the scout ended on its sixteenth turn with half its time left,
// and each blitz bee on its fifty-sixth. Here the model asks for its tool
// ninety times, more turns than a blitz bee was ever given, and the bee must
// get through all of them and end on its own last word. The line it leaves
// on names its time, which is still the base of its role times the scale,
// and no number of turns.
func TestABeeRunsOnTheScaledTimeOfItsRole(t *testing.T) {
	for _, c := range []struct {
		name     string
		scale    float64
		wantLine string
	}{
		{"the default scale", 0, "budget=18m0s"},
		{"the scale the swarm had at first", 1, "budget=9m0s"},
		{"a scale of three", 3, "budget=27m0s"},
	} {
		t.Run(c.name, func(t *testing.T) {
			var calls sync.Map
			llmSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var req struct {
					Stream bool `json:"stream"`
				}
				_ = json.NewDecoder(r.Body).Decode(&req)
				n, _ := calls.LoadOrStore("n", new(int32))
				w.Header().Set("Content-Type", "application/json")
				// Ninety tool calls, more turns than a blitz bee was ever given
				// (28 at a scale of one, 84 at three), then its last word.
				if atomic.AddInt32(n.(*int32), 1) > 90 {
					fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"{\"track\":\"web\",\"difficulty\":\"easy\",\"facts\":[],\"signals\":[],\"dead_ends\":[],\"flags\":[]}"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1}}`)
					return
				}
				fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","tool_calls":[{"id":"c1","type":"function","function":{"name":"board_read","arguments":"{}"}}]},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":1,"completion_tokens":1}}`)
			}))
			defer llmSrv.Close()

			ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
			defer cancel()
			root := t.TempDir()
			b, err := board.Open(filepath.Join(root, "hive.db"))
			if err != nil {
				t.Fatalf("open: %v", err)
			}
			defer b.Close()
			// The challenge as a range that lists its addresses holds it:
			// the bee is sent without a gate.
			ch := board.Challenge{
				ID: "turns", Title: "local", Description: "read the board",
				TargetEndpoints: []string{"127.0.0.1:9"}, AllowedCIDRs: []string{"127.0.0.1/32"},
				Track: board.TrackWeb, Difficulty: board.DiffEasy, Status: board.StatusBlitz, BasePoints: 100,
			}
			if err := b.UpsertChallenge(ctx, ch); err != nil {
				t.Fatalf("upsert: %v", err)
			}
			scope, err := firewall.NewScope([]string{"127.0.0.1"}, nil)
			if err != nil {
				t.Fatalf("scope: %v", err)
			}
			var logged strings.Builder
			router := llm.NewRouter([]config.ModelProfile{{ID: "fake", Tier: "fast", Model: "fake-model", BaseURL: llmSrv.URL}}, nil)
			runner := NewSwarmRunner(b, router, rtk.NewFilter(b, filepath.Join(root, "artifacts"), 4000), nil, validator.New(b, arena.NewFlagLedger(b, &countingArena{})), nil, nil, scope, filepath.Join(root, "work"), "", "", 1)
			runner.SetBudgetScale(c.scale)
			runner.SetLogf(func(format string, args ...any) { fmt.Fprintf(&logged, format, args...) })
			if err := runner.SpawnForStage(ctx, ch, queen.StageDecision{Action: queen.ActionBlitz, Tier: "fast"}); err != nil {
				t.Fatalf("spawn: %v", err)
			}
			if err := runner.WaitIdle(ctx); err != nil {
				t.Fatalf("wait: %v", err)
			}
			// The bee got through all ninety calls, and its last word is the
			// ninety-first turn: no number of turns stopped it, and it ended
			// on its own last word and not on its time.
			runs, err := b.BeeRunsOf(ctx, "turns")
			if err != nil || len(runs) != 1 || runs[0].Turns != 91 || runs[0].Outcome != "completed" {
				t.Fatalf("the board must hold one run of 91 turns that completed, got %+v (err %v)", runs, err)
			}
			if !strings.Contains(logged.String(), "reason=completed") {
				t.Fatalf("the bee did not end on its own last word:\n%s", logged.String())
			}
			// The line the bee left on names its time, and no number of turns.
			start := ""
			for _, line := range strings.Split(logged.String(), "\n") {
				if strings.Contains(line, "[bee] start") {
					start = line
				}
			}
			if !strings.Contains(start, c.wantLine) {
				t.Fatalf("the start line of the bee does not say %s:\n%s", c.wantLine, start)
			}
			if strings.Contains(start, "max_turns") {
				t.Fatalf("a bee is bound by its time alone; its start line still speaks of turns:\n%s", start)
			}
		})
	}
}
