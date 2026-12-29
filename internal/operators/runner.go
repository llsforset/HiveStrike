package operators

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/llsforset/blacklance/internal/board"
	"github.com/llsforset/blacklance/internal/commander"
	"github.com/llsforset/blacklance/internal/config"
	"github.com/llsforset/blacklance/internal/evolution"
	"github.com/llsforset/blacklance/internal/llm"
	"github.com/llsforset/blacklance/internal/mcp"
	missionpkg "github.com/llsforset/blacklance/internal/mission"
	"github.com/llsforset/blacklance/internal/observer"
	"github.com/llsforset/blacklance/internal/rtk"
	"github.com/llsforset/blacklance/internal/runtime"
	"github.com/llsforset/blacklance/internal/validator"
)

type OperatorOutput struct {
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
		Priority   float64          `json:"priority"`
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

// applyOperatorOutput is the one writer of operator results: classification, facts,
// signals and dead ends land on the board only through the contract JSON.
// The last result is how many rows the report put on the board.
//
// markSolved says whether an accepted flag of the report may write the
// challenge solved. A challenge with flags still to take must not be closed
// by one of them: the caller that knows the range passes false for it, and
// records the flag itself while the challenge stays open. The flag is
// submitted either way; what the caller decides is whether this ends the
// challenge.
func applyOperatorOutput(ctx context.Context, b *board.Board, val *validator.Validator, ch board.Challenge, operatorID, rawText string, now time.Time, recordDeadEnds, markSolved bool, logf func(format string, args ...any)) (solved bool, flag, artifactID string, written int) {
	return storeOperatorOutput(ctx, b, val, ch, operatorID, rawText, now, recordDeadEnds, markSolved, logf, false)
}

func storeOperatorOutput(ctx context.Context, b *board.Board, val *validator.Validator, ch board.Challenge, operatorID, rawText string, now time.Time, recordDeadEnds, markSolved bool, logf func(format string, args ...any), workspace bool) (solved bool, flag, artifactID string, written int) {
	jsonStr := extractJSON(rawText)
	if jsonStr == "" {
		return false, "", "", 0
	}
	var out OperatorOutput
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
	evidence := recordFindingTool{board: b, challenge: ch.ID}
	for _, f := range out.Facts {
		if !evidence.artifactBelongsToChallenge(ctx, f.ArtifactID) {
			continue
		}
		fkey := strings.ToLower(strings.TrimSpace(f.Kind + "|" + clip(f.Title, 160)))
		if existingFacts[fkey] {
			continue
		}
		if id, err := b.AddFact(ctx, board.Fact{
			ChallengeID: ch.ID, Kind: f.Kind, Title: clip(f.Title, 160), Summary: clip(f.Summary, 600),
			EvidenceArtifactID: f.ArtifactID, CreatorOperator: operatorID, CreatedAt: now,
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
		if (workspace || s.ArtifactID != "") && !evidence.artifactBelongsToChallenge(ctx, s.ArtifactID) {
			continue
		}
		skey := strings.ToLower(strings.TrimSpace(string(s.Kind) + "|" + clip(s.Title, 200)))
		if existingSigs[skey] {
			continue
		}
		pJSON, _ := json.Marshal(s.Payload)
		w := s.Priority
		if w <= 0 {
			w = 2
		}
		if id, err := b.EmitSignal(ctx, board.Signal{
			ChallengeID: ch.ID, Kind: s.Kind, Title: clip(s.Title, 200), PayloadJSON: clip(string(pJSON), 2000),
			EvidenceArtifactID: s.ArtifactID, PriorityBase: w, CreatorOperator: operatorID, CreatedAt: now,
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
				// many operators report it and in whatever words.
				id, err = b.RecordDeadWay(ctx, board.DeadWay{
					ChallengeID: ch.ID, CreatorOperator: operatorID, Method: clip(d.Method, 300),
					Scope: clip(d.Scope, 600), Why: clip(d.Why, 600), Matches: d.Matches,
				})
			case strings.TrimSpace(d.Fingerprint) != "":
				id, err = b.RecordDeadEnd(ctx, board.DeadEnd{
					ChallengeID: ch.ID, Fingerprint: clip(d.Fingerprint, 160), Reason: clip(d.Reason, 400), CreatorOperator: operatorID, CreatedAt: now,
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
		// report can be checked, so none is sent. The operator is closed down as any
		// other, which it was not when this was a panic the operator recovered from.
		if len(out.Flags) > 0 && logf != nil {
			logf("[operator] %s reported %d flag(s) and no validator is wired; none is checked or sent", operatorID, len(out.Flags))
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

// linkReport joins a record the operator just wrote to the records the operator says it
// grew out of. The operator writes the ids; the board refuses an id that is not a
// record of this challenge, and the rest of the report is kept either way.
func linkReport(ctx context.Context, b *board.Board, logf func(string, ...any), challengeID, kind, id string, basedOn []string) {
	refs, unknown := splitRecordRefs(basedOn)
	if id == "" || len(refs) == 0 && len(unknown) == 0 {
		return
	}
	dropped, _ := b.AddLinkRefs(ctx, challengeID, kind, id, refs)
	if missed := missedRefs(dropped, unknown); missed != "" && logf != nil {
		logf("[operator] report of %s names records that are not on challenge %s: %s", id, challengeID, missed)
	}
}

// emptyOperatorPause is the wait before the next operator on a challenge whose last operator
// ended almost at once without putting anything on the board. Each further
// such operator in a row doubles it, up to four times.
var emptyOperatorPause = 15 * time.Second

type emptyOperator struct {
	count int
	until time.Time
}

// noteOperatorEnd remembers whether the operator that just ended on a challenge left
// nothing behind and hardly ran. Without this a model that answers at once
// with an empty report is relaunched on every tick, and spends tokens for
// nothing. A operator that reported something, solved, or used its time clears it.
func (sr *SquadRunner) noteOperatorEnd(challengeID string, empty bool, waited time.Duration) {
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
	sr.logf("[squad] chal=%s: operator %d in a row ended almost at once with an empty report; the next one waits %s",
		challengeID, e.count, waited<<shift)
}

// holdingAfterEmptyOperator reports whether a challenge is inside that wait.
func (sr *SquadRunner) holdingAfterEmptyOperator(challengeID string) bool {
	sr.mu.Lock()
	defer sr.mu.Unlock()
	e, ok := sr.emptyEnds[challengeID]
	return ok && time.Now().Before(e.until)
}

// RunnerStats is the operator side of a run report.
type RunnerStats struct {
	Launched            map[string]int // by role
	LaunchedByChallenge map[string]int
	Done                int
	Panics              int
	Active              int
}

type SquadRunner struct {
	board        *board.Board
	router       *llm.Router
	filter       *rtk.Filter
	observer     *observer.Observer
	validator    *validator.Validator
	extraTools   []runtime.Tool
	mcp          *mcp.Manager
	workRoot        string
	proxyURL        string
	socksURL        string
	missionReg      *missionpkg.Registry
	targetRunningFn func(challengeID string) bool
	features        config.Features
	maxOperators int
	autoSubmit   bool
	// startsTargets says the range starts the targets of its challenges, as
	// opposed to listing their addresses: a challenge has no target until
	// its target is running. See SetStartsTargets.
	startsTargets bool
	// budgetScale is how many times the base time of its role a operator may
	// spend. Zero means the default; see SetBudgetScale.
	budgetScale float64
	// historyRoom is how much history one request of a operator carries. Zero
	// means the engine's default; see SetHistoryRoom.
	historyRoom int
	// noFlags says the range takes no flag, as in a penetration test. The
	// operator is then not offered submit_flag, told in its prompt that there is
	// none, and a flag of its report is not sent.
	noFlags bool
	// maxNotes is how many findings and notes a operator may post in one run; 0 is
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
	// marked solved by applyOperatorOutput first. acceptedFlags tracks distinct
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
	// arsenalMatcher returns concise offline catalog advisories matching observed
	// stack/version text so Blitz and Striker operators receive matched CVE hints
	// on Turn 1 without waiting for a separate Commander round.
	arsenalMatcher func(text string) string

	// wg tracks every launched operator so a shutdown can wait for the last writes.
	wg sync.WaitGroup

	emptyEnds map[string]emptyOperator
	// unstarted holds the challenges whose operator was refused because their
	// target is not running, and whose refusal was written to the log. It is
	// written once per challenge, and again after a operator of it was sent: a
	// refusal repeated on every tick of an hour hides the one line that says
	// why.
	unstarted map[string]bool

	mu sync.Mutex
	// launchedOf is how many operators of the plan in force were sent on a
	// challenge, by challenge id, and the id of that plan. A line of a plan
	// is sent as often as its count says and never again: operators that ended
	// do not open their lines a second time. The commander writes a new plan
	// when it is time to send more.
	launchedOf     map[string]planProgress
	cancels        map[string]context.CancelFunc
	contexts       map[string]context.Context
	sessions       map[string]map[string]*runtime.Session
	sessionSignals map[string]map[string]string
	sliceRemaining map[string]time.Duration
	stageRemaining map[string]time.Duration
	waveOf         map[string]waveState
	stragglerCap   time.Duration
	lastEndpoints  map[string]string
	running        map[string]int
	scouts         map[string]int
	bg             map[string]*runtime.BackgroundRegistry
	calls          map[string]*operatorCalls
	launched       map[string]int
	perChallenge   map[string]int
	done           int
	panics         int

	// named counts every operator the runner has given a name to: it is the number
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

func NewSquadRunner(b *board.Board, router *llm.Router, filter *rtk.Filter, obs *observer.Observer, val *validator.Validator, extraTools []runtime.Tool, mcpMgr *mcp.Manager, workRoot, proxyURL, socksURL string, maxOperators int) *SquadRunner {
	if maxOperators <= 0 {
		maxOperators = 3
	}
	sr := &SquadRunner{
		board: b, router: router, filter: filter, observer: obs, validator: val,
		extraTools: extraTools, mcp: mcpMgr, features: config.DefaultFeatures(), autoSubmit: true,
		workRoot: workRoot, proxyURL: proxyURL, socksURL: socksURL, maxOperators: maxOperators,
		logf:           log.Printf,
		cancels:        make(map[string]context.CancelFunc),
		contexts:       make(map[string]context.Context),
		sessions:       make(map[string]map[string]*runtime.Session),
		sliceRemaining: make(map[string]time.Duration),
		stageRemaining: make(map[string]time.Duration),
		waveOf:         make(map[string]waveState),
		lastEndpoints:  make(map[string]string),
		running:        make(map[string]int),
		scouts:         make(map[string]int),
		bg:             make(map[string]*runtime.BackgroundRegistry),
		calls:          make(map[string]*operatorCalls),
		launched:       make(map[string]int),
		perChallenge:   make(map[string]int),
		finalized:      make(map[string]bool),
		acceptedFlags:  make(map[string]map[string]bool),
		emptyEnds:      make(map[string]emptyOperator),
		unstarted:      make(map[string]bool),
		launchedOf:     make(map[string]planProgress),
		lanes:          newLaneCoordinator(),
		globalLastAt:   make(map[string]time.Time),
	}
	if b != nil {
		if seq := b.MaxOperatorRunSeq(context.Background()); seq > 0 {
			sr.named.Store(seq)
		}
	}
	return sr
}

// DedupHits returns the total number of semantic read-only bash cache hits
// recorded across all challenges during this runner's lifetime.
func (sr *SquadRunner) DedupHits() int64 {
	if sr == nil || sr.lanes == nil {
		return 0
	}
	return sr.lanes.DedupHits()
}

func (sr *SquadRunner) SetFeatures(f config.Features) { sr.features = f }

// Features is what the squad runs with, as it was told.
func (sr *SquadRunner) Features() config.Features { return sr.features }

// SetMaxNotes says how many findings and notes a operator may post in the rooms in
// one run. A help request, an answer and a rebuttal are not counted.
func (sr *SquadRunner) SetMaxNotes(n int) { sr.maxNotes = n }

// SetLogf redirects the operator life cycle lines.
func (sr *SquadRunner) SetLogf(fn func(format string, args ...any)) {
	if fn != nil {
		sr.logf = fn
	}
}

// SetAutoSubmit turns the capture path on or off. When it is off, only the
// model's own submit_flag call and its final JSON send anything to the platform.
func (sr *SquadRunner) SetAutoSubmit(on bool) { sr.autoSubmit = on }

// SetStartsTargets says the range starts the targets of its challenges, as
// opposed to listing their addresses. From then on no operator is sent at a
// challenge whose target is not running: such a operator is told no target and
// looks for one where there is none. The target of a challenge is running
// when the lifecycle target tracker reports it running (SetTargetRunning). The
// switch is set while the squad is wired, before any operator leaves.
func (sr *SquadRunner) SetStartsTargets(on bool) { sr.startsTargets = on }

// SetBudgetScale says how many times the base time of its role a operator may
// spend: 2 gives a operator twice the time, 0.5 half of it. Left unsaid, or given
// nothing, a operator spends the default scale, which DefaultBudgetScale names.
// It is read when a operator is sent, so operators already at work keep the budget
// they were sent with.
func (sr *SquadRunner) SetBudgetScale(scale float64) { sr.budgetScale = scale }

// SetHistoryRoom says how much history one request of a operator carries at most,
// in tokens as the engine estimates them. Left unsaid, or given nothing, a
// operator has runtime.HistoryRoom. It is read when a operator is sent.
func (sr *SquadRunner) SetHistoryRoom(room int) { sr.historyRoom = room }

// HistoryRoom is the room a operator's request has: the one the squad was told,
// or the engine's default.
func (sr *SquadRunner) HistoryRoom() int {
	if sr.historyRoom > 0 {
		return sr.historyRoom
	}
	return runtime.HistoryRoom
}

// BudgetScale is the scale the squad was told, or the default.
func (sr *SquadRunner) BudgetScale() float64 { return BudgetScale(sr.budgetScale) }

// SetTargetRunning sets the callback that reports whether a lifecycle range's
// target container is currently started for challengeID.
func (sr *SquadRunner) SetTargetRunning(fn func(challengeID string) bool) {
	sr.mu.Lock()
	sr.targetRunningFn = fn
	sr.mu.Unlock()
}

// SetProxies updates the optional passthrough HTTP and SOCKS5 relay URLs used
// for jump-host egress forwarding.
func (sr *SquadRunner) SetProxies(proxyURL, socksURL string) {
	sr.mu.Lock()
	sr.proxyURL = proxyURL
	sr.socksURL = socksURL
	sr.mu.Unlock()
}

// SetArsenalMatcher attaches an offline catalog matcher that injects concise
// version-matched advisories into operator initial prompts when features.Arsenal
// is enabled.
func (sr *SquadRunner) SetArsenalMatcher(fn func(text string) string) {
	sr.mu.Lock()
	sr.arsenalMatcher = fn
	sr.mu.Unlock()
}

func (sr *SquadRunner) proxyURLs() (string, string) {
	sr.mu.Lock()
	defer sr.mu.Unlock()
	return sr.proxyURL, sr.socksURL
}

// targetRunning says whether the target of a challenge may be reached now.
func (sr *SquadRunner) targetRunning(challengeID string) bool {
	sr.mu.Lock()
	fn := sr.targetRunningFn
	sr.mu.Unlock()
	if fn == nil {
		return true
	}
	return fn(challengeID)
}

// SetNoFlags says whether the range takes no flag, as in a penetration test.
// The capture path is switched off with it: nothing is sent anywhere. The
// switch is set while the squad is wired, before any operator leaves.
func (sr *SquadRunner) SetNoFlags(on bool) {
	sr.noFlags = on
	if on {
		sr.autoSubmit = false
	}
}

// TakesFlags says whether the range the squad works on takes flags. The page
// and the report say so, so that an operator sees why nothing is submitted.
func (sr *SquadRunner) TakesFlags() bool { return !sr.noFlags }

// CapturePath reports whether the capture path is on. The page and the report
// say so, so that an operator sees why a flag that was seen was not sent.
func (sr *SquadRunner) CapturePath() bool { return sr.autoSubmit }

// flagsSeenIn is the capture path: flags that a tool's output seems to hold
// are sent at once, each through the verbatim gate. It does nothing while
// the path is off. A submission uses a context of its own, so it outlives the
// operator whose tool wrote the output.
func (sr *SquadRunner) flagsSeenIn(flags []string, artID string, ch board.Challenge, operatorID string, sess *runtime.Session) {
	if !sr.autoSubmit {
		return
	}
	for _, fl := range flags {
		submitCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		ok, proven, reason, err := sr.validator.VerifyAndSubmitArtifact(submitCtx, ch.ID, fl, artID)
		cancel()
		if err != nil {
			sr.logf("[flag] submit error chal=%s operator=%s err=%v", ch.ID, operatorID, err)
			continue
		}
		if ok {
			sr.markSolved(ch, operatorID, fl, proven, stepsOf(sess, 12))
			if sr.flagsOutstanding != nil && sr.flagsOutstanding(ch.ID) {
				continue
			}
			return
		}
		sr.logf("[flag] refused chal=%s operator=%s flag=%q reason=%q", ch.ID, operatorID, clip(fl, 160), clip(reason, 120))
	}
}

func (sr *SquadRunner) Stats() RunnerStats {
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

// WaitIdle blocks until every launched operator has returned. A operator that is
// cancelled returns without a Conclude turn, so this is short.
func (sr *SquadRunner) WaitIdle(ctx context.Context) error {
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

// CancelAll stops every running operator. It is how a shutdown reaches challenges
// that have no row on the board any more.
func (sr *SquadRunner) CancelAll() {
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

// goRun launches a operator so WaitIdle can account for it.
func (sr *SquadRunner) goRun(fn func()) {
	sr.wg.Add(1)
	go func() {
		defer sr.wg.Done()
		fn()
	}()
}

func (sr *SquadRunner) RunningOperators(challengeID string) int {
	sr.mu.Lock()
	defer sr.mu.Unlock()
	return sr.running[challengeID]
}

func (sr *SquadRunner) ActiveScoutCount() int {
	sr.mu.Lock()
	defer sr.mu.Unlock()
	n := 0
	for _, c := range sr.scouts {
		n += c
	}
	return n
}

func (sr *SquadRunner) ActiveSolveChallenges() int {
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

func (sr *SquadRunner) CancelChallenge(challengeID string) {
	sr.mu.Lock()
	cancel, ok := sr.cancels[challengeID]
	delete(sr.cancels, challengeID)
	delete(sr.contexts, challengeID)
	delete(sr.sessions, challengeID)
	delete(sr.sliceRemaining, challengeID)
	delete(sr.stageRemaining, challengeID)
	delete(sr.waveOf, challengeID)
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

// SteerChallenge delivers an immediate high-priority steering notice into the
// next LLM turn of every active operator session on challengeID without
// cancelling in-flight tool execution.
func (sr *SquadRunner) SteerChallenge(challengeID, msg string) int {
	if strings.TrimSpace(msg) == "" {
		return 0
	}
	sr.mu.Lock()
	var active []*runtime.Session
	for _, s := range sr.sessions[challengeID] {
		if s != nil {
			active = append(active, s)
		}
	}
	sr.mu.Unlock()
	for _, s := range active {
		s.Steer(msg)
	}
	return len(active)
}

// WindDownChallenge gracefully ends active tool execution for a challenge
// being parked: background processes are stopped immediately, every running
// operator receives SoftStop() so it enters its ConcludeBudget phase and saves
// facts/signals/flags to the blackboard, and the detached challenge context is
// hard-cancelled after LongestConclude + 15s as a safety net. A subsequent
// unfreeze gets a brand-new challenge context and background registry.
func (sr *SquadRunner) WindDownChallenge(challengeID string) {
	sr.mu.Lock()
	cancel, ok := sr.cancels[challengeID]
	delete(sr.cancels, challengeID)
	delete(sr.contexts, challengeID)
	delete(sr.sliceRemaining, challengeID)
	delete(sr.stageRemaining, challengeID)
	delete(sr.waveOf, challengeID)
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

const (
	defaultWaveStragglerCap    = 9 * time.Minute
	maxDefaultWaveStragglerCap = 10 * time.Minute
)

type waveState struct {
	startedAt       time.Time
	launched        int
	baseSubstantive int
	stragglerCap    time.Duration
	reaped          bool
}

// SetMissionRegistry attaches the shared pluggable mission registry used to
// resolve per-scenario toolsets, tier routing, and slice behavior.
func (sr *SquadRunner) SetMissionRegistry(reg *missionpkg.Registry) {
	sr.mu.Lock()
	sr.missionReg = reg
	sr.mu.Unlock()
}

func (sr *SquadRunner) missions() *missionpkg.Registry {
	sr.mu.Lock()
	reg := sr.missionReg
	sr.mu.Unlock()
	if reg != nil {
		return reg
	}
	return missionpkg.DefaultRegistry()
}

// SetStragglerTimeout overrides the elapsed duration after which a lone
// straggler operator in a multi-operator wave is gracefully concluded when all
// peers have already exited and zero substantive L2/L3 output has landed.
func (sr *SquadRunner) SetStragglerTimeout(d time.Duration) {
	sr.mu.Lock()
	sr.stragglerCap = d
	sr.mu.Unlock()
}

func (sr *SquadRunner) stragglerTimeout() time.Duration {
	sr.mu.Lock()
	d := sr.stragglerCap
	scale := sr.budgetScale
	sr.mu.Unlock()
	if d > 0 {
		return d
	}
	if striker := BudgetFor(RoleStriker, scale).RunBudget; striker > 0 && striker < defaultWaveStragglerCap {
		return striker
	}
	if scale > 1.0 {
		scaled := time.Duration(float64(defaultWaveStragglerCap) * scale)
		if scaled > maxDefaultWaveStragglerCap {
			return maxDefaultWaveStragglerCap
		}
		return scaled
	}
	return defaultWaveStragglerCap
}

// ReapStragglers checks active multi-operator waves and triggers SoftStop() on
// a lone remaining straggler once peers have finished, the wave has exceeded
// stragglerTimeout (default 9m), and no substantive L2/L3 breakthrough landed
// during the wave.
func (sr *SquadRunner) ReapStragglers(now time.Time) {
	if sr == nil {
		return
	}
	timeout := sr.stragglerTimeout()
	type candidate struct {
		chalID string
		opID   string
		sess   *runtime.Session
		ranFor time.Duration
		base   int
	}
	var cands []candidate
	sr.mu.Lock()
	manualCap := sr.stragglerCap
	for chalID, w := range sr.waveOf {
		runCnt := sr.running[chalID]
		if runCnt == 0 {
			delete(sr.waveOf, chalID)
			continue
		}
		if w.reaped || w.launched < 2 || runCnt != 1 {
			continue
		}
		ranFor := now.Sub(w.startedAt)
		waveCap := timeout
		if manualCap <= 0 && w.stragglerCap > waveCap {
			waveCap = w.stragglerCap
		}
		if ranFor < waveCap {
			continue
		}
		for opID, sess := range sr.sessions[chalID] {
			if sess != nil {
				cands = append(cands, candidate{chalID: chalID, opID: opID, sess: sess, ranFor: ranFor, base: w.baseSubstantive})
				break
			}
		}
	}
	sr.mu.Unlock()

	for _, c := range cands {
		curSub := 0
		if sr.board != nil {
			snap := sr.board.ProgressSnapshot(context.Background(), c.chalID)
			curSub = snap.Flags + snap.Substantive
		}
		if curSub > c.base {
			continue
		}
		shouldStop := false
		sr.mu.Lock()
		if w, ok := sr.waveOf[c.chalID]; ok && !w.reaped && sr.running[c.chalID] == 1 {
			w.reaped = true
			sr.waveOf[c.chalID] = w
			shouldStop = true
		}
		sr.mu.Unlock()
		if shouldStop {
			sr.logf("[operator] wave straggler soft-stop chal=%s operator=%s after %s (peers done, 0 L2/L3 output)",
				c.chalID, c.opID, c.ranFor.Round(time.Second))
			c.sess.SoftStop()
		}
	}
}

func (sr *SquadRunner) concludeGrace() time.Duration {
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
func (sr *SquadRunner) UnfinalizeChallenge(challengeID string) {
	sr.solveMu.Lock()
	delete(sr.finalized, challengeID)
	sr.solveMu.Unlock()
}

// Redispatch is the operator's word to a challenge: the operators on it are
// stopped, and the commander decides on it again at its next tick. The wait after
// an empty report is lifted with them, because the operator asked for a operator and
// not for the wait. It returns how many operators were stopped.
func (sr *SquadRunner) Redispatch(challengeID string) int {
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

func (sr *SquadRunner) challengeCtx(ctx context.Context, id string) context.Context {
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

// workDirFor is the challenge's working directory. Every operator on the challenge
// shares it, so a download, an exploit or the scout's wordlist is there for the
// next operator instead of being fetched again.
func (sr *SquadRunner) workDirFor(chID string) string {
	dir := filepath.Join(sr.workRoot, safeDirName(chID))
	_ = os.MkdirAll(dir, 0o755)
	runtime.OwnDir(dir)
	return dir
}

// workDirForChallenge honors an explicit local WorkspaceDir on audit/workflow
// tasks (when it exists as a directory), falling back to the engine's isolated
// challenge workspace directory.
func (sr *SquadRunner) workDirForChallenge(ch board.Challenge) string {
	if raw := strings.TrimSpace(ch.WorkspaceDir); raw != "" {
		clean := filepath.Clean(raw)
		if st, err := os.Stat(clean); err == nil && st.IsDir() {
			return clean
		}
	}
	return sr.workDirFor(ch.ID)
}

func (sr *SquadRunner) artifactDir() string {
	artifactDir := filepath.Dir(sr.workRoot)
	if artifactDir == "." || artifactDir == sr.workRoot {
		artifactDir = filepath.Join(sr.workRoot, "artifacts")
	} else {
		artifactDir = filepath.Join(artifactDir, "artifacts")
	}
	return artifactDir
}

func (sr *SquadRunner) bgRegistry(chalCtx context.Context, chID, workDir string, filter *rtk.Filter, onFlags runtime.FlagsFunc) *runtime.BackgroundRegistry {
	sr.mu.Lock()
	if reg, ok := sr.bg[chID]; ok {
		sr.mu.Unlock()
		return reg
	}
	sr.mu.Unlock()
	proxyURL, socksURL := sr.proxyURLs()
	reg := runtime.NewBackgroundRegistry(chalCtx, chID, workDir, proxyURL, socksURL, filter, onFlags)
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

func (sr *SquadRunner) claimNext(ctx context.Context, ch board.Challenge, angle, operatorID string, ttl time.Duration) (board.RankedSignal, bool) {
	sigs, err := sr.leadsInClaimOrder(ctx, ch.ID)
	if err != nil {
		return board.RankedSignal{}, false
	}
	for _, s := range sigs {
		ok, err := sr.board.ClaimSignalLease(ctx, s.ID, operatorID, angle, ttl, time.Now())
		if err == nil && ok {
			return s, true
		}
	}
	return board.RankedSignal{}, false
}

func (sr *SquadRunner) SpawnForStage(ctx context.Context, ch board.Challenge, dec commander.StageDecision) error {
	if sr.startsTargets && !sr.targetRunning(ch.ID) {
		// The last fence behind the commander's gate: no operator is sent at a
		// challenge whose target is not running. Whoever asks, the operator would
		// be told no target. The challenge is asked about again on the next
		// tick, and loses nothing by waiting.
		//
		// The commander's gate is what starts the target, before a operator is asked
		// for. When nothing starts it, no operator ever leaves: the refusal is
		// written once, and says where to look.
		sr.mu.Lock()
		said := sr.unstarted[ch.ID]
		sr.unstarted[ch.ID] = true
		sr.mu.Unlock()
		if !said {
			sr.logf("[operator] not sent chal=%s: %s has no target to work on, its target is not running. Nothing is sent at it until the target is started, which the Commander asks for before every operator (the spawn gate)", ch.ID, ch.ID)
		}
		return nil
	}
	sr.mu.Lock()
	delete(sr.unstarted, ch.ID)
	sr.mu.Unlock()
	running := sr.RunningOperators(ch.ID)
	if running == 0 && sr.holdingAfterEmptyOperator(ch.ID) {
		return nil
	}
	capOps := sr.maxOperators
	if dec.MaxOperators > 0 && dec.MaxOperators < capOps {
		capOps = dec.MaxOperators
	}
	switch dec.Action {
	case commander.ActionScout, commander.ActionBlitz:
		if running > 0 {
			return nil
		}
	default:
		if running >= capOps {
			return nil
		}
	}
	chalCtx := sr.challengeCtx(ctx, ch.ID)
	if dec.Action != commander.ActionScout && dec.Remaining > 0 {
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
		if sr.stageRemaining == nil {
			sr.stageRemaining = make(map[string]time.Duration)
		}
		sr.stageRemaining[ch.ID] = dec.StageRemaining
		sr.mu.Unlock()
	} else if dec.Action != commander.ActionScout {
		sr.mu.Lock()
		if sr.stageRemaining == nil {
			sr.stageRemaining = make(map[string]time.Duration)
		}
		sr.stageRemaining[ch.ID] = dec.StageRemaining
		sr.mu.Unlock()
	}
	switch dec.Action {
	case commander.ActionScout:
		// The mission says how long the scout has, so that it spends the time
		// it was given and does not hurry at the end of what a scout had at
		// a scale of one.
		scoutFor := BudgetFor(RoleScout, sr.budgetScale).RunBudget.Round(time.Minute)
		if scoutFor < time.Minute {
			scoutFor = time.Minute
		}
		// The scout is counted before it leaves, in this goroutine: a second
		// request that comes before the operator's own goroutine has started (the
		// commander ticks once a second) finds a operator at work on the challenge and
		// sends none. Counted in the goroutine, a challenge had two scouts.
		sr.countOperator(ch.ID, RoleScout)
		sr.goRun(func() {
			sr.runOperator(chalCtx, ch, RoleScout, dec.Tier, "", "primary", "",
				fmt.Sprintf("Perform a %s recon, classify track and difficulty, and emit leads.", scoutFor))
		})
	case commander.ActionBlitz:
		// Counted before it leaves, as the scout is.
		sr.countOperator(ch.ID, RoleBlitz)
		sr.goRun(func() {
			mission := "Bootstrap fast-path: solve directly and capture the flag."
			if sr.noFlags {
				mission = "Bootstrap fast-path: reach the goals of the target directly, as its Description names them."
			}
			sr.runOperator(chalCtx, ch, RoleBlitz, dec.Tier, "", "primary", "", mission)
		})
	default:
		// A squad stage follows the plan in force for this challenge: the one
		// the commander handed over with this decision, or else the latest one
		// stored for it.
		plan := dec.Plan
		if plan == nil {
			plan = sr.LatestPlan(ch.ID)
		}
		if plan == nil || len(plan.Roles) == 0 {
			// Never planned: the old rules, by signals and roles alone.
			sr.launchUnplanned(chalCtx, ch, dec, running)
			sr.noteWaveLaunch(ch, running)
			return nil
		}
		// A dual stage is the flagship escalation: the operators of the plan are
		// spread over two model families, so two operators do not share a blind
		// spot.
		sr.launchPlan(chalCtx, ch, dec, plan, running, dec.Action == commander.ActionDualHetero)
		sr.noteWaveLaunch(ch, running)
	}
	return nil
}

func (sr *SquadRunner) noteWaveLaunch(ch board.Challenge, beforeRunning int) {
	challengeID := ch.ID
	if beforeRunning > 0 {
		return
	}
	afterRunning := sr.RunningOperators(challengeID)
	if afterRunning < 2 {
		return
	}
	baseSub := 0
	if sr.board != nil {
		snap := sr.board.ProgressSnapshot(context.Background(), challengeID)
		baseSub = snap.Flags + snap.Substantive
	}
	var waveCap time.Duration
	if sr.noFlags && ch.TaskKind != "" && ch.TaskKind != board.TaskCTF {
		conc := sr.missions().EffectiveConcurrency(ch.TaskKind)
		if conc.SliceMode == missionpkg.SliceLongSession {
			waveCap = 30 * time.Minute
		}
	}
	sr.mu.Lock()
	if sr.waveOf == nil {
		sr.waveOf = make(map[string]waveState)
	}
	sr.waveOf[challengeID] = waveState{
		startedAt:       time.Now(),
		launched:        afterRunning,
		baseSubstantive: baseSub,
		stragglerCap:    waveCap,
	}
	sr.mu.Unlock()
}

// launchPlan sends the operators of a plan that were not sent yet, up to the limit
// of the challenge. The lines are taken in order and each one as often as its
// count says. What was sent is counted per plan, so a operator that ended does not
// make its line free again: the rest of the plan goes out, and nothing more
// until the commander writes the next plan.
func (sr *SquadRunner) launchPlan(ctx context.Context, ch board.Challenge, dec commander.StageDecision, plan *commander.PlanWithRoles, running int, twoFamilies bool) {
	if ch.LocalWorkflow(sr.noFlags, sr.startsTargets) {
		sr.launchWorkflow(ctx, ch, dec, plan)
		return
	}
	isLocal := sr.noFlags || len(ch.TargetEndpoints) == 0
	orderedRoles, waveEnds := splitPlanWaves(plan.Roles, isLocal, isLocal)
	total := 0
	for _, line := range orderedRoles {
		total += line.Count
	}
	if total == 0 {
		return
	}
	// What is about to be sent is counted before any operator leaves, so two ticks
	// in a row cannot both send the same line.
	sr.mu.Lock()
	// A new plan starts from its first line; the plan in force goes on from
	// where it stopped being sent.
	progress := sr.launchedOf[ch.ID]
	if progress.planID != plan.Plan.ID {
		progress = planProgress{planID: plan.Plan.ID}
	}
	// Staged dependency wave gating: if the current plan mixes upstream
	// read-only/discovery lines (Wave 1) with downstream synthesis/shared-DB
	// execution lines (Wave 2+), never launch the next wave while operators
	// from the preceding wave are still running and have not yet written their
	// findings to the blackboard.
	curWaveEnd := total
	prevWaveEnd := 0
	for _, we := range waveEnds {
		if we > progress.sent {
			curWaveEnd = we
			break
		}
		prevWaveEnd = we
	}
	if prevWaveEnd > 0 && progress.sent >= prevWaveEnd && running > 0 {
		sr.mu.Unlock()
		return
	}
	capOps := sr.maxOperators
	if dec.MaxOperators > 0 && dec.MaxOperators < capOps {
		capOps = dec.MaxOperators
	}
	now := curWaveEnd - progress.sent
	if room := capOps - running; now > room {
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
	// Collect the active wave slice so every concurrent operator in this wave
	// receives the full squad roster upfront and stays strictly inside its lane.
	var batch []waveLaunchItem
	n, left, skip := progress.sent, now, progress.sent
	for _, line := range orderedRoles {
		for i := 0; i < line.Count && left > 0; i++ {
			if skip > 0 {
				skip--
				continue
			}
			// The angle names the lease of the operator and is part of its id, so
			// it is short ("plan0", "plan1", ...) and never altered by wave tags.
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
			batch = append(batch, waveLaunchItem{line: line, angle: angle, profile: profile})
		}
	}
	waveRoster := ""
	if !isLocal && len(batch) >= 2 {
		waveRoster = formatWaveRoster(batch)
	}
	for _, item := range batch {
		lineCopy := item.line
		roleCopy := OperatorRole(lineCopy.Role)
		profileCopy := item.profile
		angleCopy := item.angle
		rosterCopy := waveRoster
		laneOwner := fmt.Sprintf("%s:%s:%s", plan.Plan.ID, angleCopy, roleCopy)
		if lineCopy.Lane != "" && sr.lanes != nil && !sr.lanes.AcquireLane(ch.ID, lineCopy.Lane, lineCopy.ScopeKey, laneOwner) {
			sr.logf("[operator] skip duplicate occupied lane chal=%s lane=%s scope=%s", ch.ID, lineCopy.Lane, lineCopy.ScopeKey)
			continue
		}
		// Count synchronously before spawning the goroutine so
		// ActiveSolveChallenges() reflects this launch on the same tick.
		sr.countOperator(ch.ID, roleCopy)
		sr.goRun(func() {
			if lineCopy.Lane != "" && sr.lanes != nil {
				defer sr.lanes.ReleaseLane(ch.ID, lineCopy.Lane, lineCopy.ScopeKey, laneOwner)
			}
			sr.runOperator(ctx, ch, roleCopy, dec.Tier, profileCopy, angleCopy, lineCopy.Signal, planGoalWithRoster(lineCopy, rosterCopy))
		})
	}
}

// orderPlanWavesFor partitions a multi-operator plan into sequential dependency
// waves ONLY when the plan explicitly mixes upstream read-only/discovery roles
// with downstream synthesis / shared-DB mutation / deliverable reconciliation roles.
func orderPlanWavesFor(roles []board.PlanRole, localWorkspace bool) ([]board.PlanRole, []int) {
	return splitPlanWaves(roles, localWorkspace, !localWorkspace)
}

func splitPlanWaves(roles []board.PlanRole, localWorkspace, trimFirstWave bool) ([]board.PlanRole, []int) {
	if len(roles) <= 1 {
		tot := 0
		for _, r := range roles {
			tot += r.Count
		}
		return roles, []int{tot}
	}
	// If any role declares explicit prerequisite dependencies (WFA DAG contract),
	// stage them topologically so dependent writers/integrators run strictly
	// after their declared upstream lanes/scopes deliver verified evidence.
	if hasExplicitDeps(roles) {
		return splitExplicitDepWaves(roles)
	}
	if !localWorkspace {
		// On live network CTF targets, launch all orthogonal lanes concurrently
		// unless the plan explicitly stages a strike-lockout probe before live
		// execution or a cross-branch-synth integrator.
		needsCTFStaging := false
		for _, r := range roles {
			low := strings.ToLower(r.Goal + " " + r.Focus)
			if strings.EqualFold(strings.TrimSpace(r.Lane), "cross-branch-synth") ||
				strings.Contains(low, "without spending a strike") ||
				strings.Contains(low, "strike counter remains unchanged") {
				needsCTFStaging = true
				break
			}
		}
		if !needsCTFStaging {
			tot := 0
			for _, r := range roles {
				tot += r.Count
			}
			return roles, []int{tot}
		}
	}
	isDiscovery := func(r board.PlanRole) bool {
		if strings.EqualFold(strings.TrimSpace(r.Lane), "cross-branch-synth") {
			return false
		}
		low := strings.ToLower(r.Goal + " " + r.Focus)
		writesDeliverable := strings.Contains(low, "write submission/") ||
			strings.Contains(low, "produce submission/") ||
			strings.Contains(low, "produce and independently verify submission/") ||
			strings.Contains(low, "produce and validate") ||
			strings.Contains(low, "deliver the final state")
		if !trimFirstWave && roleIsReadOnly(r) {
			return true
		}
		if writesDeliverable {
			return false
		}
		for _, marker := range []string{
			"do not mutate",
			"without mutating",
			"do not post",
			"do not send",
			"without consuming",
			"without spending a strike",
			"strike counter remains unchanged",
			"confirm or refute",
			"confirm or correct",
			"real or a decoy",
			"extract the authoritative",
			"return the authoritative",
			"return a verified action matrix",
			"return a complete policy matrix",
			"return a command-level recipe",
		} {
			if strings.Contains(low, marker) {
				return true
			}
		}
		return false
	}

	hasDiscovery := false
	hasSynth := false
	hasNonDiscovery := false
	for _, r := range roles {
		if strings.EqualFold(strings.TrimSpace(r.Lane), "cross-branch-synth") {
			hasSynth = true
		}
		if isDiscovery(r) {
			hasDiscovery = true
		} else {
			hasNonDiscovery = true
		}
	}
	if (!hasDiscovery || !hasNonDiscovery) && !hasSynth {
		tot := 0
		for _, r := range roles {
			tot += r.Count
		}
		return roles, []int{tot}
	}

	type tagged struct {
		role board.PlanRole
		wave int
	}
	items := make([]tagged, 0, len(roles))
	for _, r := range roles {
		w := 2
		if isDiscovery(r) || (!hasDiscovery && !strings.EqualFold(strings.TrimSpace(r.Lane), "cross-branch-synth")) {
			w = 1
		} else if strings.EqualFold(strings.TrimSpace(r.Lane), "cross-branch-synth") {
			w = 3
		}
		items = append(items, tagged{role: r, wave: w})
	}
	sort.SliceStable(items, func(i, j int) bool { return items[i].wave < items[j].wave })

	// Legacy plans truncate the first wave. The workflow queue preserves
	// every assignment and limits only the number running at once.
	ordered := make([]board.PlanRole, 0, len(items))
	var waveEnds []int
	cum := 0
	curW := items[0].wave
	w1Count := 0
	firstWaveVal := items[0].wave
	hasLaterWave := items[len(items)-1].wave > firstWaveVal
	for _, it := range items {
		if trimFirstWave && hasLaterWave && it.wave == firstWaveVal {
			if w1Count >= 2 {
				continue
			}
			w1Count += it.role.Count
		}
		if it.wave != curW && cum > 0 {
			waveEnds = append(waveEnds, cum)
			curW = it.wave
		}
		ordered = append(ordered, it.role)
		cum += it.role.Count
	}
	if cum > 0 {
		waveEnds = append(waveEnds, cum)
	}
	return ordered, waveEnds
}

func hasExplicitDeps(roles []board.PlanRole) bool {
	for _, r := range roles {
		if len(r.Deps) > 0 {
			return true
		}
	}
	return false
}

// splitExplicitDepWaves layers PlanRoles into topological waves based on their
// explicit Deps (matching prerequisite ScopeKey or Lane). Cycles safely fall
// back to the next wave so no planned work is ever deadlocked.
func splitExplicitDepWaves(roles []board.PlanRole) ([]board.PlanRole, []int) {
	n := len(roles)
	keyToIdx := map[string][]int{}
	for i, r := range roles {
		if sk := strings.ToLower(strings.TrimSpace(r.ScopeKey)); sk != "" {
			keyToIdx[sk] = append(keyToIdx[sk], i)
		}
		if ln := strings.ToLower(strings.TrimSpace(r.Lane)); ln != "" {
			keyToIdx[ln] = append(keyToIdx[ln], i)
			if sk := strings.ToLower(strings.TrimSpace(r.ScopeKey)); sk != "" {
				keyToIdx[ln+"/"+sk] = append(keyToIdx[ln+"/"+sk], i)
			}
		}
	}
	waveOf := make([]int, n)
	for pass := 0; pass < n; pass++ {
		changed := false
		for i, r := range roles {
			for _, dep := range r.Deps {
				for _, src := range keyToIdx[strings.ToLower(strings.TrimSpace(dep))] {
					if src == i {
						continue
					}
					if waveOf[i] <= waveOf[src] {
						waveOf[i] = waveOf[src] + 1
						changed = true
					}
				}
			}
		}
		if !changed {
			break
		}
	}
	type item struct {
		role board.PlanRole
		wave int
	}
	items := make([]item, n)
	for i, r := range roles {
		items[i] = item{role: r, wave: waveOf[i]}
	}
	sort.SliceStable(items, func(i, j int) bool { return items[i].wave < items[j].wave })
	ordered := make([]board.PlanRole, 0, n)
	var waveEnds []int
	cum := 0
	curW := items[0].wave
	for _, it := range items {
		if it.wave != curW && cum > 0 {
			waveEnds = append(waveEnds, cum)
			curW = it.wave
		}
		ordered = append(ordered, it.role)
		cum += it.role.Count
	}
	if cum > 0 {
		waveEnds = append(waveEnds, cum)
	}
	return ordered, waveEnds
}

// planProgress is how far a plan was sent on one challenge.
type planProgress struct {
	workflow *workflowPlan
	planID   string
	sent     int
}

type waveLaunchItem struct {
	line    board.PlanRole
	angle   string
	profile string
}

// formatWaveRoster builds a compact roster of sibling operators deployed in the
// same concurrent Squad wave so every operator sees all active lane/scope
// boundaries on Turn 1 without waiting for chat startup chatter.
func formatWaveRoster(batch []waveLaunchItem) string {
	if len(batch) < 2 {
		return ""
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "[SQUAD WAVE ROSTER — %d concurrent orthogonal operators; stay strictly inside your own lane and hand off cross-lane leads via @<lane>]:", len(batch))
	for i, it := range batch {
		lane := strings.TrimSpace(it.line.Lane)
		if lane == "" {
			lane = it.line.Role
		}
		scope := strings.TrimSpace(it.line.ScopeKey)
		summary := strings.TrimSpace(it.line.Focus)
		if summary == "" {
			summary = strings.TrimSpace(it.line.Goal)
		}
		summary = clip(strings.Join(strings.Fields(summary), " "), 96)
		if scope != "" {
			fmt.Fprintf(&sb, "\n- #%d %s (%s/%s): %s", i+1, it.line.Role, lane, scope, summary)
		} else {
			fmt.Fprintf(&sb, "\n- #%d %s (%s): %s", i+1, it.line.Role, lane, summary)
		}
	}
	return sb.String()
}

// selectCTFOperatorTier routes analytical, audit, synthesis, and independent
// verification seats to the reason tier whenever configured, while keeping
// offensive striker lines on the code tier for 4D orthogonal Tier diversity.
func selectCTFOperatorTier(role OperatorRole, mission, currentTier string, router *llm.Router) string {
	if router == nil || len(router.ProfilesByTier("reason")) == 0 {
		return currentTier
	}
	if role == RoleVerifier {
		return "reason"
	}
	low := strings.ToLower(mission)
	for _, lane := range []string{
		"[lane: devils-advocate",
		"[lane: static-audit",
		"[lane: sym-exec",
		"[lane: cross-branch-synth",
		"[lane: dce-boundary-audit",
	} {
		if strings.Contains(low, lane) {
			return "reason"
		}
	}
	return currentTier
}

// planGoal is what the plan asks of one operator: the goal it was sent for, kept
// apart from the signal it ends up holding.
func planGoal(line board.PlanRole) string {
	return planGoalWithRoster(line, "")
}

func planGoalWithRoster(line board.PlanRole, waveRoster string) string {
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
	checkSuffix := ""
	if chk := strings.TrimSpace(line.Check); chk != "" {
		checkSuffix = " ACCEPTANCE CHECK: " + chk
	}
	var base string
	if line.Signal != "" && goal != "" {
		base = fmt.Sprintf("%sThe Commander's plan for this challenge sends you at this signal: %s%s", lanePrefix, goal, checkSuffix)
	} else if goal != "" {
		base = lanePrefix + "The Commander's plan for this challenge asks this of you: " + goal + checkSuffix
	} else {
		base = strings.TrimSpace(lanePrefix + checkSuffix)
	}
	if waveRoster == "" {
		return base
	}
	if base == "" {
		return waveRoster
	}
	return base + "\n" + waveRoster
}

// launchUnplanned is how a squad stage was launched before there were plans:
// one operator that picks its role from the signal it claims.
func (sr *SquadRunner) launchUnplanned(ctx context.Context, ch board.Challenge, dec commander.StageDecision, running int) {
	capOps := sr.maxOperators
	if dec.MaxOperators > 0 && dec.MaxOperators < capOps {
		capOps = dec.MaxOperators
	}
	if dec.Action == commander.ActionDualHetero {
		sigs, _ := sr.board.ActiveSignals(ctx, ch.ID, time.Now(), 0.05)
		role := RoleExploit
		if len(sigs) > 0 {
			role = SelectRoleForSignal(ch, sigs[0].Signal)
		} else {
			role = SelectRoleForSignal(ch, board.Signal{})
		}
		a, b, okB := pickDistinctFamilies(sr.router.ProfilesByTier(dec.Tier))
		sr.countOperator(ch.ID, role)
		sr.goRun(func() {
			sr.runOperator(ctx, ch, role, dec.Tier, a.ID, "angle_a", "", "Orthogonal angle A. Do not repeat DEAD_ENDS.")
		})
		if okB && running+1 < capOps {
			second := ""
			if len(sigs) > 1 {
				second = sigs[1].ID
			}
			sr.countOperator(ch.ID, role)
			sr.goRun(func() {
				sr.runOperator(ctx, ch, role, dec.Tier, b.ID, "angle_b", second, "Orthogonal angle B from a different model family.")
			})
		}
		return
	}
	sr.countOperator(ch.ID, "")
	sr.goRun(func() { sr.runOperator(ctx, ch, "", dec.Tier, "", "primary", "", "") })
}

// HasPendingPlanLines reports whether the active plan for challengeID still has
// unlaunched Wave-2+ downstream role lines waiting to start now that Wave 1 finished.
func (sr *SquadRunner) HasPendingPlanLines(challengeID string) bool {
	plan := sr.LatestPlan(challengeID)
	if plan == nil || len(plan.Roles) == 0 {
		return false
	}
	localWorkspace := sr.noFlags
	if !localWorkspace && sr.board != nil {
		if ch, err := sr.board.GetChallenge(context.Background(), challengeID); err == nil && ch != nil && len(ch.TargetEndpoints) == 0 {
			localWorkspace = true
		}
	}
	sr.mu.Lock()
	progress := sr.launchedOf[challengeID]
	if progress.workflow != nil && progress.planID == plan.Plan.ID {
		_, pending := progress.workflow.ready()
		sr.mu.Unlock()
		return pending
	}
	sr.mu.Unlock()
	ordered, _ := splitPlanWaves(plan.Roles, localWorkspace, true)
	total := 0
	for _, line := range ordered {
		total += line.Count
	}
	return progress.planID == plan.Plan.ID && progress.sent > 0 && progress.sent < total
}

// LatestPlan is the plan in force for one challenge, nil when it was never
// planned.
func (sr *SquadRunner) LatestPlan(challengeID string) *commander.PlanWithRoles {
	p, roles, err := sr.board.LatestPlan(context.Background(), challengeID)
	if err != nil || p == nil {
		return nil
	}
	return &commander.PlanWithRoles{Plan: *p, Roles: roles}
}

// SetFlagsOutstanding tells the runner which challenges still hold flags
// that were not captured. Nil, the default, means every challenge has one
// flag: the first accepted flag ends it, as it always did.
func (sr *SquadRunner) SetFlagsOutstanding(fn func(challengeID string) bool) {
	sr.flagsOutstanding = fn
}

// SetFlagProgress tells the runner how many flags a challenge has accepted and
// holds in total so multi-flag operators know to push past already-captured flags.
func (sr *SquadRunner) SetFlagProgress(fn func(challengeID string) (accepted, total int)) {
	sr.flagProgressFn = fn
}

// SetMultiFlagBonus installs a queue-aware callback deciding how much active
// budget bonus an intermediate flag capture grants.
func (sr *SquadRunner) SetMultiFlagBonus(fn func(ctx context.Context, ch board.Challenge) time.Duration) {
	sr.multiFlagBonusFn = fn
}

// markSolved is called when a flag of a challenge was accepted, whichever path
// found it: an automatic capture, the submit_flag tool, or the final JSON. It
// is the single place a challenge becomes solved. When the range says the
// challenge still holds flags that were not captured, the flag is recorded as
// loot and nothing else moves: the challenge stays open and its operators go on
// until the range says it is complete.
func (sr *SquadRunner) markSolved(ch board.Challenge, operatorID, flag, artifactID, steps string) {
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
					EvidenceArtifactID: artifactID, CreatorOperator: operatorID,
				})
			}
			sr.logf("[flag] accepted chal=%s operator=%s (new flag; more flags outstanding; +%s budget)", ch.ID, operatorID, grant)
		} else {
			sr.logf("[flag] duplicate chal=%s operator=%s (flag already captured; more flags outstanding)", ch.ID, operatorID)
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
			Summary: "steps: " + steps, EvidenceArtifactID: artifactID, CreatorOperator: operatorID,
		})
	}
	_ = sr.board.MarkSolved(ctx, ch.ID, flag)
	_ = evolution.DistillSolved(ctx, sr.board, ch.ID)
	sr.broadcastSolveDigest(ctx, ch)
	sr.CancelChallenge(ch.ID)
	sr.logf("[flag] accepted chal=%s operator=%s", ch.ID, operatorID)
}

// closeAttempt writes how a operator's try at a lead went. A operator that solved the
// challenge got somewhere; one that was stopped, or that never reached a
// model, did not get to try; one that wrote a dead end found the lead to be
// nothing; and anything else is a try that came to nothing.
func (sr *SquadRunner) closeAttempt(challengeID, attemptID string, leftAt time.Time, solved, stopped, madeDeadEnd bool, author string) {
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
		// What this operator said of the dead end it wrote, in its own words.
		ctx := context.Background()
		deads, _ := sr.board.DeadEndsSince(ctx, challengeID, leftAt.Unix()-1)
		i := 0
		for _, d := range deads {
			if author != "" && d.CreatorOperator != author {
				continue
			}
			if i == 3 {
				break
			}
			if i > 0 {
				note += "; "
			}
			note += d.Reason
			i++
		}
	}
	if err := sr.board.CloseAttempt(context.Background(), attemptID, outcome, note); err != nil {
		sr.logf("[operator] attempt %s was not closed: %v", attemptID, err)
	}
}

// planGoalApproach is what a operator meant to do with its lead, for the record of
// the attempt: the goal its mission named, else what the lead says.
func planGoalApproach(mission string, role OperatorRole) string {
	return string(role) + ": " + clip(board.FirstLine(mission), 200)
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

// operatorName is the name of a operator about to leave: the id of its run on the board.
// It is the challenge, the role and the angle, and a number the runner counts:
// one number for each operator it launches, for the whole life of the engine. The
// number is not taken from the clock: operators of one challenge, role and angle
// leave round after round and many at once, and two that left in the same
// microsecond had one name, so the second run was not written.
func (sr *SquadRunner) operatorName(challengeID, role, angle string) string {
	return fmt.Sprintf("%s_%s_%s_%d", safeDirName(challengeID), role, angle, sr.named.Add(1))
}

// LooksLikeFinalJSON reports whether a text reply carries the contract JSON.
func LooksLikeFinalJSON(text string) bool {
	var probe map[string]any
	return json.Unmarshal([]byte(extractJSON(text)), &probe) == nil
}

// countOperator counts a operator that is about to run on a challenge: it is what
// RunningOperators and ActiveScoutCount answer, and what keeps a challenge from
// being sent a operator while one is at work on it.
func (sr *SquadRunner) countOperator(challengeID string, role OperatorRole) {
	sr.mu.Lock()
	defer sr.mu.Unlock()
	sr.countOperatorLocked(challengeID, role)
}

func (sr *SquadRunner) countOperatorLocked(challengeID string, role OperatorRole) {
	sr.running[challengeID]++
	if role == RoleScout {
		sr.scouts[challengeID]++
	}
	sr.perChallenge[challengeID]++
}

// runOperator is the run of one operator that was counted already (countOperator). Its
// deferred end takes the count away again.
func (sr *SquadRunner) runOperator(ctx context.Context, ch board.Challenge, role OperatorRole, tier, pinnedProfile, angle, preferSignal, mission string) {
	sr.runAssignment(ctx, ch, role, tier, pinnedProfile, angle, preferSignal, mission, nil)
}

func (sr *SquadRunner) runAssignment(ctx context.Context, ch board.Challenge, role OperatorRole, tier, pinnedProfile, angle, preferSignal, mission string, line *workflowLine) {
	local := ch.LocalWorkflow(sr.noFlags, sr.startsTargets)
	readOnly := line != nil && line.readOnly
	accepted := false
	operatorID := sr.operatorName(ch.ID, string(role), angle)
	started := time.Now()
	// res and runErr are named so the deferred functions can read how the run
	// ended, whatever way it ends. The same goes for what the operator came to
	// hold: the lead, the attempt written on it, and whether the challenge was
	// solved along it. The deferred function settles the lead with them.
	var res runtime.RunResult
	var runErr error
	var claimed string
	var attemptID string
	var beforeDead int64
	var solved bool
	defer func() {
		// One broken operator must never take the engine down: the watchdog would
		// restart it into the same state and hit the same fault again.
		panicked := false
		if r := recover(); r != nil {
			panicked = true
			sr.mu.Lock()
			sr.panics++
			sr.mu.Unlock()
			sr.logf("[operator] panic recovered chal=%s operator=%s: %v", ch.ID, operatorID, r)
		}
		// The lead is settled here, so that it is settled however the operator
		// leaves, and before the operator counts as ended: whoever waits for the
		// last operator finds the board in order. A fault in it must not keep the
		// operator from counting as ended, which would wait for ever.
		func() {
			defer func() {
				if r := recover(); r != nil {
					sr.logf("[operator] the lead of %s was not settled: %v", operatorID, r)
				}
			}()
			sr.settleLead(ch, claimed, angle, attemptID, started, beforeDead, solved, panicked || ctx.Err() != nil, runErr, operatorID)
		}()
		sr.mu.Lock()
		if line != nil {
			switch {
			case panicked || ctx.Err() != nil:
				line.status = waitingForWork
			case accepted:
				line.status = delivered
			default:
				line.status = missingInput
			}
		}
		if sr.running[ch.ID] > 0 {
			sr.running[ch.ID]--
		}
		if role == RoleScout && sr.scouts[ch.ID] > 0 {
			sr.scouts[ch.ID]--
		}
		sr.done++
		sr.mu.Unlock()
	}()

	// A operator that works on a lead holds a lease on it, whichever way the lead
	// was chosen: the plan named it, the operator took the next free one, or the
	// operator chose it out of the open leads (claim_lead).
	//
	// A lead the plan names is claimed and never assumed, because a operator of an
	// earlier plan may still hold it; when the claim fails the operator takes the
	// strongest lead that is free, and its mission says so.
	//
	// A line of the plan that names no lead sends the operator in a direction. With
	// the autonomy switch on the operator then holds no lead when it leaves: its
	// mission names the direction and the open leads, and the operator takes the one
	// it chooses with claim_lead, or opens one of its own. With the switch off
	// it takes the strongest lead that is free when it leaves, as such a line
	// always did.
	//
	// The lease is taken for longer than any operator may work, whichever role
	// this one turns out to have.
	lease := sr.leaseTTL()
	claimed = ""
	named := false
	// choosing says the operator leaves without a lead and chooses one while it
	// works.
	choosing := false
	// aim is what this operator was sent at, in a few words the engine knows
	// without asking a model: the goal of the plan, the lead it holds, the
	// conclusion it checks. It is what the operator says in the room when it
	// leaves (tellRoomOfStart), where a mission is too long to say.
	var aim string
	var sig board.RankedSignal
	scopedLane := role != RoleScout && role != RoleBlitz && strings.HasPrefix(strings.TrimSpace(mission), "[LANE:") && strings.Contains(mission, "| SCOPE:")
	if role != RoleScout && role != RoleBlitz {
		if preferSignal != "" {
			if ok, err := sr.board.ClaimSignalLease(ctx, preferSignal, operatorID, angle, lease, time.Now()); err == nil && ok {
				claimed, named = preferSignal, true
			}
		}
		// A line that sends a operator to check a conclusion names its own work:
		// the operator checks the conclusion and reports, and works no lead.
		checking := role != "" && checkingConclusion(mission)
		if checking {
			aim = checkAim(mission)
			// What the check needs is written by the engine from the board:
			// the conclusion and the evidence it rests on, and how to say
			// what the check found (checkMission).
			if id := checkClaimID(mission); id != "" {
				mission = sr.checkMission(ctx, ch.ID, id, mission)
			}
		} else if scopedLane && preferSignal == "" {
			// When the Commander's model plan already assigned an exclusive
			// [LANE: ... | SCOPE: ...] partition, execute that partition directly
			// on Turn 1 without burning 2 extra turns on claim_lead boilerplate.
			aim = directionAim(mission)
		}
		if claimed == "" && preferSignal == "" && role != "" && sr.features.Autonomy && !checking && !scopedLane {
			choosing = true
			aim = directionAim(mission)
			mission = sr.directionMission(mission)
		}
		if claimed == "" && !choosing && !checking && !scopedLane {
			var ok bool
			if sig, ok = sr.claimNext(ctx, ch, angle, operatorID, lease); ok {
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
				mission = fmt.Sprintf("Signal [%s] is held by another operator; you hold signal [%s] (%s payload=%s). %s",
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
	// A operator that is not the first on its challenge is told in its mission
	// what the operators before it found dead. The board says it too, when the
	// operator reads it; but in the second real run the second and the third blitz
	// operator went and did what the first had done, with the board in hand.
	mission += sr.deadWaysNote(ctx, ch.ID, role)
	// The claim is written down as an attempt on the lead: who, with what in
	// mind, and from when. It is closed with how it went when the operator ends.
	if claimed != "" {
		approach := planGoalApproach(mission, role)
		attemptID, _ = sr.board.OpenAttempt(context.Background(), board.Attempt{
			ChallengeID: ch.ID, SignalID: claimed, OperatorID: operatorID, Role: string(role), Approach: approach,
			StartedAt: started,
		})
	}
	// The role decides the budget, so the lease must cover it from here on.
	// What a operator of the role may spend is the base budget of the registry,
	// times the scale the configuration named.
	spec, ok := RoleRegistry[role]
	if !ok {
		role = RoleExploit
	}
	spec = BudgetFor(role, sr.budgetScale)
	sr.mu.Lock()
	stageRem := sr.stageRemaining[ch.ID]
	sliceRem := sr.sliceRemaining[ch.ID]
	sr.mu.Unlock()
	boundedBlitz := role == RoleBlitz && stageRem > 0 && BudgetScale(sr.budgetScale) >= 0.1
	if boundedBlitz {
		if spec.RunBudget > BlitzMaxRunBudget {
			spec.RunBudget = BlitzMaxRunBudget
		}
		if stageRem > 0 {
			capStage := stageRem
			if capStage < 90*time.Second {
				capStage = 90 * time.Second
			}
			if capStage < spec.RunBudget {
				spec.RunBudget = capStage
			}
		}
	}
	if role != RoleScout {
		if sliceRem > 0 {
			// Leave room for ConcludeBudget + a 15s safety buffer inside the
			// remaining slice so the operator summarizes cleanly before park.
			capRun := sliceRem - spec.ConcludeBudget - 15*time.Second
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
	// Counted once the role is final: a squad operator picks its role from the
	// signal it claims.
	sr.mu.Lock()
	sr.launched[string(role)]++
	sr.mu.Unlock()
	workDir := sr.workDirForChallenge(ch)
	// The rtk switch turns off the denoising and nothing else. The artifact,
	// the flag scan and the untrusted wrapper stay: a flag is verified against
	// the artifact, so a operator without them could never get one accepted.
	filter := sr.filter
	if filter != nil && !sr.features.RTK {
		filter = filter.WithoutCompression()
	}

	var sess *runtime.Session
	// A submission must survive the fate of the operator that found the flag.
	onFlags := func(flags []string, artID, command string) {
		sr.flagsSeenIn(flags, artID, ch, operatorID, sess)
	}

	taskKind := ch.EffectiveTaskKind(sr.noFlags)
	nonCTFManaged := sr.noFlags && ch.TaskKind != "" && ch.TaskKind != board.TaskCTF
	var missionPack missionpkg.Pack
	if nonCTFManaged {
		missionPack = sr.missions().Resolve(taskKind)
		if missionPack.RoleBasedTier {
			switch role {
			case RoleScout:
				tier = "fast"
			case RoleVerifier, RoleNeuroSym:
				tier = "reason"
			default:
				if tier == "" || tier == "fast" {
					tier = "code"
				}
			}
		}
	} else if pinnedProfile == "" && role != RoleScout && role != RoleBlitz && sr.router != nil {
		// 4D orthogonal Tier diversity in CTF Squad waves: route verifier and
		// deep analytical/audit/synthesis lanes to the reason tier whenever
		// configured, while offensive striker lanes run on the code tier.
		tier = selectCTFOperatorTier(role, mission, tier, sr.router)
	}
	var factsNow []board.Fact
	var sigsNow []board.RankedSignal
	if role != RoleScout && sr.board != nil && taskKind != board.TaskWorkflow && taskKind != board.TaskWorkbench {
		factsNow, _ = sr.board.ListRecentFacts(ctx, ch.ID, 60)
		sigsNow, _ = sr.board.ActiveSignals(ctx, ch.ID, time.Now(), 0.05)
	}
	var tools []runtime.Tool
	if readOnly {
		tools = []runtime.Tool{
			workflowReader{runtime.NewReadFileTool(workDir), filter, ch.ID},
			workflowSearchTool{workDir: workDir, filter: filter, challenge: ch.ID},
			workflowSQLiteTool{workDir: workDir, filter: filter, challenge: ch.ID},
		}
	} else {
		proxyURL, socksURL := sr.proxyURLs()
		bashTool := runtime.NewBashTool(workDir, proxyURL, socksURL, filter, ch.ID, onFlags)
		pyTool := runtime.NewPyREPLTool(workDir, proxyURL, socksURL, ch.TargetEndpoints, filter, ch.ID, onFlags)
		defer pyTool.Close()
		artifactDir := sr.artifactDir()
		var shellTool runtime.Tool = bashTool
		if sr.lanes != nil && !local {
			shellTool = &dedupBashTool{inner: bashTool, coord: sr.lanes, challengeID: ch.ID, operatorID: operatorID}
		}
		tools = []runtime.Tool{
			shellTool,
			pyTool,
			runtime.NewReadFileTool(workDir, artifactDir),
			runtime.NewWriteFileTool(workDir),
		}
		if sr.lanes != nil && sr.maxOperators > 1 {
			tools = append(tools, &destructiveLockTool{coord: sr.lanes, challengeID: ch.ID, operatorID: operatorID})
		}
		tools = append(tools, sr.bgRegistry(ctx, ch.ID, workDir, filter, onFlags).Tools()...)
		for _, tool := range sr.extraTools {
			if tool.Def().Name == "arsenal_lookup" && (!sr.features.Arsenal || (taskKind != "" && !taskKind.IsSecurityMode())) {
				continue
			}
			tools = append(tools, tool)
		}
		if sr.mcp != nil {
			mcpServers := SelectMCPServers(role, spec.MCPServers, ch, taskKind, mission, factsNow, sigsNow)
			if len(mcpServers) > 0 {
				tools = append(tools, sr.mcp.DirectToolsInDir(mcpServers, filter, ch.ID, workDir, proxyURL, onFlags)...)
			}
		}
		// On a range that takes no flag there is no flag to hand in, and the operator
		// is not offered the tool for it.
		if !sr.noFlags {
			tools = append(tools, submitFlagTool{
				v: sr.validator, chal: ch.ID,
				onAccepted: func(flag, artifactID string) {
					sr.markSolved(ch, operatorID, flag, artifactID, stepsOf(sess, 12))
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
							EvidenceArtifactID: artifactID, CreatorOperator: operatorID,
						})
					}
				},
			})
		}
	}
	// The room of this challenge, and the board as it is now (causal-cone scoped
	// for specialist/lane operators so mid-run board_read preserves context pruning).
	var focusFn func() (string, string)
	if role != RoleScout {
		focusFn = func() (string, string) { return claimed, mission }
	}
	tools = append(tools, sr.sharedToolsWithFocus(ch, operatorID, role, focusFn)...)
	// The whole output of every earlier tool call, by the id printed above
	// it. A operator that lost an output reads it back instead of searching the
	// engine's files for it.
	tools = append(tools, &readArtifactTool{board: sr.board, challenge: ch.ID, operatorID: operatorID})
	hasDeliverables := false
	hasDeliverableCheck := false
	hasChecklist := false
	if nonCTFManaged && sr.board != nil {
		if missionPack.EnableDeliverables && role != RoleScout {
			if !readOnly {
				tools = append(tools, &deliverableCommitTool{
					board:      sr.board,
					challenge:  ch.ID,
					operatorID: operatorID,
					workDir:    workDir,
				})
				hasDeliverables = true
			}
			tools = append(tools, &deliverableCheckTool{
				board:      sr.board,
				challenge:  ch.ID,
				operatorID: operatorID,
				role:       string(role),
			})
			hasDeliverableCheck = true
		}
		if missionPack.EnableChecklist {
			tools = append(tools, &checklistUpdateTool{
				board:      sr.board,
				challenge:  ch.ID,
				operatorID: operatorID,
			})
			hasChecklist = true
		}
	}
	// A operator that chooses its lead takes it with this tool. The lead is held
	// from the moment it does, and the attempt on it is opened then, so the
	// operator's try at it is counted from the operator's own beginning.
	if choosing {
		tools = append(tools, &claimLeadTool{
			board: sr.board, challenge: ch.ID, operatorID: operatorID, role: string(role), angle: angle, leaseTTL: lease,
			onClaimed: func(lead string) {
				claimed = lead
				sr.mu.Lock()
				if sr.sessionSignals == nil {
					sr.sessionSignals = make(map[string]map[string]string)
				}
				if sr.sessionSignals[ch.ID] == nil {
					sr.sessionSignals[ch.ID] = map[string]string{}
				}
				sr.sessionSignals[ch.ID][operatorID] = lead
				sr.mu.Unlock()
				attemptID, _ = sr.board.OpenAttempt(context.Background(), board.Attempt{
					ChallengeID: ch.ID, SignalID: lead, OperatorID: operatorID, Role: string(role), Approach: planGoalApproach(mission, role),
					StartedAt: started,
				})
				_ = sr.board.OperatorClaimed(context.Background(), operatorID, lead)
			},
			logf: sr.logf,
		})
	}

	opCtx, opCancel := context.WithCancel(ctx)
	defer opCancel()
	// Every tool call is kept for the record of the run: it is what lets a
	// page say what a operator actually did, without reading its transcript.
	calls := &operatorCalls{}
	sr.mu.Lock()
	sr.calls[operatorID] = calls
	sr.mu.Unlock()
	defer func() {
		outcome := operatorOutcome(runErr, opCtx.Err(), &res)
		if line != nil && (outcome == "completed" || outcome == "concluded") {
			accepted = !line.needsEvidence || sr.workflowEvidence(context.Background(), ch.ID, operatorID)
			if !accepted {
				outcome = "missing_input"
				sr.logf("[workflow] task=%s worker=%s missing evidence, downstream blocked", ch.ID, operatorID)
			}
		}
		// Every tool call of the run is kept on the board, so a page can show
		// what a operator did after it is gone, including the calls a fence refused
		// and the ones cancelled before they finished.
		kept := make([]board.OperatorCall, 0, len(calls.list()))
		for _, c := range calls.list() {
			kept = append(kept, board.OperatorCall{Turn: c.Turn, Tool: c.Tool, Arguments: c.Arguments, Result: c.Result, At: c.At.UnixNano()})
		}
		sr.mu.Lock()
		delete(sr.calls, operatorID)
		sr.mu.Unlock()
		if len(kept) > 0 {
			_ = sr.board.SaveOperatorCalls(context.Background(), operatorID, kept)
		}
		_ = sr.board.EndOperatorRun(context.Background(), operatorID, outcome, res.Turns)
		_ = sr.board.CloseHelpOf(context.Background(), operatorID)
		// The looks the observer took at this operator are on the board; what it
		// held for the operator in memory is let go.
		if sr.observer != nil {
			sr.observer.Forget(operatorID)
		}
	}()
	isLocalWorkflow := local && (taskKind == board.TaskWorkflow || taskKind == board.TaskWorkbench || !taskKind.IsSecurityMode())
	maxTurns := 36
	if isLocalWorkflow {
		maxTurns = 24
	}
	checkpointEvery := 8
	isUpstreamDiscoveryWave := sr.HasPendingPlanLines(ch.ID)
	if line != nil {
		isUpstreamDiscoveryWave = line.needsEvidence
	}
	if role == RoleScout {
		// Bound fast structural recon so scouts map the workspace/endpoints in
		// <=2m and hand off budget cleanly to specialist operators.
		maxTurns = 8
		if isLocalWorkflow || taskKind == board.TaskAudit {
			maxTurns = 7
		}
		checkpointEvery = 0
	} else if role == RoleBlitz {
		if boundedBlitz {
			// Easy/Medium single-agent fast-path scheduled by Commander: bounded
			// to <=8m / 24 turns before handing off directly to multi-agent Squad.
			maxTurns = 24
			checkpointEvery = 8
		} else {
			maxTurns = 0
			checkpointEvery = 0
		}
	} else if readOnly {
		// Read-only parallel analysts (policy/schema/inventory) complete rapid
		// read/grep/sqlite_read extraction in <=10 turns (6 discovery + 4 record/flush)
		// leaving ample token headroom for Stage-1 dry-run/commit and Wave-2 audit.
		maxTurns = 10
		checkpointEvery = 0
	} else if isUpstreamDiscoveryWave {
		// Wave-1 upstream discovery specialists finish crisply in <=12 turns
		// and flush structured findings to the blackboard for Wave 2.
		maxTurns = 12
	} else if isLocalWorkflow {
		// Local file/DB workflows run crisp 24-turn waves with an 8-turn
		// deliverable commit checkpoint at turn 16.
		maxTurns = 24
	} else {
		// CTF, Pentest, and Source Audit deep parallel Striker/Verifier waves
		// run 36 turns so models have ample uninterrupted depth to build
		// end-to-end proofs and audit chains.
		maxTurns = 36
	}
	preConcludeNote := ""
	if readOnly {
		preConcludeNote = "Finish the read-only analysis NOW. Record every discovered rule, schema detail, sink, or state inventory via record_finding with its artifact_id, then conclude cleanly."
	} else if role != RoleScout {
		switch taskKind {
		case board.TaskWorkflow, board.TaskWorkbench:
			if hasDeliverables {
				preConcludeNote = "[EXECUTION & DELIVERABLE COMMIT CHECKPOINT — 8 TURNS REMAINING IN THIS WAVE] Stop exploratory file reading NOW! Persist every required deliverable cleanly via deliverable_commit (writing into deliverables/vN/ without modifying original input files), verify automatic structural checks pass, and record summary facts via record_finding before concluding."
			} else {
				preConcludeNote = "[EXECUTION & DELIVERABLE COMMIT CHECKPOINT — 8 TURNS REMAINING IN THIS WAVE] Stop exploratory file reading NOW! Run a deterministic script that applies verified updates cleanly (via any sanctioned CLI when present), writes/updates the complete required deliverable file(s) on disk, programmatically verifies output paths, headers/keys, totals, and invariants, and records your results via record_finding before concluding."
			}
		case board.TaskAudit:
			preConcludeNote = "[AUDIT EVIDENCE FLUSH CHECKPOINT — FINAL TURNS IN THIS WAVE] Stop broad file browsing and finalize your highest-confidence findings NOW! Verify dataflow/sanitizers, record every confirmed vulnerability or goal_met via record_finding (citing exact file:line, severity, and artifact_id), and document ruled-out paths as dead_ends."
		case board.TaskPentest:
			preConcludeNote = "[PENTEST PROOF & HANDOVER CHECKPOINT — FINAL TURNS IN THIS WAVE] Stop broad enumeration and verify your highest-impact finding or open goal NOW! Record every confirmed vulnerability, credential, or goal_met via record_finding with its proof artifact_id, save reusable PoC scripts in WORKSPACE, and log verified dead_ends so follow-on operators do not repeat your work."
		default:
			preConcludeNote = "[WAVE HANDOVER & EXPLOIT FLUSH CHECKPOINT — FINAL TURNS IN THIS WAVE] Stop broad enumeration and commit your highest-confidence exploit attempt NOW! Submit any captured flag via submit_flag immediately; save any working foothold, credential, token, or partial exploit chain into a reusable WORKSPACE script (e.g. foothold.py) and call record_finding (including verified dead_ends) so the next agent wave can pick up seamlessly without repeating your work."
		}
	}
	historyRoom := sr.HistoryRoom()
	if isLocalWorkflow && role != RoleScout {
		capRoom := 44000
		if readOnly {
			capRoom = 20000
		}
		if historyRoom <= 0 || historyRoom > capRoom {
			historyRoom = capRoom
		}
	}
	transcriptPath := filepath.Join(workDir, ".operators", operatorID, "transcript.jsonl")
	if sr.workRoot != "" {
		// Store transcripts under <dataDir>/transcripts/ OUTSIDE the open challenge
		// workspace so operators never stumble upon or ingest sibling JSONL transcripts.
		transcriptPath = filepath.Join(filepath.Dir(sr.workRoot), "transcripts", safeDirName(ch.ID), operatorID, "transcript.jsonl")
	}
	var warmContinue func(elapsed time.Duration, turns int) string
	// Scoped lane workers ([LANE: ... | SCOPE: ...]) and NoFlags goal-partitioned
	// workers must be allowed to conclude cleanly as soon as their assigned partition
	// or goal is complete rather than being forced to spin and spill across sibling lanes.
	if role != RoleScout && role != RoleBlitz && !scopedLane && !sr.noFlags && !isUpstreamDiscoveryWave {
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
			if sr.features.BoardSync {
				persistHow = "Persist your verified sub-finding or ruled-out check via record_finding"
			}
			return "[WARM-CONTEXT CONTINUE] Do not exit early with " + rem.Round(time.Minute).String() +
				" still remaining while the challenge is unsolved. " + persistHow +
				", call board_read(section=\"signals\") or check the LIVING STATE DIGEST, and immediately pivot to the highest-value remaining untested hypothesis in this same session. (If every viable angle is truly exhausted, emit your final JSON again.)"
		}
	}
	sess = runtime.NewSession(runtime.SessionConfig{
		ChallengeID:         ch.ID,
		OperatorID:          operatorID,
		Tier:                tier,
		PinnedProfileID: pinnedProfile,
		SystemPrompt: BuildPromptWithOptions(role, PromptOptions{
			TakesFlags:          !sr.noFlags,
			TaskKind:            taskKind,
			HasChat:             !sr.features.BoardSync || (role != RoleScout && role != RoleBlitz),
			HasRebuttals:        sr.features.Rebuttals,
			HasVotes:            sr.features.Votes,
			HasBounties:         sr.features.Bounties,
			HasRequestOp:        sr.features.RequestOperators,
			HasVerification:     sr.features.Verification,
			HasDeliverables:     hasDeliverables,
			HasDeliverableCheck: hasDeliverableCheck,
			HasChecklist:        hasChecklist,
			ReadOnly:            readOnly,
		}),
		RunBudget: spec.RunBudget,
		ConcludeBudget:      spec.ConcludeBudget,
		ConcludeNote:        concludeNoteOfOperator(),
		ContextWindow:       sr.router.WindowForTier(tier, pinnedProfile),
		HistoryRoom:         historyRoom,
		Completer:           sr.router,
		Tools:               tools,
		TranscriptPath:      transcriptPath,
		IsFinalText:         LooksLikeFinalJSON,
		InboxWithAck:        sr.inboxForWithAck(operatorID, ch.ID, string(role), missionLane(mission)),
		OnToolCall:          calls.record,
		MaxTurns:            maxTurns,
		CheckpointEvery:     checkpointEvery,
		PreConcludeNote:     preConcludeNote,
		WarmContinue:        warmContinue,
		ThinkingPrefixCache: sr.router != nil && sr.router.TierUsesThinking(tier, pinnedProfile),
		PreserveToolPrefix:  true,
		OnTurnComplete: func(turn int, trace []runtime.TraceEvent) {
			if turn == 1 || turn%3 == 0 {
				sr.board.UpdateOperatorTurns(context.Background(), operatorID, turn)
			}
			if !sr.features.Observer || sr.observer == nil {
				return
			}
			cp := append([]runtime.TraceEvent(nil), trace...)
			ran := time.Since(started)
			view := observer.OperatorView{
				Ran:       ran,
				Challenge: observer.ChallengeView{Title: ch.Title, Description: ch.Description, Targets: ch.TargetEndpoints, TaskKind: string(taskKind)},
				Mission:   mission,
				Role:      string(role),
				Trace:     cp,
			}
			applyDecision := func(dec observer.Decision) {
				if dec.Working != "" {
					sr.logf("[observer] look chal=%s operator=%s ran=%s working=%q on_course=%v", ch.ID, operatorID, ran.Round(time.Second), clip(dec.Working, 200), dec.OnCourse)
				}
				switch dec.Action {
				case "steer":
					sr.logf("[observer] steer chal=%s operator=%s reason=%q", ch.ID, operatorID, clip(dec.Reason, 160))
					sess.Steer(dec.Guidance)
				case "ask":
					// Under quiet BoardSync mode, steer the looping operator directly without
					// broadcasting a PEER HELP REQUEST interrupt to healthy siblings.
					if !sr.features.BoardSync {
						sr.askRoomFor(opCtx, ch.ID, operatorID, role, dec.Reason)
						sr.logf("[observer] help asked chal=%s operator=%s reason=%q", ch.ID, operatorID, clip(dec.Reason, 160))
					} else {
						sr.logf("[observer] boardsync-steer chal=%s operator=%s reason=%q", ch.ID, operatorID, clip(dec.Reason, 160))
					}
					sess.Steer(dec.Guidance)
				case "kill":
					sr.logf("[observer] kill chal=%s operator=%s reason=%q (graceful conclude)", ch.ID, operatorID, clip(dec.Reason, 160))
					sess.SoftStop()
					time.AfterFunc(60*time.Second, opCancel)
				}
			}
			// Run zero-token deterministic loop/spin rules synchronously so any
			// steer lands before the very next turn starts.
			if dec, hit := sr.observer.CheckDeterministic(opCtx, ch.ID, operatorID, view); hit {
				applyDecision(dec)
				return
			}
			// Tracked like an operator: a periodic LLM inspection still in flight
			// at shutdown spends tokens that belong to this run.
			sr.goRun(func() {
				applyDecision(sr.observer.InspectModel(opCtx, ch.ID, operatorID, view))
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
	sr.sessions[ch.ID][operatorID] = sess
	if claimed != "" {
		if sr.sessionSignals == nil {
			sr.sessionSignals = make(map[string]map[string]string)
		}
		if sr.sessionSignals[ch.ID] == nil {
			sr.sessionSignals[ch.ID] = map[string]string{}
		}
		sr.sessionSignals[ch.ID][operatorID] = claimed
	}
	sr.mu.Unlock()
	defer func() {
		sr.mu.Lock()
		if m := sr.sessions[ch.ID]; m != nil {
			delete(m, operatorID)
			if len(m) == 0 {
				delete(sr.sessions, ch.ID)
			}
		}
		if sm := sr.sessionSignals[ch.ID]; sm != nil {
			delete(sm, operatorID)
			if len(sm) == 0 {
				delete(sr.sessionSignals, ch.ID)
			}
		}
		sr.mu.Unlock()
	}()

	beforeDead, _ = sr.board.CountDeadEnds(ctx, ch.ID)
	if local {
		sr.seedWorkflowInbox(ctx, ch.ID, operatorID, string(role), missionLane(mission))
	}
	var boardView string
	if role == RoleScout {
		boardView, _ = sr.board.RenderCompactBoard(ctx, ch.ID, time.Now())
	} else {
		boardView, _ = sr.board.RenderFocusedBoard(ctx, ch.ID, claimed, mission, time.Now())
	}
	boardView = commander.RewriteStaleTargets(boardView, ch.TargetEndpoints)
	mission = commander.RewriteStaleTargets(mission, ch.TargetEndpoints)
	readAtStart := board.RecordsInBoardText(boardView)
	angleLabel := angle
	if angleLabel == "" {
		angleLabel = "primary"
	}
	// What the others on this challenge are at goes into the first request
	// itself, after the mission: it is true at the moment the operator leaves, and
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
		loopbackNote := ""
		if strings.Contains(curEP, "127.0.0.1:") || strings.Contains(curEP, "localhost:") {
			loopbackNote = " On loopback targets, NEVER run full-range port scans (nmap -p-) against 127.0.0.1 because unrelated local ports belong to other services; if an endpoint closes after a reset, call board_read() or check unread room messages for the updated target port."
		}
		targetNote = fmt.Sprintf("\nCURRENT TARGET ENDPOINT(S): %s (ALWAYS use ONLY these current address(es); any different 10.0.x.x IP in older board facts/chat is stale from a prior container slot and may belong to another challenge).%s%s", curEP, loopbackNote, restartNote)
	} else {
		targetNote = "\nLOCAL WORKSPACE TASK: there is NO remote network target host for this challenge; all project files and inputs are already inside your current WORKSPACE directory ($PWD). Do NOT scan network ports or search parent directories outside WORKSPACE."
	}
	multiFlagNote := ""
	if !sr.noFlags && sr.flagProgressFn != nil {
		if taken, total := sr.flagProgressFn(ch.ID); total > 1 {
			multiFlagNote = fmt.Sprintf("\nMULTI-FLAG CHALLENGE: %d of %d flags already captured (%d remaining). Do NOT re-verify or re-submit already-captured flags; persist working foothold/login/tunnel commands in a reusable workspace script (e.g. foothold.py) and push forward to the next privilege level, service, or internal host to capture the remaining flags.", taken, total, max(0, total-taken))
		}
	}
	if role != RoleScout && sr.board != nil {
		if runs, rerr := sr.board.OperatorRunsOf(ctx, ch.ID); rerr == nil {
			priorSpec := 0
			for _, rn := range runs {
				if rn.Role != string(RoleScout) && rn.Outcome != "" {
					priorSpec++
				}
			}
			if priorSpec >= 1 && !readOnly {
				if isLocalWorkflow {
					multiFlagNote += "\nRELAY WAVE EXECUTION MANDATE: Prior analysts already mapped the workspace rules, contracts, and state — call board_read(section=\"facts\") on Turn 1 and keep targeted verification reads brief (do not spend >6 turns reading without executing; commit live state and required deliverables well before the turn limit).\n" +
						"STAGED DRY-RUN -> SELF-AUDIT -> CLEAN COMMIT: When a local CLI mediates mutations against a database/audit log, inspect its source/help first, open databases read-only (`?mode=ro`) in helper scripts, stage and validate against a temporary copy under `.tmp/` when supported, then commit cleanly once (removing `.tmp/` afterward) and verify all required deliverables (paths, column/key names, exact tokens, numeric types, and reconciled totals) directly on disk."
				} else if taskKind == board.TaskAudit {
					multiFlagNote += "\nRELAY WAVE AUDIT MANDATE: Prior analyst(s) already mapped the repository structure and initial leads (see LIVING STATE DIGEST and FACTS). Do NOT re-list the whole tree: jump directly into unverified high-risk sinks, trace caller-to-sink dataflows, confirm or refute existing hypotheses, and record concrete file:line findings via record_finding."
				} else if !local {
					multiFlagNote += "\nRELAY WAVE EXECUTION MANDATE: Prior specialist agent(s) already mapped this target (see LIVING STATE DIGEST, HOT SIGNALS payload, reusable scripts in WORKSPACE, and the full handover 'What I advise as the next step' in DISCUSSION ROOM above). Do NOT re-run broad directory/port scans or re-audit files already documented on the board: build directly on prior footholds/scripts and test the highest-value next step within your FIRST 3-5 TURNS."
				}
			}
		}
	}
	apgNote := ""
	if role != RoleScout && sr.board != nil && taskKind.IsSecurityMode() {
		flagTot := 1
		if !sr.noFlags && sr.flagProgressFn != nil {
			_, flagTot = sr.flagProgressFn(ch.ID)
		}
		if taskKind == board.TaskAudit {
			apgNote = BuildDynamicTacticalCards(ch, factsNow, sig.Signal, mission, flagTot)
		} else {
			apgNote = BuildDynamicTacticalCards(ch, factsNow, sig.Signal, mission, flagTot) + WebAPGChecklist(ch, factsNow)
		}
		sr.mu.Lock()
		matcher := sr.arsenalMatcher
		sr.mu.Unlock()
		if sr.features.Arsenal && matcher != nil {
			var corpus strings.Builder
			corpus.WriteString(ch.Title)
			corpus.WriteByte('\n')
			corpus.WriteString(ch.Description)
			for _, f := range factsNow {
				corpus.WriteByte('\n')
				corpus.WriteString(f.Title)
				corpus.WriteByte(' ')
				corpus.WriteString(f.Summary)
			}
			if hints := strings.TrimSpace(matcher(corpus.String())); hints != "" {
				apgNote += "\n\n[OFFLINE ARSENAL / CVE ADVISORIES MATCHED TO OBSERVED STACK (verify exact version before exploiting)]\n" + clip(hints, 2200)
			}
		}
	}
	if readOnly {
		mission += "\nThis assignment is strictly read-only. Use search_files (action='list' or 'grep'), sqlite_read (for state.db), and read_file, citing artifact_id via record_finding. Leave all mutations and deliverables to the downstream writer."
	}
	if line != nil && line.needsEvidence {
		mission += "\nThe next stage requires a recorded fact with a title and a supporting artifact from this workspace. If an input is missing, report the blocker."
	}
	filesNote := workspaceInventory(workDir)
	prompt := fmt.Sprintf("%s\n\n### MISSION (%s)\n%s%s%s\nWORKSPACE: %s (shared by every operator on this challenge; keep all temporary files here or in $TMPDIR, NEVER read/write shared /tmp which contains other challenges' files)%s%s",
		boardView, angleLabel, mission, targetNote, multiFlagNote, workDir, filesNote, apgNote) + sr.othersAtWork(ctx, ch.ID, operatorID)
	// The time a operator was sent with is in the line, to be read next to the
	// time it took. A operator is bound by its time alone.
	sr.logf("[operator] start chal=%s operator=%s role=%s tier=%s profile=%s signal=%s budget=%s mission=%q",
		ch.ID, operatorID, role, tier, orDefault(pinnedProfile, "any"), orDefault(claimed, "none"),
		spec.RunBudget, clip(mission, 160))

	// The run is written down before the operator leaves, with the mission and the
	// signal it took, and what the board told it. These rows outlive the lease,
	// which is released when the operator ends.
	if err := sr.board.StartOperatorRun(context.Background(), board.OperatorRun{
		ID: operatorID, ChallengeID: ch.ID, Role: string(role), Tier: tier, ProfileID: pinnedProfile,
		StartedAt: started.Unix(), StartedNS: started.UnixNano(), Mission: mission, Claimed: claimed,
	}); err != nil {
		sr.logf("[operator] could not write the run of %s: %v", operatorID, err)
	}
	if len(readAtStart) > 0 {
		_ = sr.board.RecordOperatorReads(context.Background(), operatorID, readAtStart)
	}
	// Seed chat_reads to the current tail of this challenge's room and the global
	// room. The recent room tail is already in boardView; without seeding, Turn 1
	// dumps the entire historical room into msg[2] (40k-140k chars on long runs).
	if !local {
		_ = sr.board.MarkAllReadFor(context.Background(), operatorID, ch.ID)
	}
	// The operator says in the room what it is at, before its first request: the
	// operators that leave after it read it there, and in the board the next one
	// is shown.
	sr.tellRoomOfStart(context.Background(), ch.ID, operatorID, role, aim)
	res, runErr = sess.Run(opCtx, prompt)
	tokens, _ := sr.board.OperatorTokenTotal(context.Background(), operatorID)
	solved, flag, proven, written := false, "", "", 0
	if runErr == nil && res.FinalText != "" {
		// A flag of the report goes to the range whatever the range counts.
		// Whether it ends the challenge is for markSolved to decide, with the
		// range's word: so the report alone never writes the challenge solved
		// while the challenge holds flags to take.
		outstanding := sr.flagsOutstanding != nil && sr.flagsOutstanding(ch.ID)
		solved, flag, proven, written = storeOperatorOutput(context.Background(), sr.board, sr.validator, ch, operatorID, res.FinalText, time.Now(), sr.features.DeadEnds, !outstanding, sr.logf, local)
		if flag != "" {
			sr.markSolved(ch, operatorID, flag, proven, stepsOf(sess, 12))
		}
		// A check the operator wrote of a conclusion is said in the room too, under
		// its name: whether the conclusion stands, and why.
		sr.sayCheckInTheRoom(context.Background(), ch.ID, operatorID, string(role))
		sr.postRebuttals(context.Background(), ch, operatorID, string(role), res.FinalText)
		sr.postHandover(context.Background(), ch, operatorID, string(role), claimed, res.FinalText)
	}
	elapsed := time.Since(started)
	sr.logf("[operator] end chal=%s operator=%s role=%s turns=%d reason=%s nudges=%d tokens=%d elapsed=%s solved=%v err=%v",
		ch.ID, operatorID, role, res.Turns, res.TerminatedBy, res.Nudges, tokens, elapsed.Round(time.Millisecond), solved, clip(errText(runErr), 200))
	// A report that puts nothing on the board after hardly any run time is the
	// sign of a operator that cannot work: the next one on this challenge waits.
	// Not a operator that cannot work: one that was ended on a forbidden technique
	// did its little on purpose, and the next operator is not held back for it.
	sr.noteOperatorEnd(ch.ID, !solved && runErr == nil && res.TerminatedBy != "forbidden" && written == 0 && elapsed < spec.RunBudget/10, emptyOperatorPause)

	if role == RoleScout {
		sr.afterScout(ch, operatorID, workDir)
	}
}

// afterScout leaves two things behind for the operators that follow: the contextual
// wordlist in the shared workspace, and the sibling playbook if one exists.
func (sr *SquadRunner) afterScout(ch board.Challenge, operatorID, workDir string) {
	ctx := context.Background()
	fresh, err := sr.board.GetChallenge(ctx, ch.ID)
	if err != nil {
		return
	}
	kind := fresh.EffectiveTaskKind(sr.noFlags)
	if kind != board.TaskAudit && kind != board.TaskWorkflow && !sr.hasSignalTitle(ctx, ch.ID, "contextual wordlist") {
		words := evolution.WordlistForChallenge(fresh.Title, fresh.TargetEndpoints, []int{2026, 2027})
		if len(words) > 0 {
			path := filepath.Join(workDir, "wordlist.txt")
			if err := os.WriteFile(path, []byte(strings.Join(words, "\n")+"\n"), 0o644); err == nil {
				payload, _ := json.Marshal(map[string]any{"path": path, "entries": len(words)})
				_, _ = sr.board.EmitSignal(ctx, board.Signal{
					ChallengeID: ch.ID, Kind: board.SigCredential, Title: "contextual wordlist",
					PayloadJSON: string(payload), PriorityBase: 3, CreatorOperator: operatorID, CreatedAt: time.Now(),
				})
			}
		}
	}
	if mem, err := evolution.FindSiblingPlaybook(ctx, sr.board, fresh.Title); err == nil && mem != nil {
		if !sr.hasSignalTitle(ctx, ch.ID, "sibling playbook") {
			_, _ = sr.board.EmitSignal(ctx, board.Signal{
				ChallengeID: ch.ID, Kind: board.SigVulnLead, Title: "sibling playbook " + mem.FamilyTag,
				PayloadJSON: clip(mem.WinningChain, 1500), PriorityBase: 6, CreatorOperator: operatorID, CreatedAt: time.Now(),
			})
		}
	}
}

func (sr *SquadRunner) hasSignalTitle(ctx context.Context, challengeID, prefix string) bool {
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

// workspaceInventory summarizes existing files in the challenge workspace so
// follow-on operators can immediately reuse downloaded binaries, source, and scripts.
func workspaceInventory(workDir string) string {
	entries, err := os.ReadDir(workDir)
	if err != nil || len(entries) == 0 {
		return ""
	}
	var items []string
	var highlights []string
	for _, e := range entries {
		name := e.Name()
		if name == ".operators" || name == ".tmp" {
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
			// follow-on operators never miss discoveries sitting on disk.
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

// leaseTTL is how long a lease on a lead is taken for: longer than any operator
// may work at the budget scale the squad was given, its last word included,
// so a lease never runs out under a operator that is still at work on its lead.
func (sr *SquadRunner) leaseTTL() time.Duration {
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

// extractJSON returns the report object in a operator's final answer. Models wrap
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
