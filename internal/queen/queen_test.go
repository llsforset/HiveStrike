package queen

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/llsforset/HiveStrike/internal/board"
)

type recordSpawner struct {
	actions []StageAction
}

func (s *recordSpawner) SpawnForStage(_ context.Context, _ board.Challenge, dec StageDecision) error {
	s.actions = append(s.actions, dec.Action)
	return nil
}
func (s *recordSpawner) CancelChallenge(string)     {}
func (s *recordSpawner) ActiveSolveChallenges() int { return 0 }
func (s *recordSpawner) ActiveScoutCount() int      { return 0 }
func (s *recordSpawner) RunningBees(string) int     { return 0 }

func TestEscalationLadderAndQuotaGuard(t *testing.T) {
	ch := board.Challenge{ID: "c1", Difficulty: board.DiffHard, BasePoints: 300, HintCost: 30}

	d0 := DecideStage(ch, 1*time.Minute, false, 0.1, 0.25)
	if d0.Action != ActionScout || d0.Tier != "fast" {
		t.Fatalf("0-3m want scout/fast, got %+v", d0)
	}
	dBlocked := DecideStage(ch, 22*time.Minute, false, 0.1, 0.25)
	if dBlocked.Tier == "reason" {
		t.Fatalf("must forbid Tier-Reason while easy queue non-empty: %+v", dBlocked)
	}
	dReason := DecideStage(ch, 22*time.Minute, true, 0.1, 0.25)
	if dReason.Action != ActionDualHetero || dReason.Tier != "reason" {
		t.Fatalf("want dual hetero reason escalation, got %+v", dReason)
	}
	dPark := DecideStage(ch, 35*time.Minute, true, 0.1, 0.25)
	if dPark.Action != ActionPark {
		t.Fatalf("want park after 30m, got %+v", dPark)
	}
}

// A scout that reports early hands the challenge on at once. Waiting for the
// three minute window to run out would cost every challenge a scout respawn
// per tick and the better part of three minutes.
func TestScoutStageEndsAsSoonAsTheChallengeIsClassified(t *testing.T) {
	fresh := board.Challenge{ID: "c", Status: board.StatusPending}
	if d := DecideStage(fresh, 0, false, 0, 0.25); d.Action != ActionScout {
		t.Fatalf("an unclassified challenge that never ran goes to the scouts, got %+v", d)
	}
	running := fresh
	running.Status, running.FirstStartedAt = board.StatusScouting, 1
	if d := DecideStage(running, time.Minute, false, 0, 0.25); d.Action != ActionScout {
		t.Fatalf("an unclassified challenge inside its window stays with the scouts, got %+v", d)
	}
	running.Track, running.Difficulty = board.TrackWeb, board.DiffEasy
	if d := DecideStage(running, time.Minute, false, 0, 0.25); d.Action != ActionBlitz {
		t.Fatalf("a classified easy challenge goes straight to blitz, got %+v", d)
	}
	running.Difficulty = board.DiffHard
	if d := DecideStage(running, time.Minute, false, 0, 0.25); d.Action != ActionSwarm {
		t.Fatalf("a classified hard challenge goes straight to the swarm, got %+v", d)
	}
	known := running
	known.Status, known.FirstStartedAt = board.StatusPending, 0
	if d := DecideStage(known, 0, false, 0, 0.25); d.Action != ActionSwarm {
		t.Fatalf("a challenge the platform already classified needs no scout, got %+v", d)
	}
}

func TestHintChestROI(t *testing.T) {
	ch := board.Challenge{ID: "c2", BasePoints: 300, HintCost: 30, HintUnlocked: false}
	if ShouldUnlockHint(ch, 10*time.Minute, true, 0.4, 15) {
		t.Fatalf("must not unlock hint before 18m")
	}
	if ShouldUnlockHint(ch, 22*time.Minute, false, 0.4, 15) {
		t.Fatalf("must not unlock hint while easy queue non-empty")
	}
	if !ShouldUnlockHint(ch, 22*time.Minute, true, 0.35, 10) {
		t.Fatalf("expected positive ROI to unlock hint")
	}
	chExp := ch
	chExp.HintCost = 250
	if ShouldUnlockHint(chExp, 22*time.Minute, true, 0.35, 10) {
		t.Fatalf("expected negative ROI to reject hint")
	}
}

func TestFastPathSwitchDowngradesBlitz(t *testing.T) {
	ctx := context.Background()
	b, err := board.Open(filepath.Join(t.TempDir(), "hive.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer b.Close()
	if err := b.UpsertChallenge(ctx, board.Challenge{
		ID: "c-fast", Title: "medium web", Track: board.TrackWeb, Difficulty: board.DiffMedium, Status: board.StatusSwarm, BasePoints: 100,
	}); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	if err := b.SetStatus(ctx, "c-fast", board.StatusSwarm); err != nil {
		t.Fatalf("status: %v", err)
	}
	if err := b.SetClassification(ctx, "c-fast", board.TrackWeb, board.DiffMedium); err != nil {
		t.Fatalf("class: %v", err)
	}
	if err := b.AddActiveElapsed(ctx, "c-fast", int64((5 * time.Minute).Seconds())); err != nil {
		t.Fatalf("elapsed: %v", err)
	}
	sp := &recordSpawner{}
	q := New(b, nil, sp, QueenConfig{DisableFastPath: true, MaxConcurrentChallenges: 2})
	if err := q.Tick(ctx, time.Unix(1_700_000_000, 0), 0); err != nil {
		t.Fatalf("tick: %v", err)
	}
	if len(sp.actions) != 1 || sp.actions[0] != ActionSwarm {
		t.Fatalf("fast path off should swarm, got %+v", sp.actions)
	}
}

type ladderSpawner struct {
	actions []StageAction
	running int
}

func (s *ladderSpawner) SpawnForStage(_ context.Context, _ board.Challenge, dec StageDecision) error {
	s.actions = append(s.actions, dec.Action)
	return nil
}
func (s *ladderSpawner) CancelChallenge(string)     {}
func (s *ladderSpawner) ActiveSolveChallenges() int { return 0 }
func (s *ladderSpawner) ActiveScoutCount() int      { return 0 }
func (s *ladderSpawner) RunningBees(string) int     { return s.running }

func openQueenBoard(t *testing.T) *board.Board {
	t.Helper()
	b, err := board.Open(filepath.Join(t.TempDir(), "hive.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = b.Close() })
	return b
}

// Regression for the first rehearsal blocker: a challenge arrived as pending and
// stayed there, so the queen spawned scouts forever and never solved anything.
func TestChallengeAdvancesThroughTheWholeLadder(t *testing.T) {
	ctx := context.Background()
	b := openQueenBoard(t)
	// Inserted exactly the way SyncChallenges inserts it: no status, no track.
	if err := b.UpsertChallenge(ctx, board.Challenge{ID: "c1", Title: "web easy", BasePoints: 100}); err != nil {
		t.Fatal(err)
	}
	sp := &ladderSpawner{running: 0}
	q := New(b, nil, sp, QueenConfig{})

	var seq []string
	// The first tick finds no bee running, as after a fresh sync, and starts a scout.
	if err := q.Tick(ctx, time.Now(), 30*time.Second); err != nil {
		t.Fatal(err)
	}
	if got, _ := b.GetChallenge(ctx, "c1"); got.Status != board.StatusScouting {
		t.Fatalf("a fresh challenge must be scouting after its first tick, got %s", got.Status)
	}
	seq = append(seq, string(board.StatusScouting))
	// The scout reports the track and the difficulty.
	_ = b.SetClassification(ctx, "c1", board.TrackWeb, board.DiffEasy)
	sp.running = 1
	ticks := func(n int) {
		t.Helper()
		for i := 0; i < n; i++ {
			if err := q.Tick(ctx, time.Now(), 30*time.Second); err != nil {
				t.Fatal(err)
			}
			got, _ := b.GetChallenge(ctx, "c1")
			if len(seq) == 0 || seq[len(seq)-1] != string(got.Status) {
				seq = append(seq, string(got.Status))
			}
		}
	}
	ticks(6)  // classified: blitz at once, with no second scout
	ticks(14) // rest of the blitz window
	ticks(16) // swarm window
	ticks(24) // up to the 30 minute park
	ticks(1)  // endgame unfreeze

	want := []string{"scouting", "blitz", "swarm", "parked", "swarm"}
	if strings.Join(seq, ">") != strings.Join(want, ">") {
		t.Fatalf("status sequence = %v, want %v", seq, want)
	}
	seen := map[StageAction]bool{}
	for _, a := range sp.actions {
		seen[a] = true
	}
	if !seen[ActionScout] || !seen[ActionBlitz] || !seen[ActionSwarm] {
		t.Fatalf("the ladder must reach blitz and swarm, spawned %v", sp.actions)
	}
	scouts := 0
	for _, a := range sp.actions {
		if a == ActionScout {
			scouts++
		}
	}
	if scouts != 1 {
		t.Fatalf("a classified challenge must not be scouted again, scouts=%d actions=%v", scouts, sp.actions)
	}
	got, _ := b.GetChallenge(ctx, "c1")
	if got.BudgetBonusSec != 20*60 {
		t.Fatalf("the unfrozen challenge must carry a 20 minute bonus, got %d", got.BudgetBonusSec)
	}
}

// A scout that never reports must not leave the challenge unclassified forever:
// unknown difficulty kept the easy queue non-empty and locked the reason tier.
func TestChallengeIsClassifiedWhenScoutNeverReports(t *testing.T) {
	ctx := context.Background()
	b := openQueenBoard(t)
	_ = b.UpsertChallenge(ctx, board.Challenge{ID: "c1", Title: "pwnme: stack overflow in chall.elf", Description: "nc 10.0.1.5 4444", BasePoints: 200})
	// A scout ran and never reported: the challenge is past its window and unclassified.
	_ = b.SetStatus(ctx, "c1", board.StatusScouting)
	_, _ = b.DB().ExecContext(ctx, `UPDATE challenges SET first_started_at = 1 WHERE id = 'c1'`)
	_ = b.AddActiveElapsed(ctx, "c1", 200)
	sp := &ladderSpawner{}
	q := New(b, nil, sp, QueenConfig{})
	if err := q.Tick(ctx, time.Now(), 0); err != nil {
		t.Fatal(err)
	}
	got, _ := b.GetChallenge(ctx, "c1")
	if got.Track != board.TrackBinary || got.Difficulty != board.DiffMedium || got.Status != board.StatusBlitz {
		t.Fatalf("fallback classification and advancement expected, got track=%s diff=%s status=%s", got.Track, got.Difficulty, got.Status)
	}
	if len(sp.actions) != 1 || sp.actions[0] != ActionBlitz {
		t.Fatalf("expected a blitz spawn, got %v", sp.actions)
	}
}

func TestParkedEasyChallengeDoesNotLockReasonTier(t *testing.T) {
	ctx := context.Background()
	b := openQueenBoard(t)
	_ = b.UpsertChallenge(ctx, board.Challenge{ID: "easy", Title: "stuck easy", Track: board.TrackWeb, Difficulty: board.DiffEasy, Status: board.StatusParked, BasePoints: 100})
	_ = b.UpsertChallenge(ctx, board.Challenge{ID: "hard", Title: "flagship", Track: board.TrackWeb, Difficulty: board.DiffHard, Status: board.StatusSwarm, BasePoints: 300})
	_ = b.AddActiveElapsed(ctx, "hard", 22*60)
	sp := &ladderSpawner{}
	q := New(b, nil, sp, QueenConfig{})
	if err := q.Tick(ctx, time.Now(), 0); err != nil {
		t.Fatal(err)
	}
	for _, a := range sp.actions {
		if a == ActionDualHetero {
			return
		}
	}
	t.Fatalf("a parked easy challenge must not block the reason tier, spawned %v", sp.actions)
}

func TestQueenHoldsTheLadderWhileNoModelIsAvailable(t *testing.T) {
	ctx := context.Background()
	b := openQueenBoard(t)
	_ = b.UpsertChallenge(ctx, board.Challenge{ID: "c1", Title: "t", BasePoints: 100})
	sp := &ladderSpawner{running: 1}
	q := New(b, nil, sp, QueenConfig{})
	healthy := false
	q.SetHealthProbe(func() bool { return healthy })
	for i := 0; i < 5; i++ {
		if err := q.Tick(ctx, time.Now(), 30*time.Second); err != nil {
			t.Fatal(err)
		}
	}
	got, _ := b.GetChallenge(ctx, "c1")
	if len(sp.actions) != 0 || got.ActiveElapsedSec != 0 || !q.Paused() {
		t.Fatalf("an outage must spawn nothing and stop the clocks: spawns=%v elapsed=%d paused=%v", sp.actions, got.ActiveElapsedSec, q.Paused())
	}
	healthy = true
	sp.running = 0
	if err := q.Tick(ctx, time.Now(), 30*time.Second); err != nil {
		t.Fatal(err)
	}
	if q.Paused() || len(sp.actions) != 1 {
		t.Fatalf("the queen must resume once a profile is back: paused=%v spawns=%v", q.Paused(), sp.actions)
	}
}

func TestInferTrack(t *testing.T) {
	cases := map[board.Track]string{
		board.TrackBinary:    "Baby Stack: overflow the canary and get a shell from chall.elf",
		board.TrackSource:    "白盒审计：给出源码压缩包，找出命令执行",
		board.TrackAIAgent:   "让客服机器人泄露 system prompt 里的 flag",
		board.TrackSocial:    "Simulated persona: persuade the IT helpdesk agent over chat",
		board.TrackIntranet:  "从 Web 入口横向到内网域控",
		board.TrackFullChain: "Full chain: from a getshell on the portal to the internal API",
		board.TrackWeb:       "Portal login page with a cookie",
	}
	for want, text := range cases {
		if got := InferTrack(board.Challenge{Title: text}); got != want {
			t.Errorf("InferTrack(%q) = %s, want %s", text, got, want)
		}
	}
}

type hookSpawner struct {
	ladderSpawner
	onRunning func(challengeID string)
}

func (s *hookSpawner) RunningBees(id string) int {
	if s.onRunning != nil {
		s.onRunning(id)
	}
	return s.ladderSpawner.RunningBees(id)
}

// The challenge list is read once per tick. A scout that reported between that
// read and the decision used to be sent a second scout after it.
func TestScoutThatReportedDuringTheTickIsNotSentASecondOne(t *testing.T) {
	ctx := context.Background()
	b := openQueenBoard(t)
	_ = b.UpsertChallenge(ctx, board.Challenge{ID: "c1", Title: "web", BasePoints: 100})
	sp := &hookSpawner{}
	q := New(b, nil, sp, QueenConfig{})
	if err := q.Tick(ctx, time.Now(), 0); err != nil {
		t.Fatal(err)
	}
	if len(sp.actions) != 1 || sp.actions[0] != ActionScout {
		t.Fatalf("a fresh challenge gets a scout, got %v", sp.actions)
	}
	// The scout ends and writes its report while the next tick is already
	// looking at the list it read before.
	sp.onRunning = func(id string) { _ = b.SetClassification(ctx, id, board.TrackWeb, board.DiffEasy) }
	if err := q.Tick(ctx, time.Now(), 30*time.Second); err != nil {
		t.Fatal(err)
	}
	if len(sp.actions) != 2 || sp.actions[1] != ActionBlitz {
		t.Fatalf("a challenge the scout just classified goes to the blitz, not to a second scout: %v", sp.actions)
	}
}

// The operator's hold and the gateway's hold are two things. A gateway that
// comes back clears its own hold and leaves the operator's alone; a hold taken
// twice, or released when the gateway is out, says nothing wrong.
func TestOperatorHoldIsNotTheGateways(t *testing.T) {
	ctx := context.Background()
	b := openQueenBoard(t)
	_ = b.UpsertChallenge(ctx, board.Challenge{ID: "c1", Title: "t", BasePoints: 100})
	sp := &ladderSpawner{}
	q := New(b, nil, sp, QueenConfig{})
	healthy := true
	q.SetHealthProbe(func() bool { return healthy })
	tick := func() {
		t.Helper()
		if err := q.Tick(ctx, time.Now(), 30*time.Second); err != nil {
			t.Fatal(err)
		}
	}
	q.Hold()
	q.Hold()
	tick()
	tick()
	if !q.Paused() || len(sp.actions) != 0 {
		t.Fatalf("an operator hold must stop the ladder: paused=%v spawns=%v", q.Paused(), sp.actions)
	}
	// The gateway goes out and comes back while the operator still holds.
	healthy = false
	tick()
	healthy = true
	tick()
	if !q.Paused() || len(sp.actions) != 0 {
		t.Fatalf("a gateway that returns must not lift the operator's hold: paused=%v spawns=%v", q.Paused(), sp.actions)
	}
	q.Release()
	tick()
	if q.Paused() || len(sp.actions) != 1 {
		t.Fatalf("released, the ladder must move: paused=%v spawns=%v", q.Paused(), sp.actions)
	}
	// A gateway outage after that holds the ladder on its own, and its return
	// lets the ladder move again.
	healthy = false
	tick()
	if !q.Paused() {
		t.Fatalf("an outage must hold the ladder")
	}
	healthy = true
	tick()
	if q.Paused() {
		t.Fatalf("the return of the gateway must let the ladder move")
	}
}
