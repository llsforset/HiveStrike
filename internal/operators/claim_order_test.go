package operators

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/llsforset/blacklance/internal/board"
	"github.com/llsforset/blacklance/internal/config"
)

// A operator is sent at the leads of its challenge in an order that follows how
// each lead went before: one that failed ranks below the rest, and the way
// that failed on it is not sent again.

// A operator that takes the next free lead takes one that was never tried before
// one that failed, whichever was stronger.
func TestAOperatorIsSentAtAFreshLeadBeforeOneThatFailed(t *testing.T) {
	f := newLeadFixture(t, func(lead string) string {
		return `{"facts":[],"signals":[],"dead_ends":[],"flags":[]}`
	})
	ctx := context.Background()
	// A second lead, weaker than the first by priority.
	fresh, err := f.b.EmitSignal(ctx, board.Signal{ChallengeID: "c1", Kind: board.SigVulnLead, Title: "the forgot password form", PriorityBase: 2, CreatorOperator: "scout"})
	if err != nil {
		t.Fatal(err)
	}
	// Two operators tried the strong lead, each in another way, and nothing came of
	// it. One failure leaves a lead that is much stronger still ahead, which
	// is right: it deserves a second way. Two bring it behind the fresh one.
	for _, approach := range []string{"union injection", "blind injection with sleep"} {
		id, err := f.b.OpenAttempt(ctx, board.Attempt{ChallengeID: "c1", SignalID: f.sig, OperatorID: "op_old", Approach: approach, StartedAt: time.Now()})
		if err != nil {
			t.Fatal(err)
		}
		if err := f.b.CloseAttempt(ctx, id, board.OutcomeFailed, "WAF blocks the closing comment"); err != nil {
			t.Fatal(err)
		}
	}
	// The next operator holds the weaker lead, which nobody tried. What it held is
	// in the row the engine wrote for its run.
	f.send(t, 1)
	runs, err := f.b.OperatorRunsOf(ctx, "c1")
	if err != nil || len(runs) != 1 {
		t.Fatalf("one operator, one run: %v %+v", err, runs)
	}
	if runs[0].Claimed != fresh {
		t.Fatalf("a lead that was never tried is taken before one that failed: held %q, wanted %q (lead that failed: %q)", runs[0].Claimed, fresh, f.sig)
	}
}

// The way that failed on a lead is not sent again: a operator that holds the lead
// is told which approaches failed on it, in its mission.
func TestAOperatorIsToldWhatFailedOnItsLead(t *testing.T) {
	f := newLeadFixture(t, func(lead string) string {
		return `{"facts":[],"signals":[],"dead_ends":[],"flags":[]}`
	})
	id, err := f.b.OpenAttempt(context.Background(), board.Attempt{ChallengeID: "c1", SignalID: f.sig, OperatorID: "op_old", Approach: "union injection", StartedAt: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.b.CloseAttempt(context.Background(), id, board.OutcomeFailed, "WAF"); err != nil {
		t.Fatal(err)
	}
	f.send(t, 1)
	runs, err := f.b.OperatorRunsOf(context.Background(), "c1")
	if err != nil || len(runs) != 1 {
		t.Fatalf("one operator, one run: %v %+v", err, runs)
	}
	if !strings.Contains(runs[0].Mission, "union injection") {
		t.Fatalf("the operator's mission names the approach that failed on its lead: %q", runs[0].Mission)
	}
}

// With the switch off, a lead is taken by its priority alone, as before: the
// stronger lead is taken although it failed, and the operator is not told of the
// ways that failed on it.
func TestWithTheClaimOrderOffALeadIsTakenByPriorityAlone(t *testing.T) {
	f := newLeadFixture(t, func(lead string) string {
		return `{"facts":[],"signals":[],"dead_ends":[],"flags":[]}`
	})
	ctx := context.Background()
	fresh, err := f.b.EmitSignal(ctx, board.Signal{ChallengeID: "c1", Kind: board.SigVulnLead, Title: "the forgot password form", PriorityBase: 2, CreatorOperator: "scout"})
	if err != nil {
		t.Fatal(err)
	}
	for _, approach := range []string{"union injection", "blind injection with sleep"} {
		id, err := f.b.OpenAttempt(ctx, board.Attempt{ChallengeID: "c1", SignalID: f.sig, OperatorID: "op_old", Approach: approach, StartedAt: time.Now()})
		if err != nil {
			t.Fatal(err)
		}
		if err := f.b.CloseAttempt(ctx, id, board.OutcomeFailed, "WAF"); err != nil {
			t.Fatal(err)
		}
	}
	features := config.DefaultFeatures()
	features.ClaimOrder = false
	f.sr.SetFeatures(features)
	f.send(t, 1)
	runs, err := f.b.OperatorRunsOf(ctx, "c1")
	if err != nil || len(runs) != 1 {
		t.Fatalf("one operator, one run: %v %+v", err, runs)
	}
	if runs[0].Claimed != f.sig {
		t.Fatalf("with the switch off the stronger lead is taken, failed or not: held %q, wanted the strong one %q, not %q", runs[0].Claimed, f.sig, fresh)
	}
	if strings.Contains(runs[0].Mission, "failed on this signal") {
		t.Fatalf("with the switch off the operator is not told of failed approaches: %q", runs[0].Mission)
	}
}
