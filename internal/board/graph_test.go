package board

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// newline is a line break in a kept tool result.
const newline = "\n"

// graphStory is one challenge told on a board the way the engine writes it:
// every row is put there by the call the engine makes.
//
//   - The scout left first. Its one call produced artifact 1, and it wrote a
//     fact that rests on artifact 1.
//   - The solver left second, after reading the fact. One of its calls was
//     refused by the command fence, one was cancelled, one produced artifact 2
//     (the signal rests on it) and one produced artifact 3 (the flag is in
//     it). It wrote the signal and said in the room what it found, resting on
//     the fact. It held the lease of signal s1.
//   - The observer wrote a dead end under the solver's name.
//   - The flag was accepted: the ledger row names artifact 3.
type graphStory struct {
	scout, solver string
	fact, signal  string
	msg           string
	art1, art2    string
	otherOp       string
}

func tellGraphStory(t *testing.T, b *Board) graphStory {
	t.Helper()
	ctx := context.Background()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(b.UpsertChallenge(ctx, Challenge{ID: "g1", Title: "Graphed", Track: TrackWeb, Difficulty: DiffMedium, Status: StatusSolved, BasePoints: 200, TargetEndpoints: []string{"http://10.0.0.9/"}}))
	must(b.UpsertChallenge(ctx, Challenge{ID: "g2", Title: "Other", Track: TrackWeb, Difficulty: DiffEasy, Status: StatusBlitz, BasePoints: 100}))
	var s graphStory
	s.scout, s.solver = "g1_scout_primary_1", "g1_exploit_plan0_2"
	art := func(chal, name string, sec int64) string {
		id, err := b.AddArtifact(ctx, Artifact{ChallengeID: chal, Kind: "command_output", FilePath: filepath.Join(t.TempDir(), name), SHA256: "00", SizeBytes: 1, CreatedAt: time.Unix(sec, 0)})
		must(err)
		return id
	}
	// The file names carry nanoseconds, the way the filter writes them.
	s.art1 = art("g1", "g1_1700000000123456700_aa.log", 1_700_000_000)
	s.art2 = art("g1", "g1_1700000002223456700_bb.log", 1_700_000_002)
	art3 := art("g1", "g1_1700000004223456700_cc.log", 1_700_000_004)

	must(b.StartOperatorRun(ctx, OperatorRun{ID: s.scout, ChallengeID: "g1", Role: "scout", Tier: "fast", StartedAt: 1_700_000_000, StartedNS: 1_700_000_000_100000000, Mission: "recon"}))
	must(b.EndOperatorRun(ctx, s.scout, "concluded", 3))
	must(b.SaveOperatorCalls(ctx, s.scout, []OperatorCall{{Turn: 1, Tool: "bash", Arguments: `{"command":"curl -s -i http://10.0.0.9/"}`, Result: "HTTP/1.1 200 OK\nartifact_id=" + s.art1, At: 1_700_000_000_200000000}}))
	s.fact, _ = b.AddFact(ctx, Fact{ChallengeID: "g1", Kind: "service", Title: "nginx 1.25", Summary: "s", EvidenceArtifactID: s.art1, CreatorOperator: s.scout, CreatedAt: time.Unix(1_700_000_000, 0)})

	must(b.StartOperatorRun(ctx, OperatorRun{ID: s.solver, ChallengeID: "g1", Role: "exploit", Tier: "code", StartedAt: 1_700_000_002, StartedNS: 1_700_000_002_100000000, Mission: "the login", Claimed: ""}))
	must(b.EndOperatorRun(ctx, s.solver, "cancelled", 4))
	must(b.RecordOperatorReads(ctx, s.solver, []RecordRef{{RecFact, s.fact}}))
	// The calls of the solver, as the engine keeps them. The last one read
	// the flag off the target: its output carries the flag and the artifact.
	must(b.SaveOperatorCalls(ctx, s.solver, []OperatorCall{
		{Turn: 1, Tool: "bash", Arguments: `{"command":"curl http://example.com/"}`, Result: markGuard + ": platform control, NOT target defense] host outside the challenge scope", At: 1_700_000_002_200000000},
		{Turn: 2, Tool: "bash", Arguments: `{"command":"sleep 30"}`, Result: markCancel, At: 1_700_000_002_500000000},
		{Turn: 3, Tool: "bash", Arguments: `{"command":"curl -s http://10.0.0.9/login"}`, Result: "SQL error near '" + newline + "artifact_id=" + s.art2, At: 1_700_000_002_800000000},
		{Turn: 4, Tool: "bash", Arguments: `{"command":"curl -s http://10.0.0.9/admin"}`, Result: "flag{graph_story}" + newline + "artifact_id=" + art3, At: 1_700_000_004_200000000},
		{Turn: 5, Tool: "submit_flag", Arguments: `{"flag":"flag{graph_story}","artifact_id":"` + art3 + `"}`, Result: "accepted", At: 1_700_000_004_300000000},
	}))
	s.signal, _ = b.EmitSignal(ctx, Signal{ChallengeID: "g1", Kind: SigVulnLead, Title: "sqli in /login", PriorityBase: 4, EvidenceArtifactID: s.art2, CreatorOperator: s.solver, CreatedAt: time.Unix(1_700_000_002, 0)})
	_, err := b.RecordDeadEnd(ctx, DeadEnd{ChallengeID: "g1", Fingerprint: "web:xss:/x", Reason: "no reflection", CreatorOperator: "observer:" + s.solver, CreatedAt: time.Unix(1_700_000_003, 0)})
	must(err)
	msg, _, err := b.PostMessage(ctx, ChatMessage{Channel: "g1", AuthorOperator: s.solver, AuthorRole: "exploit", Kind: MsgFinding, Body: "the error page echoes the query", BasedOn: []RecordRef{{RecFact, s.fact}}})
	must(err)
	s.msg = msg.ID
	_, _ = b.DB().ExecContext(ctx, `INSERT INTO flag_ledger (flag_value, challenge_id, artifact_id, status, attempts, created_at, updated_at) VALUES ('flag{graph_story}', 'g1', ?, 'accepted', 1, ?, ?)`, art3, 1_700_000_004, 1_700_000_004)
	must(b.MarkSolved(ctx, "g1", "flag{graph_story}"))

	// g2: one operator whose call produced an artifact, and one fact resting on it.
	s.otherOp = "g2_blitz_primary_3"
	must(b.StartOperatorRun(ctx, OperatorRun{ID: s.otherOp, ChallengeID: "g2", Role: "blitz", Tier: "fast", StartedAt: 1_700_000_005, StartedNS: 1_700_000_005_100000000}))
	must(b.EndOperatorRun(ctx, s.otherOp, "completed", 4))
	otherArt := art("g2", "g2_1700000005323456700_dd.log", 1_700_000_005)
	_, _ = b.AddFact(ctx, Fact{ChallengeID: "g2", Kind: "endpoint", Title: "/upload", Summary: "s", EvidenceArtifactID: otherArt, CreatorOperator: s.otherOp, CreatedAt: time.Unix(1_700_000_005, 0)})
	must(b.SaveOperatorCalls(ctx, s.otherOp, []OperatorCall{{Turn: 1, Tool: "bash", Arguments: "{}", Result: "artifact_id=" + otherArt, At: 1_700_000_005_200000000}}))
	return s
}

// openEmptyBoard is a board with no challenge on it.
func openEmptyBoard(t *testing.T) *Board {
	t.Helper()
	b, err := Open(filepath.Join(t.TempDir(), "lance.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = b.Close() })
	return b
}

type line struct{ from, to, kind string }

func linesOf(g *Graph) map[line]bool {
	out := map[line]bool{}
	for _, e := range g.Edges {
		out[line{e.From, e.To, e.Kind}] = true
	}
	return out
}

// Every card is a row of the board or a operator run, and every line is a relation
// that is written down: a creator column, an evidence artifact, a claim, a
// read, a link, or a flag ledger row. Nothing joins two challenges.
func TestGraphDrawsOnlyRelationsThatAreWrittenDown(t *testing.T) {
	b := openEmptyBoard(t)
	s := tellGraphStory(t, b)
	g, err := b.Graph(context.Background())
	if err != nil {
		t.Fatalf("graph: %v", err)
	}
	kinds := map[string]int{}
	for _, n := range g.Nodes {
		kinds[n.Kind]++
	}
	// Two targets, three operators (two on g1, one on g2), two facts, one signal,
	// one dead end, one flag and one message.
	wantCards := map[string]int{NodeTarget: 2, NodeOperator: 3, NodeFact: 2, NodeSignal: 1, NodeDead: 1, NodeFlag: 1, NodeChat: 1}
	for k, n := range wantCards {
		if kinds[k] != n {
			t.Fatalf("cards of kind %s: %d, want %d (%+v)", k, kinds[k], n, kinds)
		}
	}
	total := 0
	for _, n := range wantCards {
		total += n
	}
	if len(g.Nodes) != total {
		t.Fatalf("cards=%d, want %d: %+v", len(g.Nodes), total, g.Nodes)
	}
	got := linesOf(g)
	if len(got) != len(g.Edges) {
		t.Fatalf("a line is drawn once: %d edges, %d different", len(g.Edges), len(got))
	}
	scout, solver := node(NodeOperator, s.scout), node(NodeOperator, s.solver)
	target, fact, signal := node(NodeTarget, "g1"), node(NodeFact, s.fact), node(NodeSignal, s.signal)
	dead, flag, msg := node(NodeDead, deadID(t, b, "g1")), node(NodeFlag, "g1"), node(NodeChat, s.msg)
	// The fact of g2 is found by what it says, since the story does not keep
	// its id.
	var otherFact string
	for _, n := range g.Nodes {
		if n.Kind == NodeFact && n.Chal == "g2" {
			otherFact = n.ID
		}
	}
	if otherFact == "" {
		t.Fatalf("the fact of g2 must be a card: %+v", g.Nodes)
	}
	other := node(NodeOperator, s.otherOp)
	// One line per pair of cards, the strongest relation. The solver wrote
	// the signal and its call produced the artifact the signal rests on:
	// "wrote" is the line. The dead end was written under the solver's name
	// by the observer.
	want := map[line]bool{
		// The first operator of each challenge was sent at the target.
		{target, scout, EdgeLaunched}:                 true,
		{node(NodeTarget, "g2"), other, EdgeLaunched}: true,
		// creator_operator of the records.
		{scout, fact, EdgeWrote}:      true,
		{solver, signal, EdgeWrote}:   true,
		{other, otherFact, EdgeWrote}: true,
		// The observer wrote the dead end under the solver's name.
		{solver, dead, EdgeObserver}: true,
		// The solver read the fact when it left.
		{fact, solver, EdgeRead}: true,
		// The message rests on the fact.
		{fact, msg, EdgeBasedOn}: true,
		// The flag is in an artifact a call of the solver produced.
		{solver, flag, EdgeCaptured}: true,
	}
	for l := range want {
		if !got[l] {
			t.Errorf("the graph must draw %s --(%s)--> %s", l.from, l.kind, l.to)
		}
	}
	for l := range got {
		if !want[l] {
			t.Errorf("the graph draws a line that is written down nowhere: %s --(%s)--> %s", l.from, l.kind, l.to)
		}
	}
	// A flag is never part of the graph: the card says that one was captured,
	// not what it was.
	raw, _ := json.Marshal(g)
	if strings.Contains(string(raw), "flag{graph_story}") {
		t.Fatalf("the graph must not carry the flag itself: %s", raw)
	}
}

// A card of the graph carries what it stands for, and a operator carries its calls
// with the marks of the fence on them.
func TestGraphCardsCarryWhatTheyStandFor(t *testing.T) {
	b := openEmptyBoard(t)
	s := tellGraphStory(t, b)
	g, err := b.Graph(context.Background())
	if err != nil {
		t.Fatalf("graph: %v", err)
	}
	if c := g.Challenges[0]; c.ID != "g1" || c.Title != "Graphed" || c.Status != "solved" || len(c.Endpoints) != 1 {
		t.Fatalf("a challenge of the graph: %+v", c)
	}
	var solver *GraphOperator
	for i := range g.Operators {
		if g.Operators[i].ID == s.solver {
			solver = &g.Operators[i]
		}
	}
	if solver == nil || solver.Role != "exploit" || solver.Tier != "code" || len(solver.Calls) != 5 || solver.Refused != 1 || !solver.Stopped {
		t.Fatalf("the solver with its calls, one refused and one cancelled: %+v", solver)
	}
	for _, c := range solver.Calls {
		if c.Refused == c.Cancelled && (c.Refused || c.Cancelled) {
			t.Fatalf("a call is refused or cancelled, not both: %+v", c)
		}
	}
	// A refused call is marked by what the fence wrote, not by a guess.
	refused := 0
	for _, c := range solver.Calls {
		if strings.HasPrefix(c.Result, markGuard) {
			refused++
			if !c.Refused {
				t.Fatalf("a call the fence refused must be marked: %+v", c)
			}
		}
	}
	if refused != 1 {
		t.Fatalf("one call of the solver was refused, %d are marked", refused)
	}
	// A card says when it appeared: seconds after the first record of its
	// challenge, which here is the scout's artifact. A record stands at the
	// moment of the artifact it rests on, so the signal is 2 seconds after it
	// and the flag 4; a operator stands at the moment it left, so the solver is
	// 2 seconds after it.
	at := map[string]int64{}
	for _, n := range g.Nodes {
		if n.T != nil {
			at[n.ID] = *n.T
		}
	}
	if at[node(NodeOperator, s.scout)] != 0 || at[node(NodeOperator, s.solver)] != 2 {
		t.Fatalf("cards must say when they appeared: %+v", at)
	}
	if _, ok := at[node(NodeOperator, s.otherOp)]; !ok {
		t.Fatalf("a challenge with records has a clock, so its operators are placed on it: %+v", at)
	}
	// The target is the origin of its challenge's clock.
	if at[node(NodeTarget, "g1")] != 0 || at[node(NodeFlag, "g1")] != 4 || at[node(NodeSignal, s.signal)] != 2 {
		t.Fatalf("the target stands at the origin and the flag at its artifact: %+v", at)
	}
}

func deadID(t *testing.T, b *Board, chal string) string {
	t.Helper()
	deads, err := b.ListDeadEnds(context.Background(), chal)
	if err != nil || len(deads) != 1 {
		t.Fatalf("dead ends of %s: %+v err=%v", chal, deads, err)
	}
	return deads[0].ID
}

// The graph of a lead says how it was tried: a card of a lead that three operators
// were sent at is known from the graph as one that was, and not only from the
// page of its challenge. The counts are on the card and nothing of what a operator
// said: words stay on the page of the challenge, behind its own gate.
func TestTheGraphSaysHowALeadWasTried(t *testing.T) {
	b, _, ids := openKnowledgeBoard(t)
	ctx := context.Background()
	lead := ids[2]
	for i, approach := range []string{"union injection", "blind injection"} {
		id, err := b.OpenAttempt(ctx, Attempt{ChallengeID: "k1", SignalID: lead, OperatorID: "op_b", Approach: approach, StartedAt: time.Now()})
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			if err := b.CloseAttempt(ctx, id, OutcomeFailed, "the WAF blocks it"); err != nil {
				t.Fatal(err)
			}
		}
	}
	g, err := b.Graph(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range g.Nodes {
		if n.ID != node(NodeSignal, lead) {
			continue
		}
		var d struct {
			Tried *struct {
				Tries  int  `json:"tries"`
				Open   int  `json:"open"`
				Failed int  `json:"failed"`
				Worked bool `json:"worked"`
			} `json:"tried"`
		}
		if err := json.Unmarshal(n.Detail, &d); err != nil || d.Tried == nil {
			t.Fatalf("a lead that was tried says so on its card: %v %s", err, n.Detail)
		}
		if d.Tried.Tries != 2 || d.Tried.Open != 1 || d.Tried.Failed != 1 || d.Tried.Worked {
			t.Fatalf("how the lead was tried: %+v", d.Tried)
		}
		return
	}
	t.Fatalf("the lead %s is a card of the graph", lead)
}
