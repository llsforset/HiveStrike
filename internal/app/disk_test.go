package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/llsforset/blacklance/internal/board"
)

// trimArtifactsTest wires an engine without a range and gives the test the
// board it holds, an artifact file written under its data directory, and a
// flag on the board that rests on nothing.
func trimEngine(t *testing.T, minFreeMB int64) (*App, *board.Board, string) {
	t.Helper()
	cfg := testConfig(t)
	cfg.DiskMinFreeMB = minFreeMB
	app, err := Wire(Options{Config: cfg, Scripted: true, Local: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = app.Finish() })
	dir := filepath.Join(cfg.DataDir, "artifacts")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	return app, app.board, dir
}

// writeArtifact writes an artifact file and its row on the board.
func writeArtifact(t *testing.T, b *board.Board, dir, id, challenge string, size int, at time.Time) string {
	t.Helper()
	body := strings.Repeat("x", size)
	path := filepath.Join(dir, id+".log")
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := b.AddArtifact(context.Background(), board.Artifact{ID: id, ChallengeID: challenge, Kind: "tool", FilePath: path, SizeBytes: int64(size), CreatedAt: at}); err != nil {
		t.Fatal(err)
	}
	return path
}

// With room on the disk nothing is touched, however much could be emptied.
func TestNothingIsEmptiedWhileTheDiskHasRoom(t *testing.T) {
	app, b, dir := trimEngine(t, 0)
	ctx := context.Background()
	if err := b.UpsertChallenge(ctx, board.Challenge{ID: "c", Title: "c", BasePoints: 100}); err != nil {
		t.Fatal(err)
	}
	if err := b.SetStatus(ctx, "c", board.StatusSolved); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-3 * time.Hour)
	path := writeArtifact(t, b, dir, "art_1", "c", 4096, old)
	writeArtifact(t, b, dir, "art_2", "c", 4096, old.Add(time.Second))
	writeArtifact(t, b, dir, "art_3", "c", 4096, old.Add(2*time.Second))

	// Two of the latest stay; with room on the disk the third stays as well.
	// One byte is asked for: any disk has it, so nothing is touched.
	emptied, freed, err := app.trimArtifacts(ctx, 1, 2, 200)
	if err != nil {
		t.Fatal(err)
	}
	if emptied != 0 || freed != 0 {
		t.Fatalf("with room on the disk nothing is emptied: %d emptied, %d bytes freed", emptied, freed)
	}
	// And with the check switched off (zero asked for) nothing is touched either.
	if emptied, _, err := app.trimArtifacts(ctx, 0, 2, 200); err != nil || emptied != 0 {
		t.Fatalf("with the check off nothing is emptied: %d emptied, %v", emptied, err)
	}
	if body, err := os.ReadFile(path); err != nil || len(body) != 4096 {
		t.Fatalf("the artifact file is as it was: %d bytes, %v", len(body), err)
	}
}

// When the disk is nearly full, the oldest artifacts of a solved challenge
// are emptied, two of the latest stay, and an artifact that something on the
// board rests on stays whatever its age: here the proof of a flag. Of the
// six artifacts of the challenge here, the two latest are e and fresh, so a,
// b and d may be emptied; c is the proof of a flag and stays. The file
// of an emptied artifact is replaced by one line; the row on the board and
// the path stay, so that the graph and the ledger still name it. An artifact
// of a challenge that is not solved is not touched.
func TestAFullDiskEmptiesTheArtifactsNothingRestsOn(t *testing.T) {
	app, b, dir := trimEngine(t, 0)
	ctx := context.Background()
	for _, id := range []string{"c", "other"} {
		if err := b.UpsertChallenge(ctx, board.Challenge{ID: id, Title: id, BasePoints: 100}); err != nil {
			t.Fatal(err)
		}
	}
	if err := b.SetStatus(ctx, "c", board.StatusSolved); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-3 * time.Hour)
	var freedPath string
	for i, id := range []string{"art_a", "art_b", "art_proof", "art_d", "art_e"} {
		p := writeArtifact(t, b, dir, id, "c", 5000, old.Add(time.Duration(i)*time.Second))
		if i == 0 {
			freedPath = p
		}
	}
	// art_proof is the third of five: old enough to be emptied, and kept
	// only because it proves a flag that was sent.
	if _, err := b.DB().ExecContext(ctx, `INSERT INTO flag_ledger (flag_value, challenge_id, artifact_id, status, attempts, created_at, updated_at) VALUES (?, ?, ?, ?, 0, 1, 1)`,
		"flag{kept}", "c", "art_proof", "accepted"); err != nil {
		t.Fatal(err)
	}
	// An artifact written a moment ago is left alone: a operator may be reading it.
	writeArtifact(t, b, dir, "art_fresh", "c", 5000, time.Now())
	// The artifact of a challenge that is not solved is not touched.
	writeArtifact(t, b, dir, "art_open", "other", 5000, old)

	// minFree above what any disk has: the disk is "nearly full". Two of the
	// latest of the challenge stay.
	emptied, freed, err := app.trimArtifacts(ctx, 1<<62, 2, 200)
	if emptied != 3 || freed != 3*(5000-int64(len(trimNote))) || err != nil {
		t.Fatalf("the three oldest artifacts nothing rests on are emptied, and what they held is what was freed: %d emptied, %d freed, %v", emptied, freed, err)
	}
	if body, err := os.ReadFile(freedPath); err != nil || string(body) != trimNote {
		t.Fatalf("the file of the emptied artifact holds the one line: %q, %v", body, err)
	}
	for _, kept := range []string{"art_proof", "art_open", "art_fresh", "art_e"} {
		if body, err := os.ReadFile(filepath.Join(dir, kept+".log")); err != nil || len(body) != 5000 {
			t.Fatalf("%s is as it was: %d bytes, %v", kept, len(body), err)
		}
	}
	// The board still names the emptied artifact, with its path.
	if art, err := b.GetArtifact(ctx, "art_a"); err != nil || art.FilePath != freedPath {
		t.Fatalf("the board keeps the row of the emptied artifact: %+v %v", art, err)
	}

	// A second pass finds nothing more to empty.
	if emptied, _, err := app.trimArtifacts(ctx, 1<<62, 2, 200); err != nil || emptied != 0 {
		t.Fatalf("a second pass empties nothing more: %d emptied, %v", emptied, err)
	}
}

// The pass stops at the number of artifacts it was told to empty at the
// most, so that one tick does not spend all its time on the disk.
func TestAPassStopsAtItsBatch(t *testing.T) {
	app, b, dir := trimEngine(t, 0)
	ctx := context.Background()
	if err := b.UpsertChallenge(ctx, board.Challenge{ID: "c", Title: "c", BasePoints: 100}); err != nil {
		t.Fatal(err)
	}
	if err := b.SetStatus(ctx, "c", board.StatusSolved); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-3 * time.Hour)
	for i := 0; i < 9; i++ {
		writeArtifact(t, b, dir, "art_"+string(rune('a'+i)), "c", 5000, old.Add(time.Duration(i)*time.Second))
	}
	emptied, _, err := app.trimArtifacts(ctx, 1<<62, 0, 4)
	if err != nil || emptied != 4 {
		t.Fatalf("a pass empties at most the number it was told: %d emptied, %v", emptied, err)
	}
	if emptied, _, err := app.trimArtifacts(ctx, 1<<62, 0, 4); err != nil || emptied != 4 {
		t.Fatalf("the next pass goes on where the last one stopped: %d emptied, %v", emptied, err)
	}
	if emptied, _, err := app.trimArtifacts(ctx, 1<<62, 0, 4); err != nil || emptied != 1 {
		t.Fatalf("and the last one is emptied by the third pass: %d emptied, %v", emptied, err)
	}
}

// An artifact whose file is gone already is passed over: the pass goes on
// with the next one and does not fail.
func TestAnArtifactWhoseFileIsGoneIsPassedOver(t *testing.T) {
	app, b, dir := trimEngine(t, 0)
	ctx := context.Background()
	if err := b.UpsertChallenge(ctx, board.Challenge{ID: "c", Title: "c", BasePoints: 100}); err != nil {
		t.Fatal(err)
	}
	if err := b.SetStatus(ctx, "c", board.StatusSolved); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-3 * time.Hour)
	gone := writeArtifact(t, b, dir, "art_gone", "c", 5000, old)
	if err := os.Remove(gone); err != nil {
		t.Fatal(err)
	}
	writeArtifact(t, b, dir, "art_next", "c", 5000, old.Add(time.Second))

	emptied, freed, err := app.trimArtifacts(ctx, 1<<62, 0, 200)
	if err != nil || emptied != 1 || freed != 5000-int64(len(trimNote)) {
		t.Fatalf("the artifact that is gone is passed over and the next one is emptied: %d emptied, %d freed, %v", emptied, freed, err)
	}
}

// The disk is looked at from a tick, at most once a minute and not at all
// when the setting says zero.
func TestTheDiskIsLookedAtOnceAMinuteAndNotWhenSwitchedOff(t *testing.T) {
	app, _, _ := trimEngine(t, 0)
	// The run started now, as Run would have noted.
	now := time.Now()
	app.lastTrim = now
	if app.trimDue(now) {
		t.Fatal("the disk is not looked at on the first tick: the run just started")
	}
	if app.trimDue(now.Add(30 * time.Second)) {
		t.Fatal("the disk is not looked at twice in a minute")
	}
	if !app.trimDue(now.Add(2 * time.Minute)) {
		t.Fatal("the disk is looked at a minute later")
	}
	if app.trimDue(now.Add(2*time.Minute + 10*time.Second)) {
		t.Fatal("and not again within the minute after that")
	}
	// The setting is zero: the watch does nothing and the timer does not move.
	app.cfg.DiskMinFreeMB = 0
	before := app.lastTrim
	app.watchTheDisk(context.Background(), now.Add(10*time.Minute))
	app.mu.Lock()
	after := app.lastTrim
	app.mu.Unlock()
	if !before.Equal(after) {
		t.Fatal("with the check switched off the disk is not looked at")
	}
}

// The watch empties an artifact through the tick's path, with the setting
// of the YAML: megabytes.
func TestTheWatchEmptiesThroughTheTicksPath(t *testing.T) {
	app, b, dir := trimEngine(t, 1<<20) // a million MiB: no disk has that room
	ctx := context.Background()
	if err := b.UpsertChallenge(ctx, board.Challenge{ID: "c", Title: "c", BasePoints: 100}); err != nil {
		t.Fatal(err)
	}
	if err := b.SetStatus(ctx, "c", board.StatusSolved); err != nil {
		t.Fatal(err)
	}
	// Forty-five old artifacts: the watch keeps the latest forty, so the
	// five oldest are emptied.
	old := time.Now().Add(-3 * time.Hour)
	for i := 0; i < 45; i++ {
		writeArtifact(t, b, dir, "art_"+string(rune('a'+i/26))+string(rune('a'+i%26)), "c", 5000, old.Add(time.Duration(i)*time.Second))
	}
	app.lastTrim = time.Now().Add(-2 * time.Minute)
	app.watchTheDisk(ctx, time.Now())
	for _, emptied := range []string{"art_aa", "art_ab", "art_ac", "art_ad", "art_ae"} {
		if body, err := os.ReadFile(filepath.Join(dir, emptied+".log")); err != nil || string(body) != trimNote {
			t.Fatalf("%s was not emptied by the watch: %d bytes, %v", emptied, len(body), err)
		}
	}
	if body, err := os.ReadFile(filepath.Join(dir, "art_af.log")); err != nil || len(body) != 5000 {
		t.Fatalf("the fortieth of the latest stays as it was: %d bytes, %v", len(body), err)
	}
	if body, err := os.ReadFile(filepath.Join(dir, "art_bb.log")); err != nil || len(body) != 5000 {
		t.Fatalf("the latest one stays as it was: %d bytes, %v", len(body), err)
	}
}
