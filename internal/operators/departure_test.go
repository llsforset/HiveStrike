package operators

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/llsforset/blacklance/internal/board"
	"github.com/llsforset/blacklance/internal/commander"
	"github.com/llsforset/blacklance/internal/llm"
)

// departure holds what a model heard from the operators of one test, and lets a
// test hold one operator at its first request while another leaves.
type departure struct {
	mu       sync.Mutex
	first    []string // the first request of each operator, in the order they came
	held     chan struct{}
	release  chan struct{}
	answered int
}

// newDeparture is a model that answers every request with an empty report,
// except that the first request of the first operator waits until letGo is called.
func newDeparture() *departure {
	return &departure{held: make(chan struct{}, 1), release: make(chan struct{})}
}

func (d *departure) letGo() { close(d.release) }

func (d *departure) server(t *testing.T) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Messages []llm.Message }
		_ = json.NewDecoder(r.Body).Decode(&req)
		// A operator's first request carries its system prompt and its mission and
		// nothing else; every later one carries the results of tool calls.
		first := true
		for _, m := range req.Messages {
			if m.Role == "tool" || m.Role == "assistant" {
				first = false
			}
		}
		d.mu.Lock()
		d.answered++
		n := d.answered
		if first {
			d.first = append(d.first, texts(req.Messages))
			if n == 1 {
				d.held <- struct{}{}
			}
		}
		d.mu.Unlock()
		if n == 1 {
			<-d.release
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"{\"facts\":[],\"signals\":[],\"dead_ends\":[],\"flags\":[]}"},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":5}}`))
	}))
}

// firstRequests is what the operators were given in their first request, oldest
// first.
func (d *departure) firstRequests() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]string(nil), d.first...)
}

// A operator says what it means to do when it starts, in the room of its
// challenge, so that the others know what is being worked on and do not do
// it too. The line is the engine's own: it is written from the mission the
// operator was sent with, and costs no call to a model.
//
// In the second real run the room of the challenge held five lines for six
// operators: one of the six said anything, and three blitz operators went and did the
// same thing.
func TestAOperatorSaysInTheRoomWhatItMeansToDoWhenItStarts(t *testing.T) {
	sr, b, ch := planRunner(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	plan := &commander.PlanWithRoles{Roles: []board.PlanRole{
		{Role: "exploit", Count: 1, Goal: "Find out whether the upload endpoint accepts a web shell"},
		{Role: "neuro_sym", Count: 1, Goal: "Read the source of the approval endpoint for a missing check"},
	}}
	if err := sr.SpawnForStage(ctx, ch, commander.StageDecision{Action: commander.ActionSquad, Tier: "code", Plan: plan}); err != nil {
		t.Fatal(err)
	}
	runs := waitOperators(t, sr, 2)
	if len(runs) != 2 {
		t.Fatalf("two operators ran: %+v", runs)
	}
	msgs, _ := b.MessagesOf(ctx, "c1", 0)
	// One line per operator, under the operator's own name, saying what it was sent at.
	for _, run := range runs {
		var mine []board.ChatMessage
		for _, m := range msgs {
			if m.AuthorOperator == run.ID {
				mine = append(mine, m)
			}
		}
		if len(mine) != 1 {
			t.Fatalf("%s left %d lines in the room, it leaves one when it starts:\n%s", run.ID, len(mine), roomText(msgs))
		}
		// The line goes on after "I am going to", so its first word is in
		// lower case; the rest is the goal as the plan wrote it.
		goal := "find out whether the upload endpoint accepts a web shell"
		if run.Role == "neuro_sym" {
			goal = "read the source of the approval endpoint for a missing check"
		}
		if !strings.Contains(strings.ToLower(mine[0].Body), goal) {
			t.Fatalf("the line %s leaves in the room does not say what the operator was sent at (%q):\n%s", run.ID, goal, mine[0].Body)
		}
	}
	// What each was sent at is told in its own words: the two lines differ.
	if msgs[0].Body == msgs[1].Body {
		t.Fatalf("two operators sent at different work said the same thing:\n%s", roomText(msgs))
	}
}

// roomText is a room as a test reads it.
func roomText(msgs []board.ChatMessage) string {
	var sb strings.Builder
	for _, m := range msgs {
		sb.WriteString(m.Ref() + " " + m.AuthorOperator + ": " + m.Body + "\n")
	}
	return sb.String()
}
