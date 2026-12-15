package bees

import (
	"strconv"
	"strings"
	"sync"
	"testing"
)

// A bee's name is the id of its run on the board, and the board refuses a
// second run under an id it already holds. Bees of one challenge, one role
// and one angle leave round after round, and many leave at once: every name
// must differ from every other.
//
// The name used to end in the microsecond of the clock. Two bees of the same
// challenge, role and angle that left in the same microsecond had one name,
// and the second run was not written: on a board where every scout ended at
// once, the queen sent the next a second later, and one run in twelve was
// lost that way.
func TestBeesLaunchedAtOnceHaveDifferentNames(t *testing.T) {
	sr := &SwarmRunner{}
	const bees = 64
	names := make([]string, bees)
	var wg sync.WaitGroup
	for i := 0; i < bees; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			names[i] = sr.beeName("web-01", "scout", "primary")
		}(i)
	}
	wg.Wait()
	seen := map[string]bool{}
	for _, n := range names {
		if seen[n] {
			t.Fatalf("two bees launched at once have one name: %s", n)
		}
		seen[n] = true
	}
	// The numbers are 1 to the number of bees, each once: whichever bee is
	// named first by the goroutines, the counter gives out no number twice.
	numbers := map[string]bool{}
	prefix := "web-01_scout_primary_"
	for _, n := range names {
		// The name keeps its shape: the challenge, the role and the angle
		// are read from it by the page (the role is its second part).
		if !strings.HasPrefix(n, prefix) {
			t.Fatalf("the name starts with the challenge, the role and the angle: %q", n)
		}
		numbers[strings.TrimPrefix(n, prefix)] = true
	}
	for i := 1; i <= bees; i++ {
		if !numbers[strconv.Itoa(i)] {
			t.Fatalf("number %d was not given to any of %d bees launched at once: %v", i, bees, numbers)
		}
	}
}

// Rounds apart, the names still differ: the number is not taken from the
// clock, so two rounds a second apart cannot draw the same one.
func TestBeesOfLaterRoundsHaveDifferentNames(t *testing.T) {
	sr := &SwarmRunner{}
	first := map[string]bool{}
	for i := 0; i < 200; i++ {
		first[sr.beeName("web-01", "scout", "primary")] = true
	}
	for i := 0; i < 200; i++ {
		if n := sr.beeName("web-01", "scout", "primary"); first[n] {
			t.Fatalf("a bee of a later round has the name of an earlier one: %s", n)
		}
	}
}
