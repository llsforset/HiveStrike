package bees

import (
	"context"
	"strings"
	"testing"

	"github.com/llsforset/HiveStrike/internal/board"
	"github.com/llsforset/HiveStrike/internal/config"
)

// A bee may ask the queen for another bee: which role, and why. The queen
// decides on its next tick and answers in the room.

// requestTool is the tool as a bee of the challenge has it.
func requestTool(t *testing.T) (*requestBeeTool, *board.Board) {
	t.Helper()
	_, b, ch := roomRunner(t, "")
	return &requestBeeTool{board: b, challenge: ch.ID, beeID: "bee_a", role: "exploit", logf: func(string, ...any) {}}, b
}

// A request names a role the swarm has and a reason, and is a help request
// in the room of the challenge, under the bee's name.
func TestABeeCanAskTheQueenForAnotherBee(t *testing.T) {
	tool, b := requestTool(t)
	out := call(t, tool, map[string]any{"role": "pivot", "reason": "a credential for the internal host was found and I cannot use it"})
	if !strings.Contains(out, "asked the queen for a pivot bee") {
		t.Fatalf("the tool says the request was posted: %q", out)
	}
	msgs, _ := b.MessagesOf(context.Background(), "c1", 0)
	if len(msgs) != 1 || msgs[0].Kind != board.MsgHelp || msgs[0].AuthorBee != "bee_a" || msgs[0].AuthorRole != "exploit" {
		t.Fatalf("the request is a help request in the room, under the bee's name: %+v", msgs)
	}
	want := board.BeeRequestPrefix + " (pivot): a credential for the internal host was found and I cannot use it"
	if msgs[0].Body != want {
		t.Fatalf("the body names the role and the reason: %q", msgs[0].Body)
	}
	// The queen finds it.
	open, err := b.OpenBeeRequests(context.Background(), "c1")
	if err != nil || len(open) != 1 || open[0].Role != "pivot" || open[0].BeeID != "bee_a" {
		t.Fatalf("the queen reads the request: %v %+v", err, open)
	}
}

// A bee asks at most once in a run.
func TestABeeAsksForAnotherBeeOnceARun(t *testing.T) {
	tool, b := requestTool(t)
	if out := call(t, tool, map[string]any{"role": "pivot", "reason": "first"}); !strings.Contains(out, "asked the queen") {
		t.Fatalf("the first request is posted: %q", out)
	}
	if out := call(t, tool, map[string]any{"role": "pivot", "reason": "second"}); !strings.Contains(out, "already asked") {
		t.Fatalf("a second request is refused: %q", out)
	}
	// One request is in the room.
	msgs, _ := b.MessagesOf(context.Background(), "c1", 0)
	if len(msgs) != 1 {
		t.Fatalf("one request a run reaches the room: %+v", msgs)
	}
}

// A request names a role the swarm has and carries no flag.
func TestARequestNamesARoleTheSwarmHasAndCarriesNoFlag(t *testing.T) {
	tool, b := requestTool(t)
	if out := call(t, tool, map[string]any{"role": "wizard", "reason": "cast a spell"}); !strings.Contains(out, "unknown role") {
		t.Fatalf("a role the swarm has not is refused, and the roles are named: %q", out)
	}
	if out := call(t, tool, map[string]any{"role": "pivot", "reason": "the flag is flag{this_is_a_flag}"}); !strings.Contains(out, "flag") || strings.Contains(out, "asked") {
		t.Fatalf("a request that carries a flag is refused: %q", out)
	}
	if out := call(t, tool, map[string]any{"role": "pivot", "reason": ""}); strings.Contains(out, "asked") {
		t.Fatalf("a request without a reason is refused: %q", out)
	}
	msgs, _ := b.MessagesOf(context.Background(), "c1", 0)
	if len(msgs) != 0 {
		t.Fatalf("nothing refused reaches the room: %+v", msgs)
	}
}

// With the request switch off the bee has no tool to ask with.
func TestWithTheRequestSwitchOffTheBeeHasNoToolToAskWith(t *testing.T) {
	sr, _, ch := roomRunner(t, "")
	names := func() []string {
		var out []string
		for _, tool := range sr.sharedTools(ch, "bee_a", RoleExploit) {
			out = append(out, tool.Def().Name)
		}
		return out
	}
	sr.SetFeatures(config.DefaultFeatures())
	if on := names(); !contains(on, "request_bee") {
		t.Fatalf("with the switch on the bee can ask for a bee: %v", on)
	}
	sr.SetFeatures(config.Features{})
	if off := names(); contains(off, "request_bee") {
		t.Fatalf("with the switch off the bee has no tool to ask with: %v", off)
	}
}

// contains says whether a list of names holds one.
func contains(names []string, name string) bool {
	for _, n := range names {
		if n == name {
			return true
		}
	}
	return false
}
