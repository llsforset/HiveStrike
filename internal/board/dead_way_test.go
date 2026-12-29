package board

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

// A dead end is a method, how much of it was tried, and why it leads nowhere.
// In the second real run the board of one challenge held ten dead ends, and
// three of them were one method written three ways by three operators: guessing
// file names under /api/admin/. Two more were one dead end with and without a
// trailing space. Each operator named the way itself, so nothing could tell that
// they were the same.
//
// A dead end is now told in three parts, and one method is on the board once:
// the later operator's account of how much was tried replaces the earlier one.
func TestADeadEndIsAMethodItsScopeAndItsReasonOnce(t *testing.T) {
	ctx := context.Background()
	b, err := Open(filepath.Join(t.TempDir(), "lance.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if err := b.UpsertChallenge(ctx, Challenge{ID: "c1", Title: "BookHub", BasePoints: 100}); err != nil {
		t.Fatal(err)
	}
	first, err := b.RecordDeadWay(ctx, DeadWay{
		ChallengeID: "c1", CreatorOperator: "scout",
		Method: "Guessing file names under /api/admin/",
		Scope:  "about 1500 common names",
		Why:    "every name answers 404 or 403",
	})
	if err != nil {
		t.Fatal(err)
	}
	// Another operator, later, writes the same method in its own words and with
	// more tried. It is the same dead end, not a second one.
	second, err := b.RecordDeadWay(ctx, DeadWay{
		ChallengeID: "c1", CreatorOperator: "blitz",
		Method: "guessing file names under  /api/admin/",
		Scope:  "about 1500 common names and 395,000 generated ones",
		Why:    "every name answers 404 or 403",
	})
	if err != nil {
		t.Fatal(err)
	}
	if first != second {
		t.Fatalf("one method is one dead end: first %s second %s", first, second)
	}
	all, err := b.AllDeadEnds(ctx, "c1")
	if err != nil || len(all) != 1 {
		t.Fatalf("the board holds the method once: %+v %v", all, err)
	}
	one := all[0]
	for _, want := range []string{"guessing file names under /api/admin/", "about 1500 common names and 395,000 generated ones", "every name answers 404 or 403"} {
		if !strings.Contains(one.Reason, want) {
			t.Fatalf("the dead end does not say %q: %q", want, one.Reason)
		}
	}
	// A different method is another dead end.
	other, err := b.RecordDeadWay(ctx, DeadWay{
		ChallengeID: "c1", CreatorOperator: "scout", Method: "Looking for a flag file at the root", Scope: "/flag, /flag.txt, /flag.php", Why: "all of them answer 404",
	})
	if err != nil {
		t.Fatal(err)
	}
	if other == first {
		t.Fatalf("another method is another dead end: %s", other)
	}
	if all, _ = b.AllDeadEnds(ctx, "c1"); len(all) != 2 {
		t.Fatalf("two methods are two dead ends: %+v", all)
	}
	// A method with no words to it is not recorded.
	if _, err := b.RecordDeadWay(ctx, DeadWay{ChallengeID: "c1", Method: "  "}); err == nil {
		t.Fatal("a dead end with no method was recorded")
	}
}

// DeadWays answers the methods recorded as dead on a challenge with the words
// that tell them, for the fence to know a command by.
func TestTheDeadWaysOfAChallengeSayWhatTriedAndWhy(t *testing.T) {
	ctx := context.Background()
	b, err := Open(filepath.Join(t.TempDir(), "lance.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if err := b.UpsertChallenge(ctx, Challenge{ID: "c1", Title: "BookHub", BasePoints: 100}); err != nil {
		t.Fatal(err)
	}
	if _, err := b.RecordDeadWay(ctx, DeadWay{
		ChallengeID: "c1", CreatorOperator: "scout", Method: "Guessing file names under /api/admin/",
		Scope: "about 1500 names", Why: "every name answers 404", Matches: []string{"/api/admin/", ".php"},
	}); err != nil {
		t.Fatal(err)
	}
	ways, err := b.DeadWays(ctx, "c1")
	if err != nil || len(ways) != 1 {
		t.Fatalf("one dead way: %+v %v", ways, err)
	}
	if ways[0].Method != "guessing file names under /api/admin/" || len(ways[0].Matches) != 2 || ways[0].Matches[0] != "/api/admin/" {
		t.Fatalf("the dead way does not say its method and its words: %+v", ways[0])
	}
	if ways[0].Scope != "about 1500 names" || ways[0].Why != "every name answers 404" {
		t.Fatalf("the dead way does not say how much was tried and why it leads nowhere: %+v", ways[0])
	}
	if others, _ := b.DeadWays(ctx, "c2"); len(others) != 0 {
		t.Fatalf("another challenge has no dead way of this one: %+v", others)
	}
}

// A dead end recorded a second time under the same name is the same row: the
// id answered is the id of the row that is there. The id of a row that was
// never written used to be answered, and a link that named it pointed at
// nothing.
func TestTheIdOfADeadEndRecordedAgainIsTheOneThatIsThere(t *testing.T) {
	ctx := context.Background()
	b, err := Open(filepath.Join(t.TempDir(), "lance.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if err := b.UpsertChallenge(ctx, Challenge{ID: "c1", Title: "BookHub", BasePoints: 100}); err != nil {
		t.Fatal(err)
	}
	first, err := b.RecordDeadEnd(ctx, DeadEnd{ChallengeID: "c1", Fingerprint: "web:xss:/search", Reason: "the page escapes quotes"})
	if err != nil {
		t.Fatal(err)
	}
	again, err := b.RecordDeadEnd(ctx, DeadEnd{ChallengeID: "c1", Fingerprint: "web:xss:/search", Reason: "the page escapes quotes and apostrophes"})
	if err != nil {
		t.Fatal(err)
	}
	if first != again {
		t.Fatalf("the dead end recorded again is the one that is there: first %s again %s", first, again)
	}
	if exists, _ := b.recordExists(ctx, RecDead, again, "c1"); !exists {
		t.Fatalf("the id answered is of a dead end that is not on the board: %s", again)
	}
}
