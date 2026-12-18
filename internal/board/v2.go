package board

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"
)

// migrateSchema adds v2 columns and indexes idempotently so older blackboards
// (e.g. run2/run3) open and upgrade cleanly without losing any data.
func migrateSchema(db *sql.DB) error {
	addCol := func(table, col, def string) error {
		rows, err := db.Query(fmt.Sprintf(`PRAGMA table_info(%s)`, table))
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var cid int
			var name, typ string
			var notnull int
			var dflt sql.NullString
			var pk int
			if err := rows.Scan(&cid, &name, &typ, &notnull, &dflt, &pk); err != nil {
				return err
			}
			if name == col {
				return nil
			}
		}
		if err := rows.Err(); err != nil {
			return err
		}
		_, err = db.Exec(fmt.Sprintf(`ALTER TABLE %s ADD COLUMN %s %s`, table, col, def))
		return err
	}
	cols := [][3]string{
		{"challenges", "container_starts", "INTEGER NOT NULL DEFAULT 0"},
		{"challenges", "reset_count", "INTEGER NOT NULL DEFAULT 0"},
		{"challenges", "park_count", "INTEGER NOT NULL DEFAULT 0"},
		{"plan_roles", "lane", "TEXT NOT NULL DEFAULT ''"},
		{"plan_roles", "scope_key", "TEXT NOT NULL DEFAULT ''"},
	}
	for _, c := range cols {
		if err := addCol(c[0], c[1], c[2]); err != nil {
			return err
		}
	}
	idxs := []string{
		`CREATE INDEX IF NOT EXISTS idx_bee_calls_bee ON bee_calls(bee_id)`,
		`CREATE INDEX IF NOT EXISTS idx_guard_events_chal ON guard_events(challenge_id, kind)`,
		`CREATE INDEX IF NOT EXISTS idx_bee_looks_chal ON bee_looks(challenge_id, action)`,
		`CREATE INDEX IF NOT EXISTS idx_chat_messages_chan_kind ON chat_messages(channel, kind)`,
		`CREATE INDEX IF NOT EXISTS idx_flag_ledger_chal ON flag_ledger(challenge_id, status)`,
	}
	for _, stmt := range idxs {
		if _, err := db.Exec(stmt); err != nil {
			return err
		}
	}
	return nil
}

func (b *Board) IncrementContainerStarts(ctx context.Context, challengeID string) error {
	_, err := b.db.ExecContext(ctx, `UPDATE challenges SET container_starts = container_starts + 1, updated_at = ? WHERE id = ?`, time.Now().Unix(), challengeID)
	return err
}

func (b *Board) IncrementResetCount(ctx context.Context, challengeID string) error {
	_, err := b.db.ExecContext(ctx, `UPDATE challenges SET reset_count = reset_count + 1, updated_at = ? WHERE id = ?`, time.Now().Unix(), challengeID)
	return err
}

func (b *Board) IncrementParkCount(ctx context.Context, challengeID string) error {
	_, err := b.db.ExecContext(ctx, `UPDATE challenges SET park_count = park_count + 1, updated_at = ? WHERE id = ?`, time.Now().Unix(), challengeID)
	return err
}

func (b *Board) LoadResetCounts(ctx context.Context) (map[string]int, error) {
	rows, err := b.db.QueryContext(ctx, `SELECT id, reset_count FROM challenges WHERE reset_count > 0`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]int)
	for rows.Next() {
		var id string
		var n int
		if err := rows.Scan(&id, &n); err != nil {
			return nil, err
		}
		out[id] = n
	}
	return out, rows.Err()
}

// ProgressSnapshot captures coarse counters used by the Commander to detect
// consecutive zero-progress rounds and adjust per-challenge operator caps.
type ProgressSnapshot struct {
	Facts    int
	Signals  int
	Flags    int
	DeadEnds int
}

func (b *Board) ProgressSnapshot(ctx context.Context, challengeID string) ProgressSnapshot {
	var s ProgressSnapshot
	_ = b.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM facts WHERE challenge_id = ?`, challengeID).Scan(&s.Facts)
	_ = b.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM signals WHERE challenge_id = ?`, challengeID).Scan(&s.Signals)
	_ = b.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM flag_ledger WHERE challenge_id = ? AND status = 'accepted' AND (last_response IS NULL OR last_response != 'duplicate')`, challengeID).Scan(&s.Flags)
	_ = b.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM dead_ends WHERE challenge_id = ?`, challengeID).Scan(&s.DeadEnds)
	return s
}

// DecayUnverifiedDeadEnds prefixes single-operator dead-ends (those without a
// second independent creator_bee) after a target reset so an early mistaken
// negative cannot permanently lock out valid attack surfaces (e.g. a-03 /login).
func (b *Board) DecayUnverifiedDeadEnds(ctx context.Context, challengeID string) (int64, error) {
	res, err := b.db.ExecContext(ctx, `
		UPDATE dead_ends
		SET reason = '[stale-unverified] ' || reason
		WHERE challenge_id = ?
		  AND instr(creator_bee, ',') = 0
		  AND reason NOT LIKE '[stale-unverified]%'`, challengeID)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	if n > 0 {
		b.bumpVersion(ctx, challengeID)
	}
	return n, nil
}

// HasProvenPrimitive reports whether the board holds a non-refuted breakthrough
// fact (e.g. RCE, uid=0, arbitrary file read) for challengeID.
func (b *Board) HasProvenPrimitive(ctx context.Context, challengeID string) bool {
	facts, err := b.ListFacts(ctx, challengeID, 60)
	if err != nil || len(facts) == 0 {
		return false
	}
	states, _ := b.ChecksOf(ctx, challengeID, factIDsOf(facts))
	for _, f := range facts {
		if states[f.ID] == CheckRefutedState {
			continue
		}
		if isBreakthroughFact(f) {
			return true
		}
	}
	return false
}

// ConfirmedDeadEnds returns fingerprints of dead-ends recorded by at least two
// distinct operators (comma-separated creator_bee).
func (b *Board) ConfirmedDeadEnds(ctx context.Context, challengeID string) []string {
	rows, err := b.db.QueryContext(ctx, `SELECT fingerprint FROM dead_ends WHERE challenge_id = ? AND instr(creator_bee, ',') > 0`, challengeID)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var fp string
		if err := rows.Scan(&fp); err == nil && strings.TrimSpace(fp) != "" {
			out = append(out, strings.ToLower(strings.TrimSpace(fp)))
		}
	}
	return out
}

// UpdateBeeTurns records live turn progress for a running operator.
func (b *Board) UpdateBeeTurns(ctx context.Context, beeID string, turns int) {
	if turns <= 0 || beeID == "" {
		return
	}
	_, _ = b.db.ExecContext(ctx, `UPDATE bee_runs SET turns = ? WHERE id = ? AND ended_at = 0`, turns, beeID)
}

// GraphFor returns a lightweight single-challenge clue graph. When includeReads
// is false, noisy "read" edges are omitted unless needed. When includeCalls is
// false, per-operator tool calls are left empty so callers can lazy-load them.
func (b *Board) GraphFor(ctx context.Context, challengeID string, includeReads, includeCalls bool) (*Graph, error) {
	full, err := b.Graph(ctx)
	if err != nil {
		return nil, err
	}
	out := &Graph{}
	for _, c := range full.Challenges {
		if c.ID == challengeID {
			out.Challenges = append(out.Challenges, c)
		}
	}
	nodeSet := make(map[string]bool)
	for _, n := range full.Nodes {
		if n.Chal == challengeID {
			out.Nodes = append(out.Nodes, n)
			nodeSet[n.ID] = true
		}
	}
	for _, e := range full.Edges {
		if !nodeSet[e.From] || !nodeSet[e.To] {
			continue
		}
		if !includeReads && e.Kind == EdgeRead {
			continue
		}
		out.Edges = append(out.Edges, e)
	}
	for _, bee := range full.Bees {
		if bee.Chal != challengeID {
			continue
		}
		if !includeCalls {
			bee.Calls = nil
		}
		out.Bees = append(out.Bees, bee)
	}
	return out, nil
}

// BeeCallsOf returns the recorded tool calls of one operator run, in order.
func (b *Board) BeeCallsOf(ctx context.Context, beeID string) ([]GraphCall, error) {
	rows, err := b.db.QueryContext(ctx, `SELECT turn, tool, arguments, result FROM bee_calls WHERE bee_id = ? ORDER BY idx ASC`, beeID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []GraphCall
	for rows.Next() {
		var turn int
		var tool, args, res string
		if err := rows.Scan(&turn, &tool, &args, &res); err != nil {
			return nil, err
		}
		out = append(out, GraphCall{
			Turn:      turn,
			Tool:      tool,
			Arguments: args,
			Result:    res,
			Refused:   strings.Contains(res, markGuard) || strings.Contains(res, markScope),
			Cancelled: strings.Contains(res, markCancel),
			Failed:    strings.HasPrefix(strings.TrimSpace(res), markToolFail),
		})
	}
	return out, rows.Err()
}

// PeerReplyCount reports how many non-commander/non-operator replies exist for
// a given parent message id (used to prevent spammy infinite back-and-forth).
func (b *Board) PeerReplyCount(ctx context.Context, channel, replyTo string) int {
	if replyTo == "" {
		return 0
	}
	var n int
	_ = b.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM chat_messages WHERE channel = ? AND reply_to = ? AND author_role NOT IN ('queen','commander','operator')`, channel, replyTo).Scan(&n)
	return n
}

// ChallengeTelemetry holds aggregated metrics for a single challenge.
type ChallengeTelemetry struct {
	ChallengeID       string           `json:"challenge_id"`
	Title             string           `json:"title"`
	Track             string           `json:"track"`
	Difficulty        string           `json:"difficulty"`
	Status            string           `json:"status"`
	Points            int              `json:"points"`
	ActiveSec         int64            `json:"active_sec"`
	ContainerStarts   int              `json:"container_starts"`
	ResetCount        int              `json:"reset_count"`
	ParkCount         int              `json:"park_count"`
	FirstStartedAt    int64            `json:"first_started_at"`
	FirstFlagSec      *int64           `json:"time_to_first_flag_sec,omitempty"`
	TokensTotal       int64            `json:"tokens_total"`
	TokensPrompt      int64            `json:"tokens_prompt"`
	TokensCompletion  int64            `json:"tokens_completion"`
	MaxPromptTokens   int64            `json:"max_prompt_tokens"`
	CostUSD           float64          `json:"cost_usd"`
	TokensByTier      map[string]int64 `json:"tokens_by_tier"`
	LLMCalls          int              `json:"llm_calls"`
	ToolCalls         int              `json:"tool_calls"`
	OperatorsTotal    int              `json:"operators_total"`
	OperatorsActive   int              `json:"operators_active"`
	OperatorsByRole   map[string]int   `json:"operators_by_role"`
	OperatorsByStatus map[string]int   `json:"operators_by_outcome"`
	OverwatchSteers   int              `json:"overwatch_steers"`
	OverwatchKills    int              `json:"overwatch_kills"`
	GuardCmdRefused   int              `json:"guard_cmd_refused"`
	GuardScopeDenied  int              `json:"guard_scope_denied"`
	FlagsValid        int              `json:"flags_valid"`
	FlagsDuplicate    int              `json:"flags_duplicate"`
	FlagsRejected     int              `json:"flags_rejected"`
	ChatMessages      int              `json:"chat_messages"`
	PeerReplies       int              `json:"peer_replies"`
	HelpRequests      int              `json:"help_requests"`
}

// TimelinePoint marks a cumulative score/token milestone for charting.
type TimelinePoint struct {
	At          int64  `json:"at"`
	ChallengeID string `json:"challenge_id"`
	ValidFlags  int    `json:"valid_flags"`
	TokensTotal int64  `json:"tokens_total"`
}

// TelemetryReport is the full run telemetry snapshot for the console.
type TelemetryReport struct {
	GeneratedAt     int64                `json:"generated_at"`
	TokensTotal     int64                `json:"tokens_total"`
	TokensPrompt    int64                `json:"tokens_prompt"`
	TokensOut       int64                `json:"tokens_completion"`
	MaxPromptTokens int64                `json:"max_prompt_tokens"`
	CostUSD         float64              `json:"cost_usd"`
	TokensByTier    map[string]int64     `json:"tokens_by_tier"`
	LLMCalls        int                  `json:"llm_calls"`
	ToolCalls       int                  `json:"tool_calls"`
	OperatorsTotal  int                  `json:"operators_total"`
	OperatorsActive int                  `json:"operators_active"`
	ContainerStarts int                  `json:"container_starts"`
	ResetCount      int                  `json:"reset_count"`
	ChatTotal       int                  `json:"chat_total"`
	GlobalMessages  int                  `json:"global_messages"`
	PeerReplies     int                  `json:"peer_replies"`
	Challenges      []ChallengeTelemetry `json:"challenges"`
	Timeline        []TimelinePoint      `json:"timeline"`
}

// Telemetry aggregates per-challenge and global operational metrics directly
// from SQLite. Safe to call on older blackboards.
func (b *Board) Telemetry(ctx context.Context) (*TelemetryReport, error) {
	rep := &TelemetryReport{
		GeneratedAt:  time.Now().Unix(),
		TokensByTier: map[string]int64{},
	}
	chals, err := b.ListChallenges(ctx)
	if err != nil {
		return nil, err
	}
	byID := make(map[string]*ChallengeTelemetry, len(chals))
	order := make([]string, 0, len(chals))
	for _, c := range chals {
		ct := &ChallengeTelemetry{
			ChallengeID:       c.ID,
			Title:             c.Title,
			Track:             string(c.Track),
			Difficulty:        string(c.Difficulty),
			Status:            string(c.Status),
			Points:            c.BasePoints,
			ActiveSec:         c.ActiveElapsedSec,
			ContainerStarts:   c.ContainerStarts,
			ResetCount:        c.ResetCount,
			ParkCount:         c.ParkCount,
			FirstStartedAt:    c.FirstStartedAt,
			TokensByTier:      map[string]int64{},
			OperatorsByRole:   map[string]int{},
			OperatorsByStatus: map[string]int{},
		}
		byID[c.ID] = ct
		order = append(order, c.ID)
		rep.ContainerStarts += c.ContainerStarts
		rep.ResetCount += c.ResetCount
	}

	// Token ledger aggregation.
	if rows, err := b.db.QueryContext(ctx, `SELECT challenge_id, tier, COALESCE(SUM(prompt_tokens),0), COALESCE(SUM(completion_tokens),0), COALESCE(MAX(prompt_tokens),0), COALESCE(SUM(cost_usd),0), COUNT(*) FROM token_ledger GROUP BY challenge_id, tier`); err == nil {
		for rows.Next() {
			var cid, tier string
			var pt, ct, mp int64
			var cost float64
			var calls int
			if err := rows.Scan(&cid, &tier, &pt, &ct, &mp, &cost, &calls); err != nil {
				continue
			}
			tot := pt + ct
			rep.TokensTotal += tot
			rep.TokensPrompt += pt
			rep.TokensOut += ct
			rep.CostUSD += cost
			rep.LLMCalls += calls
			if mp > rep.MaxPromptTokens {
				rep.MaxPromptTokens = mp
			}
			if tier != "" {
				rep.TokensByTier[tier] += tot
			}
			if item, ok := byID[cid]; ok {
				item.TokensTotal += tot
				item.TokensPrompt += pt
				item.TokensCompletion += ct
				item.CostUSD += cost
				item.LLMCalls += calls
				if mp > item.MaxPromptTokens {
					item.MaxPromptTokens = mp
				}
				if tier != "" {
					item.TokensByTier[tier] += tot
				}
			}
		}
		rows.Close()
	}

	// Bee/operator runs.
	if rows, err := b.db.QueryContext(ctx, `SELECT challenge_id, role, outcome, ended_at FROM bee_runs`); err == nil {
		for rows.Next() {
			var cid, role, outcome string
			var ended int64
			if err := rows.Scan(&cid, &role, &outcome, &ended); err != nil {
				continue
			}
			rep.OperatorsTotal++
			active := ended == 0
			if active {
				rep.OperatorsActive++
			}
			if item, ok := byID[cid]; ok {
				item.OperatorsTotal++
				if active {
					item.OperatorsActive++
				}
				if role != "" {
					item.OperatorsByRole[role]++
				}
				st := outcome
				if st == "" {
					st = "running"
				}
				item.OperatorsByStatus[st]++
			}
		}
		rows.Close()
	}

	// Tool calls per challenge (join bee_calls -> bee_runs).
	if rows, err := b.db.QueryContext(ctx, `SELECT r.challenge_id, COUNT(*) FROM bee_calls c JOIN bee_runs r ON c.bee_id = r.id GROUP BY r.challenge_id`); err == nil {
		for rows.Next() {
			var cid string
			var n int
			if err := rows.Scan(&cid, &n); err == nil {
				rep.ToolCalls += n
				if item, ok := byID[cid]; ok {
					item.ToolCalls = n
				}
			}
		}
		rows.Close()
	}

	// Observer/Overwatch looks.
	if rows, err := b.db.QueryContext(ctx, `SELECT challenge_id, action, COUNT(*) FROM bee_looks GROUP BY challenge_id, action`); err == nil {
		for rows.Next() {
			var cid, action string
			var n int
			if err := rows.Scan(&cid, &action, &n); err == nil {
				if item, ok := byID[cid]; ok {
					if action == "steer" {
						item.OverwatchSteers += n
					} else if action == "kill" {
						item.OverwatchKills += n
					}
				}
			}
		}
		rows.Close()
	}

	// Guard events.
	if rows, err := b.db.QueryContext(ctx, `SELECT challenge_id, kind, COUNT(*) FROM guard_events GROUP BY challenge_id, kind`); err == nil {
		for rows.Next() {
			var cid, kind string
			var n int
			if err := rows.Scan(&cid, &kind, &n); err == nil {
				if item, ok := byID[cid]; ok {
					if kind == "cmd_guard" {
						item.GuardCmdRefused += n
					} else {
						item.GuardScopeDenied += n
					}
				}
			}
		}
		rows.Close()
	}

	// Flag ledger.
	if rows, err := b.db.QueryContext(ctx, `SELECT challenge_id, status, last_response, created_at FROM flag_ledger ORDER BY created_at ASC`); err == nil {
		validCum := 0
		firstFlagAt := map[string]int64{}
		for rows.Next() {
			var cid, status, resp string
			var at int64
			if err := rows.Scan(&cid, &status, &resp, &at); err != nil {
				continue
			}
			item := byID[cid]
			switch {
			case status == "accepted" && resp == "duplicate":
				if item != nil {
					item.FlagsDuplicate++
				}
			case status == "accepted":
				validCum++
				if item != nil {
					item.FlagsValid++
				}
				if _, seen := firstFlagAt[cid]; !seen {
					firstFlagAt[cid] = at
				}
				rep.Timeline = append(rep.Timeline, TimelinePoint{At: at, ChallengeID: cid, ValidFlags: validCum})
			case status == "rejected":
				if item != nil {
					item.FlagsRejected++
				}
			}
		}
		rows.Close()
		for cid, at := range firstFlagAt {
			if item, ok := byID[cid]; ok && item.FirstStartedAt > 0 && at >= item.FirstStartedAt {
				dt := at - item.FirstStartedAt
				item.FirstFlagSec = &dt
			}
		}
	}

	// Chat stats.
	if rows, err := b.db.QueryContext(ctx, `SELECT channel, author_role, kind, CASE WHEN reply_to != '' THEN 1 ELSE 0 END, COUNT(*) FROM chat_messages GROUP BY 1, 2, 3, 4`); err == nil {
		for rows.Next() {
			var ch, role, kind string
			var hasReply, n int
			if err := rows.Scan(&ch, &role, &kind, &hasReply, &n); err != nil {
				continue
			}
			rep.ChatTotal += n
			if ch == GlobalChannel {
				rep.GlobalMessages += n
				continue
			}
			isPeerReply := kind == MsgReply && hasReply == 1 && role != "queen" && role != "commander" && role != "operator"
			if isPeerReply {
				rep.PeerReplies += n
			}
			if item, ok := byID[ch]; ok {
				item.ChatMessages += n
				if isPeerReply {
					item.PeerReplies += n
				}
				if kind == MsgHelp {
					item.HelpRequests += n
				}
			}
		}
		rows.Close()
	}

	rep.Challenges = make([]ChallengeTelemetry, 0, len(order))
	for _, id := range order {
		rep.Challenges = append(rep.Challenges, *byID[id])
	}
	return rep, nil
}
