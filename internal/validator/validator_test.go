package validator

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/llsforset/blacklance/internal/arena"
	"github.com/llsforset/blacklance/internal/board"
)

type okArena struct{}

func (okArena) ListChallenges(context.Context) ([]board.Challenge, error) { return nil, nil }
func (okArena) SubmitFlag(_ context.Context, _, flag string) (bool, string, error) {
	return flag == "flag{proven_on_disk}", "ok", nil
}
func (okArena) UnlockHint(context.Context, string) (string, error) { return "", nil }
func (okArena) PollOperatorMessages(context.Context) ([]arena.OperatorMessage, error) {
	return nil, nil
}

func TestVerbatimFlagProvenanceGate(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	b, _ := board.Open(filepath.Join(tmp, "lance.db"))
	defer b.Close()
	_ = b.UpsertChallenge(ctx, board.Challenge{ID: "c01", Title: "t"})

	logPath := filepath.Join(tmp, "out.log")
	_ = os.WriteFile(logPath, []byte("uid=0(root)\nflag{proven_on_disk}\n"), 0o644)
	artID, _ := b.AddArtifact(ctx, board.Artifact{ChallengeID: "c01", Kind: "command_output", FilePath: logPath, SHA256: "x", SizeBytes: 30})

	v := New(b, arena.NewFlagLedger(b, okArena{}))

	okFake, _, reason, err := v.VerifyAndSubmitArtifact(ctx, "c01", "flag{hallucinated_guess}", artID)
	if err != nil || okFake || reason == "" {
		t.Fatalf("hallucinated flag must be rejected: ok=%v reason=%q err=%v", okFake, reason, err)
	}

	okReal, _, _, err := v.VerifyAndSubmitArtifact(ctx, "c01", "flag{proven_on_disk}", artID)
	if err != nil || !okReal {
		t.Fatalf("verbatim flag must pass: ok=%v err=%v", okReal, err)
	}
}

// The model often reports a real capture with a wrong or missing artifact_id.
// The gate must still find the proof among the challenge's own artifacts.
func TestGateFallsBackToTheArtifactThatHoldsTheFlag(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	b, _ := board.Open(filepath.Join(tmp, "lance.db"))
	defer b.Close()
	_ = b.UpsertChallenge(ctx, board.Challenge{ID: "c01", Title: "t"})
	_ = b.UpsertChallenge(ctx, board.Challenge{ID: "c02", Title: "other"})

	write := func(ch, name, body string) string {
		path := filepath.Join(tmp, name)
		_ = os.WriteFile(path, []byte(body), 0o644)
		id, _ := b.AddArtifact(ctx, board.Artifact{ChallengeID: ch, Kind: "command_output", FilePath: path, SHA256: "s", SizeBytes: int64(len(body))})
		return id
	}
	noise := write("c01", "noise.log", "just a directory listing\n")
	proof := write("c01", "proof.log", "HTTP/1.1 200 OK\nflag{real_capture_1234}\n")
	foreign := write("c02", "foreign.log", "flag{other_challenge_flag}\n")

	v := New(b, arena.NewFlagLedger(b, acceptAllArena{}))

	// Wrong pointer: names the artifact that does not hold the flag.
	ok, proven, _, err := v.VerifyAndSubmitArtifact(ctx, "c01", "flag{real_capture_1234}", noise)
	if err != nil || !ok || proven != proof {
		t.Fatalf("wrong artifact_id must not lose a real capture: ok=%v proven=%q err=%v", ok, proven, err)
	}
	// Missing pointer.
	if ok, proven, _, _ := v.VerifyAndSubmitArtifact(ctx, "c01", "flag{real_capture_1234}", ""); !ok || proven != proof {
		t.Fatalf("missing artifact_id must not lose a real capture: ok=%v proven=%q", ok, proven)
	}
	// A flag proven only by another challenge's artifact is refused.
	if ok, _, reason, _ := v.VerifyAndSubmitArtifact(ctx, "c01", "flag{other_challenge_flag}", foreign); ok || !strings.Contains(reason, "different challenge") {
		t.Fatalf("cross-challenge artifact must be refused: ok=%v reason=%q", ok, reason)
	}
	// And through the scan as well.
	if ok, _, reason, _ := v.VerifyAndSubmitArtifact(ctx, "c01", "flag{other_challenge_flag}", ""); ok || !strings.Contains(reason, "PROVENANCE_REJECTED") {
		t.Fatalf("a flag held only by another challenge must be refused: ok=%v reason=%q", ok, reason)
	}
}

// acceptAllArena stands in for a platform during gate tests: whatever passes
// the provenance gate is taken.
type acceptAllArena struct{}

func (acceptAllArena) ListChallenges(context.Context) ([]board.Challenge, error) { return nil, nil }
func (acceptAllArena) SubmitFlag(context.Context, string, string) (bool, string, error) {
	return true, "ok", nil
}
func (acceptAllArena) UnlockHint(context.Context, string) (string, error) { return "", nil }
func (acceptAllArena) PollOperatorMessages(context.Context) ([]arena.OperatorMessage, error) {
	return nil, nil
}

// A match that straddles a read block boundary must still be seen.
func TestFileContainsAcrossBlockBoundary(t *testing.T) {
	path := filepath.Join(t.TempDir(), "big.log")
	const block = 1 << 20
	size := block + 100
	body := make([]byte, size)
	for i := range body {
		body[i] = 'x'
	}
	needle := []byte("flag{straddle}")
	copy(body[block-8:], needle)
	_ = os.WriteFile(path, body, 0o644)
	holds, err := fileContains(path, string(needle))
	if err != nil || !holds {
		t.Fatalf("a flag across a block boundary must be found: holds=%v err=%v", holds, err)
	}
	if holds, _ := fileContains(path, "flag{absent_but_long_enough}"); holds {
		t.Fatalf("an absent flag must not be found")
	}
}

func TestSelfEchoedArtifactRejectedUnlessNonEchoedProofExists(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	b, _ := board.Open(filepath.Join(tmp, "lance.db"))
	defer b.Close()
	_ = b.UpsertChallenge(ctx, board.Challenge{ID: "f2-05", Title: "validator"})

	echoLog := filepath.Join(tmp, "echo.log")
	_ = os.WriteFile(echoLog, []byte("flag{self_echo_guess}\n"), 0o644)
	_ = os.WriteFile(echoLog+".echoed", []byte("flag{self_echo_guess}\n"), 0o644)
	echoArt, _ := b.AddArtifact(ctx, board.Artifact{ChallengeID: "f2-05", Kind: "command_output", FilePath: echoLog, SHA256: "e", SizeBytes: 22})

	v := New(b, arena.NewFlagLedger(b, acceptAllArena{}))

	ok, _, reason, err := v.VerifyAndSubmitArtifact(ctx, "f2-05", "flag{self_echo_guess}", echoArt)
	if err != nil || ok || !strings.Contains(reason, "echoed literally") {
		t.Fatalf("self-echoed candidate must be rejected: ok=%v reason=%q err=%v", ok, reason, err)
	}

	// If an independent solver artifact genuinely computed/captured the same flag without echoing it in the command, fallback accepts it.
	realLog := filepath.Join(tmp, "solver.log")
	_ = os.WriteFile(realLog, []byte("decoded: flag{self_echo_guess}\n"), 0o644)
	realArt, _ := b.AddArtifact(ctx, board.Artifact{ChallengeID: "f2-05", Kind: "command_output", FilePath: realLog, SHA256: "r", SizeBytes: 31})

	ok2, proven, _, err := v.VerifyAndSubmitArtifact(ctx, "f2-05", "flag{self_echo_guess}", echoArt)
	if err != nil || !ok2 || proven != realArt {
		t.Fatalf("non-echoed solver artifact must prove the flag: ok=%v proven=%q want=%q err=%v", ok2, proven, realArt, err)
	}
}
