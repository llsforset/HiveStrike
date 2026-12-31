package board

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestVaultScopeIsolationAndMirror(t *testing.T) {
	ctx := context.Background()
	b, err := Open(filepath.Join(t.TempDir(), "vault.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = b.Close() })

	_ = b.UpsertChallenge(ctx, Challenge{ID: "c01", Title: "Chal 1"})
	_ = b.UpsertChallenge(ctx, Challenge{ID: "c02", Title: "Chal 2"})

	// Speculative/negative credential titles must be refused.
	if _, err := b.UpsertVaultItem(ctx, VaultItem{
		Scope:       VaultScopeWorkspace,
		WorkspaceID: "c01",
		Kind:        "cred",
		Title:       "0 valid credentials found on /login",
	}); err == nil {
		t.Fatalf("expected negative cred title to be refused")
	}

	// Task-scoped item is shared only when includeTaskScope=true (pentest mode).
	if _, err := b.UpsertVaultItem(ctx, VaultItem{
		Scope:    VaultScopeTask,
		TaskID:   "task-1",
		Kind:     "cred",
		Target:   "10.10.0.5",
		Title:    "admin@corp SSH key verified",
		Status:   VaultStatusVerified,
		DataJSON: `{"summary":"key works on bastion"}`,
	}); err != nil {
		t.Fatalf("UpsertVaultItem task: %v", err)
	}

	// Adding a confirmed Fact in c01 automatically mirrors into c01 workspace Vault.
	artID, err := b.AddArtifact(ctx, Artifact{
		ChallengeID: "c01",
		Kind:        "command_output",
		FilePath:    "/tmp/valid_session.txt",
		CreatedAt:   time.Now(),
	})
	if err != nil {
		t.Fatalf("AddArtifact: %v", err)
	}
	if _, err := b.AddFact(ctx, Fact{
		ChallengeID:        "c01",
		Kind:               "cred",
		Title:              "admin:hunter2 verified on /admin",
		Summary:            "200 OK admin dashboard",
		EvidenceArtifactID: artID,
		CreatorOperator:    "op-1",
		CreatedAt:          time.Now(),
	}); err != nil {
		t.Fatalf("AddFact: %v", err)
	}

	// CTF mode (includeTaskScope=false): c01 sees only c01 workspace items; c02 sees nothing.
	c01Items, err := b.ListVaultItems(ctx, "task-1", "c01", false, 16)
	if err != nil || len(c01Items) != 1 || c01Items[0].WorkspaceID != "c01" {
		t.Fatalf("c01 CTF vault = %+v (err=%v)", c01Items, err)
	}
	c02Items, err := b.ListVaultItems(ctx, "task-1", "c02", false, 16)
	if err != nil || len(c02Items) != 0 {
		t.Fatalf("c02 CTF vault must be isolated from c01/task, got %+v (err=%v)", c02Items, err)
	}

	// Pentest mode (includeTaskScope=true): c02 sees task-shared item.
	c02Pentest, err := b.ListVaultItems(ctx, "task-1", "c02", true, 16)
	if err != nil || len(c02Pentest) != 1 || c02Pentest[0].Scope != VaultScopeTask {
		t.Fatalf("c02 pentest vault should see task-shared item, got %+v (err=%v)", c02Pentest, err)
	}

	// Rendered Vault section includes verified items for compaction pinning.
	rendered := b.RenderVaultSection(ctx, "task-1", "c01", false)
	if !strings.Contains(rendered, "VAULT") || !strings.Contains(rendered, "admin:hunter2") {
		t.Fatalf("unexpected RenderVaultSection: %q", rendered)
	}
}

func TestAttemptsCooldownAndActiveSignalClaims(t *testing.T) {
	ctx := context.Background()
	b, err := Open(filepath.Join(t.TempDir(), "attempts.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = b.Close() })

	_ = b.UpsertChallenge(ctx, Challenge{ID: "c01", Title: "Chal 1"})
	now := time.Now()
	sigID, err := b.EmitSignal(ctx, Signal{
		ChallengeID:  "c01",
		Kind:         "route",
		Title:        "Investigate /api/export download parameter",
		PriorityBase: 2.0,
		CreatedAt:    now,
	})
	if err != nil {
		t.Fatalf("EmitSignal: %v", err)
	}

	// Recording an objective ProbeAttempt gently cools down matching open signal without resolving/blocking it.
	if _, err := b.RecordProbeAttempt(ctx, ProbeAttempt{
		WorkspaceID: "c01",
		Action:      "tested /api/export download parameter basic traversal",
		ExactScope:  "../etc/passwd",
		Observed:    "400 invalid path",
		OperatorID:  "op-1",
		CreatedAt:   now.Unix(),
	}); err != nil {
		t.Fatalf("RecordProbeAttempt: %v", err)
	}
	attempts, err := b.ListProbeAttempts(ctx, "c01", 10)
	if err != nil || len(attempts) != 1 {
		t.Fatalf("ListProbeAttempts = %+v (err=%v)", attempts, err)
	}
	var prio float64
	var resolved int
	if err := b.db.QueryRowContext(ctx, `SELECT priority_base, resolved FROM signals WHERE id = ?`, sigID).Scan(&prio, &resolved); err != nil {
		t.Fatalf("query signal: %v", err)
	}
	if resolved != 0 || prio >= 2.0 || prio < 0.35 {
		t.Fatalf("expected gentle non-blocking cooldown (0.35 <= prio < 2.0, resolved=0), got prio=%v resolved=%d", prio, resolved)
	}

	// ActiveSignalClaims surfaces leased owner in board rendering.
	ok, err := b.ClaimSignalLease(ctx, sigID, "op-2", "export-angle", 5*time.Minute, now)
	if err != nil || !ok {
		t.Fatalf("ClaimSignalLease ok=%v err=%v", ok, err)
	}
	claims := b.ActiveSignalClaims(ctx, "c01", now)
	if claims[sigID] != "op-2" {
		t.Fatalf("ActiveSignalClaims = %+v, want %s->op-2", claims, sigID)
	}
	rendered, err := b.RenderCompactBoard(ctx, "c01", now)
	if err != nil {
		t.Fatalf("RenderCompactBoard: %v", err)
	}
	if !strings.Contains(rendered, "[CLAIMED by op-2]") {
		t.Fatalf("expected [CLAIMED by op-2] in board rendering, got:\n%s", rendered)
	}
}
