package board

import (
	"context"
	"path/filepath"
	"testing"
)

// The board keeps that a challenge's difficulty was lowered for a fast solve,
// so that the ticks of the commander that follow do not lower it again; what it
// keeps outlives the board being closed and opened again.
func TestTheBoardKeepsThatADifficultyWasLowered(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "lance.db")
	b, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = b.Close() })
	if err := b.UpsertChallenge(ctx, Challenge{ID: "c1", Title: "Console", BasePoints: 100}); err != nil {
		t.Fatal(err)
	}
	if err := b.UpsertChallenge(ctx, Challenge{ID: "c2", Title: "Other", BasePoints: 100}); err != nil {
		t.Fatal(err)
	}
	if lowered, err := b.DifficultyLowered(ctx, "c1"); err != nil || lowered {
		t.Fatalf("a challenge not yet lowered is not said to be: %v %v", lowered, err)
	}
	// Written twice, as a second tick would write it.
	for i := 0; i < 2; i++ {
		if err := b.NoteDifficultyLowered(ctx, "c1"); err != nil {
			t.Fatal(err)
		}
	}
	if lowered, err := b.DifficultyLowered(ctx, "c1"); err != nil || !lowered {
		t.Fatalf("the lowered challenge is said to be: %v %v", lowered, err)
	}
	// Another challenge is not said to be lowered by its neighbour's row.
	if lowered, err := b.DifficultyLowered(ctx, "c2"); err != nil || lowered {
		t.Fatalf("another challenge is not lowered: %v %v", lowered, err)
	}
	// What the board keeps is kept on the disk, not in the memory of a process.
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
	again, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = again.Close() })
	if lowered, err := again.DifficultyLowered(ctx, "c1"); err != nil || !lowered {
		t.Fatalf("after the board is opened again the lowered challenge is still said to be: %v %v", lowered, err)
	}
}
