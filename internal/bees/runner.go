package bees

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/llsforset/HiveStrike/internal/board"
	"github.com/llsforset/HiveStrike/internal/config"
	"github.com/llsforset/HiveStrike/internal/evolution"
	"github.com/llsforset/HiveStrike/internal/firewall"
	"github.com/llsforset/HiveStrike/internal/llm"
	"github.com/llsforset/HiveStrike/internal/mcp"
	"github.com/llsforset/HiveStrike/internal/observer"
	"github.com/llsforset/HiveStrike/internal/queen"
	"github.com/llsforset/HiveStrike/internal/rtk"
	"github.com/llsforset/HiveStrike/internal/runtime"
	"github.com/llsforset/HiveStrike/internal/validator"
)

type BeeOutput struct {
	Track      board.Track      `json:"track"`
	Difficulty board.Difficulty `json:"difficulty"`
	Facts      []struct {
		Kind       string   `json:"kind"`
		Title      string   `json:"title"`
		Summary    string   `json:"summary"`
		ArtifactID string   `json:"artifact_id"`
		BasedOn    []string `json:"based_on"`
	} `json:"facts"`
	Signals []struct {
		Kind       board.SignalKind `json:"kind"`
		Title      string           `json:"title"`
		Payload    map[string]any   `json:"payload"`
		Pheromone  float64          `json:"pheromone"`
		ArtifactID string           `json:"artifact_id"`
		BasedOn    []string         `json:"based_on"`
	} `json:"signals"`
	// A dead end is told as a method, how much of it was tried and why it
	// leads nowhere. A report that names it by a fingerprint and a reason, the
	// way it was written first, is still taken.
	DeadEnds []struct {
		Method      string   `json:"method"`
		Scope       string   `json:"scope"`
		Why         string   `json:"why"`
		Matches     []string `json:"matches"`
		Fingerprint string   `json:"fingerprint"`
		Reason      string   `json:"reason"`
		BasedOn     []string `json:"based_on"`
	} `json:"dead_ends"`
	Flags []struct {
		Flag       string `json:"flag"`
		ArtifactID string `json:"artifact_id"`
	} `json:"flags"`
}

func ApplyBeeOutput(ctx context.Context, b *board.Board, val *validator.Validator, ch board.Challenge, beeID, rawText string, now time.Time) (bool, error) {
	solved, _, _, _ := applyBeeOutput(ctx, b, val, ch, beeID, rawText, now, true, true, nil)
	return solved, nil
}

// applyBeeOutput is the one writer of bee results: classification, facts,
// signals and dead ends land on the board only through the contract JSON.
// The last result is how many rows the report put on the board.
//
// markSolved says whether an accepted flag of the report may write the
// challenge solved. A challenge with flags still to take must not be closed
// by one of them: the caller that knows the range passes false for it, and
// records the flag itself while the challenge stays open. The flag is
// submitted either way; what the caller decides is whether this ends the
// challenge.
func applyBeeOutput(ctx context.Context, b *board.Board, val *validator.Validator, ch board.Challenge, beeID, rawText string, now time.Time, recordDeadEnds, markSolved bool, logf func(format string, args ...any)) (solved bool, flag, artifactID string, written int) {
	jsonStr := extractJSON(rawText)
	if jsonStr == "" {
		return false, "", "", 0
	}
	var out BeeOutput
	if err := json.Unmarshal([]byte(jsonStr), &out); err != nil {
		return false, "", "", 0
	}
	track, diff := ch.Track, ch.Difficulty
	if out.Track != "" && ch.Track == board.TrackUnknown {
		track = out.Track
	}
	if out.Difficulty != "" && ch.Difficulty == board.DiffUnknown {
		diff = out.Difficulty
	}
	if track != ch.Track || diff != ch.Difficulty {
		_ = b.SetClassification(ctx, ch.ID, track, diff)
		written++
	}
	existingFacts := map[string]bool{}
	if curFacts, err := b.ListRecentFacts(ctx, ch.ID, 200); err == nil {
		for _, cf := range curFacts {
			existingFacts[strings.ToLower(strings.TrimSpace(cf.Kind+"|"+cf.Title))] = true
		}
	}
	for _, f := range out.Facts {
		if f.ArtifactID == "" {
			continue
		}
		fkey := strings.ToLower(strings.TrimSpace(f.Kind + "|" + clip(f.Title, 160)))
		if existingFacts[fkey] {
			continue
		}
		if id, err := b.AddFact(ctx, board.Fact{
			ChallengeID: ch.ID, Kind: f.Kind, Title: clip(f.Title, 160), Summary: clip(f.Summary, 600),
			EvidenceArtifactID: f.ArtifactID, CreatorBee: beeID, CreatedAt: now,
		}); err == nil {
			existingFacts[fkey] = true
			written++
			linkReport(ctx, b, logf, ch.ID, board.RecFact, id, f.BasedOn)
		}
	}
	existingSigs := map[string]bool{}
	if curSigs, err := b.ActiveSignals(ctx, ch.ID, now, 0); err == nil {
		for _, cs := range curSigs {
			existingSigs[strings.ToLower(strings.TrimSpace(string(cs.Kind)+"|"+cs.Title))] = true
		}
	}
	for _, s := range out.Signals {
		skey := strings.ToLower(strings.TrimSpace(string(s.Kind) + "|" + clip(s.Title, 200)))
		if existingSigs[skey] {
			continue
		}
		pJSON, _ := json.Marshal(s.Payload)
		w := s.Pheromone
		if w <= 0 {
			w = 2
		}
		if id, err := b.EmitSignal(ctx, board.Signal{
			ChallengeID: ch.ID, Kind: s.Kind, Title: clip(s.Title, 200), PayloadJSON: clip(string(pJSON), 2000),
			EvidenceArtifactID: s.ArtifactID, PheromoneBase: w, CreatorBee: beeID, CreatedAt: now,
		}); err == nil {
			existingSigs[skey] = true
			written++
			linkReport(ctx, b, logf, ch.ID, board.RecSignal, id, s.BasedOn)
		}
	}
	if recordDeadEnds {
		for _, d := range out.DeadEnds {
			var id string
			var err error
			switch {
			case strings.TrimSpace(d.Method) != "":
				// Told as a method: one method is on the board once, however
				// many bees report it and in whatever words.
				id, err = b.RecordDeadWay(ctx, board.DeadWay{
					ChallengeID: ch.ID, CreatorBee: beeID, Method: clip(d.Method, 300),
					Scope: clip(d.Scope, 600), Why: clip(d.Why, 600), Matches: d.Matches,
				})
			case strings.TrimSpace(d.Fingerprint) != "":
				id, err = b.RecordDeadEnd(ctx, board.DeadEnd{
					ChallengeID: ch.ID, Fingerprint: clip(d.Fingerprint, 160), Reason: clip(d.Reason, 400), CreatorBee: beeID, CreatedAt: now,
				})
			default:
				continue
			}
			if err == nil {
				written++
				linkReport(ctx, b, logf, ch.ID, board.RecDead, id, d.BasedOn)
			}
		}
	}
	if val == nil {
		// No validator is wired (a runner built without one): no flag of the
		// report can be checked, so none is sent. The bee is closed down as any
		// other, which it was not when this was a panic the bee recovered from.
		if len(out.Flags) > 0 && logf != nil {
			logf("[bee] %s reported %d flag(s) and no validator is wired; none is checked or sent", beeID, len(out.Flags))
		}
		return false, "", "", written
	}
	var firstFlag, firstProven string
	for _, fl := range out.Flags {
		ok, proven, _, err := val.VerifyAndSubmitArtifact(ctx, ch.ID, fl.Flag, fl.ArtifactID)
		if err == nil && ok {
			if firstFlag == "" {
				firstFlag, firstProven = fl.Flag, proven
			}
			if !markSolved {
				// Multi-flag challenge: keep looping to submit any other flags
				// in the same output instead of dropping them on the first hit.
				continue
			}
			// Column-level write, never a whole-row upsert of the stale copy.
			_ = b.MarkSolved(ctx, ch.ID, fl.Flag)
			return true, fl.Flag, proven, written
		}
	}
	if firstFlag != "" {
		return false, firstFlag, firstProven, written
	}
	return false, "", "", written
}

// linkReport joins a record the bee just wrote to the records the bee says it
// grew out of. The bee writes the ids; the board refuses an id that is not a
// record of this challenge, and the rest of the report is kept either way.
func linkReport(ctx context.Context, b *board.Board, logf func(string, ...any), challengeID, kind, id string, basedOn []string) {
	refs, unknown := splitRecordRefs(basedOn)
	if id == "" || len(refs) == 0 && len(unknown) == 0 {
		return
	}
	dropped, _ := b.AddLinkRefs(ctx, challengeID, kind, id, refs)
	if missed := missedRefs(dropped, unknown); missed != "" && logf != nil {
		logf("[bee] report of %s names records that are not on challenge %s: %s", id, challengeID, missed)
	}
}

// emptyBeePause is the wait before the next bee on a challenge whose last bee
// ended almost at once without putting anything on the board. Each further
// such bee in a row doubles it, up to four times.
var emptyBeePause = 15 * time.Second

type emptyBee struct {
	count int
	until time.Time
}

// noteBeeEnd remembers whether the bee that just ended on a challenge left
// nothing behind and hardly ran. Without this a model that answers at once
// with an empty report is relaunched on every tick, and spends tokens for
// nothing. A bee that reported something, solved, or used its time clears it.
func (sr *SwarmRunner) noteBeeEnd(challengeID string, empty bool, waited time.Duration) {
	sr.mu.Lock()
	defer sr.mu.Unlock()
	if !empty {
		delete(sr.emptyEnds, challengeID)
		return
	}
	e := sr.emptyEnds[challengeID]
	e.count++
	shift := e.count - 1
	if shift > 3 {
		shift = 3
	}
	e.until = time.Now().Add(waited << shift)
	sr.emptyEnds[challengeID] = e
	sr.logf("[swarm] chal=%s: bee %d in a row ended almost at once with an empty report; the next one waits %s",
		challengeID, e.count, waited<<shift)
}

// holdingAfterEmptyBee reports whether a challenge is inside that wait.
func (sr *SwarmRunner) holdingAfterEmptyBee(challengeID string) bool {
	sr.mu.Lock()
	defer sr.mu.Unlock()
	e, ok := sr.emptyEnds[challengeID]
	return ok && time.Now().Before(e.until)
}

// RunnerStats is the bee side of a run report.
type RunnerStats struct {
	Launched            map[string]int // by role
	LaunchedByChallenge map[string]int
	Done                int
	Panics              int
	Active              int
}

type SwarmRunner struct {
	board      *board.Board
	router     *llm.Router
	filter     *rtk.Filter
	observer   *observer.Observer
	validator  *validator.Validator
	extraTools []runtime.Tool
	mcp        *mcp.Manager
	workRoot   string
	proxyURL   string
	socksURL   string
	scope      *firewall.Scope
	features   config.Features
	maxBees    int
	autoSubmit bool
	// startsTargets says the range starts the targets of its challenges, as
	// opposed to listing their addresses: a challenge has no target until
	// its target is running. See SetStartsTargets.
	startsTargets bool
	// budgetScale is how many times the base time of its role a bee may
	// spend. Zero means the default; see SetBudgetScale.
	budgetScale float64
	// historyRoom is how much history one request of a bee carries. Zero
	// means the engine's default; see SetHistoryRoom.
	historyRoom int
	// noFlags says the range takes no flag, as in a penetration test. The
	// bee is then not offered submit_flag, told in its prompt that there is
	// none, and a flag of its report is not sent.
	noFlags bool
	// maxNotes is how many findings and notes a bee may post in one run; 0 is
	// the default.
	maxNotes int
	logf     func(format string, args ...any)

	// flagsOutstanding says, for a challenge, whether it still holds flags
	// that were not captured. Nil means the range has one flag per
	// challenge: the first accepted flag ends it, as it always did. A range
	// with several flags answers true until the range says the challenge is
	// complete, and the challenge stays open for as long.
	flagsOutstanding func(challengeID string) bool

	// solveMu serializes the finish of a challenge; finalized remembers which
	// ones already had their closing steps, since the board row itself may be
	// marked solved by ApplyBeeOutput first. acceptedFlags tracks distinct
	// flags accepted per challenge so multi-flag budget bonuses are awarded
	// once per unique flag rather than on duplicate submissions.
	solveMu       sync.Mutex
	finalized     map[string]bool
	acceptedFlags map[string]map[string]bool
	// flagProgress reports (accepted, total) for a challenge when known.
	flagProgressFn func(challengeID string) (accepted, total int)
	// multiFlagBonusFn computes queue-aware budget headroom when a distinct
	// intermediate flag is captured on a multi-flag challenge.
	multiFlagBonusFn func(ctx context.Context, ch board.Challenge) time.Duration

	// wg tracks every launched bee so a shutdown can wait for the last writes.
	wg sync.WaitGroup

	emptyEnds map[string]emptyBee
	// unstarted holds the challenges whose bee was refused because their
	// target is not running, and whose refusal was written to the log. It is
	// written once per challenge, and again after a bee of it was sent: a
	// refusal repeated on every tick of an hour hides the one line that says
	// why.
	unstarted map[string]bool

	mu sync.Mutex
	// launchedOf is how many bees of the plan in force were sent on a
	// challenge, by challenge id, and the id of that plan. A line of a plan
	// is sent as often as its count says and never again: bees that ended
	// do not open their lines a second time. The queen writes a new plan
	// when it is time to send more.
	launchedOf     map[string]planProgress
	cancels        map[string]context.CancelFunc
	contexts       map[string]context.Context
	sessions       map[string]map[string]*runtime.Session
	sessionSignals map[string]map[string]string
	sliceRemaining map[string]time.Duration
	lastEndpoints  map[string]string
	running        map[string]int
	scouts         map[string]int
	bg             map[string]*runtime.BackgroundRegistry
	calls          map[string]*beeCalls
	launched       map[string]int
	perChallenge   map[string]int
	done           int
	panics         int

	// named counts every bee the runner has given a name to: it is the number
	// at the end of each name.
	named atomic.Int64

	// lanes coordinates per-challenge exclusive (lane, scope_key) leases,
	// semantic read-only command deduplication, heavy-tool concurrency caps,
	// destructive-action locks, and per-challenge proxy tokens.
	lanes *laneCoordinator

	// globalMu gates cross-challenge HQ Broadcast posts from operators to
	// avoid burst noise when multiple peers post notes simultaneously.
	globalMu     sync.Mutex
	globalLastAt map[string]time.Time
}

func NewSwarmRunner(b *board.Board, router *llm.Router, filter *rtk.Filter, obs *observer.Observer, val *validator.Validator, extraTools []runtime.Tool, mcpMgr *mcp.Manager, scope *firewall.Scope, workRoot, proxyURL, socksURL string, maxBees int) *SwarmRunner {
	if maxBees <= 0 {
		maxBees = 3
	}
	sr := &SwarmRunner{
		board: b, router: router, filter: filter, observer: obs, validator: val,
		extraTools: extraTools, mcp: mcpMgr, scope: scope, features: config.DefaultFeatures(), autoSubmit: true,
		workRoot: workRoot, proxyURL: proxyURL, socksURL: socksURL, maxBees: maxBees,
		logf:           log.Printf,
		cancels:        make(map[string]context.CancelFunc),
		contexts:       make(map[string]context.Context),
		sessions:       make(map[string]map[string]*runtime.Session),
		sliceRemaining: make(map[string]time.Duration),
		lastEndpoints:  make(map[string]string),
		running:        make(map[string]int),
		scouts:         make(map[string]int),
		bg:             make(map[string]*runtime.BackgroundRegistry),
		calls:          make(map[string]*beeCalls),
		launched:       make(map[string]int),
		perChallenge:   make(map[string]int),
		finalized:      make(map[string]bool),
		acceptedFlags:  make(map[string]map[string]bool),
		emptyEnds:      make(map[string]emptyBee),
		unstarted:      make(map[string]bool),
		launchedOf:     make(map[string]planProgress),
		lanes:          newLaneCoordinator(),
		globalLastAt:   make(map[string]time.Time),
	}
	if b != nil {
		if seq := b.MaxBeeRunSeq(context.Background()); seq > 0 {
			sr.named.Store(seq)
		}
	}
	return sr
}

// DedupHits returns the total number of semantic read-only bash cache hits
// recorded across all challenges during this runner's lifetime.
func (sr *SwarmRunner) DedupHits() int64 {
	if sr == nil || sr.lanes == nil {
		return 0
	}
	return sr.lanes.DedupHits()
}

func (sr *SwarmRunner) SetFeatures(f config.Features) { sr.features = f }

// Features is what the swarm runs with, as it was told.
func (sr *SwarmRunner) Features() config.Features { return sr.features }

// SetMaxNotes says how many findings and notes a bee may post in the rooms in
// one run. A help request, an answer and a rebuttal are not counted.
func (sr *SwarmRunner) SetMaxNotes(n int) { sr.maxNotes = n }

// SetLogf redirects the bee life cycle lines.
func (sr *SwarmRunner) SetLogf(fn func(format string, args ...any)) {
	if fn != nil {
		sr.logf = fn
	}
}

// SetAutoSubmit turns the capture path on or off. When it is off, only the
// model's own submit_flag call and its final JSON send anything to the platform.
func (sr *SwarmRunner) SetAutoSubmit(on bool) { sr.autoSubmit = on }

// SetStartsTargets says the range starts the targets of its challenges, as
// opposed to listing their addresses. From then on no bee is sent at a
// challenge whose target is not running: such a bee is told no target and
// looks for one where there is none. The target of a challenge is running
// when the scope holds its address (firewall.Scope.SetChallengeHosts). The
// switch is set while the swarm is wired, before any bee leaves.
func (sr *SwarmRunner) SetStartsTargets(on bool) { sr.startsTargets = on }

// SetBudgetScale says how many times the base time of its role a bee may
// spend: 2 gives a bee twice the time, 0.5 half of it. Left unsaid, or given
// nothing, a bee spends the default scale, which DefaultBudgetScale names.
// It is read when a bee is sent, so bees already at work keep the budget
// they were sent with.
func (sr *SwarmRunner) SetBudgetScale(scale float64) { sr.budgetScale = scale }

// SetHistoryRoom says how much history one request of a bee carries at most,
// in tokens as the engine estimates them. Left unsaid, or given nothing, a
// bee has runtime.HistoryRoom. It is read when a bee is sent.
func (sr *SwarmRunner) SetHistoryRoom(room int) { sr.historyRoom = room }

// HistoryRoom is the room a bee's request has: the one the swarm was told,
// or the engine's default.
func (sr *SwarmRunner) HistoryRoom() int {
	if sr.historyRoom > 0 {
		return sr.historyRoom
	}
	return runtime.HistoryRoom
}

// BudgetScale is the scale the swarm was told, or the default.
func (sr *SwarmRunner) BudgetScale() float64 { return BudgetScale(sr.budgetScale) }

// targetRunning says whether the target of a challenge may be reached now:
// the scope holds one of its addresses. A range that starts no targets is
// never asked, and a swarm without a scope is one in a test: both answer yes.
func (sr *SwarmRunner) targetRunning(challengeID string) bool {
	if sr.scope == nil {
		return true
	}
	return len(sr.scope.ChallengeHosts(challengeID)) > 0
}

// SetNoFlags says whether the range takes no flag, as in a penetration test.
// The capture path is switched off with it: nothing is sent anywhere. The
// switch is set while the swarm is wired, before any bee leaves.
func (sr *SwarmRunner) SetNoFlags(on bool) {
	sr.noFlags = on
	if on {
		sr.autoSubmit = false
	}
}

// TakesFlags says whether the range the swarm works on takes flags. The page
// and the report say so, so that an operator sees why nothing is submitted.
func (sr *SwarmRunner) TakesFlags() bool { return !sr.noFlags }

// CapturePath reports whether the capture path is on. The page and the report
// say so, so that an operator sees why a flag that was seen was not sent.
func (sr *SwarmRunner) CapturePath() bool { return sr.autoSubmit }

// flagsSeenIn is the capture path: flags that a tool's output seems to hold
// are sent at once, each through the verbatim gate. It does nothing while
// the path is off. A submission uses a context of its own, so it outlives the
// bee whose tool wrote the output.
func (sr *SwarmRunner) flagsSeenIn(flags []string, artID string, ch board.Challenge, beeID string, sess *runtime.Session) {
	if !sr.autoSubmit {
		return
	}
	for _, fl := range flags {
		submitCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		ok, proven, reason, err := sr.validator.VerifyAndSubmitArtifact(submitCtx, ch.ID, fl, artID)
		cancel()
		if err != nil {
			sr.logf("[flag] submit error chal=%s bee=%s err=%v", ch.ID, beeID, err)
			continue
		}
		if ok {
			sr.markSolved(ch, beeID, fl, proven, stepsOf(sess, 12))
			if sr.flagsOutstanding != nil && sr.flagsOutstanding(ch.ID) {
				continue
			}
			return
		}
		sr.logf("[flag] refused chal=%s bee=%s flag=%q reason=%q", ch.ID, beeID, clip(fl, 160), clip(reason, 120))
	}
}

func (sr *SwarmRunner) Stats() RunnerStats {
	sr.mu.Lock()
	defer sr.mu.Unlock()
	launched := make(map[string]int, len(sr.launched))
	for k, v := range sr.launched {
		launched[k] = v
	}
	byChallenge := make(map[string]int, len(sr.perChallenge))
	for k, v := range sr.perChallenge {
		byChallenge[k] = v
	}
	active := 0
	for _, n := range sr.running {
		active += n
	}
	return RunnerStats{Launched: launched, LaunchedByChallenge: byChallenge, Done: sr.done, Panics: sr.panics, Active: active}
}

// WaitIdle blocks until every launched bee has returned. A bee that is
// cancelled returns without a Conclude turn, so this is short.
func (sr *SwarmRunner) WaitIdle(ctx context.Context) error {
	idle := make(chan struct{})
	go func() {
		sr.wg.Wait()
		close(idle)
	}()
	select {
	case <-idle:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// CancelAll stops every running bee. It is how a shutdown reaches challenges
// that have no row on the board any more.
func (sr *SwarmRunner) CancelAll() {
	sr.mu.Lock()
	cancels := make([]context.CancelFunc, 0, len(sr.cancels))
	for _, cancel := range sr.cancels {
		cancels = append(cancels, cancel)
	}
	sr.cancels = make(map[string]context.CancelFunc)
	sr.contexts = make(map[string]context.Context)
	sr.mu.Unlock()
	for _, cancel := range cancels {
		cancel()
	}
}

// goRun launches a bee so WaitIdle can account for it.
func (sr *SwarmRunner) goRun(fn func()) {
	sr.wg.Add(1)
	go func() {
		defer sr.wg.Done()
		fn()
	}()
}

func (sr *SwarmRunner) RunningBees(challengeID string) int {
	sr.mu.Lock()
	defer sr.mu.Unlock()
	return sr.running[challengeID]
}

func (sr *SwarmRunner) ActiveScoutCount() int {
	sr.mu.Lock()
	defer sr.mu.Unlock()
	n := 0
	for _, c := range sr.scouts {
		n += c
	}
	return n
}

func (sr *SwarmRunner) ActiveSolveChallenges() int {
	sr.mu.Lock()
	defer sr.mu.Unlock()
	cnt := 0
	for id, n := range sr.running {
		if n-sr.scouts[id] > 0 {
			cnt++
		}
	}
	return cnt
}

func (sr *SwarmRunner) CancelChallenge(challengeID string) {
	sr.mu.Lock()
	cancel, ok := sr.cancels[challengeID]
	delete(sr.cancels, challengeID)
	delete(sr.contexts, challengeID)
	delete(sr.sessions, challengeID)
	delete(sr.sliceRemaining, challengeID)
	reg := sr.bg[challengeID]
	delete(sr.bg, challengeID)
	sr.mu.Unlock()
	if reg != nil {
		reg.KillAll()
	}
	if sr.mcp != nil {
		sr.mcp.CloseChallenge(challengeID)
	}
	if ok {
		cancel()
	}
	if sr.workRoot != "" {
		dir := filepath.Join(sr.workRoot, safeDirName(challengeID))
		if killed := runtime.KillWorkspaceProcesses(dir); killed > 0 {
			sr.logf("[runtime] killed %d lingering workspace process(es) for %s", killed, challengeID)
		}
	}
}

// WindDownChallenge gracefully ends active tool execution for a challenge
// being parked: background processes are stopped immediately, every running
// bee receives SoftStop() so it enters its ConcludeBudget phase and saves
// facts/signals/flags to the blackboard, and the detached challenge context is
// hard-cancelled after LongestConclude + 15s as a safety net. A subsequent
// unfreeze gets a brand-new challenge context and background registry.
func (sr *SwarmRunner) WindDownChallenge(challengeID string) {
	sr.mu.Lock()
	cancel, ok := sr.cancels[challengeID]
	delete(sr.cancels, challengeID)
	delete(sr.contexts, challengeID)
	delete(sr.sliceRemaining, challengeID)
	reg := sr.bg[challengeID]
	delete(sr.bg, challengeID)
	var active []*runtime.Session
	for _, s := range sr.sessions[challengeID] {
		if s != nil {
			active = append(active, s)
		}
	}
	delete(sr.sessions, challengeID)
	sr.mu.Unlock()
	if reg != nil {
		reg.KillAll()
	}
	if len(active) == 0 {
		if ok {
			cancel()
		}
		return
	}
	for _, s := range active {
		s.SoftStop()
	}
	if ok {
		grace := sr.concludeGrace()
		time.AfterFunc(grace, cancel)
	}
}

func (sr *SwarmRunner) concludeGrace() time.Duration {
	maxC := MinConcludeBudget
	for role := range RoleRegistry {
		if c := BudgetFor(role, sr.budgetScale).ConcludeBudget; c > maxC {
			maxC = c
		}
	}
	return maxC + 15*time.Second
}

// UnfinalizeChallenge clears the local finalized flag for a challenge when the
// platform reports it is still incomplete (e.g. after reconciling a stale solve).
func (sr *SwarmRunner) UnfinalizeChallenge(challengeID string) {
	sr.solveMu.Lock()
	delete(sr.finalized, challengeID)
	sr.solveMu.Unlock()
}

// Redispatch is the operator's word to a challenge: the bees on it are
// stopped, and the queen decides on it again at its next tick. The wait after
// an empty report is lifted with them, because the operator asked for a bee and
// not for the wait. It returns how many bees were stopped.
func (sr *SwarmRunner) Redispatch(challengeID string) int {
	sr.mu.Lock()
	cancel, ok := sr.cancels[challengeID]
	delete(sr.cancels, challengeID)
	delete(sr.contexts, challengeID)
	delete(sr.sessions, challengeID)
	delete(sr.sliceRemaining, challengeID)
	delete(sr.emptyEnds, challengeID)
	reg := sr.bg[challengeID]
	delete(sr.bg, challengeID)
	stopped := sr.running[challengeID]
	sr.mu.Unlock()
	if reg != nil {
		reg.KillAll()
	}
	if sr.mcp != nil {
		sr.mcp.CloseChallenge(challengeID)
	}
	if ok {
		cancel()
	}
	if sr.workRoot != "" {
		dir := filepath.Join(sr.workRoot, safeDirName(challengeID))
		if killed := runtime.KillWorkspaceProcesses(dir); killed > 0 {
			sr.logf("[runtime] killed %d lingering workspace process(es) for %s", killed, challengeID)
		}
	}
	return stopped
}

func (sr *SwarmRunner) challengeCtx(ctx context.Context, id string) context.Context {
	sr.mu.Lock()
	defer sr.mu.Unlock()
	if existing, ok := sr.contexts[id]; ok {
		return existing
	}
	chalCtx, cancel := context.WithCancel(ctx)
	sr.cancels[id] = cancel
	sr.contexts[id] = chalCtx
	return chalCtx
}

// workDirFor is the challenge's working directory. Every bee on the challenge
// shares it, so a download, an exploit or the scout's wordlist is there for the
// next bee instead of being fetched again.
func (sr *SwarmRunner) workDirFor(chID string) string {
	dir := filepath.Join(sr.workRoot, safeDirName(chID))
	_ = os.MkdirAll(dir, 0o755)
	runtime.OwnDir(dir)
	return dir
}

func (sr *SwarmRunner) artifactDir() string {
	artifactDir := filepath.Dir(sr.workRoot)
	if artifactDir == "." || artifactDir == sr.workRoot {
		artifactDir = filepath.Join(sr.workRoot, "artifacts")
	} else {
		artifactDir = filepath.Join(artifactDir, "artifacts")
	}
	return artifactDir
}

func (sr *SwarmRunner) bgRegistry(chalCtx context.Context, chID, workDir string, filter *rtk.Filter, onFlags runtime.FlagsFunc) *runtime.BackgroundRegistry {
	sr.mu.Lock()
	if reg, ok := sr.bg[chID]; ok {
		sr.mu.Unlock()
		return reg
	}
	sr.mu.Unlock()
	proxyURL := sr.proxyURL
	if sr.lanes != nil {
		proxyURL = sr.lanes.ProxyURLFor(sr.scope, sr.proxyURL, chID)
	}
	reg := runtime.NewBackgroundRegistry(chalCtx, chID, workDir, proxyURL, sr.socksURL, sr.scope, filter, onFlags)
	sr.mu.Lock()
	if existing, ok := sr.bg[chID]; ok {
		reg = existing
	} else {
		sr.bg[chID] = reg
	}
	sr.mu.Unlock()
	return reg
}

func pickDistinctFamilies(profs []config.ModelProfile) (config.ModelProfile, config.ModelProfile, bool) {
	if len(profs) == 0 {
		return config.ModelProfile{}, config.ModelProfile{}, false
	}
	a := profs[0]
	for _, p := range profs[1:] {
		if p.Family != "" && p.Family != a.Family {
			return a, p, true
		}
	}
	if len(profs) > 1 {
		return a, profs[1], true
	}
	return a, config.ModelProfile{}, false
}

func (sr *SwarmRunner) claimNext(ctx context.Context, ch board.Challenge, angle, beeID string, ttl time.Duration) (board.RankedSignal, bool) {
	sigs, err := sr.leadsInClaimOrder(ctx, ch.ID)
	if err != nil {
		return board.RankedSignal{}, false
	}
	for _, s := range sigs {
		ok, err := sr.board.ClaimSignalLease(ctx, s.ID, beeID, angle, ttl, time.Now())
		if err == nil && ok {
			return s, true
		}
	}
	return board.RankedSignal{}, false
}

func (sr *SwarmRunner) SpawnForStage(ctx context.Context, ch board.Challenge, dec queen.StageDecision) error {
	if sr.startsTargets && !sr.targetRunning(ch.ID) {
		// The last fence behind the queen's gate: no bee is sent at a
		// challenge whose target is not running. Whoever asks, the bee would
		// be told no target. The challenge is asked about again on the next
		// tick, and loses nothing by waiting.
		//
		// The queen's gate is what starts the target, before a bee is asked
		// for. When nothing starts it, no bee ever leaves: the refusal is
		// written once, and says where to look.
		sr.mu.Lock()
		said := sr.unstarted[ch.ID]
		sr.unstarted[ch.ID] = true
		sr.mu.Unlock()
		if !said {
			sr.logf("[bee] not sent chal=%s: %s has no target to work on, its target is not running. Nothing is sent at it until the target is started, which the queen asks for before every bee (the spawn gate)", ch.ID, ch.ID)
		}
		return nil
	}
	sr.mu.Lock()
	delete(sr.unstarted, ch.ID)
	sr.mu.Unlock()
	running := sr.RunningBees(ch.ID)
	if running == 0 && sr.holdingAfterEmptyBee(ch.ID) {
		return nil
	}
	capBees := sr.maxBees
	if dec.MaxOperators > 0 && dec.MaxOperators < capBees {
		capBees = dec.MaxOperators
	}
	switch dec.Action {
	case queen.ActionScout, queen.ActionBlitz:
		if running > 0 {
			return nil
		}
	default:
		if running >= capBees {
			return nil
		}
	}
	chalCtx := sr.challengeCtx(ctx, ch.ID)
	if dec.Action != queen.ActionScout && dec.Remaining > 0 {
		minRem := 4 * time.Minute
		if roleMin := BudgetFor(RoleBlitz, sr.budgetScale).RunBudget / 3; roleMin > 0 && roleMin < minRem {
			minRem = roleMin
		}
		if running > 0 && dec.Remaining < minRem {
			return nil
		}
		sr.mu.Lock()
		if sr.sliceRemaining == nil {
			sr.sliceRemaining = make(map[string]time.Duration)
		}
		sr.sliceRemaining[ch.ID] = dec.Remaining
		sr.mu.Unlock()
	}
	switch dec.Action {
	case queen.ActionScout:
		// The mission says how long the scout has, so that it spends the time
		// it was given and does not hurry at the end of what a scout had at
		// a scale of one.
		scoutFor := BudgetFor(RoleScout, sr.budgetScale).RunBudget.Round(time.Minute)
		if scoutFor < time.Minute {
			scoutFor = time.Minute
		}
		// The scout is counted before it leaves, in this goroutine: a second
		// request that comes before the bee's own goroutine has started (the
		// queen ticks once a second) finds a bee at work on the challenge and
		// sends none. Counted in the goroutine, a challenge had two scouts.
		sr.countBee(ch.ID, RoleScout)
		sr.goRun(func() {
			sr.runBee(chalCtx, ch, RoleScout, dec.Tier, "", "primary", "",
				fmt.Sprintf("Perform a %s recon, classify track and difficulty, and emit leads.", scoutFor))
		})
	case queen.ActionBlitz:
		// Counted before it leaves, as the scout is.
		sr.countBee(ch.ID, RoleBlitz)
		sr.goRun(func() {
			mission := "Bootstrap fast-path: solve directly and capture the flag."
			if sr.noFlags {
				mission = "Bootstrap fast-path: reach the goals of the target directly, as its Description names them."
			}
			sr.runBee(chalCtx, ch, RoleBlitz, dec.Tier, "", "primary", "", mission)
		})
	default:
		// A swarm stage follows the plan in force for this challenge: the one
		// the queen handed over with this decision, or else the latest one
		// stored for it.
		plan := dec.Plan
		if plan == nil {
			plan = sr.LatestPlan(ch.ID)
		}
		if plan == nil || len(plan.Roles) == 0 {
			// Never planned: the old rules, by signals and roles alone.
			sr.launchUnplanned(chalCtx, ch, dec, running)
			return nil
		}
		// A dual stage is the flagship escalation: the bees of the plan are
		// spread over two model families, so two bees do not share a blind
		// spot.
		sr.launchPlan(chalCtx, ch, dec, plan, running, dec.Action == queen.ActionDualHetero)
	}
	return nil
}

// launchPlan sends the bees of a plan that were not sent yet, up to the limit
// of the challenge. The lines are taken in order and each one as often as its
// count says. What was sent is counted per plan, so a bee that ended does not
// make its line free again: the rest of the plan goes out, and nothing more
// until the queen writes the next plan.
func (sr *SwarmRunner) launchPlan(ctx context.Context, ch board.Challenge, dec queen.StageDecision, plan *queen.PlanWithRoles, running int, twoFamilies bool) {
	total := 0
	for _, line := range plan.Roles {
		total += line.Count
	}
	// What is about to be sent is counted before any bee leaves, so two ticks
	// in a row cannot both send the same line.
	sr.mu.Lock()
	// A new plan starts from its first line; the plan in force goes on from
	// where it stopped being sent.
	progress := sr.launchedOf[ch.ID]
	if progress.planID != plan.Plan.ID {
		progress = planProgress{planID: plan.Plan.ID}
	}
	capBees := sr.maxBees
	if dec.MaxOperators > 0 && dec.MaxOperators < capBees {
		capBees = dec.MaxOperators
	}
	now := total - progress.sent
	if room := capBees - running; now > room {
		now = room
	}
	if now <= 0 {
		sr.mu.Unlock()
		return
	}
	sr.launchedOf[ch.ID] = planProgress{planID: plan.Plan.ID, sent: progress.sent + now}
	sr.mu.Unlock()

	var a, b string
	if twoFamilies {
		if pa, pb, ok := pickDistinctFamilies(sr.router.ProfilesByTier(dec.Tier)); ok {
			a, b = pa.ID, pb.ID
		} else if ps := sr.router.ProfilesByTier(dec.Tier); len(ps) > 0 {
			a = ps[0].ID
		}
	}
	// The bees of this tick go on from where the plan stopped being sent: the
	// lines that were already sent are walked over, not sent again.
	n, left, skip := progress.sent, now, progress.sent
	for _, line := range plan.Roles {
		for i := 0; i < line.Count && left > 0; i++ {
			if skip > 0 {
				skip--
				continue
			}
			// The angle names the lease of the bee and is part of its id, so
			// it is short and different for every bee of the plan.
			angle := fmt.Sprintf("plan%d", n)
			profile := ""
			if twoFamilies {
				profile = a
				if n%2 == 1 {
					profile = b
				}
			}
			n++
			left--
			lineCopy := line
			roleCopy := BeeRole(lineCopy.Role)
			profileCopy := profile
			angleCopy := angle
			laneOwner := fmt.Sprintf("%s:%s:%s", plan.Plan.ID, angleCopy, roleCopy)
			if lineCopy.Lane != "" && sr.lanes != nil && !sr.lanes.AcquireLane(ch.ID, lineCopy.Lane, lineCopy.ScopeKey, laneOwner) {
				sr.logf("[bee] skip duplicate occupied lane chal=%s lane=%s scope=%s", ch.ID, lineCopy.Lane, lineCopy.ScopeKey)
				continue
			}
			// Count synchronously before spawning the goroutine so
			// ActiveSolveChallenges() reflects this launch on the same tick.
			sr.countBee(ch.ID, roleCopy)
			sr.goRun(func() {
				if lineCopy.Lane != "" && sr.lanes != nil {
					defer sr.lanes.ReleaseLane(ch.ID, lineCopy.Lane, lineCopy.ScopeKey, laneOwner)
				}
				sr.runBee(ctx, ch, roleCopy, dec.Tier, profileCopy, angleCopy, lineCopy.Signal, planGoal(lineCopy))
			})
		}
	}
}

// planProgress is how far a plan was sent on one challenge.
type planProgress struct {
	planID string
	sent   int
}

// planGoal is what the plan asks of one bee: the goal it was sent for, kept
// apart from the signal it ends up holding.
func planGoal(line board.PlanRole) string {
	goal := line.Goal
	if goal == "" {
		goal = line.Focus
	}
	lanePrefix := ""
	if line.Lane != "" {
		if line.ScopeKey != "" {
			lanePrefix = fmt.Sprintf("[LANE: %s | SCOPE: %s] Stay strictly inside this lane/scope and do not duplicate sibling lanes; share discovered creds/cookies/endpoints in chat with @<lane>. ", line.Lane, line.ScopeKey)
		} else {
			lanePrefix = fmt.Sprintf("[LANE: %s] Stay strictly inside this lane and do not duplicate sibling lanes; share discovered creds/cookies/endpoints in chat with @<lane>. ", line.Lane)
		}
	}
	if line.Signal != "" && goal != "" {
		return fmt.Sprintf("%sThe Commander's plan for this challenge sends you at this signal: %s", lanePrefix, goal)
	}
	if goal != "" {
		return lanePrefix + "The Commander's plan for this challenge asks this of you: " + goal
	}
	return strings.TrimSpace(lanePrefix)
}

// launchUnplanned is how a swarm stage was launched before there were plans:
// one bee that picks its role from the signal it claims.
func (sr *SwarmRunner) launchUnplanned(ctx context.Context, ch board.Challenge, dec queen.StageDecision, running int) {
	capBees := sr.maxBees
	if dec.MaxOperators > 0 && dec.MaxOperators < capBees {
		capBees = dec.MaxOperators
	}
	if dec.Action == queen.ActionDualHetero {
		sigs, _ := sr.board.ActiveSignals(ctx, ch.ID, time.Now(), 0.05)
		role := RoleExploit
		if len(sigs) > 0 {
			role = SelectRoleForSignal(ch, sigs[0].Signal)
		} else {
			role = SelectRoleForSignal(ch, board.Signal{})
		}
		a, b, okB := pickDistinctFamilies(sr.router.ProfilesByTier(dec.Tier))
		sr.countBee(ch.ID, role)
		sr.goRun(func() {
			sr.runBee(ctx, ch, role, dec.Tier, a.ID, "angle_a", "", "Orthogonal angle A. Do not repeat DEAD_ENDS.")
		})
		if okB && running+1 < capBees {
			second := ""
			if len(sigs) > 1 {
				second = sigs[1].ID
			}
			sr.countBee(ch.ID, role)
			sr.goRun(func() {
				sr.runBee(ctx, ch, role, dec.Tier, b.ID, "angle_b", second, "Orthogonal angle B from a different model family.")
			})
		}
		return
	}
	sr.countBee(ch.ID, "")
	sr.goRun(func() { sr.runBee(ctx, ch, "", dec.Tier, "", "primary", "", "") })
}

// LatestPlan is the plan in force for one challenge, nil when it was never
// planned.
func (sr *SwarmRunner) LatestPlan(challengeID string) *queen.PlanWithRoles {
	p, roles, err := sr.board.LatestPlan(context.Background(), challengeID)
	if err != nil || p == nil {
		return nil
	}
	return &queen.PlanWithRoles{Plan: *p, Roles: roles}
}

// SetFlagsOutstanding tells the runner which challenges still hold flags
// that were not captured. Nil, the default, means every challenge has one
// flag: the first accepted flag ends it, as it always did.
func (sr *SwarmRunner) SetFlagsOutstanding(fn func(challengeID string) bool) {
	sr.flagsOutstanding = fn
}

// SetFlagProgress tells the runner how many flags a challenge has accepted and
// holds in total so multi-flag bees know to push past already-captured flags.
func (sr *SwarmRunner) SetFlagProgress(fn func(challengeID string) (accepted, total int)) {
	sr.flagProgressFn = fn
}

// SetMultiFlagBonus installs a queue-aware callback deciding how much active
// budget bonus an intermediate flag capture grants.
func (sr *SwarmRunner) SetMultiFlagBonus(fn func(ctx context.Context, ch board.Challenge) time.Duration) {
	sr.multiFlagBonusFn = fn
}

// markSolved is called when a flag of a challenge was accepted, whichever path
// found it: an automatic capture, the submit_flag tool, or the final JSON. It
// is the single place a challenge becomes solved. When the range says the
// challenge still holds flags that were not captured, the flag is recorded as
// loot and nothing else moves: the challenge stays open and its bees go on
// until the range says it is complete.
func (sr *SwarmRunner) markSolved(ch board.Challenge, beeID, flag, artifactID, steps string) {
	sr.solveMu.Lock()
	defer sr.solveMu.Unlock()
	ctx := context.Background()
	if sr.finalized[ch.ID] {
		return
	}
	if fn := sr.flagsOutstanding; fn != nil && fn(ch.ID) {
		// Another flag of this challenge was taken. The challenge stays open,
		// and each distinct new flag earns extra budget so an advancing
		// multi-flag chain is not parked while it is still producing flags.
		seen := sr.acceptedFlags[ch.ID]
		if seen == nil {
			seen = map[string]bool{}
			sr.acceptedFlags[ch.ID] = seen
		}
		var lastResp string
		if sr.board != nil && flag != "" {
			_ = sr.board.DB().QueryRowContext(ctx, `SELECT last_response FROM flag_ledger WHERE challenge_id=? AND flag_value=?`, ch.ID, flag).Scan(&lastResp)
		}
		isNew := flag != "" && !seen[flag] && !strings.EqualFold(strings.TrimSpace(lastResp), "duplicate")
		if isNew {
			seen[flag] = true
			grant := 15 * time.Minute
			if sr.multiFlagBonusFn != nil {
				grant = sr.multiFlagBonusFn(ctx, ch)
			}
			if grant > 0 {
				_ = sr.board.AddBudgetBonus(ctx, ch.ID, int64(grant.Seconds()))
			}
			if artifactID != "" {
				_, _ = sr.board.AddFact(ctx, board.Fact{
					ChallengeID: ch.ID, Kind: "loot", Title: "flag captured",
					Summary:            "steps: " + steps + " (the challenge holds more flags; advance to the next stage/host)",
					EvidenceArtifactID: artifactID, CreatorBee: beeID,
				})
			}
			sr.logf("[flag] accepted chal=%s bee=%s (new flag; more flags outstanding; +%s budget)", ch.ID, beeID, grant)
		} else {
			sr.logf("[flag] duplicate chal=%s bee=%s (flag already captured; more flags outstanding)", ch.ID, beeID)
		}
		return
	}
	sr.finalized[ch.ID] = true
	if artifactID != "" {
		if steps == "" {
			steps = "captured through the submit_flag tool"
		}
		_, _ = sr.board.AddFact(ctx, board.Fact{
			ChallengeID: ch.ID, Kind: "loot", Title: "flag captured",
			Summary: "steps: " + steps, EvidenceArtifactID: artifactID, CreatorBee: beeID,
		})
	}
	_ = sr.board.MarkSolved(ctx, ch.ID, flag)
	_ = evolution.DistillSolved(ctx, sr.board, ch.ID)
	sr.broadcastSolveDigest(ctx, ch)
	sr.CancelChallenge(ch.ID)
	sr.logf("[flag] accepted chal=%s bee=%s", ch.ID, beeID)
}

// closeAttempt writes how a bee's try at a lead went. A bee that solved the
// challenge got somewhere; one that was stopped, or that never reached a
// model, did not get to try; one that wrote a dead end found the lead to be
// nothing; and anything else is a try that came to nothing.
func (sr *SwarmRunner) closeAttempt(challengeID, attemptID string, leftAt time.Time, solved, stopped, madeDeadEnd bool) {
	if attemptID == "" {
		return
	}
	outcome, note := board.OutcomeFailed, ""
	switch {
	case solved:
		outcome, note = board.OutcomeProgress, "the flag was found along this lead"
	case stopped:
		outcome = board.OutcomeTimeout
	case madeDeadEnd:
		// What this bee said of the dead end it wrote, in its own words.
		ctx := context.Background()
		deads, _ := sr.board.DeadEndsSince(ctx, challengeID, leftAt.Unix()-1)
		for i, d := range deads {
			if i == 3 {
				break
			}
			if i > 0 {
				note += "; "
			}
			note += d.Reason
		}
	}
	if err := sr.board.CloseAttempt(context.Background(), attemptID, outcome, note); err != nil {
		sr.logf("[bee] attempt %s was not closed: %v", attemptID, err)
	}
}

// planGoalApproach is what a bee meant to do with its lead, for the record of
// the attempt: the goal its mission named, else what the lead says.
func planGoalApproach(mission string, role BeeRole) string {
	return string(role) + ": " + clip(firstLine(mission), 200)
}

func stepsOf(sess *runtime.Session, n int) string {
	if sess == nil {
		return ""
	}
	var parts []string
	for _, ev := range sess.RecentTrace(n) {
		parts = append(parts, ev.ToolName+"("+clip(ev.Arguments, 160)+")")
	}
	s := strings.Join(parts, " -> ")
	if r := []rune(s); len(r) > 900 {
		s = "..." + string(r[len(r)-900:])
	}
	return s
}

// beeName is the name of a bee about to leave: the id of its run on the board.
// It is the challenge, the role and the angle, and a number the runner counts:
// one number for each bee it launches, for the whole life of the engine. The
// number is not taken from the clock: bees of one challenge, role and angle
// leave round after round and many at once, and two that left in the same
// microsecond had one name, so the second run was not written.
func (sr *SwarmRunner) beeName(challengeID, role, angle string) string {
	return fmt.Sprintf("%s_%s_%s_%d", safeDirName(challengeID), role, angle, sr.named.Add(1))
}

// LooksLikeFinalJSON reports whether a text reply carries the contract JSON.
func LooksLikeFinalJSON(text string) bool {
	var probe map[string]any
	return json.Unmarshal([]byte(extractJSON(text)), &probe) == nil
}

// launchBee counts a bee as running on its challenge and runs it. The count
// comes first and in the caller's own goroutine: from the moment this returns,
// whoever asks is told a bee is at work there.
func (sr *SwarmRunner) launchBee(ctx context.Context, ch board.Challenge, role BeeRole, tier, pinnedProfile, angle, preferSignal, mission string) {
	sr.countBee(ch.ID, role)
	sr.runBee(ctx, ch, role, tier, pinnedProfile, angle, preferSignal, mission)
}

// countBee counts a bee that is about to run on a challenge: it is what
// RunningBees and ActiveScoutCount answer, and what keeps a challenge from
// being sent a bee while one is at work on it.
func (sr *SwarmRunner) countBee(challengeID string, role BeeRole) {
	sr.mu.Lock()
	sr.running[challengeID]++
	if role == RoleScout {
		sr.scouts[challengeID]++
	}
	sr.perChallenge[challengeID]++
	sr.mu.Unlock()
}

// runBee is the run of one bee that was counted already (countBee). Its
// deferred end takes the count away again.
func (sr *SwarmRunner) runBee(ctx context.Context, ch board.Challenge, role BeeRole, tier, pinnedProfile, angle, preferSignal, mission string) {
	beeID := sr.beeName(ch.ID, string(role), angle)
	started := time.Now()
	// res and runErr are named so the deferred functions can read how the run
	// ended, whatever way it ends. The same goes for what the bee came to
	// hold: the lead, the attempt written on it, and whether the challenge was
	// solved along it. The deferred function settles the lead with them.
	var res runtime.RunResult
	var runErr error
	var claimed string
	var attemptID string
	var beforeDead int64
	var solved bool
	defer func() {
		// One broken bee must never take the engine down: the watchdog would
		// restart it into the same state and hit the same fault again.
		panicked := false
		if r := recover(); r != nil {
			panicked = true
			sr.mu.Lock()
			sr.panics++
			sr.mu.Unlock()
			sr.logf("[bee] panic recovered chal=%s bee=%s: %v", ch.ID, beeID, r)
		}
		// The lead is settled here, so that it is settled however the bee
		// leaves, and before the bee counts as ended: whoever waits for the
		// last bee finds the board in order. A fault in it must not keep the
		// bee from counting as ended, which would wait for ever.
		func() {
			defer func() {
				if r := recover(); r != nil {
					sr.logf("[bee] the lead of %s was not settled: %v", beeID, r)
				}
			}()
			sr.settleLead(ch, claimed, angle, attemptID, started, beforeDead, solved, panicked || ctx.Err() != nil, runErr)
		}()
		sr.mu.Lock()
		if sr.running[ch.ID] > 0 {
			sr.running[ch.ID]--
		}
		if role == RoleScout && sr.scouts[ch.ID] > 0 {
			sr.scouts[ch.ID]--
		}
		sr.done++
		sr.mu.Unlock()
	}()

	// A bee that works on a lead holds a lease on it, whichever way the lead
	// was chosen: the plan named it, the bee took the next free one, or the
	// bee chose it out of the open leads (claim_lead).
	//
	// A lead the plan names is claimed and never assumed, because a bee of an
	// earlier plan may still hold it; when the claim fails the bee takes the
	// strongest lead that is free, and its mission says so.
	//
	// A line of the plan that names no lead sends the bee in a direction. With
	// the autonomy switch on the bee then holds no lead when it leaves: its
	// mission names the direction and the open leads, and the bee takes the one
	// it chooses with claim_lead, or opens one of its own. With the switch off
	// it takes the strongest lead that is free when it leaves, as such a line
	// always did.
	//
	// The lease is taken for longer than any bee may work, whichever role
	// this one turns out to have.
	lease := sr.leaseTTL()
	claimed = ""
	named := false
	// choosing says the bee leaves without a lead and chooses one while it
	// works.
	choosing := false
	// aim is what this bee was sent at, in a few words the engine knows
	// without asking a model: the goal of the plan, the lead it holds, the
	// conclusion it checks. It is what the bee says in the room when it
	// leaves (tellRoomOfStart), where a mission is too long to say.
	var aim string
	var sig board.RankedSignal
	if role != RoleScout && role != RoleBlitz {
		if preferSignal != "" {
			if ok, err := sr.board.ClaimSignalLease(ctx, preferSignal, beeID, angle, lease, time.Now()); err == nil && ok {
				claimed, named = preferSignal, true
			}
		}
		// A line that sends a bee to check a conclusion names its own work:
		// the bee checks the conclusion and reports, and works no lead.
		checking := role != "" && checkingConclusion(mission)
		if checking {
			aim = checkAim(mission)
			// What the check needs is written by the engine from the board:
			// the conclusion and the evidence it rests on, and how to say
			// what the check found (checkMission).
			if id := checkClaimID(mission); id != "" {
				mission = sr.checkMission(ctx, ch.ID, id, mission)
			}
		}
		if claimed == "" && preferSignal == "" && role != "" && sr.features.Autonomy && !checking {
			choosing = true
			aim = directionAim(mission)
			mission = sr.directionMission(mission)
		}
		if claimed == "" && !choosing && !checking {
			var ok bool
			if sig, ok = sr.claimNext(ctx, ch, angle, beeID, lease); ok {
				claimed = sig.ID
			}
		}
		if claimed != "" {
			if role == "" {
				role = SelectRoleForSignal(ch, sig.Signal)
			}
			switch {
			case named:
				// It holds the signal its mission named.
				aim = leadAim(claimed)
			case mission != "":
				// The signal of its mission is taken; it is told what it holds
				// and what it was sent for.
				aim = takenLeadAim(claimed, preferSignal, mission)
				mission = fmt.Sprintf("Signal [%s] is held by another bee; you hold signal [%s] (%s payload=%s). %s",
					preferSignal, sig.ID, sig.Title, clip(sig.PayloadJSON, 400), mission)
			default:
				aim = leadAim(claimed)
				mission = fmt.Sprintf("Claimed signal [%s]: %s payload=%s", sig.ID, sig.Title, clip(sig.PayloadJSON, 600))
			}
			mission += sr.failedApproachesNote(ctx, claimed)
		} else if !choosing && !checking {
			if role == "" {
				role = SelectRoleForSignal(ch, board.Signal{})
			}
			if mission == "" {
				mission = "No free signal. Read the board and open a new lead, or record a DeadEnd."
			}
			if aim == "" {
				aim = "read the board and open a lead nobody holds"
			}
		}
	} else if role == RoleScout {
		aim = "look the target over, classify the challenge and find leads"
	} else if role == RoleBlitz {
		if sr.noFlags {
			aim = "reach the goals of the target directly"
		} else {
			aim = "solve the challenge directly"
		}
	}
	if aim == "" {
		// A mission written elsewhere (a test's, the unplanned stage's) is
		// told by its first sentence.
		aim = firstSentence(mission)
	}
	// A bee that is not the first on its challenge is told in its mission
	// what the bees before it found dead. The board says it too, when the
	// bee reads it; but in the second real run the second and the third blitz
	// bee went and did what the first had done, with the board in hand.
	mission += sr.deadWaysNote(ctx, ch.ID, role)
	// The claim is written down as an attempt on the lead: who, with what in
	// mind, and from when. It is closed with how it went when the bee ends.
	if claimed != "" {
		approach := planGoalApproach(mission, role)
		attemptID, _ = sr.board.OpenAttempt(context.Background(), board.Attempt{
			ChallengeID: ch.ID, SignalID: claimed, BeeID: beeID, Role: string(role), Approach: approach,
			StartedAt: started,
		})
	}
	// The role decides the budget, so the lease must cover it from here on.
	// What a bee of the role may spend is the base budget of the registry,
	// times the scale the configuration named.
	spec, ok := RoleRegistry[role]
	if !ok {
		role = RoleExploit
	}
	spec = BudgetFor(role, sr.budgetScale)
	if role != RoleScout {
		sr.mu.Lock()
		rem := sr.sliceRemaining[ch.ID]
		sr.mu.Unlock()
		if rem > 0 {
			// Leave room for ConcludeBudget + a 15s safety buffer inside the
			// remaining slice so the bee summarizes cleanly before park.
			capRun := rem - spec.ConcludeBudget - 15*time.Second
			if capRun < 2*time.Minute {
				capRun = 2 * time.Minute
			}
			if capRun < spec.RunBudget {
				spec.RunBudget = capRun
			}
		}
	}
	if tier == "" {
		tier = spec.DefaultTier
	}
	// Counted once the role is final: a swarm bee picks its role from the
	// signal it claims.
	sr.mu.Lock()
	sr.launched[string(role)]++
	sr.mu.Unlock()
	workDir := sr.workDirFor(ch.ID)
	// The rtk switch turns off the denoising and nothing else. The artifact,
	// the flag scan and the untrusted wrapper stay: a flag is verified against
	// the artifact, so a bee without them could never get one accepted.
	filter := sr.filter
	if filter != nil && !sr.features.RTK {
		filter = filter.WithoutCompression()
	}

	var sess *runtime.Session
	// A submission must survive the fate of the bee that found the flag.
	onFlags := func(flags []string, artID, command string) {
		sr.flagsSeenIn(flags, artID, ch, beeID, sess)
	}

	// The data directory of the engine is closed to the bees. What this bee
	// works with is opened for it: the workspace of its challenge and the
	// artifacts, which it searches for one thing in a long output.
	if sr.scope != nil {
		sr.scope.OpenToBees(workDir, sr.artifactDir())
	}
	proxyURL := sr.proxyURL
	if sr.lanes != nil {
		proxyURL = sr.lanes.ProxyURLFor(sr.scope, sr.proxyURL, ch.ID)
	}
	bashTool := runtime.NewBashTool(workDir, proxyURL, sr.socksURL, sr.scope, filter, ch.ID, onFlags)
	pyTool := runtime.NewPyREPLTool(workDir, proxyURL, sr.socksURL, ch.TargetEndpoints, sr.scope, filter, ch.ID, onFlags)
	defer pyTool.Close()
	if sr.features.DeadMethodGuard {
		// The operator asked that a command using a method recorded as dead on
		// this challenge be refused. The methods are read from the board each
		// time a command is checked, for bees write dead ends while this one
		// works.
		board, challengeID := sr.board, ch.ID
		deadWaysFn := func(ctx context.Context) []runtime.DeadWay {
			ways, err := board.DeadWays(ctx, challengeID)
			if err != nil {
				return nil
			}
			out := make([]runtime.DeadWay, 0, len(ways))
			for _, w := range ways {
				out = append(out, runtime.DeadWay{Method: w.Method, Scope: w.Scope, Why: w.Why, Matches: w.Matches})
			}
			return out
		}
		bashTool.SetDeadWays(deadWaysFn)
		pyTool.SetDeadWays(deadWaysFn)
	}
	artifactDir := sr.artifactDir()
	var shellTool runtime.Tool = bashTool
	if sr.lanes != nil {
		shellTool = &dedupBashTool{inner: bashTool, coord: sr.lanes, challengeID: ch.ID, beeID: beeID}
	}
	tools := []runtime.Tool{
		shellTool,
		pyTool,
		runtime.NewReadFileTool(workDir, artifactDir),
		runtime.NewWriteFileTool(workDir),
	}
	if sr.lanes != nil && sr.maxBees > 1 {
		tools = append(tools, &destructiveLockTool{coord: sr.lanes, challengeID: ch.ID, beeID: beeID})
	}
	tools = append(tools, sr.bgRegistry(ctx, ch.ID, workDir, filter, onFlags).Tools()...)
	for _, tool := range sr.extraTools {
		if !sr.features.Arsenal && tool.Def().Name == "arsenal_lookup" {
			continue
		}
		tools = append(tools, tool)
	}
	if sr.mcp != nil {
		tools = append(tools, sr.mcp.DeferredToolsInDir(spec.MCPServers, filter, ch.ID, workDir, proxyURL, onFlags)...)
	}
	// On a range that takes no flag there is no flag to hand in, and the bee
	// is not offered the tool for it.
	if !sr.noFlags {
		tools = append(tools, submitFlagTool{
			v: sr.validator, chal: ch.ID,
			onAccepted: func(flag, artifactID string) {
				sr.markSolved(ch, beeID, flag, artifactID, stepsOf(sess, 12))
			},
			onRejected: func(flag, artifactID, reason string) {
				if strings.Contains(reason, "arena rejected") && sr.board != nil {
					prefix := flag
					if len(prefix) > 16 {
						prefix = prefix[:16] + "..."
					}
					_, _ = sr.board.AddFact(context.Background(), board.Fact{
						ChallengeID: ch.ID, Kind: "note",
						Title:              "REJECTED_FLAG (decoy/invalid — do NOT resubmit): " + prefix,
						Summary:            "Platform rejected flag prefix " + prefix + " from artifact " + artifactID + ". Do not resubmit this string or decoy file; find the real flag elsewhere.",
						EvidenceArtifactID: artifactID, CreatorBee: beeID,
					})
				}
			},
		})
	}
	// The room of this challenge, and the board as it is now.
	tools = append(tools, sr.sharedTools(ch, beeID, role)...)
	// The whole output of every earlier tool call, by the id printed above
	// it. A bee that lost an output reads it back instead of searching the
	// engine's files for it.
	tools = append(tools, &readArtifactTool{board: sr.board, challenge: ch.ID, beeID: beeID})
	// A bee that chooses its lead takes it with this tool. The lead is held
	// from the moment it does, and the attempt on it is opened then, so the
	// bee's try at it is counted from the bee's own beginning.
	if choosing {
		tools = append(tools, &claimLeadTool{
			board: sr.board, challenge: ch.ID, beeID: beeID, role: string(role), angle: angle, leaseTTL: lease,
			onClaimed: func(lead string) {
				claimed = lead
				sr.mu.Lock()
				if sr.sessionSignals == nil {
					sr.sessionSignals = make(map[string]map[string]string)
				}
				if sr.sessionSignals[ch.ID] == nil {
					sr.sessionSignals[ch.ID] = map[string]string{}
				}
				sr.sessionSignals[ch.ID][beeID] = lead
				sr.mu.Unlock()
				attemptID, _ = sr.board.OpenAttempt(context.Background(), board.Attempt{
					ChallengeID: ch.ID, SignalID: lead, BeeID: beeID, Role: string(role), Approach: planGoalApproach(mission, role),
					StartedAt: started,
				})
				_ = sr.board.BeeClaimed(context.Background(), beeID, lead)
			},
			logf: sr.logf,
		})
	}

	beeCtx, beeCancel := context.WithCancel(ctx)
	defer beeCancel()
	// Every tool call is kept for the record of the run: it is what lets a
	// page say what a bee actually did, without reading its transcript.
	calls := &beeCalls{}
	sr.mu.Lock()
	sr.calls[beeID] = calls
	sr.mu.Unlock()
	defer func() {
		outcome := beeOutcome(runErr, beeCtx.Err(), &res)
		// Every tool call of the run is kept on the board, so a page can show
		// what a bee did after it is gone, including the calls a fence refused
		// and the ones cancelled before they finished.
		kept := make([]board.BeeCall, 0, len(calls.list()))
		for _, c := range calls.list() {
			kept = append(kept, board.BeeCall{Turn: c.Turn, Tool: c.Tool, Arguments: c.Arguments, Result: c.Result, At: c.At.UnixNano()})
		}
		sr.mu.Lock()
		delete(sr.calls, beeID)
		sr.mu.Unlock()
		if len(kept) > 0 {
			_ = sr.board.SaveBeeCalls(context.Background(), beeID, kept)
		}
		_ = sr.board.EndBeeRun(context.Background(), beeID, outcome, res.Turns)
		_ = sr.board.CloseHelpOf(context.Background(), beeID)
		// The looks the observer took at this bee are on the board; what it
		// held for the bee in memory is let go.
		if sr.observer != nil {
			sr.observer.Forget(beeID)
		}
	}()
	maxTurns := 280
	checkpointEvery := 10
	if role == RoleScout || role == RoleBlitz {
		maxTurns = 0
		checkpointEvery = 0
	}
	var warmContinue func(elapsed time.Duration, turns int) string
	if role != RoleScout && role != RoleBlitz {
		warmContinue = func(elapsed time.Duration, turns int) string {
			rem := spec.RunBudget - elapsed
			if elapsed < 30*time.Second || rem < 5*time.Minute || (maxTurns > 0 && turns >= maxTurns-10) {
				return ""
			}
			sr.solveMu.Lock()
			done := sr.finalized[ch.ID]
			sr.solveMu.Unlock()
			if done {
				return ""
			}
			persistHow := "Post your verified sub-finding or ruled-out check concisely via record_finding (or chat_send)"
			if sr.features.Stigmergy {
				persistHow = "Persist your verified sub-finding or ruled-out check via record_finding"
			}
			return "[WARM-CONTEXT CONTINUE] Do not exit early with " + rem.Round(time.Minute).String() +
				" still remaining while the challenge is unsolved. " + persistHow +
				", call board_read(section=\"signals\") or check the LIVING STATE DIGEST, and immediately pivot to the highest-value remaining untested hypothesis in this same session. (If every viable angle is truly exhausted, emit your final JSON again.)"
		}
	}
	sess = runtime.NewSession(runtime.SessionConfig{
		ChallengeID:     ch.ID,
		BeeID:           beeID,
		Tier:            tier,
		PinnedProfileID: pinnedProfile,
		SystemPrompt:    BuildPromptFor(role, !sr.noFlags),
		RunBudget:       spec.RunBudget,
		ConcludeBudget:  spec.ConcludeBudget,
		ConcludeNote:    concludeNoteOfBee(),
		ContextWindow:   sr.router.WindowForTier(tier, pinnedProfile),
		HistoryRoom:     sr.HistoryRoom(),
		Completer:       sr.router,
		Tools:           tools,
		TranscriptPath:  filepath.Join(workDir, ".bees", beeID, "transcript.jsonl"),
		IsFinalText:     LooksLikeFinalJSON,
		Inbox:           sr.inboxForWith(beeID, ch.ID, string(role), missionLane(mission)),
		OnToolCall:      calls.record,
		Guard:           sr.forbiddenGuard(ch.ID, beeID),
		MaxTurns:        maxTurns,
		CheckpointEvery: checkpointEvery,
		WarmContinue:    warmContinue,
		OnTurnComplete: func(turn int, trace []runtime.TraceEvent) {
			sr.board.UpdateBeeTurns(context.Background(), beeID, turn)
			if !sr.features.Observer || sr.observer == nil {
				return
			}
			cp := append([]runtime.TraceEvent(nil), trace...)
			ran := time.Since(started)
			// Tracked like a bee: an inspection still in flight at shutdown
			// spends tokens that belong to this run.
			sr.goRun(func() {
				// After every turn the observer is asked about the bee, and it
				// decides by the bee's clock whether to ask the model: it used
				// to be asked every fourth turn and nothing else, and it was
				// never told what the challenge was.
				dec := sr.observer.Inspect(beeCtx, ch.ID, beeID, observer.BeeView{
					Ran:       ran,
					Challenge: observer.ChallengeView{Title: ch.Title, Description: ch.Description, Targets: ch.TargetEndpoints},
					Mission:   mission,
					Role:      string(role),
					Trace:     cp,
				})
				// What the observer saw the bee doing is written down, for
				// the log and for the page.
				if dec.Working != "" {
					sr.logf("[observer] look chal=%s bee=%s ran=%s working=%q on_course=%v", ch.ID, beeID, ran.Round(time.Second), clip(dec.Working, 200), dec.OnCourse)
				}
				switch dec.Action {
				case "steer":
					sr.logf("[observer] steer chal=%s bee=%s reason=%q", ch.ID, beeID, clip(dec.Reason, 160))
					sess.Steer(dec.Guidance)
				case "ask":
					// Under quiet Stigmergy mode, steer the looping bee directly without
					// broadcasting a PEER HELP REQUEST interrupt to healthy siblings.
					if !sr.features.Stigmergy {
						sr.askRoomFor(beeCtx, ch.ID, beeID, role, dec.Reason)
						sr.logf("[observer] help asked chal=%s bee=%s reason=%q", ch.ID, beeID, clip(dec.Reason, 160))
					} else {
						sr.logf("[observer] stigmergy-steer chal=%s bee=%s reason=%q", ch.ID, beeID, clip(dec.Reason, 160))
					}
					sess.Steer(dec.Guidance)
				case "kill":
					sr.logf("[observer] kill chal=%s bee=%s reason=%q (graceful conclude)", ch.ID, beeID, clip(dec.Reason, 160))
					sess.SoftStop()
					time.AfterFunc(60*time.Second, beeCancel)
				}
			})
		},
	})

	sr.mu.Lock()
	if sr.sessions == nil {
		sr.sessions = make(map[string]map[string]*runtime.Session)
	}
	if sr.sessions[ch.ID] == nil {
		sr.sessions[ch.ID] = map[string]*runtime.Session{}
	}
	sr.sessions[ch.ID][beeID] = sess
	if claimed != "" {
		if sr.sessionSignals == nil {
			sr.sessionSignals = make(map[string]map[string]string)
		}
		if sr.sessionSignals[ch.ID] == nil {
			sr.sessionSignals[ch.ID] = map[string]string{}
		}
		sr.sessionSignals[ch.ID][beeID] = claimed
	}
	sr.mu.Unlock()
	defer func() {
		sr.mu.Lock()
		if m := sr.sessions[ch.ID]; m != nil {
			delete(m, beeID)
			if len(m) == 0 {
				delete(sr.sessions, ch.ID)
			}
		}
		if sm := sr.sessionSignals[ch.ID]; sm != nil {
			delete(sm, beeID)
			if len(sm) == 0 {
				delete(sr.sessionSignals, ch.ID)
			}
		}
		sr.mu.Unlock()
	}()

	beforeDead, _ = sr.board.CountDeadEnds(ctx, ch.ID)
	var boardView string
	if role == RoleScout {
		boardView, _ = sr.board.RenderCompactBoard(ctx, ch.ID, time.Now())
	} else {
		boardView, _ = sr.board.RenderFocusedBoard(ctx, ch.ID, claimed, mission, time.Now())
	}
	boardView = rewriteStaleTargets(boardView, ch.TargetEndpoints)
	mission = rewriteStaleTargets(mission, ch.TargetEndpoints)
	readAtStart := board.RecordsInBoardText(boardView)
	angleLabel := angle
	if angleLabel == "" {
		angleLabel = "primary"
	}
	// What the others on this challenge are at goes into the first request
	// itself, after the mission: it is true at the moment the bee leaves, and
	// a view of the board kept for a minute would be stale.
	targetNote := ""
	if len(ch.TargetEndpoints) > 0 {
		curEP := strings.Join(ch.TargetEndpoints, ", ")
		sr.mu.Lock()
		if sr.lastEndpoints == nil {
			sr.lastEndpoints = make(map[string]string)
		}
		prevEP := sr.lastEndpoints[ch.ID]
		sr.lastEndpoints[ch.ID] = curEP
		sr.mu.Unlock()
		restartNote := ""
		if prevEP != "" && prevEP != curEP {
			if sr.lanes != nil {
				sr.lanes.ClearChallenge(ch.ID)
			}
			restartNote = fmt.Sprintf("\nWARNING — TARGET RESTARTED: previous endpoint(s) were %s, current endpoint(s) are %s. Previous webshells, uploaded files, modified configs, and internal Docker bridge subnets (e.g. 172.20 vs 172.18) have been wiped/changed — re-establish footholds via your workspace script and re-check ip addr / /etc/hosts. Prior dead-ends about 502, connection refused, wedged queues, or package-manager/build caches blocking re-runs are STALE on this fresh container — replay any previously proven RCE/foothold FIRST (with unique package/file names if a cache was involved).", prevEP, curEP)
		}
		targetNote = fmt.Sprintf("\nCURRENT TARGET ENDPOINT(S): %s (ALWAYS use ONLY these current address(es); any different 10.0.x.x IP in older board facts/chat is stale from a prior container slot and may belong to another challenge).%s", curEP, restartNote)
	}
	multiFlagNote := ""
	if sr.flagProgressFn != nil {
		if taken, total := sr.flagProgressFn(ch.ID); total > 1 {
			multiFlagNote = fmt.Sprintf("\nMULTI-FLAG CHALLENGE: %d of %d flags already captured (%d remaining). Do NOT re-verify or re-submit already-captured flags; persist working foothold/login/tunnel commands in a reusable workspace script (e.g. foothold.py) and push forward to the next privilege level, service, or internal host to capture the remaining flags.", taken, total, max(0, total-taken))
		}
	}
	apgNote := ""
	if role != RoleScout && sr.board != nil {
		factsNow, _ := sr.board.ListRecentFacts(ctx, ch.ID, 60)
		apgNote = WebAPGChecklist(ch, factsNow)
	}
	filesNote := workspaceInventory(workDir)
	prompt := fmt.Sprintf("%s\n\n### MISSION (%s)\n%s%s%s\nWORKSPACE: %s (shared by every bee on this challenge; keep all temporary files here or in $TMPDIR, NEVER read/write shared /tmp which contains other challenges' files)%s%s",
		boardView, angleLabel, mission, targetNote, multiFlagNote, workDir, filesNote, apgNote) + sr.othersAtWork(ctx, ch.ID, beeID)
	// The time a bee was sent with is in the line, to be read next to the
	// time it took. A bee is bound by its time alone.
	sr.logf("[bee] start chal=%s bee=%s role=%s tier=%s profile=%s signal=%s budget=%s mission=%q",
		ch.ID, beeID, role, tier, orDefault(pinnedProfile, "any"), orDefault(claimed, "none"),
		spec.RunBudget, clip(mission, 160))

	// The run is written down before the bee leaves, with the mission and the
	// signal it took, and what the board told it. These rows outlive the lease,
	// which is released when the bee ends.
	if err := sr.board.StartBeeRun(context.Background(), board.BeeRun{
		ID: beeID, ChallengeID: ch.ID, Role: string(role), Tier: tier, ProfileID: pinnedProfile,
		StartedAt: started.Unix(), StartedNS: started.UnixNano(), Mission: mission, Claimed: claimed,
	}); err != nil {
		sr.logf("[bee] could not write the run of %s: %v", beeID, err)
	}
	if len(readAtStart) > 0 {
		_ = sr.board.RecordBeeReads(context.Background(), beeID, readAtStart)
	}
	// Seed chat_reads to the current tail of this challenge's room and the global
	// room. The recent room tail is already in boardView; without seeding, Turn 1
	// dumps the entire historical room into msg[2] (40k-140k chars on long runs).
	_ = sr.board.MarkAllReadFor(context.Background(), beeID, ch.ID)
	// The bee says in the room what it is at, before its first request: the
	// bees that leave after it read it there, and in the board the next one
	// is shown.
	sr.tellRoomOfStart(context.Background(), ch.ID, beeID, role, aim)
	res, runErr = sess.Run(beeCtx, prompt)
	tokens, _ := sr.board.BeeTokenTotal(context.Background(), beeID)
	solved, flag, proven, written := false, "", "", 0
	if runErr == nil && res.FinalText != "" {
		// A flag of the report goes to the range whatever the range counts.
		// Whether it ends the challenge is for markSolved to decide, with the
		// range's word: so the report alone never writes the challenge solved
		// while the challenge holds flags to take.
		outstanding := sr.flagsOutstanding != nil && sr.flagsOutstanding(ch.ID)
		solved, flag, proven, written = applyBeeOutput(context.Background(), sr.board, sr.validator, ch, beeID, res.FinalText, time.Now(), sr.features.DeadEnds, !outstanding, sr.logf)
		if flag != "" {
			sr.markSolved(ch, beeID, flag, proven, stepsOf(sess, 12))
		}
		// A check the bee wrote of a conclusion is said in the room too, under
		// its name: whether the conclusion stands, and why.
		sr.sayCheckInTheRoom(context.Background(), ch.ID, beeID, string(role))
		sr.postRebuttals(context.Background(), ch, beeID, string(role), res.FinalText)
		sr.postHandover(context.Background(), ch, beeID, string(role), claimed, res.FinalText)
	}
	elapsed := time.Since(started)
	sr.logf("[bee] end chal=%s bee=%s role=%s turns=%d reason=%s nudges=%d tokens=%d elapsed=%s solved=%v err=%v",
		ch.ID, beeID, role, res.Turns, res.TerminatedBy, res.Nudges, tokens, elapsed.Round(time.Millisecond), solved, clip(errText(runErr), 200))
	// A report that puts nothing on the board after hardly any run time is the
	// sign of a bee that cannot work: the next one on this challenge waits.
	// Not a bee that cannot work: one that was ended on a forbidden technique
	// did its little on purpose, and the next bee is not held back for it.
	sr.noteBeeEnd(ch.ID, !solved && runErr == nil && res.TerminatedBy != "forbidden" && written == 0 && elapsed < spec.RunBudget/10, emptyBeePause)

	if role == RoleScout {
		sr.afterScout(ch, beeID, workDir)
	}
}

// afterScout leaves two things behind for the bees that follow: the contextual
// wordlist in the shared workspace, and the sibling playbook if one exists.
func (sr *SwarmRunner) afterScout(ch board.Challenge, beeID, workDir string) {
	ctx := context.Background()
	fresh, err := sr.board.GetChallenge(ctx, ch.ID)
	if err != nil {
		return
	}
	if !sr.hasSignalTitle(ctx, ch.ID, "contextual wordlist") {
		words := evolution.WordlistForChallenge(fresh.Title, fresh.TargetEndpoints, []int{2026, 2027})
		if len(words) == 0 {
			return
		}
		path := filepath.Join(workDir, "wordlist.txt")
		if err := os.WriteFile(path, []byte(strings.Join(words, "\n")+"\n"), 0o644); err != nil {
			return
		}
		payload, _ := json.Marshal(map[string]any{"path": path, "entries": len(words)})
		_, _ = sr.board.EmitSignal(ctx, board.Signal{
			ChallengeID: ch.ID, Kind: board.SigCredential, Title: "contextual wordlist",
			PayloadJSON: string(payload), PheromoneBase: 3, CreatorBee: beeID, CreatedAt: time.Now(),
		})
	}
	if mem, err := evolution.FindSiblingPlaybook(ctx, sr.board, fresh.Title); err == nil && mem != nil {
		if !sr.hasSignalTitle(ctx, ch.ID, "sibling playbook") {
			_, _ = sr.board.EmitSignal(ctx, board.Signal{
				ChallengeID: ch.ID, Kind: board.SigVulnLead, Title: "sibling playbook " + mem.FamilyTag,
				PayloadJSON: clip(mem.WinningChain, 1500), PheromoneBase: 6, CreatorBee: beeID, CreatedAt: time.Now(),
			})
		}
	}
}

func (sr *SwarmRunner) hasSignalTitle(ctx context.Context, challengeID, prefix string) bool {
	sigs, err := sr.board.ActiveSignals(ctx, challengeID, time.Now(), 0)
	if err != nil {
		return true
	}
	for _, s := range sigs {
		if strings.HasPrefix(s.Title, prefix) {
			return true
		}
	}
	return false
}

type submitFlagTool struct {
	v          *validator.Validator
	chal       string
	onAccepted func(flag, artifactID string)
	onRejected func(flag, artifactID, reason string)
}

func (t submitFlagTool) Def() llm.ToolDef {
	return llm.ToolDef{
		Name:        "submit_flag",
		Description: "Submit a flag only when it appeared verbatim in a tool artifact from the target service/binary or verified exact decryption. Never echo or submit guessed/synthetic strings (wrong submissions penalize score). Call it as soon as a real flag shows up.",
		Parameters: map[string]any{"type": "object", "properties": map[string]any{
			"flag":        map[string]any{"type": "string"},
			"artifact_id": map[string]any{"type": "string"},
		}, "required": []string{"flag", "artifact_id"}},
	}
}
func (t submitFlagTool) IsReadOnly() bool { return false }
func (t submitFlagTool) Execute(ctx context.Context, args string) (string, error) {
	var in struct {
		Flag       string `json:"flag"`
		ArtifactID string `json:"artifact_id"`
	}
	if err := json.Unmarshal([]byte(args), &in); err != nil {
		return "", err
	}
	submitCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	ok, proven, reason, err := t.v.VerifyAndSubmitArtifact(submitCtx, t.chal, in.Flag, in.ArtifactID)
	if err != nil {
		return reason + ": " + err.Error(), nil
	}
	if ok {
		if t.onAccepted != nil {
			t.onAccepted(in.Flag, proven)
		}
		return "accepted", nil
	}
	if t.onRejected != nil {
		t.onRejected(in.Flag, proven, reason)
	}
	return reason, nil
}

var reRangeSlotIP = regexp.MustCompile(`\b10\.0\.\d{1,3}\.\d{1,3}\b`)

// rewriteStaleTargets rewrites outdated 10.0.x.x slot IPs from prior runs to
// the challenge's current 10.0.x.x target IP so bees never target a stale slot.
func rewriteStaleTargets(text string, currentEndpoints []string) string {
	curIP := ""
	for _, ep := range currentEndpoints {
		ep = strings.TrimSpace(ep)
		host := ep
		if u, err := url.Parse(ep); err == nil && u.Hostname() != "" {
			host = u.Hostname()
		} else if h, _, err := net.SplitHostPort(ep); err == nil {
			host = h
		}
		if reRangeSlotIP.MatchString(host) {
			curIP = host
			break
		}
	}
	if curIP == "" || text == "" {
		return text
	}
	return reRangeSlotIP.ReplaceAllStringFunc(text, func(ip string) string {
		if ip == curIP {
			return ip
		}
		return curIP
	})
}

// workspaceInventory summarizes existing files in the challenge workspace so
// follow-on bees can immediately reuse downloaded binaries, source, and scripts.
func workspaceInventory(workDir string) string {
	entries, err := os.ReadDir(workDir)
	if err != nil || len(entries) == 0 {
		return ""
	}
	var items []string
	var highlights []string
	for _, e := range entries {
		name := e.Name()
		if name == ".bees" || name == ".tmp" {
			continue
		}
		if e.IsDir() {
			items = append(items, name+"/")
			continue
		}
		info, err := e.Info()
		if err == nil {
			items = append(items, fmt.Sprintf("%s(%dB)", name, info.Size()))
			// Surface concise 1-line previews of small log/txt outputs that contain
			// high-signal hits (e.g. fz.log from a finished background fuzzer) so
			// follow-on bees never miss discoveries sitting on disk.
			if info.Size() > 0 && info.Size() <= 2048 && len(highlights) < 5 {
				low := strings.ToLower(name)
				if strings.HasSuffix(low, ".log") || strings.HasSuffix(low, ".txt") || strings.HasSuffix(low, ".out") {
					if data, rerr := os.ReadFile(filepath.Join(workDir, name)); rerr == nil {
						s := string(data)
						for _, kw := range []string{"HIT ", "uid=0", "root:x:0", "PASSWORD", "SECRET", "TOKEN", "FLAG{", "flag{"} {
							if strings.Contains(s, kw) {
								preview := strings.Join(strings.Fields(s), " ")
								if flagIn(preview) {
									preview = "[contains flag-like text — read file to inspect]"
								}
								highlights = append(highlights, fmt.Sprintf("%s: %s", name, clip(preview, 140)))
								break
							}
						}
					}
				}
			}
		} else {
			items = append(items, name)
		}
	}
	if len(items) == 0 {
		return ""
	}
	sort.Strings(items)
	if len(items) > 30 {
		items = append(items[:30], fmt.Sprintf("...(+%d more)", len(items)-30))
	}
	out := "\nEXISTING WORKSPACE FILES: " + strings.Join(items, ", ")
	if len(highlights) > 0 {
		out += "\nHIGH-SIGNAL WORKSPACE LOG HIGHLIGHTS (inspect before repeating fuzzing): " + strings.Join(highlights, " | ")
	}
	return out
}

// leaseTTL is how long a lease on a lead is taken for: longer than any bee
// may work at the budget scale the swarm was given, its last word included,
// so a lease never runs out under a bee that is still at work on its lead.
func (sr *SwarmRunner) leaseTTL() time.Duration {
	return LongestBudget(sr.budgetScale) + time.Minute
}

func safeDirName(id string) string {
	out := make([]rune, 0, len(id))
	for _, r := range id {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_', r == '-', r == '.':
			out = append(out, r)
		default:
			out = append(out, '_')
		}
		if len(out) >= 64 {
			break
		}
	}
	name := string(out)
	if name == "" || name == "." || name == ".." || strings.HasPrefix(name, ".") {
		return "chal_" + name
	}
	return name
}

// extractJSON returns the report object in a bee's final answer. Models wrap
// it in a code fence or in a sentence, and some write another pair of braces
// after it; the span from the first brace to the last does not parse then. So
// the whole span is tried first, and then the last complete object in the text.
func extractJSON(s string) string {
	start, end := strings.IndexByte(s, '{'), strings.LastIndexByte(s, '}')
	if start < 0 || end <= start {
		return ""
	}
	span := s[start : end+1]
	if json.Valid([]byte(span)) {
		return span
	}
	return lastJSONObject(s)
}

// lastJSONObject is the last object in the text that is complete and valid on
// its own, counted brace by brace and outside of strings. The walk is bounded:
// a text made of nothing but unmatched braces would otherwise cost a time
// quadratic in its length.
func lastJSONObject(s string) string {
	var last string
	lastClose := strings.LastIndexByte(s, '}')
	budget := 8*len(s) + 1024
	for i := 0; i <= lastClose; i++ {
		if s[i] != '{' {
			continue
		}
		depth, inString, escaped := 0, false, false
	scan:
		for j := i; j <= lastClose; j++ {
			if budget--; budget <= 0 {
				return last
			}
			c := s[j]
			switch {
			case escaped:
				escaped = false
			case inString && c == '\\':
				escaped = true
			case c == '"':
				inString = !inString
			case inString:
			case c == '{':
				depth++
			case c == '}':
				depth--
				if depth == 0 {
					if obj := s[i : j+1]; json.Valid([]byte(obj)) {
						last = obj
					}
					i = j // go on after this object
					break scan
				}
			}
		}
	}
	return last
}

// forbiddenGuard is the guard of a bee's session on one challenge: every
// tool call that carries a command is read against the techniques the
// operator forbade on this test, before it runs. A call that uses one is
// refused, the refusal is recorded with the other refusals of the fences,
// and the bee is ended with the turn. It answers nil when the engine has no
// scope or nothing is forbidden: the session then runs as it always did.
//
// This is a best effort. It reads the command of a tool call as the model
// wrote it; a tool that takes no command, and the same tool named another
// way, are not seen here.
func (sr *SwarmRunner) forbiddenGuard(challengeID, beeID string) func(llm.ToolCall) (string, bool) {
	if sr.scope == nil || len(sr.scope.Forbidden()) == 0 {
		return nil
	}
	return func(call llm.ToolCall) (string, bool) {
		var in struct {
			Command string `json:"command"`
		}
		if json.Unmarshal([]byte(call.Arguments), &in) != nil || in.Command == "" {
			return "", false
		}
		pattern := sr.scope.Refusal(in.Command)
		if pattern == "" {
			return "", false
		}
		what := "forbidden technique " + pattern + " by " + beeID + ": " + clip(in.Command, 200)
		_ = sr.board.RecordGuardEvent(context.Background(), "forbidden_technique", challengeID, what)
		sr.logf("[guard] forbidden technique chal=%s bee=%s pattern=%q command=%q", challengeID, beeID, pattern, clip(in.Command, 200))
		return "[HIVESTRIKE_FORBIDDEN: the operator forbade this technique on this test] " + what +
			". The call did not run, and this bee is ended on it.", true
	}
}

func clip(s string, n int) string {
	if s == "" {
		return s
	}
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func orDefault(s, def string) string {
	if s == "" {
		return def
	}
	return s
}
