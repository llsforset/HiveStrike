package board

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

const (
	VaultScopeWorkspace = "workspace"
	VaultScopeTask      = "task"

	VaultStatusVerified  = "verified"
	VaultStatusCandidate = "candidate"
	VaultStatusExpired   = "expired"
)

// VaultItem is a structured first-class security asset or credential stored in
// the two-level Vault (task-level in pentest mode + workspace-level everywhere).
type VaultItem struct {
	ID          string `json:"id"`
	Scope       string `json:"scope"`        // "task" | "workspace"
	TaskID      string `json:"task_id"`
	WorkspaceID string `json:"workspace_id"`
	Kind        string `json:"kind"`         // host|service|route|cred|token|foothold|source_repo|binary|script
	Target      string `json:"target"`
	Title       string `json:"title"`
	DataJSON    string `json:"data_json"`
	Status      string `json:"status"` // verified|candidate|expired
	ArtifactID  string `json:"artifact_id"`
	CreatedBy   string `json:"created_by"`
	UpdatedAt   int64  `json:"updated_at"`
}

// ProbeAttempt records one objective, non-blocking experimental observation so
// peers avoid repeating the exact same tried input set without permanently
// locking out an endpoint or vulnerability category.
type ProbeAttempt struct {
	ID          string `json:"id"`
	WorkspaceID string `json:"workspace_id"`
	Target      string `json:"target"`
	Action      string `json:"action"`
	ExactScope  string `json:"exact_scope"`
	Observed    string `json:"observed"`
	ArtifactID  string `json:"artifact_id"`
	OperatorID  string `json:"operator_id"`
	CreatedAt   int64  `json:"created_at"`
}

func normalizeVaultKind(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "host", "service", "route", "cred", "token", "foothold", "source_repo", "binary", "script":
		return strings.ToLower(strings.TrimSpace(raw))
	case "credential":
		return "cred"
	case "endpoint":
		return "route"
	case "pivot", "tunnel", "relay":
		return "foothold"
	case "loot":
		return "token"
	default:
		return ""
	}
}

// UpsertVaultItem persists or upgrades a structured asset/credential in Vault.
// Speculative or negative titles are refused for credential/foothold kinds.
func (b *Board) UpsertVaultItem(ctx context.Context, item VaultItem) (string, error) {
	item.Kind = normalizeVaultKind(item.Kind)
	if item.Kind == "" {
		return "", fmt.Errorf("vault: unsupported kind")
	}
	item.Title = strings.TrimSpace(item.Title)
	if item.Title == "" {
		return "", fmt.Errorf("vault: empty title")
	}
	if (item.Kind == "cred" || item.Kind == "token" || item.Kind == "foothold") && IsNegativeOrSpeculativeTitle(item.Title) {
		return "", fmt.Errorf("vault: refusing negative or speculative %s item", item.Kind)
	}
	if item.Scope != VaultScopeTask {
		item.Scope = VaultScopeWorkspace
	}
	if item.Status != VaultStatusVerified && item.Status != VaultStatusExpired {
		item.Status = VaultStatusCandidate
	}
	if strings.TrimSpace(item.DataJSON) == "" {
		item.DataJSON = "{}"
	}
	if item.ID == "" {
		item.ID = newID("vault")
	}
	if item.UpdatedAt == 0 {
		item.UpdatedAt = time.Now().Unix()
	}
	item.Target = strings.TrimSpace(item.Target)

	_, err := b.db.ExecContext(ctx, `
		INSERT INTO vault_items (id, scope, task_id, workspace_id, kind, target, title, data_json, status, artifact_id, created_by, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(scope, task_id, workspace_id, kind, target, title) DO UPDATE SET
			data_json = CASE WHEN length(excluded.data_json) > length(vault_items.data_json) THEN excluded.data_json ELSE vault_items.data_json END,
			status = CASE
				WHEN vault_items.status = 'verified' AND excluded.status = 'candidate' THEN 'verified'
				ELSE excluded.status
			END,
			artifact_id = CASE WHEN excluded.artifact_id != '' THEN excluded.artifact_id ELSE vault_items.artifact_id END,
			updated_at = excluded.updated_at`,
		item.ID, item.Scope, item.TaskID, item.WorkspaceID, item.Kind, item.Target,
		clipRunes(item.Title, 160), clipRunes(item.DataJSON, 2000), item.Status, item.ArtifactID, item.CreatedBy, item.UpdatedAt)
	if err != nil {
		return "", err
	}
	var id string
	if err := b.db.QueryRowContext(ctx,
		`SELECT id FROM vault_items WHERE scope=? AND task_id=? AND workspace_id=? AND kind=? AND target=? AND title=?`,
		item.Scope, item.TaskID, item.WorkspaceID, item.Kind, item.Target, clipRunes(item.Title, 160),
	).Scan(&id); err == nil && id != "" {
		item.ID = id
	}
	if item.WorkspaceID != "" {
		b.bumpVersion(ctx, item.WorkspaceID)
	}
	return item.ID, nil
}

// ListVaultItems returns verified items first, then candidates, scoped strictly
// to workspaceID (plus taskID task-wide items when includeTaskScope is true).
func (b *Board) ListVaultItems(ctx context.Context, taskID, workspaceID string, includeTaskScope bool, limit int) ([]VaultItem, error) {
	if limit <= 0 {
		limit = 24
	}
	var (
		rows *sql.Rows
		err  error
	)
	if includeTaskScope && strings.TrimSpace(taskID) != "" {
		rows, err = b.db.QueryContext(ctx, `
			SELECT id, scope, task_id, workspace_id, kind, target, title, data_json, status, artifact_id, created_by, updated_at
			FROM vault_items
			WHERE status != 'expired'
			  AND ((scope = 'workspace' AND workspace_id = ?) OR (scope = 'task' AND task_id = ?))
			ORDER BY CASE status WHEN 'verified' THEN 0 ELSE 1 END,
			         CASE kind WHEN 'foothold' THEN 0 WHEN 'cred' THEN 1 WHEN 'token' THEN 2 WHEN 'script' THEN 3 WHEN 'service' THEN 4 ELSE 5 END,
			         updated_at DESC
			LIMIT ?`, workspaceID, taskID, limit)
	} else {
		rows, err = b.db.QueryContext(ctx, `
			SELECT id, scope, task_id, workspace_id, kind, target, title, data_json, status, artifact_id, created_by, updated_at
			FROM vault_items
			WHERE status != 'expired' AND scope = 'workspace' AND workspace_id = ?
			ORDER BY CASE status WHEN 'verified' THEN 0 ELSE 1 END,
			         CASE kind WHEN 'foothold' THEN 0 WHEN 'cred' THEN 1 WHEN 'token' THEN 2 WHEN 'script' THEN 3 WHEN 'service' THEN 4 ELSE 5 END,
			         updated_at DESC
			LIMIT ?`, workspaceID, limit)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []VaultItem
	for rows.Next() {
		var it VaultItem
		if err := rows.Scan(&it.ID, &it.Scope, &it.TaskID, &it.WorkspaceID, &it.Kind, &it.Target, &it.Title, &it.DataJSON, &it.Status, &it.ArtifactID, &it.CreatedBy, &it.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

// RenderVaultSection formats a compact deterministic Vault block pinned across
// operator prompts and compaction summaries.
func (b *Board) RenderVaultSection(ctx context.Context, taskID, workspaceID string, includeTaskScope bool) string {
	items, err := b.ListVaultItems(ctx, taskID, workspaceID, includeTaskScope, 16)
	if err != nil || len(items) == 0 {
		return ""
	}
	var sb strings.Builder
	sb.WriteString("### VAULT (SHARED ASSETS & CREDENTIALS — REUSE BEFORE RE-PROBING)\n")
	for _, it := range items {
		scopeTag := ""
		if it.Scope == VaultScopeTask {
			scopeTag = "[task-shared]"
		}
		tgt := ""
		if it.Target != "" {
			tgt = " @" + it.Target
		}
		art := ""
		if it.ArtifactID != "" {
			art = " art=" + it.ArtifactID
		}
		summary := ""
		var data map[string]any
		if json.Unmarshal([]byte(it.DataJSON), &data) == nil {
			if s, ok := data["summary"].(string); ok && strings.TrimSpace(s) != "" {
				summary = " — " + clipRunes(strings.TrimSpace(s), 160)
			}
		}
		fmt.Fprintf(&sb, "- [%s][%s/%s]%s%s %s%s (%s)\n",
			it.ID, it.Kind, it.Status, scopeTag, tgt, clipRunes(it.Title, 110), summary, strings.TrimSpace(art))
	}
	sb.WriteString("\n")
	return sb.String()
}

func (b *Board) mirrorFactToVault(ctx context.Context, f Fact) {
	vk := normalizeVaultKind(f.Kind)
	if vk == "" || IsNegativeOrSpeculativeTitle(f.Title) {
		return
	}
	status := VaultStatusCandidate
	if vk == "cred" || vk == "foothold" || vk == "token" || vk == "script" {
		status = VaultStatusVerified
	}
	payload, _ := json.Marshal(map[string]any{
		"summary": clipRunes(f.Summary, 480),
		"fact_id": f.ID,
	})
	_, _ = b.UpsertVaultItem(ctx, VaultItem{
		Scope:       VaultScopeWorkspace,
		WorkspaceID: f.ChallengeID,
		Kind:        vk,
		Target:      f.Target,
		Title:       f.Title,
		DataJSON:    string(payload),
		Status:      status,
		ArtifactID:  f.EvidenceArtifactID,
		CreatedBy:   f.CreatorOperator,
		UpdatedAt:   f.CreatedAt.Unix(),
	})
}

// RecordProbeAttempt appends an objective, non-blocking experimental observation
// and gently cools down matching open signals so peers prioritize fresh leads
// without ever permanently locking out an endpoint or vulnerability class.
func (b *Board) RecordProbeAttempt(ctx context.Context, a ProbeAttempt) (string, error) {
	if strings.TrimSpace(a.WorkspaceID) == "" || strings.TrimSpace(a.Action) == "" {
		return "", fmt.Errorf("attempt: workspace_id and action are required")
	}
	if a.ID == "" {
		a.ID = newID("att")
	}
	if a.CreatedAt == 0 {
		a.CreatedAt = time.Now().Unix()
	}
	_, err := b.db.ExecContext(ctx, `
		INSERT INTO attempts (id, workspace_id, target, action, exact_scope, observed, artifact_id, operator_id, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		a.ID, a.WorkspaceID, clipRunes(strings.TrimSpace(a.Target), 120),
		clipRunes(strings.TrimSpace(a.Action), 200),
		clipRunes(strings.TrimSpace(a.ExactScope), 400),
		clipRunes(strings.TrimSpace(a.Observed), 400),
		strings.TrimSpace(a.ArtifactID), strings.TrimSpace(a.OperatorID), a.CreatedAt)
	if err != nil {
		return "", err
	}
	b.coolDownSignalsForAttempt(ctx, a.WorkspaceID, a.Action)
	b.bumpVersion(ctx, a.WorkspaceID)
	return a.ID, nil
}

func (b *Board) ListProbeAttempts(ctx context.Context, workspaceID string, limit int) ([]ProbeAttempt, error) {
	if limit <= 0 {
		limit = 20
	}
	rows, err := b.db.QueryContext(ctx, `
		SELECT id, workspace_id, target, action, exact_scope, observed, artifact_id, operator_id, created_at
		FROM attempts WHERE workspace_id = ? ORDER BY created_at DESC, rowid DESC LIMIT ?`, workspaceID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ProbeAttempt
	for rows.Next() {
		var a ProbeAttempt
		if err := rows.Scan(&a.ID, &a.WorkspaceID, &a.Target, &a.Action, &a.ExactScope, &a.Observed, &a.ArtifactID, &a.OperatorID, &a.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (b *Board) RenderAttemptsSection(ctx context.Context, workspaceID string, limit int) string {
	list, err := b.ListProbeAttempts(ctx, workspaceID, limit)
	if err != nil || len(list) == 0 {
		return ""
	}
	var sb strings.Builder
	sb.WriteString("### RECENT ATTEMPTS (NON-BLOCKING — AVOID EXACT DUPLICATES ONLY)\n")
	for _, a := range list {
		tgt := ""
		if a.Target != "" {
			tgt = "@" + a.Target + " "
		}
		fmt.Fprintf(&sb, "- [%s] %s%s | scope=%s -> %s (by %s)\n",
			a.ID, tgt, clipRunes(a.Action, 100), clipRunes(a.ExactScope, 90), clipRunes(a.Observed, 110), a.OperatorID)
	}
	sb.WriteString("\n")
	return sb.String()
}

func (b *Board) coolDownSignalsForAttempt(ctx context.Context, workspaceID, action string) {
	lowAct := strings.ToLower(strings.TrimSpace(action))
	if len(lowAct) < 6 {
		return
	}
	var kws []string
	for _, tok := range strings.FieldsFunc(lowAct, func(r rune) bool {
		return !((r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '/' || r == '-' || r == '_')
	}) {
		if len(tok) >= 5 {
			kws = append(kws, tok)
		}
	}
	if len(kws) == 0 {
		return
	}
	rows, err := b.db.QueryContext(ctx, `SELECT id, title, priority_base FROM signals WHERE challenge_id = ? AND resolved = 0`, workspaceID)
	if err != nil {
		return
	}
	type upd struct {
		id   string
		prio float64
	}
	var updates []upd
	for rows.Next() {
		var id, title string
		var prio float64
		if err := rows.Scan(&id, &title, &prio); err != nil {
			continue
		}
		lt := strings.ToLower(title)
		hits := 0
		for _, kw := range kws {
			if strings.Contains(lt, kw) {
				hits++
			}
		}
		if hits >= 2 || (len(kws) == 1 && hits == 1 && len(kws[0]) >= 8) {
			next := prio * 0.75
			if next < 0.35 {
				next = 0.35
			}
			if next < prio-0.01 {
				updates = append(updates, upd{id: id, prio: next})
			}
		}
	}
	rows.Close()
	for _, u := range updates {
		_, _ = b.db.ExecContext(ctx, `UPDATE signals SET priority_base = ? WHERE id = ?`, u.prio, u.id)
	}
}

// ActiveSignalClaims returns signal_id -> owner_operator for active leases.
func (b *Board) ActiveSignalClaims(ctx context.Context, challengeID string, now time.Time) map[string]string {
	out := map[string]string{}
	rows, err := b.db.QueryContext(ctx, `
		SELECT l.signal_id, l.owner_operator
		FROM signal_leases l
		JOIN signals s ON s.id = l.signal_id
		WHERE s.challenge_id = ? AND l.expires_at > ?`, challengeID, now.Unix())
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var sid, owner string
		if err := rows.Scan(&sid, &owner); err == nil && sid != "" && owner != "" {
			out[sid] = owner
		}
	}
	return out
}

// ActivePeerTargets returns target -> owner_operator for active leases owned by
// operators OTHER than excludeOperator (used by L1 Inspector poaching check).
func (b *Board) ActivePeerTargets(ctx context.Context, challengeID, excludeOperator string, now time.Time) map[string]string {
	out := map[string]string{}
	rows, err := b.db.QueryContext(ctx, `
		SELECT s.target, s.title, l.owner_operator
		FROM signal_leases l
		JOIN signals s ON s.id = l.signal_id
		WHERE s.challenge_id = ? AND s.resolved = 0 AND l.expires_at > ? AND l.owner_operator != ?`,
		challengeID, now.Unix(), excludeOperator)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var tgt, title, owner string
		if err := rows.Scan(&tgt, &title, &owner); err == nil && owner != "" {
			key := strings.TrimSpace(tgt)
			if key == "" {
				key = strings.TrimSpace(title)
			}
			if key != "" {
				out[key] = owner
			}
		}
	}
	return out
}
