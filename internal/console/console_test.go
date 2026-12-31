package console

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/llsforset/blacklance/internal/board"
)

func TestConsoleOverviewAndChallengeDetailEndpoints(t *testing.T) {
	ctx := context.Background()
	b, err := board.Open(filepath.Join(t.TempDir(), "console.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer b.Close()

	_ = b.UpsertChallenge(ctx, board.Challenge{
		ID: "c01", Title: "Demo Web", Description: "Test target",
		TargetEndpoints: []string{"http://10.0.1.5:8080"}, Track: board.TrackWeb, Status: board.StatusSquad,
	})
	artID, _ := b.AddArtifact(ctx, board.Artifact{ChallengeID: "c01", Kind: "command_output", FilePath: "/tmp/out.txt"})
	_, _ = b.AddFact(ctx, board.Fact{
		ChallengeID: "c01", Kind: "vuln", Title: "Confirmed SQLi", Summary: "Works with flag{secret_should_hide}",
		EvidenceArtifactID: artID, CreatorOperator: "operator-1",
	})
	_, _ = b.RecordProbeAttempt(ctx, board.ProbeAttempt{
		WorkspaceID: "c01", Target: "/login", Action: "tested default creds", Observed: "401", OperatorID: "operator-1",
	})
	_ = b.StartOperatorRun(ctx, board.OperatorRun{
		ID: "operator-1", ChallengeID: "c01", Role: "operator", Tier: "code", StartedAt: time.Now().Unix(),
	})

	c := New(b, nil)
	h := c.Handler()

	// 1. Overview endpoint returns cleanly.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/overview", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/overview status=%d body=%s", rec.Code, rec.Body.String())
	}

	// 2. Challenge detail exposes Vault + Attempts + Facts and redacts flags.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/challenges/c01", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/challenges/c01 status=%d body=%s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if strings.Contains(body, "flag{secret_should_hide}") {
		t.Fatalf("flag leaked in console response: %s", body)
	}
	var detail map[string]any
	if err := json.Unmarshal([]byte(body), &detail); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if _, ok := detail["attempts"]; !ok {
		t.Fatalf("missing attempts field in detail: %s", body)
	}

	// 3. Password gate blocks unauthenticated API reads when configured.
	c.SetPassword([]byte("s3cr3t"))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/overview", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without password, got %d", rec.Code)
	}
}
