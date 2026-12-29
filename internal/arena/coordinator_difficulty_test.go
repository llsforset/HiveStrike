package arena

import (
	"context"
	"testing"

	"github.com/llsforset/blacklance/internal/board"
)

// The first difficulty of a challenge comes from the range when the range
// grades its challenges; otherwise the challenge stays ungraded until a operator
// classifies it. The range's grade is a starting point only: what the operators
// found out later is never written over by a list from the range.

// A challenge the range grades enters the board with that grade; one the
// range does not grade enters ungraded.
func TestAChallengeTheRangeGradesEntersTheBoardWithItsGrade(t *testing.T) {
	f := newFixture(t, 3)
	graded := f.r.add("graded")
	graded.info.Difficulty = "hard"
	odd := f.r.add("odd")
	odd.info.Difficulty = "nightmare"
	f.r.add("ungraded")
	f.bringUp(t)
	want := map[string]board.Difficulty{"graded": board.DiffHard, "odd": board.DiffUnknown, "ungraded": board.DiffUnknown}
	for id, diff := range want {
		got, err := f.b.GetChallenge(context.Background(), id)
		if err != nil {
			t.Fatal(err)
		}
		if got.Difficulty != diff {
			t.Fatalf("%s enters the board as %s, not %s", id, got.Difficulty, diff)
		}
	}
}

// What the operators found out is not written over by the range: a challenge the
// commander classified keeps its grade through every later list, whatever the
// range says. A challenge new to the board starts at the grade the range
// gives it then.
func TestTheRangeDoesNotWriteOverWhatTheOperatorsFoundOut(t *testing.T) {
	f := newFixture(t, 3)
	later := f.r.add("later")
	later.info.Difficulty = "easy"
	f.bringUp(t)
	// The scout found the challenge easy and the commander wrote it down.
	if err := f.b.SetClassification(context.Background(), "later", board.TrackWeb, board.DiffEasy); err != nil {
		t.Fatal(err)
	}
	// The range changes its mind, and a challenge graded by the range enters
	// the board now: it starts at its grade, and the one already there
	// keeps what the operators found out.
	later.info.Difficulty = "hard"
	now := f.r.add("now")
	now.info.Difficulty = "medium"
	if err := f.c.Sync(context.Background()); err != nil {
		t.Fatalf("sync: %v", err)
	}
	for id, diff := range map[string]board.Difficulty{"later": board.DiffEasy, "now": board.DiffMedium} {
		got, err := f.b.GetChallenge(context.Background(), id)
		if err != nil {
			t.Fatal(err)
		}
		if got.Difficulty != diff {
			t.Fatalf("%s is %s after a later list; the range's grade is only where a challenge starts", id, got.Difficulty)
		}
	}
}
