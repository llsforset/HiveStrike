package commander

import (
	"context"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/llsforset/blacklance/internal/board"
)

type stubSpawner struct {
	mu      sync.Mutex
	running map[string]int
	spawns  []StageDecision
}

func newStubSpawner() *stubSpawner {
	return &stubSpawner{running: map[string]int{}}
}

func (s *stubSpawner) SpawnForStage(_ context.Context, ch board.Challenge, dec StageDecision) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.spawns = append(s.spawns, dec)
	if dec.MaxOperators > s.running[ch.ID] {
		s.running[ch.ID] = dec.MaxOperators
	}
	return nil
}

func (s *stubSpawner) CancelChallenge(id string) {
	s.mu.Lock()
	delete(s.running, id)
	s.mu.Unlock()
}

func (s *stubSpawner) ActiveSolveChallenges() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, v := range s.running {
		if v > 0 {
			n++
		}
	}
	return n
}

func (s *stubSpawner) ActiveScoutCount() int { return 0 }
func (s *stubSpawner) RunningOperators(id string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.running[id]
}

func openBoard(t *testing.T) *board.Board {
	t.Helper()
	b, err := board.Open(filepath.Join(t.TempDir(), "cmd.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = b.Close() })
	return b
}

func TestElasticPoolStartsAtOneAndScalesOnUnclaimedIntel(t *testing.T) {
	ctx := context.Background()
	b := openBoard(t)
	now := time.Now()
	_ = b.UpsertChallenge(ctx, board.Challenge{
		ID: "c-web", Title: "Single Host Web", TargetEndpoints: []string{"http://10.0.1.5:8080"},
		Track: board.TrackWeb, Difficulty: board.DiffEasy, Status: board.StatusPending,
	})
	_ = b.UpsertChallenge(ctx, board.Challenge{
		ID: "c-net", Title: "Intranet Chain", TargetEndpoints: []string{"http://10.0.2.5:8080"},
		Track: board.TrackIntranet, Difficulty: board.DiffHard, Status: board.StatusPending,
	})

	cfg := CommanderConfig{MaxConcurrentChallenges: 3, MaxTotalOperators: 15, MaxOperatorsPerChallenge: 5}
	// 1. No unclaimed Intel yet -> starts at 1 unified Operator (no Scout/Blitz!).
	if q := ComputeElasticQuota(ctx, b, board.Challenge{ID: "c-web", TargetEndpoints: []string{"http://10.0.1.5:8080"}, Track: board.TrackWeb}, 0, 15, cfg, 1, 0, now); q != 1 {
		t.Fatalf("expected initial quota=1 with empty Intel, got %d", q)
	}

	// 2. Emit 4 distinct unclaimed Intel signals on single-host web -> caps at SingleHostOperatorCap=3.
	for i, tgt := range []string{"/login", "/upload", "/api/export", "/graphql"} {
		_, _ = b.EmitSignal(ctx, board.Signal{
			ChallengeID: "c-web", Kind: board.SigVulnLead, Target: tgt,
			Title: "lead " + tgt, PriorityBase: 2.0 - float64(i)*0.1, CreatedAt: now,
		})
	}
	if q := ComputeElasticQuota(ctx, b, board.Challenge{ID: "c-web", TargetEndpoints: []string{"http://10.0.1.5:8080"}, Track: board.TrackWeb}, 1, 14, cfg, 1, 0, now); q != 3 {
		t.Fatalf("expected single-host anti-crowding cap=3, got %d", q)
	}

	// 3. Emit 5 distinct unclaimed Intel signals on multi-host intranet -> scales to MultiHostOperatorCap=5.
	for _, tgt := range []string{"172.19.0.2:80", "172.19.0.3:22", "172.19.0.4:8080", "172.19.0.5:3306", "172.19.0.6:6379"} {
		_, _ = b.EmitSignal(ctx, board.Signal{
			ChallengeID: "c-net", Kind: board.SigInternalNet, Target: tgt,
			Title: "host " + tgt, PriorityBase: 2.5, CreatedAt: now,
		})
	}
	if q := ComputeElasticQuota(ctx, b, board.Challenge{ID: "c-net", TargetEndpoints: []string{"http://10.0.2.5:8080"}, Track: board.TrackIntranet}, 1, 14, cfg, 4, 0, now); q != 5 {
		t.Fatalf("expected multi-host cap=5, got %d", q)
	}

	// 4. Global pool cap=15 enforced cleanly when globalFree=1.
	if q := ComputeElasticQuota(ctx, b, board.Challenge{ID: "c-net", TargetEndpoints: []string{"http://10.0.2.5:8080"}, Track: board.TrackIntranet}, 1, 1, cfg, 4, 0, now); q != 2 {
		t.Fatalf("expected global pool limit running(1)+free(1)=2, got %d", q)
	}
}

func TestCommanderTickUnifiedWorkAndParkRotation(t *testing.T) {
	ctx := context.Background()
	b := openBoard(t)
	sp := newStubSpawner()
	_ = b.UpsertChallenge(ctx, board.Challenge{
		ID: "c1", Title: "Easy 1", TargetEndpoints: []string{"http://10.0.1.1:80"},
		Track: board.TrackWeb, Difficulty: board.DiffEasy, Status: board.StatusPending,
	})
	_ = b.UpsertChallenge(ctx, board.Challenge{
		ID: "c2", Title: "Easy 2", TargetEndpoints: []string{"http://10.0.1.2:80"},
		Track: board.TrackWeb, Difficulty: board.DiffEasy, Status: board.StatusPending,
	})

	cmd := New(b, nil, sp, CommanderConfig{
		MaxConcurrentChallenges:  1,
		MaxTotalOperators:        15,
		MaxOperatorsPerChallenge: 5,
		ChallengeBudget:          25 * time.Minute,
	})
	if err := cmd.Tick(ctx); err != nil {
		t.Fatalf("Tick 1: %v", err)
	}
	if sp.RunningOperators("c1") != 1 || sp.RunningOperators("c2") != 0 {
		t.Fatalf("want c1=1 c2=0, got c1=%d c2=%d", sp.RunningOperators("c1"), sp.RunningOperators("c2"))
	}
	if len(sp.spawns) == 0 || sp.spawns[0].Action != ActionWork {
		t.Fatalf("must start directly in unified ActionWork (no Scout/Blitz), got %+v", sp.spawns)
	}

	// Exhaust c1's 25m slice -> c1 parks and c2 activates in the freed slot.
	_ = b.SetActiveElapsed(ctx, "c1", int64((26 * time.Minute).Seconds()))
	if err := cmd.Tick(ctx); err != nil {
		t.Fatalf("Tick 2: %v", err)
	}
	c1, _ := b.GetChallenge(ctx, "c1")
	if c1.Status != board.StatusParked || sp.RunningOperators("c2") != 1 {
		t.Fatalf("expected c1 parked and c2 running=1, got c1.status=%s c2.running=%d", c1.Status, sp.RunningOperators("c2"))
	}
}
