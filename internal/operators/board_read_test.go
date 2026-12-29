package operators

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/llsforset/blacklance/internal/board"
)

// A operator reads the board once, when it leaves. Whatever the others put on it
// since is lost on it unless it goes looking: the room tells it what they
// thought worth saying, not what the board holds. So a operator has a tool to read
// the board of its challenge at any moment, and what it reads there is
// written down as read, like the board it left with.

// A operator that reads the board mid-run sees what was written since it left: a
// fact, a lead, a dead end, and the record each grew out of.
func TestAOperatorCanReadTheBoardWhileItWorks(t *testing.T) {
	_, b, _ := roomRunner(t, "")
	ctx := context.Background()
	art, err := b.AddArtifact(ctx, board.Artifact{ChallengeID: "c1", Kind: "command_output", FilePath: filepath.Join(t.TempDir(), "a.log"), SHA256: "00", SizeBytes: 1})
	if err != nil {
		t.Fatal(err)
	}
	// What the board held when the operator left.
	old, err := b.AddFact(ctx, board.Fact{ChallengeID: "c1", Kind: "endpoint", Title: "/", Summary: "the front page", EvidenceArtifactID: art, CreatorOperator: "op_a"})
	if err != nil {
		t.Fatal(err)
	}
	tool := &boardReadTool{board: b, challenge: "c1", operatorID: "op_b"}
	first := call(t, tool, map[string]any{})
	if !strings.Contains(first, old) || !strings.Contains(first, "## CHALLENGE c1") {
		t.Fatalf("the tool shows the board of the challenge:\n%s", first)
	}

	// Another operator puts things on the board while this one works.
	later, err := b.AddFact(ctx, board.Fact{ChallengeID: "c1", Kind: "credential", Title: "admin:admin", Summary: "default logins work", EvidenceArtifactID: art, CreatorOperator: "op_c"})
	if err != nil {
		t.Fatal(err)
	}
	dead, err := b.RecordDeadEnd(ctx, board.DeadEnd{ChallengeID: "c1", Fingerprint: "sqli-union", Reason: "WAF blocks comments", CreatorOperator: "op_c"})
	if err != nil {
		t.Fatal(err)
	}
	sig, err := b.EmitSignal(ctx, board.Signal{ChallengeID: "c1", Kind: board.SigCredential, Title: "default logins work", PriorityBase: 3, CreatorOperator: "op_c"})
	if err != nil {
		t.Fatal(err)
	}
	second := call(t, tool, map[string]any{})
	for _, want := range []string{later, dead, sig} {
		if !strings.Contains(second, want) {
			t.Fatalf("a second read shows what was written since, %s missing:\n%s", want, second)
		}
	}
	// What the operator read is written down as read.
	reads, err := b.OperatorReads(ctx, "op_b")
	if err != nil {
		t.Fatal(err)
	}
	seen := make(map[board.RecordRef]bool, len(reads))
	for _, r := range reads {
		seen[r] = true
	}
	for _, want := range []board.RecordRef{
		{Kind: board.RecFact, ID: later}, {Kind: board.RecDead, ID: dead}, {Kind: board.RecSignal, ID: sig},
	} {
		if !seen[want] {
			t.Fatalf("the records the operator read are kept as read, %v missing: %v", want, reads)
		}
	}
}

// A operator may read one list only, to keep its context for its work. The lists
// it does not name are left out.
func TestAOperatorCanReadOneListOfTheBoard(t *testing.T) {
	_, b, _ := roomRunner(t, "")
	ctx := context.Background()
	art, err := b.AddArtifact(ctx, board.Artifact{ChallengeID: "c1", Kind: "command_output", FilePath: filepath.Join(t.TempDir(), "a.log"), SHA256: "00", SizeBytes: 1})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.AddFact(ctx, board.Fact{ChallengeID: "c1", Kind: "endpoint", Title: "/upload", Summary: "upload form", EvidenceArtifactID: art, CreatorOperator: "op_a"}); err != nil {
		t.Fatal(err)
	}
	if _, err := b.EmitSignal(ctx, board.Signal{ChallengeID: "c1", Kind: board.SigCredential, Title: "a lead", PriorityBase: 2, CreatorOperator: "op_a", CreatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	tool := &boardReadTool{board: b, challenge: "c1", operatorID: "op_b"}
	signals := call(t, tool, map[string]any{"section": "signals"})
	if !strings.Contains(signals, "a lead") || strings.Contains(signals, "/upload") || strings.Contains(signals, "DESCRIPTION") {
		t.Fatalf("one list is read alone:\n%s", signals)
	}
	dead := call(t, tool, map[string]any{"section": "dead_ends"})
	if !strings.Contains(dead, "DEAD_ENDS") {
		t.Fatalf("an empty list says it is empty:\n%s", dead)
	}
	unknown := call(t, tool, map[string]any{"section": "whatever"})
	if !strings.Contains(unknown, "facts") {
		t.Fatalf("an unknown list is refused and the known ones are named:\n%s", unknown)
	}
}

// The board a operator reads is only its own challenge's, and a flag is never on
// it.
func TestTheBoardAOperatorReadsIsItsOwnChallengeAndCarriesNoFlag(t *testing.T) {
	_, b, _ := roomRunner(t, "")
	ctx := context.Background()
	if err := b.UpsertChallenge(ctx, board.Challenge{ID: "c2", Title: "other", TargetEndpoints: []string{"http://127.0.0.1:2/"}, Status: board.StatusSquad, Track: board.TrackWeb, Difficulty: board.DiffEasy}); err != nil {
		t.Fatal(err)
	}
	art, err := b.AddArtifact(ctx, board.Artifact{ChallengeID: "c2", Kind: "command_output", FilePath: filepath.Join(t.TempDir(), "b.log"), SHA256: "00", SizeBytes: 1})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.AddFact(ctx, board.Fact{ChallengeID: "c2", Kind: "endpoint", Title: "/secret-of-c2", Summary: "s", EvidenceArtifactID: art, CreatorOperator: "op_z"}); err != nil {
		t.Fatal(err)
	}
	tool := &boardReadTool{board: b, challenge: "c1", operatorID: "op_b"}
	out := call(t, tool, map[string]any{})
	if strings.Contains(out, "secret-of-c2") || !strings.Contains(out, "## CHALLENGE c1") {
		t.Fatalf("a operator reads the board of its own challenge only:\n%s", out)
	}
}

// Every operator has the tool, and the switch takes it from all of them: with
// features.boardread off (or BLACKLANCE_DISABLE=boardread) no operator is offered
// it, and the room's tools stay.
func TestEveryOperatorHasTheToolUnlessItIsSwitchedOff(t *testing.T) {
	sr, _, ch := roomRunner(t, "")
	names := func() map[string]bool {
		out := map[string]bool{}
		for _, tool := range sr.sharedToolsWithFocus(ch, "op_b", RoleExploit, nil) {
			out[tool.Def().Name] = true
		}
		return out
	}
	on := names()
	if !on["board_read"] || !on["chat_send"] || !on["chat_read"] {
		t.Fatalf("a operator has the board and the room: %v", on)
	}
	f := sr.features
	f.BoardRead = false
	sr.SetFeatures(f)
	off := names()
	if off["board_read"] || !off["chat_send"] || !off["chat_read"] {
		t.Fatalf("with the switch off no operator is offered board_read, and the room stays: %v", off)
	}
}

func TestBoardReadPreservesCausalConeFocusUnlessFullRequested(t *testing.T) {
	_, b, ch := roomRunner(t, "")
	ctx := context.Background()
	art, err := b.AddArtifact(ctx, board.Artifact{ChallengeID: ch.ID, Kind: "command_output", FilePath: filepath.Join(t.TempDir(), "c.log"), SHA256: "11", SizeBytes: 1})
	if err != nil {
		t.Fatal(err)
	}
	var noiseID string
	for i := 0; i < 8; i++ {
		fid, _ := b.AddFact(ctx, board.Fact{
			ChallengeID: ch.ID, Kind: "service", Title: "Unrelated static item",
			Summary: "brochure noise", EvidenceArtifactID: art, CreatorOperator: "op_noise",
		})
		if i == 0 {
			noiseID = fid
		}
	}
	focusFact, _ := b.AddFact(ctx, board.Fact{
		ChallengeID: ch.ID, Kind: "endpoint", Title: "/api/v2/auth",
		Summary: "active ticket endpoint", EvidenceArtifactID: art, CreatorOperator: "op_1",
	})
	sig, _ := b.EmitSignal(ctx, board.Signal{
		ChallengeID: ch.ID, Kind: board.SigVulnLead, Title: "check /api/v2/auth",
		EvidenceArtifactID: art, PriorityBase: 4, CreatorOperator: "op_1", CreatedAt: time.Now(),
	})
	_, _ = b.AddLink(ctx, board.Link{
		ChallengeID: ch.ID, SrcKind: board.RecFact, SrcID: focusFact, DstKind: board.RecSignal, DstID: sig, Kind: board.LinkBasedOn,
	})

	tool := &boardReadTool{
		board: b, challenge: ch.ID, operatorID: "op_lane",
		focusFn: func() (string, string) { return sig, "/api/v2/auth" },
	}
	scoped := call(t, tool, map[string]any{"section": "facts"})
	if !strings.Contains(scoped, focusFact) || !strings.Contains(scoped, "sibling-branch facts folded") || strings.Contains(scoped, noiseID) {
		t.Fatalf("expected board_read(section=facts) to stay within causal cone:\n%s", scoped)
	}
	unfolded := call(t, tool, map[string]any{"section": "facts", "full": true})
	if !strings.Contains(unfolded, noiseID) {
		t.Fatalf("expected board_read(full=true) to unfold all sibling facts:\n%s", unfolded)
	}
}

func TestOrderPlanWavesStagesDependentIntegrators(t *testing.T) {
	// 1) Purely orthogonal modules stay in a single parallel wave.
	ortho := []board.PlanRole{
		{Role: "neuro_sym", Count: 1, Lane: "static-audit", ScopeKey: "eventmesh/envelope.py", Goal: "Implement envelope.py"},
		{Role: "neuro_sym", Count: 1, Lane: "static-audit", ScopeKey: "eventmesh/routing.py", Goal: "Implement routing.py"},
		{Role: "neuro_sym", Count: 1, Lane: "static-audit", ScopeKey: "eventmesh/rate_quota.py", Goal: "Implement rate_quota.py"},
	}
	_, ends := orderPlanWavesFor(ortho, true)
	if len(ends) != 1 || ends[0] != 3 {
		t.Fatalf("expected single parallel wave [3] for orthogonal modules, got %v", ends)
	}

	// 2) Mixed upstream read-only/discovery + downstream shared-DB/deliverable execution splits into staged waves.
	staged := []board.PlanRole{
		{Role: "exploit", Count: 1, Goal: "Deliver the final state in state.db and write submission/register.csv"},
		{Role: "neuro_sym", Count: 1, Goal: "Return a complete policy matrix; do not mutate state.db"},
		{Role: "neuro_sym", Count: 1, Goal: "Return a command-level recipe; do not mutate state.db"},
	}
	ordered, ends2 := orderPlanWavesFor(staged, true)
	if len(ends2) != 2 || ends2[0] != 2 || ends2[1] != 3 {
		t.Fatalf("expected two waves [2, 3], got %v", ends2)
	}
	if ordered[2].Role != "exploit" {
		t.Fatalf("expected downstream exploit integrator ordered last into Wave 2, got %+v", ordered)
	}
}
