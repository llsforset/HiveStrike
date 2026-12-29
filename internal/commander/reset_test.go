package commander

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/llsforset/blacklance/internal/arena"
	"github.com/llsforset/blacklance/internal/board"
)

// A challenge the ladder wants to park has had its time and produced
// nothing. On a range that starts its targets there is one thing left before
// it is given up on: close the target and start it again, so that the next
// operators work on a target as the range made it and not as earlier operators left
// it. The commander asks a resetter; nil means the range has no such thing and
// the challenge is parked as it always was.

// resetter records what it was asked and answers what the test says.
type resetter struct {
	asked   []string
	answer  bool
	err     error
	elapsed map[string]int64
}

func (r *resetter) reset(_ context.Context, id string) (bool, error) {
	r.asked = append(r.asked, id)
	return r.answer, r.err
}

// A challenge about to be parked is reset instead when the resetter makes a
// reset: it is not parked, no hint is read for it, and it is sent operators again
// with its time set back.
func TestAChallengeAboutToBeParkedHasItsTargetResetFirst(t *testing.T) {
	b, err := board.Open(filepath.Join(t.TempDir(), "lance.db"))
	if err != nil {
		t.Fatalf("open board: %v", err)
	}
	t.Cleanup(func() { _ = b.Close() })
	parkedChallenge(b, "c1")
	platform := &hintPlatform{answer: "a hint nobody paid for"}
	q := New(b, platform, &recordSpawner{}, CommanderConfig{})
	r := &resetter{answer: true}
	q.SetResetter(r.reset)
	if err := q.Tick(context.Background(), time.Now(), 0); err != nil {
		t.Fatalf("tick: %v", err)
	}
	if len(r.asked) != 1 || r.asked[0] != "c1" {
		t.Fatalf("the resetter is asked about the challenge once, got %v", r.asked)
	}
	ch, _ := b.GetChallenge(context.Background(), "c1")
	if ch.Status == board.StatusParked {
		t.Fatalf("a challenge whose target was reset is not parked: %+v", ch)
	}
	if ch.HintUnlocked || platform.asked() != 0 {
		t.Fatalf("no hint is read when the target was reset: hints=%d", platform.asked())
	}
	if want := int64(afterResetActive.Seconds()); ch.ActiveElapsedSec > want {
		t.Fatalf("the challenge is given time again on the new target: active=%ds, want at most %ds", ch.ActiveElapsedSec, want)
	}
}

// When the resetter has no reset to make, the challenge is parked as it
// always was.
func TestAChallengeIsParkedWhenNoResetIsLeft(t *testing.T) {
	b, err := board.Open(filepath.Join(t.TempDir(), "lance.db"))
	if err != nil {
		t.Fatalf("open board: %v", err)
	}
	t.Cleanup(func() { _ = b.Close() })
	parkedChallenge(b, "c1")
	platform := &hintPlatform{answer: "a hint nobody paid for"}
	q := New(b, platform, &recordSpawner{}, CommanderConfig{})
	q.SetHintGate(func(string) bool { return false })
	q.SetResetter((&resetter{answer: false}).reset)
	if err := q.Tick(context.Background(), time.Now(), 0); err != nil {
		t.Fatalf("tick: %v", err)
	}
	ch, _ := b.GetChallenge(context.Background(), "c1")
	if ch.Status != board.StatusParked {
		t.Fatalf("with no reset to make the challenge is parked: %+v", ch)
	}
}

// A reset that failed is no reset: the challenge is not sent on as though its
// target were new. It is parked, as it would have been.
func TestAChallengeIsParkedWhenItsResetFailed(t *testing.T) {
	b, err := board.Open(filepath.Join(t.TempDir(), "lance.db"))
	if err != nil {
		t.Fatalf("open board: %v", err)
	}
	t.Cleanup(func() { _ = b.Close() })
	parkedChallenge(b, "c1")
	q := New(b, &hintPlatform{}, &recordSpawner{}, CommanderConfig{})
	q.SetHintGate(func(string) bool { return false })
	q.SetResetter((&resetter{err: arena.ErrRangeDown}).reset)
	if err := q.Tick(context.Background(), time.Now(), 0); err != nil {
		t.Fatalf("tick: %v", err)
	}
	ch, _ := b.GetChallenge(context.Background(), "c1")
	if ch.Status != board.StatusParked {
		t.Fatalf("a failed reset parks the challenge as it would have been: %+v", ch)
	}
}
