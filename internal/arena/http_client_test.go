package arena

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/llsforset/blacklance/internal/board"
)

// A platform may answer a wrong flag with 200 and accepted=false, or with a
// 4xx. Both are verdicts on the flag, and a verdict is never retried: every
// retry would be one more wrong submission. A rate limit, a server error or a
// credential problem says nothing about the flag; that stays an error, and the
// flag waits on the ledger for a later attempt.
func TestHTTPClientSeparatesVerdictFromOutage(t *testing.T) {
	cases := []struct {
		name     string
		status   int
		body     string
		accepted bool
		verdict  bool   // refused for good
		outage   bool   // kept for a retry
		reason   string // what the ledger keeps as the platform's answer
	}{
		{"accepted", 200, `{"accepted":true,"message":"ok"}`, true, false, false, "ok"},
		{"wrong flag", 200, `{"accepted":false,"message":"flag{candidate} is not the flag"}`, false, true, false, "is not the flag"},
		{"bad request", 400, `{"message":"unknown flag format"}`, false, true, false, `http 400: {"message":"unknown flag format"}`},
		{"conflict", 409, `{"message":"already submitted"}`, false, true, false, `http 409: {"message":"already submitted"}`},
		{"unprocessable", 422, ``, false, true, false, "http 422:"},
		{"rate limited", 429, `slow down`, false, false, true, ""},
		{"timeout", 408, ``, false, false, true, ""},
		{"token expired", 401, `unauthorized`, false, false, true, ""},
		{"forbidden", 403, `forbidden`, false, false, true, ""},
		{"server error", 503, `<html>down</html>`, false, false, true, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var sends int
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				sends++
				if r.Method != http.MethodPost || r.URL.Path != "/api/v1/flags" || r.Header.Get("Authorization") != "Bearer TOKEN" {
					t.Errorf("unexpected request %s %s auth=%q", r.Method, r.URL.Path, r.Header.Get("Authorization"))
				}
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()

			b, err := board.Open(filepath.Join(t.TempDir(), "lance.db"))
			if err != nil {
				t.Fatalf("Open: %v", err)
			}
			defer b.Close()
			ledger := NewFlagLedger(b, NewHTTPClient(srv.URL, "TOKEN"))
			accepted, err := ledger.RecordAndSubmit(context.Background(), "c01", "flag{candidate}", "art_1")
			switch {
			case tc.outage && err == nil:
				t.Fatal("an outage must come back as an error")
			case !tc.outage && err != nil:
				t.Fatalf("a verdict must not come back as an error: %v", err)
			case accepted != tc.accepted:
				t.Fatalf("accepted=%v, want %v", accepted, tc.accepted)
			}

			var status, lastResponse string
			if err := b.DB().QueryRow(`SELECT status, last_response FROM flag_ledger WHERE flag_value = ?`, "flag{candidate}").Scan(&status, &lastResponse); err != nil {
				t.Fatalf("the flag must be on the ledger: %v", err)
			}
			switch {
			case tc.accepted && status != "accepted":
				t.Fatalf("status=%s", status)
			case tc.verdict && status != "rejected":
				t.Fatalf("a verdict must settle the flag for good, status=%s", status)
			case tc.outage && status != "pending":
				t.Fatalf("after an outage the flag must wait for a retry, status=%s", status)
			}
			if tc.verdict && !strings.Contains(lastResponse, tc.reason) {
				t.Fatalf("the platform's answer must be kept: %q, want it to say %q", lastResponse, tc.reason)
			}
			// A later tick sends a refused flag nowhere.
			if err := ledger.RetryPending(context.Background(), 16); err != nil {
				t.Fatalf("RetryPending: %v", err)
			}
			if tc.verdict && sends != 1 {
				t.Fatalf("a refused flag was sent %d times", sends)
			}
		})
	}
}

// A failed request names the status and what the platform said, which is what
// an operator needs on the day the real endpoints are wired up.
func TestFailedRequestShowsWhatThePlatformSaid(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":"no such route: /api/v1/challenges"}`))
	}))
	defer srv.Close()

	_, err := NewHTTPClient(srv.URL, "").ListChallenges(context.Background())
	if err == nil || !strings.Contains(err.Error(), "404") || !strings.Contains(err.Error(), "no such route") {
		t.Fatalf("the error should carry the status and the body, got %v", err)
	}
	var he *httpError
	if !errors.As(err, &he) || he.Status != http.StatusNotFound {
		t.Fatalf("the error should be an *httpError with its status, got %T", err)
	}
}
