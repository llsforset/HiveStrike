package board

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// How the board says whether a conclusion has been checked and how the check
// came out.
//
// Before, the board knew only that some operator had written a verification of a
// conclusion. It did not know what the verification said, so a conclusion a
// operator refuted went on standing like one another operator confirmed.

// checkOf is a check of the fact claim, written by a operator: a verification of
// kind FactKindVerification whose title starts with title and that rests on
// the claim.
func checkOf(t *testing.T, b *Board, art, claim, operator, title string) string {
	t.Helper()
	ctx := context.Background()
	v, err := b.AddFact(ctx, Fact{ChallengeID: "k1", Kind: FactKindVerification, Title: title, Summary: "what I did and saw",
		EvidenceArtifactID: art, CreatorOperator: operator})
	if err != nil {
		t.Fatalf("verification: %v", err)
	}
	if _, err := b.AddLink(ctx, Link{SrcKind: RecFact, SrcID: claim, DstKind: RecFact, DstID: v, Kind: LinkBasedOn, ChallengeID: "k1"}); err != nil {
		t.Fatalf("link the verification to what it checks: %v", err)
	}
	return v
}

// A conclusion is unchecked, confirmed or refuted by what the checks of it
// say, and a refutation outweighs a confirmation. A check by the operator that
// wrote the conclusion is no check, and a verification that says neither
// HOLDS nor REFUTED is a check whose finding cannot be read.
func TestTheBoardSaysHowAConclusionWasChecked(t *testing.T) {
	b, _, _ := openKnowledgeBoard(t)
	ctx := context.Background()
	art, err := b.AddArtifact(ctx, Artifact{ChallengeID: "k1", Kind: "command_output", FilePath: filepath.Join(t.TempDir(), "e.log"), SHA256: "00", SizeBytes: 1})
	if err != nil {
		t.Fatal(err)
	}
	claim := func(title string) string {
		id, err := b.AddFact(ctx, Fact{ChallengeID: "k1", Kind: "vuln", Title: title, Summary: "s", EvidenceArtifactID: art, CreatorOperator: "op_a"})
		if err != nil {
			t.Fatalf("claim: %v", err)
		}
		return id
	}
	plain := claim("the login form cannot be injected")
	holds := claim("the approval endpoint takes any employee's session")
	refuted := claim("the flag is in /flag.txt")
	both := claim("the upload takes a jar")
	odd := claim("a vendor account guards the console")
	self := claim("the proxy stamps an edge token on what it fetches")

	checkOf(t, b, art, holds, "op_b", CheckHolds+" the intern's cookie is accepted nine times out of ten")
	checkOf(t, b, art, refuted, "op_c", CheckRefuted+" /flag.txt answers that there is no such file")
	// Confirmed by one operator and refuted by another.
	checkOf(t, b, art, both, "op_b", CheckHolds+" a jar is uploaded and kept")
	checkOf(t, b, art, both, "op_c", CheckRefuted+" the jar is never run")
	// A verification that says neither, in the words a model might write.
	checkOf(t, b, art, odd, "op_b", "I tried it and it seems right")
	// The operator that wrote the conclusion writes its own verification.
	checkOf(t, b, art, self, "op_a", CheckHolds+" I checked my own work")

	states, err := b.ChecksOf(ctx, "k1", []string{plain, holds, refuted, both, odd, self, "fact_made_up"})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]CheckState{
		plain: CheckNone, holds: CheckHoldsState, refuted: CheckRefutedState,
		both: CheckRefutedState, odd: CheckUnknownState, self: CheckNone,
	}
	for id, w := range want {
		if states[id] != w {
			t.Fatalf("%s stands as %q, it should stand as %q. All: %v", id, states[id], w, states)
		}
	}
	if states["fact_made_up"] != CheckNone {
		t.Fatalf("an id that is not on the board stands as unchecked: %v", states)
	}

	// The title is read past what a model puts in front of the word.
	for _, title := range []string{`"HOLDS" it holds`, "*HOLDS:* it holds", "holds: it holds"} {
		x := claim("a conclusion checked under an odd title " + title)
		checkOf(t, b, art, x, "op_b", title)
		if s, err := b.CheckStateOf(ctx, "k1", x); err != nil || s != CheckHoldsState {
			t.Fatalf("a check titled %q says the conclusion holds; the board says %q (%v)", title, s, err)
		}
	}
	if s, _ := b.CheckStateOf(ctx, "k1", plain); s != CheckNone {
		t.Fatalf("a conclusion nobody checked is unchecked: %q", s)
	}
}

// One fact is read back by its id, with what a check needs: its title, its
// summary, who wrote it and the artifact that holds its evidence. A fact of
// another challenge, or one that is not on the board, is not found.
func TestAFactIsReadBackById(t *testing.T) {
	b, other, ids := openKnowledgeBoard(t)
	ctx := context.Background()
	f, err := b.FactOf(ctx, "k1", ids[0])
	if err != nil || f == nil || f.ID != ids[0] || f.Title != "nginx 1.25" || f.EvidenceArtifactID == "" || f.CreatorOperator != "op_a" || f.ChallengeID != "k1" {
		t.Fatalf("the fact is read back whole: %v %+v", err, f)
	}
	if f, err := b.FactOf(ctx, "k1", other); err != nil || f != nil {
		t.Fatalf("a fact of another challenge is not found under this one: %v %+v", err, f)
	}
	if f, err := b.FactOf(ctx, "k1", "fact_made_up"); err != nil || f != nil {
		t.Fatalf("a fact that is not on the board is not found, and is no error: %v %+v", err, f)
	}
}

// The compact board says of every fact whether another operator checked it and how
// the check came out. Before, every fact stood in one list under the title
// CONFIRMED FACTS, so a refuted conclusion read as solid as one that another
// operator confirmed.
func TestTheCompactBoardMarksHowAConclusionWasChecked(t *testing.T) {
	b, _, _ := openKnowledgeBoard(t)
	ctx := context.Background()
	art, err := b.AddArtifact(ctx, Artifact{ChallengeID: "k1", Kind: "command_output", FilePath: filepath.Join(t.TempDir(), "e.log"), SHA256: "00", SizeBytes: 1})
	if err != nil {
		t.Fatal(err)
	}
	claim := func(title string) string {
		id, err := b.AddFact(ctx, Fact{ChallengeID: "k1", Kind: "vuln", Title: title, Summary: "s", EvidenceArtifactID: art, CreatorOperator: "op_a"})
		if err != nil {
			t.Fatalf("claim: %v", err)
		}
		return id
	}
	plain := claim("the login form cannot be injected")
	holds := claim("the approval endpoint takes any employee's session")
	refuted := claim("the flag is in /flag.txt")
	checkOf(t, b, art, holds, "op_b", CheckHolds+" the intern's cookie is accepted nine times out of ten")
	checkOf(t, b, art, refuted, "op_c", CheckRefuted+" /flag.txt answers that there is no such file")

	view, err := b.RenderCompactBoard(ctx, "k1", time.Now())
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	// The section says that a fact counts as it is; a fact nobody checked is
	// marked so, and so is one that was confirmed and one that was refuted.
	plainLine := lineOf(view, plain)
	holdsLine := lineOf(view, holds)
	refutedLine := lineOf(view, refuted)
	if !strings.Contains(plainLine, "unchecked") {
		t.Errorf("a fact nobody checked is marked unchecked:\n%s", plainLine)
	}
	if !strings.Contains(holdsLine, "confirmed") || strings.Contains(holdsLine, "refuted") {
		t.Errorf("a conclusion another operator confirmed is marked confirmed:\n%s", holdsLine)
	}
	if !strings.Contains(refutedLine, "refuted") || strings.Contains(refutedLine, "confirmed") {
		t.Errorf("a conclusion another operator refuted is marked refuted:\n%s", refutedLine)
	}
	if !strings.Contains(view, "do not build on it") {
		t.Errorf("the board says that a refuted conclusion is no basis for work:\n%s", view)
	}
}

// lineOf is the line of a text that names the id.
func lineOf(text, id string) string {
	for _, line := range strings.Split(text, "\n") {
		if strings.Contains(line, id) {
			return line
		}
	}
	return ""
}

// A plan sends operators at leads, and a lead may rest on a conclusion. When
// another operator refutes that conclusion, the lines of the plan that go by the
// lead rest on nothing: the board says which lines those are, so that the
// commander divides the work again instead of sending operators on as before.
func TestTheBoardSaysWhichLinesOfAPlanRestOnAResolvedConclusion(t *testing.T) {
	b, _, _ := openKnowledgeBoard(t)
	ctx := context.Background()
	art, err := b.AddArtifact(ctx, Artifact{ChallengeID: "k1", Kind: "command_output", FilePath: filepath.Join(t.TempDir(), "e.log"), SHA256: "00", SizeBytes: 1})
	if err != nil {
		t.Fatal(err)
	}
	claim, err := b.AddFact(ctx, Fact{ChallengeID: "k1", Kind: "vuln", Title: "the upload takes a jar", Summary: "s", EvidenceArtifactID: art, CreatorOperator: "op_a"})
	if err != nil {
		t.Fatal(err)
	}
	lead, err := b.EmitSignal(ctx, Signal{ChallengeID: "k1", Kind: SigVulnLead, Title: "upload a jar through the importer", PriorityBase: 3, CreatorOperator: "op_a"})
	if err != nil {
		t.Fatal(err)
	}
	other, err := b.EmitSignal(ctx, Signal{ChallengeID: "k1", Kind: SigVulnLead, Title: "sqli in the search box", PriorityBase: 3, CreatorOperator: "op_a"})
	if err != nil {
		t.Fatal(err)
	}
	// The lead grew out of the conclusion.
	if _, err := b.AddLink(ctx, Link{SrcKind: RecFact, SrcID: claim, DstKind: RecSignal, DstID: lead, Kind: LinkBasedOn, ChallengeID: "k1"}); err != nil {
		t.Fatal(err)
	}
	if err := b.SavePlan(ctx, Plan{ID: "plan_1", Challenge: "k1", Action: "squad", Tier: "code", Source: "model", CreatedAt: 1}, []PlanRole{
		{Role: "exploit", Count: 1, Goal: "upload the jar", Signal: lead},
		{Role: "exploit", Count: 1, Goal: "inject in the search box", Signal: other},
	}); err != nil {
		t.Fatal(err)
	}

	// Before any check, no line rests on nothing.
	if lines, err := b.UnderminedLines(ctx, "k1"); err != nil || len(lines) != 0 {
		t.Fatalf("before a check no line of the plan rests on nothing: %v %+v", err, lines)
	}
	checkOf(t, b, art, claim, "op_b", CheckRefuted+" the importer answers 415 to every jar")

	lines, err := b.UnderminedLines(ctx, "k1")
	if err != nil {
		t.Fatal(err)
	}
	if len(lines) != 1 || lines[0].Signal != lead {
		t.Fatalf("the line that goes by the refuted conclusion rests on nothing, and only that one: %+v", lines)
	}
}
