package evolution

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/llsforset/blacklance/internal/board"
)

func TestDynamicYearWordlistAndSiblingReuse(t *testing.T) {
	wl := GenerateContextualWordlist([]string{"Ftp", "aliyun"}, []int{2026, 2027})
	if !slices.Contains(wl, "Ftp@2026") || !slices.Contains(wl, "aliyun@2027") {
		t.Fatalf("expected dynamic year passwords like Ftp@2026, got sample: %v", wl[:min(10, len(wl))])
	}

	ctx := context.Background()
	b, err := board.Open(filepath.Join(t.TempDir(), "lance.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer b.Close()
	if err := b.SaveCampaignMemory(ctx, board.CampaignMemory{
		ID: "mem-s1", Track: board.TrackWeb, FamilyTag: "gateway-debug",
		Fingerprint: "demo-gateway 2.4.50 actuator", WinningChain: "inspect /actuator/env -> extract token",
	}); err != nil {
		t.Fatalf("save: %v", err)
	}
	mem, err := FindSiblingPlaybook(ctx, b, "demo-gateway actuator")
	if err != nil || mem == nil || mem.FamilyTag != "gateway-debug" {
		t.Fatalf("expected sibling memory match, got %+v err=%v", mem, err)
	}
}

// The memory used to be the first 1500 bytes of the compact board, which is the
// challenge description. What carries over is how the challenge was solved.
func TestDistillSolvedKeepsTheSolvePath(t *testing.T) {
	ctx := context.Background()
	b, err := board.Open(filepath.Join(t.TempDir(), "lance.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer b.Close()
	desc := strings.Repeat("这是题面描述，占位。", 300)
	_ = b.UpsertChallenge(ctx, board.Challenge{
		ID: "c01", Title: "easy sqli", Description: desc,
		TargetEndpoints: []string{"http://10.0.1.5:8080"}, Track: board.TrackWeb, Difficulty: board.DiffEasy, Status: board.StatusSolved, BasePoints: 100,
	})
	_, _ = b.AddFact(ctx, board.Fact{
		ChallengeID: "c01", Kind: "vuln", Title: "SQLi on /login id param",
		Summary: "union select reads /flag", EvidenceArtifactID: "art_x", CreatorOperator: "blitz-1",
	})
	_, _ = b.RecordDeadEnd(ctx, board.DeadEnd{ChallengeID: "c01", Fingerprint: "web:xss:/x", Reason: "no reflection", CreatorOperator: "blitz-1"})
	_ = b.MarkSolved(ctx, "c01", "flag{probe_real_flag}")
	if err := DistillSolved(ctx, b, "c01"); err != nil {
		t.Fatalf("DistillSolved: %v", err)
	}
	var wc, pitfalls string
	_ = b.DB().QueryRow(`SELECT winning_chain, pitfalls FROM campaign_memory`).Scan(&wc, &pitfalls)
	if !strings.Contains(wc, "SQLi on /login") || strings.Contains(wc, "题面描述") {
		t.Fatalf("winning chain must carry the solve facts, not the description:\n%s", wc)
	}
	if !strings.Contains(pitfalls, "web:xss:/x") {
		t.Fatalf("pitfalls must list the dead ends: %q", pitfalls)
	}
	if utf8.ValidString(wc) == false {
		t.Fatalf("winning chain was cut inside a multi-byte rune")
	}
}

func TestChallengeEntitiesSkipURLsAndStopWords(t *testing.T) {
	got := ChallengeEntities("Easy SQLi -- the http://web01.target.corp:8080/ 2026", []string{"http://web01.target.corp:8080/", "http://127.0.0.1:9000/", "nc://10.0.1.5:4444"})
	want := []string{"web01", "Easy", "SQLi"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("entities = %v, want %v", got, want)
	}
	wl := WordlistForChallenge("Ftp Portal", nil, []int{2026})
	if !slices.Contains(wl, "Ftp@2026") || !slices.Contains(wl, "Portal2026") {
		t.Fatalf("wordlist should be built from the title words: %v", wl)
	}
}
