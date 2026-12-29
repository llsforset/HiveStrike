package console

import (
	"context"
	"encoding/json"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/llsforset/blacklance/internal/board"
)

// A view is what the console says about a row of the blackboard. It is not
// the row: a view carries what a page shows and nothing more. A flag is in
// none of them.

type challengeView struct {
	ID          string   `json:"id"`
	Title       string   `json:"title"`
	Track       string   `json:"track"`
	Difficulty  string   `json:"difficulty"`
	Status      string   `json:"status"`
	Points      int      `json:"points"`
	Endpoints   []string `json:"endpoints"`
	Description string   `json:"description"`
	// ActiveSec is how long operators have worked on the challenge.
	ActiveSec int64 `json:"active_sec"`
	// Solved says whether a flag of the challenge was accepted; it does not
	// say which.
	Solved bool `json:"solved"`
	// Flags is how many flags the challenge has and FlagsTaken how many were
	// accepted. They are left out when the range does not count flags for
	// the challenge: the page then shows no count beside the status.
	// Flags is left out when the range does not count flags for the
	// challenge, and the page shows no count. FlagsTaken is always there, 0
	// included: the page reads a number where it reads Flags.
	Flags      int `json:"flags,omitempty"`
	FlagsTaken int `json:"flags_taken"`
	// RangeState is what the range says about the challenge's target
	// (available, pending, stop_pending, waiting, stopped); left out when the
	// range holds no target for it.
	RangeState   string `json:"range_state,omitempty"`
	FirstStarted int64  `json:"first_started_at"`
	// OperatorsActive is how many operators are currently running on this challenge;
	// OperatorsDone is how many have finished.
	OperatorsActive int `json:"operators_active"`
	OperatorsDone   int `json:"operators_done"`
}

func viewOf(c board.Challenge) challengeView {
	return challengeView{
		ID: c.ID, Title: c.Title, Track: string(c.Track), Difficulty: string(c.Difficulty), Status: string(c.Status),
		Points: c.BasePoints, Endpoints: c.TargetEndpoints, Description: c.Description,
		ActiveSec: c.ActiveElapsedSec, Solved: c.Status == board.StatusSolved, FirstStarted: c.FirstStartedAt,
	}
}

// viewWithRange is a challenge as the page shows it, with what the range holds
// of its flags: how many were taken of how many. A challenge the range does
// not count flags for shows none, and is read as solved or not by its status.
func (c *Console) viewWithRange(ctx context.Context, ch board.Challenge) challengeView {
	v := viewOf(ch)
	v.Title = c.quiet(v.Title)
	v.Description = c.quiet(v.Description)
	if c.ranges == nil {
		return v
	}
	taken, total, listed := c.ranges.FlagProgress(ctx, ch.ID)
	if listed && total > 0 {
		v.Flags, v.FlagsTaken = total, taken
	}
	v.RangeState = c.ranges.TargetState(ctx, ch.ID)
	return v
}

type overviewView struct {
	Challenges int            `json:"challenges"`
	Solved     int            `json:"challenges_solved"`
	ByStatus   map[string]int `json:"by_status"`
	ByTrack    map[string]int `json:"by_track"`
	// Tokens is what the run has spent in total and by tier, where the board
	// knows it.
	Tokens int64            `json:"tokens"`
	ByTier map[string]int64 `json:"tokens_by_tier"`
	// Operators is how many operators have ended; Active how many are running.
	Operators int    `json:"operators_done"`
	Active    int    `json:"operators_active"`
	Commander string `json:"commander"`
	Mode      string `json:"mode"`
	// Help is how many help requests stand open.
	Help    int            `json:"help_open"`
	Rooms   map[string]int `json:"rooms"`
	Started int64          `json:"started_at"`
	Now     int64          `json:"now"`
	// CanControl says whether the page can act on the engine. A console over a
	// board alone can only show, and its page shows no controls.
	CanControl bool `json:"can_control"`
	// CanTranslate reports whether an online translator is attached. When
	// false, the page hides the EN/ZH toggle and issues no translate requests.
	CanTranslate bool `json:"can_translate"`
	// Switches is what features the squad runs with, by the name
	// BLACKLANCE_DISABLE knows. Empty for a console over a board alone.
	Switches map[string]bool `json:"switches"`
}

func (c *Console) apiOverview(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	challenges, err := c.board.ListChallenges(ctx)
	if err != nil {
		apiError(w, err)
		return
	}
	v := overviewView{ByStatus: map[string]int{}, ByTrack: map[string]int{}, ByTier: map[string]int64{}, Rooms: map[string]int{}, Commander: "running", Mode: "unknown"}
	for _, ch := range challenges {
		v.Challenges++
		v.ByStatus[string(ch.Status)]++
		v.ByTrack[string(ch.Track)]++
		if ch.Status == board.StatusSolved {
			v.Solved++
		}
	}
	total, byTier, err := c.board.TokenTotalsAfter(ctx, 0)
	if err != nil {
		apiError(w, err)
		return
	}
	v.Tokens = total.Tokens
	for tier, t := range byTier {
		v.ByTier[tier] = t.Tokens
	}
	// A request someone answered but the operator that asked has not taken up yet
	// is still standing.
	open, err := c.unclosedHelp(ctx)
	if err != nil {
		apiError(w, err)
		return
	}
	v.Help = len(open)
	rooms, err := c.board.Channels(ctx)
	if err != nil {
		apiError(w, err)
		return
	}
	for ch, n := range rooms {
		v.Rooms[ch] = n
	}
	v.Started, v.Now = c.since.Unix(), time.Now().Unix()
	if c.state != nil {
		v.Active, v.Operators = c.state.Counts()
		v.Mode = c.state.Mode()
		paused, _ := c.state.CommanderState()
		if paused {
			v.Commander = "paused"
		}
	}
	v.CanControl = c.operator != nil
	v.CanTranslate = c.translator != nil
	v.Switches = map[string]bool{}
	if c.state != nil {
		for name, on := range c.state.Switches() {
			v.Switches[name] = on
		}
	}
	writeJSON(w, v)
}

func (c *Console) apiChallenges(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	challenges, err := c.board.ListChallenges(ctx)
	if err != nil {
		apiError(w, err)
		return
	}
	activeOps, doneOps, _ := c.board.OperatorCountsByChallenge(ctx)
	out := make([]challengeView, 0, len(challenges))
	for _, ch := range challenges {
		v := c.viewWithRange(ctx, ch)
		v.OperatorsActive = activeOps[ch.ID]
		v.OperatorsDone = doneOps[ch.ID]
		out = append(out, v)
	}
	writeJSON(w, out)
}

func (c *Console) apiGraph(w http.ResponseWriter, r *http.Request) {
	g, err := c.board.Graph(r.Context())
	if err != nil {
		apiError(w, err)
		return
	}
	c.quietGraph(g)
	writeJSON(w, g)
}

// apiLogs is the last lines of the engine's log. A line can carry a flag, as
// the one that says a flag was refused does, so each goes through the gate
// like every other text a page reads.
func (c *Console) apiLogs(w http.ResponseWriter, _ *http.Request) {
	lines := c.recentLogs()
	for i := range lines {
		lines[i].Text = c.quiet(lines[i].Text)
	}
	writeJSON(w, lines)
}

// apiError answers a failed read. The error of the database says nothing a
// page needs; the log of the engine has it.
func apiError(w http.ResponseWriter, err error) {
	_ = err
	http.Error(w, `{"error":"the blackboard could not be read"}`, http.StatusInternalServerError)
}

// writeJSON sends a value as JSON. Inside a script element a text is not
// allowed to close it, so "<" is escaped in every string: the page reads the
// JSON with fetch, and a file that embeds it can do the same without special
// care.
func writeJSON(w http.ResponseWriter, v any) {
	raw, err := json.Marshal(v)
	if err != nil {
		apiError(w, err)
		return
	}
	// "<" becomes the escape \u003c, so no string of the JSON can open a
	// tag or close a script element wherever the JSON is placed.
	body := strings.ReplaceAll(string(raw), "<", `\u003c`)
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_, _ = w.Write([]byte(body))
}

// ---- what leaves the engine

// rePageFlag is the shape of a flag as the engine reads one off a target when
// no pattern is configured. What a page sends is read by people, so a flag of
// that shape is taken out of it whatever the board holds; the flags the board
// knows by name go first.
var rePageFlag = regexp.MustCompile(`(?i)(?:flag|ctf)\{[A-Za-z0-9_\-+=/:.!@#$%^&*()\x{2026}]{4,128}\}`)

// quiet takes every flag out of a text a page will show. The board already
// takes the flags out of the tool calls it keeps; this is the second gate, on
// the way out, and it covers every text a page reads, the lines of the log
// among them. A flag is found in three ways, each covering what the others
// cannot:
//
//   - by name: a flag the board holds. The list is read at most once a
//     second, so it is longest first, and a flag inside another is not left
//     half covered. A flag the board does not hold yet is not found this way.
//   - by the shape the engine reads a flag in when no pattern is configured.
//   - by the shape the engine is configured to look for (flag_regex), through
//     the board's own gate. So a flag of any configured shape is known here,
//     and one that was refused before the board held it does not leave on the
//     log line that says it was refused.
func (c *Console) quiet(text string) string {
	flags := c.knownFlags()
	for _, flag := range flags {
		if flag != "" {
			text = strings.ReplaceAll(text, flag, "[flag]")
		}
	}
	return board.RedactFlags(rePageFlag.ReplaceAllString(text, "[flag]"))
}

// knownFlags is what the board holds as flags, longest first, read once a
// second at most: a page that polls must not ask the database a question per
// view. When the board cannot answer, the last answer stands and the shape of
// a flag still covers what was read.
func (c *Console) knownFlags() []string {
	c.flagMu.Lock()
	defer c.flagMu.Unlock()
	if time.Since(c.flagAt) < time.Second {
		return c.flags
	}
	c.flagAt = time.Now()
	flags, err := c.board.SubmittedFlags(context.Background())
	if err != nil {
		return c.flags
	}
	sort.Slice(flags, func(i, j int) bool { return len(flags[i]) > len(flags[j]) })
	c.flags = flags
	return flags
}

// quietGraph takes the flags out of a graph before it leaves.
func (c *Console) quietGraph(g *board.Graph) {
	if g == nil {
		return
	}
	for i := range g.Nodes {
		n := &g.Nodes[i]
		n.Label = c.quiet(n.Label)
		// The detail of a card is an object whose string values are shown as
		// text; one by one they are made quiet, and the object is written back.
		if len(n.Detail) != 0 {
			var d map[string]any
			if json.Unmarshal(n.Detail, &d) == nil {
				for k, v := range d {
					if s, ok := v.(string); ok {
						d[k] = c.quiet(s)
					}
				}
				if raw, err := json.Marshal(d); err == nil {
					n.Detail = raw
				}
			}
		}
	}
	for i := range g.Operators {
		gb := &g.Operators[i]
		for j := range gb.Calls {
			gb.Calls[j].Arguments = c.quiet(gb.Calls[j].Arguments)
			gb.Calls[j].Result = c.quiet(gb.Calls[j].Result)
		}
	}
	for i := range g.Challenges {
		g.Challenges[i].Title = c.quiet(g.Challenges[i].Title)
		g.Challenges[i].Description = c.quiet(g.Challenges[i].Description)
	}
}

// ---- one challenge

// signalView is a lead of the board as the page shows it.
type signalView struct {
	ID      string          `json:"id"`
	Kind    string          `json:"kind"`
	Title   string          `json:"title"`
	Payload json.RawMessage `json:"payload,omitempty"`
	// Weight is what the lead is worth now that some of it has faded.
	Weight   float64 `json:"weight"`
	Resolved bool    `json:"resolved"`
	Creator  string  `json:"creator"`
	Artifact string  `json:"artifact_id,omitempty"`
	At       int64   `json:"at"`
	// HeldBy is the operator that holds the lease of the lead, if one does.
	HeldBy string `json:"held_by,omitempty"`
	// Tries is how the lead was tried. It is left out when it never was.
	Tries *triesView `json:"tries,omitempty"`
	// Takes is the role a bounty says could prove it, as one of the roles
	// of the squad. The engine reads it out of what a operator wrote and keeps
	// only a name it knows; it is left out for any other lead.
	Takes string `json:"takes,omitempty"`
	// Votes is how the operators voted on the lead, when any did. Counts only.
	Votes *votesView `json:"votes,omitempty"`
}

// votesView is how the operators voted on a lead, as the page shows it.
type votesView struct {
	Questions int `json:"questions"`
	Confirms  int `json:"confirms"`
}

// triesView is how a lead was tried, as the page shows it.
type triesView struct {
	// Tries is how many operators were sent at the lead; Open of them are on it now.
	Tries int `json:"tries"`
	Open  int `json:"open"`
	// Failed is how many came to nothing; Worked says whether one got further
	// along the lead.
	Failed int  `json:"failed"`
	Worked bool `json:"worked"`
	// Ways are the approaches that failed on the lead, which are not sent
	// again.
	Ways []string `json:"failed_ways"`
	// LastSaid is what the operator that ended last said of how it went.
	LastSaid string `json:"last_said"`
}

// factView is a fact of the board as the page shows it.
type factView struct {
	ID       string `json:"id"`
	Kind     string `json:"kind"`
	Title    string `json:"title"`
	Summary  string `json:"summary"`
	Artifact string `json:"artifact_id,omitempty"`
	Creator  string `json:"creator"`
	At       int64  `json:"at"`
}

// deadView is a dead end of the board as the page shows it.
type deadView struct {
	ID          string `json:"id"`
	Fingerprint string `json:"fingerprint"`
	Reason      string `json:"reason"`
	Creator     string `json:"creator"`
	At          int64  `json:"at"`
}

// operatorView is one operator run as the page shows it, with what it asked of its tools.
type operatorView struct {
	ID      string `json:"id"`
	Role    string `json:"role"`
	Tier    string `json:"tier"`
	Mission string `json:"mission"`
	Claimed string `json:"claimed,omitempty"`
	Outcome string `json:"outcome,omitempty"`
	Turns   int    `json:"turns"`
	Started int64  `json:"started_at"`
	// Ended is 0 while the operator is still working.
	Ended   int64 `json:"ended_at,omitempty"`
	Tokens  int64 `json:"tokens"`
	Refused int   `json:"refused"`
	Stopped bool  `json:"stopped"`
	// Running says whether the engine has the operator at work now: a run whose
	// row is open can be one the engine lost count of.
	Running bool              `json:"running"`
	Calls   []board.GraphCall `json:"calls"`
	// Read is what the board told the operator when it left.
	Read []board.RecordRef `json:"read"`
	// Looks are the looks the observer took at the operator, oldest first: what it
	// was seen doing and what was done about it.
	Looks []board.OperatorLook `json:"looks"`
	// Carried says what the requests of the operator were made of. It is nil for a
	// operator that asked its model nothing.
	Carried *board.Carried `json:"carried,omitempty"`
}

// messageView is one line of a room as the page shows it.
type messageView struct {
	// ID is the id the board knows the message by. The relations between
	// the records of a challenge name a message by it, so the page needs
	// it to say which message a relation starts or ends at.
	ID         string            `json:"id"`
	Ref        string            `json:"ref"`
	Seq        int64             `json:"seq"`
	Author     string            `json:"author"`
	Role       string            `json:"role,omitempty"`
	Kind       string            `json:"kind"`
	Body       string            `json:"body"`
	ReplyTo    string            `json:"reply_to,omitempty"`
	ArtifactID string            `json:"artifact_id,omitempty"`
	BasedOn    []board.RecordRef `json:"based_on,omitempty"`
	At         int64             `json:"at"`
}

// planView is the plan in use for a challenge.
type planView struct {
	ID     string `json:"id"`
	Action string `json:"action"`
	Tier   string `json:"tier"`
	// Source is "model" when the commander thought the plan out, "rule" when the
	// ladder's rules made it.
	Source    string           `json:"source"`
	Rationale string           `json:"rationale"`
	Roles     []board.PlanRole `json:"roles"`
	Division  []string         `json:"division"`
	At        int64            `json:"at"`
}

// artifactView is a kept output as the page shows it: where to find it on the
// board, not where its file lies.
type artifactView struct {
	ID   string `json:"id"`
	Kind string `json:"kind"`
	SHA  string `json:"sha256"`
	Size int64  `json:"size_bytes"`
	At   int64  `json:"at"`
}

type challengeDetailView struct {
	Challenge challengeView  `json:"challenge"`
	Facts     []factView     `json:"facts"`
	Signals   []signalView   `json:"signals"`
	DeadEnds  []deadView     `json:"dead_ends"`
	Operators []operatorView `json:"operators"`
	Room      []messageView  `json:"room"`
	Plan      *planView      `json:"plan"`
	Links     []board.Link   `json:"links"`
	Artifacts []artifactView `json:"artifacts"`
	// Help is how many open help requests the challenge has.
	Help int `json:"help_open"`
}

// leaseHolders is the operator behind each signal lease of one challenge that has
// not run out. A lease is written for an angle of a signal; what a page shows
// is that the lead is taken, and by whom.
func (c *Console) leaseHolders(ctx context.Context, challengeID string) (map[string]string, error) {
	rows, err := c.board.DB().QueryContext(ctx, `SELECT l.signal_id, l.owner_operator FROM signal_leases l JOIN signals s ON s.id = l.signal_id
		WHERE s.challenge_id = ? AND l.expires_at > ?`, challengeID, time.Now().Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var signal, opID string
		if err := rows.Scan(&signal, &opID); err != nil {
			return nil, err
		}
		// The angle that is named first is the one the operator was sent at.
		if _, taken := out[signal]; !taken {
			out[signal] = opID
		}
	}
	return out, rows.Err()
}

// running is the set of operators the engine has at work now, by id.
func (c *Console) running(ctx context.Context) map[string]bool {
	out := map[string]bool{}
	if c.state != nil {
		for _, id := range c.state.Running() {
			out[id] = true
		}
	}
	return out
}

// challengeDetail reads everything the page shows about one challenge. A
// read that fails fails the whole answer: a page must not show half a board
// and look whole.
func (c *Console) challengeDetail(ctx context.Context, id string) (*challengeDetailView, error) {
	ch, err := c.board.GetChallenge(ctx, id)
	if err != nil {
		return nil, err
	}
	// Every list is there, empty or not: a page reads d.operators.length before it
	// looks at what is in it.
	d := &challengeDetailView{Challenge: c.viewWithRange(ctx, *ch), Facts: []factView{}, Signals: []signalView{}, DeadEnds: []deadView{},
		Operators: []operatorView{}, Room: []messageView{}, Links: []board.Link{}, Artifacts: []artifactView{}}
	running := c.running(ctx)
	facts, err := c.board.ListRecentFacts(ctx, id, 200)
	if err != nil {
		return nil, err
	}
	for _, f := range facts {
		d.Facts = append(d.Facts, factView{
			ID: f.ID, Kind: f.Kind, Title: c.quiet(f.Title), Summary: c.quiet(f.Summary),
			Artifact: f.EvidenceArtifactID, Creator: f.CreatorOperator, At: f.CreatedAt.Unix(),
		})
	}
	now := time.Now()
	sigs, err := c.board.SignalsOf(ctx, id, now)
	if err != nil {
		return nil, err
	}
	holders, err := c.leaseHolders(ctx, id)
	if err != nil {
		return nil, err
	}
	for _, s := range sigs {
		payload, _ := c.quietPayload(s.PayloadJSON)
		sv := signalView{
			ID: s.ID, Kind: string(s.Kind), Title: c.quiet(s.Title), Payload: payload,
			Weight: s.EffectiveWeight, Resolved: s.Resolved, Creator: s.CreatorOperator, Artifact: s.EvidenceArtifactID,
			At: s.CreatedAt.Unix(), HeldBy: holders[s.ID],
		}
		// What role a bounty takes, when it names one of the squad.
		sv.Takes = board.BountyTakes(string(s.Kind), s.PayloadJSON)
		// How the operators voted on the lead, when any did.
		if v, err := c.board.VotesOf(ctx, s.ChallengeID, board.RecordRef{Kind: board.RecSignal, ID: s.ID}); err != nil {
			return nil, err
		} else if v.Questions+v.Confirms > 0 {
			sv.Votes = &votesView{Questions: v.Questions, Confirms: v.Confirms}
		}
		// How the lead was tried, when it was. What was said of how it went
		// was written by a operator, so a flag is taken out of it.
		if h, err := c.board.SignalHistory(ctx, s.ID); err != nil {
			return nil, err
		} else if h.Tries > 0 {
			tv := &triesView{Tries: h.Tries, Open: h.Open, Failed: h.Failed, Worked: h.Worked, Ways: []string{}, LastSaid: c.quiet(h.LastNote)}
			for _, way := range h.FailedApproaches {
				tv.Ways = append(tv.Ways, c.quiet(way))
			}
			sv.Tries = tv
		}
		d.Signals = append(d.Signals, sv)
	}
	deads, err := c.board.ListDeadEnds(ctx, id)
	if err != nil {
		return nil, err
	}
	for _, x := range deads {
		d.DeadEnds = append(d.DeadEnds, deadView{
			ID: x.ID, Fingerprint: x.Fingerprint, Reason: c.quiet(x.Reason), Creator: x.CreatorOperator, At: x.CreatedAt.Unix(),
		})
	}
	arts, err := c.board.ListArtifacts(ctx, id, 200)
	if err != nil {
		return nil, err
	}
	for _, a := range arts {
		d.Artifacts = append(d.Artifacts, artifactView{ID: a.ID, Kind: a.Kind, SHA: a.SHA256, Size: a.SizeBytes, At: a.CreatedAt.Unix()})
	}
	runs, err := c.board.OperatorRunsOf(ctx, id)
	if err != nil {
		return nil, err
	}
	for _, run := range runs {
		calls, err := c.board.OperatorCallsOf(ctx, run.ID)
		if err != nil {
			return nil, err
		}
		reads, err := c.board.OperatorReads(ctx, run.ID)
		if err != nil {
			return nil, err
		}
		bv := operatorView{
			ID: run.ID, Role: run.Role, Tier: run.Tier, Mission: c.quiet(run.Mission), Claimed: run.Claimed,
			Outcome: run.Outcome, Turns: run.Turns, Started: run.StartedAt, Ended: run.EndedAt,
			Running: run.EndedAt == 0 || running[run.ID], Read: reads,
		}
		bv.Tokens, err = c.board.OperatorTokenTotal(ctx, run.ID)
		if err != nil {
			return nil, err
		}
		// What the observer saw the operator doing and did about it. The words
		// are a model's or a operator's, so a flag is taken out of them.
		looks, err := c.board.OperatorLooksOf(ctx, run.ID)
		if err != nil {
			return nil, err
		}
		bv.Looks = []board.OperatorLook{}
		for _, l := range looks {
			l.Working, l.Reason = c.quiet(l.Working), c.quiet(l.Reason)
			bv.Looks = append(bv.Looks, l)
		}
		// What the requests of the operator carried.
		carried, err := c.board.OperatorCarried(ctx, run.ID)
		if err != nil {
			return nil, err
		}
		if carried.Requests > 0 {
			bv.Carried = &carried
		}
		for _, call := range calls {
			gc := board.GraphCallOf(call)
			gc.Arguments, gc.Result = c.quiet(gc.Arguments), c.quiet(gc.Result)
			if gc.Refused {
				bv.Refused++
			}
			if gc.Cancelled {
				bv.Stopped = true
			}
			bv.Calls = append(bv.Calls, gc)
		}
		if bv.Running {
			d.Challenge.OperatorsActive++
		} else {
			d.Challenge.OperatorsDone++
		}
		d.Operators = append(d.Operators, bv)
	}
	room, err := c.board.MessagesOf(ctx, id, 0)
	if err != nil {
		return nil, err
	}
	d.Room = c.messageViews(room)
	if p, roles, err := c.board.LatestPlan(ctx, id); err != nil {
		return nil, err
	} else if p != nil {
		d.Plan = &planView{
			ID: p.ID, Action: p.Action, Tier: p.Tier, Source: p.Source, Rationale: c.quiet(p.Rationale),
			Roles: roles, Division: p.Division, At: p.CreatedAt,
		}
	}
	// The list is kept as it was made, empty and not null, when the challenge
	// holds no link: a page reads links.length.
	if links, err := c.board.ListLinks(ctx, id); err != nil {
		return nil, err
	} else if len(links) > 0 {
		d.Links = links
	}
	open, err := c.unclosedHelp(ctx)
	if err != nil {
		return nil, err
	}
	for _, h := range open {
		if h.Channel == id {
			d.Help++
		}
	}
	return d, nil
}

// apiChallenge is everything the page shows about one challenge.
func (c *Console) apiChallenge(w http.ResponseWriter, r *http.Request) {
	d, err := c.challengeDetail(r.Context(), r.PathValue("id"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	writeJSON(w, d)
}

// quietPayload takes the flags out of the JSON a signal carries. A payload
// that is not JSON is sent as nothing: the page cannot show it as data.
func (c *Console) quietPayload(raw string) (json.RawMessage, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	var v any
	if err := json.Unmarshal([]byte(raw), &v); err != nil {
		return nil, nil
	}
	return json.Marshal(quietJSON(v, c.quiet))
}

// quietJSON walks a decoded JSON value and takes the flags out of every
// string in it.
func quietJSON(v any, quiet func(string) string) any {
	switch x := v.(type) {
	case string:
		return quiet(x)
	case map[string]any:
		for k, e := range x {
			x[k] = quietJSON(e, quiet)
		}
		return x
	case []any:
		for i := range x {
			x[i] = quietJSON(x[i], quiet)
		}
		return x
	}
	return v
}

// messageViews is a list of messages as the page shows them.
func (c *Console) messageViews(msgs []board.ChatMessage) []messageView {
	out := make([]messageView, 0, len(msgs))
	for _, m := range msgs {
		out = append(out, messageView{
			ID: m.ID, Ref: m.Ref(), Seq: m.Seq, Author: m.AuthorOperator, Role: m.AuthorRole, Kind: m.Kind,
			Body: c.quiet(m.Body), ReplyTo: m.ReplyTo, ArtifactID: m.ArtifactID, BasedOn: m.BasedOn, At: m.CreatedAt,
		})
	}
	return out
}

// ---- rooms

// roomView is one discussion room as the page shows it.
type roomView struct {
	Channel  string        `json:"channel"`
	Messages []messageView `json:"messages"`
}

// apiRoom is one discussion room: a challenge's, or the global one. A name
// that is no room has no messages to show.
func (c *Console) apiRoom(w http.ResponseWriter, r *http.Request) {
	channel := r.PathValue("channel")
	if channel != board.GlobalChannel {
		if _, err := c.board.GetChallenge(r.Context(), channel); err != nil {
			http.NotFound(w, r)
			return
		}
	}
	msgs, err := c.board.MessagesOf(r.Context(), channel, 0)
	if err != nil {
		apiError(w, err)
		return
	}
	writeJSON(w, roomView{Channel: channel, Messages: c.messageViews(msgs)})
}

// apiRooms is the list of rooms, with how many lines each holds and how many
// help requests stand open in it.
func (c *Console) apiRooms(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	channels, err := c.board.Channels(ctx)
	if err != nil {
		apiError(w, err)
		return
	}
	open, err := c.unclosedHelp(ctx)
	if err != nil {
		apiError(w, err)
		return
	}
	type room struct {
		Channel string `json:"channel"`
		Lines   int    `json:"messages"`
		Open    int    `json:"help_open"`
	}
	out := make([]room, 0, len(channels))
	for channel, n := range channels {
		rr := room{Channel: channel, Lines: n}
		for _, h := range open {
			if h.Channel == channel {
				rr.Open++
			}
		}
		out = append(out, rr)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Channel < out[j].Channel })
	writeJSON(w, out)
}

// ---- help requests

// helpView is one help request as the page shows it: who asked, where, what
// it asked and how it stands.
type helpView struct {
	Message  string `json:"message"`
	Channel  string `json:"channel"`
	Operator string `json:"operator"`
	Status   string `json:"status"`
	Replies  int    `json:"replies"`
	Body     string `json:"body"`
	ReplyTo  string `json:"reply_to,omitempty"`
	At       int64  `json:"at"`
}

// unclosedHelp is every help request that still stands: one nobody has
// answered, and one that was answered but not yet taken up by the operator that
// asked.
func (c *Console) unclosedHelp(ctx context.Context) ([]board.HelpRequest, error) {
	open, err := c.board.HelpRequests(ctx, board.HelpOpen)
	if err != nil {
		return nil, err
	}
	answered, err := c.board.HelpRequests(ctx, board.HelpAnswered)
	if err != nil {
		return nil, err
	}
	return append(open, answered...), nil
}

// apiHelp is every help request of the board.
func (c *Console) apiHelp(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	rows, err := c.board.AllHelpRequests(ctx)
	if err != nil {
		apiError(w, err)
		return
	}
	out := make([]helpView, 0, len(rows))
	for _, h := range rows {
		hv := helpView{Message: h.MessageID, Channel: h.Channel, Operator: h.OperatorID, Status: h.Status, Replies: h.ReplyCount, At: h.CreatedAt}
		if m, err := c.board.Message(ctx, h.MessageID); err == nil && m != nil {
			hv.Body = c.quiet(m.Body)
			hv.ReplyTo = m.ReplyTo
		}
		out = append(out, hv)
	}
	writeJSON(w, out)
}
