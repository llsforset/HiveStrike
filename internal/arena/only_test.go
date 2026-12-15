package arena

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/llsforset/HiveStrike/internal/board"
)

// A run can be told to work on some of the challenges a range lists and on
// no other: a first run on a range of dozens is made on one, to see how the
// swarm behaves on a real target before it is let loose on all of them.

// onlyRange is a range that lists three challenges and remembers what it was
// asked to start, stop and submit.
type onlyRange struct {
	started, stopped, submitted []string
	hints                       []string
}

func (r *onlyRange) List(context.Context) ([]ChallengeInfo, error) {
	return []ChallengeInfo{{ID: "a-01"}, {ID: "a-05"}, {ID: "b-01"}}, nil
}
func (r *onlyRange) StartChallenge(_ context.Context, id string) ([]string, error) {
	r.started = append(r.started, id)
	return []string{"http://127.0.0.1:1/"}, nil
}
func (r *onlyRange) StopChallenge(_ context.Context, id string) error {
	r.stopped = append(r.stopped, id)
	return nil
}
func (r *onlyRange) Submit(_ context.Context, id, flag string) (Verdict, error) {
	r.submitted = append(r.submitted, id+" "+flag)
	return Verdict{Code: VerdictAccepted}, nil
}
func (r *onlyRange) UnlockHint(_ context.Context, id string) (string, error) {
	r.hints = append(r.hints, id)
	return "a hint", nil
}
func (r *onlyRange) PollOperatorMessages(context.Context) ([]OperatorMessage, error) {
	return nil, ErrUnsupported
}
func (r *onlyRange) Capabilities() Capabilities {
	return Capabilities{HasLifecycle: true, MaxStarted: 3, Timed: true}
}

func idsOf(chals []ChallengeInfo) []string {
	out := make([]string, 0, len(chals))
	for _, c := range chals {
		out = append(out, c.ID)
	}
	return out
}

// With no challenge named, the range is as it was: every challenge is listed.
func TestAnEmptySelectionLeavesTheRangeAsItWas(t *testing.T) {
	r := &onlyRange{}
	got, err := Only(r, nil).List(context.Background())
	if err != nil || !reflect.DeepEqual(idsOf(got), []string{"a-01", "a-05", "b-01"}) {
		t.Fatalf("with nothing selected every challenge is listed: %v %v", idsOf(got), err)
	}
	if _, err := Only(r, nil).StartChallenge(context.Background(), "b-01"); err != nil {
		t.Fatalf("with nothing selected any challenge may be started: %v", err)
	}
}

// The range lists the selected challenges only, and nothing can be started,
// submitted to, stopped or asked a hint of on any other: the engine never
// hears of the others.
func TestOnlyTheSelectedChallengesAreSeenAndWorkedOn(t *testing.T) {
	r := &onlyRange{}
	sel := Only(r, []string{"a-05"})
	got, err := sel.List(context.Background())
	if err != nil || !reflect.DeepEqual(idsOf(got), []string{"a-05"}) {
		t.Fatalf("only the selected challenge is listed: %v %v", idsOf(got), err)
	}
	for _, id := range []string{"a-01", "b-01"} {
		if _, err := sel.StartChallenge(context.Background(), id); !errors.Is(err, ErrNotSelected) {
			t.Fatalf("starting %s must be refused: %v", id, err)
		}
		if err := sel.StopChallenge(context.Background(), id); !errors.Is(err, ErrNotSelected) {
			t.Fatalf("stopping %s must be refused: %v", id, err)
		}
		if _, err := sel.Submit(context.Background(), id, "flag{x}"); !errors.Is(err, ErrNotSelected) {
			t.Fatalf("submitting to %s must be refused: %v", id, err)
		}
		if _, err := sel.UnlockHint(context.Background(), id); !errors.Is(err, ErrNotSelected) {
			t.Fatalf("a hint of %s must be refused: %v", id, err)
		}
	}
	if len(r.started)+len(r.stopped)+len(r.submitted)+len(r.hints) != 0 {
		t.Fatalf("nothing of an unselected challenge reaches the range: started=%v stopped=%v submitted=%v hints=%v",
			r.started, r.stopped, r.submitted, r.hints)
	}
	// The selected challenge goes through to the range.
	if _, err := sel.StartChallenge(context.Background(), "a-05"); err != nil {
		t.Fatalf("the selected challenge is started: %v", err)
	}
	if _, err := sel.Submit(context.Background(), "a-05", "flag{x}"); err != nil {
		t.Fatalf("the selected challenge takes a submission: %v", err)
	}
	if !reflect.DeepEqual(r.started, []string{"a-05"}) || !reflect.DeepEqual(r.submitted, []string{"a-05 flag{x}"}) {
		t.Fatalf("what was asked of the selected challenge reached the range: %v %v", r.started, r.submitted)
	}
	// A name the range does not have is selected and never listed: nothing
	// can be done with it, and the run says so when it starts.
	got, err = Only(r, []string{"no-such-challenge"}).List(context.Background())
	if err != nil || len(got) != 0 {
		t.Fatalf("a selected challenge the range does not list is not invented: %v %v", got, err)
	}
}

// The wrapper is still the range it wraps, as far as the engine can tell:
// the capabilities and the optional interfaces are kept.
func TestOnlyKeepsWhatTheRangeIs(t *testing.T) {
	sel := Only(&onlyRange{}, []string{"a-05"})
	caps := sel.Capabilities()
	if !caps.HasLifecycle || caps.MaxStarted != 3 || !caps.Timed {
		t.Fatalf("the capabilities of the range are kept: %+v", caps)
	}
	// Penalises is an optional interface the engine looks for; the wrapper
	// answers it as the range does.
	type penalises interface{ WrongSubmissionsCost() bool }
	if _, ok := sel.(penalises); ok {
		t.Fatal("a range that does not say wrong submissions cost is not said to say so")
	}
	// A range that is no platform is not made into one.
	if _, ok := sel.(Client); ok {
		t.Fatal("a range that is no platform is not said to be one")
	}
}

// penalisingOnlyRange is a range where a wrong submission costs score, and a
// platform the ledger submits through: what the Tencent range is.
type penalisingOnlyRange struct {
	onlyRange
	client bool
}

func (r *penalisingOnlyRange) WrongSubmissionsCost() bool { return true }
func (r *penalisingOnlyRange) ListChallenges(ctx context.Context) ([]board.Challenge, error) {
	chals, _ := r.List(ctx)
	out := make([]board.Challenge, 0, len(chals))
	for _, ci := range chals {
		out = append(out, board.Challenge{ID: ci.ID})
	}
	return out, nil
}
func (r *penalisingOnlyRange) SubmitFlag(ctx context.Context, id, flag string) (bool, string, error) {
	_, err := r.Submit(ctx, id, flag)
	return err == nil, "", err
}

// A range where a wrong submission costs score, and that is a platform, is
// both still through the selection: the engine submits nothing on sight, and
// a flag of an unselected challenge does not reach the range through the
// ledger's way either.
func TestTheSelectionOfAPenalisingPlatformKeepsBoth(t *testing.T) {
	r := &penalisingOnlyRange{}
	sel := Only(r, []string{"a-05"})
	if p, ok := sel.(Penalises); !ok || !p.WrongSubmissionsCost() {
		t.Fatal("a range where a wrong submission costs score says so through the selection")
	}
	c, ok := sel.(Client)
	if !ok {
		t.Fatal("a range that is a platform is one through the selection")
	}
	chals, err := c.ListChallenges(context.Background())
	if err != nil || len(chals) != 1 || chals[0].ID != "a-05" {
		t.Fatalf("the platform's list holds the selected challenge only: %v %v", chals, err)
	}
	if _, _, err := c.SubmitFlag(context.Background(), "a-01", "flag{x}"); !errors.Is(err, ErrNotSelected) {
		t.Fatalf("a flag of an unselected challenge is refused on the ledger's way: %v", err)
	}
	if _, _, err := c.SubmitFlag(context.Background(), "a-05", "flag{x}"); err != nil {
		t.Fatalf("a flag of the selected challenge goes through: %v", err)
	}
	if !reflect.DeepEqual(r.submitted, []string{"a-05 flag{x}"}) {
		t.Fatalf("only the selected challenge's flag reached the range: %v", r.submitted)
	}
	if _, err := c.UnlockHint(context.Background(), "b-01"); !errors.Is(err, ErrNotSelected) {
		t.Fatalf("a hint of an unselected challenge is refused on the ledger's way: %v", err)
	}
}
