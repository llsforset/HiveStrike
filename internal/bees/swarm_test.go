package bees

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/llsforset/HiveStrike/internal/arena"
	"github.com/llsforset/HiveStrike/internal/board"
	"github.com/llsforset/HiveStrike/internal/validator"
)

type dummyArena struct{ accepted string }

func (a *dummyArena) ListChallenges(context.Context) ([]board.Challenge, error) { return nil, nil }
func (a *dummyArena) SubmitFlag(_ context.Context, _, f string) (bool, string, error) {
	a.accepted = f
	return true, "ok", nil
}
func (a *dummyArena) UnlockHint(context.Context, string) (string, error) { return "", nil }
func (a *dummyArena) PollOperatorMessages(context.Context) ([]arena.OperatorMessage, error) {
	return nil, nil
}

func TestRoleSelectionAndProtocolWriteback(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	b, err := board.Open(filepath.Join(tmp, "hive.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer b.Close()
	ch := board.Challenge{ID: "c01", Title: "FullChain", Track: board.TrackFullChain}
	if err := b.UpsertChallenge(ctx, ch); err != nil {
		t.Fatalf("upsert: %v", err)
	}

	if r := SelectRoleForSignal(ch, board.Signal{Kind: board.SigCredential}); r != RolePivot {
		t.Fatalf("Credential signal must wake RolePivot, got %s", r)
	}
	if r := SelectRoleForSignal(ch, board.Signal{Kind: board.SigBinarySample}); r != RoleNeuroSym {
		t.Fatalf("BinarySample signal must wake RoleNeuroSym, got %s", r)
	}
	if r := SelectRoleForSignal(ch, board.Signal{Kind: board.SigAIAgentTarget}); r != RolePsychRedTeam {
		t.Fatalf("AIAgentTarget signal must wake RolePsychRedTeam, got %s", r)
	}

	logPath := filepath.Join(tmp, "proof.log")
	if err := os.WriteFile(logPath, []byte("flag{swarm_emerged_999}"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	artID, err := b.AddArtifact(ctx, board.Artifact{ChallengeID: "c01", Kind: "command_output", FilePath: logPath, SHA256: "s", SizeBytes: 23})
	if err != nil {
		t.Fatalf("artifact: %v", err)
	}

	da := &dummyArena{}
	val := validator.New(b, arena.NewFlagLedger(b, da))
	payload := `{
		"track": "full_chain",
		"difficulty": "medium",
		"facts": [{"kind":"cred","title":"SSH cred","summary":"admin:P@ss2026","artifact_id":"` + artID + `"}],
		"signals": [{"kind":"credential","title":"Pivot internal SSH","payload":{"host":"10.0.2.9"},"pheromone":5.0,"artifact_id":"` + artID + `"}],
		"dead_ends": [{"fingerprint":"web:sqli:/health","reason":"static 200 ok"}],
		"flags": [{"flag":"flag{swarm_emerged_999}","artifact_id":"` + artID + `"}]
	}`
	solved, err := ApplyBeeOutput(ctx, b, val, ch, "blitz-1", payload, time.Now())
	if err != nil || !solved || da.accepted != "flag{swarm_emerged_999}" {
		t.Fatalf("ApplyBeeOutput failed: solved=%v accepted=%q err=%v", solved, da.accepted, err)
	}
	deads, _ := b.ListDeadEnds(ctx, "c01")
	if len(deads) != 1 {
		t.Fatalf("expected DeadEnd recorded, got %+v", deads)
	}
	got, err := b.GetChallenge(ctx, "c01")
	if err != nil || got.Status != board.StatusSolved {
		t.Fatalf("expected solved status, got %+v err=%v", got, err)
	}
}

func TestDeadEndSwitchSkipsWrite(t *testing.T) {
	ctx := context.Background()
	b, err := board.Open(filepath.Join(t.TempDir(), "hive.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer b.Close()
	ch := board.Challenge{ID: "c03", Title: "t", Track: board.TrackWeb, Status: board.StatusSwarm}
	if err := b.UpsertChallenge(ctx, ch); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	payload := `{"dead_ends":[{"fingerprint":"web:xss:/x","reason":"no reflection"}]}`
	applyBeeOutput(ctx, b, nil, ch, "bee", payload, time.Now(), false, true, nil)
	deads, _ := b.ListDeadEnds(ctx, "c03")
	if len(deads) != 0 {
		t.Fatalf("dead ends should stay empty when the switch is off: %+v", deads)
	}
}

// Real models wrap the report in a code fence or in a sentence, and some write
// another pair of braces after it. The report must still be found, and a text
// that is not a report must still not pass for one.
func TestFinalReportIsFoundInWhatAModelActuallyWrites(t *testing.T) {
	report := `{"track":"web","difficulty":"easy","facts":[],"signals":[],"dead_ends":[],"flags":[]}`
	for _, tc := range []struct {
		name string
		text string
		want string
	}{
		{"bare", report, report},
		{"code fence", "```json\n" + report + "\n```", report},
		{"sentence before", "Here is my report:\n" + report, report},
		{"braces after it", report + "\nI could not find the flag {it may be in /admin}.", report},
		{"braces in a string", `{"facts":[{"kind":"loot","title":"a {b} c","summary":"}","artifact_id":"art_1"}],"signals":[],"dead_ends":[],"flags":[]}`, `{"facts":[{"kind":"loot","title":"a {b} c","summary":"}","artifact_id":"art_1"}],"signals":[],"dead_ends":[],"flags":[]}`},
		{"two objects, the last one", `{"track":"web"}` + "\n" + report, report},
	} {
		if got := extractJSON(tc.text); got != tc.want {
			t.Errorf("%s: extractJSON=\n%s\nwant\n%s", tc.name, got, tc.want)
		}
		if !LooksLikeFinalJSON(tc.text) {
			t.Errorf("%s: must pass for a final answer", tc.name)
		}
	}
	// A wall of unmatched braces is not a report. Nothing in it closes, so the
	// walk is bounded instead of starting over at every brace.
	started := time.Now()
	noise := strings.Repeat("{ \"x\": ", 40000) + "}"
	if extractJSON(noise) != "" || LooksLikeFinalJSON(noise) {
		t.Error("unmatched braces must not pass for a report")
	}
	if time.Since(started) > 2*time.Second {
		t.Fatalf("a wall of braces took %s to reject", time.Since(started))
	}
	for _, text := range []string{
		"Let me run one more command first.",
		"{\"facts\": [],,}",
		"the format is {\"track\": ...} but here is no report",
		"[1,2,3]",
	} {
		if LooksLikeFinalJSON(text) {
			t.Errorf("%q must not pass for a final answer", text)
		}
	}
}

// A report that says what a record grew out of leaves links behind. The bee
// writes the ids; one that is not a record of this challenge is dropped and
// the rest of the report is kept.
func TestReportLinksItsRecordsToWhatTheyGrewOutOf(t *testing.T) {
	ctx := context.Background()
	b, err := board.Open(filepath.Join(t.TempDir(), "hive.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer b.Close()
	ch := board.Challenge{ID: "c09", Title: "t", Track: board.TrackWeb, Status: board.StatusSwarm}
	if err := b.UpsertChallenge(ctx, ch); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	artID, err := b.AddArtifact(ctx, board.Artifact{ChallengeID: "c09", Kind: "command_output", FilePath: filepath.Join(t.TempDir(), "a.log"), SHA256: "s", SizeBytes: 1})
	if err != nil {
		t.Fatalf("artifact: %v", err)
	}
	base, err := b.AddFact(ctx, board.Fact{ChallengeID: "c09", Kind: "endpoint", Title: "/login", Summary: "form", EvidenceArtifactID: artID, CreatorBee: "scout-1"})
	if err != nil {
		t.Fatalf("fact: %v", err)
	}
	report := `{
		"facts": [{"kind":"vuln","title":"SQL injection in /login","summary":"the username is concatenated","artifact_id":"` + artID + `","based_on":["` + base + `","fact_made_up","not_an_id"]}],
		"signals": [{"kind":"vuln_lead","title":"boolean blind SQLi","payload":{},"pheromone":4.0,"artifact_id":"` + artID + `","based_on":["` + base + `"]}],
		"dead_ends": [{"fingerprint":"web:xss:/login","reason":"no reflection","based_on":["` + base + `"]}],
		"flags": []
	}`
	applyBeeOutput(ctx, b, nil, ch, "exploit-1", report, time.Now(), true, true, nil)

	links, err := b.ListLinks(ctx, "c09")
	if err != nil {
		t.Fatalf("links: %v", err)
	}
	// Three records were written, and each one is linked to the fact it grew
	// out of. The invented ids left nothing behind.
	byKind := map[string]int{}
	for _, l := range links {
		if l.Kind != board.LinkBasedOn || l.SrcKind != board.RecFact || l.SrcID != base {
			t.Fatalf("only links to the record the bee named are expected: %+v", l)
		}
		byKind[l.DstKind]++
	}
	if byKind[board.RecFact] != 1 || byKind[board.RecSignal] != 1 || byKind[board.RecDead] != 1 || len(links) != 3 {
		t.Fatalf("one link per record of the report: %+v", byKind)
	}
	// A record of another challenge is refused the same way.
	if _, err := b.AddFact(ctx, board.Fact{ChallengeID: "c09", Kind: "service", Title: "x", Summary: "y", EvidenceArtifactID: artID, CreatorBee: "b"}); err != nil {
		t.Fatal(err)
	}
	view, err := b.RenderCompactBoard(ctx, "c09", time.Now())
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	for _, want := range []string{"fact " + base + " --(based_on)--> signal ", "fact " + base + " --(based_on)--> dead_end "} {
		if !strings.Contains(view, want) {
			t.Errorf("the board should tell the next bee what grew out of what, wanting %q in:\n%s", want, view)
		}
	}
}
