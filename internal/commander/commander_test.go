package commander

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

	"github.com/llsforset/blacklance/internal/board"
	"github.com/llsforset/blacklance/internal/config"
)

type recordSpawner struct {
	actions []StageAction
}

func (s *recordSpawner) SpawnForStage(_ context.Context, _ board.Challenge, dec StageDecision) error {
	s.actions = append(s.actions, dec.Action)
	return nil
}
func (s *recordSpawner) CancelChallenge(string)      {}
func (s *recordSpawner) ActiveSolveChallenges() int  { return 0 }
func (s *recordSpawner) ActiveScoutCount() int       { return 0 }
func (s *recordSpawner) RunningOperators(string) int { return 0 }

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
// always had. The default is sixty minutes: on a real target the operators were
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
		{"default: a hard challenge works the code tier at 20m", 0, 20 * time.Minute, hard, ActionSquad, "code"},
		{"default: a hard challenge may have the reason tier at 40m", 0, 40 * time.Minute, hard, ActionDualHetero, "reason"},
		{"default: a hard challenge is parked at 60m", 0, 60 * time.Minute, hard, ActionPark, "fast"},
		{"default: an easy challenge still has its blitz operator at 19m", 0, 19 * time.Minute, easy, ActionBlitz, "code"},
		{"default: an easy challenge joins the squad at 20m", 0, 20 * time.Minute, easy, ActionSquad, "code"},
		// Thirty minutes, the budget the ladder had before it was made a
		// setting: the stages fall where they used to.
		{"30m: an easy challenge has its blitz operator at 9m", 30 * time.Minute, 9 * time.Minute, easy, ActionBlitz, "code"},
		{"30m: an easy challenge joins the squad at 10m", 30 * time.Minute, 10 * time.Minute, easy, ActionSquad, "code"},
		{"30m: the reason tier is allowed at 18m", 30 * time.Minute, 18 * time.Minute, hard, ActionDualHetero, "reason"},
		{"30m: parked at 30m", 30 * time.Minute, 30 * time.Minute, hard, ActionPark, "fast"},
		// Another budget: the stages follow it.
		{"90m: an easy challenge has its blitz operator at 29m", 90 * time.Minute, 29 * time.Minute, easy, ActionBlitz, "code"},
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
	if d := DecideStage(running, time.Minute, false, 0, 0.25); d.Action != ActionSquad {
		t.Fatalf("a classified hard challenge goes straight to the squad, got %+v", d)
	}
	known := running
	known.Status, known.FirstStartedAt = board.StatusPending, 0
	if d := DecideStage(known, 0, false, 0, 0.25); d.Action != ActionSquad {
		t.Fatalf("a challenge the platform already classified needs no scout, got %+v", d)
	}
}

func TestHintChestROI(t *testing.T) {
	ch := board.Challenge{ID: "c2", BasePoints: 300, HintCost: 30, HintUnlocked: false}
	// The stages that cost nothing come first: on the default budget the
	// code tier works alone until thirty-six minutes, and no hint is read
	// before that.
	if ShouldUnlockHintOn(ch, 35*time.Minute, true, 0.4, 15, 0) {
		t.Fatalf("must not unlock hint before the code tier has had its stages")
	}
	if ShouldUnlockHintOn(ch, 44*time.Minute, false, 0.4, 15, 0) {
		t.Fatalf("must not unlock hint while easy queue non-empty")
	}
	if !ShouldUnlockHintOn(ch, 44*time.Minute, true, 0.35, 10, 0) {
		t.Fatalf("expected positive ROI to unlock hint")
	}
	chExp := ch
	chExp.HintCost = 250
	if ShouldUnlockHintOn(chExp, 44*time.Minute, true, 0.35, 10, 0) {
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
	b, err := board.Open(filepath.Join(t.TempDir(), "lance.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer b.Close()
	if err := b.UpsertChallenge(ctx, board.Challenge{
		ID: "c-fast", Title: "medium web", Track: board.TrackWeb, Difficulty: board.DiffMedium, Status: board.StatusSquad, BasePoints: 100,
	}); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	if err := b.SetStatus(ctx, "c-fast", board.StatusSquad); err != nil {
		t.Fatalf("status: %v", err)
	}
	if err := b.SetClassification(ctx, "c-fast", board.TrackWeb, board.DiffMedium); err != nil {
		t.Fatalf("class: %v", err)
	}
	if err := b.AddActiveElapsed(ctx, "c-fast", int64((5 * time.Minute).Seconds())); err != nil {
		t.Fatalf("elapsed: %v", err)
	}
	sp := &recordSpawner{}
	q := New(b, nil, sp, CommanderConfig{DisableFastPath: true, MaxConcurrentChallenges: 2})
	if err := q.Tick(ctx, time.Unix(1_700_000_000, 0), 0); err != nil {
		t.Fatalf("tick: %v", err)
	}
	if len(sp.actions) != 1 || sp.actions[0] != ActionSquad {
		t.Fatalf("fast path off should squad, got %+v", sp.actions)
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
func (s *ladderSpawner) CancelChallenge(string)      {}
func (s *ladderSpawner) ActiveSolveChallenges() int  { return 0 }
func (s *ladderSpawner) ActiveScoutCount() int       { return 0 }
func (s *ladderSpawner) RunningOperators(string) int { return s.running }

func openCommanderBoard(t *testing.T) *board.Board {
	t.Helper()
	b, err := board.Open(filepath.Join(t.TempDir(), "lance.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = b.Close() })
	return b
}

// Regression for the first rehearsal blocker: a challenge arrived as pending and
// stayed there, so the commander spawned scouts forever and never solved anything.
func TestChallengeAdvancesThroughTheWholeLadder(t *testing.T) {
	ctx := context.Background()
	b := openCommanderBoard(t)
	// Inserted exactly the way SyncChallenges inserts it: no status, no track.
	if err := b.UpsertChallenge(ctx, board.Challenge{ID: "c1", Title: "web easy", BasePoints: 100}); err != nil {
		t.Fatal(err)
	}
	sp := &ladderSpawner{running: 0}
	q := New(b, nil, sp, CommanderConfig{})

	var seq []string
	// The first tick finds no operator running, as after a fresh sync, and starts a scout.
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

	want := []string{"scouting", "blitz", "squad", "parked", "squad"}
	if strings.Join(seq, ">") != strings.Join(want, ">") {
		t.Fatalf("status sequence = %v, want %v", seq, want)
	}
	seen := map[StageAction]bool{}
	for _, a := range sp.actions {
		seen[a] = true
	}
	if !seen[ActionScout] || !seen[ActionBlitz] || !seen[ActionSquad] {
		t.Fatalf("the ladder must reach blitz and squad, spawned %v", sp.actions)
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
	b := openCommanderBoard(t)
	_ = b.UpsertChallenge(ctx, board.Challenge{ID: "c1", Title: "pwnme: stack overflow in chall.elf", Description: "nc 10.0.1.5 4444", BasePoints: 200})
	// A scout ran and never reported: the challenge is past its window and unclassified.
	_ = b.SetStatus(ctx, "c1", board.StatusScouting)
	_, _ = b.DB().ExecContext(ctx, `UPDATE challenges SET first_started_at = 1 WHERE id = 'c1'`)
	_ = b.AddActiveElapsed(ctx, "c1", 200)
	sp := &ladderSpawner{}
	q := New(b, nil, sp, CommanderConfig{})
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
	b := openCommanderBoard(t)
	_ = b.UpsertChallenge(ctx, board.Challenge{ID: "easy", Title: "stuck easy", Track: board.TrackWeb, Difficulty: board.DiffEasy, Status: board.StatusParked, BasePoints: 100})
	_ = b.UpsertChallenge(ctx, board.Challenge{ID: "hard", Title: "flagship", Track: board.TrackWeb, Difficulty: board.DiffHard, Status: board.StatusSquad, BasePoints: 300})
	// The hard challenge stands where the reason tier may be spent: past the
	// stages the code tier works alone, and short of its budget.
	_ = b.AddActiveElapsed(ctx, "hard", int64((CodeUntil(0) + 8*time.Minute).Seconds()))
	sp := &ladderSpawner{}
	q := New(b, nil, sp, CommanderConfig{})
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

func TestCommanderHoldsTheLadderWhileNoModelIsAvailable(t *testing.T) {
	ctx := context.Background()
	b := openCommanderBoard(t)
	_ = b.UpsertChallenge(ctx, board.Challenge{ID: "c1", Title: "t", BasePoints: 100})
	sp := &ladderSpawner{running: 1}
	q := New(b, nil, sp, CommanderConfig{})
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
		t.Fatalf("the commander must resume once a profile is back: paused=%v spawns=%v", q.Paused(), sp.actions)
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

func (s *hookSpawner) RunningOperators(id string) int {
	if s.onRunning != nil {
		s.onRunning(id)
	}
	return s.ladderSpawner.RunningOperators(id)
}

// The challenge list is read once per tick. A scout that reported between that
// read and the decision used to be sent a second scout after it.
func TestScoutThatReportedDuringTheTickIsNotSentASecondOne(t *testing.T) {
	ctx := context.Background()
	b := openCommanderBoard(t)
	_ = b.UpsertChallenge(ctx, board.Challenge{ID: "c1", Title: "web", BasePoints: 100})
	sp := &hookSpawner{}
	q := New(b, nil, sp, CommanderConfig{})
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
	b := openCommanderBoard(t)
	_ = b.UpsertChallenge(ctx, board.Challenge{ID: "c1", Title: "t", BasePoints: 100})
	sp := &ladderSpawner{}
	q := New(b, nil, sp, CommanderConfig{})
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
// It is written in two packages because the commander keeps a default of its own
// for a commander built in code; this holds the two to one number.
func TestTheCommandersDefaultBudgetIsTheConfigurations(t *testing.T) {
	if ChallengeBudget(0) != config.DefaultChallengeBudget {
		t.Fatalf("the commander parks a challenge after %s by default, the configuration says %s", ChallengeBudget(0), config.DefaultChallengeBudget)
	}
	if PlanCallTimeout != config.DefaultPlanTimeout {
		t.Fatalf("the commander waits %s for a plan by default, the configuration says %s", PlanCallTimeout, config.DefaultPlanTimeout)
	}
}

// One approach gets one operator on a challenge. The blitz operator always leaves with
// the same mission, "solve the challenge directly", and takes nothing along
// of what the operators before it found. In the second real run the ladder sent
// three of them, one after the other, while the challenge was inside its
// blitz time: each ran 56 turns, each asked for one and a half million
// tokens, and each guessed file names under the same directory, which the
// board already said could not be listed.
//
// After two blitz operators have run on a challenge and it is unsolved, the stage
// is over for it: the commander plans for the squad, which sends operators with
// different tasks. The first two are still sent, each after the other ended.
func TestAfterTwoBlitzOperatorsTheChallengeIsPlannedFor(t *testing.T) {
	for _, c := range []struct {
		operators int
		want      StageAction
	}{
		{0, ActionBlitz},
		{1, ActionBlitz},
		{2, ActionSquad},
		{5, ActionSquad},
	} {
		ctx := context.Background()
		b, err := board.Open(filepath.Join(t.TempDir(), "lance.db"))
		if err != nil {
			t.Fatalf("Open: %v", err)
		}
		defer b.Close()
		if err := b.UpsertChallenge(ctx, board.Challenge{
			ID: "c-" + string(rune('a'+c.operators)), Title: "easy web", Track: board.TrackWeb, Difficulty: board.DiffEasy, Status: board.StatusBlitz, BasePoints: 100,
		}); err != nil {
			t.Fatalf("upsert: %v", err)
		}
		for i := 0; i < c.operators; i++ {
			id := fmt.Sprintf("operator-blitz-%d", i)
			if err := b.StartOperatorRun(ctx, board.OperatorRun{ID: id, ChallengeID: "c-" + string(rune('a'+c.operators)), Role: "blitz", Tier: "fast", StartedAt: 1, StartedNS: int64(i + 1)}); err != nil {
				t.Fatalf("start: %v", err)
			}
			if err := b.EndOperatorRun(ctx, id, "concluded", 50); err != nil {
				t.Fatalf("end: %v", err)
			}
		}
		if err := b.AddActiveElapsed(ctx, "c-"+string(rune('a'+c.operators)), int64((5 * time.Minute).Seconds())); err != nil {
			t.Fatalf("elapsed: %v", err)
		}
		sp := &recordSpawner{}
		q := New(b, nil, sp, CommanderConfig{MaxConcurrentChallenges: 2})
		// The commander's word goes to the log, so that a person reading the run
		// sees why no third blitz operator was sent.
		var logged bytes.Buffer
		log.SetOutput(&logged)
		tickErr := q.Tick(ctx, time.Unix(1_700_000_000, 0), 0)
		log.SetOutput(os.Stderr)
		if tickErr != nil {
			t.Fatalf("tick: %v", tickErr)
		}
		if len(sp.actions) != 1 || sp.actions[0] != c.want {
			t.Fatalf("with %d blitz operators run the commander sends %v, want %s", c.operators, sp.actions, c.want)
		}
		said := strings.Contains(logged.String(), "two blitz operators have run on it and it is unsolved")
		if said != (c.operators >= 2) {
			t.Fatalf("with %d blitz operators the log says the stage was changed for that reason: %v\n%s", c.operators, said, logged.String())
		}
	}
}

// runningSpawner is a spawner that says operators are at work on every challenge
// it is asked about: the plan was made and its operators have left.
type runningSpawner struct {
	recordSpawner
	running int
}

func (s *runningSpawner) RunningOperators(string) int { return s.running }

// The commander says once why a challenge was planned for instead of being given
// a third blitz operator. It used to say it on every tick while the operators of the
// plan were at work, for the stage is decided afresh each tick: in the first
// real run over many challenges it wrote the same line 178 times for one
// challenge, and what it decided meanwhile was lost under it.
func TestTheCommanderSaysOnceWhyAChallengeWasPlannedForInsteadOfAThirdBlitzOperator(t *testing.T) {
	ctx := context.Background()
	b, err := board.Open(filepath.Join(t.TempDir(), "lance.db"))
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
		id := fmt.Sprintf("operator-blitz-%d", i)
		if err := b.StartOperatorRun(ctx, board.OperatorRun{ID: id, ChallengeID: "c-2", Role: "blitz", Tier: "fast", StartedAt: 1, StartedNS: int64(i + 1)}); err != nil {
			t.Fatalf("start: %v", err)
		}
		if err := b.EndOperatorRun(ctx, id, "concluded", 50); err != nil {
			t.Fatalf("end: %v", err)
		}
	}
	if err := b.AddActiveElapsed(ctx, "c-2", int64((5 * time.Minute).Seconds())); err != nil {
		t.Fatalf("elapsed: %v", err)
	}
	sp := &runningSpawner{}
	q := New(b, nil, sp, CommanderConfig{MaxConcurrentChallenges: 2})
	var logged bytes.Buffer
	log.SetOutput(&logged)
	defer log.SetOutput(os.Stderr)
	// The first tick changes the stage and says so. On the ticks that follow
	// the operators of the plan are at work, and the stage is not changed again.
	if err := q.Tick(ctx, time.Unix(1_700_000_000, 0), 0); err != nil {
		t.Fatalf("first tick: %v", err)
	}
	sp.running = 2
	for i := 1; i < 5; i++ {
		if err := q.Tick(ctx, time.Unix(1_700_000_000+int64(i), 0), 0); err != nil {
			t.Fatalf("tick %d: %v", i+1, err)
		}
	}
	if n := strings.Count(logged.String(), "two blitz operators have run on it and it is unsolved"); n != 1 {
		t.Fatalf("the reason is said %d times over five ticks, once is meant:\n%s", n, logged.String())
	}
}

func TestParkingReleasesTargetAndEndgameSaturatesSlots(t *testing.T) {
	ctx := context.Background()
	b := openCommanderBoard(t)
	for _, c := range []board.Challenge{
		{ID: "c1", Title: "one", Track: board.TrackWeb, Difficulty: board.DiffEasy, Status: board.StatusSquad, BasePoints: 100},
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
	q := New(b, nil, sp, CommanderConfig{MaxConcurrentChallenges: 3})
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

func TestNarrowHardSkipsBlitzAndOutputDrivenMilestoneWindows(t *testing.T) {
	ctx := context.Background()
	b := openCommanderBoard(t)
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
	flags := map[string][2]int{
		"hard-narrow": {0, 1},
		"multi-chain": {0, 6},
		"queued-new":  {0, 1},
	}

	qSingle := New(b, nil, sp, CommanderConfig{
		MaxConcurrentChallenges:  1,
		MaxTotalOperators:        10,
		MinOperatorsPerChallenge: 1,
		MaxOperatorsPerChallenge: 8,
		ChallengeBudget:          18 * time.Minute,
	})
	qSingle.SetAllowlist([]string{"hard-narrow", "multi-chain", "queued-new"})
	qSingle.SetFlagCount(func(id string) int { return flags[id][1] })
	qSingle.SetFlagProgress(func(id string) (int, int) { return flags[id][0], flags[id][1] })

	if !qSingle.HasUntouchedPending() {
		t.Fatal("expected HasUntouchedPending=true before all challenges start")
	}
	if err := qSingle.Tick(ctx, time.Unix(1_700_000_100, 0), 0); err != nil {
		t.Fatalf("tick 1: %v", err)
	}
	hn, _ := b.GetChallenge(ctx, "hard-narrow")
	if hn.Status != board.StatusSquad {
		t.Fatalf("narrow single-flag Hard challenge must skip Blitz directly into Squad, got status=%s actions=%v", hn.Status, sp.actions)
	}
	// Multi-chain starts on the clean 18m base lease (0 upfront bonus; extensions earned via milestones/flags).
	mc, _ := b.GetChallenge(ctx, "multi-chain")
	if mc.BudgetBonusSec != 0 {
		t.Fatalf("multi-flag initial bonus should be 0 (pure output-driven lease), got %ds", mc.BudgetBonusSec)
	}
	// Rapid surface flags at t=90s should not inflate Phase-1 budget when >=9m headroom remains.
	_ = b.AddActiveElapsed(ctx, "multi-chain", 90)
	if g := qSingle.MultiFlagBonus(ctx, *mc); g != 0 {
		t.Fatalf("at 90s elapsed with 16.5m remaining (>=9m), Phase-1 sliding bonus should be 0, got %s", g)
	}
	// Near end of 18m (at 15m elapsed -> 3m rem), Phase-1 sliding top-up grants +6m to 9m (= half of 18m), capped <=45m.
	_ = b.SetActiveElapsed(ctx, "multi-chain", int64((15 * time.Minute).Seconds()))
	g1 := qSingle.MultiFlagBonus(ctx, *mc)
	if g1 != 6*time.Minute {
		t.Fatalf("expected +6m sliding top-up to 9m headroom, got %s", g1)
	}
	_ = b.AddBudgetBonus(ctx, "multi-chain", int64((24 * time.Minute).Seconds())) // limit = 18+24 = 42m
	_ = b.SetActiveElapsed(ctx, "multi-chain", int64((38 * time.Minute).Seconds()))
	mc, _ = b.GetChallenge(ctx, "multi-chain")
	g2 := qSingle.MultiFlagBonus(ctx, *mc) // total=42m, phase1Cap=45m -> clamped to +3m!
	if g2 != 3*time.Minute {
		t.Fatalf("expected Phase-1 hard cap at 45m (+3m max), got %s", g2)
	}

	// Mark queued-new and multi-chain as started & parked -> enters Phase 2!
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
	// In Phase 2, MultiFlagBonus is uncapped and tops headroom up to 25m (>1h continuous).
	_ = b.SetActiveElapsed(ctx, "multi-chain", int64((37 * time.Minute).Seconds())) // limit = 42m, rem = 5m
	mcAfter, _ := b.GetChallenge(ctx, "multi-chain")
	gPhase2 := qSingle.MultiFlagBonus(ctx, *mcAfter)
	if gPhase2 != 20*time.Minute {
		t.Fatalf("Phase-2 sliding bonus should top 5m remaining up to 25m (+20m), got %s", gPhase2)
	}
}

func TestOutputDrivenMilestoneLeaseAndZeroOutputEarlyStop(t *testing.T) {
	ctx := context.Background()
	b := openCommanderBoard(t)
	for _, c := range []board.Challenge{
		{ID: "stalled", Title: "noisy zero output", Track: board.TrackWeb, Difficulty: board.DiffHard, Status: board.StatusSquad, FirstStartedAt: 100, BasePoints: 500, TargetEndpoints: []string{"10.0.0.1:80"}},
		{ID: "progressing", Title: "milestone breakthroughs", Track: board.TrackWeb, Difficulty: board.DiffHard, Status: board.StatusSquad, FirstStartedAt: 100, BasePoints: 500, TargetEndpoints: []string{"10.0.0.2:80"}},
		{ID: "waiting", Title: "waiting peer", Track: board.TrackWeb, Difficulty: board.DiffMedium, Status: board.StatusParked, FirstStartedAt: 100, ParkCount: 1, BasePoints: 100, TargetEndpoints: []string{"10.0.0.3:80"}},
	} {
		if err := b.UpsertChallenge(ctx, c); err != nil {
			t.Fatalf("upsert %s: %v", c.ID, err)
		}
	}

	sp := &recordSpawner{}
	q := New(b, nil, sp, CommanderConfig{
		MaxConcurrentChallenges:  2,
		MaxTotalOperators:        8,
		MinOperatorsPerChallenge: 1,
		MaxOperatorsPerChallenge: 6,
		ChallengeBudget:          18 * time.Minute,
	})
	// Seed initial visit baselines at 2m elapsed.
	_ = b.SetActiveElapsed(ctx, "stalled", int64((2 * time.Minute).Seconds()))
	_ = b.SetActiveElapsed(ctx, "progressing", int64((2 * time.Minute).Seconds()))
	if err := q.Tick(ctx, time.Unix(1_700_000_010, 0), 0); err != nil {
		t.Fatalf("seed tick: %v", err)
	}

	// Add ONLY noisy L0 recon notes to "stalled", and a real L2 credential breakthrough to "progressing".
	artS, _ := b.AddArtifact(ctx, board.Artifact{ChallengeID: "stalled", Kind: "cmd", FilePath: filepath.Join(t.TempDir(), "s.log"), SHA256: "01", SizeBytes: 4})
	_, _ = b.AddFact(ctx, board.Fact{ChallengeID: "stalled", Kind: "note", Title: "scanned 20 directories", Summary: "all 404", EvidenceArtifactID: artS, CreatorOperator: "op1"})
	_, _ = b.AddFact(ctx, board.Fact{ChallengeID: "stalled", Kind: "service", Title: "nginx 1.24", Summary: "banner", EvidenceArtifactID: artS, CreatorOperator: "op1"})

	artP, _ := b.AddArtifact(ctx, board.Artifact{ChallengeID: "progressing", Kind: "cmd", FilePath: filepath.Join(t.TempDir(), "p.log"), SHA256: "02", SizeBytes: 4})
	_, _ = b.AddFact(ctx, board.Fact{ChallengeID: "progressing", Kind: "cred", Title: "staff session secret leaked", Summary: "JWT_SECRET=super", EvidenceArtifactID: artP, CreatorOperator: "op2"})

	// Advance both to 18m (end of base lease).
	_ = b.SetActiveElapsed(ctx, "stalled", int64((18 * time.Minute).Seconds()))
	_ = b.SetActiveElapsed(ctx, "progressing", int64((18 * time.Minute).Seconds()))
	if err := q.Tick(ctx, time.Unix(1_700_000_100, 0), 0); err != nil {
		t.Fatalf("18m checkpoint tick: %v", err)
	}

	stalledCh, _ := b.GetChallenge(ctx, "stalled")
	if stalledCh.Status != board.StatusParked || stalledCh.BudgetBonusSec != 0 {
		t.Fatalf("zero-output noisy challenge must park at 18m with 0 bonus, got status=%s bonus=%ds", stalledCh.Status, stalledCh.BudgetBonusSec)
	}
	progCh, _ := b.GetChallenge(ctx, "progressing")
	if progCh.Status != board.StatusSquad || progCh.BudgetBonusSec != int64((8*time.Minute).Seconds()) {
		t.Fatalf("L2 breakthrough challenge must receive +8m milestone extension (18m -> 26m), got status=%s bonus=%ds", progCh.Status, progCh.BudgetBonusSec)
	}

	// Without a SECOND new breakthrough, "progressing" must park cleanly at 26m (no infinite double-dipping on the first cred).
	_ = b.SetActiveElapsed(ctx, "progressing", int64((26 * time.Minute).Seconds()))
	if err := q.Tick(ctx, time.Unix(1_700_000_200, 0), 0); err != nil {
		t.Fatalf("26m checkpoint tick: %v", err)
	}
	progAfter, _ := b.GetChallenge(ctx, "progressing")
	if progAfter.Status != board.StatusParked {
		t.Fatalf("without a 2nd L2/L3 breakthrough, challenge must park at 26m, got status=%s bonus=%ds", progAfter.Status, progAfter.BudgetBonusSec)
	}
}

func TestPass2TwoWaveZeroOutputEvictionAndFairRoundRobinRotation(t *testing.T) {
	ctx := context.Background()
	b := openCommanderBoard(t)
	// Simulate Pass 2: an 1800pt partial multi-flag challenge ("multi-hog") occupies
	// the single active slot, while two 100pt single-flag challenges wait in Parked (ParkCount=1).
	for _, c := range []board.Challenge{
		{ID: "multi-hog", Title: "high point multi", Track: board.TrackIntranet, Difficulty: board.DiffHard, Status: board.StatusSquad, FirstStartedAt: 50, BasePoints: 1800, TargetEndpoints: []string{"10.0.0.9:80"}},
		{ID: "single-a", Title: "low point A", Track: board.TrackWeb, Difficulty: board.DiffHard, Status: board.StatusParked, FirstStartedAt: 60, BasePoints: 100, TargetEndpoints: []string{"10.0.1.1:80"}},
		{ID: "single-b", Title: "low point B", Track: board.TrackWeb, Difficulty: board.DiffHard, Status: board.StatusParked, FirstStartedAt: 70, BasePoints: 100, TargetEndpoints: []string{"10.0.1.2:80"}},
	} {
		if err := b.UpsertChallenge(ctx, c); err != nil {
			t.Fatalf("upsert %s: %v", c.ID, err)
		}
		_ = b.IncrementParkCount(ctx, c.ID) // All 3 completed Pass 1 (ParkCount = 1)
	}
	_ = b.SetActiveElapsed(ctx, "multi-hog", int64((20 * time.Minute).Seconds()))
	_ = b.AddBudgetBonus(ctx, "multi-hog", int64((18 * time.Minute).Seconds())) // 36m total lease -> plenty of slice left at 32m!
	_ = b.SetActiveElapsed(ctx, "single-a", int64((18 * time.Minute).Seconds()))
	_ = b.SetActiveElapsed(ctx, "single-b", int64((18 * time.Minute).Seconds()))

	sp := &runningSpawner{}
	q := New(b, nil, sp, CommanderConfig{
		MaxConcurrentChallenges:  1,
		MaxTotalOperators:        6,
		MinOperatorsPerChallenge: 1,
		MaxOperatorsPerChallenge: 6,
		ChallengeBudget:          18 * time.Minute,
	})
	q.SetFlagCount(func(id string) int {
		if id == "multi-hog" {
			return 6
		}
		return 1
	})
	q.SetFlagProgress(func(id string) (int, int) {
		if id == "multi-hog" {
			return 2, 6
		}
		return 0, 1
	})

	artH, _ := b.AddArtifact(ctx, board.Artifact{ChallengeID: "multi-hog", Kind: "cmd", FilePath: filepath.Join(t.TempDir(), "h.log"), SHA256: "99", SizeBytes: 4})

	// Wave 1 opens on multi-hog, writes only a noisy note, and ends.
	q.ensureVisitBaseline(ctx, board.Challenge{ID: "multi-hog", ActiveElapsedSec: int64((20 * time.Minute).Seconds())}, time.Unix(1_700_000_500, 0))
	q.noteRound("multi-hog")
	_, _ = b.AddFact(ctx, board.Fact{ChallengeID: "multi-hog", Kind: "note", Title: "wave 1 recon note", Summary: "nothing new", EvidenceArtifactID: artH, CreatorOperator: "op1"})
	_ = b.SetActiveElapsed(ctx, "multi-hog", int64((26 * time.Minute).Seconds()))
	sp.running = 0
	if err := q.Tick(ctx, time.Unix(1_700_001_000, 0), 0); err != nil {
		t.Fatalf("after wave 1: %v", err)
	}
	if got := q.NoProgressRounds("multi-hog"); got != 1 {
		t.Fatalf("noisy note must NOT reset noProgress; want 1, got %d", got)
	}

	// Wave 2 opens on multi-hog, writes another noisy note + speculative vuln_lead signal, and ends.
	q.noteRound("multi-hog")
	_, _ = b.AddFact(ctx, board.Fact{ChallengeID: "multi-hog", Kind: "service", Title: "wave 2 port scan", Summary: "same ports", EvidenceArtifactID: artH, CreatorOperator: "op2"})
	_, _ = b.EmitSignal(ctx, board.Signal{ChallengeID: "multi-hog", Kind: board.SigVulnLead, Title: "maybe try another header", EvidenceArtifactID: artH, PriorityBase: 2.0, CreatorOperator: "op2", CreatedAt: time.Now()})
	_ = b.SetActiveElapsed(ctx, "multi-hog", int64((32 * time.Minute).Seconds())) // 4m still left on 36m slice, yet 2 zero-output waves completed!
	if err := q.Tick(ctx, time.Unix(1_700_001_500, 0), 0); err != nil {
		t.Fatalf("after wave 2: %v", err)
	}
	hogAfter, _ := b.GetChallenge(ctx, "multi-hog")
	if hogAfter.Status != board.StatusParked || hogAfter.ParkCount != 2 {
		t.Fatalf("multi-hog must be evicted after 2 zero-output waves even with 18x higher points, got status=%s parkCount=%d", hogAfter.Status, hogAfter.ParkCount)
	}

	// Next tick: endgame unfreezes 1 challenge. Despite multi-hog's 1800pt ROI,
	// single-a / single-b (ParkCount=1 < multi-hog ParkCount=2) MUST win the slot!
	if err := q.Tick(ctx, time.Unix(1_700_001_510, 0), 0); err != nil {
		t.Fatalf("rotation unfreeze tick: %v", err)
	}
	hogStillParked, _ := b.GetChallenge(ctx, "multi-hog")
	if hogStillParked.Status != board.StatusParked {
		t.Fatalf("just-evicted multi-hog (ParkCount=2) must NOT re-unfreeze ahead of ParkCount=1 peers")
	}
	sa, _ := b.GetChallenge(ctx, "single-a")
	sb, _ := b.GetChallenge(ctx, "single-b")
	if sa.Status == board.StatusParked && sb.Status == board.StatusParked {
		t.Fatalf("expected waiting 100pt peer to receive the rotated slot, got single-a=%s single-b=%s", sa.Status, sb.Status)
	}
}

type decCaptureSpawner struct {
	recordSpawner
	activeSolves int
	lastDec      StageDecision
}

func (s *decCaptureSpawner) ActiveSolveChallenges() int { return s.activeSolves }

func (s *decCaptureSpawner) SpawnForStage(_ context.Context, _ board.Challenge, dec StageDecision) error {
	s.actions = append(s.actions, dec.Action)
	s.lastDec = dec
	return nil
}

func TestSyntheticWordlistAndUnprovenVulnDoNotTriggerFalseMilestoneLease(t *testing.T) {
	ctx := context.Background()
	b := openCommanderBoard(t)

	ch := board.Challenge{
		ID: "tch3-47", Title: "Upload Board", Track: board.TrackWeb, Difficulty: board.DiffHard,
		Status: board.StatusSquad, FirstStartedAt: 100, BasePoints: 400,
		TargetEndpoints: []string{"10.0.184.16:8000"},
	}
	peer := board.Challenge{
		ID: "tch3-02", Title: "Waiting Peer", Track: board.TrackWeb, Difficulty: board.DiffHard,
		Status: board.StatusPending, BasePoints: 400,
		TargetEndpoints: []string{"10.0.184.19:80"},
	}
	if err := b.UpsertChallenge(ctx, ch); err != nil {
		t.Fatalf("upsert ch: %v", err)
	}
	if err := b.UpsertChallenge(ctx, peer); err != nil {
		t.Fatalf("upsert peer: %v", err)
	}

	sp := &decCaptureSpawner{activeSolves: 1}
	q := New(b, nil, sp, CommanderConfig{
		ChallengeBudget:          22 * time.Minute,
		MaxConcurrentChallenges:  1,
		MaxTotalOperators:        12,
		MinOperatorsPerChallenge: 1,
		MaxOperatorsPerChallenge: 8,
	})
	baseNow := time.Unix(1_700_010_000, 0)
	if err := q.Tick(ctx, baseNow, 0); err != nil {
		t.Fatalf("tick 1: %v", err)
	}

	artID, _ := b.AddArtifact(ctx, board.Artifact{ChallengeID: "tch3-47", Kind: "cmd", FilePath: "/tmp/a.log", SHA256: "ab", SizeBytes: 12})
	// 1) Synthetic afterScout "contextual wordlist" (SigCredential) + unexploited "vuln" observation:
	_, _ = b.EmitSignal(ctx, board.Signal{
		ChallengeID: "tch3-47", Kind: board.SigCredential, Title: "contextual wordlist",
		PayloadJSON: `{"entries":42}`, PriorityBase: 3.0, CreatorOperator: "scout_1", CreatedAt: baseNow,
	})
	_, _ = b.AddFact(ctx, board.Fact{
		ChallengeID: "tch3-47", Kind: "vuln", Title: "Upload endpoint accepts .svg files",
		Summary: "Needs further check whether XSS or XXE exists", EvidenceArtifactID: artID, CreatorOperator: "striker_1",
	})

	// At 22m boundary with zero real breakthrough, challenge MUST park (no false +15m extension!).
	_ = b.SetActiveElapsed(ctx, "tch3-47", int64((22 * time.Minute).Seconds()))
	if err := q.Tick(ctx, baseNow.Add(23*time.Minute), 0); err != nil {
		t.Fatalf("tick at 22m: %v", err)
	}
	after, _ := b.GetChallenge(ctx, "tch3-47")
	if after.Status != board.StatusParked || after.BudgetBonusSec != 0 {
		t.Fatalf("expected zero-breakthrough challenge to park at 22m without false bonus, got status=%s bonus=%ds", after.Status, after.BudgetBonusSec)
	}
}

func TestCTFSingleEndpointHardChallengeIsNotClampedToOneOperator(t *testing.T) {
	ctx := context.Background()
	b := openCommanderBoard(t)

	ch := board.Challenge{
		ID: "tch3-27", Title: "Publishing Platform", Track: board.TrackWeb, Difficulty: board.DiffHard,
		Status: board.StatusSquad, FirstStartedAt: 100, BasePoints: 500,
		TargetEndpoints: []string{"10.0.184.17:2368"},
	}
	if err := b.UpsertChallenge(ctx, ch); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	artID, _ := b.AddArtifact(ctx, board.Artifact{ChallengeID: "tch3-27", Kind: "cmd", FilePath: "/tmp/s.log", SHA256: "cd", SizeBytes: 10})
	_, _ = b.AddFact(ctx, board.Fact{
		ChallengeID: "tch3-27", Kind: "service", Title: "Ghost CMS on :2368",
		Summary: "HTTP 200 Ghost 5.x", EvidenceArtifactID: artID, CreatorOperator: "scout_1",
	})
	_ = b.StartOperatorRun(ctx, board.OperatorRun{ID: "scout_1", ChallengeID: "tch3-27", Role: "scout", StartedAt: 90})
	_ = b.EndOperatorRun(ctx, "scout_1", "completed", 5)

	sp := &decCaptureSpawner{}
	q := New(b, nil, sp, CommanderConfig{
		ChallengeBudget:          22 * time.Minute,
		MaxConcurrentChallenges:  3,
		MaxTotalOperators:        12,
		MinOperatorsPerChallenge: 1,
		MaxOperatorsPerChallenge: 8,
	})
	q.SetPlanner(NewModelPlanner(&planModel{text: `{"rationale":"3 orthogonal web lanes","roles":[
		{"role":"striker","count":1,"lane":"static-audit","scope_key":"10.0.184.17:2368/js-routes","focus":"JS bundle & admin routes","goal":"extract API routes and auth tokens"},
		{"role":"striker","count":1,"lane":"proto-variant","scope_key":"10.0.184.17:2368/ghost-cve","focus":"Ghost 5.x CVE verification","goal":"test file read / template injection"},
		{"role":"striker","count":1,"lane":"auth-session","scope_key":"10.0.184.17:2368/members-api","focus":"members & webhook auth","goal":"test auth bypass and SSRF"}
	]}`}))
	if err := q.Tick(ctx, time.Unix(1_700_020_000, 0), 0); err != nil {
		t.Fatalf("tick: %v", err)
	}
	if sp.lastDec.MaxOperators < 3 {
		t.Fatalf("single-endpoint Hard CTF challenge must keep >=3 orthogonal lanes, got MaxOperators=%d", sp.lastDec.MaxOperators)
	}
	if sp.lastDec.Plan != nil {
		tot := 0
		for _, r := range sp.lastDec.Plan.Roles {
			tot += r.Count
		}
		if tot < 3 {
			t.Fatalf("expected CTF plan to retain >=3 operators (not clamped by EffectivePlanQuota), got %d roles=%+v", tot, sp.lastDec.Plan.Roles)
		}
	}
}

func TestInferTrackWordBoundariesAndMixedFullChain(t *testing.T) {
	// Substring traps must not false-trigger binary ("elf" in "shelf"/"self")
	// or intranet ("apt" in "captcha"/"capture" or container entry IP 10.0.x.x).
	webCases := []board.Challenge{
		{Title: "Digital Shelf", Description: "Browse items and self-hosted docs", TargetEndpoints: []string{"http://10.0.187.5:8080/"}},
		{Title: "Captcha Portal", Description: "Capture the login session", TargetEndpoints: []string{"http://10.0.12.3:80/"}},
	}
	for _, ch := range webCases {
		if got := InferTrack(ch); got != board.TrackWeb {
			t.Errorf("InferTrack(%q) = %s, want web", ch.Title, got)
		}
		if isBinaryLikeChallenge(ch) {
			t.Errorf("isBinaryLikeChallenge(%q) = true, want false", ch.Title)
		}
		if isIntranetLikeChallenge(ch, nil) {
			t.Errorf("isIntranetLikeChallenge(%q) = true, want false", ch.Title)
		}
	}

	// Genuine cross-domain challenges must promote directly to TrackFullChain.
	mixedCases := []board.Challenge{
		{Title: "Portal & Firmware", Description: "Web portal login exposing an ELF firmware binary to reverse"},
		{Title: "Audit to AD", Description: "白盒源码审计后横向渗透进入内网域控"},
		{Title: "Pwn & Pivot", Description: "Exploit the binary ELF service and pivot over SMB into the internal network"},
	}
	for _, ch := range mixedCases {
		if got := InferTrack(ch); got != board.TrackFullChain {
			t.Errorf("InferTrack(%q) = %s, want full_chain", ch.Title, got)
		}
	}
}

func TestCommanderRuntimeUpgradeToFullChainOnCrossDomainSignal(t *testing.T) {
	ctx := context.Background()
	b := openCommanderBoard(t)
	_ = b.UpsertChallenge(ctx, board.Challenge{
		ID: "mix-01", Title: "Digital Shelf", Description: "Web portal with captcha",
		Track: board.TrackWeb, Difficulty: board.DiffMedium, Status: board.StatusSquad,
		BasePoints: 400, TargetEndpoints: []string{"http://10.0.187.5:8080/"},
	})
	sp := &ladderSpawner{}
	q := New(b, nil, sp, CommanderConfig{})
	now := time.Unix(1_700_030_000, 0)
	if err := q.Tick(ctx, now, 0); err != nil {
		t.Fatalf("first tick: %v", err)
	}
	got, _ := b.GetChallenge(ctx, "mix-01")
	if got.Track != board.TrackWeb {
		t.Fatalf("pure web challenge with shelf/captcha must stay web, got %s", got.Track)
	}
	// Once an operator discovers a binary artifact on the Web target, Commander
	// upgrades the track to TrackFullChain so binary + web lanes stay unlocked.
	_, err := b.EmitSignal(ctx, board.Signal{
		ChallengeID: "mix-01", Kind: board.SigBinarySample, Title: "Extracted helper ELF",
		PriorityBase: 8, HalfLifeSec: 3600, CreatorOperator: "op1", CreatedAt: now,
	})
	if err != nil {
		t.Fatalf("EmitSignal: %v", err)
	}
	if err := q.Tick(ctx, now.Add(5*time.Second), 0); err != nil {
		t.Fatalf("second tick: %v", err)
	}
	got, _ = b.GetChallenge(ctx, "mix-01")
	if got.Track != board.TrackFullChain {
		t.Fatalf("expected runtime upgrade to full_chain after SigBinarySample, got %s", got.Track)
	}
}
