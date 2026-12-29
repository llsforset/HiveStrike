package board

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"
)

// A bounty is a lead a operator offers to the squad: something it suspects and
// could not prove, the role it takes to prove it, and the evidence it rests
// on. A operator takes a bounty by working its lead; until one does, the bounty
// is unclaimed, and the unclaimed ones are directions the commander may send a
// operator in.

func TestUnclaimedBountiesAreThoseNoOperatorWorksOn(t *testing.T) {
	b, _, _ := openKnowledgeBoard(t)
	ctx := context.Background()
	art, err := b.AddArtifact(ctx, Artifact{ChallengeID: "k1", Kind: "command_output", FilePath: filepath.Join(t.TempDir(), "b.log"), SHA256: "00", SizeBytes: 1})
	if err != nil {
		t.Fatal(err)
	}
	// Two bounties, and a lead that is no bounty.
	first, err := b.EmitSignal(ctx, Signal{ChallengeID: "k1", Kind: SigBounty, Title: "the reset token looks predictable", PayloadJSON: `{"role":"neuro_sym"}`, PriorityBase: 3, CreatorOperator: "op_a", EvidenceArtifactID: art})
	if err != nil {
		t.Fatal(err)
	}
	second, err := b.EmitSignal(ctx, Signal{ChallengeID: "k1", Kind: SigBounty, Title: "the admin page may be reachable from the internal network", PayloadJSON: `{"role":"pivot"}`, PriorityBase: 2, CreatedAt: time.Now().Add(time.Second), CreatorOperator: "op_a"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.EmitSignal(ctx, Signal{ChallengeID: "k1", Kind: SigVulnLead, Title: "an ordinary lead", PriorityBase: 9, CreatorOperator: "op_a"}); err != nil {
		t.Fatal(err)
	}
	open, err := b.OpenBounties(ctx, "k1")
	if err != nil || len(open) != 2 || open[0].ID != first || open[1].ID != second {
		t.Fatalf("the two bounties of the challenge, strongest first: %v %+v", err, open)
	}
	// A operator takes the first: its try at the lead is written down, and the
	// bounty is claimed from then on, also after that try came to nothing.
	id, err := b.OpenAttempt(ctx, Attempt{ChallengeID: "k1", SignalID: first, OperatorID: "op_b", Role: "neuro_sym", Approach: "read the generator", StartedAt: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	if err := b.CloseAttempt(ctx, id, OutcomeFailed, "the token is random"); err != nil {
		t.Fatal(err)
	}
	open, err = b.OpenBounties(ctx, "k1")
	if err != nil || len(open) != 1 || open[0].ID != second {
		t.Fatalf("a bounty a operator worked on is claimed, also when nothing came of it: %v %+v", err, open)
	}
	// A bounty that was given up on is no direction any more.
	if err := b.ResolveSignal(ctx, second, "k1"); err != nil {
		t.Fatal(err)
	}
	if open, _ := b.OpenBounties(ctx, "k1"); len(open) != 0 {
		t.Fatalf("a resolved bounty is not open: %+v", open)
	}
}

// On the graph a bounty's card says which role it takes. The name is one of
// the squad's roles, read by the engine out of what a operator wrote; a bounty
// that names any other role takes none on the card.
func TestTheGraphSaysWhichRoleABountyTakes(t *testing.T) {
	b, _, _ := openKnowledgeBoard(t)
	ctx := context.Background()
	art, err := b.AddArtifact(ctx, Artifact{ChallengeID: "k1", Kind: "command_output", FilePath: t.TempDir() + "/b.log", SHA256: "00", SizeBytes: 1})
	if err != nil {
		t.Fatal(err)
	}
	for id, role := range map[string]string{"takes_pivot": "pivot", "takes_none": "wizard"} {
		if _, err := b.EmitSignal(ctx, Signal{ChallengeID: "k1", Kind: SigBounty, Title: "suspicion " + id, PayloadJSON: `{"role":"` + role + `"}`, PriorityBase: 1, CreatorOperator: "op_a", EvidenceArtifactID: art}); err != nil {
			t.Fatal(err)
		}
	}
	g, err := b.Graph(ctx)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]string{}
	for _, n := range g.Nodes {
		if n.Kind != NodeSignal || n.Chal != "k1" {
			continue
		}
		var d struct {
			Kind  string `json:"kind"`
			Takes string `json:"takes"`
		}
		if err := json.Unmarshal(n.Detail, &d); err != nil {
			t.Fatal(err)
		}
		switch n.Label {
		case "suspicion takes_pivot":
			seen["pivot"] = d.Takes
		case "suspicion takes_none":
			seen["none"] = d.Takes
		default:
			seen["plain"] = d.Takes
		}
	}
	if seen["pivot"] != "pivot" || seen["none"] != "" || seen["plain"] != "" {
		t.Fatalf("only a bounty says which role it takes, and only when it is one of the squad: %q", seen)
	}
}
