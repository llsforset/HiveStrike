package observer

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/llsforset/HiveStrike/internal/llm"
	"github.com/llsforset/HiveStrike/internal/runtime"
)

// countingModel answers every question with "ok" and counts them.
type countingModel struct {
	mu   sync.Mutex
	asks int
	last llm.CompletionRequest
}

func (c *countingModel) Complete(_ context.Context, req llm.CompletionRequest) (*llm.CompletionResponse, error) {
	c.mu.Lock()
	c.asks++
	c.last = req
	c.mu.Unlock()
	return &llm.CompletionResponse{Content: `{"action":"ok","working":"reading the pages of the target","on_course":true,"reason":"it is working"}`, FinishReason: "stop"}, nil
}

func (c *countingModel) asksNow() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.asks
}

func (c *countingModel) lastRequest() llm.CompletionRequest {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.last
}

// fixedModel always answers with the given content.
type fixedModel struct {
	mu      sync.Mutex
	content string
	asks    int
	last    llm.CompletionRequest
}

func (f *fixedModel) Complete(_ context.Context, req llm.CompletionRequest) (*llm.CompletionResponse, error) {
	f.mu.Lock()
	f.asks++
	f.last = req
	f.mu.Unlock()
	return &llm.CompletionResponse{Content: f.content, FinishReason: "stop"}, nil
}

func (f *fixedModel) asksNow() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.asks
}

func (f *fixedModel) lastRequest() llm.CompletionRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.last
}

// scriptedModel answers with its answers in turn, and with the last one ever
// after.
type scriptedModel struct {
	mu      sync.Mutex
	answers []string
	n       int
	last    llm.CompletionRequest
}

func (s *scriptedModel) Complete(_ context.Context, req llm.CompletionRequest) (*llm.CompletionResponse, error) {
	s.mu.Lock()
	s.last = req
	content := s.answers[s.n]
	if s.n < len(s.answers)-1 {
		s.n++
	}
	s.mu.Unlock()
	return &llm.CompletionResponse{Content: content, FinishReason: "stop"}, nil
}

func (s *scriptedModel) lastRequest() llm.CompletionRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.last
}

// variedCalls is a trace of calls that differ from each other: no rule about
// repeats sees a loop in it. Whether the bee is getting anywhere is what the
// model is asked. The calls are the ones a bee of the second real run made:
// a file name under /api/admin/ in each, and 404 for each.
func variedCalls(n, from int) []runtime.TraceEvent {
	trace := make([]runtime.TraceEvent, 0, n)
	for i := 0; i < n; i++ {
		trace = append(trace, runtime.TraceEvent{
			Turn:      from + i + 1,
			ToolName:  "bash",
			Arguments: `{"command":"curl -s -o /dev/null -w '%{http_code}' http://10.0.1.5/api/admin/name_` + string(rune('a'+i%26)) + `.php"}`,
			Summary:   "404",
		})
	}
	return trace
}

// ranFor is a view of a bee that has run for d, at no challenge the observer
// is told of, with the given calls.
func ranFor(d time.Duration, trace []runtime.TraceEvent) BeeView {
	return BeeView{Ran: d, Trace: trace}
}

// The observer looks at a bee by time, and not only when a rule about repeats
// is met. In the second real run a blitz bee guessed file names under
// /api/admin/ for thirty turns, a different name in each call: no call was
// repeated, so no rule fired.
//
// The rules about repeats are cheap and run on every look. Asking the model
// is what costs, so it is done once every LookEvery of a bee's time.
func TestTheObserverLooksAtABeeByTimeNotOnlyOnARepeat(t *testing.T) {
	ctx := context.Background()
	model := &countingModel{}
	obs := New(model, openBoard(t))
	for _, c := range []struct {
		ran  time.Duration
		asks int
	}{
		{10 * time.Second, 0},
		{LookEvery - time.Second, 0},
		{LookEvery, 1},
		{LookEvery + 30*time.Second, 1},
		{2*LookEvery - time.Millisecond, 1},
		{2 * LookEvery, 2},
	} {
		d := obs.Inspect(ctx, "c01", "blitz-1", ranFor(c.ran, variedCalls(8, 0)))
		if d.Action != "ok" {
			t.Fatalf("a bee the model finds working is left alone, got %+v", d)
		}
		if asks := model.asksNow(); asks != c.asks {
			t.Fatalf("after %v a bee was looked at by the model %d times, want %d", c.ran, asks, c.asks)
		}
	}
}

// How often the model is asked about a bee is the engine's to set. The
// observer keeps its own clock, so a test does not reach into it.
func TestTheIntervalOfTheLooksIsTheEnginesToSet(t *testing.T) {
	ctx := context.Background()
	model := &countingModel{}
	obs := New(model, openBoard(t))
	obs.SetLookEvery(30 * time.Second)
	obs.Inspect(ctx, "c01", "b", ranFor(29*time.Second, variedCalls(8, 0)))
	if asks := model.asksNow(); asks != 0 {
		t.Fatalf("before the interval no question is asked, got %d", asks)
	}
	obs.Inspect(ctx, "c01", "b", ranFor(30*time.Second, variedCalls(8, 0)))
	if asks := model.asksNow(); asks != 1 {
		t.Fatalf("at the interval the model is asked, got %d", asks)
	}
}

// A bee that is repeating itself is dealt with at once, whatever its age:
// the rules about repeats do not wait for the model's turn.
func TestARepeatingBeeIsDealtWithHoweverYoung(t *testing.T) {
	obs := New(&countingModel{}, openBoard(t))
	d := obs.Inspect(context.Background(), "c01", "b", ranFor(time.Second, sameCall(4)))
	if d.Action != "steer" {
		t.Fatalf("the same call repeated is dealt with at once, got %+v", d)
	}
}

// The observer is asked about a bee after each of its turns, so it is shown
// traces of every length from one up. A trace one call short of the window of
// the rules about repeats once made it read before its start.
func TestAShortTraceIsNoReasonToStopTheBee(t *testing.T) {
	obs := New(&countingModel{}, openBoard(t))
	for n := 0; n <= 6; n++ {
		if d := obs.Inspect(context.Background(), "c01", "b", ranFor(time.Second, variedCalls(n, 0))); d.Action != "ok" {
			t.Fatalf("a trace of %d different calls is left alone, got %+v", n, d)
		}
	}
}

// The observer is told what the challenge is and what the bee was sent to do.
// Without it the model saw a list of calls and had nothing to measure them
// against: in the second real run it was asked 14 times about each blitz bee
// and answered "ok" 13 times, while the bee guessed names in a place the
// challenge's description had pointed away from.
func TestTheObserverIsToldTheChallengeAndTheBeesMission(t *testing.T) {
	model := &countingModel{}
	obs := New(model, openBoard(t))
	view := ranFor(3*time.Minute, variedCalls(8, 0))
	view.Challenge = ChallengeView{
		Title:       "Contract approval system",
		Description: "For integration tests some endpoints were opened temporarily.",
		Targets:     []string{"10.0.1.5:80"},
	}
	view.Mission = "Find the endpoint that approves a contract and call it as employee."
	view.Role = "blitz"
	obs.Inspect(context.Background(), "c01", "blitz-1", view)
	whole := ""
	for _, m := range model.lastRequest().Messages {
		whole += m.Content + "\n"
	}
	for _, want := range []string{view.Challenge.Title, view.Challenge.Description, "10.0.1.5:80", view.Mission, "blitz", "name_f.php"} {
		if !strings.Contains(whole, want) {
			t.Fatalf("the observer is not told %q:\n%s", want, whole[:min(len(whole), 2000)])
		}
	}
	// It is asked to measure the bee against the challenge's description, and
	// for a next step the bee could take.
	for _, want := range []string{"description", "next"} {
		if !strings.Contains(whole, want) {
			t.Fatalf("the observer is not asked about %q:\n%s", want, whole[:min(len(whole), 1500)])
		}
	}
}

// The model's answer is kept whole: what the bee is doing, whether that is a
// way to its challenge, and what to do next. A steer carries the next step to
// the bee as its guidance.
func TestTheObserversAnswerSaysWhatTheBeeIsDoingAndWhatToDoNext(t *testing.T) {
	model := &fixedModel{content: `{"action":"steer","working":"guessing file names under /api/admin/","on_course":false,"next":"Read includes/config.php again: the contract system-init-config is listed as sensitive. Find which endpoint produces it.","reason":"the challenge says endpoints were opened for integration tests"}`}
	obs := New(model, openBoard(t))
	d := obs.Inspect(context.Background(), "c01", "blitz-1", ranFor(3*time.Minute, variedCalls(8, 0)))
	if d.Action != "steer" {
		t.Fatalf("a bee off the course of its challenge is steered, got %+v", d)
	}
	if d.Working != "guessing file names under /api/admin/" || d.OnCourse {
		t.Fatalf("the decision does not say what the bee is doing and that it is off course: %+v", d)
	}
	if !strings.Contains(d.Guidance, "includes/config.php") {
		t.Fatalf("the steer does not carry the next step to the bee: %+v", d)
	}
	steers, kills := obs.Stats()
	if steers != 1 || kills != 0 {
		t.Fatalf("a steer is counted as one: steers %d kills %d", steers, kills)
	}
}

// After a steer the observer looks again, and asks first whether the bee did
// as it was told. In the second real run a blitz bee was steered off guessing
// names, guessed names again on three of its next fifteen turns, and was
// never dealt with again.
//
// A bee that did not do as it was told is stopped, and what it kept doing
// goes on the board as a dead end: the method, how much of it was tried, and
// why it leads nowhere. The next bee reads that before it chooses a way.
func TestABeeThatIgnoredASteerIsStoppedAndItsWayRecorded(t *testing.T) {
	ctx := context.Background()
	b := openBoard(t)
	model := &scriptedModel{answers: []string{
		`{"action":"steer","working":"guessing file names under /api/admin/","on_course":false,"next":"Read includes/config.php and find the endpoint that produces system-init-config.","reason":"the description says endpoints were opened for integration tests"}`,
		`{"action":"kill","obeyed":false,"working":"guessing file names under /api/admin/ again","on_course":false,"method":"guessing file names under /api/admin/","tried":"about 1500 names","why":"every name answers 404","next":"Read includes/config.php.","reason":"it went back to guessing names"}`,
	}}
	obs := New(model, b)
	d := obs.Inspect(ctx, "c01", "blitz-1", ranFor(3*time.Minute, variedCalls(8, 0)))
	if d.Action != "steer" {
		t.Fatalf("the first look steers, got %+v", d)
	}
	// The bee was told, and the next look is after its next stretch of time.
	d = obs.Inspect(ctx, "c01", "blitz-1", ranFor(3*time.Minute+LookEvery, variedCalls(8, 8)))
	if d.Action != "kill" {
		t.Fatalf("a bee that did not do as it was told is stopped, got %+v", d)
	}
	deads, err := b.AllDeadEnds(ctx, "c01")
	if err != nil || len(deads) != 1 {
		t.Fatalf("the way of the stopped bee goes on the board as one dead end: %+v %v", deads, err)
	}
	for _, want := range []string{"guessing file names under /api/admin/", "about 1500 names", "every name answers 404"} {
		if !strings.Contains(deads[0].Reason, want) {
			t.Fatalf("the dead end does not say %q: %q", want, deads[0].Reason)
		}
	}
	// The question of the second look says what the bee was told, and asks
	// whether it did it.
	whole := ""
	for _, m := range model.lastRequest().Messages {
		whole += m.Content + "\n"
	}
	if !strings.Contains(whole, "Read includes/config.php and find the endpoint") || !strings.Contains(whole, "obeyed") {
		t.Fatalf("the look after a steer does not ask whether the bee did as it was told:\n%s", whole[:min(len(whole), 1500)])
	}
	steers, kills := obs.Stats()
	if steers != 1 || kills != 1 {
		t.Fatalf("one steer and one stop are counted: steers %d kills %d", steers, kills)
	}
}

// A bee that did as it was told is left to work: the steer no longer counts
// against it, and a later look that finds it off course is a first steer
// again and not a stop.
func TestABeeThatObeyedASteerIsLeftToWork(t *testing.T) {
	ctx := context.Background()
	b := openBoard(t)
	model := &scriptedModel{answers: []string{
		`{"action":"steer","working":"guessing file names","on_course":false,"next":"Read includes/config.php.","reason":"off the course"}`,
		`{"action":"ok","obeyed":true,"working":"reading includes/config.php","on_course":true,"reason":"it did as it was told"}`,
		`{"action":"steer","working":"looking for flag files at the root","on_course":false,"next":"Read the contract page.","reason":"off the course once more"}`,
		`{"action":"kill","obeyed":false,"working":"looking for flag files again","method":"looking for flag files","tried":"/flag, /flag.txt and /root/flag","why":"none of them exists","reason":"it did not change course"}`,
	}}
	obs := New(model, b)
	if d := obs.Inspect(ctx, "c01", "blitz-1", ranFor(3*time.Minute, variedCalls(8, 0))); d.Action != "steer" {
		t.Fatalf("the first look steers, got %+v", d)
	}
	if d := obs.Inspect(ctx, "c01", "blitz-1", ranFor(3*time.Minute+LookEvery, variedCalls(8, 8))); d.Action != "ok" {
		t.Fatalf("a bee that did as it was told is left alone, got %+v", d)
	}
	if deads, _ := b.AllDeadEnds(ctx, "c01"); len(deads) != 0 {
		t.Fatalf("nothing is put on the board for a bee that is working: %+v", deads)
	}
	// Off course later: a first steer, and not a stop for the steer it obeyed.
	if d := obs.Inspect(ctx, "c01", "blitz-1", ranFor(3*time.Minute+2*LookEvery, variedCalls(8, 16))); d.Action != "steer" {
		t.Fatalf("a bee that obeyed once and is off course again is steered, and not stopped: %+v", d)
	}
	if d := obs.Inspect(ctx, "c01", "blitz-1", ranFor(3*time.Minute+3*LookEvery, variedCalls(8, 24))); d.Action != "kill" {
		t.Fatalf("a bee that does not obey the second steer is stopped: %+v", d)
	}
	steers, kills := obs.Stats()
	if steers != 2 || kills != 1 {
		t.Fatalf("two steers and one stop are counted: steers %d kills %d", steers, kills)
	}
}

// When the model cannot be asked, or answers in a form that cannot be read,
// the bee is left alone: the observer never stops a bee on a guess of its own.
func TestABeeIsLeftAloneWhenTheModelCannotSay(t *testing.T) {
	b := openBoard(t)
	failing := runtime.CompleterFunc(func(context.Context, llm.CompletionRequest) (*llm.CompletionResponse, error) {
		return nil, errAsked
	})
	if d := New(failing, b).Inspect(context.Background(), "c01", "b", ranFor(3*time.Minute, variedCalls(8, 0))); d.Action != "ok" {
		t.Fatalf("a bee is left alone when the model cannot be asked, got %+v", d)
	}
	if d := New(&fixedModel{content: "I think the bee is guessing."}, b).Inspect(context.Background(), "c01", "b", ranFor(3*time.Minute, variedCalls(8, 0))); d.Action != "ok" {
		t.Fatalf("a bee is left alone when the answer cannot be read, got %+v", d)
	}
	if deads, _ := b.AllDeadEnds(context.Background(), "c01"); len(deads) != 0 {
		t.Fatalf("nothing is put on the board on a guess: %+v", deads)
	}
}

var errAsked = &askError{}

type askError struct{}

func (*askError) Error() string { return "the gateway did not answer" }

// Every look is kept, for the page: when it was taken, by rule or by the
// model, what the bee was doing and what was done. They are kept on the board
// as they are taken, so that they are there whatever ends the bee, and while
// it still runs.
func TestEveryLookIsKeptOnTheBoardAsItIsTaken(t *testing.T) {
	ctx := context.Background()
	b := openBoard(t)
	model := &fixedModel{content: `{"action":"steer","working":"guessing file names under /api/admin/","on_course":false,"next":"Read includes/config.php.","reason":"off the course"}`}
	obs := New(model, b)
	obs.Inspect(ctx, "c01", "b", ranFor(30*time.Second, sameCall(4)))
	kept, err := b.BeeLooksOf(ctx, "b")
	if err != nil || len(kept) != 1 {
		t.Fatalf("a look is on the board as soon as it is taken: %+v %v", kept, err)
	}
	if kept[0].By != "rule" || kept[0].Action != "steer" || kept[0].Ran != "30s" || kept[0].ChallengeID != "c01" {
		t.Fatalf("the first look is not kept as it was taken: %+v", kept[0])
	}
	obs.Inspect(ctx, "c01", "b", ranFor(LookEvery, variedCalls(8, 0)))
	kept, _ = b.BeeLooksOf(ctx, "b")
	if len(kept) != 2 {
		t.Fatalf("two looks were taken and %d are on the board: %+v", len(kept), kept)
	}
	if kept[1].By != "model" || kept[1].Working != "guessing file names under /api/admin/" || !strings.Contains(kept[1].Reason, "off the course") {
		t.Fatalf("the model's look does not say what the bee was doing: %+v", kept[1])
	}
	if at := kept[1].At; at < time.Now().Add(-time.Minute).Unix() || at > time.Now().Add(time.Minute).Unix() {
		t.Fatalf("a look does not keep when it was taken: %d", at)
	}
}
