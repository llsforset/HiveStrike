package operators

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/llsforset/blacklance/internal/board"
	"github.com/llsforset/blacklance/internal/config"
	"github.com/llsforset/blacklance/internal/llm"
	"github.com/llsforset/blacklance/internal/runtime"
)

func TestRecordFindingEnforcesArtifactPersistsDAGAndPulsesKeyAssets(t *testing.T) {
	ctx := context.Background()
	b, err := board.Open(filepath.Join(t.TempDir(), "lance.db"))
	if err != nil {
		t.Fatalf("open board: %v", err)
	}
	defer b.Close()

	ch := board.Challenge{ID: "c-stig", Title: "Portal", Track: board.TrackWeb, Status: board.StatusSquad}
	if err := b.UpsertChallenge(ctx, ch); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	artID, err := b.AddArtifact(ctx, board.Artifact{
		ID: "art_real01", ChallengeID: ch.ID, Kind: "command_output", FilePath: "/tmp/out.log", SHA256: "aa", SizeBytes: 12,
	})
	if err != nil {
		t.Fatalf("add artifact: %v", err)
	}

	sr := &SquadRunner{board: b, features: config.DefaultFeatures(), logf: func(string, ...any) {}}
	sr.features.BoardSync = true

	// Under BoardSync, Blitz omits chat_send/chat_read while keeping record_finding;
	// Exploit keeps chat_send/chat_read + record_finding.
	blitzTools := sr.sharedToolsWithFocus(ch, "op_blitz", RoleBlitz, nil)
	for _, tl := range blitzTools {
		if tl.Def().Name == "chat_send" || tl.Def().Name == "chat_read" {
			t.Fatalf("BoardSync blitz must not carry %s", tl.Def().Name)
		}
	}
	exploitTools := sr.sharedToolsWithFocus(ch, "op_a", RoleExploit, nil)
	hasChat, hasRecord := false, false
	var recTool runtime.Tool
	for _, tl := range exploitTools {
		if tl.Def().Name == "chat_send" {
			hasChat = true
		}
		if tl.Def().Name == "record_finding" {
			hasRecord = true
			recTool = tl
		}
	}
	if !hasChat || !hasRecord {
		t.Fatalf("expected squad role to carry both chat_send and record_finding (chat=%v record=%v)", hasChat, hasRecord)
	}

	// Missing/unknown artifact_id must be refused.
	refused, err := recTool.Execute(ctx, `{"kind":"fact","fact_kind":"endpoint","title":"/api/v2/export","artifact_id":"art_fake999"}`)
	if err != nil || !strings.Contains(refused, "refused") {
		t.Fatalf("expected fake artifact refusal, got %q err=%v", refused, err)
	}

	// Seed sibling inbox cursor before findings are written.
	_ = b.MarkAllReadFor(ctx, "op_b", ch.ID)
	inboxB := testInbox(sr, "op_b", ch.ID, "exploit", "lane-auth")

	// Routine endpoint fact persists to board and mirrors [DAG] for UI, but does NOT interrupt op_b's inbox.
	okFact, err := recTool.Execute(ctx, `{"kind":"fact","fact_kind":"endpoint","title":"Hidden export route /api/v2/export","summary":"returns 401 JSON","artifact_id":"`+artID+`"}`)
	if err != nil || !strings.Contains(okFact, "recorded fact fact_") {
		t.Fatalf("expected recorded fact, got %q err=%v", okFact, err)
	}
	// Broadcast room noise and unaddressed help request are also suppressed in BoardSync inbox.
	_, _, _ = b.PostMessage(ctx, board.ChatMessage{Channel: ch.ID, AuthorOperator: "op_a", AuthorRole: "exploit", Kind: board.MsgNote, Body: "I am checking the export endpoint next."})
	_, _, _ = b.PostMessage(ctx, board.ChatMessage{Channel: ch.ID, AuthorOperator: "op_a", AuthorRole: "exploit", Kind: board.MsgHelp, Body: "HELP REQUEST: stuck on parameter name"})
	if got := inboxB(); got != "" {
		t.Fatalf("expected quiet BoardSync inbox on routine fact + broadcast noise, got:\n%s", got)
	}

	// Key asset (cred) recorded via record_finding DOES trigger an immediate [KEY ASSET UNLOCKED] pulse to op_b,
	// and explicit @lane-auth mention also reaches op_b.
	okCred, err := recTool.Execute(ctx, `{"kind":"fact","fact_kind":"cred","title":"Staff JWT token","summary":"aud=adminvalid","artifact_id":"`+artID+`"}`)
	if err != nil || !strings.Contains(okCred, "recorded fact fact_") {
		t.Fatalf("expected cred fact recorded, got %q err=%v", okCred, err)
	}
	_, _, _ = b.PostMessage(ctx, board.ChatMessage{Channel: ch.ID, AuthorOperator: "op_a", AuthorRole: "exploit", Kind: board.MsgNote, Body: "@lane-auth try the new staff token against /admin/approve"})

	pulse := inboxB()
	if !strings.Contains(pulse, "KEY ASSET UNLOCKED") || !strings.Contains(pulse, "Staff JWT token") {
		t.Fatalf("expected KEY ASSET UNLOCKED pulse in sibling inbox, got:\n%s", pulse)
	}
	if !strings.Contains(pulse, "MENTIONED YOU") || !strings.Contains(pulse, "@lane-auth") {
		t.Fatalf("expected explicit @lane-auth mention in sibling inbox, got:\n%s", pulse)
	}

	// Record signal + dead_end and verify board persistence.
	okSig, err := recTool.Execute(ctx, `{"kind":"signal","signal_kind":"vuln_lead","title":"Verify /admin/approve with Staff JWT","artifact_id":"`+artID+`","priority":5.5}`)
	if err != nil || !strings.Contains(okSig, "recorded signal sig_") {
		t.Fatalf("expected signal recorded, got %q err=%v", okSig, err)
	}
	okDead, err := recTool.Execute(ctx, `{"kind":"dead_end","method":"directory fuzzing /backup","scope":"raft-medium","why":"all 404","matches":["/backup"]}`)
	if err != nil || !strings.Contains(okDead, "recorded dead_end") {
		t.Fatalf("expected dead_end recorded, got %q err=%v", okDead, err)
	}
	facts, _ := b.ListRecentFacts(ctx, ch.ID, 50)
	if len(facts) != 2 {
		t.Fatalf("expected 2 persisted facts on board, got %d", len(facts))
	}
}

func TestSoftStopSignalsStopsOnlyUnderminedSessions(t *testing.T) {
	blockCh := make(chan struct{})
	defer close(blockCh)

	slowComp := runtime.CompleterFunc(func(ctx context.Context, req llm.CompletionRequest) (*llm.CompletionResponse, error) {
		for _, m := range req.Messages {
			if strings.Contains(m.Content, "BUDGET EXHAUSTED") {
				return &llm.CompletionResponse{Content: `{"facts":[]}`, FinishReason: "stop"}, nil
			}
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(150 * time.Millisecond):
			return &llm.CompletionResponse{Content: "thinking...", FinishReason: "stop"}, nil
		}
	})

	sessBad := runtime.NewSession(runtime.SessionConfig{
		ChallengeID: "c1", OperatorID: "op_bad", SystemPrompt: "s",
		RunBudget: 5 * time.Second, ConcludeBudget: time.Second,
		Completer:   slowComp,
		IsFinalText: func(s string) bool { return strings.HasPrefix(strings.TrimSpace(s), "{") },
	})
	sessGood := runtime.NewSession(runtime.SessionConfig{
		ChallengeID: "c1", OperatorID: "op_good", SystemPrompt: "s",
		RunBudget: 5 * time.Second, ConcludeBudget: time.Second,
		Completer: slowComp,
	})

	sr := &SquadRunner{
		sessions: map[string]map[string]*runtime.Session{
			"c1": {"op_bad": sessBad, "op_good": sessGood},
		},
		sessionSignals: map[string]map[string]string{
			"c1": {"op_bad": "sig_refuted", "op_good": "sig_valid"},
		},
	}

	doneBad := make(chan runtime.RunResult, 1)
	go func() {
		res, _ := sessBad.Run(context.Background(), "work sig_refuted")
		doneBad <- res
	}()

	time.Sleep(30 * time.Millisecond)
	stopped := sr.SoftStopSignals("c1", map[string]bool{"sig_refuted": true})
	if stopped != 1 {
		t.Fatalf("expected 1 undermined session stopped, got %d", stopped)
	}

	select {
	case res := <-doneBad:
		if !res.Concluded {
			t.Fatalf("expected undermined session to enter Conclude phase cleanly, got %+v", res)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("undermined session did not conclude promptly after SoftStopSignals")
	}
}
