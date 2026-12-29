package board

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// An artifact of a solved challenge may be emptied once the disk is nearly
// full, unless something on the board still rests on it: the proof of a flag
// that was sent, the evidence of a fact or of a lead. (A dead end names no
// artifact: its table has no column for one, so no rule is needed for it.)
// The recent ones of a challenge are kept as well, and any written a short
// while ago.
func TestAnArtifactNothingRestsOnIsListedAndTheOthersAreKept(t *testing.T) {
	ctx := context.Background()
	b, err := Open(filepath.Join(t.TempDir(), "lance.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = b.Close() })
	for _, id := range []string{"solved", "open"} {
		if err := b.UpsertChallenge(ctx, Challenge{ID: id, Title: id, BasePoints: 100}); err != nil {
			t.Fatal(err)
		}
	}
	if err := b.SetStatus(ctx, "solved", StatusSolved); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-3 * time.Hour)
	add := func(id, ch string, at time.Time) {
		t.Helper()
		if _, err := b.AddArtifact(ctx, Artifact{ID: id, ChallengeID: ch, Kind: "tool", FilePath: "/x/" + id + ".log", SizeBytes: 10, CreatedAt: at}); err != nil {
			t.Fatal(err)
		}
	}
	add("art_free1", "solved", old)
	add("art_free2", "solved", old.Add(time.Second))
	add("art_proof", "solved", old.Add(2*time.Second))
	add("art_evidence", "solved", old.Add(3*time.Second))
	add("art_signal", "solved", old.Add(4*time.Second))
	add("art_recent", "solved", time.Now())
	add("art_open", "open", old)
	if _, err := b.DB().ExecContext(ctx, `INSERT INTO flag_ledger (flag_value, challenge_id, artifact_id, status, attempts, created_at, updated_at) VALUES (?, ?, ?, ?, 0, 1, 1)`,
		"flag{kept}", "solved", "art_proof", "accepted"); err != nil {
		t.Fatal(err)
	}
	if _, err := b.AddFact(ctx, Fact{ID: "fact_1", ChallengeID: "solved", Kind: "service", Title: "a service", EvidenceArtifactID: "art_evidence"}); err != nil {
		t.Fatal(err)
	}
	if _, err := b.EmitSignal(ctx, Signal{ID: "sig_1", ChallengeID: "solved", Kind: "vuln_lead", Title: "a lead", EvidenceArtifactID: "art_signal", CreatorOperator: "op_1"}); err != nil {
		t.Fatal(err)
	}

	// The solved challenge has six artifacts; with three of the latest kept,
	// the three oldest are old enough and recent enough to be listed, and
	// one of them is the proof of a flag.
	got, err := b.TrimmableArtifacts(ctx, 3, time.Now().Add(-time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	ids := make([]string, 0, len(got))
	for _, a := range got {
		ids = append(ids, a.ID)
	}
	// Oldest first, so that what is emptied first is what was written first.
	if len(ids) != 2 || ids[0] != "art_free1" || ids[1] != "art_free2" {
		t.Fatalf("only the two old artifacts nothing rests on are listed, oldest first: %v", ids)
	}

	// With none of the latest kept, the artifact of the open challenge, the
	// one written a moment ago and the ones something rests on are still kept.
	got, err = b.TrimmableArtifacts(ctx, 0, time.Now().Add(-time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range got {
		if a.ID == "art_open" || a.ID == "art_proof" || a.ID == "art_evidence" || a.ID == "art_signal" || a.ID == "art_recent" {
			t.Fatalf("%s is kept whatever the number of recent ones is: %+v", a.ID, got)
		}
	}
}

// keepRecent is how many of the latest artifacts of a challenge stay, counted
// over every artifact of the challenge and not only over those nothing rests
// on.
func TestTheLatestArtifactsOfAChallengeStayWhateverKeepRecentSays(t *testing.T) {
	ctx := context.Background()
	b, err := Open(filepath.Join(t.TempDir(), "lance.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = b.Close() })
	if err := b.UpsertChallenge(ctx, Challenge{ID: "c", Title: "c", BasePoints: 100}); err != nil {
		t.Fatal(err)
	}
	if err := b.SetStatus(ctx, "c", StatusSolved); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-3 * time.Hour)
	for i := 0; i < 5; i++ {
		id := "art_" + string(rune('a'+i))
		if _, err := b.AddArtifact(ctx, Artifact{ID: id, ChallengeID: "c", Kind: "tool", FilePath: "/x/" + id + ".log", SizeBytes: 10, CreatedAt: old.Add(time.Duration(i) * time.Second)}); err != nil {
			t.Fatal(err)
		}
	}
	// The middle one is the proof of a flag: it is kept on that ground, and
	// still counts as one of the latest for the ones before it.
	if _, err := b.DB().ExecContext(ctx, `INSERT INTO flag_ledger (flag_value, challenge_id, artifact_id, status, attempts, created_at, updated_at) VALUES (?, ?, ?, ?, 0, 1, 1)`,
		"flag{x}", "c", "art_c", "accepted"); err != nil {
		t.Fatal(err)
	}
	got, err := b.TrimmableArtifacts(ctx, 2, time.Now().Add(-time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	ids := make([]string, 0, len(got))
	for _, a := range got {
		ids = append(ids, a.ID)
	}
	// a and b have three newer ones after them; c is the proof; d and e are
	// the two latest.
	if strings.Join(ids, " ") != "art_a art_b" {
		t.Fatalf("with two of the latest kept, the two oldest that nothing rests on are listed: %v", ids)
	}
	got, err = b.TrimmableArtifacts(ctx, 0, time.Now().Add(-time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	ids = ids[:0]
	for _, a := range got {
		ids = append(ids, a.ID)
	}
	// With none of the latest kept, every artifact nothing rests on is
	// listed; the proof of the flag is kept on its own ground.
	if strings.Join(ids, " ") != "art_a art_b art_d art_e" {
		t.Fatalf("with none of the latest kept, the four that nothing rests on are listed: %v", ids)
	}
}
