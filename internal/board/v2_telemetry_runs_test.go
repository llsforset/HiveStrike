package board

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestResolveMessageRunsTelemetryAndMultiFlagGraph(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "lance.db")
	b, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer b.Close()

	run1, err := b.StartRun(ctx, RunRecord{Label: "run-alpha", Mode: "tsecbench"})
	if err != nil {
		t.Fatalf("StartRun: %v", err)
	}
	if err := b.UpsertChallenge(ctx, Challenge{
		ID: "c-multi", Title: "Multi Flag Target", Track: "web", Difficulty: "hard", BasePoints: 300, Status: StatusSquad,
	}); err != nil {
		t.Fatalf("UpsertChallenge: %v", err)
	}

	m1, _, err := b.PostMessage(ctx, ChatMessage{Channel: "c-multi", AuthorOperator: "c-multi_scout_1", Kind: MsgNote, Body: "Found admin endpoint at /internal"})
	if err != nil {
		t.Fatalf("PostMessage: %v", err)
	}
	for _, ref := range []string{m1.ID, "c-multi#1", "#1", "1"} {
		got, err := b.ResolveMessage(ctx, "c-multi", ref)
		if err != nil || got == nil || got.ID != m1.ID {
			t.Fatalf("ResolveMessage(%q) = %v, %v; want %s", ref, got, err, m1.ID)
		}
	}

	if err := b.StartOperatorRun(ctx, OperatorRun{ID: "c-multi_exploit_1", ChallengeID: "c-multi", Role: "exploit", Tier: "reason", ProfileID: "ds", StartedAt: 100}); err != nil {
		t.Fatalf("StartOperatorRun: %v", err)
	}
	_, err = b.db.ExecContext(ctx,
		`INSERT INTO token_ledger (challenge_id, operator_id, model_id, tier, prompt_tokens, completion_tokens, cost_usd, created_at, run_id) VALUES
		 ('c-multi', 'c-multi_exploit_1', 'ds', 'reason', 1000, 200, 0.01, 110, ?),
		 ('c-multi', 'c-multi_exploit_1', 'ds', 'reason', 3000, 500, 0.03, 160, ?)`,
		run1.ID, run1.ID,
	)
	if err != nil {
		t.Fatalf("insert tokens: %v", err)
	}
	secret1 := "flag{alpha-secret-token-111}"
	secret2 := "flag{beta-secret-token-222}"
	_, err = b.db.ExecContext(ctx,
		`INSERT INTO flag_ledger (flag_value, challenge_id, artifact_id, status, attempts, last_response, created_at, updated_at, run_id) VALUES
		 (?, 'c-multi', 'art_1', 'accepted', 1, 'ok', 120, 120, ?),
		 (?, 'c-multi', 'art_2', 'accepted', 1, 'ok', 180, 180, ?)`,
		secret1, run1.ID, secret2, run1.ID,
	)
	if err != nil {
		t.Fatalf("insert flags: %v", err)
	}

	if err := b.EndRun(ctx, run1.ID, "completed", `{}`); err != nil {
		t.Fatalf("EndRun: %v", err)
	}
	run2, err := b.StartRun(ctx, RunRecord{Label: "run-beta", Mode: "tsecbench"})
	if err != nil {
		t.Fatalf("StartRun 2: %v", err)
	}
	if _, _, err := b.PostMessage(ctx, ChatMessage{Channel: "global", AuthorOperator: "operator", Kind: MsgNote, Body: "second run broadcast"}); err != nil {
		t.Fatalf("PostMessage run2: %v", err)
	}
	msgs1, err := b.MessagesOfRun(ctx, run1.ID, "c-multi", 0)
	if err != nil || len(msgs1) != 1 || msgs1[0].ID != m1.ID {
		t.Fatalf("MessagesOfRun(run1) = %v, %v", msgs1, err)
	}
	ch2, err := b.ChannelsOfRun(ctx, run2.ID)
	if err != nil || ch2["global"] != 1 || ch2["c-multi"] != 0 {
		t.Fatalf("ChannelsOfRun(run2) = %v, %v", ch2, err)
	}

	// Open read-only and compute dual-granularity telemetry for run1.
	ro, err := OpenReadOnly(dbPath)
	if err != nil {
		t.Fatalf("OpenReadOnly: %v", err)
	}
	defer ro.Close()

	rep, err := ro.TelemetryForRun(ctx, run1.ID)
	if err != nil {
		t.Fatalf("TelemetryForRun: %v", err)
	}
	if rep.TokensTotal != 4700 || rep.FlagsValid != 2 || len(rep.Challenges) != 1 {
		t.Fatalf("unexpected report: tokens=%d flags=%d chals=%d", rep.TokensTotal, rep.FlagsValid, len(rep.Challenges))
	}
	ct := rep.Challenges[0]
	if len(ct.Flags) != 2 {
		t.Fatalf("expected 2 flag telemetry rows, got %d", len(ct.Flags))
	}
	if ct.Flags[0].TokensDelta != 1200 || ct.Flags[0].LLMCallsDelta != 1 {
		t.Fatalf("flag 1 delta mismatch: %+v", ct.Flags[0])
	}
	if ct.Flags[1].TokensDelta != 3500 || ct.Flags[1].LLMCallsDelta != 1 || ct.Flags[1].DeltaSec != 60 {
		t.Fatalf("flag 2 delta mismatch: %+v", ct.Flags[1])
	}
	if len(rep.Timeline) != 2 || rep.Timeline[0].TokensTotal != 1200 || rep.Timeline[1].TokensTotal != 4700 {
		t.Fatalf("unexpected cumulative timeline: %+v", rep.Timeline)
	}
	raw, _ := json.Marshal(rep)
	js := string(raw)
	for _, leaked := range []string{secret1, secret2, "flag{", "alpha-secret", "beta-secret"} {
		if strings.Contains(js, leaked) {
			t.Fatalf("telemetry leaked raw flag substring %q in %s", leaked, js)
		}
	}

	// Single-challenge graph must emit 2 distinct flag nodes and non-nil slices.
	g, err := ro.GraphFor(ctx, "c-multi", false, false)
	if err != nil {
		t.Fatalf("GraphFor: %v", err)
	}
	if g.Nodes == nil || g.Edges == nil || g.Operators == nil || g.Challenges == nil {
		t.Fatal("GraphFor must never return nil slices")
	}
	flagNodes := 0
	for _, n := range g.Nodes {
		if n.Kind == NodeFlag {
			flagNodes++
		}
	}
	if flagNodes != 2 {
		t.Fatalf("expected 2 flag nodes, got %d", flagNodes)
	}
}

func TestListRecentFactsAndMaxOperatorRunSeq(t *testing.T) {
	ctx := context.Background()
	b, err := Open(filepath.Join(t.TempDir(), "recent.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer b.Close()
	if err := b.UpsertChallenge(ctx, Challenge{ID: "c1", Title: "c1", Status: StatusSquad}); err != nil {
		t.Fatalf("UpsertChallenge: %v", err)
	}
	artID, err := b.AddArtifact(ctx, Artifact{ChallengeID: "c1", Kind: "command_output", FilePath: "/tmp/a.log", SHA256: "abc", SizeBytes: 10})
	if err != nil {
		t.Fatalf("AddArtifact: %v", err)
	}
	if _, err := b.AddFact(ctx, Fact{ChallengeID: "c1", Kind: "loot", Title: "flag captured #1", Summary: "early loot", EvidenceArtifactID: artID, CreatorOperator: "op_1"}); err != nil {
		t.Fatalf("AddFact loot: %v", err)
	}
	for i := 0; i < 120; i++ {
		if _, err := b.AddFact(ctx, Fact{ChallengeID: "c1", Kind: "note", Title: fmt.Sprintf("fact-%03d", i), Summary: "body", EvidenceArtifactID: artID, CreatorOperator: "op_1"}); err != nil {
			t.Fatalf("AddFact %d: %v", i, err)
		}
	}
	cnt, err := b.CountFacts(ctx, "c1")
	if err != nil || cnt != 121 {
		t.Fatalf("CountFacts = %d, err=%v; want 121", cnt, err)
	}
	recent, err := b.ListRecentFacts(ctx, "c1", 20)
	if err != nil {
		t.Fatalf("ListRecentFacts: %v", err)
	}
	if len(recent) != 21 {
		t.Fatalf("expected 1 loot + 20 newest = 21 facts, got %d", len(recent))
	}
	if recent[0].Title != "flag captured #1" {
		t.Fatalf("expected early loot preserved first, got %q", recent[0].Title)
	}
	if recent[len(recent)-1].Title != "fact-119" {
		t.Fatalf("expected newest fact-119 last, got %q", recent[len(recent)-1].Title)
	}
	_ = b.StartOperatorRun(ctx, OperatorRun{ID: "c1_exploit_plan0_42", ChallengeID: "c1", Role: "exploit", Tier: "code", StartedAt: time.Now().Unix()})
	_ = b.StartOperatorRun(ctx, OperatorRun{ID: "c1_pivot_plan1_7", ChallengeID: "c1", Role: "pivot", Tier: "code", StartedAt: time.Now().Unix()})
	if got := b.MaxOperatorRunSeq(ctx); got != 42 {
		t.Fatalf("MaxOperatorRunSeq = %d, want 42", got)
	}
}
