package arena

import (
	"context"
	"testing"
)

// These tests hold the two ranges the engine already had to the one
// interface. They were written before either implemented it, so each failed
// on the first run for the reason it guards: the type did not satisfy Range.

// The competition platform hands out the addresses in its list and has
// nothing to start or stop. A start there must not be a call to the platform.
func TestAliCTFStopsAndStartsNothing(t *testing.T) {
	var r Range = NewHTTPClient("http://127.0.0.1:1", "TOKEN")
	caps := r.Capabilities()
	if caps.HasLifecycle || caps.MultiFlag || caps.MaxStarted != 0 || !caps.Deadline.IsZero() {
		t.Fatalf("the competition range starts no targets and has no deadline: %+v", caps)
	}
	if !caps.HasHints || !caps.HasMessages {
		t.Fatalf("the competition platform has hints and operator messages: %+v", caps)
	}
	addrs, err := r.StartChallenge(context.Background(), "c1")
	if err != nil || len(addrs) != 0 {
		t.Fatalf("start on a range without lifecycle: %v %v", addrs, err)
	}
	if err := r.StopChallenge(context.Background(), "c1"); err != nil {
		t.Fatalf("stop on a range without lifecycle: %v", err)
	}
}
