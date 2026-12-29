package board

import (
	"context"
	"strings"
	"testing"
)

// What grew out of what a operator has read, while it was working.

// A operator that read a lead is told of what grew out of it since: another operator
// wrote a dead end that rests on the lead.
func TestWhatGrewOutOfWhatAOperatorReadSinceAMoment(t *testing.T) {
	b, _, ids := openKnowledgeBoard(t)
	ctx := context.Background()
	lead := ids[2]
	// The operator read the lead when it left.
	if err := b.RecordOperatorReads(ctx, "op_b", []RecordRef{{Kind: RecSignal, ID: lead}}); err != nil {
		t.Fatal(err)
	}
	// Nothing grew out of it yet.
	if grown, err := b.GrownFrom(ctx, "op_b", "k1", 0); err != nil || len(grown) != 0 {
		t.Fatalf("nothing grew out of the lead yet: %v %+v", err, grown)
	}
	// Another operator writes a dead end that rests on the lead.
	dead, err := b.RecordDeadEnd(ctx, DeadEnd{ChallengeID: "k1", Fingerprint: "sqli-union-on-login", Reason: "WAF blocks the closing comment", CreatorOperator: "op_a"})
	if err != nil {
		t.Fatal(err)
	}
	if err := b.LinkRecords(ctx, "k1", RecSignal, lead, RecDead, dead, LinkBasedOn, "based_on of dead_end"); err != nil {
		t.Fatal(err)
	}
	// The operator is told of it.
	grown, err := b.GrownFrom(ctx, "op_b", "k1", 0)
	if err != nil || len(grown) != 1 {
		t.Fatalf("the dead end that rests on the lead is what grew out of it: %v %+v", err, grown)
	}
	g := grown[0]
	if g.Kind != RecDead || g.ID != dead || !strings.Contains(g.Text, "sqli-union-on-login") || g.RestsOn.ID != lead || g.Link == 0 || !strings.Contains(g.Why, "WAF blocks the closing comment") {
		t.Fatalf("the record, its text, what it rests on and its link: %+v", g)
	}
	// What was handed over is not handed over again: asked after that link,
	// nothing grew out of the lead.
	if again, err := b.GrownFrom(ctx, "op_b", "k1", g.Link); err != nil || len(again) != 0 {
		t.Fatalf("after the link that was handed over the same record is not returned again: %v %+v", err, again)
	}
	// A operator that read nothing of the challenge is told of nothing.
	if other, _ := b.GrownFrom(ctx, "op_none", "k1", 0); len(other) != 0 {
		t.Fatalf("a operator that read no record is told of nothing: %+v", other)
	}
}
