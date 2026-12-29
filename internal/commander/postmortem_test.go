package commander

import (
	"context"
	"testing"
	"time"

	"github.com/llsforset/blacklance/internal/board"
)

func TestEndgameROISortDeprioritizationAndStickyMultiFlag(t *testing.T) {
	ctx := context.Background()
	b := openCommanderBoard(t)
	for _, c := range []board.Challenge{
		{ID: "low", Title: "c-03", Track: board.TrackWeb, Difficulty: board.DiffHard, Status: board.StatusParked, BasePoints: 100},
		{ID: "high", Title: "b-02", Track: board.TrackWeb, Difficulty: board.DiffHard, Status: board.StatusParked, BasePoints: 1800},
		{ID: "broken", Title: "e3-04", Track: board.TrackWeb, Difficulty: board.DiffHard, Status: board.StatusParked, BasePoints: 500},
	} {
		_ = b.UpsertChallenge(ctx, c)
		_ = b.AddActiveElapsed(ctx, c.ID, int64((30 * time.Minute).Seconds()))
	}
	// Two distinct operators mark "broken" as broken build.
	if _, err := b.AddFact(ctx, board.Fact{ChallengeID: "broken", Kind: "note", Title: "broken build", Summary: "uncaught 500 on pass arm", EvidenceArtifactID: "art_1", CreatorOperator: "operator1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := b.AddFact(ctx, board.Fact{ChallengeID: "broken", Kind: "note", Title: "target is broken", Summary: "confirmed unsat", EvidenceArtifactID: "art_2", CreatorOperator: "operator2"}); err != nil {
		t.Fatal(err)
	}

	sp := &recordSpawner{}
	q := New(b, nil, sp, CommanderConfig{MaxConcurrentChallenges: 2, ChallengeBudget: 15 * time.Minute})
	q.SetFlagCount(func(id string) int {
		if id == "high" {
			return 6
		}
		return 1
	})
	if err := q.Tick(ctx, time.Now(), 0); err != nil {
		t.Fatal(err)
	}
	chHigh, _ := b.GetChallenge(ctx, "high")
	chLow, _ := b.GetChallenge(ctx, "low")
	chBroken, _ := b.GetChallenge(ctx, "broken")
	if chHigh.Status == board.StatusParked || chLow.Status == board.StatusParked {
		t.Fatalf("expected high and low unfrozen before broken; got high=%s low=%s broken=%s", chHigh.Status, chLow.Status, chBroken.Status)
	}
	if chBroken.Status != board.StatusParked {
		t.Fatalf("expected broken challenge to stay parked behind healthy ones, got %s", chBroken.Status)
	}
	if chHigh.BudgetBonusSec < int64((25 * time.Minute).Seconds()) {
		t.Fatalf("expected multi-flag sticky slice >=25m, got %ds", chHigh.BudgetBonusSec)
	}
}

func TestSolvedChallengeReleasesTarget(t *testing.T) {
	ctx := context.Background()
	b := openCommanderBoard(t)
	_ = b.UpsertChallenge(ctx, board.Challenge{
		ID: "b-03", Title: "t", Status: board.StatusSolved, TargetEndpoints: []string{"10.0.164.194:80"},
	})
	var released []string
	q := New(b, nil, &recordSpawner{}, CommanderConfig{MaxConcurrentChallenges: 3})
	q.SetReleaser(func(_ context.Context, id string) error {
		released = append(released, id)
		return nil
	})
	if err := q.Tick(ctx, time.Now(), 0); err != nil {
		t.Fatal(err)
	}
	if len(released) != 1 || released[0] != "b-03" {
		t.Fatalf("expected solved b-03 to be released, got %v", released)
	}
}

func TestTailEndSliceSkipsSpawningNewOperators(t *testing.T) {
	ctx := context.Background()
	b := openCommanderBoard(t)
	_ = b.UpsertChallenge(ctx, board.Challenge{ID: "a-03", Title: "t", Track: board.TrackWeb, Difficulty: board.DiffHard, Status: board.StatusSquad})
	// 15m budget, 14m20s elapsed -> 40s left (< 120s minSpawn).
	_ = b.AddActiveElapsed(ctx, "a-03", int64((14*time.Minute + 20*time.Second).Seconds()))
	sp := &recordSpawner{}
	q := New(b, nil, sp, CommanderConfig{MaxConcurrentChallenges: 3, ChallengeBudget: 15 * time.Minute})
	if err := q.Tick(ctx, time.Now(), 0); err != nil {
		t.Fatal(err)
	}
	ch, _ := b.GetChallenge(ctx, "a-03")
	if ch.Status != board.StatusParked {
		t.Fatalf("expected a-03 parked early when only 40s left, got %s (spawned=%d)", ch.Status, len(sp.actions))
	}
	if len(sp.actions) != 0 {
		t.Fatalf("must not spawn new operators with 40s left, spawned %d", len(sp.actions))
	}
}

func TestPerChallengeReasonFloorPreventsStarvation(t *testing.T) {
	ctx := context.Background()
	b := openCommanderBoard(t)
	_ = b.UpsertChallenge(ctx, board.Challenge{ID: "a-18", Title: "t", Track: board.TrackWeb, Difficulty: board.DiffHard, Status: board.StatusSquad})
	_ = b.RecordTokenUsage(ctx, board.TokenUsageEntry{ChallengeID: "a-18", OperatorID: "b1", Tier: "code", PromptTokens: 1000})
	q := New(b, nil, &recordSpawner{}, CommanderConfig{ReasonBudgetRatio: 0.25, ChallengeBudget: 15 * time.Minute})
	dec := q.decideStage(board.Challenge{ID: "a-18", Track: board.TrackWeb, Difficulty: board.DiffHard}, 12*time.Minute, true, 0.30)
	if dec.Tier != "reason" {
		t.Fatalf("expected per-challenge reason floor to grant reason tier, got %+v", dec)
	}
}
