package bees

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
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
