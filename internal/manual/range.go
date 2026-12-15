package manual

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/llsforset/HiveStrike/internal/arena"
)

// Reached says whether a goal of a target was reached: whether the board
// holds what proves it. It is asked when the range lists its targets, and
// nothing else is asked of it.
type Reached func(target, goal string) (bool, error)

// Range is the penetration test of a scope as a range. Its targets are the
// operator's own: they are there before the engine starts and nobody here
// starts or stops them. There is no flag to take and no hint to read; what
// is known of a target is on the board, not on a platform.
type Range struct {
	scope   *Scope
	reached Reached
}

// New answers the range of a scope. reached says whether a goal of a target
// was reached; nil means none is, as far as the range knows.
func New(s *Scope, reached Reached) *Range {
	return &Range{scope: s, reached: reached}
}

// Scope is the scope the range was built from.
func (r *Range) Scope() *Scope { return r.scope }

// goalReached reports whether a goal of a target is reached.
func (r *Range) goalReached(target, goal string) bool {
	if r.reached == nil {
		return false
	}
	ok, err := r.reached(target, goal)
	return err == nil && ok
}

// List answers every target of the scope as a challenge: where it is, what it
// is, and what is to be reached on it. A target with goals says how many of
// them are reached; one with no goal says nothing of the kind and is never
// complete on that ground.
func (r *Range) List(context.Context) ([]arena.ChallengeInfo, error) {
	out := make([]arena.ChallengeInfo, 0, len(r.scope.Targets))
	for _, t := range r.scope.Targets {
		reached := 0
		for _, g := range t.Goals {
			if r.goalReached(t.ID, g.ID) {
				reached++
			}
		}
		out = append(out, arena.ChallengeInfo{
			ID: t.ID, Title: t.Name, Description: r.description(t, reached),
			// The goals of a target are counted like the flags of a challenge:
			// how many there are, and how many were reached. A target with no
			// goal counts none, and is never complete on that ground.
			FlagCount: len(t.Goals), FlagsAccepted: reached,
			Completed: t.HasGoals() && reached == len(t.Goals),
			// The addresses are always there: nobody starts the target.
			State: arena.ChRunning, Endpoints: append([]string{}, t.Addresses...),
		})
	}
	return out, nil
}

// description is what the bees and the queen read of a target: its role, its
// goals and which of them are reached, and the rules of the test and what is
// forbidden. It is the challenge's description on the board, so it reaches
// every bee in its first prompt and the queen in every plan.
func (r *Range) description(t Target, reached int) string {
	var sb strings.Builder
	if t.Role != "" {
		fmt.Fprintf(&sb, "Role of the target: %s\n", t.Role)
	}
	if t.HasGoals() {
		sb.WriteString("Goals of the test on this target (the target is done when each is reached):\n")
		for _, g := range t.Goals {
			state := "not reached"
			if r.goalReached(t.ID, g.ID) {
				state = "REACHED"
			}
			fmt.Fprintf(&sb, "- goal %s (%s): %s\n", g.ID, state, g.Text)
		}
	} else {
		sb.WriteString("No goal is named for this target: find and prove what can be reached on it; the report says what was found.\n")
	}
	if len(r.scope.Rules) > 0 {
		sb.WriteString("Rules of the test:\n")
		for _, rule := range r.scope.Rules {
			fmt.Fprintf(&sb, "- %s\n", rule)
		}
	}
	if len(r.scope.Forbidden) > 0 {
		sb.WriteString("Forbidden on this test (never use, whatever the work calls for):\n")
		for _, f := range r.scope.Forbidden {
			fmt.Fprintf(&sb, "- %s\n", f)
		}
	}
	return sb.String()
}

// StartChallenge answers the addresses of a target and does nothing: the
// targets are the operator's and are there already.
func (r *Range) StartChallenge(_ context.Context, id string) ([]string, error) {
	t, ok := r.scope.Target(id)
	if !ok {
		return nil, errors.New("the scope names no target " + id)
	}
	return append([]string{}, t.Addresses...), nil
}

// StopChallenge does nothing: nothing here was started.
func (r *Range) StopChallenge(context.Context, string) error { return nil }

// Submit answers ErrUnsupported: there is no flag on this range, and nothing
// a bee thinks it found is sent anywhere.
func (r *Range) Submit(context.Context, string, string) (arena.Verdict, error) {
	return arena.Verdict{}, arena.ErrUnsupported
}

// UnlockHint answers ErrUnsupported: there is no hint.
func (r *Range) UnlockHint(context.Context, string) (string, error) {
	return "", arena.ErrUnsupported
}

// PollOperatorMessages answers ErrUnsupported: there are no operator messages.
func (r *Range) PollOperatorMessages(context.Context) ([]arena.OperatorMessage, error) {
	return nil, arena.ErrUnsupported
}

// Capabilities says what the range has: nothing is started and there is no
// flag, hint, message or deadline; what the list says of each target is how
// far it is.
func (r *Range) Capabilities() arena.Capabilities {
	return arena.Capabilities{TracksProgress: true, NoFlags: true}
}

var _ arena.Range = (*Range)(nil)
