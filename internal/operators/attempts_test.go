package operators

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/llsforset/blacklance/internal/arena"
	"github.com/llsforset/blacklance/internal/board"
	"github.com/llsforset/blacklance/internal/commander"
	"github.com/llsforset/blacklance/internal/validator"
)

// Every time a operator is sent at a lead it is written down, and when the operator
// ends the same row says how it went. A lead that was tried three times and
// never worked is then known for what it is, and the way that failed on it is
// not sent again.

// leadFixture is a runner whose model answers every call with one report,
// built from the lead the board holds.
type leadFixture struct {
	sr  *SquadRunner
	b   *board.Board
	ch  board.Challenge
	sig string
}

// newLeadFixture wires a runner on a board with one open lead. The model's
// report is what report returns for the lead's id.
func newLeadFixture(t *testing.T, report func(lead string) string) *leadFixture {
	t.Helper()
	var mu sync.Mutex
	lead := ""
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(new(json.RawMessage))
		mu.Lock()
		text := report(lead)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(reply{
			Choices: []replyChoice{{Finish: "stop", Msg: replyMsg{Role: "assistant", Content: text}}},
			Usage:   replyUsage{P: 10, C: 5},
		})
	}))
	t.Cleanup(model.Close)
	sr, b, ch := roomRunner(t, model.URL)
	// A runner built without a validator cannot take a flag from a operator at all.
	// The range behind this one refuses everything, so a flag in a report is
	// never accepted and no operator solves the challenge by accident.
	sr.validator = validator.New(b, arena.NewFlagLedger(b, refusingRange{}))
	ctx := context.Background()
	art, err := b.AddArtifact(ctx, board.Artifact{ChallengeID: "c1", Kind: "command_output", FilePath: t.TempDir() + "/a.log", SHA256: "00", SizeBytes: 1})
	if err != nil {
		t.Fatal(err)
	}
	sig, err := b.EmitSignal(ctx, board.Signal{ChallengeID: "c1", Kind: board.SigVulnLead, Title: "sqli in the login form", PriorityBase: 3, CreatorOperator: "scout", EvidenceArtifactID: art})
	if err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	lead = sig
	mu.Unlock()
	return &leadFixture{sr: sr, b: b, ch: ch, sig: sig}
}

// send sends operators at the lead, as many as n says, one after the other, and
// waits for each to end.
func (f *leadFixture) send(t *testing.T, n int) {
	t.Helper()
	for i := 0; i < n; i++ {
		if err := f.sr.SpawnForStage(context.Background(), f.ch, commander.StageDecision{Action: commander.ActionSquad, Tier: "fast"}); err != nil {
			t.Fatal(err)
		}
		idle, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		err := f.sr.WaitIdle(idle)
		cancel()
		if err != nil {
			t.Fatalf("operator %d did not end: %v", i, err)
		}
	}
}

// A operator that reports a dead end on its lead closes its attempt as failed,
// and what it said of why stays on the attempt.
func TestAOperatorThatReportsADeadEndOnItsLeadClosesItsAttemptAsFailed(t *testing.T) {
	f := newLeadFixture(t, func(lead string) string {
		return `{"facts":[],"signals":[],"dead_ends":[{"fingerprint":"sqli-union-on-login","reason":"WAF blocks the closing comment","based_on":["` + lead + `"]}],"flags":[]}`
	})
	f.send(t, 1)
	attempts, err := f.b.AttemptsOf(context.Background(), f.sig)
	if err != nil || len(attempts) != 1 {
		t.Fatalf("one operator, one attempt: %+v, %v", attempts, err)
	}
	a := attempts[0]
	if a.Outcome != board.OutcomeFailed || !strings.Contains(a.Note, "WAF blocks the closing comment") || a.OperatorID == "" || a.EndedAt.IsZero() {
		t.Fatalf("the attempt says it failed and why: %+v", a)
	}
}
