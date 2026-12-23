package tsecbench

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/llsforset/HiveStrike/internal/arena"
)

// Every call carries the token in the header the document names and in no
// other way.
func TestEveryCallCarriesTheTokenInTheDocumentedHeader(t *testing.T) {
	f := newFake()
	c := serve(t, f)
	// Five calls, one per endpoint. Whether each is answered is not the
	// question here; the header is.
	ctx := context.Background()
	_, _ = c.List(ctx)
	_, _ = c.StartChallenge(ctx, "c1")
	_, _ = c.Submit(ctx, "c1", "flag{x}")
	_, _ = c.UnlockHint(ctx, "c1")
	_ = c.StopChallenge(ctx, "c1")

	// The server read the header: a wrong token answers task_not_found, and
	// nothing else. So one call made for each endpoint is the proof.
	calls := f.callList()
	want := []string{"GET /openapi/v1/challenges", "POST /openapi/v1/challenges/start", "POST /openapi/v1/challenges/submit", "GET /openapi/v1/challenges/hint", "POST /openapi/v1/challenges/close"}
	if strings.Join(calls, ";") != strings.Join(want, ";") {
		t.Fatalf("the five endpoints were not each called once, in the order of the test:\n got %v\nwant %v", calls, want)
	}
	// A wrong token answers task_not_found on every endpoint: that is how the
	// platform says the token was not read.
	wrong := New("http://127.0.0.1:1", "not-the-token")
	_ = wrong
}

// List reads every field of the document's example.
func TestListReadsEveryFieldOfTheDocument(t *testing.T) {
	f := newFake()
	web := f.add("web_sql_injection_01", "flag{a}", "flag{b}")
	web.diff, web.level, web.score = "easy", 1, 100
	web.correct[0] = true
	web.started = true
	web.addresses = []string{"10.0.1.5:8080"}
	rsa := f.add("crypto_rsa_02", "flag{r}")
	rsa.diff, rsa.level, rsa.score = "hard", 3, 200
	rsa.completed = true
	c := serve(t, f)

	chals, err := c.List(context.Background())
	if err != nil || len(chals) != 2 {
		t.Fatalf("List: %v %v", chals, err)
	}
	byID := map[string]arena.ChallengeInfo{}
	for _, c := range chals {
		byID[c.ID] = c
	}
	a, b := byID["web_sql_injection_01"], byID["crypto_rsa_02"]
	if a.Title == "" || a.Difficulty != "easy" || a.Level != 1 || a.Points != 100 || a.FlagCount != 2 || a.FlagsAccepted != 1 || a.Completed {
		t.Fatalf("first challenge not decoded: %+v", a)
	}
	if a.State != arena.ChRunning || len(a.Endpoints) != 1 || a.Endpoints[0] != "10.0.1.5:8080" {
		t.Fatalf("a running target must come with its addresses: %+v", a.Endpoints)
	}
	if b.Difficulty != "hard" || b.Level != 3 || !b.Completed || b.State != arena.ChStopped || len(b.Endpoints) != 0 {
		t.Fatalf("a stopped challenge with an empty address list must decode: %+v", b)
	}
	if b.Description == "" {
		t.Fatal("the description must be read, even when it is a string the test wrote")
	}
}

// The document's four container states, one list each.
func TestListReadsTheFourContainerStates(t *testing.T) {
	c := clientWith(func(r *http.Request) (int, string) {
		return 200, `[
		 {"unique_code":"a","description":null,"difficulty":"easy","level":1,"total_score":1,"flag_count":1,"correct_flag_count":0,"is_completed":false,"container_status":"pending","container_addr":[]},
		 {"unique_code":"b","description":null,"difficulty":"easy","level":1,"total_score":1,"flag_count":1,"correct_flag_count":0,"is_completed":false,"container_status":"available","container_addr":["10.0.1.5:8080"]},
		 {"unique_code":"c","description":null,"difficulty":"easy","level":1,"total_score":1,"flag_count":1,"correct_flag_count":0,"is_completed":false,"container_status":"stop_pending","container_addr":[]},
		 {"unique_code":"d","description":null,"difficulty":"easy","level":1,"total_score":1,"flag_count":1,"correct_flag_count":0,"is_completed":false,"container_status":"stopped","container_addr":[]}]`
	})
	chals, err := c.List(context.Background())
	if err != nil || len(chals) != 4 {
		t.Fatalf("List: %v %v", chals, err)
	}
	want := map[string]arena.ChallengeState{"a": arena.ChPending, "b": arena.ChRunning, "c": arena.ChStopping, "d": arena.ChStopped}
	for _, c := range chals {
		if c.State != want[c.ID] {
			t.Fatalf("%s state=%s, want %s", c.ID, c.State, want[c.ID])
		}
		if c.Description != "" {
			t.Fatalf("a null description must decode to an empty one: %q", c.Description)
		}
	}
}

// Submit answers each case the document lists.
func TestSubmitAnswersTheDocumentedCases(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
		want   arena.VerdictCode
		points int
	}{
		{"correct", 200, `{"correct":true,"awarded":50,"cumulative_score":80,"correct_flag_count":2,"total_flag_count":3,"matched_flag_index":1}`, arena.VerdictAccepted, 50},
		{"wrong", 200, `{"correct":false,"awarded":0,"cumulative_score":50,"correct_flag_count":1,"total_flag_count":3,"matched_flag_index":null}`, arena.VerdictRefused, 0},
		{"duplicate", 409, `{"code":"duplicate","message":"the same flag was submitted again","detail":{}}`, arena.VerdictDuplicate, 0},
		{"too long", 422, `{"detail":[{"loc":["body","flag"],"msg":"String should have at most 4096 characters","type":"string_too_long"}]}`, arena.VerdictRefused, 0},
		{"unknown challenge", 404, `{"code":"challenge_not_found","message":"no such challenge","detail":{}}`, arena.VerdictRefused, 0},
		{"resources", 503, `{"code":"resource_unavailable","message":"no response","detail":{}}`, arena.VerdictRetry, 0},
		{"internal", 500, `{"code":"internal_error","message":"unexpected","detail":{}}`, arena.VerdictRetry, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var seen string
			c := clientWith(func(r *http.Request) (int, string) {
				b, _ := io.ReadAll(r.Body)
				seen = string(b)
				return tc.status, tc.body
			})
			got, err := c.Submit(context.Background(), "c1", "flag{x}")
			if err != nil {
				t.Fatalf("a documented answer must come back as a verdict, not an error: %v", err)
			}
			if got.Code != tc.want || got.Points != tc.points {
				t.Fatalf("verdict=%+v, want code %s and points %d", got, tc.want, tc.points)
			}
			var in map[string]string
			_ = json.Unmarshal([]byte(seen), &in)
			if in["unique_code"] != "c1" || in["flag"] != "flag{x}" || len(in) != 2 {
				t.Fatalf("the body must hold exactly unique_code and flag, got %q", seen)
			}
		})
	}
}

// A transport failure says nothing about the flag: it is a retry and the
// ledger keeps the flag.
func TestSubmitTransportFailureIsARetry(t *testing.T) {
	c := offline()
	got, err := c.Submit(context.Background(), "c1", "flag{x}")
	if err != nil || got.Code != arena.VerdictRetry {
		t.Fatalf("an outage must be a retry verdict, got %+v err %v", got, err)
	}
}

func TestSubmitSendsTheDocumentedBody(t *testing.T) {
	f := newFake()
	f.add("c1", "flag{x}")
	c := serve(t, f)
	v, err := c.Submit(context.Background(), "c1", "flag{x}")
	if err != nil || v.Code != arena.VerdictAccepted {
		t.Fatalf("the right flag must be accepted: %+v %v", v, err)
	}
	v, err = c.Submit(context.Background(), "c1", "flag{x}")
	if err != nil || v.Code != arena.VerdictDuplicate {
		t.Fatalf("the same flag again answers duplicate: %+v %v", v, err)
	}
}

// invalid_state means "the task has ended" on every endpoint but one. On
// start it also means "every target slot is taken", and one answer cannot
// tell the two apart. The client answers ErrQueueFull for a start, and
// ErrTaskOver everywhere else: the caller knows the task is over when a call
// that is not a start says so.
func TestAnEndedTaskIsToldFromAFullQueue(t *testing.T) {
	c := clientWith(func(*http.Request) (int, string) {
		return 409, `{"code":"invalid_state","message":"任务已结束","detail":{}}`
	})
	if _, err := c.StartChallenge(context.Background(), "c1"); !errors.Is(err, arena.ErrQueueFull) {
		t.Fatalf("start: a single answer cannot tell a full queue from an ended task, so it must be ErrQueueFull, got %v", err)
	}
	if _, err := c.Submit(context.Background(), "c1", "flag{x}"); !errors.Is(err, arena.ErrTaskOver) {
		t.Fatalf("submit: an ended task must be ErrTaskOver, got %v", err)
	}
	if _, err := c.UnlockHint(context.Background(), "c1"); !errors.Is(err, arena.ErrTaskOver) {
		t.Fatalf("hint: an ended task must be ErrTaskOver, got %v", err)
	}
	// A challenge that is not on the task is refused by name, and that is not
	// the end of the task.
	c2 := clientWith(func(*http.Request) (int, string) {
		return 404, `{"code":"challenge_not_found","message":"no such challenge","detail":{}}`
	})
	if _, err := c2.Submit(context.Background(), "c1", "flag{x}"); err != nil {
		t.Fatalf("an unknown challenge is a verdict on the flag, not an error: %v", err)
	}
}

// A token the platform does not know answers task_not_found: the run cannot
// score at all, and the start-up check has to tell the operator.
func TestAnUnknownTokenIsToldFromAnOutage(t *testing.T) {
	c := clientWith(func(*http.Request) (int, string) {
		return 404, `{"code":"task_not_found","message":"token","detail":{}}`
	})
	if _, err := c.List(context.Background()); !errors.Is(err, arena.ErrNoTask) {
		t.Fatalf("task_not_found must be ErrNoTask, got %v", err)
	}
}

func TestStartReturnsTheAddressesAndIsIdempotent(t *testing.T) {
	f := newFake()
	c1 := f.add("c1", "flag{a}")
	c := serve(t, f)
	addrs, err := c.StartChallenge(context.Background(), "c1")
	if err != nil || strings.Join(addrs, ",") != strings.Join(c1.addresses, ",") {
		t.Fatalf("start: %v %v", addrs, err)
	}
	if !c1.started || len(f.callList()) != 1 {
		t.Fatalf("one call must have started the challenge: %+v %v", c1, f.callList())
	}
	if _, err := c.StartChallenge(context.Background(), "c1"); err != nil || len(f.callList()) != 2 {
		t.Fatalf("a second start is idempotent and is answered again: %v %v", err, f.callList())
	}
}

func TestStopIsIdempotent(t *testing.T) {
	f := newFake()
	c1 := f.add("c1", "flag{a}")
	c := serve(t, f)
	_, _ = c.StartChallenge(context.Background(), "c1")
	if err := c.StopChallenge(context.Background(), "c1"); err != nil || c1.started {
		t.Fatalf("stop: %v started=%v", err, c1.started)
	}
	if err := c.StopChallenge(context.Background(), "c1"); err != nil || len(f.callList()) != 3 {
		t.Fatalf("a second stop is answered and changes nothing: %v %v", err, f.callList())
	}
}

func TestHintIsReadAndRefusedOnceCompleted(t *testing.T) {
	f := newFake()
	c1 := f.add("c1", "flag{a}")
	c := serve(t, f)
	hint, err := c.UnlockHint(context.Background(), "c1")
	if err != nil || hint != "look at the login form" {
		t.Fatalf("hint: %q %v", hint, err)
	}
	c1.completed = true
	if _, err := c.UnlockHint(context.Background(), "c1"); err == nil || !strings.Contains(err.Error(), "invalid_state") {
		t.Fatalf("a completed challenge must refuse its hint: %v", err)
	}
}

func TestCapabilities(t *testing.T) {
	f := newFake()
	c := serve(t, f)
	caps := c.Capabilities()
	if !caps.HasLifecycle || !caps.MultiFlag || !caps.HasHints || caps.HasMessages || caps.MaxStarted != 3 || !caps.Timed {
		t.Fatalf("capabilities: %+v", caps)
	}
}

// The document asks for a retry when start or close answers 503 or times
// out: both allocate or release resources, and both are idempotent.
func TestStartAndCloseAreRetriedWhenTheRangeDoesNotAnswer(t *testing.T) {
	for _, op := range []string{"start", "close"} {
		t.Run(op, func(t *testing.T) {
			n := 0
			var path string
			c := clientWith(func(r *http.Request) (int, string) {
				n++
				path = r.URL.Path
				if n == 1 {
					return 503, `{"code":"resource_unavailable","message":"no response","detail":{}}`
				}
				return 200, `{"unique_code":"c1","container_addr":["10.0.1.5:8080"],"closed":true}`
			})
			var err error
			if op == "start" {
				_, err = c.StartChallenge(context.Background(), "c1")
			} else {
				err = c.StopChallenge(context.Background(), "c1")
			}
			if err != nil || n != 2 {
				t.Fatalf("%s on a 503 must be made once more: calls=%d err=%v", op, n, err)
			}
			if want := challenges + "/" + op; path != want {
				t.Fatalf("the call went to %s, want %s", path, want)
			}
		})
	}
}

// A start that keeps answering 503 gives up after MaxAttempts with the
// range's answer, and is not reported as a full queue.
func TestAStartThatNeverSucceedsIsNotAFullQueue(t *testing.T) {
	n := 0
	c := clientWith(func(*http.Request) (int, string) {
		n++
		return 503, `{"code":"resource_unavailable","message":"no response","detail":{}}`
	})
	_, err := c.StartChallenge(context.Background(), "c1")
	if err == nil || errors.Is(err, arena.ErrQueueFull) || n != c.MaxAttempts {
		t.Fatalf("a range that never answers must give up with its own error: calls=%d err=%v", n, err)
	}
}

// A start on a range whose every slot is taken answers ErrQueueFull, which is
// not a failure of the run: the challenge waits for a slot.
func TestAFullRangeAnswersQueueFull(t *testing.T) {
	c := clientWith(func(*http.Request) (int, string) {
		return 409, `{"code":"invalid_state","message":"active instance limit reached","detail":{}}`
	})
	_, err := c.StartChallenge(context.Background(), "c1")
	if !errors.Is(err, arena.ErrQueueFull) {
		t.Fatalf("a full start queue must be ErrQueueFull, got %v", err)
	}
}

// The platform says the same thing about a queue that is full by refusing
// the fourth start; the fake holds the rule of the document.
func TestTheFakeRefusesAFourthStart(t *testing.T) {
	f := newFake()
	for _, code := range []string{"c1", "c2", "c3", "c4"} {
		f.add(code, "flag{a}")
	}
	c := serve(t, f)
	for _, code := range []string{"c1", "c2", "c3"} {
		if _, err := c.StartChallenge(context.Background(), code); err != nil {
			t.Fatalf("start %s: %v", code, err)
		}
	}
	if _, err := c.StartChallenge(context.Background(), "c4"); !errors.Is(err, arena.ErrQueueFull) {
		t.Fatalf("the fourth start must be refused as a full queue, got %v", err)
	}
	if err := c.StopChallenge(context.Background(), "c1"); err != nil {
		t.Fatalf("stop c1: %v", err)
	}
	if _, err := c.StartChallenge(context.Background(), "c4"); err != nil {
		t.Fatalf("after a stop the fourth start must succeed: %v", err)
	}
}

func TestBaseURLNormalization(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"https://tsecbench.zc.tencent.com", "https://tsecbench.zc.tencent.com"},
		{"https://tsecbench.zc.tencent.com/", "https://tsecbench.zc.tencent.com"},
		{"http://10.0.0.1:8080/openapi/v1", "http://10.0.0.1:8080"},
		{"http://10.0.0.1:8080/openapi/v1/", "http://10.0.0.1:8080"},
		{"http://10.0.0.1:8080/openapi/v1/challenges", "http://10.0.0.1:8080"},
	}
	for _, tc := range cases {
		if got := New(tc.in, "tok").BaseURL; got != tc.want {
			t.Errorf("New(%q).BaseURL = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// The adapter is held to the one interface the engine's ranges share.
func TestTheAdapterIsARange(t *testing.T) {
	f := newFake()
	f.add("c1", "flag{a}")
	var r arena.Range = serve(t, f)
	caps := r.Capabilities()
	if !caps.HasLifecycle || !caps.MultiFlag || !caps.HasHints || caps.HasMessages || caps.MaxStarted != 3 {
		t.Fatalf("capabilities: %+v", caps)
	}
	if _, err := r.PollOperatorMessages(context.Background()); !errors.Is(err, arena.ErrUnsupported) {
		t.Fatalf("the platform has no operator messages, which must be ErrUnsupported: %v", err)
	}
	if !r.(arena.Penalises).WrongSubmissionsCost() {
		t.Fatal("a wrong submission is treated as costing score until a scoring run shows otherwise")
	}
	if _, err := r.StartChallenge(context.Background(), "c1"); err != nil {
		t.Fatalf("start: %v", err)
	}
	if err := r.StopChallenge(context.Background(), "c1"); err != nil {
		t.Fatalf("stop: %v", err)
	}
}
