package board

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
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
		{"challenges", "task_kind", "TEXT NOT NULL DEFAULT ''"},
		{"challenges", "write_policy", "TEXT NOT NULL DEFAULT ''"},
		{"challenges", "workspace_dir", "TEXT NOT NULL DEFAULT ''"},
		{"plan_roles", "lane", "TEXT NOT NULL DEFAULT ''"},
		{"plan_roles", "scope_key", "TEXT NOT NULL DEFAULT ''"},
		{"plan_roles", "accept_check", "TEXT NOT NULL DEFAULT ''"},
		{"plan_roles", "deps_json", "TEXT NOT NULL DEFAULT '[]'"},
		{"plan_roles", "read_only", "INTEGER NOT NULL DEFAULT 0"},
	}
	for _, c := range cols {
		if err := addCol(c[0], c[1], c[2]); err != nil {
			return err
		}
	}
	idxs := []string{
		`CREATE INDEX IF NOT EXISTS idx_guard_events_chal ON guard_events(challenge_id, kind)`,
		`CREATE INDEX IF NOT EXISTS idx_operator_looks_chal ON operator_looks(challenge_id, action)`,
		`CREATE INDEX IF NOT EXISTS idx_chat_messages_chan_kind ON chat_messages(channel, kind)`,
		`CREATE INDEX IF NOT EXISTS idx_flag_ledger_chal ON flag_ledger(challenge_id, status)`,
		`CREATE INDEX IF NOT EXISTS idx_dead_way_parts_chal ON dead_way_parts(challenge_id, dead_id)`,
		`CREATE INDEX IF NOT EXISTS idx_token_ledger_chal_at ON token_ledger(challenge_id, created_at)`,
	}
	for _, stmt := range idxs {
		if _, err := db.Exec(stmt); err != nil {
			return err
		}
	}
	if err := migrateRunsSchema(db, addCol); err != nil {
		return err
	}
	if err := migrateExtensionTables(db); err != nil {
		return err
	}
	return addCol("manual_tasks", "write_policy", "TEXT NOT NULL DEFAULT ''")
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

// ProgressSnapshot captures coarse and substantive counters used by the Commander
// to detect consecutive zero-output waves, grant output-driven milestone leases,
// and evict stalled challenges from scarce target slots.
type ProgressSnapshot struct {
	Facts       int
	Signals     int
	Flags       int
	DeadEnds    int
	Substantive int
}

func (b *Board) ProgressSnapshot(ctx context.Context, challengeID string) ProgressSnapshot {
	var s ProgressSnapshot
	_ = b.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM facts WHERE challenge_id = ?`, challengeID).Scan(&s.Facts)
	_ = b.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM signals WHERE challenge_id = ?`, challengeID).Scan(&s.Signals)
	_ = b.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM flag_ledger WHERE challenge_id = ? AND status = 'accepted' AND LOWER(TRIM(COALESCE(last_response,''))) != 'duplicate'`, challengeID).Scan(&s.Flags)
	_ = b.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM dead_ends WHERE challenge_id = ?`, challengeID).Scan(&s.DeadEnds)

	var candidateIDs []string
	var subFacts []Fact
	if fRows, err := b.db.QueryContext(ctx, `SELECT id, kind, title, summary FROM facts WHERE challenge_id = ?`, challengeID); err == nil {
		for fRows.Next() {
			var f Fact
			if err := fRows.Scan(&f.ID, &f.Kind, &f.Title, &f.Summary); err == nil && IsSubstantiveFact(f) {
				subFacts = append(subFacts, f)
				candidateIDs = append(candidateIDs, f.ID)
			}
		}
		fRows.Close()
	}
	var subSigs []Signal
	if sRows, err := b.db.QueryContext(ctx, `SELECT id, kind, title FROM signals WHERE challenge_id = ?`, challengeID); err == nil {
		for sRows.Next() {
			var sig Signal
			var k string
			if err := sRows.Scan(&sig.ID, &k, &sig.Title); err == nil {
				sig.Kind = SignalKind(k)
				if IsSubstantiveSignal(sig) {
					subSigs = append(subSigs, sig)
					candidateIDs = append(candidateIDs, sig.ID)
				}
			}
		}
		sRows.Close()
	}
	if len(candidateIDs) > 0 {
		states, _ := b.ChecksOf(ctx, challengeID, candidateIDs)
		for _, f := range subFacts {
			if states[f.ID] != CheckRefutedState {
				s.Substantive++
			}
		}
		for _, sig := range subSigs {
			if states[sig.ID] != CheckRefutedState {
				s.Substantive++
			}
		}
	}
	return s
}

// LatestSubstantiveAt returns the most recent creation timestamp of any
// non-refuted substantive breakthrough (L2 fact/signal or L3 accepted flag) on
// challengeID, or the zero Time if none exists.
func (b *Board) LatestSubstantiveAt(ctx context.Context, challengeID string) time.Time {
	var latest int64
	_ = b.db.QueryRowContext(ctx,
		`SELECT COALESCE(MAX(created_at), 0) FROM flag_ledger WHERE challenge_id = ? AND status = 'accepted' AND LOWER(TRIM(COALESCE(last_response,''))) != 'duplicate'`,
		challengeID).Scan(&latest)

	type timedID struct {
		id string
		at int64
	}
	var items []timedID
	var ids []string
	if fRows, err := b.db.QueryContext(ctx, `SELECT id, kind, title, summary, created_at FROM facts WHERE challenge_id = ?`, challengeID); err == nil {
		for fRows.Next() {
			var f Fact
			var ts int64
			if err := fRows.Scan(&f.ID, &f.Kind, &f.Title, &f.Summary, &ts); err == nil && IsSubstantiveFact(f) {
				items = append(items, timedID{id: f.ID, at: ts})
				ids = append(ids, f.ID)
			}
		}
		fRows.Close()
	}
	if sRows, err := b.db.QueryContext(ctx, `SELECT id, kind, title, created_at FROM signals WHERE challenge_id = ?`, challengeID); err == nil {
		for sRows.Next() {
			var sig Signal
			var k string
			var ts int64
			if err := sRows.Scan(&sig.ID, &k, &sig.Title, &ts); err == nil {
				sig.Kind = SignalKind(k)
				if IsSubstantiveSignal(sig) {
					items = append(items, timedID{id: sig.ID, at: ts})
					ids = append(ids, sig.ID)
				}
			}
		}
		sRows.Close()
	}
	if len(ids) > 0 {
		states, _ := b.ChecksOf(ctx, challengeID, ids)
		for _, it := range items {
			if states[it.id] != CheckRefutedState && it.at > latest {
				latest = it.at
			}
		}
	}
	if latest <= 0 {
		return time.Time{}
	}
	return time.Unix(latest, 0)
}

// DecayUnverifiedDeadEnds prefixes single-operator dead-ends (those without a
// second independent creator_operator) after a target reset so an early mistaken
// negative cannot permanently lock out valid attack surfaces (e.g. a-03 /login).
func (b *Board) DecayUnverifiedDeadEnds(ctx context.Context, challengeID string) (int64, error) {
	res, err := b.db.ExecContext(ctx, `
		UPDATE dead_ends
		SET reason = '[stale-unverified] ' || reason
		WHERE challenge_id = ?
		  AND instr(creator_operator, ',') = 0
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
	facts, err := b.ListRecentFacts(ctx, challengeID, 80)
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
// distinct operators (comma-separated creator_operator).
func (b *Board) ConfirmedDeadEnds(ctx context.Context, challengeID string) []string {
	rows, err := b.db.QueryContext(ctx, `SELECT fingerprint FROM dead_ends WHERE challenge_id = ? AND instr(creator_operator, ',') > 0`, challengeID)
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

// UpdateOperatorTurns records live turn progress for a running operator.
func (b *Board) UpdateOperatorTurns(ctx context.Context, operatorID string, turns int) {
	if turns <= 0 || operatorID == "" {
		return
	}
	_, _ = b.db.ExecContext(ctx, `UPDATE operator_runs SET turns = ? WHERE id = ? AND ended_at = 0`, turns, operatorID)
}

// GraphFor returns a fast, single-challenge clue graph queried directly by
// challenge_id (never loading the entire blackboard). When includeReads is
// false, noisy "read" edges are skipped in SQL. When includeCalls is false,
// per-operator tool calls are left empty (with aggregate counts preserved) so
// callers can lazy-load them via GET /api/operators/{id}/calls.
func (b *Board) GraphFor(ctx context.Context, challengeID string, includeReads, includeCalls bool) (*Graph, error) {
	ch, err := b.GetChallenge(ctx, challengeID)
	if err != nil {
		return nil, err
	}
	endpoints := ch.TargetEndpoints
	if endpoints == nil {
		endpoints = []string{}
	}
	g := &Graph{
		Challenges: []GraphChallenge{{
			ID: ch.ID, Title: ch.Title, Track: string(ch.Track), Difficulty: string(ch.Difficulty),
			Status: string(ch.Status), Points: ch.BasePoints, Endpoints: endpoints, Description: ch.Description,
		}},
		Nodes:     []GraphNode{},
		Edges:     []GraphEdge{},
		Operators: []GraphOperator{},
	}

	artifactNS := map[string]int64{}
	var firstNS int64
	hasFirst := false
	note := func(ns int64) {
		if ns <= 0 {
			return
		}
		if !hasFirst || ns < firstNS {
			firstNS = ns
			hasFirst = true
		}
	}
	if rows, err := b.db.QueryContext(ctx, `SELECT id, file_path, created_at FROM artifacts WHERE challenge_id = ?`, challengeID); err == nil {
		for rows.Next() {
			var id, path string
			var created int64
			if err := rows.Scan(&id, &path, &created); err == nil {
				ns := artifactTimeNS(path, created)
				artifactNS[id] = ns
				note(ns)
			}
		}
		rows.Close()
	}

	var facts, signals, deads []graphRecord
	readRecs := func(query string, into *[]graphRecord) error {
		rows, err := b.db.QueryContext(ctx, query, challengeID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var r graphRecord
			r.chal = challengeID
			if err := rows.Scan(&r.id, &r.label, &r.kind, &r.summary, &r.artifact, &r.creator, &r.created); err != nil {
				return err
			}
			note(r.created * 1e9)
			*into = append(*into, r)
		}
		return rows.Err()
	}
	if err := readRecs(`SELECT id, title, kind, summary, evidence_artifact_id, creator_operator, created_at FROM facts WHERE challenge_id = ?`, &facts); err != nil {
		return nil, err
	}
	if err := readRecs(`SELECT id, title, kind, payload_json, evidence_artifact_id, creator_operator, created_at FROM signals WHERE challenge_id = ?`, &signals); err != nil {
		return nil, err
	}
	if err := readRecs(`SELECT id, fingerprint, '', reason, '', creator_operator, created_at FROM dead_ends WHERE challenge_id = ?`, &deads); err != nil {
		return nil, err
	}
	runs, err := b.OperatorRunsOf(ctx, challengeID)
	if err != nil {
		return nil, err
	}
	for _, r := range runs {
		if r.StartedNS > 0 {
			note(r.StartedNS)
		} else if r.StartedAt > 0 {
			note(r.StartedAt * 1e9)
		}
	}

	when := func(ns int64) *int64 {
		if !hasFirst {
			return nil
		}
		t := (ns - firstNS) / 1e9
		if t < 0 {
			t = 0
		}
		return &t
	}
	add := func(kind, id, label string, t *int64, detail any) string {
		raw, _ := json.Marshal(detail)
		nid := node(kind, id)
		g.Nodes = append(g.Nodes, GraphNode{ID: nid, Kind: kind, Chal: challengeID, Label: label, T: t, Detail: raw})
		return nid
	}
	zero := int64(0)
	add(NodeTarget, ch.ID, ch.Title, &zero, graphTargetDetail{
		Track: string(ch.Track), Difficulty: string(ch.Difficulty), Status: string(ch.Status),
		Points: ch.BasePoints, Endpoints: endpoints,
	})

	for _, r := range facts {
		if r.kind == "loot" && r.label == "flag captured" {
			continue
		}
		at := when(artifactOr(r.artifact, artifactNS, r.created*1e9))
		add(NodeFact, r.id, r.label, at, graphRecordDetail{Kind: r.kind, Summary: r.summary, Artifact: r.artifact, Creator: r.creator})
	}

	tried := map[string]*graphTried{}
	if b.hasTable(ctx, "signal_attempts") {
		if rows, err := b.db.QueryContext(ctx, `SELECT a.signal_id, a.outcome, COUNT(*) FROM signal_attempts a JOIN signals s ON s.id = a.signal_id WHERE s.challenge_id = ? GROUP BY a.signal_id, a.outcome`, challengeID); err == nil {
			for rows.Next() {
				var sid, outcome string
				var n int
				if rows.Scan(&sid, &outcome, &n) == nil {
					t := tried[sid]
					if t == nil {
						t = &graphTried{}
						tried[sid] = t
					}
					t.Tries += n
					switch outcome {
					case OutcomeOpen:
						t.Open += n
					case OutcomeFailed:
						t.Failed += n
					case OutcomeProgress:
						t.Worked = true
					}
				}
			}
			rows.Close()
		}
	}
	voted := map[string]*graphVoted{}
	if b.hasTable(ctx, "record_votes") {
		if rows, err := b.db.QueryContext(ctx, `SELECT record_id, vote, COUNT(*) FROM record_votes WHERE challenge_id = ? GROUP BY record_id, vote`, challengeID); err == nil {
			for rows.Next() {
				var rid, vote string
				var n int
				if rows.Scan(&rid, &vote, &n) == nil {
					v := voted[rid]
					if v == nil {
						v = &graphVoted{}
						voted[rid] = v
					}
					if vote == "question" {
						v.Questions += n
					} else if vote == "confirm" {
						v.Confirms += n
					}
				}
			}
			rows.Close()
		}
	}
	for _, r := range signals {
		at := when(artifactOr(r.artifact, artifactNS, r.created*1e9))
		add(NodeSignal, r.id, r.label, at, graphRecordDetail{
			Kind: r.kind, Artifact: r.artifact, Creator: r.creator,
			Tried: tried[r.id], Takes: BountyTakes(r.kind, r.summary), Voted: voted[r.id],
		})
	}
	for _, r := range deads {
		add(NodeDead, r.id, r.label, when(r.created*1e9), graphRecordDetail{Summary: r.summary, Creator: r.creator})
	}

	// Accepted non-duplicate flags: emit a distinct NodeFlag card per flag so
	// multi-flag challenges display every captured milestone clearly (never the
	// raw flag value).
	type flagEntry struct {
		nodeKey  string
		artifact string
		created  int64
		index    int
	}
	var flagEntries []flagEntry
	if rows, err := b.db.QueryContext(ctx, `SELECT artifact_id, created_at FROM flag_ledger WHERE challenge_id = ? AND status = 'accepted' AND LOWER(TRIM(COALESCE(last_response,''))) != 'duplicate' ORDER BY created_at ASC`, challengeID); err == nil {
		for rows.Next() {
			var art string
			var created int64
			if rows.Scan(&art, &created) == nil {
				idx := len(flagEntries) + 1
				key := challengeID
				if idx > 1 {
					key = fmt.Sprintf("%s#%d", challengeID, idx)
				}
				flagEntries = append(flagEntries, flagEntry{nodeKey: key, artifact: art, created: created, index: idx})
			}
		}
		rows.Close()
	}
	for _, fe := range flagEntries {
		label := "Flag"
		if len(flagEntries) > 1 {
			label = fmt.Sprintf("Flag #%d", fe.index)
		}
		at := when(artifactOr(fe.artifact, artifactNS, fe.created*1e9))
		add(NodeFlag, fe.nodeKey, label, at, map[string]any{"artifact": fe.artifact, "index": fe.index})
	}

	links, err := b.ListLinks(ctx, challengeID)
	if err != nil {
		return nil, err
	}
	linkedChat := map[string]bool{}
	for _, l := range links {
		if l.SrcKind == RecChat {
			linkedChat[l.SrcID] = true
		}
		if l.DstKind == RecChat {
			linkedChat[l.DstID] = true
		}
	}
	chatIDs := make([]string, 0, len(linkedChat))
	for id := range linkedChat {
		chatIDs = append(chatIDs, id)
	}
	sort.Strings(chatIDs)
	for _, id := range chatIDs {
		if m, err := b.Message(ctx, id); err == nil && m != nil {
			add(NodeChat, m.ID, clipRunes(m.Body, 80), when(m.CreatedAt*1e9), graphChatDetail{Kind: m.Kind, Author: m.AuthorOperator, Body: m.Body})
		}
	}

	// Batch operator token totals for this challenge.
	tokByOp := map[string]int64{}
	if rows, err := b.db.QueryContext(ctx, `SELECT operator_id, COALESCE(SUM(prompt_tokens + completion_tokens), 0) FROM token_ledger WHERE challenge_id = ? GROUP BY operator_id`, challengeID); err == nil {
		for rows.Next() {
			var bid string
			var tot int64
			if rows.Scan(&bid, &tot) == nil {
				tokByOp[bid] = tot
			}
		}
		rows.Close()
	}

	type callAgg struct {
		count   int
		refused int
		stopped bool
	}
	aggByOp := map[string]callAgg{}
	if !includeCalls && len(runs) > 0 {
		if rows, err := b.db.QueryContext(ctx, `SELECT c.operator_id, COUNT(*),
			COALESCE(SUM(CASE WHEN TRIM(c.result) LIKE '[BLACKLANCE_CMD_GUARD%' OR TRIM(c.result) LIKE '[BLACKLANCE_SCOPE_GUARD%' THEN 1 ELSE 0 END), 0),
			COALESCE(MAX(CASE WHEN TRIM(c.result) = '[command cancelled]' THEN 1 ELSE 0 END), 0)
			FROM operator_calls c JOIN operator_runs r ON r.id = c.operator_id WHERE r.challenge_id = ? GROUP BY c.operator_id`, challengeID); err == nil {
			for rows.Next() {
				var bid string
				var cnt, ref, st int
				if rows.Scan(&bid, &cnt, &ref, &st) == nil {
					aggByOp[bid] = callAgg{count: cnt, refused: ref, stopped: st == 1}
				}
			}
			rows.Close()
		}
	}

	produced := map[string]map[string]bool{}
	for _, r := range runs {
		gb := GraphOperator{ID: r.ID, Chal: r.ChallengeID, Role: r.Role, Tier: r.Tier, Tokens: tokByOp[r.ID], Calls: []GraphCall{}}
		callCount := 0
		if includeCalls {
			calls, err := b.OperatorCallsOf(ctx, r.ID)
			if err != nil {
				return nil, err
			}
			produced[r.ID] = map[string]bool{}
			for _, c := range calls {
				gc := graphCall(c)
				gb.Calls = append(gb.Calls, gc)
				if gc.Refused {
					gb.Refused++
				}
				if gc.Cancelled {
					gb.Stopped = true
				}
				for _, m := range reArtifactRef.FindAllStringSubmatch(c.Result, -1) {
					produced[r.ID][m[1]] = true
				}
			}
			callCount = len(gb.Calls)
		} else {
			ag := aggByOp[r.ID]
			callCount = ag.count
			gb.Refused = ag.refused
			gb.Stopped = ag.stopped
		}
		g.Operators = append(g.Operators, gb)
		ns := r.StartedNS
		if ns == 0 {
			ns = r.StartedAt * 1e9
		}
		add(NodeOperator, r.ID, r.ID, when(ns), graphOperatorDetail{
			Role: r.Role, Tier: r.Tier, Outcome: r.Outcome, Turns: r.Turns,
			Claimed: r.Claimed, Mission: r.Mission, Refused: gb.Refused, Stopped: gb.Stopped,
			Tokens: gb.Tokens, Calls: callCount,
		})
	}

	nodeSet := make(map[string]bool, len(g.Nodes))
	for _, n := range g.Nodes {
		nodeSet[n.ID] = true
	}
	best := map[[2]string]string{}
	link := func(from, to, kind string) {
		if from == "" || to == "" || from == to || !nodeSet[from] || !nodeSet[to] {
			return
		}
		pair := [2]string{from, to}
		if old, ok := best[pair]; !ok || edgeRank[kind] < edgeRank[old] {
			best[pair] = kind
		}
	}
	opNode := func(creator string) string {
		// Handle comma-separated deduplicated creators by taking the first owner.
		if idx := strings.IndexByte(creator, ','); idx >= 0 {
			creator = strings.TrimSpace(creator[:idx])
		}
		if strings.HasPrefix(creator, "observer:") {
			return node(NodeOperator, strings.TrimPrefix(creator, "observer:"))
		}
		return node(NodeOperator, creator)
	}
	if len(runs) > 0 {
		link(node(NodeTarget, ch.ID), node(NodeOperator, runs[0].ID), EdgeLaunched)
	}
	for _, r := range facts {
		if r.kind == "loot" && r.label == "flag captured" {
			continue
		}
		link(opNode(r.creator), node(NodeFact, r.id), wroteKind(r.creator))
	}
	for _, r := range signals {
		link(opNode(r.creator), node(NodeSignal, r.id), wroteKind(r.creator))
	}
	for _, r := range deads {
		link(opNode(r.creator), node(NodeDead, r.id), wroteKind(r.creator))
	}
	if includeCalls {
		artOf := map[string]string{}
		for _, r := range facts {
			if r.artifact != "" && !(r.kind == "loot" && r.label == "flag captured") {
				artOf[node(NodeFact, r.id)] = r.artifact
			}
		}
		for _, r := range signals {
			if r.artifact != "" {
				artOf[node(NodeSignal, r.id)] = r.artifact
			}
		}
		for opID, arts := range produced {
			for card, art := range artOf {
				if arts[art] {
					link(node(NodeOperator, opID), card, EdgeEvidence)
				}
			}
		}
	}
	for _, r := range runs {
		if includeReads {
			if reads, err := b.OperatorReads(ctx, r.ID); err == nil {
				for _, ref := range reads {
					link(node(ref.Kind, ref.ID), node(NodeOperator, r.ID), EdgeRead)
				}
			}
		}
		if r.Claimed != "" {
			link(node(NodeSignal, r.Claimed), node(NodeOperator, r.ID), EdgeClaimed)
		}
	}
	// Link each captured flag to the operator that produced its artifact (via
	// loot fact creator first, then operator_calls LIKE match for exact artifact_id).
	lootOpByArt := map[string]string{}
	for _, r := range facts {
		if r.kind == "loot" && r.label == "flag captured" && r.artifact != "" && r.creator != "" {
			lootOpByArt[r.artifact] = r.creator
		}
	}
	for _, fe := range flagEntries {
		if fe.artifact == "" {
			continue
		}
		linked := false
		if includeCalls {
			for opID, arts := range produced {
				if arts[fe.artifact] {
					link(node(NodeOperator, opID), node(NodeFlag, fe.nodeKey), EdgeCaptured)
					linked = true
				}
			}
		} else {
			if bid, ok := lootOpByArt[fe.artifact]; ok {
				link(opNode(bid), node(NodeFlag, fe.nodeKey), EdgeCaptured)
				linked = true
			} else {
				var bid string
				if err := b.db.QueryRowContext(ctx, `SELECT c.operator_id FROM operator_calls c JOIN operator_runs r ON r.id = c.operator_id WHERE r.challenge_id = ? AND c.result LIKE ? LIMIT 1`,
					challengeID, "%artifact_id="+fe.artifact+"%").Scan(&bid); err == nil && bid != "" {
					link(node(NodeOperator, bid), node(NodeFlag, fe.nodeKey), EdgeCaptured)
					linked = true
				}
			}
		}
		if !linked && len(runs) > 0 {
			link(node(NodeTarget, ch.ID), node(NodeFlag, fe.nodeKey), EdgeCaptured)
		}
	}
	for _, l := range links {
		link(node(l.SrcKind, l.SrcID), node(l.DstKind, l.DstID), l.Kind)
	}
	for pair, kind := range best {
		g.Edges = append(g.Edges, GraphEdge{From: pair[0], To: pair[1], Kind: kind})
	}
	sort.Slice(g.Edges, func(i, j int) bool {
		a, b := g.Edges[i], g.Edges[j]
		return a.From < b.From || (a.From == b.From && a.To < b.To)
	})
	return g, nil
}

// AbortOrphanOperatorRuns closes any operator_runs left with ended_at = 0 from a prior
// crashed engine process so they do not pollute running-operator counts or
// othersAtWork prompts.
func (b *Board) AbortOrphanOperatorRuns(ctx context.Context) (int64, error) {
	now := time.Now().Unix()
	res, err := b.db.ExecContext(ctx, `
		UPDATE operator_runs
		SET ended_at = CASE WHEN started_at > 0 AND started_at <= ? THEN ? ELSE ? END,
		    outcome = 'aborted'
		WHERE ended_at = 0`, now, now, now)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// MarkTopologyStale tags facts referencing Docker bridge / internal IPs after a
// target reset so operators re-verify topology instead of hitting swapped IPs.
func (b *Board) MarkTopologyStale(ctx context.Context, challengeID string) (int64, error) {
	res, err := b.db.ExecContext(ctx, `
		UPDATE facts
		SET summary = '[stale-topology: re-verify after reset] ' || summary
		WHERE challenge_id = ?
		  AND (title LIKE '%172.1%' OR title LIKE '%172.2%' OR title LIKE '%172.3%'
		       OR summary LIKE '%172.18.%' OR summary LIKE '%172.19.%' OR summary LIKE '%172.20.%')
		  AND summary NOT LIKE '[stale-topology:%'`, challengeID)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	if n > 0 {
		b.bumpVersion(ctx, challengeID)
	}
	return n, nil
}

// MarkRuntimeStateStale tags ephemeral runtime-state facts (sessions, cookies,
// webshells, temporary uploads, container PIDs, or transient 10.0.x.x addresses)
// with the reset generation so post-reset operators never blindly trust wiped
// container state while static source/binary/CVE facts remain authoritative.
func (b *Board) MarkRuntimeStateStale(ctx context.Context, challengeID string, resetGen int) (int64, error) {
	if resetGen <= 0 {
		resetGen = 1
	}
	tag := fmt.Sprintf("[stale-before-reset-gen%d: re-verify on fresh target] ", resetGen)
	res, err := b.db.ExecContext(ctx, `
		UPDATE facts
		SET summary = ? || summary
		WHERE challenge_id = ?
		  AND kind IN ('cred', 'loot', 'service', 'endpoint', 'vuln')
		  AND summary NOT LIKE '[stale-before-reset-%'
		  AND summary NOT LIKE '[stale-topology:%'
		  AND (
		       LOWER(title || ' ' || summary) LIKE '%cookie%'
		    OR LOWER(title || ' ' || summary) LIKE '%session%'
		    OR LOWER(title || ' ' || summary) LIKE '%phpsessid%'
		    OR LOWER(title || ' ' || summary) LIKE '%webshell%'
		    OR LOWER(title || ' ' || summary) LIKE '%foothold%'
		    OR LOWER(title || ' ' || summary) LIKE '%/tmp/%'
		    OR LOWER(title || ' ' || summary) LIKE '%upload%'
		    OR LOWER(title || ' ' || summary) LIKE '%csrf%'
		  )`, tag, challengeID)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	if n > 0 {
		b.bumpVersion(ctx, challengeID)
	}
	return n, nil
}

// CollabAuditStats summarizes WFA-derived multi-agent collaboration telemetry
// recorded on the blackboard for one challenge.
type CollabAuditStats struct {
	FactsAdopted        int `json:"facts_adopted"`
	VerifiedQuotes      int `json:"verified_quotes"`
	RejectedQuotes      int `json:"rejected_quotes"`
	BlindChecks         int `json:"blind_checks"`
	BlindCheckFlips     int `json:"blind_check_flips"`
	DecisionsFormed     int `json:"decisions_formed"`
	StaleResetDiscarded int `json:"stale_reset_discarded"`
	PlanDedupDropped    int `json:"plan_dedup_dropped"`
}

// CollabAudit queries blackboard provenance, verification, conflict resolution,
// and staleness counters for one challenge.
func (b *Board) CollabAudit(ctx context.Context, challengeID string) CollabAuditStats {
	var s CollabAuditStats
	if b == nil || b.db == nil {
		return s
	}
	// Cross-operator adoption: distinct source facts/signals authored by one
	// operator and explicitly linked via based_on by a different operator.
	_ = b.db.QueryRowContext(ctx, `
		SELECT COUNT(DISTINCT l.src_kind || ':' || l.src_id)
		FROM links l
		LEFT JOIN facts sf ON l.src_kind = 'fact' AND sf.id = l.src_id
		LEFT JOIN signals ss ON l.src_kind = 'signal' AND ss.id = l.src_id
		LEFT JOIN facts df ON l.dst_kind = 'fact' AND df.id = l.dst_id
		LEFT JOIN signals ds ON l.dst_kind = 'signal' AND ds.id = l.dst_id
		WHERE l.challenge_id = ?
		  AND COALESCE(sf.creator_operator, ss.creator_operator, '') <> ''
		  AND COALESCE(df.creator_operator, ds.creator_operator, '') <> ''
		  AND COALESCE(sf.creator_operator, ss.creator_operator, '') <> COALESCE(df.creator_operator, ds.creator_operator, '')`,
		challengeID).Scan(&s.FactsAdopted)
	_ = b.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM facts WHERE challenge_id = ? AND summary LIKE '%[verified-quote:%'`, challengeID).Scan(&s.VerifiedQuotes)
	_ = b.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM guard_events WHERE challenge_id = ? AND kind = 'quote_rejected'`, challengeID).Scan(&s.RejectedQuotes)
	_ = b.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM facts WHERE challenge_id = ? AND kind = 'verification' AND (title LIKE '%[BLIND]%' OR summary LIKE '%[BLIND]%')`, challengeID).Scan(&s.BlindChecks)
	_ = b.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM facts WHERE challenge_id = ? AND kind = 'verification' AND (title LIKE 'REFUTED:%' AND (title LIKE '%[BLIND]%' OR summary LIKE '%[BLIND]%'))`, challengeID).Scan(&s.BlindCheckFlips)
	_ = b.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM facts WHERE challenge_id = ? AND (kind = 'decision' OR title LIKE 'DECISION:%')`, challengeID).Scan(&s.DecisionsFormed)
	_ = b.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM facts WHERE challenge_id = ? AND (summary LIKE '[stale-before-reset-%' OR summary LIKE '[stale-topology:%')`, challengeID).Scan(&s.StaleResetDiscarded)
	_ = b.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM guard_events WHERE challenge_id = ? AND kind = 'plan_dedup'`, challengeID).Scan(&s.PlanDedupDropped)
	return s
}

// PeerReplyCount reports how many non-commander/non-operator replies exist for
// a given parent message id (used to prevent spammy infinite back-and-forth).
func (b *Board) PeerReplyCount(ctx context.Context, channel, replyTo string) int {
	if replyTo == "" {
		return 0
	}
	var n int
	_ = b.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM chat_messages WHERE channel = ? AND reply_to = ? AND author_role NOT IN ('commander','operator','system')`, channel, replyTo).Scan(&n)
	return n
}

// FlagTelemetry holds per-flag incremental telemetry for a captured (valid),
// duplicate, or rejected flag ledger entry. Raw flag values are NEVER exposed;
// FlagMask uses an opaque index + short SHA-256 tag.
type FlagTelemetry struct {
	FlagIndex          int     `json:"flag_index"`
	FlagMask           string  `json:"flag_mask"`
	ChallengeID        string  `json:"challenge_id"`
	Status             string  `json:"status"` // "valid" | "duplicate" | "rejected" | "pending"
	CapturedAt         int64   `json:"captured_at"`
	ElapsedSec         int64   `json:"elapsed_sec"`
	DeltaSec           int64   `json:"delta_sec"`
	TokensDelta        int64   `json:"tokens_delta"`
	PromptDelta        int64   `json:"prompt_delta"`
	CompletionDelta    int64   `json:"completion_delta"`
	CostUSDDelta       float64 `json:"cost_usd_delta"`
	LLMCallsDelta      int     `json:"llm_calls_delta"`
	ToolCallsDelta     int     `json:"tool_calls_delta"`
	OperatorsDelta     int     `json:"operators_delta"`
	CapturedByOperator string  `json:"captured_by_operator"`
	CapturedByRole     string  `json:"captured_by_role"`
	PointsDelta        float64 `json:"points_delta"`
	LastResponse       string  `json:"last_response"`
}

// ChallengeTelemetry holds aggregated metrics for a single challenge plus its
// per-flag incremental breakdown.
type ChallengeTelemetry struct {
	ChallengeID       string           `json:"challenge_id"`
	Title             string           `json:"title"`
	Track             string           `json:"track"`
	Difficulty        string           `json:"difficulty"`
	Status            string           `json:"status"`
	Points            int              `json:"points"`
	ActiveSec         int64            `json:"active_sec"`
	WallElapsedSec    int64            `json:"wall_elapsed_sec"`
	ContainerStarts   int              `json:"container_starts"`
	ResetCount        int              `json:"reset_count"`
	ParkCount         int              `json:"park_count"`
	FirstStartedAt    int64            `json:"first_started_at"`
	FirstFlagSec      *int64           `json:"time_to_first_flag_sec,omitempty"`
	LastFlagAt        int64            `json:"last_flag_at"`
	AvgFlagSec        *int64           `json:"avg_flag_sec,omitempty"`
	TokensPerFlag     *int64           `json:"tokens_per_flag,omitempty"`
	TokensTotal       int64            `json:"tokens_total"`
	TokensPrompt      int64            `json:"tokens_prompt"`
	TokensCompletion  int64            `json:"tokens_completion"`
	MaxPromptTokens   int64            `json:"max_prompt_tokens"`
	CostUSD           float64          `json:"cost_usd"`
	TokensByTier      map[string]int64 `json:"tokens_by_tier"`
	LLMCalls          int              `json:"llm_calls"`
	ToolCalls         int              `json:"tool_calls"`
	ToolsByName       map[string]int   `json:"tools_by_name"`
	OperatorsTotal    int              `json:"operators_total"`
	OperatorsActive   int              `json:"operators_active"`
	AvgOperatorTurns  float64          `json:"avg_operator_turns"`
	OperatorsByRole   map[string]int   `json:"operators_by_role"`
	OperatorsByStatus map[string]int   `json:"operators_by_outcome"`
	FactsCount        int              `json:"facts_count"`
	SignalsCount      int              `json:"signals_count"`
	DeadEndsCount     int              `json:"dead_ends_count"`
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
	Flags             []FlagTelemetry  `json:"flags"`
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
	GeneratedAt           int64                `json:"generated_at"`
	RunID                 string               `json:"run_id"`
	StartedAt             int64                `json:"started_at"`
	EndedAt               int64                `json:"ended_at"`
	DurationSec           int64                `json:"duration_sec"`
	Status                string               `json:"status"`
	Mode                  string               `json:"mode"`
	SolvedChallenges      int                  `json:"solved_challenges"`
	TotalChallenges       int                  `json:"total_challenges"`
	FlagsValid            int                  `json:"flags_valid"`
	FlagsDuplicate        int                  `json:"flags_duplicate"`
	FlagsRejected         int                  `json:"flags_rejected"`
	TokensTotal           int64                `json:"tokens_total"`
	TokensPrompt          int64                `json:"tokens_prompt"`
	TokensOut             int64                `json:"tokens_completion"`
	MaxPromptTokens       int64                `json:"max_prompt_tokens"`
	CostUSD               float64              `json:"cost_usd"`
	PromptCompletionRatio float64              `json:"prompt_completion_ratio"`
	TokensPerMin          float64              `json:"tokens_per_min"`
	PointsPer1MTokens     float64              `json:"points_per_1m_tokens"`
	AvgTimeToFlagSec      *int64               `json:"avg_time_to_flag_sec,omitempty"`
	PeerReplyRate         float64              `json:"peer_reply_rate"`
	DedupHits             int64                `json:"dedup_hits"`
	TokensByTier          map[string]int64     `json:"tokens_by_tier"`
	TokensByModel         map[string]int64     `json:"tokens_by_model"`
	ToolsByName           map[string]int       `json:"tools_by_name"`
	OperatorsByOutcome    map[string]int       `json:"operators_by_outcome"`
	LLMCalls              int                  `json:"llm_calls"`
	ToolCalls             int                  `json:"tool_calls"`
	OperatorsTotal        int                  `json:"operators_total"`
	OperatorsActive       int                  `json:"operators_active"`
	ContainerStarts       int                  `json:"container_starts"`
	ResetCount            int                  `json:"reset_count"`
	ChatTotal             int                  `json:"chat_total"`
	GlobalMessages        int                  `json:"global_messages"`
	PeerReplies           int                  `json:"peer_replies"`
	Challenges            []ChallengeTelemetry `json:"challenges"`
	Timeline              []TimelinePoint      `json:"timeline"`
}

func opaqueFlagMask(idx int, rawFlag string) string {
	sum := sha256.Sum256([]byte(rawFlag))
	if idx > 0 {
		return fmt.Sprintf("#%d · %s", idx, hex.EncodeToString(sum[:4]))
	}
	return hex.EncodeToString(sum[:4])
}

func normalizeCallSec(ts int64) int64 {
	if ts > 1e12 {
		return ts / 1e9
	}
	return ts
}

// TelemetryForRun aggregates dual-granularity (per-challenge + per-flag
// incremental) telemetry scoped to runID (or all-time when runID is "" or "all").
// Safe to call on legacy read-only blackboards without v2/run_id columns.
func (b *Board) TelemetryForRun(ctx context.Context, runID string) (*TelemetryReport, error) {
	run, err := b.resolveRun(ctx, runID)
	if err != nil {
		return nil, err
	}
	now := time.Now().Unix()
	rep := &TelemetryReport{
		GeneratedAt:        now,
		RunID:              runID,
		TokensByTier:       map[string]int64{},
		TokensByModel:      map[string]int64{},
		ToolsByName:        map[string]int{},
		OperatorsByOutcome: map[string]int{},
		Challenges:         []ChallengeTelemetry{},
		Timeline:           []TimelinePoint{},
	}
	if run != nil {
		rep.RunID = run.ID
		rep.StartedAt = run.StartedAt
		rep.EndedAt = run.EndedAt
		rep.Status = run.Status
		rep.Mode = run.Mode
	}

	chals, err := b.ListChallenges(ctx)
	if err != nil {
		return nil, err
	}
	byID := make(map[string]*ChallengeTelemetry, len(chals))
	order := make([]string, 0, len(chals))
	totalPointsSolved := 0.0
	for _, c := range chals {
		ct := &ChallengeTelemetry{
			ChallengeID: c.ID,
			Title:       c.Title,
			Track:       string(c.Track),
			Difficulty:  string(c.Difficulty),
			Status: func() string {
				if c.Status == "squad" {
					return string(StatusSquad)
				}
				return string(c.Status)
			}(),
			Points:            c.BasePoints,
			ActiveSec:         c.ActiveElapsedSec,
			ContainerStarts:   c.ContainerStarts,
			ResetCount:        c.ResetCount,
			ParkCount:         c.ParkCount,
			FirstStartedAt:    c.FirstStartedAt,
			TokensByTier:      map[string]int64{},
			ToolsByName:       map[string]int{},
			OperatorsByRole:   map[string]int{},
			OperatorsByStatus: map[string]int{},
			Flags:             []FlagTelemetry{},
		}
		byID[c.ID] = ct
		order = append(order, c.ID)
		rep.TotalChallenges++
		if c.Status == StatusSolved {
			rep.SolvedChallenges++
			totalPointsSolved += float64(c.BasePoints)
		}
		rep.ContainerStarts += c.ContainerStarts
		rep.ResetCount += c.ResetCount
	}

	var minEventTS, maxEventTS int64
	noteTS := func(ts int64) {
		if ts <= 0 {
			return
		}
		if minEventTS == 0 || ts < minEventTS {
			minEventTS = ts
		}
		if ts > maxEventTS {
			maxEventTS = ts
		}
	}

	// Token ledger rows (ordered for O(N) cumulative timeline & per-flag delta slicing).
	type tokRow struct {
		cid  string
		pt   int64
		ct   int64
		cost float64
		at   int64
	}
	var tokEvents []tokRow
	tokByChal := map[string][]tokRow{}
	tokWhere, tokArgs := runScopeClause(run, "", "created_at", b.hasColumn(ctx, "token_ledger", "run_id"))
	if rows, err := b.db.QueryContext(ctx, `SELECT challenge_id, model_id, tier, prompt_tokens, completion_tokens, cost_usd, created_at FROM token_ledger WHERE `+tokWhere+` ORDER BY created_at ASC, id ASC`, tokArgs...); err == nil {
		for rows.Next() {
			var cid, model, tier string
			var pt, ct, at int64
			var cost float64
			if err := rows.Scan(&cid, &model, &tier, &pt, &ct, &cost, &at); err != nil {
				continue
			}
			tot := pt + ct
			noteTS(at)
			rep.TokensTotal += tot
			rep.TokensPrompt += pt
			rep.TokensOut += ct
			rep.CostUSD += cost
			rep.LLMCalls++
			if pt > rep.MaxPromptTokens {
				rep.MaxPromptTokens = pt
			}
			if tier != "" {
				rep.TokensByTier[tier] += tot
			}
			if model != "" {
				rep.TokensByModel[model] += tot
			}
			tr := tokRow{cid: cid, pt: pt, ct: ct, cost: cost, at: at}
			tokEvents = append(tokEvents, tr)
			tokByChal[cid] = append(tokByChal[cid], tr)
			if item, ok := byID[cid]; ok {
				item.TokensTotal += tot
				item.TokensPrompt += pt
				item.TokensCompletion += ct
				item.CostUSD += cost
				item.LLMCalls++
				if pt > item.MaxPromptTokens {
					item.MaxPromptTokens = pt
				}
				if tier != "" {
					item.TokensByTier[tier] += tot
				}
			}
		}
		rows.Close()
	}

	// Operator / operator runs.
	type opMeta struct {
		id      string
		cid     string
		role    string
		started int64
		ended   int64
	}
	opByID := map[string]opMeta{}
	opsByChal := map[string][]opMeta{}
	turnsSum := map[string]int{}
	firstOpStart := map[string]int64{}
	lastOpEnd := map[string]int64{}
	opWhere, opArgs := runScopeClause(run, "", "started_at", b.hasColumn(ctx, "operator_runs", "run_id"))
	if rows, err := b.db.QueryContext(ctx, `SELECT id, challenge_id, role, outcome, turns, started_at, ended_at FROM operator_runs WHERE `+opWhere+` ORDER BY started_at ASC`, opArgs...); err == nil {
		for rows.Next() {
			var id, cid, role, outcome string
			var turns int
			var started, ended int64
			if err := rows.Scan(&id, &cid, &role, &outcome, &turns, &started, &ended); err != nil {
				continue
			}
			noteTS(started)
			if ended > 0 {
				noteTS(ended)
			}
			bm := opMeta{id: id, cid: cid, role: role, started: started, ended: ended}
			opByID[id] = bm
			opsByChal[cid] = append(opsByChal[cid], bm)
			if started > 0 && (firstOpStart[cid] == 0 || started < firstOpStart[cid]) {
				firstOpStart[cid] = started
			}
			endTS := ended
			if endTS == 0 {
				endTS = now
			}
			if endTS > lastOpEnd[cid] {
				lastOpEnd[cid] = endTS
			}
			rep.OperatorsTotal++
			active := ended == 0 && outcome != "aborted"
			if active {
				rep.OperatorsActive++
			}
			st := outcome
			if st == "" {
				st = "running"
			}
			rep.OperatorsByOutcome[st]++
			if item, ok := byID[cid]; ok {
				item.OperatorsTotal++
				if active {
					item.OperatorsActive++
				}
				if role != "" {
					item.OperatorsByRole[role]++
				}
				item.OperatorsByStatus[st]++
				turnsSum[cid] += turns
			}
		}
		rows.Close()
	}

	// Tool calls (scoped by operator_runs in this run).
	callsByChal := map[string][]int64{}
	callWhere, callArgs := runScopeClause(run, "r", "started_at", b.hasColumn(ctx, "operator_runs", "run_id"))
	if rows, err := b.db.QueryContext(ctx, `SELECT r.challenge_id, c.tool, c.at FROM operator_calls c JOIN operator_runs r ON c.operator_id = r.id WHERE `+callWhere, callArgs...); err == nil {
		for rows.Next() {
			var cid, tool string
			var atRaw int64
			if err := rows.Scan(&cid, &tool, &atRaw); err != nil {
				continue
			}
			rep.ToolCalls++
			if tool != "" {
				rep.ToolsByName[tool]++
			}
			at := normalizeCallSec(atRaw)
			callsByChal[cid] = append(callsByChal[cid], at)
			if item, ok := byID[cid]; ok {
				item.ToolCalls++
				if tool != "" {
					item.ToolsByName[tool]++
				}
			}
		}
		rows.Close()
	}
	for cid := range callsByChal {
		sort.Slice(callsByChal[cid], func(i, j int) bool { return callsByChal[cid][i] < callsByChal[cid][j] })
	}

	// Facts / signals / dead_ends counts + loot flag-capture creator mapping.
	lootCreator := map[string]string{}
	if rows, err := b.db.QueryContext(ctx, `SELECT challenge_id, COUNT(*) FROM facts GROUP BY challenge_id`); err == nil {
		for rows.Next() {
			var cid string
			var n int
			if rows.Scan(&cid, &n) == nil {
				if item, ok := byID[cid]; ok {
					item.FactsCount = n
				}
			}
		}
		rows.Close()
	}
	if rows, err := b.db.QueryContext(ctx, `SELECT evidence_artifact_id, creator_operator FROM facts WHERE kind = 'loot' AND title = 'flag captured' AND evidence_artifact_id != ''`); err == nil {
		for rows.Next() {
			var art, opID string
			if rows.Scan(&art, &opID) == nil {
				lootCreator[art] = opID
			}
		}
		rows.Close()
	}
	if rows, err := b.db.QueryContext(ctx, `SELECT challenge_id, COUNT(*) FROM signals GROUP BY challenge_id`); err == nil {
		for rows.Next() {
			var cid string
			var n int
			if rows.Scan(&cid, &n) == nil {
				if item, ok := byID[cid]; ok {
					item.SignalsCount = n
				}
			}
		}
		rows.Close()
	}
	if rows, err := b.db.QueryContext(ctx, `SELECT challenge_id, COUNT(*) FROM dead_ends GROUP BY challenge_id`); err == nil {
		for rows.Next() {
			var cid string
			var n int
			if rows.Scan(&cid, &n) == nil {
				if item, ok := byID[cid]; ok {
					item.DeadEndsCount = n
				}
			}
		}
		rows.Close()
	}

	// Observer/Overwatch looks.
	if b.hasTable(ctx, "operator_looks") {
		lookWhere, lookArgs := "1=1", []any(nil)
		if run != nil {
			lookWhere = `(at >= ? AND (? = 0 OR at <= ?))`
			lookArgs = []any{run.StartedAt, run.EndedAt, run.EndedAt}
		}
		if rows, err := b.db.QueryContext(ctx, `SELECT challenge_id, action, COUNT(*) FROM operator_looks WHERE `+lookWhere+` GROUP BY challenge_id, action`, lookArgs...); err == nil {
			for rows.Next() {
				var cid, action string
				var n int
				if rows.Scan(&cid, &action, &n) == nil {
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
	}

	// Guard events.
	gWhere, gArgs := runScopeClause(run, "", "created_at", b.hasColumn(ctx, "guard_events", "run_id"))
	if rows, err := b.db.QueryContext(ctx, `SELECT challenge_id, kind, COUNT(*) FROM guard_events WHERE `+gWhere+` GROUP BY challenge_id, kind`, gArgs...); err == nil {
		for rows.Next() {
			var cid, kind string
			var n int
			if rows.Scan(&cid, &kind, &n) == nil {
				if item, ok := byID[cid]; ok {
					switch kind {
					case "cmd_guard":
						item.GuardCmdRefused += n
					case "scope_dial", "socks_deny":
						item.GuardScopeDenied += n
					}
				}
			}
		}
		rows.Close()
	}

	// Flag ledger + per-flag incremental telemetry.
	type rawFlag struct {
		val  string
		cid  string
		art  string
		stat string
		resp string
		at   int64
	}
	var allFlags []rawFlag
	fWhere, fArgs := runScopeClause(run, "", "created_at", b.hasColumn(ctx, "flag_ledger", "run_id"))
	if rows, err := b.db.QueryContext(ctx, `SELECT flag_value, challenge_id, artifact_id, status, COALESCE(last_response,''), created_at FROM flag_ledger WHERE `+fWhere+` ORDER BY created_at ASC`, fArgs...); err == nil {
		for rows.Next() {
			var rf rawFlag
			if rows.Scan(&rf.val, &rf.cid, &rf.art, &rf.stat, &rf.resp, &rf.at) == nil {
				allFlags = append(allFlags, rf)
				noteTS(rf.at)
			}
		}
		rows.Close()
	}

	validCum := 0
	tokCursor := 0
	var tokCum int64
	advanceTokens := func(until int64) int64 {
		for tokCursor < len(tokEvents) && tokEvents[tokCursor].at <= until {
			tokCum += tokEvents[tokCursor].pt + tokEvents[tokCursor].ct
			tokCursor++
		}
		return tokCum
	}

	prevValidAt := map[string]int64{}
	validIdxByChal := map[string]int{}
	firstFlagAt := map[string]int64{}
	var sumTimeToFlag int64
	var countTimeToFlag int64
	for _, rf := range allFlags {
		item := byID[rf.cid]
		isDup := rf.stat == "accepted" && strings.EqualFold(strings.TrimSpace(rf.resp), "duplicate")
		normStatus := rf.stat
		switch {
		case isDup:
			normStatus = "duplicate"
			rep.FlagsDuplicate++
			if item != nil {
				item.FlagsDuplicate++
			}
		case rf.stat == "accepted":
			normStatus = "valid"
			validCum++
			rep.FlagsValid++
			validIdxByChal[rf.cid]++
			idx := validIdxByChal[rf.cid]
			if item != nil {
				item.FlagsValid++
				item.LastFlagAt = rf.at
			}
			if _, seen := firstFlagAt[rf.cid]; !seen {
				firstFlagAt[rf.cid] = rf.at
			}
			rep.Timeline = append(rep.Timeline, TimelinePoint{
				At:          rf.at,
				ChallengeID: rf.cid,
				ValidFlags:  validCum,
				TokensTotal: advanceTokens(rf.at),
			})

			// Compute incremental deltas for this valid flag in window (winStart, rf.at].
			winStart := prevValidAt[rf.cid]
			prevValidAt[rf.cid] = rf.at
			chalStart := firstOpStart[rf.cid]
			if item != nil && item.FirstStartedAt > 0 && (chalStart == 0 || item.FirstStartedAt < chalStart) {
				chalStart = item.FirstStartedAt
			}
			elapsedSec := int64(0)
			if chalStart > 0 && rf.at >= chalStart {
				elapsedSec = rf.at - chalStart
			}
			deltaBase := winStart
			if deltaBase == 0 {
				deltaBase = chalStart
			}
			deltaSec := int64(0)
			if deltaBase > 0 && rf.at >= deltaBase {
				deltaSec = rf.at - deltaBase
			}
			var ptD, ctD int64
			var costD float64
			llmD := 0
			for _, tr := range tokByChal[rf.cid] {
				if tr.at > winStart && tr.at <= rf.at {
					ptD += tr.pt
					ctD += tr.ct
					costD += tr.cost
					llmD++
				}
			}
			toolD := 0
			for _, cts := range callsByChal[rf.cid] {
				if cts > winStart && cts <= rf.at {
					toolD++
				}
			}
			opsD := 0
			for _, bm := range opsByChal[rf.cid] {
				if bm.started > winStart && bm.started <= rf.at {
					opsD++
				}
			}
			capOp := lootCreator[rf.art]
			capRole := ""
			if capOp == "" && rf.art != "" {
				_ = b.db.QueryRowContext(ctx, `SELECT c.operator_id FROM operator_calls c JOIN operator_runs r ON r.id = c.operator_id WHERE r.challenge_id = ? AND c.result LIKE ? LIMIT 1`,
					rf.cid, "%artifact_id="+rf.art+"%").Scan(&capOp)
			}
			if capOp != "" {
				if bm, ok := opByID[capOp]; ok {
					capRole = bm.role
				}
			}
			if item != nil {
				item.Flags = append(item.Flags, FlagTelemetry{
					FlagIndex:          idx,
					FlagMask:           opaqueFlagMask(idx, rf.val),
					ChallengeID:        rf.cid,
					Status:             normStatus,
					CapturedAt:         rf.at,
					ElapsedSec:         elapsedSec,
					DeltaSec:           deltaSec,
					TokensDelta:        ptD + ctD,
					PromptDelta:        ptD,
					CompletionDelta:    ctD,
					CostUSDDelta:       costD,
					LLMCallsDelta:      llmD,
					ToolCallsDelta:     toolD,
					OperatorsDelta:     opsD,
					CapturedByOperator: capOp,
					CapturedByRole:     capRole,
					LastResponse:       clipRunes(rf.resp, 160),
				})
			}
			continue
		case rf.stat == "rejected":
			rep.FlagsRejected++
			if item != nil {
				item.FlagsRejected++
			}
		}
		if item != nil && (isDup || rf.stat == "rejected") {
			item.Flags = append(item.Flags, FlagTelemetry{
				FlagIndex:    0,
				FlagMask:     opaqueFlagMask(0, rf.val),
				ChallengeID:  rf.cid,
				Status:       normStatus,
				CapturedAt:   rf.at,
				LastResponse: clipRunes(rf.resp, 160),
			})
		}
	}
	// Backfill proportional points_delta per valid flag and add a final token anchor point if needed.
	for _, ct := range byID {
		if ct.FlagsValid > 0 && ct.Points > 0 {
			per := float64(ct.Points) / float64(ct.FlagsValid)
			for i := range ct.Flags {
				if ct.Flags[i].Status == "valid" {
					ct.Flags[i].PointsDelta = per
				}
			}
		}
	}
	for cid, at := range firstFlagAt {
		if item, ok := byID[cid]; ok {
			start := item.FirstStartedAt
			if start == 0 {
				start = firstOpStart[cid]
			}
			if start > 0 && at >= start {
				dt := at - start
				item.FirstFlagSec = &dt
				sumTimeToFlag += dt
				countTimeToFlag++
			}
		}
	}
	if len(tokEvents) > 0 && (len(rep.Timeline) == 0 || rep.Timeline[len(rep.Timeline)-1].TokensTotal < rep.TokensTotal) {
		lastTS := tokEvents[len(tokEvents)-1].at
		rep.Timeline = append(rep.Timeline, TimelinePoint{
			At:          lastTS,
			ValidFlags:  validCum,
			TokensTotal: rep.TokensTotal,
		})
	}

	// Chat stats.
	cWhere, cArgs := runScopeClause(run, "", "created_at", b.hasColumn(ctx, "chat_messages", "run_id"))
	if rows, err := b.db.QueryContext(ctx, `SELECT channel, author_role, kind, CASE WHEN reply_to != '' THEN 1 ELSE 0 END, COUNT(*) FROM chat_messages WHERE `+cWhere+` GROUP BY 1, 2, 3, 4`, cArgs...); err == nil {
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
			isPeerReply := kind == MsgReply && hasReply == 1 && role != "commander" && role != "operator" && role != "system"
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

	// Run-level timing & derived efficiency ratios.
	if rep.StartedAt == 0 {
		rep.StartedAt = minEventTS
	}
	if rep.EndedAt == 0 {
		if rep.Status == "running" {
			rep.EndedAt = now
		} else if maxEventTS > 0 {
			rep.EndedAt = maxEventTS
		}
	}
	if rep.StartedAt > 0 && rep.EndedAt >= rep.StartedAt {
		rep.DurationSec = rep.EndedAt - rep.StartedAt
	}
	if rep.TokensOut > 0 {
		rep.PromptCompletionRatio = float64(rep.TokensPrompt) / float64(rep.TokensOut)
	}
	if rep.DurationSec > 0 {
		rep.TokensPerMin = float64(rep.TokensTotal) / (float64(rep.DurationSec) / 60.0)
	}
	if rep.TokensTotal > 0 && totalPointsSolved > 0 {
		rep.PointsPer1MTokens = totalPointsSolved / (float64(rep.TokensTotal) / 1_000_000.0)
	}
	if countTimeToFlag > 0 {
		avg := sumTimeToFlag / countTimeToFlag
		rep.AvgTimeToFlagSec = &avg
	}
	if rep.ChatTotal > 0 {
		rep.PeerReplyRate = float64(rep.PeerReplies) / float64(rep.ChatTotal)
	}

	// Finalize per-challenge derived averages.
	rep.Challenges = make([]ChallengeTelemetry, 0, len(order))
	for _, id := range order {
		ct := byID[id]
		if ct.FirstStartedAt == 0 {
			ct.FirstStartedAt = firstOpStart[id]
		}
		if ct.FirstStartedAt > 0 {
			endTS := lastOpEnd[id]
			if ct.LastFlagAt > endTS {
				endTS = ct.LastFlagAt
			}
			if endTS >= ct.FirstStartedAt {
				ct.WallElapsedSec = endTS - ct.FirstStartedAt
			}
		}
		if ct.OperatorsTotal > 0 {
			ct.AvgOperatorTurns = float64(turnsSum[id]) / float64(ct.OperatorsTotal)
		}
		if ct.FlagsValid > 0 {
			if ct.ActiveSec > 0 {
				avg := ct.ActiveSec / int64(ct.FlagsValid)
				ct.AvgFlagSec = &avg
			}
			tpf := ct.TokensTotal / int64(ct.FlagsValid)
			ct.TokensPerFlag = &tpf
		}
		rep.Challenges = append(rep.Challenges, *ct)
	}
	return rep, nil
}
