package board

import (
	"context"
	"strings"
	"testing"
	"time"
)

// containsAll says whether text holds every part.
func containsAll(text string, parts ...string) bool {
	for _, p := range parts {
		if !strings.Contains(text, p) {
			return false
		}
	}
	return true
}

// A lead remembers how often it was tried, by whom, and how. Before this the
// board knew only that a operator held a lease on a signal, and forgot it the
// moment the lease was released: the next operator was sent at a lead that three
// before it had found to be nothing, in the same way.

// A claim of a signal is written down as an attempt, and the operator's end
// writes how it went.
func TestAClaimOfASignalIsAnAttemptThatIsClosedWhenTheOperatorEnds(t *testing.T) {
	b, _, ids := openKnowledgeBoard(t)
	ctx := context.Background()
	s1 := ids[2]
	id, err := b.OpenAttempt(ctx, Attempt{
		ChallengeID: "k1", SignalID: s1, OperatorID: "op_b", Role: "exploit", Approach: "union injection in the login form",
		StartedAt: time.Now(),
	})
	if err != nil {
		t.Fatalf("open attempt: %v", err)
	}
	if id == "" {
		t.Fatalf("an attempt has an id")
	}
	// While the operator works, the attempt is open.
	open, err := b.OpenAttempts(ctx, s1)
	if err != nil || len(open) != 1 || open[0].OperatorID != "op_b" {
		t.Fatalf("the attempt is open while its operator works: %+v, %v", open, err)
	}
	if err := b.CloseAttempt(ctx, id, OutcomeFailed, "WAF blocks the comment that closes the union"); err != nil {
		t.Fatalf("close attempt: %v", err)
	}
	open, _ = b.OpenAttempts(ctx, s1)
	if len(open) != 0 {
		t.Fatalf("the attempt is closed: %+v", open)
	}
	all, err := b.AttemptsOf(ctx, s1)
	if err != nil || len(all) != 1 {
		t.Fatalf("the attempt stays on the signal after it is closed: %+v, %v", all, err)
	}
	a := all[0]
	if a.Outcome != OutcomeFailed || a.Approach != "union injection in the login form" || a.ID != id || a.EndedAt.IsZero() {
		t.Fatalf("the attempt says who tried what and how it went: %+v", a)
	}
}

// An attempt is closed once. A operator that ends twice (a panic on the way out,
// a report after a cancel) does not overwrite how its attempt went.
func TestAnAttemptIsClosedOnce(t *testing.T) {
	b, _, ids := openKnowledgeBoard(t)
	ctx := context.Background()
	id, err := b.OpenAttempt(ctx, Attempt{ChallengeID: "k1", SignalID: ids[2], OperatorID: "op_b", Approach: "first"})
	if err != nil {
		t.Fatalf("open attempt: %v", err)
	}
	if err := b.CloseAttempt(ctx, id, OutcomeProgress, "the login is injectable"); err != nil {
		t.Fatalf("close attempt: %v", err)
	}
	if err := b.CloseAttempt(ctx, id, OutcomeFailed, "a later word that must not count"); err != nil {
		t.Fatalf("second close: %v", err)
	}
	all, _ := b.AttemptsOf(ctx, ids[2])
	if len(all) != 1 || all[0].Outcome != OutcomeProgress {
		t.Fatalf("the first word on how it went stands: %+v", all)
	}
}

// What is known about a lead, for whoever chooses a lead next: how often it
// was tried, whether it was ever made to work, and the approaches that
// failed on it.
func TestASignalSaysHowItWasTried(t *testing.T) {
	b, _, ids := openKnowledgeBoard(t)
	ctx := context.Background()
	s1 := ids[2]
	for i, approach := range []string{"union injection", "blind boolean injection", "time-based injection"} {
		id, err := b.OpenAttempt(ctx, Attempt{ChallengeID: "k1", SignalID: s1, OperatorID: "op_b", Approach: approach})
		if err != nil {
			t.Fatalf("open attempt: %v", err)
		}
		outcome := OutcomeFailed
		note := "filtered"
		if i == 1 {
			outcome, note = OutcomeProgress, "the page differs on a true condition"
		}
		if err := b.CloseAttempt(ctx, id, outcome, note); err != nil {
			t.Fatalf("close attempt: %v", err)
		}
	}
	// An attempt on another signal is not counted here.
	other, err := b.EmitSignal(ctx, Signal{ChallengeID: "k1", Kind: SigVulnLead, Title: "upload takes a php", PriorityBase: 1})
	if err != nil {
		t.Fatal(err)
	}
	if id, err := b.OpenAttempt(ctx, Attempt{ChallengeID: "k1", SignalID: other, OperatorID: "op_c", Approach: "something else"}); err != nil {
		t.Fatal(err)
	} else if err := b.CloseAttempt(ctx, id, OutcomeFailed, "no"); err != nil {
		t.Fatal(err)
	}

	summary, err := b.SignalHistory(ctx, s1)
	if err != nil {
		t.Fatalf("history: %v", err)
	}
	if summary.Tries != 3 || !summary.Worked || len(summary.FailedApproaches) != 2 {
		t.Fatalf("the lead was tried three times, worked once, and failed twice: %+v", summary)
	}
	for _, failed := range []string{"union injection", "time-based injection"} {
		found := false
		for _, a := range summary.FailedApproaches {
			if a == failed {
				found = true
			}
		}
		if !found {
			t.Fatalf("the approach that failed is named, %q missing: %+v", failed, summary)
		}
	}
	if other, err := b.SignalHistory(ctx, other); err != nil || other.Tries != 1 || other.Worked {
		t.Fatalf("the other lead was tried once and did not work: %+v, %v", other, err)
	}
	empty, err := b.SignalHistory(ctx, ids[0])
	if err != nil || empty.Tries != 0 {
		t.Fatalf("a record with no attempt has an empty history: %+v, %v", empty, err)
	}
	// An attempt that is still open counts as a try, and its approach is not
	// one that failed.
	if _, err := b.OpenAttempt(ctx, Attempt{ChallengeID: "k1", SignalID: s1, OperatorID: "op_d", Approach: "stacked queries"}); err != nil {
		t.Fatal(err)
	}
	summary, _ = b.SignalHistory(ctx, s1)
	if summary.Tries != 4 || len(summary.FailedApproaches) != 2 {
		t.Fatalf("an open attempt is a try and not a failed approach: %+v", summary)
	}
}

// An attempt names a signal of its challenge. One that names no signal, or a
// signal of another challenge, is refused.
func TestAnAttemptNamesASignalOfItsChallenge(t *testing.T) {
	b, _, ids := openKnowledgeBoard(t)
	ctx := context.Background()
	if _, err := b.OpenAttempt(ctx, Attempt{ChallengeID: "k1", SignalID: "", OperatorID: "op_b"}); err == nil {
		t.Fatalf("an attempt without a signal is refused")
	}
	if _, err := b.OpenAttempt(ctx, Attempt{ChallengeID: "k2", SignalID: ids[2], OperatorID: "op_b"}); err == nil {
		t.Fatalf("an attempt on another challenge's signal is refused")
	}
}

// What a lead was tried with is part of the compact board a operator reads.
func TestTheBoardShowsHowALeadWasTried(t *testing.T) {
	b, _, ids := openKnowledgeBoard(t)
	ctx := context.Background()
	s1 := ids[2]
	id, err := b.OpenAttempt(ctx, Attempt{ChallengeID: "k1", SignalID: s1, OperatorID: "op_b", Approach: "union injection"})
	if err != nil {
		t.Fatal(err)
	}
	if err := b.CloseAttempt(ctx, id, OutcomeFailed, "WAF blocks it"); err != nil {
		t.Fatal(err)
	}
	text, err := b.RenderCompactBoard(ctx, "k1", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if !containsAll(text, "tried 1 time", "union injection", "WAF blocks it") {
		t.Fatalf("the board says how the lead was tried:\n%s", text)
	}
}

// The dead ends written since a moment are the ones a operator that left at that
// moment wrote. They are what says why its attempt on a lead failed.
func TestTheDeadEndsWrittenSinceAMomentAreListedNewestLast(t *testing.T) {
	b, _, _ := openKnowledgeBoard(t)
	ctx := context.Background()
	old, err := b.RecordDeadEnd(ctx, DeadEnd{ChallengeID: "k1", Fingerprint: "old", Reason: "written before", CreatorOperator: "op_a", CreatedAt: time.Now().Add(-time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	since := time.Now().Add(-time.Minute).Unix()
	newer, err := b.RecordDeadEnd(ctx, DeadEnd{ChallengeID: "k1", Fingerprint: "new", Reason: "WAF blocks the closing comment", CreatorOperator: "op_b"})
	if err != nil {
		t.Fatal(err)
	}
	// Another challenge's dead end is not among them.
	if _, err := b.RecordDeadEnd(ctx, DeadEnd{ChallengeID: "k2", Fingerprint: "elsewhere", Reason: "not this one", CreatorOperator: "op_b"}); err != nil {
		t.Fatal(err)
	}
	list, err := b.DeadEndsSince(ctx, "k1", since)
	if err != nil || len(list) != 1 || list[0].ID != newer || list[0].ID == old {
		t.Fatalf("the dead end written since the moment, and only it: %+v, %v", list, err)
	}
	if list[0].Reason != "WAF blocks the closing comment" {
		t.Fatalf("the dead end says why: %+v", list[0])
	}
}
