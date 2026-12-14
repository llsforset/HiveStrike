package bees

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/llsforset/HiveStrike/internal/board"
)

// A bee reads the board once, when it leaves. Whatever the others put on it
// since is lost on it unless it goes looking: the room tells it what they
// thought worth saying, not what the board holds. So a bee has a tool to read
// the board of its challenge at any moment, and what it reads there is
// written down as read, like the board it left with.

// A bee that reads the board mid-run sees what was written since it left: a
// fact, a lead, a dead end, and the record each grew out of.
func TestABeeCanReadTheBoardWhileItWorks(t *testing.T) {
	_, b, _ := roomRunner(t, "")
	ctx := context.Background()
	art, err := b.AddArtifact(ctx, board.Artifact{ChallengeID: "c1", Kind: "command_output", FilePath: filepath.Join(t.TempDir(), "a.log"), SHA256: "00", SizeBytes: 1})
	if err != nil {
		t.Fatal(err)
	}
	// What the board held when the bee left.
	old, err := b.AddFact(ctx, board.Fact{ChallengeID: "c1", Kind: "endpoint", Title: "/", Summary: "the front page", EvidenceArtifactID: art, CreatorBee: "bee_a"})
	if err != nil {
		t.Fatal(err)
	}
	tool := &boardReadTool{board: b, challenge: "c1", beeID: "bee_b"}
	first := call(t, tool, map[string]any{})
	if !strings.Contains(first, old) || !strings.Contains(first, "## CHALLENGE c1") {
		t.Fatalf("the tool shows the board of the challenge:\n%s", first)
	}

	// Another bee puts things on the board while this one works.
	later, err := b.AddFact(ctx, board.Fact{ChallengeID: "c1", Kind: "credential", Title: "admin:admin", Summary: "default logins work", EvidenceArtifactID: art, CreatorBee: "bee_c"})
	if err != nil {
		t.Fatal(err)
	}
	dead, err := b.RecordDeadEnd(ctx, board.DeadEnd{ChallengeID: "c1", Fingerprint: "sqli-union", Reason: "WAF blocks comments", CreatorBee: "bee_c"})
	if err != nil {
		t.Fatal(err)
	}
	sig, err := b.EmitSignal(ctx, board.Signal{ChallengeID: "c1", Kind: board.SigCredential, Title: "default logins work", PheromoneBase: 3, CreatorBee: "bee_c"})
	if err != nil {
		t.Fatal(err)
	}
	second := call(t, tool, map[string]any{})
	for _, want := range []string{later, dead, sig} {
		if !strings.Contains(second, want) {
			t.Fatalf("a second read shows what was written since, %s missing:\n%s", want, second)
		}
	}
	// What the bee read is written down as read.
	reads, err := b.BeeReads(ctx, "bee_b")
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
			t.Fatalf("the records the bee read are kept as read, %v missing: %v", want, reads)
		}
	}
}

// A bee may read one list only, to keep its context for its work. The lists
// it does not name are left out.
func TestABeeCanReadOneListOfTheBoard(t *testing.T) {
	_, b, _ := roomRunner(t, "")
	ctx := context.Background()
	art, err := b.AddArtifact(ctx, board.Artifact{ChallengeID: "c1", Kind: "command_output", FilePath: filepath.Join(t.TempDir(), "a.log"), SHA256: "00", SizeBytes: 1})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.AddFact(ctx, board.Fact{ChallengeID: "c1", Kind: "endpoint", Title: "/upload", Summary: "upload form", EvidenceArtifactID: art, CreatorBee: "bee_a"}); err != nil {
		t.Fatal(err)
	}
	if _, err := b.EmitSignal(ctx, board.Signal{ChallengeID: "c1", Kind: board.SigCredential, Title: "a lead", PheromoneBase: 2, CreatorBee: "bee_a", CreatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	tool := &boardReadTool{board: b, challenge: "c1", beeID: "bee_b"}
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

// The board a bee reads is only its own challenge's, and a flag is never on
// it.
func TestTheBoardABeeReadsIsItsOwnChallengeAndCarriesNoFlag(t *testing.T) {
	_, b, _ := roomRunner(t, "")
	ctx := context.Background()
	if err := b.UpsertChallenge(ctx, board.Challenge{ID: "c2", Title: "other", TargetEndpoints: []string{"http://127.0.0.1:2/"}, Status: board.StatusSwarm, Track: board.TrackWeb, Difficulty: board.DiffEasy}); err != nil {
		t.Fatal(err)
	}
	art, err := b.AddArtifact(ctx, board.Artifact{ChallengeID: "c2", Kind: "command_output", FilePath: filepath.Join(t.TempDir(), "b.log"), SHA256: "00", SizeBytes: 1})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.AddFact(ctx, board.Fact{ChallengeID: "c2", Kind: "endpoint", Title: "/secret-of-c2", Summary: "s", EvidenceArtifactID: art, CreatorBee: "bee_z"}); err != nil {
		t.Fatal(err)
	}
	tool := &boardReadTool{board: b, challenge: "c1", beeID: "bee_b"}
	out := call(t, tool, map[string]any{})
	if strings.Contains(out, "secret-of-c2") || !strings.Contains(out, "## CHALLENGE c1") {
		t.Fatalf("a bee reads the board of its own challenge only:\n%s", out)
	}
}

// Every bee has the tool, and the switch takes it from all of them: with
// features.boardread off (or HIVESTRIKE_DISABLE=boardread) no bee is offered
// it, and the room's tools stay.
func TestEveryBeeHasTheToolUnlessItIsSwitchedOff(t *testing.T) {
	sr, _, ch := roomRunner(t, "")
	names := func() map[string]bool {
		out := map[string]bool{}
		for _, tool := range sr.sharedTools(ch, "bee_b", RoleExploit) {
			out[tool.Def().Name] = true
		}
		return out
	}
	on := names()
	if !on["board_read"] || !on["chat_send"] || !on["chat_read"] {
		t.Fatalf("a bee has the board and the room: %v", on)
	}
	f := sr.features
	f.BoardRead = false
	sr.SetFeatures(f)
	off := names()
	if off["board_read"] || !off["chat_send"] || !off["chat_read"] {
		t.Fatalf("with the switch off no bee is offered board_read, and the room stays: %v", off)
	}
}
