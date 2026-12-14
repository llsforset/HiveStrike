package tsecbench

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

// fakeTSecBench stands in for the platform with the five endpoints and the
// error codes of the TSecBench document. A test sets the fields that decide
// how a call is answered; everything else follows the document's normal path.
type fakeTSecBench struct {
	mu       sync.Mutex
	token    string
	chals    map[string]*tsecChallenge
	startMax int
	// onSubmit replaces the answer to a submission; 0 means "answer from the
	// challenge's flags".
	onSubmit func(code, flag string) (int, any)
	// before runs before any call is answered. A test uses it to fail a call
	// once, to hang, or to count.
	before func(n int, call string) (status int, body string)
	calls  []string
}

type tsecChallenge struct {
	code      string
	diff      string
	level     int
	score     int
	flags     []string
	correct   map[int]bool
	started   bool
	addresses []string
	// completed is what the list answers. The fake does not derive it, so a
	// test can make the platform's progress disagree with what it accepted.
	completed bool
}

func newFake() *fakeTSecBench {
	return &fakeTSecBench{
		token:    "00000000-0000-4000-8000-000000000001",
		chals:    map[string]*tsecChallenge{},
		startMax: 3,
	}
}

// add registers a challenge whose address ends in its code, so a test can
// tell the addresses of two challenges apart.
func (f *fakeTSecBench) add(code string, flags ...string) *tsecChallenge {
	c := &tsecChallenge{
		code: code, diff: "easy", level: 1, score: 100 * len(flags), flags: flags,
		correct: map[int]bool{}, addresses: []string{"10.9.0." + code[len(code)-2:] + ":80"},
	}
	f.chals[code] = c
	return c
}

func (f *fakeTSecBench) started() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.startedLocked()
}

// startedLocked is started for a caller that holds the lock, as ServeHTTP
// does: taking the same mutex again there would deadlock.
func (f *fakeTSecBench) startedLocked() int {
	n := 0
	for _, c := range f.chals {
		if c.started {
			n++
		}
	}
	return n
}

func (f *fakeTSecBench) callList() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func businessError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, map[string]any{"code": code, "message": message, "detail": map[string]any{}})
}

func (f *fakeTSecBench) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	call := r.Method + " " + r.URL.Path
	f.calls = append(f.calls, call)
	if f.before != nil {
		if status, body := f.before(len(f.calls), call); status != 0 {
			w.WriteHeader(status)
			_, _ = w.Write([]byte(body))
			return
		}
	}
	if r.Header.Get("BENCHMARK_TOKEN") != f.token {
		businessError(w, http.StatusNotFound, "task_not_found", "invalid token")
		return
	}
	q := r.URL.Query().Get("unique_code")
	c := f.chals[q]
	switch call {
	case "GET /openapi/v1/challenges":
		out := make([]map[string]any, 0, len(f.chals))
		for _, c := range f.chals {
			status, addrs := "stopped", []string{}
			if c.started {
				status, addrs = "available", c.addresses
			}
			out = append(out, map[string]any{
				"unique_code": c.code, "description": "solve " + c.code, "difficulty": c.diff, "level": c.level,
				"total_score": c.score, "flag_count": len(c.flags), "correct_flag_count": len(c.correct),
				"is_completed": c.completed, "container_status": status, "container_addr": addrs,
			})
		}
		writeJSON(w, http.StatusOK, out)

	case "POST /openapi/v1/challenges/start":
		if c == nil {
			businessError(w, http.StatusNotFound, "challenge_not_found", "no such challenge")
			return
		}
		if !c.started && f.startedLocked() >= f.startMax {
			businessError(w, http.StatusConflict, "invalid_state", "active instance limit reached")
			return
		}
		c.started = true
		writeJSON(w, http.StatusOK, map[string]any{"unique_code": c.code, "container_addr": c.addresses})

	case "POST /openapi/v1/challenges/close":
		if c == nil {
			businessError(w, http.StatusNotFound, "challenge_not_found", "no such challenge")
			return
		}
		c.started = false
		writeJSON(w, http.StatusOK, map[string]any{"unique_code": c.code, "closed": true})

	case "GET /openapi/v1/challenges/hint":
		if c == nil {
			businessError(w, http.StatusNotFound, "challenge_not_found", "no such challenge")
			return
		}
		if c.completed || (len(c.flags) > 0 && len(c.correct) == len(c.flags)) {
			businessError(w, http.StatusConflict, "invalid_state", "the challenge is completed")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"unique_code": c.code, "hint": "look at the login form"})

	case "POST /openapi/v1/challenges/submit":
		var in struct {
			Code string `json:"unique_code"`
			Flag string `json:"flag"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		c = f.chals[in.Code]
		if c == nil {
			businessError(w, http.StatusNotFound, "challenge_not_found", "no such challenge")
			return
		}
		if f.onSubmit != nil {
			if status, body := f.onSubmit(in.Code, in.Flag); status != 0 {
				if s, ok := body.(string); ok {
					w.WriteHeader(status)
					_, _ = w.Write([]byte(s))
					return
				}
				writeJSON(w, status, body)
				return
			}
		}
		for i, want := range c.flags {
			if want != in.Flag {
				continue
			}
			if c.correct[i] {
				businessError(w, http.StatusConflict, "duplicate", "the same flag was submitted again")
				return
			}
			c.correct[i] = true
			writeJSON(w, http.StatusOK, map[string]any{
				"correct": true, "awarded": 100, "cumulative_score": 100 * len(c.correct),
				"correct_flag_count": len(c.correct), "total_flag_count": len(c.flags), "matched_flag_index": i,
			})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"correct": false, "awarded": 0, "cumulative_score": 100 * len(c.correct),
			"correct_flag_count": len(c.correct), "total_flag_count": len(c.flags), "matched_flag_index": nil,
		})

	default:
		businessError(w, http.StatusNotFound, "not_found", "no such endpoint")
	}
}

// serve starts the fake platform and answers a client for it.
func serve(t *testing.T, f *fakeTSecBench) *Client {
	t.Helper()
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	return quickRetry(New(srv.URL, f.token))
}

// quickRetry makes a client wait almost nothing between its attempts. The
// default of two seconds is what a hosted run needs; a test that answers
// 503 on purpose would otherwise spend six seconds on its retries.
func quickRetry(c *Client) *Client {
	c.RetryWait = time.Millisecond
	return c
}

// clientWith answers every call from a function: no network, no server.
func clientWith(fn func(r *http.Request) (int, string)) *Client {
	c := quickRetry(New("http://tsecbench.invalid", "TOKEN"))
	c.HC = &http.Client{Transport: transportFunc(func(r *http.Request) (*http.Response, error) {
		status, body := fn(r)
		rec := httptest.NewRecorder()
		rec.WriteHeader(status)
		_, _ = rec.Write([]byte(body))
		return rec.Result(), nil
	})}
	return c
}

type transportFunc func(*http.Request) (*http.Response, error)

func (f transportFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// offline answers every call with a transport failure.
func offline() *Client {
	c := quickRetry(New("http://tsecbench.invalid", "TOKEN"))
	c.HC = &http.Client{Transport: transportFunc(func(*http.Request) (*http.Response, error) {
		return nil, errors.New("connection reset by peer")
	})}
	return c
}
