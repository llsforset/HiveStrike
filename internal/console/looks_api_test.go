package console

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/llsforset/blacklance/internal/board"
)

// The page of a challenge says of each operator what the observer saw it doing and
// did about it, and what its requests carried. The looks are the model's
// words: a flag in them is taken out, as out of everything else on the page.
func TestAOperatorOnThePageSaysWhatTheObserverSawAndWhatItCarried(t *testing.T) {
	b := storyBoard(t)
	ctx := context.Background()
	const operator = "web-01_scout_primary_1"
	for _, l := range []board.OperatorLook{
		{OperatorID: operator, ChallengeID: "web-01", At: 1_700_000_010, Ran: "10s", By: "rule", Action: "steer", Reason: "the same call was repeated 3 times"},
		{OperatorID: operator, ChallengeID: "web-01", At: 1_700_000_130, Ran: "2m10s", By: "model", Action: "ok", Working: "reading the pages of the target, one says flag{never_shown_in_the_console}", Reason: "it is working"},
	} {
		if err := b.KeepOperatorLook(ctx, l); err != nil {
			t.Fatal(err)
		}
	}
	for _, n := range []int{4000, 9000, 2000} {
		if err := b.RecordTokenUsage(ctx, board.TokenUsageEntry{ChallengeID: "web-01", OperatorID: operator, ModelID: "m", Tier: "fast", PromptTokens: n, CompletionTokens: 100}); err != nil {
			t.Fatal(err)
		}
	}
	_, body := get(t, startConsole(t, b)+"/api/challenges/web-01")
	var d struct {
		Operators []struct {
			ID     string `json:"id"`
			Tokens int64  `json:"tokens"`
			Looks  []struct {
				By      string `json:"by"`
				Action  string `json:"action"`
				Ran     string `json:"ran"`
				At      int64  `json:"at"`
				Working string `json:"working"`
				Reason  string `json:"reason"`
			} `json:"looks"`
			Carried *struct {
				Requests int64 `json:"requests"`
				Input    int64 `json:"input"`
				Largest  int64 `json:"largest"`
			} `json:"carried"`
		} `json:"operators"`
	}
	if err := json.Unmarshal([]byte(body), &d); err != nil {
		t.Fatalf("the detail must be JSON: %v %s", err, body)
	}
	var found bool
	for _, got := range d.Operators {
		if got.ID != operator {
			continue
		}
		found = true
		if len(got.Looks) != 2 {
			t.Fatalf("the two looks of the operator are on the page: %+v", got.Looks)
		}
		if got.Looks[0].By != "rule" || got.Looks[0].Action != "steer" || got.Looks[0].Ran != "10s" || got.Looks[0].At != 1_700_000_010 {
			t.Fatalf("a look does not say when it was taken and what was done: %+v", got.Looks[0])
		}
		if got.Looks[1].By != "model" || got.Looks[1].Action != "ok" || got.Looks[1].Working != "reading the pages of the target, one says [flag]" {
			t.Fatalf("the model's look does not say what the operator was doing, without the flag: %+v", got.Looks[1])
		}
		if got.Carried == nil || got.Carried.Requests != 3 || got.Carried.Input != 15000 || got.Carried.Largest != 9000 {
			t.Fatalf("the operator does not say what its requests carried: %+v", got.Carried)
		}
		// The total of the operator is what it asked for in all, input and output.
		if got.Tokens != 15300 {
			t.Fatalf("the total of the operator is its input and its output: %d", got.Tokens)
		}
	}
	if !found {
		t.Fatalf("the operator %s is not on the page: %+v", operator, d.Operators)
	}
	if !json.Valid([]byte(body)) || len(body) == 0 {
		t.Fatal("the page's answer is not JSON")
	}
}
