package commander

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/llsforset/blacklance/internal/board"
)

// The difficulty of a challenge is corrected as the work goes: a full round
// of the squad that ends without a flag says the challenge is harder than it
// was taken to be, and a solve that came fast says it was easier. How many
// operators a plan may name follows the difficulty.

// inTheSquad is how much active time a challenge is given in the tests to
// stand in the squad stage: past the line where an easy challenge still has
// its blitz operator, and inside the stages the code tier works alone. It is read
// from the ladder, so it holds whatever the challenge budget is.
var inTheSquad = BlitzUntil(0) + time.Minute

// easyChallenge is a challenge in the squad stage, graded easy, with one
// round of operators written down as ended.
func gradedChallenge(t *testing.T, b *board.Board, diff board.Difficulty, endedRounds int) {
	t.Helper()
	ctx := context.Background()
	if err := b.UpsertChallenge(ctx, board.Challenge{ID: "c1", Title: "Console", Track: board.TrackWeb, Difficulty: diff, BasePoints: 300, Status: board.StatusSquad, FirstStartedAt: time.Now().Add(-30 * time.Minute).Unix()}); err != nil {
		t.Fatal(err)
	}
	_ = b.AddActiveElapsed(ctx, "c1", int64(inTheSquad.Seconds()))
	// Four leads, so that the limit of the plan and not the number of leads
	// says how many operators are named.
	for i, title := range []string{"sqli in /login", "xss in the search box", "the token is predictable", "the upload takes a web shell"} {
		if _, err := b.EmitSignal(ctx, board.Signal{ChallengeID: "c1", Kind: board.SigVulnLead, Title: title, PriorityBase: float64(6 - i), CreatorOperator: "scout"}); err != nil {
			t.Fatal(err)
		}
	}
	// Each round is a plan whose operators have ended.
	for r := 0; r < endedRounds; r++ {
		if err := b.SavePlan(ctx, board.Plan{ID: "plan_r" + string(rune('0'+r)), Challenge: "c1", Action: string(ActionSquad), Tier: "code", Source: PlanSourceRule, CreatedAt: int64(100 + r)}, []board.PlanRole{{Role: RoleExploit, Count: 1, Goal: "work the lead"}}); err != nil {
			t.Fatal(err)
		}
		id := "c1_exploit_r" + string(rune('0'+r))
		if err := b.StartOperatorRun(ctx, board.OperatorRun{ID: id, ChallengeID: "c1", Role: "exploit", Tier: "code", StartedAt: 100 + int64(r), StartedNS: int64(100+r) * 1e9, Mission: "work the lead"}); err != nil {
			t.Fatal(err)
		}
		if err := b.EndOperatorRun(ctx, id, board.OutcomeProgress, 5); err != nil {
			t.Fatal(err)
		}
	}
}

// A round of the squad that ended without a flag raises the difficulty one
// step, once for that round: the tick that follows the end of the round
// raises it and sends the next round, and nothing raises it again while that
// round runs. A second round that comes to nothing raises it again; hard is
// the top.
func TestARoundWithoutAFlagRaisesTheDifficulty(t *testing.T) {
	ctx := context.Background()
	b := openCommanderBoard(t)
	gradedChallenge(t, b, board.DiffEasy, 0)
	sp := &capturingSpawner{}
	q := New(b, nil, sp, CommanderConfig{MaxOperatorsPerChallenge: 3})
	q.SetAdaptiveDifficulty(true)
	difficulty := func() board.Difficulty {
		c, _ := b.GetChallenge(ctx, "c1")
		return c.Difficulty
	}
	// The first round is sent: nothing has come of nothing yet.
	if err := q.Tick(ctx, time.Now(), 0); err != nil {
		t.Fatal(err)
	}
	if d := difficulty(); d != board.DiffEasy {
		t.Fatalf("sending the first round changes nothing: %s", d)
	}
	// The round runs.
	sp.running = 1
	if err := q.Tick(ctx, time.Now(), 0); err != nil {
		t.Fatal(err)
	}
	if d := difficulty(); d != board.DiffEasy {
		t.Fatalf("while the round runs the difficulty stays: %s", d)
	}
	// The round ended without a flag.
	sp.running = 0
	if err := q.Tick(ctx, time.Now(), 0); err != nil {
		t.Fatal(err)
	}
	if d := difficulty(); d != board.DiffMedium {
		t.Fatalf("a round that ended without a flag raises easy to medium: %s", d)
	}
	// The second round runs and ends the same way.
	sp.running = 1
	if err := q.Tick(ctx, time.Now(), 0); err != nil {
		t.Fatal(err)
	}
	sp.running = 0
	if err := q.Tick(ctx, time.Now(), 0); err != nil {
		t.Fatal(err)
	}
	if d := difficulty(); d != board.DiffHard {
		t.Fatalf("a second round without a flag raises it to hard: %s", d)
	}
	// A third round ends the same way: hard is the top.
	sp.running = 1
	if err := q.Tick(ctx, time.Now(), 0); err != nil {
		t.Fatal(err)
	}
	sp.running = 0
	if err := q.Tick(ctx, time.Now(), 0); err != nil {
		t.Fatal(err)
	}
	if d := difficulty(); d != board.DiffHard {
		t.Fatalf("hard is the top: %s", d)
	}
}

// With the switch off a round without a flag changes nothing.
func TestWithTheSwitchOffARoundWithoutAFlagChangesNothing(t *testing.T) {
	ctx := context.Background()
	b := openCommanderBoard(t)
	gradedChallenge(t, b, board.DiffEasy, 0)
	sp := &capturingSpawner{}
	q := New(b, nil, sp, CommanderConfig{MaxOperatorsPerChallenge: 3})
	if err := q.Tick(ctx, time.Now(), 0); err != nil {
		t.Fatal(err)
	}
	sp.running = 1
	if err := q.Tick(ctx, time.Now(), 0); err != nil {
		t.Fatal(err)
	}
	sp.running = 0
	if err := q.Tick(ctx, time.Now(), 0); err != nil {
		t.Fatal(err)
	}
	if c, _ := b.GetChallenge(ctx, "c1"); c.Difficulty != board.DiffEasy {
		t.Fatalf("with the switch off the difficulty stays as it was: %s", c.Difficulty)
	}
}

// A challenge solved within the fast-solve window has its difficulty lowered
// one step when the commander sees it solved; easy is the bottom, and a solve
// that took longer changes nothing.
func TestAFastSolveLowersTheDifficulty(t *testing.T) {
	for _, tc := range []struct {
		name   string
		before board.Difficulty
		took   time.Duration
		want   board.Difficulty
	}{
		{"hard solved fast", board.DiffHard, 3 * time.Minute, board.DiffMedium},
		{"medium solved fast", board.DiffMedium, 4 * time.Minute, board.DiffEasy},
		{"easy solved fast", board.DiffEasy, time.Minute, board.DiffEasy},
		{"hard solved slow", board.DiffHard, 20 * time.Minute, board.DiffHard},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			b := openCommanderBoard(t)
			gradedChallenge(t, b, tc.before, 1)
			// The squad's clock says how long operators worked on it.
			_ = b.SetStatus(ctx, "c1", board.StatusSolved)
			_ = b.SetActiveElapsed(ctx, "c1", int64(tc.took.Seconds()))
			q := New(b, nil, &capturingSpawner{}, CommanderConfig{MaxOperatorsPerChallenge: 3})
			q.SetAdaptiveDifficulty(true)
			if err := q.Tick(ctx, time.Now(), 0); err != nil {
				t.Fatal(err)
			}
			if c, _ := b.GetChallenge(ctx, "c1"); c.Difficulty != tc.want {
				t.Fatalf("%s: %s solved in %s becomes %s, not %s", tc.name, tc.before, tc.took, tc.want, c.Difficulty)
			}
		})
	}
}

// A challenge lowered for a fast solve is not lowered again by the ticks that
// follow: every tick sees the same solved challenge and the same short time,
// and a hard challenge would be walked down to easy one step a tick.
func TestAFastSolveLowersTheDifficultyOnce(t *testing.T) {
	ctx := context.Background()
	b := openCommanderBoard(t)
	gradedChallenge(t, b, board.DiffHard, 1)
	_ = b.SetStatus(ctx, "c1", board.StatusSolved)
	_ = b.SetActiveElapsed(ctx, "c1", 60)
	q := New(b, nil, &capturingSpawner{}, CommanderConfig{MaxOperatorsPerChallenge: 3})
	q.SetAdaptiveDifficulty(true)
	for i := 0; i < 4; i++ {
		if err := q.Tick(ctx, time.Now(), 0); err != nil {
			t.Fatal(err)
		}
		if c, _ := b.GetChallenge(ctx, "c1"); c.Difficulty != board.DiffMedium {
			t.Fatalf("tick %d: a hard challenge solved in a minute is lowered to medium once and stays there, not %s", i, c.Difficulty)
		}
	}
}

// How many operators a plan may name follows the difficulty: an easy challenge
// one fewer, a hard one one more, never none and never past the hard limit.
func TestTheNumberOfOperatorsFollowsTheDifficulty(t *testing.T) {
	for _, tc := range []struct {
		diff board.Difficulty
		want int
	}{
		{board.DiffEasy, 2}, {board.DiffMedium, 3}, {board.DiffHard, 4}, {board.DiffUnknown, 3},
	} {
		ctx := context.Background()
		b := openCommanderBoard(t)
		gradedChallenge(t, b, tc.diff, 0)
		sp := &capturingSpawner{}
		q := New(b, nil, sp, CommanderConfig{MaxOperatorsPerChallenge: 3})
		q.SetAdaptiveDifficulty(true)
		if err := q.Tick(ctx, time.Now(), 0); err != nil {
			t.Fatal(err)
		}
		if len(sp.decisions) == 0 || sp.decisions[0].Plan == nil {
			t.Fatalf("the challenge gets a plan: %+v", sp.decisions)
		}
		if got := operatorsNamed(sp.decisions[0].Plan); got != tc.want {
			t.Fatalf("%s names %d operators in its rule plan, not %d: %+v", tc.diff, got, tc.want, sp.decisions[0].Plan.Roles)
		}
	}
}

// operatorsNamed counts the operators a plan names.
func operatorsNamed(p *PlanWithRoles) int {
	n := 0
	for _, r := range p.Roles {
		n += r.Count
	}
	return n
}

// A plan says how many operators a challenge may have at most, so that the page
// of the challenge tells whoever reads it why the plan is as large as it is.
// With the switch off the plan says nothing of it, as before.
func TestAPlanSaysHowManyOperatorsTheChallengeMayHave(t *testing.T) {
	for _, tc := range []struct {
		diff board.Difficulty
		want string
	}{
		{board.DiffEasy, "At most 2 operators in a plan"}, {board.DiffMedium, "At most 3 operators in a plan"}, {board.DiffHard, "At most 4 operators in a plan"},
	} {
		ctx := context.Background()
		b := openCommanderBoard(t)
		gradedChallenge(t, b, tc.diff, 0)
		q := New(b, nil, &capturingSpawner{}, CommanderConfig{MaxOperatorsPerChallenge: 3})
		q.SetAdaptiveDifficulty(true)
		if err := q.Tick(ctx, time.Now(), 0); err != nil {
			t.Fatal(err)
		}
		p, _, err := b.LatestPlan(ctx, "c1")
		if err != nil || p == nil {
			t.Fatalf("the challenge has a plan: %v %v", err, p)
		}
		for _, want := range []string{tc.want, string(tc.diff)} {
			if !strings.Contains(p.Rationale, want) {
				t.Fatalf("the plan for a %s challenge says %q in its rationale: %q", tc.diff, want, p.Rationale)
			}
		}
	}
	ctx := context.Background()
	b := openCommanderBoard(t)
	gradedChallenge(t, b, board.DiffEasy, 0)
	q := New(b, nil, &capturingSpawner{}, CommanderConfig{MaxOperatorsPerChallenge: 3})
	if err := q.Tick(ctx, time.Now(), 0); err != nil {
		t.Fatal(err)
	}
	if p, _, _ := b.LatestPlan(ctx, "c1"); p == nil || strings.Contains(p.Rationale, "At most") {
		t.Fatalf("with the switch off the plan does not speak of a limit: %+v", p)
	}
}
