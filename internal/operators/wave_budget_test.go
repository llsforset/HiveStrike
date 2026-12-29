package operators

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/llsforset/blacklance/internal/arena"
	"github.com/llsforset/blacklance/internal/board"
	"github.com/llsforset/blacklance/internal/commander"
	"github.com/llsforset/blacklance/internal/config"
	"github.com/llsforset/blacklance/internal/llm"
	"github.com/llsforset/blacklance/internal/rtk"
	"github.com/llsforset/blacklance/internal/runtime"
	"github.com/llsforset/blacklance/internal/validator"
)

func TestCommanderScheduledBlitzIsHardCappedAt5mAnd15Turns(t *testing.T) {
	var calls atomic.Int32
	llmSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []struct {
				Content string `json:"content"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		w.Header().Set("Content-Type", "application/json")
		// If conclude note arrived, return final JSON.
		if len(req.Messages) > 0 && strings.Contains(req.Messages[len(req.Messages)-1].Content, "Emit your final JSON") {
			fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"{\"track\":\"web\",\"difficulty\":\"easy\",\"facts\":[],\"signals\":[],\"dead_ends\":[],\"flags\":[]}"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1}}`)
			return
		}
		calls.Add(1)
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","tool_calls":[{"id":"c1","type":"function","function":{"name":"board_read","arguments":"{}"}}]},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":1,"completion_tokens":1}}`)
	}))
	defer llmSrv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	root := t.TempDir()
	b, err := board.Open(filepath.Join(root, "lance.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer b.Close()

	ch := board.Challenge{
		ID: "blitz-cap", Title: "easy web", Description: "test cap",
		TargetEndpoints: []string{"127.0.0.1:9"}, AllowedCIDRs: []string{"127.0.0.1/32"},
		Track: board.TrackWeb, Difficulty: board.DiffEasy, Status: board.StatusBlitz, BasePoints: 100,
	}
	if err := b.UpsertChallenge(ctx, ch); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	var logged strings.Builder
	router := llm.NewRouter([]config.ModelProfile{{ID: "fake", Tier: "code", Model: "fake-model", BaseURL: llmSrv.URL}}, nil)
	runner := NewSquadRunner(b, router, rtk.NewFilter(b, filepath.Join(root, "artifacts"), 4000), nil, validator.New(b, arena.NewFlagLedger(b, &countingArena{})), nil, nil, filepath.Join(root, "work"), "", "", 2)
	runner.SetBudgetScale(1.5) // raw Blitz budget would be 13m30s without BlitzMaxRunBudget
	runner.SetLogf(func(format string, args ...any) { fmt.Fprintf(&logged, format, args...) })

	dec := commander.StageDecision{
		Action:         commander.ActionBlitz,
		Tier:           "code",
		StageRemaining: 4 * time.Minute,
		Remaining:      16 * time.Minute,
	}
	if err := runner.SpawnForStage(ctx, ch, dec); err != nil {
		t.Fatalf("spawn: %v", err)
	}
	if err := runner.WaitIdle(ctx); err != nil {
		t.Fatalf("wait: %v", err)
	}
	runs, err := b.OperatorRunsOf(ctx, ch.ID)
	if err != nil || len(runs) != 1 {
		t.Fatalf("expected 1 run, got %+v (err=%v)", runs, err)
	}
	if runs[0].Turns != 15 {
		t.Fatalf("expected Blitz capped at 15 turns, got %d", runs[0].Turns)
	}
	if !strings.Contains(logged.String(), "budget=4m0s") {
		t.Fatalf("expected Blitz budget clamped to StageRemaining (4m0s <= 5m), log:\n%s", logged.String())
	}
}

func TestWaveStragglerReaperStopsZeroOutputStragglerAndSparesBreakthrough(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	b, err := board.Open(filepath.Join(root, "lance.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer b.Close()
	if err := b.UpsertChallenge(ctx, board.Challenge{ID: "strag", Title: "strag", Status: board.StatusSquad}); err != nil {
		t.Fatalf("upsert: %v", err)
	}

	runner := NewSquadRunner(b, nil, nil, nil, nil, nil, nil, root, "", "", 4)
	runner.SetStragglerTimeout(50 * time.Millisecond)

	sess := runtime.NewSession(runtime.SessionConfig{ChallengeID: "strag", OperatorID: "op_slow"})
	var logs strings.Builder
	runner.SetLogf(func(format string, args ...any) { fmt.Fprintf(&logs, format, args...) })

	start := time.Now().Add(-time.Second)
	runner.mu.Lock()
	runner.running["strag"] = 1
	runner.sessions["strag"] = map[string]*runtime.Session{"op_slow": sess}
	runner.waveOf["strag"] = waveState{startedAt: start, launched: 3, baseSubstantive: 0}
	runner.mu.Unlock()

	// Case 1: substantive breakthrough landed during the wave -> straggler is spared.
	artID, err := b.AddArtifact(ctx, board.Artifact{ChallengeID: "strag", Kind: "cmd", FilePath: filepath.Join(root, "a.log"), SHA256: "11", SizeBytes: 2})
	if err != nil {
		t.Fatalf("artifact: %v", err)
	}
	factID, err := b.AddFact(ctx, board.Fact{
		ChallengeID: "strag", Kind: "cred", Title: "admin JWT secret recovered",
		Summary: "secret=abc", EvidenceArtifactID: artID, CreatorOperator: "op_fast",
	})
	if err != nil || factID == "" {
		t.Fatalf("add fact: %v", err)
	}
	runner.ReapStragglers(time.Now())
	if strings.Contains(logs.String(), "wave straggler soft-stop") {
		t.Fatalf("must NOT stop straggler when wave achieved substantive breakthrough:\n%s", logs.String())
	}

	// Case 2: wave started AFTER that breakthrough (baseSubstantive=1) and produced only noisy notes -> straggler soft-stopped.
	_, _ = b.AddFact(ctx, board.Fact{
		ChallengeID: "strag", Kind: "note", Title: "checked /robots.txt",
		Summary: "200 OK", EvidenceArtifactID: artID, CreatorOperator: "op_fast2",
	})
	runner.mu.Lock()
	runner.waveOf["strag"] = waveState{startedAt: start, launched: 3, baseSubstantive: 1}
	runner.mu.Unlock()

	runner.ReapStragglers(time.Now())
	if !strings.Contains(logs.String(), "wave straggler soft-stop chal=strag operator=op_slow") {
		t.Fatalf("expected straggler soft-stop when 0 new L2/L3 output landed, got:\n%s", logs.String())
	}
}
