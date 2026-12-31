package operators

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/llsforset/blacklance/internal/arsenal"
	"github.com/llsforset/blacklance/internal/board"
	"github.com/llsforset/blacklance/internal/llm"
)

// recordFindingTool unifies writing into all 4 core tables:
//   - Vault (kind=vault|host|service|route|cred|token|foothold|source_repo|binary|script)
//     -> auto-triggers M:N arsenal matching to inject Tier 1/2 cve_candidate Intel!
//   - Findings (kind=finding|vuln|note)
//   - Intel signals (kind=signal|intel)
//   - Objective non-blocking Attempts (kind=attempt|dead_end)
//   - Verification verdicts (kind=verify, fact_id=..., status=verified|refuted)
type recordFindingTool struct {
	board       *board.Board
	challenge   string
	operatorID  string
	role        OperatorRole
	mode        board.TaskKind
	arsenalCat  *arsenal.Catalog
	onVaultItem func(item board.VaultItem)
}

func (t *recordFindingTool) Def() llm.ToolDef {
	return llm.ToolDef{
		Name:        "record_finding",
		Description: "Persist structured security intelligence to the shared environment: Vault assets/credentials (host|service|route|cred|token|foothold|source_repo|binary|script), verified vulnerability Findings (vuln|finding), new unclaimed Intel leads (signal), objective non-blocking Attempts (attempt), or Verifier verdicts (verify).",
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"kind":        map[string]any{"type": "string", "description": "host|service|route|cred|token|foothold|source_repo|binary|script|vuln|finding|signal|attempt|verify"},
				"scope":       map[string]any{"type": "string", "description": "For Vault items in pentest mode: 'workspace' (default) or 'task' (cross-target shared)"},
				"target":      map[string]any{"type": "string", "description": "Target host:port, route, or file path (e.g. '172.19.0.4:8080/admin')"},
				"title":       map[string]any{"type": "string", "description": "Concise factual title (no speculative 'if found' or '0 hits' titles for creds/footholds)"},
				"summary":     map[string]any{"type": "string", "description": "Observed evidence, version/fingerprint metadata, or experimental result"},
				"exact_scope": map[string]any{"type": "string", "description": "For attempt: exact input/wordlist/endpoint tested"},
				"vuln_class":  map[string]any{"type": "string", "description": "For vuln/finding: e.g. SQLi, SSRF, IDOR, RCE, LFI, CWE-89"},
				"severity":    map[string]any{"type": "string", "description": "critical|high|medium|low|info"},
				"repro_steps": map[string]any{"type": "string", "description": "Minimal reproducible steps"},
				"artifact_id": map[string]any{"type": "string", "description": "Backing artifact ID from tool output"},
				"priority":    map[string]any{"type": "number", "description": "For signal: 1.0 (normal) to 4.0 (critical)"},
				"fact_id":     map[string]any{"type": "string", "description": "For verify: existing finding ID"},
				"status":      map[string]any{"type": "string", "description": "For vault: verified|candidate|expired; for verify: verified|refuted"},
			},
			"required": []string{"kind", "title"},
		},
	}
}

func (t *recordFindingTool) IsReadOnly() bool { return false }

func (t *recordFindingTool) Execute(ctx context.Context, raw string) (string, error) {
	if t.board == nil {
		return "error: board unavailable", nil
	}
	var in struct {
		Kind       string  `json:"kind"`
		Scope      string  `json:"scope"`
		Target     string  `json:"target"`
		Title      string  `json:"title"`
		Summary    string  `json:"summary"`
		ExactScope string  `json:"exact_scope"`
		VulnClass  string  `json:"vuln_class"`
		Severity   string  `json:"severity"`
		ReproSteps string  `json:"repro_steps"`
		ArtifactID string  `json:"artifact_id"`
		Priority   float64 `json:"priority"`
		FactID     string  `json:"fact_id"`
		Status     string  `json:"status"`
	}
	if err := json.Unmarshal([]byte(raw), &in); err != nil {
		return "error: invalid JSON: " + err.Error(), nil
	}
	kind := strings.ToLower(strings.TrimSpace(in.Kind))
	title := strings.TrimSpace(in.Title)
	summary := strings.TrimSpace(in.Summary)
	target := strings.TrimSpace(in.Target)
	artID := strings.TrimSpace(in.ArtifactID)
	now := time.Now()

	switch kind {
	case "verify":
		if strings.TrimSpace(in.FactID) == "" {
			return "error: verify requires fact_id", nil
		}
		st := strings.ToLower(strings.TrimSpace(in.Status))
		if err := t.board.VerifyFact(ctx, strings.TrimSpace(in.FactID), st, t.operatorID); err != nil {
			return "error: " + err.Error(), nil
		}
		return fmt.Sprintf("verified finding %s -> %s", in.FactID, st), nil

	case "attempt", "dead_end", "dead_way":
		id, err := t.board.RecordProbeAttempt(ctx, board.ProbeAttempt{
			WorkspaceID: t.challenge,
			Target:      target,
			Action:      title,
			ExactScope:  strings.TrimSpace(in.ExactScope),
			Observed:    summary,
			ArtifactID:  artID,
			OperatorID:  t.operatorID,
			CreatedAt:   now.Unix(),
		})
		if err != nil {
			return "error: " + err.Error(), nil
		}
		return fmt.Sprintf("recorded non-blocking attempt %s (matching open signals gently cooled down)", id), nil

	case "signal", "intel", "lead", "attack_surface", "vuln_lead", "cve_candidate", "internal_net":
		if board.IsNegativeOrSpeculativeTitle(title) && (kind == "credential" || kind == "shell_session") {
			return "refused: negative or speculative high-value signal title; record an objective attempt instead", nil
		}
		sk := board.SigVulnLead
		switch kind {
		case "attack_surface":
			sk = board.SigAttackSurface
		case "cve_candidate":
			sk = board.SigCVECandidate
		case "internal_net":
			sk = board.SigInternalNet
		}
		prio := in.Priority
		if prio <= 0 {
			prio = 2.0
		}
		payload, _ := json.Marshal(map[string]string{"summary": summary, "target": target})
		id, err := t.board.EmitSignal(ctx, board.Signal{
			ChallengeID:        t.challenge,
			Kind:               sk,
			Target:             target,
			Title:              title,
			PayloadJSON:        string(payload),
			EvidenceArtifactID: artID,
			PriorityBase:       prio,
			CreatorOperator:    t.operatorID,
			CreatedAt:          now,
		})
		if err != nil {
			return "error: " + err.Error(), nil
		}
		return fmt.Sprintf("emitted intel signal %s (target=%s prio=%.1f)", id, target, prio), nil

	case "vault", "host", "service", "route", "cred", "credential", "token", "foothold", "pivot", "source_repo", "binary", "script":
		vkind := kind
		if vkind == "vault" {
			vkind = "service"
		}
		scope := board.VaultScopeWorkspace
		taskID := ""
		// Strictly isolate CTF vaults to workspace; allow task-shared Vault only in pentest mode.
		if t.mode == board.TaskPentest && strings.EqualFold(strings.TrimSpace(in.Scope), board.VaultScopeTask) {
			scope = board.VaultScopeTask
			taskID = "global"
		}
		status := strings.ToLower(strings.TrimSpace(in.Status))
		if status == "" {
			if artID != "" || vkind == "cred" || vkind == "foothold" || vkind == "token" {
				status = board.VaultStatusVerified
			} else {
				status = board.VaultStatusCandidate
			}
		}
		dataJSON, _ := json.Marshal(map[string]any{
			"summary": summary,
			"target":  target,
		})
		item := board.VaultItem{
			Scope:       scope,
			TaskID:      taskID,
			WorkspaceID: t.challenge,
			Kind:        vkind,
			Target:      target,
			Title:       title,
			DataJSON:    string(dataJSON),
			Status:      status,
			ArtifactID:  artID,
			CreatedBy:   t.operatorID,
			UpdatedAt:   now.Unix(),
		}
		id, err := t.board.UpsertVaultItem(ctx, item)
		if err != nil {
			return "refused: " + err.Error(), nil
		}
		item.ID = id
		if vkind == "cred" || vkind == "credential" || vkind == "foothold" || vkind == "token" || vkind == "pivot" {
			t.board.BroadcastKeyAsset(ctx, t.challenge, t.operatorID, vkind, title, artID)
		}
		if t.onVaultItem != nil {
			t.onVaultItem(item)
		}
		// Automatically trigger M:N Arsenal fingerprint matching on new assets!
		matchedNote := t.autoMatchVaultAsset(ctx, item, summary)
		return fmt.Sprintf("saved vault item %s [%s/%s scope=%s]%s", id, vkind, status, scope, matchedNote), nil

	default:
		// Verified security Finding / mechanism.
		if artID == "" {
			return "refused: finding requires a real artifact_id from a tool output", nil
		}
		fkind := kind
		if fkind == "finding" || fkind == "" {
			fkind = "vuln"
		}
		if board.IsNegativeOrSpeculativeTitle(title) && (fkind == "vuln" || fkind == "cred" || fkind == "foothold") {
			fkind = "note"
		}
		sev := strings.ToLower(strings.TrimSpace(in.Severity))
		if sev == "" {
			sev = "info"
		}
		id, err := t.board.AddFact(ctx, board.Fact{
			ChallengeID:        t.challenge,
			Kind:               fkind,
			Title:              title,
			Summary:            summary,
			Target:             target,
			VulnClass:          strings.TrimSpace(in.VulnClass),
			Severity:           sev,
			ReproSteps:         strings.TrimSpace(in.ReproSteps),
			EvidenceArtifactID: artID,
			CreatorOperator:    t.operatorID,
			CreatedAt:          now,
		})
		if err != nil {
			return "refused: " + err.Error(), nil
		}
		return fmt.Sprintf("recorded finding %s [%s/%s]", id, fkind, sev), nil
	}
}

// autoMatchVaultAsset triggers M:N conflict-pruned 3-tier matching whenever a
// host/service/route/source_repo/binary enters Vault, pushing Tier 1/2 CVE
// candidates straight into the shared Intel pool and returning Tier 3 hints.
func (t *recordFindingTool) autoMatchVaultAsset(ctx context.Context, item board.VaultItem, summary string) string {
	if t.arsenalCat == nil {
		return ""
	}
	raw := strings.TrimSpace(item.Target + " " + item.Title + " " + summary)
	if len(raw) < 4 {
		return ""
	}
	matches := t.arsenalCat.MatchVaultFingerprint(raw, t.mode == board.TaskPentest, 4)
	if len(matches) == 0 {
		return ""
	}
	var notes []string
	for _, m := range matches {
		if m.Entry != nil && (m.Tier == 1 || m.Tier == 2) {
			prio := 2.8
			if m.Tier == 2 {
				prio = 1.9
			}
			payload, _ := json.Marshal(map[string]any{
				"cve_id":          m.Entry.ID,
				"tier":            m.Tier,
				"verify_template": m.Entry.VerifyTemplate,
				"pitfall":         m.Entry.Pitfall,
				"missing_prereq":  m.MissingPrereq,
			})
			_, _ = t.board.EmitSignal(ctx, board.Signal{
				ChallengeID:        t.challenge,
				Kind:               board.SigCVECandidate,
				Target:             item.Target,
				Title:              fmt.Sprintf("[Tier-%d %s] %s (%s)", m.Tier, m.Entry.ID, m.Entry.Product, m.Reason),
				PayloadJSON:        string(payload),
				EvidenceArtifactID: item.ArtifactID,
				PriorityBase:       prio,
				CreatorOperator:    "arsenal-matcher",
				CreatedAt:          time.Now(),
			})
			notes = append(notes, fmt.Sprintf("Tier%d:%s", m.Tier, m.Entry.ID))
		} else if m.Tier == 3 && (len(m.RecommendedMCPs) > 0 || len(m.RecommendedSkills) > 0) {
			notes = append(notes, fmt.Sprintf("Tier3-MCP=%v Skills=%v", m.RecommendedMCPs, m.RecommendedSkills))
		}
	}
	if len(notes) == 0 {
		return ""
	}
	return " | arsenal auto-matched: " + strings.Join(notes, ", ")
}
