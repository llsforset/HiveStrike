package bees

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/llsforset/HiveStrike/internal/arena"
	"github.com/llsforset/HiveStrike/internal/board"
	"github.com/llsforset/HiveStrike/internal/rtk"
	"github.com/llsforset/HiveStrike/internal/validator"
)

// A range may give a challenge several flags. The first flag that is
// accepted must not end the challenge: bees go on until the range says the
// challenge is complete. With one flag, the first accepted flag still ends
// it, as it always did.

// acceptAll is a platform that accepts every flag it is asked. What the
// engine does after an answer is what these tests are about, not the answer.
type acceptAll struct{}

func (acceptAll) ListChallenges(context.Context) ([]board.Challenge, error) { return nil, nil }
func (acceptAll) SubmitFlag(context.Context, string, string) (bool, string, error) {
	return true, "ok", nil
}
func (acceptAll) UnlockHint(context.Context, string) (string, error) { return "", nil }
func (acceptAll) PollOperatorMessages(context.Context) ([]arena.OperatorMessage, error) {
	return nil, nil
}

// solvedChallenge wires a engine piece that is enough to accept a flag of one
// challenge: a board that holds it, a ledger, a validator and a runner.
func solvedChallenge(t *testing.T) (sr *SwarmRunner, b *board.Board, take func(bee, flag string) (artifact string)) {
	t.Helper()
	root := t.TempDir()
	b, err := board.Open(filepath.Join(root, "hive.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = b.Close() })
	ctx := context.Background()
	if err := b.UpsertChallenge(ctx, board.Challenge{ID: "c01", Title: "t", Status: board.StatusSwarm}); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	ledger := arena.NewFlagLedger(b, acceptAll{})
	val := validator.New(b, ledger)
	sr = NewSwarmRunner(b, nil, rtk.NewFilter(b, filepath.Join(root, "artifacts"), 16000), nil, val, nil, nil, nil, root, "", "", 3)
	sr.SetLogf(func(string, ...any) {})
	// take submits a flag of the challenge through the verbatim gate, with an
	// artifact that holds it, as a bee's command output would. It answers the
	// artifact that proved the flag.
	take = func(bee, flag string) string {
		out := filepath.Join(root, bee+".out")
		if err := os.WriteFile(out, []byte("found "+flag+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		artID, err := b.AddArtifact(ctx, board.Artifact{ChallengeID: "c01", Kind: "command_output", FilePath: out, SHA256: "x", SizeBytes: 12})
		if err != nil {
			t.Fatalf("add artifact: %v", err)
		}
		ok, proven, reason, err := val.VerifyAndSubmitArtifact(ctx, "c01", flag, artID)
		if err != nil || !ok {
			t.Fatalf("the flag must pass the gate: ok=%v reason=%q err=%v", ok, reason, err)
		}
		return proven
	}
	return sr, b, take
}

// ledgerFlags is what the ledger holds for the challenge, by status.
func ledgerFlags(t *testing.T, b *board.Board) map[string][]string {
	t.Helper()
	rows, err := b.DB().QueryContext(context.Background(), `SELECT status, flag_value FROM flag_ledger WHERE challenge_id = 'c01' ORDER BY flag_value`)
	if err != nil {
		t.Fatalf("ledger: %v", err)
	}
	defer rows.Close()
	out := map[string][]string{}
	for rows.Next() {
		var status, flag string
		if err := rows.Scan(&status, &flag); err != nil {
			t.Fatalf("ledger row: %v", err)
		}
		out[status] = append(out[status], flag)
	}
	return out
}

// One flag: the first accepted flag ends the challenge, as it always did.
func TestOneFlagEndsTheChallenge(t *testing.T) {
	sr, b, take := solvedChallenge(t)
	artID := take("bee_1", "flag{one}")
	sr.markSolved(board.Challenge{ID: "c01"}, "bee_1", "flag{one}", artID, "")
	got, _ := b.GetChallenge(context.Background(), "c01")
	if got.Status != board.StatusSolved || got.FlagSubmitted != "flag{one}" {
		t.Fatalf("the challenge must be solved with its flag: status=%s flag=%q", got.Status, got.FlagSubmitted)
	}
}

// Several flags: the first accepted flag is recorded and the challenge stays
// open. A second, different flag of the same challenge is accepted as well,
// and only when nothing is outstanding does a flag close the challenge.
func TestAFlagDoesNotEndAChallengeWithFlagsOutstanding(t *testing.T) {
	sr, b, take := solvedChallenge(t)
	outstanding := true
	sr.SetFlagsOutstanding(func(string) bool { return outstanding })

	artID := take("bee_1", "flag{part_one}")
	sr.markSolved(board.Challenge{ID: "c01"}, "bee_1", "flag{part_one}", artID, "found in index page")
	got, _ := b.GetChallenge(context.Background(), "c01")
	if got.Status != board.StatusSwarm {
		t.Fatalf("a challenge with flags outstanding must stay open, status=%s", got.Status)
	}
	if got.FlagSubmitted != "" {
		t.Fatalf("an open challenge holds no flag as the one that solved it, got %q", got.FlagSubmitted)
	}
	if led := ledgerFlags(t, b); len(led["accepted"]) != 1 || led["accepted"][0] != "flag{part_one}" {
		t.Fatalf("the ledger keeps the flag that was accepted: %v", led)
	}
	facts, _ := b.ListFacts(context.Background(), "c01", 10)
	if len(facts) != 1 || facts[0].Kind != "loot" || facts[0].CreatorBee != "bee_1" {
		t.Fatalf("an accepted flag is recorded as loot by the bee that took it: %+v", facts)
	}
	for _, f := range []string{"flag{part_one}", "found in index page"} {
		if facts[0].Summary == f {
			t.Fatalf("the loot fact must not hold the flag or its steps as they were: %q", facts[0].Summary)
		}
	}

	// The second flag goes through the same gate: the challenge was not
	// closed, so a bee may still take more of it.
	artID = take("bee_2", "flag{part_two}")
	sr.markSolved(board.Challenge{ID: "c01"}, "bee_2", "flag{part_two}", artID, "")
	if led := ledgerFlags(t, b); len(led["accepted"]) != 2 {
		t.Fatalf("both flags are kept by the ledger: %v", led)
	}
	got, _ = b.GetChallenge(context.Background(), "c01")
	if got.Status != board.StatusSwarm {
		t.Fatalf("still outstanding, the challenge stays open: %s", got.Status)
	}

	// The range says the challenge is complete. The last flag in hand ends it.
	outstanding = false
	sr.markSolved(board.Challenge{ID: "c01"}, "bee_3", "flag{part_two}", artID, "")
	got, _ = b.GetChallenge(context.Background(), "c01")
	if got.Status != board.StatusSolved {
		t.Fatalf("once nothing is outstanding the challenge is solved, status=%s", got.Status)
	}
}

// The capture path is what submits a flag that was merely seen in a tool
// output. When it is off, a flag in an output is left where it is: nothing
// is sent, nothing is marked solved. A range where a wrong submission costs
// score runs with it off.
func TestTheCapturePathCanBeTurnedOff(t *testing.T) {
	for _, on := range []bool{true, false} {
		sr, b, take := solvedChallenge(t)
		sr.SetAutoSubmit(on)
		out := filepath.Join(t.TempDir(), "out.log")
		if err := os.WriteFile(out, []byte("flag{seen_in_output}\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		ctx := context.Background()
		artID, err := b.AddArtifact(ctx, board.Artifact{ChallengeID: "c01", Kind: "command_output", FilePath: out, SHA256: "x", SizeBytes: 12})
		if err != nil {
			t.Fatal(err)
		}
		_ = take
		// A tool of the challenge just wrote this output.
		sr.flagsSeenIn([]string{"flag{seen_in_output}"}, artID, board.Challenge{ID: "c01"}, "bee_1", nil)
		ch, _ := b.GetChallenge(ctx, "c01")
		led := ledgerFlags(t, b)
		if on {
			if ch.Status != board.StatusSolved || len(led["accepted"]) != 1 {
				t.Fatalf("with the capture path on, a flag in an output is submitted: status=%s ledger=%v", ch.Status, led)
			}
		} else if ch.Status == board.StatusSolved || len(led["accepted"]) != 0 {
			t.Fatalf("with the capture path off, a flag in an output is not submitted: status=%s ledger=%v", ch.Status, led)
		}
	}
}

// CapturePath says whether the capture path is on. The page and the report
// say it, so that an operator sees why no flag was sent on its own.
func TestTheRunnerSaysWhetherTheCapturePathIsOn(t *testing.T) {
	sr, _, _ := solvedChallenge(t)
	if !sr.CapturePath() {
		t.Fatal("the capture path is on unless it is turned off")
	}
	sr.SetAutoSubmit(false)
	if sr.CapturePath() {
		t.Fatal("the capture path is off after it was turned off")
	}
}
