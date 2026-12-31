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
	v.Tokens = total.Total
	for tier, t := range byTier {
		v.ByTier[tier] = t.Total
	}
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

func (c *Console) apiGraph(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, map[string]any{"nodes": []any{}, "edges": []any{}, "operators": []any{}, "challenges": []any{}})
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
	return c.board.RedactFlags(rePageFlag.ReplaceAllString(text, "[flag]"))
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
	Running bool                 `json:"running"`
	Calls   []board.GraphCall    `json:"calls"`
	Looks   []board.OperatorLook `json:"looks"`
	Carried *board.Carried       `json:"carried,omitempty"`
}

// messageView is one line of a room as the page shows it.
type messageView struct {
	ID         string `json:"id"`
	Ref        string `json:"ref"`
	Seq        int64  `json:"seq"`
	Author     string `json:"author"`
	Role       string `json:"role,omitempty"`
	Kind       string `json:"kind"`
	Body       string `json:"body"`
	ReplyTo    string `json:"reply_to,omitempty"`
	ArtifactID string `json:"artifact_id,omitempty"`
	At         int64  `json:"at"`
}

type artifactView struct {
	ID   string `json:"id"`
	Kind string `json:"kind"`
	SHA  string `json:"sha256"`
	Size int64  `json:"size_bytes"`
	At   int64  `json:"at"`
}

type challengeDetailView struct {
	Challenge challengeView        `json:"challenge"`
	Vault     []board.VaultItem    `json:"vault"`
	Facts     []factView           `json:"facts"`
	Signals   []signalView         `json:"signals"`
	DeadEnds  []deadView           `json:"dead_ends"`
	Attempts  []board.ProbeAttempt `json:"attempts"`
	Operators []operatorView       `json:"operators"`
	Room      []messageView        `json:"room"`
	Links     []any                `json:"links"`
	Artifacts []artifactView       `json:"artifacts"`
	Help      int                  `json:"help_open"`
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
	d := &challengeDetailView{
		Challenge: c.viewWithRange(ctx, *ch), Vault: []board.VaultItem{}, Facts: []factView{}, Signals: []signalView{},
		DeadEnds: []deadView{}, Attempts: []board.ProbeAttempt{}, Operators: []operatorView{}, Room: []messageView{},
		Links: []any{}, Artifacts: []artifactView{},
	}
	if vitems, err := c.board.ListVaultItems(ctx, "global", id, ch.TaskKind == board.TaskPentest, 32); err == nil {
		d.Vault = vitems
	}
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
		d.Signals = append(d.Signals, sv)
	}
	if attempts, err := c.board.ListProbeAttempts(ctx, id, 50); err == nil {
		d.Attempts = attempts
		for _, a := range attempts {
			d.DeadEnds = append(d.DeadEnds, deadView{
				ID: a.ID, Fingerprint: c.quiet(a.Action), Reason: c.quiet(a.Observed), Creator: a.OperatorID, At: a.CreatedAt,
			})
		}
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
		bv := operatorView{
			ID: run.ID, Role: run.Role, Tier: run.Tier, Mission: c.quiet(run.Mission), Claimed: run.Claimed,
			Outcome: run.Outcome, Turns: run.Turns, Started: run.StartedAt, Ended: run.EndedAt,
			Running: run.EndedAt == 0 || running[run.ID],
		}
		bv.Tokens, _ = c.board.OperatorTokenTotal(ctx, run.ID)
		looks, _ := c.board.OperatorLooksOf(ctx, run.ID)
		bv.Looks = []board.OperatorLook{}
		for _, l := range looks {
			l.Working, l.Reason = c.quiet(l.Working), c.quiet(l.Reason)
			bv.Looks = append(bv.Looks, l)
		}
		if carried, err := c.board.OperatorCarried(ctx, run.ID); err == nil && carried.Requests > 0 {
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
			Body: c.quiet(m.Body), ReplyTo: m.ReplyTo, ArtifactID: m.ArtifactID, At: m.CreatedAt,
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

func (c *Console) apiRooms(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	channels, err := c.board.Channels(ctx)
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
		out = append(out, room{Channel: channel, Lines: n})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Channel < out[j].Channel })
	writeJSON(w, out)
}

func (c *Console) apiHelp(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, []any{})
}
