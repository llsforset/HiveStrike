package board

import (
	"context"
	"encoding/json"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// The clue graph: every card is one row of the blackboard or one operator run, and
// every line is a relation that is written down somewhere. Nothing is
// inferred: no line is drawn from a likeness between two records.

// Graph node kinds.
const (
	NodeTarget   = "target"
	NodeOperator = "operator"
	NodeFact     = "fact"
	NodeSignal   = "signal"
	NodeDead     = "dead"
	NodeFlag     = "flag"
	NodeChat     = "chat"
)

// Graph edge kinds, and where each one is written down.
const (
	// EdgeLaunched: the first operator of a challenge was sent at the target. Only
	// the first one: a later operator left after reading the records, and takes the
	// lines of what it read.
	EdgeLaunched = "launched"
	// EdgeWrote: the creator_operator column of a record.
	EdgeWrote = "wrote"
	// EdgeObserver: a dead end the observer wrote, under "observer:<operator>".
	EdgeObserver = "observer"
	// EdgeEvidence: a call of the operator produced the artifact the record rests
	// on (its output named the artifact).
	EdgeEvidence = "evidence"
	// EdgeClaimed: the claimed_signal_id column of the operator run.
	EdgeClaimed = "claimed"
	// EdgeRead: the operator_reads table, written at launch from the board text.
	EdgeRead = "read"
	// EdgeCaptured: the flag ledger row names an artifact a call of the operator
	// produced.
	EdgeCaptured = "captured"
	// EdgeBasedOn and EdgeReplies: the links table.
	EdgeBasedOn = "based_on"
	EdgeReplies = "replies"
)

// A card is named "<kind>:<id>": the target and the flag by the challenge id,
// the others by the id of their row.
func node(kind, id string) string { return kind + ":" + id }

// GraphNode is one card of the graph.
type GraphNode struct {
	ID    string `json:"id"`
	Kind  string `json:"kind"`
	Chal  string `json:"chal"`
	Label string `json:"label"`
	// T is when the card appeared, in seconds after the first record of its
	// challenge; nil when the challenge has no record yet.
	T      *int64          `json:"t"`
	Detail json.RawMessage `json:"detail,omitempty"`
}

// GraphEdge is one line of the graph, from card to card.
type GraphEdge struct {
	From string `json:"from"`
	To   string `json:"to"`
	Kind string `json:"kind"`
}

// GraphChallenge is one challenge of the graph's list.
type GraphChallenge struct {
	ID          string   `json:"id"`
	Title       string   `json:"title"`
	Track       string   `json:"track"`
	Difficulty  string   `json:"difficulty"`
	Status      string   `json:"status"`
	Points      int      `json:"points"`
	Endpoints   []string `json:"endpoints"`
	Description string   `json:"description"`
}

// Graph is the whole clue graph of a blackboard. The flag itself is never part
// of it: the flag card says that one was captured, not what it was.
type Graph struct {
	Challenges []GraphChallenge `json:"challenges"`
	Nodes      []GraphNode      `json:"nodes"`
	Edges      []GraphEdge      `json:"edges"`
	Operators  []GraphOperator  `json:"operators"`
}

// reArtifactRef reads an artifact id off a tool result, the way the filter
// prints it.
var reArtifactRef = regexp.MustCompile(`artifact_id=(art_\w+)`)

// Marks a tool result can start with, as the tools write them.
const (
	markGuard    = "[BLACKLANCE_CMD_GUARD"
	markScope    = "[BLACKLANCE_SCOPE_GUARD"
	markCancel   = "[command cancelled]"
	markToolFail = "tool error:"
)

// Graph builds the clue graph of everything on the board.
func (b *Board) Graph(ctx context.Context) (*Graph, error) {
	challenges, err := b.ListChallenges(ctx)
	if err != nil {
		return nil, err
	}
	g := &Graph{}
	for _, c := range challenges {
		g.Challenges = append(g.Challenges, GraphChallenge{
			ID: c.ID, Title: c.Title, Track: string(c.Track), Difficulty: string(c.Difficulty), Status: string(c.Status),
			Points: c.BasePoints, Endpoints: c.TargetEndpoints, Description: c.Description,
		})
	}
	// Everything the graph is built from, read once. artifactNS is when an
	// artifact was written: its file name carries nanoseconds where the row
	// carries seconds only. first is the zero of each challenge's clock.
	artifactNS := map[string]int64{}
	first := map[string]int64{}
	note := func(chal string, ns int64) {
		if f, ok := first[chal]; !ok || ns < f {
			first[chal] = ns
		}
	}
	rows, err := b.db.QueryContext(ctx, `SELECT id, challenge_id, file_path, created_at FROM artifacts`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id, chal, path string
		var created int64
		if err := rows.Scan(&id, &chal, &path, &created); err != nil {
			rows.Close()
			return nil, err
		}
		ns := artifactTimeNS(path, created)
		artifactNS[id] = ns
		note(chal, ns)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	for _, table := range []string{"facts", "signals", "dead_ends"} {
		rows, err := b.db.QueryContext(ctx, `SELECT challenge_id, created_at FROM `+table)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var chal string
			var sec int64
			if err := rows.Scan(&chal, &sec); err != nil {
				rows.Close()
				return nil, err
			}
			note(chal, sec*1e9)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, err
		}
		rows.Close()
	}
	runs, err := b.allOperatorRuns(ctx)
	if err != nil {
		return nil, err
	}
	// when places a moment on the clock of its challenge, in whole seconds.
	when := func(chal string, ns int64) *int64 {
		zero, ok := first[chal]
		if !ok {
			return nil
		}
		t := (ns - zero) / 1e9
		return &t
	}
	// The cards. A card's name says what it stands for, so a line can be read
	// without the graph: "target:g1", "fact:fact_ab12", "operator:g1_scout_primary_1".
	add := func(kind, id, chal, label string, t *int64, detail any) string {
		raw, _ := json.Marshal(detail)
		g.Nodes = append(g.Nodes, GraphNode{ID: node(kind, id), Kind: kind, Chal: chal, Label: label, T: t, Detail: raw})
		return node(kind, id)
	}
	for _, c := range challenges {
		// The target is the origin of its challenge's clock.
		zero := int64(0)
		add(NodeTarget, c.ID, c.ID, c.Title, &zero, graphTargetDetail{Track: string(c.Track), Difficulty: string(c.Difficulty), Status: string(c.Status), Points: c.BasePoints, Endpoints: c.TargetEndpoints})
	}
	// A fact of kind loot titled "flag captured" is what the flag card stands
	// for; it is not a second card.
	// The records of the three tables, read with one error handling and
	// each by its own columns.
	var facts, signals, deads []graphRecord
	read := func(query string, into *[]graphRecord) error {
		rows, err := b.db.QueryContext(ctx, query)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var r graphRecord
			if err := rows.Scan(&r.id, &r.chal, &r.label, &r.kind, &r.summary, &r.artifact, &r.creator, &r.created); err != nil {
				return err
			}
			*into = append(*into, r)
		}
		return rows.Err()
	}
	if err := read(`SELECT id, challenge_id, title, kind, summary, evidence_artifact_id, creator_operator, created_at FROM facts`, &facts); err != nil {
		return nil, err
	}
	if err := read(`SELECT id, challenge_id, title, kind, payload_json, evidence_artifact_id, creator_operator, created_at FROM signals`, &signals); err != nil {
		return nil, err
	}
	if err := read(`SELECT id, challenge_id, fingerprint, '', reason, '', creator_operator, created_at FROM dead_ends`, &deads); err != nil {
		return nil, err
	}
	for _, r := range facts {
		if r.kind == "loot" && r.label == "flag captured" {
			continue
		}
		at := when(r.chal, artifactOr(r.artifact, artifactNS, r.created*1e9))
		add(NodeFact, r.id, r.chal, r.label, at, graphRecordDetail{Kind: r.kind, Summary: r.summary, Artifact: r.artifact, Creator: r.creator})
	}
	// How each lead was tried, read once for every lead.
	tried, err := b.triedOf(ctx)
	if err != nil {
		return nil, err
	}
	// How the operators voted on each lead, read once too.
	voted, err := b.votesOf(ctx)
	if err != nil {
		return nil, err
	}

	for _, r := range signals {
		at := when(r.chal, artifactOr(r.artifact, artifactNS, r.created*1e9))
		add(NodeSignal, r.id, r.chal, r.label, at, graphRecordDetail{Kind: r.kind, Artifact: r.artifact, Creator: r.creator, Tried: tried[r.id],
			Takes: BountyTakes(r.kind, r.summary), Voted: voted[r.id]})
	}
	for _, r := range deads {
		add(NodeDead, r.id, r.chal, r.label, when(r.chal, r.created*1e9), graphRecordDetail{Summary: r.summary, Creator: r.creator})
	}
	// The flags: one card per ledger row, never with the flag itself.
	type flagRow struct {
		chal, artifact, status string
		attempts               int
		created                int64
	}
	rows, err = b.db.QueryContext(ctx, `SELECT challenge_id, artifact_id, status, attempts, created_at FROM flag_ledger`)
	if err != nil {
		return nil, err
	}
	var flags []flagRow
	for rows.Next() {
		var f flagRow
		if err := rows.Scan(&f.chal, &f.artifact, &f.status, &f.attempts, &f.created); err != nil {
			rows.Close()
			return nil, err
		}
		flags = append(flags, f)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	flagArt := map[string]string{} // challenge -> the artifact of its accepted flag
	for _, f := range flags {
		if f.status != "accepted" || flagArt[f.chal] != "" {
			continue
		}
		flagArt[f.chal] = f.artifact
	}
	for chal, art := range flagArt {
		at := when(chal, artifactOr(art, artifactNS, 0))
		add(NodeFlag, chal, chal, "Flag", at, map[string]any{"artifact": art})
	}
	// The messages that are linked to something: a message alone is not a
	// card, one that rests on a record or is answered is.
	links, err := b.ListLinksAll(ctx)
	if err != nil {
		return nil, err
	}
	linked := map[string]bool{}
	for _, l := range links {
		if l.SrcKind == RecChat {
			linked[l.SrcID] = true
		}
		if l.DstKind == RecChat {
			linked[l.DstID] = true
		}
	}
	for id := range linked {
		m, err := b.Message(ctx, id)
		if err != nil {
			return nil, err
		}
		add(NodeChat, m.ID, m.Channel, clipRunes(m.Body, 80), when(m.Channel, m.CreatedAt*1e9), graphChatDetail{Kind: m.Kind, Author: m.AuthorOperator, Body: m.Body})
	}
	// The operators: a card for each run, and what the page shows of it.
	produced := map[string]map[string]bool{} // operator -> the artifacts its calls produced
	for i := range runs {
		r := runs[i]
		calls, err := b.OperatorCallsOf(ctx, r.ID)
		if err != nil {
			return nil, err
		}
		gb := GraphOperator{ID: r.ID, Chal: r.ChallengeID, Role: r.Role, Tier: r.Tier}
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
		gb.Tokens, _ = b.OperatorTokenTotal(ctx, r.ID)
		g.Operators = append(g.Operators, gb)
		add(NodeOperator, r.ID, r.ChallengeID, r.ID, when(r.ChallengeID, r.StartedNS), graphOperatorDetail{Role: r.Role, Tier: r.Tier, Outcome: r.Outcome, Turns: r.Turns, Claimed: r.Claimed, Mission: r.Mission, Refused: gb.Refused, Stopped: gb.Stopped, Tokens: gb.Tokens, Calls: len(gb.Calls)})
	}

	// The lines. One line per pair of cards: the strongest relation wins, so
	// a card is not joined twice to the same card.
	best := map[[2]string]string{}
	link := func(from, to, kind string) {
		if from == "" || to == "" || from == to {
			return
		}
		pair := [2]string{from, to}
		if old, ok := best[pair]; !ok || edgeRank[kind] < edgeRank[old] {
			best[pair] = kind
		}
	}
	// opNode is the operator behind a creator column. The observer writes under
	// "observer:<operator>".
	opNode := func(creator string) string {
		if strings.HasPrefix(creator, "observer:") {
			return node(NodeOperator, strings.TrimPrefix(creator, "observer:"))
		}
		return node(NodeOperator, creator)
	}
	// The first operator of a challenge was sent at the target.
	firstOp := map[string]string{}
	for _, r := range runs {
		if _, ok := firstOp[r.ChallengeID]; !ok {
			firstOp[r.ChallengeID] = r.ID
			link(node(NodeTarget, r.ChallengeID), node(NodeOperator, r.ID), EdgeLaunched)
		}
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
	// A call of a operator produced the artifact a record rests on.
	artOf := map[string]string{} // card -> the artifact it rests on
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
	// What each operator had read when it left, and the signal it held.
	for _, r := range runs {
		reads, err := b.OperatorReads(ctx, r.ID)
		if err != nil {
			return nil, err
		}
		for _, ref := range reads {
			link(node(ref.Kind, ref.ID), node(NodeOperator, r.ID), EdgeRead)
		}
		if r.Claimed != "" {
			link(node(NodeSignal, r.Claimed), node(NodeOperator, r.ID), EdgeClaimed)
		}
	}
	// The flag was captured by the operator whose call produced its artifact.
	for chal, art := range flagArt {
		for opID, arts := range produced {
			if arts[art] {
				link(node(NodeOperator, opID), node(NodeFlag, chal), EdgeCaptured)
			}
		}
	}
	// The links the board holds: what grew out of what, and what answers what.
	for _, l := range links {
		link(node(l.SrcKind, l.SrcID), node(l.DstKind, l.DstID), l.Kind)
	}
	for pair, kind := range best {
		g.Edges = append(g.Edges, GraphEdge{From: pair[0], To: pair[1], Kind: kind})
	}
	sort.Slice(g.Edges, func(i, j int) bool {
		a, b := g.Edges[i], g.Edges[j]
		return a.From < b.From || a.From == b.From && a.To < b.To
	})
	return g, nil
}

// edgeRank orders the relations by how much they say: when two cards are
// joined in more than one way, the strongest is drawn.
var edgeRank = map[string]int{
	EdgeCaptured: 0, EdgeObserver: 1, EdgeWrote: 2, EdgeBasedOn: 3, EdgeReplies: 3,
	EdgeEvidence: 4, EdgeClaimed: 5, EdgeRead: 6, EdgeLaunched: 7,
}

// wroteKind is the relation between a record and its creator.
func wroteKind(creator string) string {
	if strings.HasPrefix(creator, "observer:") {
		return EdgeObserver
	}
	return EdgeWrote
}

// graphRecord is one row of a record table, as the graph reads it.
type graphRecord struct {
	id, chal, label, kind, summary, artifact, creator string
	created                                           int64 // unix seconds
}

// graphOperatorDetail is what the card of a operator run carries.
type graphOperatorDetail struct {
	Role    string `json:"role"`
	Tier    string `json:"tier"`
	Outcome string `json:"outcome"`
	Turns   int    `json:"turns"`
	Claimed string `json:"claimed,omitempty"`
	Mission string `json:"mission,omitempty"`
	Refused int    `json:"refused"`
	Stopped bool   `json:"stopped"`
	Tokens  int64  `json:"tokens"`
	Calls   int    `json:"calls"`
}

// artifactOr is the moment of a record: the time of the artifact it rests on
// when there is one, else the time it was written.
func artifactOr(artifact string, artifactNS map[string]int64, fallback int64) int64 {
	if ns, ok := artifactNS[artifact]; ok {
		return ns
	}
	return fallback
}

// graphRecordDetail is what the card of a record carries.
type graphRecordDetail struct {
	Kind     string `json:"kind,omitempty"`
	Summary  string `json:"summary,omitempty"`
	Artifact string `json:"artifact,omitempty"`
	Creator  string `json:"creator,omitempty"`
	// Tried says how a lead was tried, when it was: counts and nothing of
	// what a operator said, which stays on the page of the challenge.
	Tried *graphTried `json:"tried,omitempty"`
	// Takes is the role a bounty says could prove it, when that is one of
	// the roles of the squad. What a operator wrote is read by the engine; the
	// page only gets a name it knows.
	Takes string `json:"takes,omitempty"`
	// Voted says how the operators voted on the record, when any did. Counts
	// only: who voted is on the page of the challenge.
	Voted *graphVoted `json:"voted,omitempty"`
}

// graphVoted is how the operators voted on one record, as the graph tells it.
type graphVoted struct {
	Questions int `json:"questions"`
	Confirms  int `json:"confirms"`
}

// graphTried is how a lead was tried, as the graph of the board tells it.
type graphTried struct {
	Tries  int  `json:"tries"`
	Open   int  `json:"open"`
	Failed int  `json:"failed"`
	Worked bool `json:"worked"`
}

// triedOf is how each lead of the board was tried, by signal id. A lead that
// was never tried is not in it. The rows are one per outcome of a lead, so
// each count is added to what the lead already has.
func (b *Board) triedOf(ctx context.Context) (map[string]*graphTried, error) {
	rows, err := b.db.QueryContext(ctx, `SELECT signal_id, outcome, COUNT(*) FROM signal_attempts GROUP BY signal_id, outcome`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]*graphTried{}
	for rows.Next() {
		var signal, outcome string
		var n int
		if err := rows.Scan(&signal, &outcome, &n); err != nil {
			return nil, err
		}
		t := out[signal]
		if t == nil {
			t = &graphTried{}
			out[signal] = t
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
	return out, rows.Err()
}

// graphChatDetail is what the card of a message carries.
type graphChatDetail struct {
	Kind   string `json:"kind"`
	Author string `json:"author"`
	Body   string `json:"body"`
}

// graphTargetDetail is what the target card of a challenge carries.
type graphTargetDetail struct {
	Track      string   `json:"track"`
	Difficulty string   `json:"difficulty"`
	Status     string   `json:"status"`
	Points     int      `json:"points"`
	Endpoints  []string `json:"endpoints"`
}

// artifactTimeNS is when an artifact was written. The filter names a file
// "<challenge>_<nanoseconds>_<hash>.log"; when the name does not carry the
// time, the row's second is what there is.
func artifactTimeNS(path string, createdSec int64) int64 {
	name := filepath.Base(path)
	parts := strings.Split(name, "_")
	if len(parts) >= 3 {
		if ns, err := strconv.ParseInt(parts[len(parts)-2], 10, 64); err == nil && ns > 1e18 {
			return ns
		}
	}
	return createdSec * 1e9
}

// allOperatorRuns is every operator run of the board, in the order the operators left.
func (b *Board) allOperatorRuns(ctx context.Context) ([]OperatorRun, error) {
	rows, err := b.db.QueryContext(ctx, operatorRunSelect+` ORDER BY started_ns ASC, rowid ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []OperatorRun
	for rows.Next() {
		r, err := scanOperatorRun(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// GraphOperator is what a page shows of one operator run: its record on the board, its
// tokens, and its tool calls with the marks of the fence on them.
type GraphOperator struct {
	ID     string      `json:"id"`
	Chal   string      `json:"chal"`
	Role   string      `json:"role"`
	Tier   string      `json:"tier"`
	Tokens int64       `json:"tokens"`
	Calls  []GraphCall `json:"calls"`
	// Refused is how many calls a fence refused; Stopped says that a call was
	// cancelled before it finished, as when the challenge was solved or the
	// operator was stopped.
	Refused int  `json:"refused"`
	Stopped bool `json:"stopped"`
}

// GraphCall is one tool call of a operator run as the page shows it. Result is what
// the operator read, cut to a summary; it holds target text and is shown as text.
type GraphCall struct {
	// Turn is the model call the tool was asked in, counted from 1.
	Turn      int    `json:"turn"`
	Tool      string `json:"tool"`
	Arguments string `json:"arguments"`
	Result    string `json:"result"`
	Refused   bool   `json:"refused"`
	Cancelled bool   `json:"cancelled"`
	Failed    bool   `json:"failed"`
}

// graphCall marks one kept call by what the tools wrote at the start of its
// result.
func graphCall(c OperatorCall) GraphCall {
	out := GraphCall{Turn: c.Turn, Tool: c.Tool, Arguments: c.Arguments, Result: c.Result}
	trimmed := strings.TrimSpace(c.Result)
	switch {
	case strings.HasPrefix(trimmed, markGuard), strings.HasPrefix(trimmed, markScope):
		out.Refused = true
	case trimmed == markCancel:
		out.Cancelled = true
	case strings.HasPrefix(trimmed, markToolFail):
		out.Failed = true
	}
	return out
}

// GraphCallOf is one kept call as a page shows it, marked the way the graph
// marks it: refused by a fence, cancelled before it finished, or failed.
func GraphCallOf(c OperatorCall) GraphCall { return graphCall(c) }
