package board

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRenderFocusedBoardProjectsCausalConeAndPreservesHandover(t *testing.T) {
	ctx := context.Background()
	b, err := Open(filepath.Join(t.TempDir(), "focused.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer b.Close()

	now := time.Unix(1_700_000_000, 0)
	ch := Challenge{
		ID: "cfoc", Title: "Multi-Service Portal", Track: TrackWeb, Difficulty: DiffHard,
		TargetEndpoints: []string{"http://10.0.0.8:8080"},
	}
	if err := b.UpsertChallenge(ctx, ch); err != nil {
		t.Fatal(err)
	}
	artID, err := b.AddArtifact(ctx, Artifact{
		ID: "art_f1", ChallengeID: ch.ID, Kind: "command_output", FilePath: "/tmp/f1", SHA256: "22", SizeBytes: 10,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Below threshold (<=12 facts): delegates directly to RenderCompactBoard.
	rootFact, err := b.AddFact(ctx, Fact{
		ChallengeID: ch.ID, Kind: "endpoint", Title: "GraphQL gateway /api/graphql",
		Summary: "accepts batch queries with X-Tenant header", EvidenceArtifactID: artID, CreatorBee: "bee_1", CreatedAt: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	sigFocus, err := b.EmitSignal(ctx, Signal{
		ChallengeID: ch.ID, Kind: SigVulnLead, Title: "Test /api/graphql tenant authorization",
		PayloadJSON: `{"path":"/api/graphql"}`, EvidenceArtifactID: artID, PheromoneBase: 4.5, CreatorBee: "bee_1", CreatedAt: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = b.AddLink(ctx, Link{
		ChallengeID: ch.ID, SrcKind: RecFact, SrcID: rootFact, DstKind: RecSignal, DstID: sigFocus, Kind: LinkBasedOn,
	})

	smallFocused, err := b.RenderFocusedBoard(ctx, ch.ID, sigFocus, "check /api/graphql", now)
	if err != nil {
		t.Fatal(err)
	}
	compact, _ := b.RenderCompactBoard(ctx, ch.ID, now)
	if smallFocused != compact {
		t.Fatalf("expected <=12 facts board to match RenderCompactBoard verbatim")
	}

	// Add 18 unrelated branch facts + 1 global credential fact + 1 handover + 8 noisy chat messages.
	var unrelatedFactID string
	for i := 0; i < 18; i++ {
		fid, ferr := b.AddFact(ctx, Fact{
			ChallengeID: ch.ID, Kind: "service", Title: fmt.Sprintf("Unrelated static asset check #%d", i+1),
			Summary: "returns 200 immutable cache header on port 9090", EvidenceArtifactID: artID, CreatorBee: "bee_other",
			CreatedAt: now.Add(time.Duration(i+1) * time.Second),
		})
		if ferr != nil {
			t.Fatal(ferr)
		}
		if i == 0 {
			unrelatedFactID = fid
		}
	}
	credFact, err := b.AddFact(ctx, Fact{
		ChallengeID: ch.ID, Kind: "cred", Title: "Recovered operator API token",
		Summary: "X-Tenant-Token=tok_live_99", EvidenceArtifactID: artID, CreatorBee: "bee_auth",
		CreatedAt: now.Add(30 * time.Second),
	})
	if err != nil {
		t.Fatal(err)
	}

	// Post handover earlier than 8 noisy chat messages to prove handover survives in focused room view!
	_, _, _ = b.PostMessage(ctx, ChatMessage{
		Channel: ch.ID, AuthorBee: "bee_1", AuthorRole: "exploit", Kind: MsgFinding,
		Body:    "I am stopping here, stuck: mutation requires tenantUUID format. What I advise as the next step: query organization.id first.",
		BasedOn: []RecordRef{{Kind: RecSignal, ID: sigFocus}},
	})
	for i := 0; i < 8; i++ {
		_, _, _ = b.PostMessage(ctx, ChatMessage{
			Channel: ch.ID, AuthorBee: "bee_other", AuthorRole: "pivot", Kind: MsgNote,
			Body: fmt.Sprintf("Checking static port 9090 item %d", i+1),
		})
	}

	focused, err := b.RenderFocusedBoard(ctx, ch.ID, sigFocus, "verify /api/graphql authorization", now.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		rootFact,
		credFact,
		sigFocus,
		"sibling-branch facts folded",
		"I am stopping here, stuck: mutation requires tenantUUID format",
	} {
		if !strings.Contains(focused, want) {
			t.Fatalf("focused board missing %q:\n%s", want, focused)
		}
	}
	// Oldest unrelated branch fact ID must be folded out of RecordsInBoardText so boardNewsFor stays cone-scoped!
	seenRefs := RecordsInBoardText(focused)
	for _, ref := range seenRefs {
		if ref.ID == unrelatedFactID {
			t.Fatalf("expected folded unrelated fact %s to be excluded from worker's causal cone refs", unrelatedFactID)
		}
	}
}
