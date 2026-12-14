package bees

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/llsforset/HiveStrike/internal/board"
	"github.com/llsforset/HiveStrike/internal/config"
	"github.com/llsforset/HiveStrike/internal/firewall"
	"github.com/llsforset/HiveStrike/internal/llm"
	"github.com/llsforset/HiveStrike/internal/queen"
)

// Bees blocked in a model call are stopped by CancelAll, and WaitIdle returns
// only once the last of them has written its final line. A shutdown that raced
// ahead of its bees would lose those writes or hit a closed database.
func TestCancelAllStopsEveryBeeAndWaitIdleWaitsForThem(t *testing.T) {
	release := make(chan struct{})
	llmSrv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	defer llmSrv.Close()
	defer close(release)

	ctx := context.Background()
	root := t.TempDir()
	b, err := board.Open(filepath.Join(root, "hive.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	scope, err := firewall.NewScope([]string{"127.0.0.1"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	router := llm.NewRouter([]config.ModelProfile{{ID: "slow", Tier: "fast", Model: "m", BaseURL: llmSrv.URL}}, nil)
	runner := NewSwarmRunner(b, router, nil, nil, nil, nil, nil, scope, filepath.Join(root, "work"), "", "", 2)
	for _, id := range []string{"c1", "c2", "c3"} {
		ch := board.Challenge{ID: id, Title: id, TargetEndpoints: []string{"http://127.0.0.1:1/"}, Status: board.StatusBlitz, BasePoints: 100}
		if err := b.UpsertChallenge(ctx, ch); err != nil {
			t.Fatal(err)
		}
		if err := runner.SpawnForStage(ctx, ch, queen.StageDecision{Action: queen.ActionBlitz, Tier: "fast"}); err != nil {
			t.Fatal(err)
		}
	}
	deadline := time.Now().Add(5 * time.Second)
	for runner.Stats().Active < 3 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if active := runner.Stats().Active; active != 3 {
		t.Fatalf("three bees should be blocked in their model call, active=%d", active)
	}
	short, cancelShort := context.WithTimeout(ctx, 200*time.Millisecond)
	if err := runner.WaitIdle(short); err == nil {
		t.Fatal("WaitIdle must not return while bees are running")
	}
	cancelShort()

	runner.CancelAll()
	idle, cancelIdle := context.WithTimeout(ctx, 5*time.Second)
	defer cancelIdle()
	if err := runner.WaitIdle(idle); err != nil {
		t.Fatalf("WaitIdle after CancelAll: %v", err)
	}
	stats := runner.Stats()
	if stats.Active != 0 || stats.Done != 3 || stats.Panics != 0 {
		t.Fatalf("every bee must have returned cleanly: %+v", stats)
	}
	if stats.Launched["blitz"] != 3 || stats.Launched[""] != 0 {
		t.Fatalf("bees are counted under their final role: %+v", stats.Launched)
	}
	for _, id := range []string{"c1", "c2", "c3"} {
		if stats.LaunchedByChallenge[id] != 1 {
			t.Fatalf("one bee per challenge expected: %+v", stats.LaunchedByChallenge)
		}
	}
	// Nothing is left to cancel: a second stop is a no-op.
	runner.CancelAll()
	if err := runner.WaitIdle(idle); err != nil {
		t.Fatalf("WaitIdle on an idle runner: %v", err)
	}
}

// A model that answers at once with an empty report must not be relaunched on
// every tick: each relaunch spends tokens and puts nothing on the board. The
// next bee on that challenge waits, longer each time in a row, and a bee that
// does report something ends the wait.
func TestEmptyBeeHoldsTheNextOne(t *testing.T) {
	old := emptyBeePause
	emptyBeePause = 200 * time.Millisecond
	defer func() { emptyBeePause = old }()

	var report atomic.Value
	report.Store(`{"facts":[],"signals":[],"dead_ends":[],"flags":[]}`)
	llmSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":` + strconv.Quote(report.Load().(string)) + `},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":5}}`))
	}))
	defer llmSrv.Close()

	ctx := context.Background()
	root := t.TempDir()
	b, err := board.Open(filepath.Join(root, "hive.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	scope, err := firewall.NewScope([]string{"127.0.0.1"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	router := llm.NewRouter([]config.ModelProfile{{ID: "fast", Tier: "fast", Model: "m", BaseURL: llmSrv.URL}}, nil)
	runner := NewSwarmRunner(b, router, nil, nil, nil, nil, nil, scope, filepath.Join(root, "work"), "", "", 2)
	runner.SetLogf(func(string, ...any) {})
	ch := board.Challenge{ID: "c1", Title: "c1", TargetEndpoints: []string{"http://127.0.0.1:1/"}, Status: board.StatusBlitz,
		Track: board.TrackWeb, Difficulty: board.DiffEasy, BasePoints: 100}
	if err := b.UpsertChallenge(ctx, ch); err != nil {
		t.Fatal(err)
	}
	dec := queen.StageDecision{Action: queen.ActionBlitz, Tier: "fast"}
	spawn := func(wantLaunched int) {
		t.Helper()
		if err := runner.SpawnForStage(ctx, ch, dec); err != nil {
			t.Fatal(err)
		}
		deadline := time.Now().Add(5 * time.Second)
		for runner.Stats().Done < wantLaunched && time.Now().Before(deadline) {
			time.Sleep(5 * time.Millisecond)
		}
		if got := runner.Stats().Launched["blitz"]; got != wantLaunched || runner.Stats().Done != wantLaunched {
			t.Fatalf("launched=%d done=%d, want %d and %d", got, runner.Stats().Done, wantLaunched, wantLaunched)
		}
	}
	// waitHold returns once the hold after an empty bee is over, and how long
	// it still lasted.
	waitHold := func() time.Duration {
		t.Helper()
		started := time.Now()
		deadline := started.Add(5 * time.Second)
		for runner.holdingAfterEmptyBee("c1") && time.Now().Before(deadline) {
			time.Sleep(5 * time.Millisecond)
		}
		if runner.holdingAfterEmptyBee("c1") {
			t.Fatal("the hold after an empty bee never ended")
		}
		return time.Since(started)
	}
	// Each empty bee in a row holds the next one twice as long.
	for n, want := 1, 1; n <= 3; n, want = n+1, want*2 {
		spawn(n)
		if err := runner.SpawnForStage(ctx, ch, dec); err != nil || runner.Stats().Launched["blitz"] != n {
			t.Fatalf("after empty bee %d the next one must wait: launched=%d err=%v", n, runner.Stats().Launched["blitz"], err)
		}
		if waited, expected := waitHold(), time.Duration(want)*emptyBeePause; waited*4 < expected*3 || waited > expected*3/2 {
			t.Fatalf("hold %d should last about %s, it lasted %s", n, expected, waited)
		}
	}
	// A bee that reports a fact is not empty, and it ends the wait.
	art, err := b.AddArtifact(ctx, board.Artifact{ChallengeID: "c1", Kind: "command_output", FilePath: filepath.Join(root, "a.log"), SHA256: "00", SizeBytes: 1})
	if err != nil {
		t.Fatal(err)
	}
	report.Store(`{"facts":[{"kind":"service","title":"nginx","summary":"1.25","artifact_id":"` + art + `"}],"signals":[],"dead_ends":[],"flags":[]}`)
	spawn(4)
	if runner.holdingAfterEmptyBee("c1") {
		t.Fatal("a bee that reported something must end the wait")
	}
	spawn(5)
}
