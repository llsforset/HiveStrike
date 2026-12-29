package operators

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/llsforset/blacklance/internal/arena"
	"github.com/llsforset/blacklance/internal/board"
	"github.com/llsforset/blacklance/internal/commander"
	"github.com/llsforset/blacklance/internal/validator"
)

// How a operator's try at a lead can end, and how each is written down.

// waitOperator waits for every operator of the runner to end.
func waitOperator(t *testing.T, sr *SquadRunner) {
	t.Helper()
	idle, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := sr.WaitIdle(idle); err != nil {
		t.Fatalf("the operator did not end: %v", err)
	}
}

// A operator that puts nothing on the board, and brings back no flag the validator
// can stand behind, closes its attempt as failed with nothing said of why:
// the try simply came to nothing.
func TestATryThatComesToNothingIsFailedWithNothingSaidOfWhy(t *testing.T) {
	f := newLeadFixture(t, func(lead string) string {
		return `{"facts":[],"signals":[],"dead_ends":[],"flags":[{"flag":"flag{made_up_by_the_model_x}","artifact_id":"","based_on":["` + lead + `"]}]}`
	})
	f.send(t, 1)
	attempts, _ := f.b.AttemptsOf(context.Background(), f.sig)
	if len(attempts) != 1 || attempts[0].Outcome != board.OutcomeFailed || attempts[0].Note != "" {
		t.Fatalf("a try that came to nothing is failed, with nothing said of why: %+v", attempts)
	}
}

// A operator that is stopped, because its challenge was solved or the engine is
// shutting down, did not get to finish its try: the attempt is closed as a
// timeout, and its approach is not one that failed.
func TestAOperatorThatIsStoppedClosesItsAttemptAsTimeout(t *testing.T) {
	// The model holds its answer until the test lets it go: the operator is at work
	// on the lead meanwhile, and is stopped there.
	release := make(chan struct{})
	var released sync.Once
	defer releaseOnce(&released, release)
	f := newLeadFixture(t, func(string) string {
		<-release
		return `{"facts":[],"signals":[],"dead_ends":[],"flags":[]}`
	})
	if err := f.sr.SpawnForStage(context.Background(), f.ch, commander.StageDecision{Action: commander.ActionSquad, Tier: "fast"}); err != nil {
		t.Fatal(err)
	}
	// The operator is at work on the lead: its attempt is open.
	deadline := time.Now().Add(5 * time.Second)
	for {
		open, _ := f.b.OpenAttempts(context.Background(), f.sig)
		if len(open) == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the operator's claim was not written down as an open attempt")
		}
		time.Sleep(5 * time.Millisecond)
	}
	// The challenge is cancelled under it. The operator ends without the model's
	// answer: it was stopped in the middle of its work.
	f.sr.CancelChallenge(f.ch.ID)
	releaseOnce(&released, release)
	waitOperator(t, f.sr)
	attempts, _ := f.b.AttemptsOf(context.Background(), f.sig)
	if len(attempts) != 1 || attempts[0].Outcome != board.OutcomeTimeout {
		t.Fatalf("a operator that was stopped did not get to try: %+v", attempts)
	}
	h, _ := f.b.SignalHistory(context.Background(), f.sig)
	if h.Worked || len(h.FailedApproaches) != 0 {
		t.Fatalf("a stopped operator's approach is not one that failed: %+v", h)
	}
}

// An attempt is written for a lead a operator claims and for no other operator: a
// scout works on the challenge, not on a lead.
func TestAnAttemptIsWrittenForALeadAndOnlyForALead(t *testing.T) {
	f := newLeadFixture(t, func(string) string { return `{"facts":[],"signals":[],"dead_ends":[],"flags":[]}` })
	if err := f.sr.SpawnForStage(context.Background(), f.ch, commander.StageDecision{Action: commander.ActionScout, Tier: "fast"}); err != nil {
		t.Fatal(err)
	}
	waitOperator(t, f.sr)
	attempts, _ := f.b.AttemptsOf(context.Background(), f.sig)
	if len(attempts) != 0 {
		t.Fatalf("a scout claims no lead and makes no attempt: %+v", attempts)
	}
}

// A operator that solves the challenge along its lead closes its attempt as
// progress. The flag is real to the validator: it appears in the output of a
// command the operator ran, and the range takes it.
func TestAOperatorThatSolvesTheChallengeAlongALeadClosesItsAttemptAsProgress(t *testing.T) {
	const flag = "flag{along_this_lead_ok}"
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(flag + "\n"))
	}))
	defer target.Close()
	var mu sync.Mutex
	lead, calls := "", 0
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(new(json.RawMessage))
		mu.Lock()
		n, id := calls, lead
		calls++
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		var answer reply
		if n == 0 {
			// The operator fetches the flag page: the output of the command is the
			// evidence for the flag.
			answer = reply{
				Choices: []replyChoice{{
					Finish: "tool_calls",
					Msg: replyMsg{Role: "assistant", Calls: []replyCall{{
						ID: "c0", Type: "function",
						Fn: replyFn{Name: "bash", Args: mustJSON(t, map[string]any{"command": "curl -fsS " + target.URL})},
					}}},
				}},
				Usage: replyUsage{P: 10, C: 5},
			}
		} else {
			report := `{"facts":[],"signals":[],"dead_ends":[],"flags":[{"flag":"` + flag + `","artifact_id":"","based_on":["` + id + `"]}]}`
			answer = reply{
				Choices: []replyChoice{{Finish: "stop", Msg: replyMsg{Role: "assistant", Content: report}}},
				Usage:   replyUsage{P: 10, C: 5},
			}
		}
		_ = json.NewEncoder(w).Encode(answer)
	}))
	defer model.Close()
	sr, b, ch := roomRunner(t, model.URL)
	// A range that takes this one flag.
	taking := &takingRange{flag: flag}
	sr.validator = validator.New(b, arena.NewFlagLedger(b, taking))
	ctx := context.Background()
	sig, err := b.EmitSignal(ctx, board.Signal{ChallengeID: "c1", Kind: board.SigVulnLead, Title: "the flag page", PriorityBase: 3, CreatorOperator: "scout"})
	if err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	lead = sig
	mu.Unlock()
	if err := sr.SpawnForStage(ctx, ch, commander.StageDecision{Action: commander.ActionSquad, Tier: "fast"}); err != nil {
		t.Fatal(err)
	}
	waitOperator(t, sr)
	got, err := b.GetChallenge(ctx, "c1")
	if err != nil || got.Status != board.StatusSolved {
		t.Fatalf("the operator solved the challenge: %+v, %v", got, err)
	}
	attempts, _ := b.AttemptsOf(ctx, sig)
	if len(attempts) != 1 || attempts[0].Outcome != board.OutcomeProgress {
		t.Fatalf("a try that found the flag is progress, and it is closed: %+v", attempts)
	}
	h, _ := b.SignalHistory(ctx, sig)
	if !h.Worked || h.Open != 0 {
		t.Fatalf("the lead is one that worked: %+v", h)
	}
}

// Most runners in these tests are built without a validator. A report that
// carries a flag must not be the end of such a operator: it used to be, by a
// panic that the operator's own recovery swallowed, and everything the operator does
// at its end was skipped. The operator is now closed down as any other, and its
// try at its lead is closed too.
func TestAReportWithAFlagDoesNotEndAOperatorWhoseRunnerHasNoValidator(t *testing.T) {
	f := newLeadFixture(t, func(lead string) string {
		return `{"facts":[],"signals":[],"dead_ends":[],"flags":[{"flag":"flag{made_up_by_the_model_x}","artifact_id":"","based_on":["` + lead + `"]}]}`
	})
	f.sr.validator = nil
	f.send(t, 1)
	attempts, _ := f.b.AttemptsOf(context.Background(), f.sig)
	if len(attempts) != 1 || attempts[0].Outcome == board.OutcomeOpen {
		t.Fatalf("the operator is closed down and so is its try: %+v", attempts)
	}
}

// takingRange is a range that takes one flag, the flag named.
type takingRange struct{ flag string }

func (r *takingRange) ListChallenges(context.Context) ([]board.Challenge, error) { return nil, nil }
func (r *takingRange) SubmitFlag(_ context.Context, _, flag string) (bool, string, error) {
	return flag == r.flag, "correct", nil
}
func (*takingRange) UnlockHint(context.Context, string) (string, error) { return "", nil }
func (*takingRange) PollOperatorMessages(context.Context) ([]arena.OperatorMessage, error) {
	return nil, nil
}

// refusingRange is a range that takes no flag.
type refusingRange struct{}

func (refusingRange) ListChallenges(context.Context) ([]board.Challenge, error) { return nil, nil }
func (refusingRange) SubmitFlag(context.Context, string, string) (bool, string, error) {
	return false, "correct=false", nil
}
func (refusingRange) UnlockHint(context.Context, string) (string, error) { return "", nil }
func (refusingRange) PollOperatorMessages(context.Context) ([]arena.OperatorMessage, error) {
	return nil, nil
}
