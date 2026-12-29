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
		StageRemaining: 7 * time.Minute,
		Remaining:      25 * time.Minute,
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
	if runs[0].Turns != 24 {
		t.Fatalf("expected Blitz capped at 24 turns, got %d", runs[0].Turns)
	}
	if !strings.Contains(logged.String(), "budget=7m0s") {
		t.Fatalf("expected Blitz budget clamped to StageRemaining (7m0s <= 8m), log:\n%s", logged.String())
	}
}

func TestWaveRosterAndCTFTierDiversityAndNoFirstWaveTrim(t *testing.T) {
	// 1. formatWaveRoster renders compact sibling map for >=2 concurrent operators.
	roles := []board.PlanRole{
		{Role: "striker", Count: 1, Lane: "surface-enum", ScopeKey: "web:routes", Focus: "map endpoints"},
		{Role: "striker", Count: 1, Lane: "auth-session", ScopeKey: "web:jwt", Focus: "audit jwt auth"},
		{Role: "striker", Count: 1, Lane: "static-audit", ScopeKey: "src:app.py", Focus: "review source code"},
		{Role: "verifier", Count: 1, Lane: "devils-advocate", ScopeKey: "independent-audit", Focus: "challenge assumptions"},
		{Role: "striker", Count: 1, Lane: "cross-branch-synth", ScopeKey: "synth", Focus: "combine findings"},
	}
	// On live network CTF targets (localWorkspace=false, trimFirstWave=false),
	// Wave 1 keeps ALL 4 parallel lanes instead of truncating to 2!
	ordered, waveEnds := splitPlanWaves(roles, false, false)
	if len(ordered) != 5 || len(waveEnds) != 2 || waveEnds[0] != 4 || waveEnds[1] != 5 {
		t.Fatalf("expected Wave 1 to keep all 4 parallel CTF lanes before cross-branch-synth, got ordered=%d waveEnds=%v", len(ordered), waveEnds)
	}
	batch := make([]waveLaunchItem, 4)
	for i := 0; i < 4; i++ {
		batch[i] = waveLaunchItem{line: ordered[i], angle: fmt.Sprintf("plan%d", i)}
	}
	roster := formatWaveRoster(batch)
	if !strings.Contains(roster, "SQUAD WAVE ROSTER — 4 concurrent orthogonal operators") ||
		!strings.Contains(roster, "auth-session/web:jwt") ||
		!strings.Contains(roster, "devils-advocate/independent-audit") {
		t.Fatalf("unexpected wave roster:\n%s", roster)
	}

	// 2. selectCTFOperatorTier routes verifier and analytical/audit lanes to reason tier when configured.
	router := llm.NewRouter([]config.ModelProfile{
		{ID: "code-p", Tier: "code", Model: "m", BaseURL: "http://127.0.0.1:1"},
		{ID: "reason-p", Tier: "reason", Model: "m", BaseURL: "http://127.0.0.1:1"},
	}, nil)
	if got := selectCTFOperatorTier(RoleVerifier, "[LANE: devils-advocate | SCOPE: independent-audit] check", "code", router); got != "reason" {
		t.Fatalf("verifier should route to reason tier, got %s", got)
	}
	if got := selectCTFOperatorTier(RoleStriker, "[LANE: static-audit | SCOPE: src] inspect", "code", router); got != "reason" {
		t.Fatalf("static-audit lane should route to reason tier, got %s", got)
	}
	if got := selectCTFOperatorTier(RoleStriker, "[LANE: injection-rce | SCOPE: api] probe", "code", router); got != "code" {
		t.Fatalf("offensive injection-rce striker should stay on code tier, got %s", got)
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

func TestStragglerTimeoutStaysBoundedAtTenMinutesUnderScaledBudgets(t *testing.T) {
	runner := NewSquadRunner(nil, nil, nil, nil, nil, nil, nil, t.TempDir(), "", "", 4)
	runner.SetBudgetScale(1.0)
	if got := runner.stragglerTimeout(); got != 9*time.Minute {
		t.Fatalf("scale=1.0 stragglerTimeout = %s, want 9m", got)
	}
	runner.SetBudgetScale(1.25)
	if got := runner.stragglerTimeout(); got != 10*time.Minute {
		t.Fatalf("scale=1.25 stragglerTimeout = %s, want 10m cap (not 15m)", got)
	}
	runner.SetBudgetScale(1.5)
	if got := runner.stragglerTimeout(); got != 10*time.Minute {
		t.Fatalf("scale=1.5 stragglerTimeout = %s, want 10m cap", got)
	}
}
