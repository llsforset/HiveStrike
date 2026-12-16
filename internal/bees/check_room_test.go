package bees

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/llsforset/HiveStrike/internal/board"
	"github.com/llsforset/HiveStrike/internal/llm"
	"github.com/llsforset/HiveStrike/internal/queen"
)

// A check of a conclusion is spoken in the room, not only written on the
// board.
//
// A bee sent to check a conclusion of another bee says what it found in its
// report, as a verification that rests on the conclusion. The board then knows
// whether the conclusion stands. The room knew nothing of it: a refutation was
// one fact more on the board, and the bee whose conclusion was refuted, and
// the others that went by it, were never told in the place they read.
//
// So when a check comes back, the engine says it in the room under the name
// of the bee that checked: what was checked, whether it stands, and why.

var (
	// The mission of a check names the conclusion and the artifact that holds
	// its evidence: "The conclusion fact_..., by bee_a: ..." and "the artifact
	// art_...".
	reMissionClaim = regexp.MustCompile(`The conclusion (fact_[0-9a-f]+), by `)
	reMissionArt   = regexp.MustCompile(`the artifact (art_[0-9a-f]+)`)
)

// checkModel is a model that answers every request with the final report of a
// check of the conclusion its mission names.
type checkModel struct {
	title, summary string
}

func (m *checkModel) server() *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Messages []llm.Message }
		_ = json.NewDecoder(r.Body).Decode(&req)
		mission := texts(req.Messages)
		claim, art := "", ""
		if i := reMissionClaim.FindStringSubmatch(mission); len(i) == 2 {
			claim = i[1]
		}
		if i := reMissionArt.FindStringSubmatch(mission); len(i) == 2 {
			art = i[1]
		}
		report, _ := json.Marshal(map[string]any{
			"facts": []any{map[string]any{"kind": "verification", "title": m.title, "summary": m.summary,
				"artifact_id": art, "based_on": []string{claim}}},
		})
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{"message": map[string]any{"role": "assistant", "content": string(report)}, "finish_reason": "stop"}},
			"usage":   map[string]int{"prompt_tokens": 10, "completion_tokens": 5},
		})
	}))
}

// checkedConclusion puts a conclusion on the board of the challenge, resting
// on an artifact, and sends one bee to check it. It returns the id of the
// conclusion and of the bee that checked it.
func checkedConclusion(t *testing.T, sr *SwarmRunner, b *board.Board, ch board.Challenge) (claim, bee string) {
	t.Helper()
	ctx := context.Background()
	art, err := b.AddArtifact(ctx, board.Artifact{ChallengeID: ch.ID, Kind: "command_output",
		FilePath: t.TempDir() + "/evidence.log", SHA256: "00", SizeBytes: 1})
	if err != nil {
		t.Fatal(err)
	}
	claim, err = b.AddFact(ctx, board.Fact{ChallengeID: ch.ID, Kind: "vuln", Title: "the approval endpoint takes any employee's session",
		Summary: "/api/approve answered 200 with the intern's cookie", EvidenceArtifactID: art, CreatorBee: "bee_a"})
	if err != nil {
		t.Fatal(err)
	}
	line := board.PlanRole{Role: "exploit", Count: 1, Focus: "check a conclusion",
		Goal: "CHECK THE CONCLUSION " + claim + " (the approval endpoint takes any employee's session). Do what the bee did again from its evidence and report whether it holds."}
	plan := &queen.PlanWithRoles{Plan: board.Plan{ID: "plan_1", Challenge: ch.ID, Action: "swarm", Tier: "code", Source: "model", CreatedAt: 1},
		Roles: []board.PlanRole{line}}
	if err := sr.SpawnForStage(ctx, ch, queen.StageDecision{Action: queen.ActionSwarm, Tier: "code", Plan: plan}); err != nil {
		t.Fatal(err)
	}
	runs := waitBees(t, sr, 1)
	return claim, runs[0].ID
}

// linesOf is what one bee wrote in the room of the challenge.
func linesOf(t *testing.T, b *board.Board, bee string) []board.ChatMessage {
	t.Helper()
	msgs, err := b.MessagesOf(context.Background(), "c1", 0)
	if err != nil {
		t.Fatal(err)
	}
	var out []board.ChatMessage
	for _, m := range msgs {
		if m.AuthorBee == bee {
			out = append(out, m)
		}
	}
	return out
}

// A check that refutes a conclusion is said in the room, under the name of
// the bee that checked and with the reason it found: the bee whose conclusion
// it is, and every bee that went by it, reads it there. A check that confirms
// a conclusion is said there too.
func TestACheckOfAConclusionIsSaidInTheRoom(t *testing.T) {
	for _, tc := range []struct {
		name, title, summary string
		wants                []string
		notWant              string
	}{
		{"refuted", checkRefuted + " the intern's cookie is refused",
			"I sent the same request with the intern's cookie and it answered 403, nine times out of ten",
			[]string{"REFUTED", "the intern's cookie is refused", "answered 403"}, "stands"},
		{"holds", checkHolds + " the intern's cookie is accepted",
			"I sent the same request with the intern's cookie and it answered 200",
			[]string{"STANDS", "answered 200"}, "refuted"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := (&checkModel{title: tc.title, summary: tc.summary}).server()
			defer srv.Close()
			sr, b, ch := roomRunner(t, srv.URL)
			claim, bee := checkedConclusion(t, sr, b, ch)
			// What the checking bee said in the room, but its start line: that
			// one is the engine's and says only which conclusion is checked.
			var said []board.ChatMessage
			for _, m := range linesOf(t, b, bee) {
				if !strings.HasPrefix(m.Body, startNotePrefix) {
					said = append(said, m)
				}
			}
			if len(said) != 1 {
				t.Fatalf("the bee that checked the conclusion says %d things in the room besides its start line, it says one:\n%s",
					len(said), roomText(linesOf(t, b, bee)))
			}
			line := said[0].Body
			for _, want := range append([]string{claim, "the approval endpoint takes any employee's session"}, tc.wants...) {
				if !strings.Contains(line, want) {
					t.Fatalf("what the check says in the room does not hold %q:\n%s", want, line)
				}
			}
			if strings.Contains(strings.ToLower(line), tc.notWant) {
				t.Fatalf("what the check says in the room speaks of %q:\n%s", tc.notWant, line)
			}
			if state, err := b.CheckStateOf(context.Background(), ch.ID, claim); err != nil || state == board.CheckNone {
				t.Fatalf("the board says the conclusion stands as %q (%v), it was checked", state, err)
			}
		})
	}
}
