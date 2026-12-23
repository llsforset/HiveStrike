package queen

import (
	"bytes"
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/llsforset/HiveStrike/internal/board"
	"github.com/llsforset/HiveStrike/internal/config"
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
	dBlocked := DecideStage(ch, 44*time.Minute, false, 0.1, 0.25)
	if dBlocked.Tier == "reason" {
		t.Fatalf("must forbid Tier-Reason while easy queue non-empty: %+v", dBlocked)
	}
	dReason := DecideStage(ch, 44*time.Minute, true, 0.1, 0.25)
	if dReason.Action != ActionDualHetero || dReason.Tier != "reason" {
		t.Fatalf("want dual hetero reason escalation, got %+v", dReason)
	}
	dPark := DecideStage(ch, 70*time.Minute, true, 0.1, 0.25)
	if dPark.Action != ActionPark {
		t.Fatalf("want park after the budget, got %+v", dPark)
	}
}

// The ladder gives a challenge its budget of active time before it parks the
// challenge, and divides that budget between its stages in the proportion it
// always had. The default is sixty minutes: on a real target the bees were
// still working through what they had found when thirty ran out.
func TestTheLadderLaysItsStagesOnTheChallengeBudget(t *testing.T) {
	hard := board.Challenge{ID: "c1", Difficulty: board.DiffHard, BasePoints: 300, HintCost: 30}
	easy := board.Challenge{ID: "c2", Difficulty: board.DiffEasy, BasePoints: 300, HintCost: 30}
	cases := []struct {
		name     string
		budget   time.Duration
		at       time.Duration
		ch       board.Challenge
		want     StageAction
		wantTier string
	}{
		// The default budget: sixty minutes.
		{"default: a hard challenge works the code tier at 20m", 0, 20 * time.Minute, hard, ActionSwarm, "code"},
		{"default: a hard challenge may have the reason tier at 40m", 0, 40 * time.Minute, hard, ActionDualHetero, "reason"},
		{"default: a hard challenge is parked at 60m", 0, 60 * time.Minute, hard, ActionPark, "fast"},
		{"default: an easy challenge still has its blitz bee at 19m", 0, 19 * time.Minute, easy, ActionBlitz, "code"},
		{"default: an easy challenge joins the swarm at 20m", 0, 20 * time.Minute, easy, ActionSwarm, "code"},
		// Thirty minutes, the budget the ladder had before it was made a
		// setting: the stages fall where they used to.
		{"30m: an easy challenge has its blitz bee at 9m", 30 * time.Minute, 9 * time.Minute, easy, ActionBlitz, "code"},
		{"30m: an easy challenge joins the swarm at 10m", 30 * time.Minute, 10 * time.Minute, easy, ActionSwarm, "code"},
		{"30m: the reason tier is allowed at 18m", 30 * time.Minute, 18 * time.Minute, hard, ActionDualHetero, "reason"},
		{"30m: parked at 30m", 30 * time.Minute, 30 * time.Minute, hard, ActionPark, "fast"},
		// Another budget: the stages follow it.
		{"90m: an easy challenge has its blitz bee at 29m", 90 * time.Minute, 29 * time.Minute, easy, ActionBlitz, "code"},
		{"90m: the reason tier is allowed at 54m", 90 * time.Minute, 54 * time.Minute, hard, ActionDualHetero, "reason"},
		{"90m: parked at 90m", 90 * time.Minute, 90 * time.Minute, hard, ActionPark, "fast"},
	}
	for _, c := range cases {
		d := DecideStageOn(c.ch, c.at, true, 0.1, 0.25, c.budget)
		if d.Action != c.want || d.Tier != c.wantTier {
			t.Errorf("%s: at %s got %+v, want %s/%s", c.name, c.at, d, c.want, c.wantTier)
		}
	}
	// A bonus carries a challenge past its budget, as it always did.
	given := hard
	given.BudgetBonusSec = 40 * 60
	if d := DecideStageOn(given, 70*time.Minute, true, 0.1, 0.25, 0); d.Action != ActionDualHetero {
		t.Fatalf("a challenge with a bonus of 40m is still working at 70m of 100m, got %+v", d)
	}
}

// The endgame gives a parked challenge a share of a budget again, so that it
// has a stage or two ahead of it whatever the budget is: with the default
// budget that is forty minutes, where it was twenty of thirty.
func TestTheEndgameGivesAParkedChallengeAShareOfTheBudget(t *testing.T) {
	if got := EndgameTime(0); got != 40*time.Minute {
		t.Fatalf("the endgame bonus on the default budget = %s, want 40m", got)
	}
	if got := EndgameTime(30 * time.Minute); got != 20*time.Minute {
		t.Fatalf("the endgame bonus on a budget of 30m = %s, want 20m", got)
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
	// The stages that cost nothing come first: on the default budget the
	// code tier works alone until thirty-six minutes, and no hint is read
	// before that.
	if ShouldUnlockHint(ch, 35*time.Minute, true, 0.4, 15) {
		t.Fatalf("must not unlock hint before the code tier has had its stages")
	}
	if ShouldUnlockHint(ch, 44*time.Minute, false, 0.4, 15) {
		t.Fatalf("must not unlock hint while easy queue non-empty")
	}
	if !ShouldUnlockHint(ch, 44*time.Minute, true, 0.35, 10) {
		t.Fatalf("expected positive ROI to unlock hint")
	}
	chExp := ch
	chExp.HintCost = 250
	if ShouldUnlockHint(chExp, 44*time.Minute, true, 0.35, 10) {
		t.Fatalf("expected negative ROI to reject hint")
	}
	// On the budget the ladder had at first, the line is where it was.
	if ShouldUnlockHintOn(ch, 17*time.Minute, true, 0.35, 10, 30*time.Minute) {
		t.Fatalf("on a budget of 30m no hint is read before 18m")
	}
	if !ShouldUnlockHintOn(ch, 18*time.Minute, true, 0.35, 10, 30*time.Minute) {
		t.Fatalf("on a budget of 30m a hint may be read from 18m")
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
	// Each tick is half a minute of work. The challenge is walked to the
	// line where the ladder parks it and one tick past it: the number of
	// ticks is read from the budget, so the walk follows it wherever it is.
	step := 30 * time.Second
	toPark := int(ChallengeBudget(q.cfg.ChallengeBudget)/step) + 2
	ticks(6) // classified: blitz at once, with no second scout
	ticks(toPark - 6)
	ticks(1) // endgame unfreeze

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
	if got.BudgetBonusSec != int64((40 * time.Minute).Seconds()) {
		t.Fatalf("the unfrozen challenge must carry the 40 minute bonus of a 60 minute budget, got %d seconds", got.BudgetBonusSec)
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
	// The hard challenge stands where the reason tier may be spent: past the
	// stages the code tier works alone, and short of its budget.
	_ = b.AddActiveElapsed(ctx, "hard", int64((CodeUntil(0) + 8*time.Minute).Seconds()))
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

// The ladder's default challenge budget is the one the configuration names.
// It is written in two packages because the queen keeps a default of its own
// for a queen built in code; this holds the two to one number.
func TestTheQueensDefaultBudgetIsTheConfigurations(t *testing.T) {
	if ChallengeBudget(0) != config.DefaultChallengeBudget {
		t.Fatalf("the queen parks a challenge after %s by default, the configuration says %s", ChallengeBudget(0), config.DefaultChallengeBudget)
	}
	if PlanCallTimeout != config.DefaultPlanTimeout {
		t.Fatalf("the queen waits %s for a plan by default, the configuration says %s", PlanCallTimeout, config.DefaultPlanTimeout)
	}
}

// One approach gets one bee on a challenge. The blitz bee always leaves with
// the same mission, "solve the challenge directly", and takes nothing along
// of what the bees before it found. In the second real run the ladder sent
// three of them, one after the other, while the challenge was inside its
// blitz time: each ran 56 turns, each asked for one and a half million
// tokens, and each guessed file names under the same directory, which the
// board already said could not be listed.
//
// After two blitz bees have run on a challenge and it is unsolved, the stage
// is over for it: the queen plans for the swarm, which sends bees with
// different tasks. The first two are still sent, each after the other ended.
func TestAfterTwoBlitzBeesTheChallengeIsPlannedFor(t *testing.T) {
	for _, c := range []struct {
		bees int
		want StageAction
	}{
		{0, ActionBlitz},
		{1, ActionBlitz},
		{2, ActionSwarm},
		{5, ActionSwarm},
	} {
		ctx := context.Background()
		b, err := board.Open(filepath.Join(t.TempDir(), "hive.db"))
		if err != nil {
			t.Fatalf("Open: %v", err)
		}
		defer b.Close()
		if err := b.UpsertChallenge(ctx, board.Challenge{
			ID: "c-" + string(rune('a'+c.bees)), Title: "easy web", Track: board.TrackWeb, Difficulty: board.DiffEasy, Status: board.StatusBlitz, BasePoints: 100,
		}); err != nil {
			t.Fatalf("upsert: %v", err)
		}
		for i := 0; i < c.bees; i++ {
			id := fmt.Sprintf("bee-blitz-%d", i)
			if err := b.StartBeeRun(ctx, board.BeeRun{ID: id, ChallengeID: "c-" + string(rune('a'+c.bees)), Role: "blitz", Tier: "fast", StartedAt: 1, StartedNS: int64(i + 1)}); err != nil {
				t.Fatalf("start: %v", err)
			}
			if err := b.EndBeeRun(ctx, id, "concluded", 50); err != nil {
				t.Fatalf("end: %v", err)
			}
		}
		if err := b.AddActiveElapsed(ctx, "c-"+string(rune('a'+c.bees)), int64((5 * time.Minute).Seconds())); err != nil {
			t.Fatalf("elapsed: %v", err)
		}
		sp := &recordSpawner{}
		q := New(b, nil, sp, QueenConfig{MaxConcurrentChallenges: 2})
		// The queen's word goes to the log, so that a person reading the run
		// sees why no third blitz bee was sent.
		var logged bytes.Buffer
		log.SetOutput(&logged)
		tickErr := q.Tick(ctx, time.Unix(1_700_000_000, 0), 0)
		log.SetOutput(os.Stderr)
		if tickErr != nil {
			t.Fatalf("tick: %v", tickErr)
		}
		if len(sp.actions) != 1 || sp.actions[0] != c.want {
			t.Fatalf("with %d blitz bees run the queen sends %v, want %s", c.bees, sp.actions, c.want)
		}
		said := strings.Contains(logged.String(), "two blitz bees have run on it and it is unsolved")
		if said != (c.bees >= 2) {
			t.Fatalf("with %d blitz bees the log says the stage was changed for that reason: %v\n%s", c.bees, said, logged.String())
		}
	}
}

// runningSpawner is a spawner that says bees are at work on every challenge
// it is asked about: the plan was made and its bees have left.
type runningSpawner struct {
	recordSpawner
	running int
}

func (s *runningSpawner) RunningBees(string) int { return s.running }

// The queen says once why a challenge was planned for instead of being given
// a third blitz bee. It used to say it on every tick while the bees of the
// plan were at work, for the stage is decided afresh each tick: in the first
// real run over many challenges it wrote the same line 178 times for one
// challenge, and what it decided meanwhile was lost under it.
func TestTheQueenSaysOnceWhyAChallengeWasPlannedForInsteadOfAThirdBlitzBee(t *testing.T) {
	ctx := context.Background()
	b, err := board.Open(filepath.Join(t.TempDir(), "hive.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer b.Close()
	if err := b.UpsertChallenge(ctx, board.Challenge{
		ID: "c-2", Title: "easy web", Track: board.TrackWeb, Difficulty: board.DiffEasy, Status: board.StatusBlitz, BasePoints: 100,
	}); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	for i := 0; i < 2; i++ {
		id := fmt.Sprintf("bee-blitz-%d", i)
		if err := b.StartBeeRun(ctx, board.BeeRun{ID: id, ChallengeID: "c-2", Role: "blitz", Tier: "fast", StartedAt: 1, StartedNS: int64(i + 1)}); err != nil {
			t.Fatalf("start: %v", err)
		}
		if err := b.EndBeeRun(ctx, id, "concluded", 50); err != nil {
			t.Fatalf("end: %v", err)
		}
	}
	if err := b.AddActiveElapsed(ctx, "c-2", int64((5 * time.Minute).Seconds())); err != nil {
		t.Fatalf("elapsed: %v", err)
	}
	sp := &runningSpawner{}
	q := New(b, nil, sp, QueenConfig{MaxConcurrentChallenges: 2})
	var logged bytes.Buffer
	log.SetOutput(&logged)
	defer log.SetOutput(os.Stderr)
	// The first tick changes the stage and says so. On the ticks that follow
	// the bees of the plan are at work, and the stage is not changed again.
	if err := q.Tick(ctx, time.Unix(1_700_000_000, 0), 0); err != nil {
		t.Fatalf("first tick: %v", err)
	}
	sp.running = 2
	for i := 1; i < 5; i++ {
		if err := q.Tick(ctx, time.Unix(1_700_000_000+int64(i), 0), 0); err != nil {
			t.Fatalf("tick %d: %v", i+1, err)
		}
	}
	if n := strings.Count(logged.String(), "two blitz bees have run on it and it is unsolved"); n != 1 {
		t.Fatalf("the reason is said %d times over five ticks, once is meant:\n%s", n, logged.String())
	}
}

func TestParkingReleasesTargetAndEndgameSaturatesSlots(t *testing.T) {
	ctx := context.Background()
	b := openQueenBoard(t)
	for _, c := range []board.Challenge{
		{ID: "c1", Title: "one", Track: board.TrackWeb, Difficulty: board.DiffEasy, Status: board.StatusSwarm, BasePoints: 100},
		{ID: "c2", Title: "two", Track: board.TrackWeb, Difficulty: board.DiffMedium, Status: board.StatusParked, BasePoints: 300},
		{ID: "c3", Title: "three", Track: board.TrackWeb, Difficulty: board.DiffHard, Status: board.StatusParked, BasePoints: 500},
		{ID: "c4", Title: "four", Track: board.TrackWeb, Difficulty: board.DiffHard, Status: board.StatusParked, BasePoints: 200},
	} {
		if err := b.UpsertChallenge(ctx, c); err != nil {
			t.Fatalf("upsert %s: %v", c.ID, err)
		}
	}
	_ = b.AddActiveElapsed(ctx, "c1", int64((65 * time.Minute).Seconds()))
	_ = b.AddActiveElapsed(ctx, "c2", int64((20 * time.Minute).Seconds()))
	_ = b.AddActiveElapsed(ctx, "c3", int64((10 * time.Minute).Seconds()))
	_ = b.AddActiveElapsed(ctx, "c4", int64((10 * time.Minute).Seconds()))

	var released []string
	sp := &recordSpawner{}
	q := New(b, nil, sp, QueenConfig{MaxConcurrentChallenges: 3})
	q.SetReleaser(func(_ context.Context, id string) error {
		released = append(released, id)
		return nil
	})
	// Tick 1 parks c1 and releases its target.
	if err := q.Tick(ctx, time.Now(), 0); err != nil {
		t.Fatalf("tick 1: %v", err)
	}
	if len(released) != 1 || released[0] != "c1" {
		t.Fatalf("expected c1 released on park, got %v", released)
	}
	// Tick 2 enters endgame and unfreezes up to 3 parked challenges, least elapsed first.
	if err := q.Tick(ctx, time.Now(), 0); err != nil {
		t.Fatalf("tick 2: %v", err)
	}
	unfrozen := 0
	for _, id := range []string{"c2", "c3", "c4"} {
		ch, _ := b.GetChallenge(ctx, id)
		if ch.Status != board.StatusParked {
			unfrozen++
		}
	}
	if unfrozen != 3 {
		t.Fatalf("expected all 3 slots saturated in endgame (c3, c4, c2 unfrozen), got %d", unfrozen)
	}
}

func TestNarrowHardInitialProbeAndTwoPhaseTimeWindows(t *testing.T) {
	ctx := context.Background()
	b := openQueenBoard(t)
	for _, c := range []board.Challenge{
		{ID: "hard-narrow", Title: "narrow hard", Track: board.TrackWeb, Difficulty: board.DiffHard, Status: board.StatusScouting, FirstStartedAt: 100, BasePoints: 500, TargetEndpoints: []string{"10.0.0.5:8080"}},
		{ID: "multi-chain", Title: "multi chain", Track: board.TrackIntranet, Difficulty: board.DiffHard, Status: board.StatusPending, FirstStartedAt: 0, BasePoints: 1800, TargetEndpoints: []string{"10.0.0.6:80"}},
		{ID: "queued-new", Title: "untried", Track: board.TrackWeb, Difficulty: board.DiffEasy, Status: board.StatusPending, FirstStartedAt: 0, BasePoints: 200, TargetEndpoints: []string{"10.0.0.7:80"}},
	} {
		if err := b.UpsertChallenge(ctx, c); err != nil {
			t.Fatalf("upsert %s: %v", c.ID, err)
		}
	}
	_ = b.AddActiveElapsed(ctx, "hard-narrow", 60)

	sp := &recordSpawner{}
	q := New(b, nil, sp, QueenConfig{
		MaxConcurrentChallenges:  2,
		MaxTotalOperators:        10,
		MinOperatorsPerChallenge: 1,
		MaxOperatorsPerChallenge: 8,
		ChallengeBudget:          24 * time.Minute,
	})
	flags := map[string][2]int{
		"hard-narrow": {0, 1},
		"multi-chain": {0, 6},
		"queued-new":  {0, 1},
	}
	q.SetFlagCount(func(id string) int { return flags[id][1] })
	q.SetFlagProgress(func(id string) (int, int) { return flags[id][0], flags[id][1] })

	// Tick 1: queued-new stays pending in queue (MaxConcurrentChallenges=2, wait:
	// recordSpawner.ActiveSolveChallenges returns 0, so restrict to 2 active by
	// checking decisions and Phase-1 HasUntouchedPending before queued-new starts).
	// Set MaxConcurrentChallenges=1 temporarily or mark queued-new pending while
	// testing MultiFlagBonus in Phase 1.
	if !q.HasUntouchedPending() {
		t.Fatal("expected HasUntouchedPending=true before all challenges start")
	}

	// Verify narrow single-target Hard challenge launches 1 code-tier Blitz probe
	// first, then escalates to Swarm right after 1 completed probe.
	qSingle := New(b, nil, sp, QueenConfig{
		MaxConcurrentChallenges:  1,
		MaxTotalOperators:        10,
		MinOperatorsPerChallenge: 1,
		MaxOperatorsPerChallenge: 8,
		ChallengeBudget:          24 * time.Minute,
	})
	qSingle.SetAllowlist([]string{"hard-narrow", "multi-chain", "queued-new"})
	qSingle.SetFlagCount(func(id string) int { return flags[id][1] })
	qSingle.SetFlagProgress(func(id string) (int, int) { return flags[id][0], flags[id][1] })

	if err := qSingle.Tick(ctx, time.Unix(1_700_000_100, 0), 0); err != nil {
		t.Fatalf("tick 1: %v", err)
	}
	hn, _ := b.GetChallenge(ctx, "hard-narrow")
	if hn.Status != board.StatusBlitz {
		t.Fatalf("narrow single-flag Hard challenge should probe with Blitz first, got status=%s actions=%v", hn.Status, sp.actions)
	}
	// Multi-chain started on tick 1 alongside queued-new still untouched (wait: check bonus on multi-chain).
	mc, _ := b.GetChallenge(ctx, "multi-chain")
	if mc.BudgetBonusSec != int64((8 * time.Minute).Seconds()) {
		t.Fatalf("Phase-1 multi-flag initial bonus should be +8m (32m total) while queued-new is untouched, got %ds", mc.BudgetBonusSec)
	}
	// Rapid surface flags at t=90s should not inflate Phase-1 budget past 45m.
	_ = b.AddActiveElapsed(ctx, "multi-chain", 90)
	if g := qSingle.MultiFlagBonus(ctx, *mc); g != 0 {
		t.Fatalf("at 90s elapsed with 30.5m remaining (>=12m), Phase-1 sliding bonus should be 0, got %s", g)
	}
	// Even near the end of 32m (at 28m elapsed -> 4m rem), Phase-1 caps total strictly <= 45m.
	_ = b.SetActiveElapsed(ctx, "multi-chain", int64((28 * time.Minute).Seconds()))
	g1 := qSingle.MultiFlagBonus(ctx, *mc) // rem=4m -> +8m -> total 40m
	if g1 != 8*time.Minute {
		t.Fatalf("expected +8m sliding top-up to 12m headroom, got %s", g1)
	}
	_ = b.AddBudgetBonus(ctx, "multi-chain", int64(g1.Seconds()))
	_ = b.SetActiveElapsed(ctx, "multi-chain", int64((38 * time.Minute).Seconds()))
	mc, _ = b.GetChallenge(ctx, "multi-chain")
	g2 := qSingle.MultiFlagBonus(ctx, *mc) // total=40m, phase1Cap=45m -> clamped to +5m!
	if g2 != 5*time.Minute {
		t.Fatalf("expected Phase-1 hard cap at 45m (+5m max), got %s", g2)
	}

	// Record 1 completed Blitz run on hard-narrow -> next tick immediately escalates to Swarm (not a 2nd Blitz).
	_ = b.StartBeeRun(ctx, board.BeeRun{ID: "hn-blitz-1", ChallengeID: "hard-narrow", Role: "blitz", Tier: "code", StartedAt: 101, StartedNS: 101})
	_ = b.EndBeeRun(ctx, "hn-blitz-1", "concluded", 12)
	// Mark queued-new as started & parked so all challenges have been tried once (Phase 2!).
	_ = b.SetStatus(ctx, "queued-new", board.StatusParked)
	_, _ = b.DB().ExecContext(ctx, `UPDATE challenges SET first_started_at = 200 WHERE id IN ('multi-chain','queued-new')`)
	_ = b.SetStatus(ctx, "multi-chain", board.StatusParked)
	flags["multi-chain"] = [2]int{3, 6}

	if err := qSingle.Tick(ctx, time.Unix(1_700_000_200, 0), 0); err != nil {
		t.Fatalf("phase-2 tick: %v", err)
	}
	if qSingle.HasUntouchedPending() {
		t.Fatal("expected HasUntouchedPending=false once all challenges were tried")
	}
	hnAfter, _ := b.GetChallenge(ctx, "hard-narrow")
	if hnAfter.Status != board.StatusSwarm {
		t.Fatalf("after 1 unsolved Blitz probe, narrow Hard challenge must escalate to Swarm, got %s", hnAfter.Status)
	}
	// In Phase 2, MultiFlagBonus is uncapped and tops headroom up to 25m (>1h continuous).
	mcAfter, _ := b.GetChallenge(ctx, "multi-chain")
	_ = b.SetActiveElapsed(ctx, "multi-chain", int64((58 * time.Minute).Seconds()))
	_ = b.AddBudgetBonus(ctx, "multi-chain", int64((23 * time.Minute).Seconds())) // limit = 24+8+8+23 = 63m, rem = 5m
	mcAfter, _ = b.GetChallenge(ctx, "multi-chain")
	gPhase2 := qSingle.MultiFlagBonus(ctx, *mcAfter)
	if gPhase2 != 20*time.Minute {
		t.Fatalf("Phase-2 sliding bonus should top 5m remaining up to 25m (+20m -> 83m > 1h), got %s", gPhase2)
	}
}
