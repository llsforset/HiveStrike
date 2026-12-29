package commander

import (
	"context"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/llsforset/blacklance/internal/arena"
	"github.com/llsforset/blacklance/internal/board"
)

// A hint costs score on some ranges, and by a share the range does not name
// until the hint is read. There the commander does not weigh a hint against the
// challenge's points: it asks a gate whether this challenge may have one at
// all. Without a gate the commander reads a hint as it always did, by its own
// rule on the points.

// hintPlatform is a platform that answers a hint and counts the times it was
// asked for one.
type hintPlatform struct {
	mu     sync.Mutex
	hints  int
	answer string
}

func (h *hintPlatform) ListChallenges(context.Context) ([]board.Challenge, error) { return nil, nil }
func (h *hintPlatform) SubmitFlag(context.Context, string, string) (bool, string, error) {
	return false, "", nil
}
func (h *hintPlatform) UnlockHint(context.Context, string) (string, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.hints++
	return h.answer, nil
}
func (h *hintPlatform) PollOperatorMessages(context.Context) ([]arena.OperatorMessage, error) {
	return nil, nil
}
func (h *hintPlatform) asked() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.hints
}

// parkedChallenge is one that is about to be parked: it has run for longer
// than its active budget, and nothing solved it. The line is read from the
// ladder, so that the challenge stands there whatever the budget is.
func parkedChallenge(b *board.Board, id string) {
	_ = b.UpsertChallenge(context.Background(), board.Challenge{
		ID: id, Title: "web " + id, Track: board.TrackWeb, Difficulty: board.DiffHard,
		Status: board.StatusSquad, BasePoints: 300, HintCost: 30,
	})
	_ = b.SetActiveElapsed(context.Background(), id, int64((ChallengeBudget(0) + 5*time.Minute).Seconds()))
}

// The commander reads a hint for a challenge that is about to be parked, as it
// always did when no gate stands in the way, and sends operators at it again.
func TestTheCommanderReadsAHintForAChallengeAboutToBeParked(t *testing.T) {
	b, err := board.Open(filepath.Join(t.TempDir(), "lance.db"))
	if err != nil {
		t.Fatalf("open board: %v", err)
	}
	t.Cleanup(func() { _ = b.Close() })
	parkedChallenge(b, "c1")
	platform := &hintPlatform{answer: "the login form trusts the X-Forwarded-For header"}
	q := New(b, platform, &recordSpawner{}, CommanderConfig{})
	if err := q.Tick(context.Background(), time.Now(), 0); err != nil {
		t.Fatalf("tick: %v", err)
	}
	if platform.asked() != 1 {
		t.Fatalf("one hint is read for the challenge about to be parked, got %d", platform.asked())
	}
	ch, _ := b.GetChallenge(context.Background(), "c1")
	if !ch.HintUnlocked || ch.Status == board.StatusParked {
		t.Fatalf("the challenge got its hint and is not parked: %+v", ch)
	}
}

// With a gate that says no, no hint is read: the challenge is parked, and
// the score is not spent on a hint.
func TestNoHintIsReadWhenTheGateSaysNot(t *testing.T) {
	b, err := board.Open(filepath.Join(t.TempDir(), "lance.db"))
	if err != nil {
		t.Fatalf("open board: %v", err)
	}
	t.Cleanup(func() { _ = b.Close() })
	parkedChallenge(b, "c1")
	platform := &hintPlatform{answer: "a hint nobody paid for"}
	q := New(b, platform, &recordSpawner{}, CommanderConfig{})
	q.SetHintGate(func(string) bool { return false })
	if err := q.Tick(context.Background(), time.Now(), 0); err != nil {
		t.Fatalf("tick: %v", err)
	}
	if platform.asked() != 0 {
		t.Fatalf("no hint may be read when the gate says not, %d were", platform.asked())
	}
	ch, _ := b.GetChallenge(context.Background(), "c1")
	if ch.Status != board.StatusParked || ch.HintUnlocked {
		t.Fatalf("the challenge is parked without its hint: %+v", ch)
	}
}

// The gate is told which challenge is asking, and one that says yes lets
// the hint be read.
func TestTheGateIsAskedAboutTheChallenge(t *testing.T) {
	b, err := board.Open(filepath.Join(t.TempDir(), "lance.db"))
	if err != nil {
		t.Fatalf("open board: %v", err)
	}
	t.Cleanup(func() { _ = b.Close() })
	parkedChallenge(b, "c1")
	platform := &hintPlatform{answer: "the backup directory is listed in robots.txt"}
	q := New(b, platform, &recordSpawner{}, CommanderConfig{})
	var asked []string
	q.SetHintGate(func(id string) bool { asked = append(asked, id); return true })
	if err := q.Tick(context.Background(), time.Now(), 0); err != nil {
		t.Fatalf("tick: %v", err)
	}
	if len(asked) != 1 || asked[0] != "c1" {
		t.Fatalf("the gate is asked about the challenge once, got %q", asked)
	}
	if platform.asked() != 1 {
		t.Fatalf("the hint is read when the gate says yes, got %d", platform.asked())
	}
}

func TestPostHintStopSecClearsOnParkAndPreservesDeepRoundSlice(t *testing.T) {
	ctx := context.Background()
	b, err := board.Open(filepath.Join(t.TempDir(), "lance.db"))
	if err != nil {
		t.Fatalf("open board: %v", err)
	}
	t.Cleanup(func() { _ = b.Close() })

	// 1. Challenge in Round 2 (15m base + 30m bonus = 45m) with a waiting peer
	// unlocks hint at 45m -> +18m sprint -> 63m.
	if err := b.UpsertChallenge(ctx, board.Challenge{
		ID: "h1", Title: "hard web", Track: board.TrackWeb, Difficulty: board.DiffHard,
		Status: board.StatusSquad, FirstStartedAt: 100, BasePoints: 600,
	}); err != nil {
		t.Fatal(err)
	}
	_ = b.IncrementParkCount(ctx, "h1")
	_ = b.AddBudgetBonus(ctx, "h1", int64((30 * time.Minute).Seconds()))
	_ = b.SetActiveElapsed(ctx, "h1", int64((45 * time.Minute).Seconds()))
	if err := b.UpsertChallenge(ctx, board.Challenge{
		ID: "h-peer", Title: "waiting peer", Track: board.TrackWeb, Difficulty: board.DiffHard,
		Status: board.StatusParked, FirstStartedAt: 100, BasePoints: 200,
	}); err != nil {
		t.Fatal(err)
	}
	// Give h-peer ParkCount=2 so after h1 parks (ParkCount=2), h1 (600pt > 200pt)
	// unfreezes cleanly into Round 3 when the single slot opens.
	_ = b.IncrementParkCount(ctx, "h-peer")
	_ = b.IncrementParkCount(ctx, "h-peer")

	sp := &recordSpawner{}
	platform := &hintPlatform{answer: "check /internal/debug"}
	q := New(b, platform, sp, CommanderConfig{
		MaxConcurrentChallenges:  1,
		MaxTotalOperators:        6,
		MinOperatorsPerChallenge: 1,
		MaxOperatorsPerChallenge: 6,
		ChallengeBudget:          15 * time.Minute,
	})
	q.SetHintGate(func(string) bool { return true })
	now := time.Unix(1_700_000_000, 0)
	if err := q.Tick(ctx, now, 0); err != nil {
		t.Fatalf("unlock tick: %v", err)
	}
	if platform.asked() != 1 {
		t.Fatalf("expected 1 hint unlock, got %d", platform.asked())
	}

	// Exhaust the 18m post-hint sprint -> parks cleanly and clears postHintStopSec.
	_ = b.SetActiveElapsed(ctx, "h1", int64((64 * time.Minute).Seconds()))
	if err := q.Tick(ctx, now.Add(20*time.Minute), 0); err != nil {
		t.Fatalf("post-hint park tick: %v", err)
	}
	ch, _ := b.GetChallenge(ctx, "h1")
	if ch.Status != board.StatusParked {
		t.Fatalf("expected h1 parked after post-hint sprint exhausted, got %s", ch.Status)
	}
	if _, leaked := q.postHintStopSec["h1"]; leaked {
		t.Fatalf("postHintStopSec must be cleared when h1 parks")
	}

	// Mark h-peer solved so the next tick unfreezes h1 for Round 3 (60m).
	// h1 MUST NOT instantly re-park!
	_ = b.SetStatus(ctx, "h-peer", board.StatusSolved)
	sp.actions = nil
	if err := q.Tick(ctx, now.Add(21*time.Minute), 0); err != nil {
		t.Fatalf("round 3 unfreeze tick: %v", err)
	}
	ch, _ = b.GetChallenge(ctx, "h1")
	if ch.Status == board.StatusParked {
		t.Fatalf("h1 was instantly re-parked on Round 3 unfreeze because postHintStopSec leaked")
	}
	if len(sp.actions) == 0 || (sp.actions[0] != ActionSquad && sp.actions[0] != ActionDualHetero) {
		t.Fatalf("expected Round 3 squad dispatch after unfreeze, got actions=%v", sp.actions)
	}

	// 2. Unlocking a hint mid-Round-3 (45m still remaining) must NOT truncate remaining slice to 18m.
	if err := b.UpsertChallenge(ctx, board.Challenge{
		ID: "h2", Title: "deep hard", Track: board.TrackBinary, Difficulty: board.DiffHard,
		Status: board.StatusSquad, FirstStartedAt: 100, BasePoints: 800,
	}); err != nil {
		t.Fatal(err)
	}
	_ = b.AddBudgetBonus(ctx, "h2", int64((90 * time.Minute).Seconds())) // total limit 105m
	_ = b.SetActiveElapsed(ctx, "h2", int64((60 * time.Minute).Seconds())) // 45m remaining
	ch2, _ := b.GetChallenge(ctx, "h2")
	dec := StageDecision{Action: ActionSquad, Tier: "code"}
	if ok := q.unlockAndApplyHint(ctx, ch2, &dec, 60*time.Minute, now); !ok {
		t.Fatal("expected unlockAndApplyHint to succeed for h2")
	}
	wantMinStop := int64((105 * time.Minute).Seconds())
	if got := q.postHintStopSec["h2"]; got < wantMinStop {
		t.Fatalf("unlocking hint mid-Round-3 truncated postHintStopSec to %ds, want >= %ds", got, wantMinStop)
	}
}

func TestPostHintAllowsThreeZeroOutputWavesBeforeEarlyPark(t *testing.T) {
	ctx := context.Background()
	b, err := board.Open(filepath.Join(t.TempDir(), "lance.db"))
	if err != nil {
		t.Fatalf("open board: %v", err)
	}
	t.Cleanup(func() { _ = b.Close() })

	if err := b.UpsertChallenge(ctx, board.Challenge{
		ID: "r3-hard", Title: "hard deep", Track: board.TrackWeb, Difficulty: board.DiffHard,
		Status: board.StatusSquad, FirstStartedAt: 100, BasePoints: 800, HintUnlocked: true,
	}); err != nil {
		t.Fatal(err)
	}
	_ = b.MarkHintUnlocked(ctx, "r3-hard")
	_ = b.AddBudgetBonus(ctx, "r3-hard", int64((90 * time.Minute).Seconds()))
	_ = b.SetActiveElapsed(ctx, "r3-hard", int64((50 * time.Minute).Seconds()))

	if err := b.UpsertChallenge(ctx, board.Challenge{
		ID: "peer", Title: "peer", Track: board.TrackWeb, Difficulty: board.DiffHard,
		Status: board.StatusParked, FirstStartedAt: 100, BasePoints: 400,
	}); err != nil {
		t.Fatal(err)
	}
	_ = b.IncrementParkCount(ctx, "peer")

	q := New(b, nil, &recordSpawner{}, CommanderConfig{
		MaxConcurrentChallenges:  1,
		MaxTotalOperators:        6,
		MinOperatorsPerChallenge: 1,
		MaxOperatorsPerChallenge: 6,
		ChallengeBudget:          25 * time.Minute,
	})
	now := time.Unix(1_700_000_000, 0)
	q.ensureVisitBaseline(ctx, board.Challenge{ID: "r3-hard", ActiveElapsedSec: int64((45 * time.Minute).Seconds())}, now)

	// After 2 zero-output waves, a post-hint challenge MUST stay active (3-wave tolerance).
	for w := 1; w <= 2; w++ {
		q.noteRound("r3-hard")
		_ = b.SetActiveElapsed(ctx, "r3-hard", int64((50 + w*5) * int(time.Minute.Seconds())))
		if err := q.Tick(ctx, now.Add(time.Duration(w*5)*time.Minute), 0); err != nil {
			t.Fatalf("wave %d tick: %v", w, err)
		}
		got, _ := b.GetChallenge(ctx, "r3-hard")
		if got.Status == board.StatusParked {
			t.Fatalf("post-hint challenge parked prematurely after %d zero-output waves", w)
		}
	}

	// On the 3rd consecutive zero-output wave with waiting peers, rotate cleanly.
	q.noteRound("r3-hard")
	_ = b.SetActiveElapsed(ctx, "r3-hard", int64((65 * time.Minute).Seconds()))
	if err := q.Tick(ctx, now.Add(15*time.Minute), 0); err != nil {
		t.Fatalf("wave 3 tick: %v", err)
	}
	got, _ := b.GetChallenge(ctx, "r3-hard")
	if got.Status != board.StatusParked {
		t.Fatalf("expected post-hint challenge to park on 3rd consecutive zero-output wave, got %s", got.Status)
	}
}
