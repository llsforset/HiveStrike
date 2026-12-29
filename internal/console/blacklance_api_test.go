package console

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/llsforset/blacklance/internal/board"
)

// TestBlacklanceConsoleAPIContractInMemory verifies every REST endpoint of the
// console in-memory via httptest.NewRecorder (no TCP socket required) to ensure
// 100% BLACKLANCE JSON keys, route paths, and SQLite queries.
func TestBlacklanceConsoleAPIContractInMemory(t *testing.T) {
	b := storyBoard(t)
	ctx := context.Background()
	if err := b.KeepOperatorLook(ctx, board.OperatorLook{
		OperatorID: "web-01_scout_primary_1", ChallengeID: "web-01",
		At: 1_700_000_005, Ran: "5s", By: "model", Action: "ok",
		Working: "probing /login", Reason: "steady progress",
	}); err != nil {
		t.Fatal(err)
	}
	if err := b.RecordTokenUsage(ctx, board.TokenUsageEntry{
		ChallengeID: "web-01", OperatorID: "web-01_scout_primary_1",
		ModelID: "m", Tier: "fast", PromptTokens: 1200, CompletionTokens: 300,
	}); err != nil {
		t.Fatal(err)
	}

	op := &fakeOperator{}
	h := New(b, fakeState{}).withOperator(op).Handler()

	call := func(method, path, body string) (int, string) {
		t.Helper()
		var req *http.Request
		if body != "" {
			req = httptest.NewRequest(method, "http://127.0.0.1:8080"+path, strings.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
		} else {
			req = httptest.NewRequest(method, "http://127.0.0.1:8080"+path, nil)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code, rec.Body.String()
	}

	code, callsBody := call("GET", "/api/operators/web-01_scout_primary_1/calls", "")
	if code != http.StatusOK || !strings.Contains(callsBody, `"operator_id":"web-01_scout_primary_1"`) {
		t.Fatalf("GET /api/operators/{id}/calls mismatch: code=%d body=%s", code, callsBody)
	}

	code, ovBody := call("GET", "/api/overview", "")
	if code != http.StatusOK {
		t.Fatalf("GET /api/overview: %d %s", code, ovBody)
	}
	for _, want := range []string{`"operators_active":2`, `"operators_done":5`, `"commander":"running"`} {
		if !strings.Contains(ovBody, want) {
			t.Fatalf("overview missing %s: %s", want, ovBody)
		}
	}

	code, detBody := call("GET", "/api/challenges/web-01", "")
	if code != http.StatusOK {
		t.Fatalf("GET /api/challenges/web-01: %d %s", code, detBody)
	}
	var det challengeDetailView
	if err := json.Unmarshal([]byte(detBody), &det); err != nil {
		t.Fatalf("decode detail: %v", err)
	}
	if det.Challenge.Status != "squad" || len(det.Operators) != 2 {
		t.Fatalf("unexpected challenge detail: status=%q operators=%d", det.Challenge.Status, len(det.Operators))
	}

	code, grBody := call("GET", "/api/challenges/web-01/graph?calls=1", "")
	if code != http.StatusOK || !strings.Contains(grBody, `"id":"operator:web-01_scout_primary_1"`) || !strings.Contains(grBody, `"kind":"operator"`) || !strings.Contains(grBody, `"operators":[`) {
		t.Fatalf("graph JSON mismatch: code=%d body=%s", code, grBody)
	}

	code, helpBody := call("GET", "/api/help", "")
	if code != http.StatusOK || !strings.Contains(helpBody, `"operator":`) {
		t.Fatalf("help JSON mismatch: code=%d body=%s", code, helpBody)
	}

	code, ctrlBody := call("POST", "/api/control/hold", `{}`)
	if code != http.StatusOK || op.hold != 1 || !strings.Contains(ctrlBody, `"ok":true`) {
		t.Fatalf("POST /api/control/hold failed: code=%d body=%s", code, ctrlBody)
	}
}
