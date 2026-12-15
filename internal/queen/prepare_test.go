package queen

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/llsforset/HiveStrike/internal/board"
)

// A range that starts its targets must have started one before a bee is sent
// at its challenge: a bee that arrives before the target finds nothing. The
// queen asks a gate before every spawn; when the range has no slot for the
// challenge, the challenge waits and loses nothing by waiting.

// gateSpawner counts what was spawned, per challenge.
type gateSpawner struct{ spawned map[string]int }

func (s *gateSpawner) SpawnForStage(_ context.Context, ch board.Challenge, _ StageDecision) error {
	s.spawned[ch.ID]++
	return nil
}
func (s *gateSpawner) CancelChallenge(string)     {}
func (s *gateSpawner) ActiveSolveChallenges() int { return 0 }
func (s *gateSpawner) ActiveScoutCount() int      { return 0 }
func (s *gateSpawner) RunningBees(string) int     { return 0 }

// readyChallenge is one that needs no scout: the queen decides to send bees
// at it at once.
func readyChallenge(b *board.Board, id string, points int) {
	_ = b.UpsertChallenge(context.Background(), board.Challenge{
		ID: id, Title: "web " + id, Track: board.TrackWeb, Difficulty: board.DiffHard,
		Status: board.StatusPending, BasePoints: points,
	})
}

func newGatedQueen(t *testing.T) (*Queen, *gateSpawner) {
	t.Helper()
	b, err := board.Open(filepath.Join(t.TempDir(), "hive.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = b.Close() })
	s := &gateSpawner{spawned: map[string]int{}}
	return New(b, nil, s, QueenConfig{MaxConcurrentChallenges: 3, MaxScoutConcurrency: 6, ReasonBudgetRatio: 0.25}), s
}

// The gate is asked before anything is spawned, and it is told which
// challenge the spawn is for.
func TestTheQueenAsksTheGateBeforeEverySpawn(t *testing.T) {
	q, s := newGatedQueen(t)
	readyChallenge(q.board, "c1", 100)
	var asked []string
	q.SetSpawnGate(func(_ context.Context, id string) error {
		asked = append(asked, id)
		return nil
	})
	if err := q.Tick(context.Background(), time.Now(), 0); err != nil {
		t.Fatalf("tick: %v", err)
	}
	if len(asked) == 0 || s.spawned["c1"] == 0 {
		t.Fatalf("the gate must be asked and the bee sent: asked=%v spawned=%v", asked, s.spawned)
	}
	for _, id := range asked {
		if id != "c1" {
			t.Fatalf("the gate must be asked about the challenge that is spawned, got %q", id)
		}
	}
}

// When the range has no slot for a challenge, nothing is spawned for it and
// nothing of its state moves: it is not started, its clocks do not run, and
// it is not parked for waiting.
func TestAChallengeWaitsWhenTheRangeHasNoSlot(t *testing.T) {
	q, s := newGatedQueen(t)
	readyChallenge(q.board, "c1", 100)
	readyChallenge(q.board, "c2", 200)
	var full string
	q.SetSpawnGate(func(_ context.Context, id string) error {
		if id == "c2" {
			full = id
			return errors.New("every target slot is taken")
		}
		return nil
	})
	for i := 0; i < 5; i++ {
		if err := q.Tick(context.Background(), time.Now(), time.Second); err != nil {
			t.Fatalf("tick: %v", err)
		}
	}
	if full != "c2" {
		t.Fatalf("the gate must have been asked about c2: %q", full)
	}
	if s.spawned["c2"] != 0 {
		t.Fatalf("nothing must be spawned for a challenge without a slot: %v", s.spawned)
	}
	if s.spawned["c1"] == 0 {
		t.Fatalf("a challenge with a slot is not held back by another: %v", s.spawned)
	}
	c2, _ := q.board.GetChallenge(context.Background(), "c2")
	if c2.Status != board.StatusPending || c2.FirstStartedAt != 0 || c2.ActiveElapsedSec != 0 {
		t.Fatalf("a waiting challenge must stay as it was: status=%s first_started=%d active=%d",
			c2.Status, c2.FirstStartedAt, c2.ActiveElapsedSec)
	}
	// A slot frees up: the challenge goes on.
	q.SetSpawnGate(nil)
	if err := q.Tick(context.Background(), time.Now(), time.Second); err != nil {
		t.Fatalf("tick: %v", err)
	}
	if s.spawned["c2"] == 0 {
		t.Fatalf("once the range has a slot the challenge must be worked on: %v", s.spawned)
	}
}

// A scout needs no target: it reads the description of the challenge and
// nothing of the target. So the gate is not asked for a scout, and an
// unclassified challenge is scouted while its target waits for a slot.
func TestAScoutNeedsNoTarget(t *testing.T) {
	q, s := newGatedQueen(t)
	// A challenge nobody has classified yet goes to the scouts first.
	if err := q.board.UpsertChallenge(context.Background(), board.Challenge{
		ID: "c1", Title: "unclassified", Status: board.StatusPending, BasePoints: 100,
	}); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	var asked int
	q.SetSpawnGate(func(context.Context, string) error {
		asked++
		return errors.New("every target slot is taken")
	})
	if err := q.Tick(context.Background(), time.Now(), 0); err != nil {
		t.Fatalf("tick: %v", err)
	}
	if asked != 0 || s.spawned["c1"] != 1 {
		t.Fatalf("a scout is sent without asking the gate: asked=%d spawned=%v", asked, s.spawned)
	}
	// The scout's report classifies the challenge; from then on bees need
	// the target, and the gate is asked.
	if err := q.board.SetClassification(context.Background(), "c1", board.TrackWeb, board.DiffHard); err != nil {
		t.Fatalf("classify: %v", err)
	}
	if err := q.Tick(context.Background(), time.Now(), time.Second); err != nil {
		t.Fatalf("second tick: %v", err)
	}
	if asked != 1 || s.spawned["c1"] != 1 {
		t.Fatalf("a solver is held back by the gate: asked=%d spawned=%v", asked, s.spawned)
	}
}

// A challenge can be solved while the queen is deciding on it: the gate it
// asks before a spawn starts the target, and that takes time. The queen then
// reads the challenge again, as the board holds it now, and went on to write
// the stage it had decided on before. A challenge that had just been solved
// was written back into the swarm stage: no bee was cancelled, the next ticks
// planned for it again and sent bees at a challenge that was done, and the
// report of the run counted it unsolved.
func TestAChallengeSolvedWhileTheQueenDecidesOnItIsNotWrittenBack(t *testing.T) {
	q, s := newGatedQueen(t)
	readyChallenge(q.board, "c1", 100)
	// The gate is where the target is started; that is when the flag of the
	// challenge is accepted and the bee's side marks it solved.
	q.SetSpawnGate(func(_ context.Context, id string) error {
		_ = q.board.MarkSolved(context.Background(), id, "flag{c1}")
		return nil
	})
	if err := q.Tick(context.Background(), time.Now(), 0); err != nil {
		t.Fatalf("tick: %v", err)
	}
	c1, err := q.board.GetChallenge(context.Background(), "c1")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if c1.Status != board.StatusSolved {
		t.Fatalf("a challenge solved while the queen decided on it must stay solved, it was written back as %s", c1.Status)
	}
	if s.spawned["c1"] != 0 {
		t.Fatalf("no bee may be sent at a challenge that is solved: spawned=%v", s.spawned)
	}
	// What the board keeps as the flag that solved it is not overwritten.
	if c1.FlagSubmitted != "flag{c1}" {
		t.Fatalf("the flag that solved the challenge is kept, the board holds %q", c1.FlagSubmitted)
	}
}
