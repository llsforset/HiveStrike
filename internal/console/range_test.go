package console

import (
	"context"
	"net/http"
	"strings"
	"testing"
)

// The page's view of the range. The console only carries what the engine
// gives it: it reads no range itself, and it takes a flag out of what it
// carries like out of every other text.

// fixedRange is an engine's range view, set by the test.
type fixedRange struct {
	view RangeView
	// progress is what the engine holds about the flags of each challenge.
	progress map[string][2]int
}

func (f fixedRange) Range(context.Context) RangeView { return f.view }

func (f fixedRange) FlagProgress(_ context.Context, id string) (taken, total int, listed bool) {
	p, listed := f.progress[id]
	return p[0], p[1], listed
}

func (f fixedRange) TargetState(context.Context, string) string { return "" }

// A console with no range answers an empty view, and says so with a 200: the
// page of an engine without a range shows no range, and is still online.
func TestARangeReadWithoutARangeIsEmpty(t *testing.T) {
	b := consoleBoard(t)
	c := New(b, nil)
	base := startConsoleWith(t, c)
	resp, body := get(t, base+"/api/range")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status=%d body=%s", resp.StatusCode, body)
	}
	if !strings.Contains(body, `"name":""`) || strings.Contains(body, `"targets":null`) {
		t.Fatalf("an engine without a range answers an empty view, got %s", body)
	}
}

// The view is carried to the page as the engine wrote it: the numbers, the
// targets and their addresses, and the deadline.
func TestTheRangeViewIsCarriedToThePage(t *testing.T) {
	b := consoleBoard(t)
	view := RangeView{
		Name: "tsecbench", Lifecycle: true, Challenges: 7, Completed: 2, Flags: 9, FlagsTaken: 4,
		Slots: 3, Started: 2, Waiting: 1,
		Targets: []RangeTarget{
			{ID: "web-01", Title: "The login form", State: "available", Addresses: []string{"http://10.0.0.5:8080/"}},
			{ID: "pwn-02", Title: "Stack soup", State: "pending"},
			{ID: "web-03", Title: "Uploads", State: "waiting"},
		},
		Deadline: 21600, EndsAt: 1800000000, SecondsLeft: 5000, Hints: "last_resort", CapturePath: false, Penalises: true,
	}
	c := New(b, nil)
	c.SetRange(fixedRange{view: view})
	base := startConsoleWith(t, c)
	resp, body := get(t, base+"/api/range")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status=%d body=%s", resp.StatusCode, body)
	}
	for _, want := range []string{
		`"name":"tsecbench"`, `"challenges":7`, `"completed":2`, `"flags":9`, `"flags_taken":4`,
		`"slots":3`, `"started":2`, `"waiting":1`, `"state":"waiting"`, `"state":"pending"`,
		// A target that waits has no address, and says so with an empty list
		// rather than nothing: the page reads its length.
		`"title":"Uploads","state":"waiting","addresses":[]`,
		`http://10.0.0.5:8080/`, `"deadline_sec":21600`, `"seconds_left":5000`,
		`"hints":"last_resort"`, `"capture_path":false`, `"penalises":true`, `"over":false`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the range view must carry %s, got %s", want, body)
		}
	}
}

// The view carries the title of a challenge and its addresses, which are text
// of the range. A flag in either does not leave the engine.
func TestARangeViewCarriesNoFlag(t *testing.T) {
	b := consoleBoard(t)
	view := RangeView{Name: "tsecbench", Targets: []RangeTarget{
		{ID: "web-01", Title: "flag{in_a_range_title}", State: "available", Addresses: []string{"http://flag{in_an_address}:80/"}},
	}}
	c := New(b, nil)
	c.SetRange(fixedRange{view: view})
	base := startConsoleWith(t, c)
	_, body := get(t, base+"/api/range")
	if strings.Contains(body, "flag{in_a_range_title}") || strings.Contains(body, "flag{in_an_address}") {
		t.Fatalf("a flag in the range view leaves the engine: %s", body)
	}
	if !strings.Contains(body, "[flag]") {
		t.Fatalf("the title is still shown, with the flag taken out: %s", body)
	}
}

// The targets are listed with the started ones first and the waiting ones
// after, each by challenge id.
func TestRangeTargetsAreListedStartedFirst(t *testing.T) {
	targets := []RangeTarget{
		{ID: "c3", State: "waiting"}, {ID: "c9", State: "available"}, {ID: "c1", State: "pending"}, {ID: "c2", State: "waiting"},
	}
	rangeChallengeOrder(targets)
	got := make([]string, len(targets))
	for i, tg := range targets {
		got[i] = tg.ID + ":" + tg.State
	}
	want := "c1:pending c9:available c2:waiting c3:waiting"
	if strings.Join(got, " ") != want {
		t.Fatalf("targets are listed started first, got %s", strings.Join(got, " "))
	}
}

// A challenge the range counts flags for shows how many were taken of how
// many, beside a status that says only that one was. One the range does not
// list shows no count, and a console with no range shows none at all.
func TestAChallengeShowsTheFlagsTheRangeCounts(t *testing.T) {
	b := storyBoard(t)
	c := New(b, nil)
	c.SetRange(fixedRange{progress: map[string][2]int{"web-01": {1, 3}}})
	base := startConsoleWith(t, c)
	_, list := get(t, base+"/api/challenges")
	if !strings.Contains(list, `"id":"web-01","title"`) {
		t.Fatalf("the board's challenge is not in the list: %s", list)
	}
	// The view of one challenge runs to the next one, or to the end.
	row := list
	if i := strings.Index(list, `"id":"web-01"`); i >= 0 {
		row = list[i:]
	}
	if j := strings.Index(row[1:], `{"id":`); j >= 0 {
		row = row[:j+1]
	}
	if !strings.Contains(row, `"flags":3,"flags_taken":1`) {
		t.Fatalf("web-01 has 3 flags and 1 was taken, got %s", row)
	}
	// Another challenge of the board, one the range does not list: no count.
	if strings.Contains(list, `"flags":`) && strings.Count(list, `"flags":`) != 1 {
		t.Fatalf("only the listed challenge carries a count: %s", list)
	}
	_, one := get(t, base+"/api/challenges/web-01")
	if !strings.Contains(one, `"flags":3,"flags_taken":1`) {
		t.Fatalf("the detail carries the same count: %s", one)
	}
	// A listed challenge with nothing taken yet says 0, and not nothing: the
	// page reads a number and shows "0 / n".
	c.SetRange(fixedRange{progress: map[string][2]int{"web-01": {0, 3}}})
	_, zero := get(t, base+"/api/challenges/web-01")
	if !strings.Contains(zero, `"flags":3,"flags_taken":0`) {
		t.Fatalf("a listed challenge with no flag taken says 0: %s", zero)
	}
	// With no range at all the same board answers no count.
	c2 := New(b, nil)
	base2 := startConsoleWith(t, c2)
	_, plain := get(t, base2+"/api/challenges")
	if strings.Contains(plain, `"flags":`) {
		t.Fatalf("a console with no range shows no flag count: %s", plain)
	}
}
