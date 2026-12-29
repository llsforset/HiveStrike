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
		Summary: "accepts batch queries with X-Tenant header", EvidenceArtifactID: artID, CreatorOperator: "op_1", CreatedAt: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	sigFocus, err := b.EmitSignal(ctx, Signal{
		ChallengeID: ch.ID, Kind: SigVulnLead, Title: "Test /api/graphql tenant authorization",
		PayloadJSON: `{"path":"/api/graphql"}`, EvidenceArtifactID: artID, PriorityBase: 4.5, CreatorOperator: "op_1", CreatedAt: now,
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
			Summary: "returns 200 immutable cache header on port 9090", EvidenceArtifactID: artID, CreatorOperator: "op_other",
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
		Summary: "X-Tenant-Token=tok_live_99", EvidenceArtifactID: artID, CreatorOperator: "op_auth",
		CreatedAt: now.Add(30 * time.Second),
	})
	if err != nil {
		t.Fatal(err)
	}

	// Post handover earlier than 8 noisy chat messages to prove handover survives in focused room view!
	_, _, _ = b.PostMessage(ctx, ChatMessage{
		Channel: ch.ID, AuthorOperator: "op_1", AuthorRole: "exploit", Kind: MsgFinding,
		Body:    "I am stopping here, stuck: mutation requires tenantUUID format. What I advise as the next step: query organization.id first.",
		BasedOn: []RecordRef{{Kind: RecSignal, ID: sigFocus}},
	})
	for i := 0; i < 8; i++ {
		_, _, _ = b.PostMessage(ctx, ChatMessage{
			Channel: ch.ID, AuthorOperator: "op_other", AuthorRole: "pivot", Kind: MsgNote,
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

func TestRenderFocusedBoardStripsBaseTargetIPAndSupportsDualSeedCone(t *testing.T) {
	ctx := context.Background()
	b, err := Open(filepath.Join(t.TempDir(), "dualseed.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()

	now := time.Unix(1_700_000_000, 0)
	ch := Challenge{
		ID: "cdual", Title: "Shared-IP Portal", Track: TrackWeb, Difficulty: DiffMedium,
		TargetEndpoints: []string{"http://127.0.0.1:18080"},
	}
	if err := b.UpsertChallenge(ctx, ch); err != nil {
		t.Fatal(err)
	}
	artID, _ := b.AddArtifact(ctx, Artifact{
		ID: "art_d1", ChallengeID: ch.ID, Kind: "command_output", FilePath: "/tmp/d1", SHA256: "33", SizeBytes: 10,
	})

	// 10 noise facts that all mention the shared target 127.0.0.1:18080
	var noiseID string
	for i := 0; i < 10; i++ {
		fid, _ := b.AddFact(ctx, Fact{
			ChallengeID: ch.ID, Kind: "endpoint",
			Title:              fmt.Sprintf("Static brochure http://127.0.0.1:18080/marketing/p%d", i+1),
			Summary:            "200 OK static HTML on 127.0.0.1:18080",
			EvidenceArtifactID: artID, CreatorOperator: "op_noise",
			CreatedAt: now.Add(time.Duration(i) * time.Second),
		})
		if i == 0 {
			noiseID = fid
		}
	}
	matFact, _ := b.AddFact(ctx, Fact{
		ChallengeID: ch.ID, Kind: "endpoint", Title: "Leaked JWKS kid seed",
		Summary: "key material from backup", EvidenceArtifactID: artID, CreatorOperator: "op_a",
		CreatedAt: now.Add(20 * time.Second),
	})
	surfFact, _ := b.AddFact(ctx, Fact{
		ChallengeID: ch.ID, Kind: "endpoint", Title: "Hidden admin export route",
		Summary: "POST /internal/v2/export accepts Bearer token", EvidenceArtifactID: artID, CreatorOperator: "op_b",
		CreatedAt: now.Add(21 * time.Second),
	})

	// Mission mentions shared 127.0.0.1:18080 AND cites both [matFact] and [surfFact] seeds.
	scopeHint := fmt.Sprintf("[LANE: cross-branch-synth | SCOPE: 127.0.0.1:18080/internal/v2/export] Combine [%s] WITH [%s]", matFact, surfFact)
	focused, err := b.RenderFocusedBoard(ctx, ch.ID, "", scopeHint, now.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(focused, matFact) || !strings.Contains(focused, surfFact) {
		t.Fatalf("expected dual-seed synthesis cone to include both %s and %s:\n%s", matFact, surfFact, focused)
	}
	for _, ref := range RecordsInBoardText(focused) {
		if ref.ID == noiseID {
			t.Fatalf("expected shared base IP 127.0.0.1:18080 NOT to match unrelated noise fact %s", noiseID)
		}
	}
}

func TestClipDescriptionRunesPreservesHeadAndDeliverableTail(t *testing.T) {
	short := strings.Repeat("A", 4500) + "\nDELIVERABLE: submission/settlement_summary.json"
	if got := ClipDescriptionRunes(short, 12000); got != short {
		t.Fatalf("expected 4500-rune description to remain unclipped")
	}
	long := "OPENING_CONTRACT\n" + strings.Repeat("M", 15000) + "\nFINAL_GOAL: submission/register.csv"
	got := ClipDescriptionRunes(long, 12000)
	if !strings.HasPrefix(got, "OPENING_CONTRACT\n") || !strings.HasSuffix(got, "\nFINAL_GOAL: submission/register.csv") {
		t.Fatalf("expected head+tail preservation on oversized description, got len=%d", len([]rune(got)))
	}
}

func TestStageCheckpointPinsCredsFootholdsAndInternalNet(t *testing.T) {
	ctx := context.Background()
	b, err := Open(filepath.Join(t.TempDir(), "stage.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()

	now := time.Unix(1_700_040_000, 0)
	ch := Challenge{ID: "c-stage", Title: "Multi-Stage Chain", Track: TrackFullChain, TargetEndpoints: []string{"http://10.0.1.9:80"}}
	_ = b.UpsertChallenge(ctx, ch)
	artID, _ := b.AddArtifact(ctx, Artifact{ID: "art_stage1", ChallengeID: ch.ID, Kind: "command_output", FilePath: "/tmp/a", SHA256: "33", SizeBytes: 8})

	// Simple board with no stage anchors omits STAGE CHECKPOINT completely.
	plain, err := b.RenderCompactBoard(ctx, ch.ID, now)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(plain, "STAGE CHECKPOINT") {
		t.Fatalf("board with no creds/footholds should omit STAGE CHECKPOINT:\n%s", plain)
	}

	credID, _ := b.AddFact(ctx, Fact{
		ChallengeID: ch.ID, Kind: "cred", Title: "Internal vault API key",
		Summary: "key=abc123", EvidenceArtifactID: artID, CreatorOperator: "op1", CreatedAt: now,
	})
	footholdID, _ := b.AddFact(ctx, Fact{
		ChallengeID: ch.ID, Kind: "foothold", Title: "Persistent helper on host-a",
		Summary: "WORKSPACE/foothold.py verified", EvidenceArtifactID: artID, CreatorOperator: "op1", CreatedAt: now,
	})
	sigID, _ := b.EmitSignal(ctx, Signal{
		ChallengeID: ch.ID, Kind: SigInternalNet, Title: "Internal subnet 172.20.0.0/24 reachable",
		PriorityBase: 8, HalfLifeSec: 3600, CreatorOperator: "op1", CreatedAt: now,
	})
	// Flood with 20 newer ordinary facts so old facts age out of compact FACTS window.
	for i := 0; i < 20; i++ {
		_, _ = b.AddFact(ctx, Fact{
			ChallengeID: ch.ID, Kind: "endpoint", Title: fmt.Sprintf("Checked path /p%d", i),
			Summary: "404", EvidenceArtifactID: artID, CreatorOperator: "op2", CreatedAt: now.Add(time.Duration(i+1) * time.Second),
		})
	}

	compact, err := b.RenderCompactBoard(ctx, ch.ID, now.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"STAGE CHECKPOINT", credID, footholdID, sigID} {
		if !strings.Contains(compact, want) {
			t.Fatalf("expected compact board STAGE CHECKPOINT to retain %q:\n%s", want, compact)
		}
	}
}
