package operators

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/llsforset/blacklance/internal/board"
	"github.com/llsforset/blacklance/internal/llm"
)

const (
	keyAssetPrefix  = "[KEY ASSET UNLOCKED]"
	dagMirrorPrefix = "[DAG]"
)

// recordFindingTool lets an operator persist verified Facts, Leads (Signals),
// and DeadEnds directly into the blackboard Fact-Intent DAG mid-run so findings
// survive timeouts/cancellations and unlock sibling operators without chat noise.
type recordFindingTool struct {
	board      *board.Board
	runner     *SquadRunner
	challenge  string
	operatorID string
	role       string
	noFlags    bool
	logf       func(format string, args ...any)

	mu   sync.Mutex
	seen map[string]string
}

func (t *recordFindingTool) Def() llm.ToolDef {
	return llm.ToolDef{
		Name: "record_finding",
		Description: "Persist a verified fact, actionable lead (signal), or confirmed dead_end directly onto the blackboard DAG while you keep working. " +
			"Facts and signals MUST cite a real artifact_id (art_...) from this challenge's tool outputs and optional based_on record ids (fact_..., sig_..., dead_...). " +
			"Key credentials, tokens, footholds, or loot facts automatically notify sibling operators.",
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"kind":           map[string]any{"type": "string", "description": "One of: fact, signal, dead_end."},
				"fact_kind":      map[string]any{"type": "string", "description": "For kind=fact: service | endpoint | cred | vuln | loot | verification | goal_met."},
				"signal_kind":    map[string]any{"type": "string", "description": "For kind=signal: attack_surface | vuln_lead | credential | shell_session | internal_net | binary_sample | source_repo | ai_agent_target | bounty."},
				"title":          map[string]any{"type": "string", "description": "Concise title for fact or signal."},
				"summary":        map[string]any{"type": "string", "description": "Concise evidence summary (status, path, version, credential pair, or behavior)."},
				"verbatim_quote": map[string]any{"type": "string", "description": "Optional exact byte-for-byte substring from ONE single line of the artifact (never stitch separate lines with ' / ' or '\\n') so downstream peers receive verified evidence without lossy summarization."},
				"artifact_id":    map[string]any{"type": "string", "description": "Required for fact/signal: exact art_... printed above the proving tool output."},
				"based_on":       map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Parent record ids (fact_..., sig_..., dead_...) this finding builds on."},
				"payload":        map[string]any{"type": "object", "description": "Optional structured JSON payload for kind=signal."},
				"priority":       map[string]any{"type": "number", "description": "Optional priority weight for kind=signal (default 3.0)."},
				"method":         map[string]any{"type": "string", "description": "For kind=dead_end: method tried, in a few words."},
				"scope":          map[string]any{"type": "string", "description": "For kind=dead_end: exact inputs/scope tested."},
				"why":            map[string]any{"type": "string", "description": "For kind=dead_end: observed response proving why it fails."},
				"matches":        map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "For kind=dead_end: command tokens identifying this dead method."},
			},
			"required": []string{"kind"},
		},
	}
}

func (t *recordFindingTool) IsReadOnly() bool { return false }

func (t *recordFindingTool) artifactBelongsToChallenge(ctx context.Context, artID string) bool {
	if t.board == nil || strings.TrimSpace(artID) == "" {
		return false
	}
	var count int
	err := t.board.DB().QueryRowContext(ctx, `SELECT COUNT(*) FROM artifacts WHERE id = ? AND challenge_id = ?`, artID, t.challenge).Scan(&count)
	return err == nil && count > 0
}

// verifyArtifactQuote checks that verbatim_quote actually occurs inside the
// cited artifact file on disk (exact substring or whitespace-normalized match),
// preventing hallucinated quotes from entering the blackboard as verified facts.
// When the artifact record has no readable file path (e.g. synthetic unit-test
// artifacts), it falls back to trusting artifact ownership.
func (t *recordFindingTool) verifyArtifactQuote(ctx context.Context, artID, quote string) (verified bool, checked bool) {
	q := strings.TrimSpace(quote)
	if q == "" || t.board == nil {
		return false, false
	}
	art, err := t.board.GetArtifact(ctx, artID)
	if err != nil || art == nil || strings.TrimSpace(art.FilePath) == "" {
		return false, false
	}
	f, err := os.Open(art.FilePath)
	if err != nil {
		return false, false
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 2<<20))
	if err != nil {
		return false, false
	}
	body := string(data)
	if strings.Contains(body, q) {
		return true, true
	}
	normBody := strings.Join(strings.Fields(body), " ")
	normQuote := strings.Join(strings.Fields(q), " ")
	if len([]rune(normQuote)) >= 3 && strings.Contains(normBody, normQuote) {
		return true, true
	}
	return false, true
}

func isKeyAssetFact(factKind, title, summary string) bool {
	switch strings.ToLower(strings.TrimSpace(factKind)) {
	case "cred", "loot", "goal_met":
		return true
	case "vuln":
		low := strings.ToLower(title + " " + summary)
		for _, kw := range []string{"foothold", "shell", "rce", "admin", "token", "cookie", "jwt", "session", "credential", "password", "secret", "key", "arbitrary file"} {
			if strings.Contains(low, kw) {
				return true
			}
		}
	}
	return false
}

func (t *recordFindingTool) dedupCheck(key string) string {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.seen == nil {
		return ""
	}
	return t.seen[key]
}

func (t *recordFindingTool) dedupStore(key, id string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.seen == nil {
		t.seen = make(map[string]string)
	}
	t.seen[key] = id
}

func (t *recordFindingTool) mirrorToRoom(ctx context.Context, body string, artID string, refs []board.RecordRef) {
	if t.board == nil || t.runner == nil || !t.runner.features.BoardSync {
		return
	}
	if flagIn(body) {
		return
	}
	_, _, _ = t.board.PostMessage(ctx, board.ChatMessage{
		Channel:        t.challenge,
		AuthorOperator: t.operatorID,
		AuthorRole:     "system",
		Kind:           board.MsgSystem,
		Body:           clip(body, 600),
		ArtifactID:     artID,
		BasedOn:        refs,
	})
}

func (t *recordFindingTool) Execute(ctx context.Context, argsJSON string) (string, error) {
	var in struct {
		Kind          string         `json:"kind"`
		FactKind      string         `json:"fact_kind"`
		SignalKind    string         `json:"signal_kind"`
		Title         string         `json:"title"`
		Summary       string         `json:"summary"`
		VerbatimQuote string         `json:"verbatim_quote"`
		ArtifactID    string         `json:"artifact_id"`
		BasedOn       []string       `json:"based_on"`
		Payload       map[string]any `json:"payload"`
		Priority      float64        `json:"priority"`
		Method        string         `json:"method"`
		Scope         string         `json:"scope"`
		Why           string         `json:"why"`
		Matches       []string       `json:"matches"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &in); err != nil {
		return "", fmt.Errorf("invalid record_finding args: %w", err)
	}
	if !t.noFlags && flagIn(in.Title+" "+in.Summary+" "+in.VerbatimQuote+" "+in.Method+" "+in.Why) {
		return "record_finding refused: findings must not contain raw flags; call submit_flag directly with the flag and artifact_id", nil
	}

	kind := strings.ToLower(strings.TrimSpace(in.Kind))
	now := time.Now()
	artID := strings.TrimSpace(in.ArtifactID)

	switch kind {
	case "fact":
		title := strings.TrimSpace(in.Title)
		if title == "" {
			return "record_finding refused: title is required for kind=fact", nil
		}
		if !t.artifactBelongsToChallenge(ctx, artID) {
			return fmt.Sprintf("record_finding refused: artifact_id %q was not found on challenge %s; pass the exact artifact_id=art_... from a tool output", artID, t.challenge), nil
		}
		fk := strings.TrimSpace(in.FactKind)
		if fk == "" {
			fk = "endpoint"
		}
		dkey := "fact|" + strings.ToLower(fk+"|"+title)
		if prev := t.dedupCheck(dkey); prev != "" {
			return "already recorded on board as " + prev, nil
		}
		fullSummary := strings.TrimSpace(in.Summary)
		if vq := strings.TrimSpace(in.VerbatimQuote); vq != "" {
			verified, checked := t.verifyArtifactQuote(ctx, artID, vq)
			if checked && !verified {
				_ = t.board.RecordGuardEvent(ctx, "quote_rejected", t.challenge, fmt.Sprintf("%s cited %s with non-matching quote %q", t.operatorID, artID, clip(vq, 120)))
				return fmt.Sprintf("record_finding refused: verbatim_quote was NOT found verbatim inside artifact %s. Inspect the artifact with read_artifact and pass an exact contiguous substring from it (or omit verbatim_quote if recording an unquoted observation).", artID), nil
			}
			tag := "[verbatim: "
			if verified {
				tag = "[verified-quote: "
			}
			if !strings.Contains(fullSummary, vq) {
				if fullSummary != "" {
					fullSummary += " " + tag + clip(vq, 280) + "]"
				} else {
					fullSummary = tag + clip(vq, 280) + "]"
				}
			} else if verified && !strings.Contains(fullSummary, "[verified-quote:") {
				fullSummary += " [verified-quote: " + clip(vq, 160) + "]"
			}
		}
		id, err := t.board.AddFact(ctx, board.Fact{
			ChallengeID:        t.challenge,
			Kind:               fk,
			Title:              clip(title, 160),
			Summary:            clip(fullSummary, 600),
			EvidenceArtifactID: artID,
			CreatorOperator:    t.operatorID,
			CreatedAt:          now,
		})
		if err != nil {
			return fmt.Sprintf("record_finding error: %v", err), nil
		}
		t.dedupStore(dkey, id)
		linkReport(ctx, t.board, t.logf, t.challenge, board.RecFact, id, in.BasedOn)
		_ = t.board.RecordOperatorReads(ctx, t.operatorID, []board.RecordRef{{Kind: board.RecFact, ID: id}})

		prefix := dagMirrorPrefix
		if isKeyAssetFact(fk, title, in.Summary) {
			prefix = keyAssetPrefix
		}
		mirror := fmt.Sprintf("%s %s (%s) by %s: %s", prefix, id, fk, t.operatorID, clip(title, 140))
		if s := fullSummary; s != "" {
			mirror += " — " + clip(s, 360)
		}
		mirror += " [artifact=" + artID + "]"
		t.mirrorToRoom(ctx, mirror, artID, []board.RecordRef{{Kind: board.RecFact, ID: id}})
		return fmt.Sprintf("recorded fact %s (%s)", id, fk), nil

	case "signal":
		title := strings.TrimSpace(in.Title)
		if title == "" {
			return "record_finding refused: title is required for kind=signal", nil
		}
		if !t.artifactBelongsToChallenge(ctx, artID) {
			return fmt.Sprintf("record_finding refused: artifact_id %q was not found on challenge %s; pass the exact artifact_id=art_... from a tool output", artID, t.challenge), nil
		}
		sk := board.SignalKind(strings.TrimSpace(in.SignalKind))
		if sk == "" {
			sk = board.SigVulnLead
		}
		dkey := "signal|" + strings.ToLower(string(sk)+"|"+title)
		if prev := t.dedupCheck(dkey); prev != "" {
			return "already recorded on board as " + prev, nil
		}
		payloadMap := in.Payload
		if payloadMap == nil && strings.TrimSpace(in.Summary) != "" {
			payloadMap = map[string]any{"summary": clip(strings.TrimSpace(in.Summary), 500)}
		}
		pJSON, _ := json.Marshal(payloadMap)
		w := in.Priority
		if w <= 0 {
			w = 3.0
		}
		if w > 10.0 {
			w = 10.0
		}
		id, err := t.board.EmitSignal(ctx, board.Signal{
			ChallengeID:        t.challenge,
			Kind:               sk,
			Title:              clip(title, 200),
			PayloadJSON:        clip(string(pJSON), 2000),
			EvidenceArtifactID: artID,
			PriorityBase:       w,
			CreatorOperator:    t.operatorID,
			CreatedAt:          now,
		})
		if err != nil {
			return fmt.Sprintf("record_finding error: %v", err), nil
		}
		t.dedupStore(dkey, id)
		linkReport(ctx, t.board, t.logf, t.challenge, board.RecSignal, id, in.BasedOn)
		_ = t.board.RecordOperatorReads(ctx, t.operatorID, []board.RecordRef{{Kind: board.RecSignal, ID: id}})
		t.mirrorToRoom(ctx, fmt.Sprintf("%s %s (%s) by %s: %s [artifact=%s]", dagMirrorPrefix, id, sk, t.operatorID, clip(title, 160), artID), artID, []board.RecordRef{{Kind: board.RecSignal, ID: id}})
		return fmt.Sprintf("recorded signal %s (%s)", id, sk), nil

	case "dead_end":
		method := strings.TrimSpace(in.Method)
		if method == "" {
			method = strings.TrimSpace(in.Title)
		}
		why := strings.TrimSpace(in.Why)
		if why == "" {
			why = strings.TrimSpace(in.Summary)
		}
		if method == "" || why == "" {
			return "record_finding refused: method and why are required for kind=dead_end", nil
		}
		dkey := "dead|" + strings.ToLower(method)
		if prev := t.dedupCheck(dkey); prev != "" {
			return "already recorded on board as " + prev, nil
		}
		id, err := t.board.RecordDeadWay(ctx, board.DeadWay{
			ChallengeID:     t.challenge,
			CreatorOperator: t.operatorID,
			Method:          clip(method, 300),
			Scope:           clip(strings.TrimSpace(in.Scope), 600),
			Why:             clip(why, 600),
			Matches:         in.Matches,
		})
		if err != nil {
			return fmt.Sprintf("record_finding error: %v", err), nil
		}
		t.dedupStore(dkey, id)
		linkReport(ctx, t.board, t.logf, t.challenge, board.RecDead, id, in.BasedOn)
		t.mirrorToRoom(ctx, fmt.Sprintf("%s %s (dead_end) by %s: %s — %s", dagMirrorPrefix, id, t.operatorID, clip(method, 140), clip(why, 180)), "", []board.RecordRef{{Kind: board.RecDead, ID: id}})
		return fmt.Sprintf("recorded dead_end %s", id), nil

	default:
		return fmt.Sprintf("record_finding refused: unknown kind %q (use fact, signal, or dead_end)", in.Kind), nil
	}
}

// SoftStopSignals gracefully soft-stops active sessions on challengeID whose
// claimed signal is in signals, steering each into its ConcludeBudget wrap-up
// so independent findings are preserved while freeing capacity for replanning.
func (sr *SquadRunner) SoftStopSignals(challengeID string, signals map[string]bool) int {
	if sr == nil || challengeID == "" || len(signals) == 0 {
		return 0
	}
	type hit struct {
		operatorID string
		sigID      string
		sess       interface {
			Steer(string)
			SoftStop()
		}
	}
	var targets []hit
	sr.mu.Lock()
	sigMap := sr.sessionSignals[challengeID]
	sessMap := sr.sessions[challengeID]
	for operatorID, sigID := range sigMap {
		if !signals[sigID] {
			continue
		}
		if sess := sessMap[operatorID]; sess != nil {
			targets = append(targets, hit{operatorID: operatorID, sigID: sigID, sess: sess})
		}
	}
	sr.mu.Unlock()

	for _, h := range targets {
		h.sess.Steer("[CAUSAL GRAPH INVALIDATION] Your current signal (" + h.sigID + ") rests on an upstream conclusion that was just refuted on the blackboard. Wrap up immediately and report any independent facts or dead_ends.")
		h.sess.SoftStop()
	}
	return len(targets)
}
