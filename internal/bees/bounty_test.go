package bees

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/llsforset/HiveStrike/internal/board"
)

// A bounty is what a bee offers the swarm when it suspects something and
// cannot prove it: the suspicion, the role that could prove it, and the
// evidence it rests on. It goes into the final report as a lead of kind
// bounty, and the other bees see what role it takes.

// A bounty in a report is a lead of its own kind on the board, with the
// role it asks for in its payload and the evidence it rests on.
func TestABountyInAReportIsALeadOfItsOwnKind(t *testing.T) {
	f := newLeadFixture(t, func(lead string) string {
		return `{"facts":[],"signals":[{"kind":"bounty","title":"the reset token looks predictable","payload":{"role":"neuro_sym"},"pheromone":3}],"dead_ends":[],"flags":[]}`
	})
	f.send(t, 1)
	ctx := context.Background()
	sigs, err := f.b.ActiveSignals(ctx, "c1", time.Now(), 0.05)
	if err != nil {
		t.Fatal(err)
	}
	var found *board.RankedSignal
	for i := range sigs {
		if sigs[i].Kind == board.SigBounty {
			found = &sigs[i]
		}
	}
	if found == nil || found.Title != "the reset token looks predictable" || !strings.Contains(found.PayloadJSON, "neuro_sym") {
		t.Fatalf("the bounty is on the board with the role it asks for: %+v", sigs)
	}
	// It is unclaimed until a bee works on it.
	open, err := f.b.OpenBounties(ctx, "c1")
	if err != nil || len(open) != 1 || open[0].ID != found.ID {
		t.Fatalf("a fresh bounty is unclaimed: %v %+v", err, open)
	}
	// The compact board tells the other bees what role it takes.
	view, err := f.b.RenderCompactBoard(ctx, "c1", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	line := ""
	for _, l := range strings.Split(view, "\n") {
		if strings.Contains(l, found.ID) {
			line = l
		}
	}
	// The payload would hold the role either way; the wording is what tells
	// a bee at a glance that this lead is a bounty and what it takes.
	if !strings.Contains(line, "[bounty] the reset token looks predictable takes a neuro_sym bee") {
		t.Fatalf("the board says that the lead is a bounty and what role it takes: %q", line)
	}
}

// A bee that takes a bounty goes as the role the bounty asks for.
func TestABeeThatTakesABountyGoesAsTheRoleItAsksFor(t *testing.T) {
	ch := board.Challenge{Track: board.TrackWeb}
	if r := SelectRoleForSignal(ch, board.Signal{Kind: board.SigBounty, PayloadJSON: `{"role":"pivot"}`}); r != RolePivot {
		t.Fatalf("the role a bounty asks for is the one its bee goes as: %s", r)
	}
	// A bounty that names no role the swarm has sends the bee as the track
	// calls for.
	if r := SelectRoleForSignal(ch, board.Signal{Kind: board.SigBounty, PayloadJSON: `{"role":"wizard"}`}); r != RoleExploit {
		t.Fatalf("a bounty with a role the swarm has not falls back on the track's role: %s", r)
	}
}

// A bee that looks for a lead to choose sees that one of them is a bounty and
// what role it takes; the one that takes it is sent as that role, and from
// then on the bounty is claimed.
func TestABeeThatChoosesALeadSeesTheBountyAndGoesAsTheRoleItTakes(t *testing.T) {
	w := newChoosingFixture(t, func(w *choosingFixture) (string, map[string]any) {
		return "claim_lead", nil
	}, emptyReport)
	ctx := context.Background()
	// A scout offered a bounty: something it suspects in the binary the
	// challenge ships, to be proven by the role that audits binaries.
	art, err := w.b.AddArtifact(ctx, board.Artifact{ChallengeID: "c1", Kind: "file_sample", FilePath: t.TempDir() + "/bin", SHA256: "00", SizeBytes: 1})
	if err != nil {
		t.Fatal(err)
	}
	bounty, err := w.b.EmitSignal(ctx, board.Signal{ChallengeID: "c1", Kind: board.SigBounty, Title: "the shipped binary trusts a header length field", PayloadJSON: `{"role":"neuro_sym"}`, PheromoneBase: 3, CreatorBee: "scout", EvidenceArtifactID: art})
	if err != nil {
		t.Fatal(err)
	}
	w.sendPlan(t, directionPlan())
	answer := w.answered()
	for _, want := range []string{bounty, "the shipped binary trusts a header length field", "takes a neuro_sym bee"} {
		if !strings.Contains(answer, want) {
			t.Fatalf("the listing tells of the bounty and the role it takes; %q is missing from:\n%s", want, answer)
		}
	}
	// The bee only looked: the bounty is still unclaimed.
	if open, _ := w.b.OpenBounties(ctx, "c1"); len(open) != 1 || open[0].ID != bounty {
		t.Fatalf("looking at the bounty does not claim it: %+v", open)
	}
}
