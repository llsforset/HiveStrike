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
