package app

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/llsforset/blacklance/internal/board"
	"github.com/llsforset/blacklance/internal/commander"
)

// What must be seen in a rehearsal of the discussion room: a line from every
// operator when it starts, saying what it is at; and the commander reading the room.
//
// In the second real run the room of the one challenge held five lines for
// six operators, one operator of the six said anything, and the commander posted its plan
// and took no part in anything else.

// TestARehearsalHasALineFromEveryOperatorSayingWhatItIsAt runs the whole engine
// on the testbed and reads the room of every challenge while the engine is
// still up: every operator that ran left one line there when it started, under its
// own name, saying what it was sent at.
func TestARehearsalHasALineFromEveryOperatorSayingWhatItIsAt(t *testing.T) {
	app, err := Wire(Options{
		Config: testConfig(t), Local: true, Scripted: true,
		TickInterval: 250 * time.Millisecond, CatalogPath: filepath.Join("..", "..", "arsenal", "catalog.yaml"),
		Logf: func(format string, args ...any) { t.Logf(format, args...) },
	})
	if err != nil {
		t.Fatalf("wire: %v", err)
	}
	t.Cleanup(func() { _ = app.Shutdown(context.Background()) })
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- app.Run(ctx) }()
	// Wait until every challenge is solved, as the other rehearsals do.
	total := len(app.Testbed().Challenges())
	deadline := time.Now().Add(150 * time.Second)
	for {
		snapshot, _ := app.Board().ListChallenges(context.Background())
		solved := 0
		for _, c := range snapshot {
			if c.Status == board.StatusSolved {
				solved++
			}
		}
		if solved == total {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("only %d of %d challenges were solved in time", solved, total)
		}
		select {
		case err := <-done:
			t.Fatalf("the run ended on its own before every challenge was solved: %v", err)
		case <-time.After(150 * time.Millisecond):
		}
	}
	// Give a operator that is still writing its last line a moment, then read the
	// rooms while the engine is still up: the board is closed when the run
	// returns.
	time.Sleep(400 * time.Millisecond)
	read := context.Background()
	challenges, err := app.Board().ListChallenges(read)
	if err != nil {
		t.Fatal(err)
	}
	operators, lines := 0, 0
	for _, c := range challenges {
		id := c.ID
		runs, err := app.Board().OperatorRunsOf(read, id)
		if err != nil {
			t.Fatal(err)
		}
		msgs, err := app.Board().MessagesOf(read, id, 0)
		if err != nil {
			t.Fatal(err)
		}
		starts := map[string]int{}
		for _, m := range msgs {
			// A start line is the engine's own, written under the operator's name.
			if strings.HasPrefix(m.Body, "STARTING:") {
				starts[m.AuthorOperator]++
				lines++
				if !strings.Contains(m.Body, "I am going to") {
					t.Fatalf("%s: a start line says what the operator is going to do, this one does not: %q", id, m.Body)
				}
			}
		}
		for _, run := range runs {
			operators++
			if starts[run.ID] != 1 {
				t.Fatalf("%s: %s (%s) ran and left %d start lines in the room, it leaves one:\n%s", id, run.ID, run.Role, starts[run.ID], roomOf(msgs))
			}
		}
	}
	// The testbed takes a scout and a solver on each of its challenges, and
	// more than a plan's operators on the hard ones.
	if operators < 14 || lines != operators {
		t.Fatalf("%d operators ran and %d start lines were left: one line per operator", operators, lines)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(40 * time.Second):
		t.Fatal("the run did not stop")
	}
}

// TestTheCommanderReadsTheRoomOnEveryTickOfTheWholeEngine starts the whole engine
// and puts a request for help in the room of a challenge before the commander's
// first tick: the commander answers it, in the room, as a reply to the request.
func TestTheCommanderReadsTheRoomOnEveryTickOfTheWholeEngine(t *testing.T) {
	cfg := testConfig(t)
	app, err := Wire(Options{Config: cfg, Local: true, Scripted: true, TickInterval: time.Hour,
		CatalogPath: "../../arsenal/no-catalog.yaml", Logf: func(string, ...any) {}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = app.Shutdown(context.Background()) })
	ctx := context.Background()
	if err := app.SyncChallenges(ctx); err != nil {
		t.Fatal(err)
	}
	// A operator of one challenge asks the room for help before the commander looks.
	ask, _, err := app.board.PostMessage(ctx, board.ChatMessage{
		Channel: "web-01", AuthorOperator: "op_stuck", AuthorRole: "exploit", Kind: board.MsgHelp,
		Body: "the WAF blocks every payload I send to /login; how did you get past it?",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := app.Tick(ctx, time.Now(), 0); err != nil {
		t.Fatal(err)
	}
	msgs, err := app.board.MessagesOf(ctx, "web-01", 0)
	if err != nil {
		t.Fatal(err)
	}
	var answers int
	for _, m := range msgs {
		if m.AuthorOperator == "commander" && m.ReplyTo == ask.ID && strings.Contains(m.Body, "COMMANDER:") {
			answers++
		}
	}
	if answers != 1 {
		t.Fatalf("after one tick of the whole engine the commander answered the request %d times:\n%s", answers, roomOf(msgs))
	}
	// A second tick: the request was answered, and is not answered again.
	if err := app.Tick(ctx, time.Now().Add(time.Second), time.Second); err != nil {
		t.Fatal(err)
	}
	if msgs, _ = app.board.MessagesOf(ctx, "web-01", 0); countReplies(msgs, ask.ID) != 1 {
		t.Fatalf("the commander answered the request again on the next tick:\n%s", roomOf(msgs))
	}
}

// countReplies is how many lines of the commander in a room answer the message.
func countReplies(msgs []board.ChatMessage, id string) int {
	n := 0
	for _, m := range msgs {
		if m.AuthorOperator == "commander" && m.ReplyTo == id {
			n++
		}
	}
	return n
}

// roomOf is a room as a test reads it.
func roomOf(msgs []board.ChatMessage) string {
	var sb strings.Builder
	for _, m := range msgs {
		sb.WriteString(m.Ref() + " " + m.AuthorOperator + ": " + m.Body + "\n")
	}
	return sb.String()
}

// A rehearsal of the whole engine holds the meeting: the first plan of a
// challenge that is planned is made after operators of different roles were asked
// how they would go on, and the plan on the board says so.
//
// The meeting is what keeps three operators from being sent at one challenge with
// the same mission, as they were in the second real run: before the first
// plan, the proposals of three roles are heard. The built-in model answers
// the proposal question, so the meeting is seen to run from end to end.
func TestARehearsalHoldsAMeetingBeforeTheFirstPlanOfAChallenge(t *testing.T) {
	app, err := Wire(Options{
		Config: testConfig(t), Local: true, Scripted: true,
		TickInterval: 250 * time.Millisecond, CatalogPath: "../../arsenal/catalog.yaml",
		Logf: func(string, ...any) {},
	})
	if err != nil {
		t.Fatalf("wire: %v", err)
	}
	t.Cleanup(func() { _ = app.Shutdown(context.Background()) })
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- app.Run(ctx) }()
	total := len(app.Testbed().Challenges())
	deadline := time.Now().Add(150 * time.Second)
	for {
		snapshot, _ := app.Board().ListChallenges(context.Background())
		solved := 0
		for _, c := range snapshot {
			if c.Status == board.StatusSolved {
				solved++
			}
		}
		if solved == total {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("only %d of %d challenges were solved in time", solved, total)
		}
		select {
		case err := <-done:
			t.Fatalf("the run ended on its own before every challenge was solved: %v", err)
		case <-time.After(150 * time.Millisecond):
		}
	}
	// The plans are read while the engine is still up.
	read := context.Background()
	challenges, err := app.Board().ListChallenges(read)
	if err != nil {
		t.Fatal(err)
	}
	var met, planned int
	for _, c := range challenges {
		if p, _, err := app.Board().LatestPlan(read, c.ID); err == nil && p != nil {
			planned++
			if p.Source == commander.PlanSourceCouncil {
				met++
			}
		}
	}
	if planned == 0 {
		t.Fatal("no challenge was planned in the rehearsal")
	}
	// Every challenge that was planned had its meeting: the built-in model
	// answers the proposal question, so no proposal is lost.
	if met != planned {
		t.Fatalf("%d of %d planned challenges had their plan made after a meeting", met, planned)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(40 * time.Second):
		t.Fatal("the run did not stop")
	}
}
