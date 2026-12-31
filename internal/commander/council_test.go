package commander

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/llsforset/blacklance/internal/board"
	"github.com/llsforset/blacklance/internal/llm"
)

type stubCouncilModel struct {
	mu       sync.Mutex
	profiles []string
}

func (m *stubCouncilModel) Complete(_ context.Context, req llm.CompletionRequest) (*llm.CompletionResponse, error) {
	m.mu.Lock()
	m.profiles = append(m.profiles, req.PinnedProfileID)
	m.mu.Unlock()
	if strings.Contains(req.OperatorID, SeatThesis) {
		return &llm.CompletionResponse{Content: `{"target":"10.0.1.5:8080/api","title":"Verify CSRF token reuse on /api","approach":"Fetch fresh CSRF cookie before submitting payload."}`}, nil
	}
	return &llm.CompletionResponse{Content: `{"target":"10.0.1.5:8081/metrics","title":"Probe secondary admin port 8081","approach":"Inspect metrics endpoint for internal routes."}`}, nil
}

func TestTwoSeatDialecticCouncilInjectsOrthogonalIntel(t *testing.T) {
	ctx := context.Background()
	b := openBoard(t)
	ch := board.Challenge{ID: "c-hard", Title: "Stalled Web", TargetEndpoints: []string{"http://10.0.1.5:8080"}}
	_ = b.UpsertChallenge(ctx, ch)

	model := &stubCouncilModel{}
	angles := RunDialecticCouncil(ctx, model, b, ch, []string{"prof-a", "prof-b"})
	if len(angles) != 2 {
		t.Fatalf("expected 2 dialectic council angles, got %+v", angles)
	}
	sigs, err := b.ActiveSignals(ctx, "c-hard", time.Now(), 0)
	if err != nil || len(sigs) != 2 {
		t.Fatalf("expected 2 injected council_angle Intel signals, got %+v (err=%v)", sigs, err)
	}
	for _, s := range sigs {
		if s.Kind != board.SigCouncilAngle || s.PriorityBase < 3.0 {
			t.Fatalf("unexpected injected signal: %+v", s)
		}
	}
	if len(model.profiles) != 2 {
		t.Fatalf("expected 2 profile calls, got %v", model.profiles)
	}
}
