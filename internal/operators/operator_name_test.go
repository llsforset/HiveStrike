package operators

import (
	"strconv"
	"strings"
	"sync"
	"testing"
)

// A operator's name is the id of its run on the board, and the board refuses a
// second run under an id it already holds. Operators of one challenge, one role
// and one angle leave round after round, and many leave at once: every name
// must differ from every other.
//
// The name used to end in the microsecond of the clock. Two operators of the same
// challenge, role and angle that left in the same microsecond had one name,
// and the second run was not written: on a board where every scout ended at
// once, the commander sent the next a second later, and one run in twelve was
// lost that way.
func TestOperatorsLaunchedAtOnceHaveDifferentNames(t *testing.T) {
	sr := &SquadRunner{}
	const operators = 64
	names := make([]string, operators)
	var wg sync.WaitGroup
	for i := 0; i < operators; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			names[i] = sr.operatorName("web-01", "scout", "primary")
		}(i)
	}
	wg.Wait()
	seen := map[string]bool{}
	for _, n := range names {
		if seen[n] {
			t.Fatalf("two operators launched at once have one name: %s", n)
		}
		seen[n] = true
	}
	// The numbers are 1 to the number of operators, each once: whichever operator is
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
	for i := 1; i <= operators; i++ {
		if !numbers[strconv.Itoa(i)] {
			t.Fatalf("number %d was not given to any of %d operators launched at once: %v", i, operators, numbers)
		}
	}
}

// Rounds apart, the names still differ: the number is not taken from the
// clock, so two rounds a second apart cannot draw the same one.
func TestOperatorsOfLaterRoundsHaveDifferentNames(t *testing.T) {
	sr := &SquadRunner{}
	first := map[string]bool{}
	for i := 0; i < 200; i++ {
		first[sr.operatorName("web-01", "scout", "primary")] = true
	}
	for i := 0; i < 200; i++ {
		if n := sr.operatorName("web-01", "scout", "primary"); first[n] {
			t.Fatalf("a operator of a later round has the name of an earlier one: %s", n)
		}
	}
}
