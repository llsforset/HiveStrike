package commander

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/llsforset/blacklance/internal/arena"
	"github.com/llsforset/blacklance/internal/board"
	"github.com/llsforset/blacklance/internal/mission"
)

type OperatorSpawner interface {
	SpawnForStage(ctx context.Context, ch board.Challenge, dec StageDecision) error
	CancelChallenge(challengeID string)
	ActiveSolveChallenges() int
	ActiveScoutCount() int
	RunningOperators(challengeID string) int
}

type CommanderConfig struct {
	MaxConcurrentChallenges int
	MaxScoutConcurrency     int
	ReasonBudgetRatio       float64
	DisableFastPath         bool
	// Dynamic operator pool (BLACKLANCE). When MaxTotalOperators > 0 (or
	// MinOperatorsPerChallenge > 0), ComputeQuotasWithTopology distributes up
	// to MaxTotalOperators across active challenges; otherwise
	// MaxOperatorsPerChallenge is the static per-challenge cap (0 means 3).
	MaxTotalOperators        int
	MinOperatorsPerChallenge int
	MaxOperatorsPerChallenge int
	// ChallengeBudget is how much active time a challenge is given before
	// the ladder parks it. The stages of the ladder divide it in the
	// proportion they always had. Zero means the default, which
	// ChallengeBudget names.
	ChallengeBudget time.Duration
}

type Commander struct {
	board      *board.Board
	arena      arena.Client
	spawner    OperatorSpawner
	cfg        CommanderConfig
	retryFlags func(context.Context) error
	health     func() bool
	// planner divides the work of a squad stage. Nil means the commander divides
	// it by rule.
	planner Planner
	// gate is asked before operators are sent at a challenge. A range that
	// starts its targets answers here whether the challenge's target is
	// running; nil means nothing has to be started.
	gate func(ctx context.Context, challengeID string) error
	// startsTargets says whether the range starts the targets of its
	// challenges, as opposed to listing their addresses. See
	// SetStartsTargets.
	startsTargets bool
	// hintGate is asked before a hint is read for a challenge. Nil means the
	// commander decides by its own rule on the challenge's points; otherwise the
	// gate decides, and no hint is read when it says no.
	hintGate func(challengeID string) bool
	// resetter closes the target of a challenge so that it is started again,
	// for a challenge the ladder is about to park. Nil means the range starts
	// no targets: nothing is ever reset.
	resetter func(ctx context.Context, challengeID string) (bool, error)
	// canReset reports whether challengeID currently holds a started target with
	// resets remaining, so Commander never hard-cancels operators before a no-op
	// reset. Nil assumes resetter may proceed.
	canReset func(challengeID string) bool
	// releaser closes the target of a challenge when it is parked so its
	// platform slot is freed immediately for waiting challenges.
	releaser func(ctx context.Context, challengeID string) error
	// flagCountFn reports total flags for a challenge (>1 for multi-flag chains).
	flagCountFn func(challengeID string) int
	// flagProgressFn reports (taken, total) flags for ROI-weighted scheduling.
	flagProgressFn func(challengeID string) (taken, total int)
	// arsenalMatcher returns formatted offline CVE/advisory hints matching text.
	arsenalMatcher func(text string) string
	// healthCheck verifies whether a target container is still reachable before
	// consuming a reset slot on park. Nil preserves legacy blind-reset behavior.
	healthCheck func(ctx context.Context, endpoints []string) bool
	// peerGrace is how long Commander waits before answering a help request when
	// >=2 operators are active on the same challenge (gives peers a chance first).
	peerGrace time.Duration

	mu      sync.Mutex
	seenOps map[string]struct{}
	// held is why the ladder is standing still. The two reasons are kept
	// apart: the gateway coming back clears its own, never the operator's.
	held struct {
		gateway  bool
		operator bool
	}
	// plannedAt is when a challenge was last planned, by challenge id.
	plannedAt map[string]time.Time
	// met is the challenges whose meeting was held, by id. A meeting is held
	// before the first plan of a challenge that comes from a model; a plan
	// made by rule, because no model answered, does not count, so that the
	// meeting is held when a model is there to be asked.
	met map[string]bool
	// toldUndermined is, by challenge id, the set of refuted leads the commander
	// already told the room of when lines of the plan in force rested on them.
	// A set is told once: the room would refuse the same line again, and the
	// commander must go on to divide the work again.
	toldUndermined map[string]string
	// autonomy says plans name directions and the operators choose their leads.
	autonomy bool
	// requestOperators says the commander reads the requests of operators for other operators
	// and answers them.
	requestOperators bool
	// verification says the commander sends a operator to check a conclusion no other
	// operator checked.
	verification bool
	// takesFlags says whether the range takes flags; it is told to whichever
	// planner is set, as autonomy is. It is true until the commander is told
	// otherwise, as every range took flags before.
	takesFlags bool
	// bounties says the unclaimed bounties of a challenge are put to the
	// commander as directions.
	bounties bool
	// votes says the commander is told of the votes of the operators on the board
	// before it plans.
	votes bool
	// disputes says the commander reads what the room left open before it
	// plans: help requests no operator answered and disputes nobody settled.
	disputes bool
	// council says whether a deliberation meeting is enabled, councilMode
	// selects when it convenes ("first" | "auto" | "off"), and
	// distinctProfilesFn returns healthy distinct planning profile IDs.
	council            bool
	councilMode        CouncilMode
	distinctProfilesFn func() []string
	// roundStartFlags and stalledRounds track squad rounds that closed with
	// zero newly captured flags so CouncilAuto convenes once on genuine stall.
	roundStartFlags map[string]int
	stalledRounds   map[string]int
	// hasUntouchedPending tracks whether Phase-1 untried challenges remain in queue.
	hasUntouchedPending bool
	tickedOnce          bool
	// adaptiveDifficulty says the difficulty is corrected as the work goes,
	// and the number of operators follows it.
	adaptiveDifficulty bool
	// roundOpen holds, for each challenge that was sent a round of the
	// squad, that the round is not yet looked at for a raise of the
	// difficulty.
	roundOpen map[string]bool
	// allowlist restricts scheduling to listed challenge IDs when non-empty.
	allowlist map[string]bool
	// no-progress tracking per challenge for soft quota shrink (8 -> 4 -> 2).
	lastProgress map[string]board.ProgressSnapshot
	noProgress   map[string]int
	// resetReplayUntil enforces a 1-operator exclusive replay window right after
	// a reset when a proven primitive already exists on the board.
	resetReplayUntil map[string]time.Time
	// stickyNoContender prevents closing a container when no other challenge is
	// waiting for a slot; enabled automatically when dynamic pool is active.
	stickyNoContender bool
	// awaitingRestart tracks challenges whose target was just reset and must
	// pass the spawn gate with a live endpoint before planning/spawning resumes.
	awaitingRestart map[string]bool
	// wideBoardCache caches DetectWideBoardTopology per challenge board_version
	// so every 5s tick avoids re-querying 60 facts + active signals when nothing changed.
	wideBoardCache map[string]cachedWideBoard
	// trackSignalVer remembers the last board_version inspected for runtime
	// cross-domain TrackFullChain upgrade so idle ticks issue zero extra queries.
	trackSignalVer map[string]int64
	// capped holds challenges parked by token cap so endgame unfreeze skips them.
	capped map[string]bool
	// plateau marks challenges with >=2 consecutive waves lacking substantive
	// L2/L3 output so they yield scarce target slots to waiting peers.
	plateau map[string]bool
	// postHintStopSec records the post-hint active-elapsed stop-loss ceiling so
	// stickyNoContender stops endlessly extending after a post-hint sprint.
	postHintStopSec map[string]int64
	// Output-driven milestone lease & Pass-2 fair rotation tracking:
	// visitStartSec records ActiveElapsedSec when the current slot visit began;
	// visitBaseSubstantive holds (Flags + Substantive) at the start of the visit
	// or last milestone grant; visitMilestoneStep counts +15m milestone extensions
	// in this continuous visit; visitNoOutputWaves counts consecutive zero-output
	// waves in this visit; lastZeroParkSeq orders cooldown rotation across passes.
	visitStartSec        map[string]int64
	visitWallStart       map[string]time.Time
	workflowAdmission    map[string]time.Time     // first active interval can start partway through a tick
	activeFraction       map[string]time.Duration // unfinished seconds on sub-second workspace ticks
	visitBaseSubstantive map[string]int
	visitMilestoneStep   map[string]int
	visitNoOutputWaves   map[string]int
	visitWrapUpNotified  map[string]bool
	parkRotationSeq      uint64
	lastZeroParkSeq      map[string]uint64
	// 4-tier escalating rotation tracking:
	// round4Stale counts consecutive Round-4+ (20m review) visits without new
	// substantive progress (flag or L2/L3 breakthrough); >=2 deprioritizes the
	// challenge behind active peers. keepAliveRound tracks in-place tier steps
	// when zero waiting peers exist so warm containers still walk 15m->30m->60m->20m.
	round4Stale    map[string]int
	keepAliveRound map[string]int
	// Non-blocking async planning state (enabled via SetAsyncPlanning):
	asyncPlanning bool
	planInFlight  map[string]*inFlightPlan
	readyPlans    map[string]readyPlan
	planReady     chan struct{}
	planWG        sync.WaitGroup

	// Pluggable scenario packs & scheduling policies (CTF defaults to CTFPolicy
	// with zero behavioral change; non-CTF modes route to WorkbenchPolicy or
	// EngagementPolicy dynamically per task).
	missions *mission.Registry
	policies *PolicyRegistry
}

// SetMissions installs a custom Mission Pack registry on this Commander.
func (q *Commander) SetMissions(r *mission.Registry) {
	q.mu.Lock()
	q.missions = r
	q.mu.Unlock()
}

// Missions returns the active mission pack registry (defaulting to mission.DefaultRegistry()).
func (q *Commander) Missions() *mission.Registry {
	q.mu.Lock()
	r := q.missions
	q.mu.Unlock()
	if r != nil {
		return r
	}
	return mission.DefaultRegistry()
}

// Policies returns the active SchedulePolicy registry.
func (q *Commander) Policies() *PolicyRegistry {
	q.mu.Lock()
	r := q.policies
	q.mu.Unlock()
	if r != nil {
		return r
	}
	return DefaultPolicyRegistry()
}

// nonCTFPolicy resolves the pluggable mission Pack and SchedulePolicy for
// non-CTF tasks. Returns ok=false for all CTF runs (q.takesFlags==true) and
// legacy untagged tasks (TaskKind=="") so existing CTF & benchmark scheduling
// runs untouched.
func (q *Commander) nonCTFPolicy(c board.Challenge) (mission.Pack, SchedulePolicy, bool) {
	if q.takesFlags {
		return mission.Pack{}, nil, false
	}
	if c.TaskKind == "" || c.TaskKind == board.TaskCTF {
		return mission.Pack{}, nil, false
	}
	pack := q.Missions().Resolve(c.TaskKind)
	pol := q.Policies().ForPack(pack)
	if pol == nil || pol.Name() == "ctf" {
		return pack, pol, false
	}
	return pack, pol, true
}

func (q *Commander) buildTaskSnapshot(ctx context.Context, c board.Challenge, pack mission.Pack, elapsed time.Duration, waitingPeers, easyQueueEmpty bool, reasonShare float64) TaskSnapshot {
	conc := q.Missions().EffectiveConcurrency(pack.Kind)
	q.mu.Lock()
	np := q.noProgress[c.ID]
	noOut := q.visitNoOutputWaves[c.ID]
	q.mu.Unlock()

	runs, _ := q.board.OperatorRunsOf(ctx, c.ID)
	completedOps := 0
	activeOps := map[string]bool{}
	for _, r := range runs {
		if r.Outcome != "" {
			completedOps++
		} else {
			activeOps[r.ID] = true
		}
	}
	var chkStats board.ChecklistStats
	if pack.EnableChecklist {
		_, _ = q.board.ResetStaleTestingChecklist(ctx, c.ID, activeOps)
		chkStats, _ = q.board.ChecklistSummary(ctx, c.ID)
	}
	var dlvVerdict board.DeliverableVerdict
	if pack.EnableDeliverables {
		dlvVerdict, _ = q.board.EvaluateDeliverableAcceptance(ctx, c.ID)
	}
	unver, _ := q.board.UnverifiedConclusions(ctx, c.ID)
	rtState, _ := q.board.GetTaskPhase(ctx, c.ID)
	round := rtState.Round
	if round <= 0 {
		round = c.ParkCount + 1
	}
	if round <= 0 {
		round = 1
	}
	return TaskSnapshot{
		Challenge:       c,
		Pack:            pack,
		Concurrency:     conc,
		Elapsed:         elapsed,
		RunningOps:      q.spawner.RunningOperators(c.ID),
		CompletedOps:    completedOps,
		NoProgress:      np,
		NoOutputWaves:   noOut,
		Round:           round,
		WaitingPeers:    waitingPeers,
		EasyQueueEmpty:  easyQueueEmpty,
		ReasonShare:     reasonShare,
		ReasonCap:       q.cfg.ReasonBudgetRatio,
		ChallengeBudget: q.cfg.ChallengeBudget,
		Checklist:       chkStats,
		Deliverable:     dlvVerdict,
		UnverifiedCnt:   len(unver),
	}
}

// SetAdaptiveDifficulty says whether the difficulty of a challenge is
// corrected as the work goes: raised when a round of the squad ends without
// a flag, lowered when the challenge is solved fast. The number of operators a
// plan may name follows the difficulty only while it is on.
func (q *Commander) SetAdaptiveDifficulty(on bool) { q.adaptiveDifficulty = on }

// SetDisputes says whether the commander reads what the room left open before it
// plans: help requests no operator answered and disputes nobody settled.
func (q *Commander) SetDisputes(on bool) { q.disputes = on }

// CouncilMode controls when the commander convenes a multi-role deliberation
// meeting before dividing squad work.
type CouncilMode string

const (
	CouncilOff   CouncilMode = "off"
	CouncilFirst CouncilMode = "first"
	CouncilAuto  CouncilMode = "auto"
)

// SetCouncilPolicy configures adaptive or explicit council deliberation along
// with an optional dynamic provider of healthy distinct planning profile IDs.
func (q *Commander) SetCouncilPolicy(mode CouncilMode, distinctProfiles func() []string) {
	q.mu.Lock()
	switch mode {
	case CouncilOff:
		q.council = false
		q.councilMode = CouncilOff
	case CouncilFirst:
		q.council = true
		q.councilMode = CouncilFirst
	default:
		q.council = true
		q.councilMode = CouncilAuto
	}
	q.distinctProfilesFn = distinctProfiles
	q.mu.Unlock()
}

// SetVotes says whether the commander is told of the votes of the operators on the
// board before it plans.
func (q *Commander) SetVotes(on bool) { q.votes = on }

// SetBounties says whether the unclaimed bounties of a challenge are put to
// the commander as directions.
func (q *Commander) SetBounties(on bool) { q.bounties = on }

// SetVerification says whether the commander sends a operator to check what another
// operator concluded.
func (q *Commander) SetVerification(on bool) {
	q.verification = on
	q.tellPlanner()
}

// SetTakesFlags says whether the range takes flags. On one that takes none,
// a penetration test, the commander's question says that a target is done by
// its goals and says nothing of flags.
func (q *Commander) SetTakesFlags(on bool) {
	q.takesFlags = on
	q.tellPlanner()
}

// TakesFlags says whether the range the commander works on takes flags.
func (q *Commander) TakesFlags() bool { return q.takesFlags }

// tellPlanner hands the planner the says that are kept on the commander, so
// that they hold whatever planner is set and whenever it was set.
func (q *Commander) tellPlanner() {
	p, ok := q.planner.(*ModelPlanner)
	if !ok {
		return
	}
	p.SetAutonomy(q.autonomy)
	p.SetTakesFlags(q.takesFlags)
	p.SetVerification(q.verification)
}

// SetAutonomy says whether plans name directions instead of leads. It is
// what the model is asked for, and what the rule plan writes; the operators take
// the leads themselves (operators.SquadRunner.SetFeatures, Autonomy).
func (q *Commander) SetAutonomy(on bool) {
	q.autonomy = on
	q.tellPlanner()
}

func New(b *board.Board, arenaClient arena.Client, spawner OperatorSpawner, cfg CommanderConfig) *Commander {
	if cfg.MaxConcurrentChallenges <= 0 {
		cfg.MaxConcurrentChallenges = 3
	}
	if cfg.MaxScoutConcurrency <= 0 {
		cfg.MaxScoutConcurrency = 6
	}
	if cfg.ReasonBudgetRatio <= 0 {
		cfg.ReasonBudgetRatio = 0.25
	}
	return &Commander{
		board:     b,
		arena:     arenaClient,
		spawner:   spawner,
		cfg:       cfg,
		policies:  DefaultPolicyRegistry(),
		seenOps:   make(map[string]struct{}),
		plannedAt: make(map[string]time.Time),
		met:       make(map[string]bool),

		toldUndermined: make(map[string]string),
		// Every range took flags before there were others: a commander told
		// nothing works one that does.
		takesFlags: true,

		roundOpen:            make(map[string]bool),
		roundStartFlags:      make(map[string]int),
		stalledRounds:        make(map[string]int),
		lastProgress:         make(map[string]board.ProgressSnapshot),
		noProgress:           make(map[string]int),
		resetReplayUntil:     make(map[string]time.Time),
		awaitingRestart:      make(map[string]bool),
		capped:               make(map[string]bool),
		plateau:              make(map[string]bool),
		visitStartSec:        make(map[string]int64),
		visitWallStart:       make(map[string]time.Time),
		workflowAdmission:    make(map[string]time.Time),
		activeFraction:       make(map[string]time.Duration),
		visitBaseSubstantive: make(map[string]int),
		visitMilestoneStep:   make(map[string]int),
		visitNoOutputWaves:   make(map[string]int),
		visitWrapUpNotified:  make(map[string]bool),
		lastZeroParkSeq:      make(map[string]uint64),
		round4Stale:          make(map[string]int),
		keepAliveRound:       make(map[string]int),
		planInFlight:         make(map[string]*inFlightPlan),
		readyPlans:           make(map[string]readyPlan),
		planReady:            make(chan struct{}, 1),
		peerGrace:            150 * time.Second,
		stickyNoContender:    cfg.MaxTotalOperators > 0 || cfg.MinOperatorsPerChallenge > 0,
	}
}

// SetAllowlist restricts the Commander to the given challenge IDs (empty = all).
func (q *Commander) SetAllowlist(ids []string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(ids) == 0 {
		q.allowlist = nil
		return
	}
	m := make(map[string]bool, len(ids))
	for _, id := range ids {
		if id = strings.TrimSpace(id); id != "" {
			m[id] = true
		}
	}
	q.allowlist = m
}

// Allowlist returns the sorted active challenge allowlist (empty = all).
func (q *Commander) Allowlist() []string {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.allowlist) == 0 {
		return nil
	}
	out := make([]string, 0, len(q.allowlist))
	for id := range q.allowlist {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

func (q *Commander) isAllowed(id string) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.allowlist) == 0 {
		return true
	}
	return q.allowlist[id]
}

// SetTargetHealthCheck sets an optional liveness probe used before resetting a
// target container on slice expiry. Healthy containers are not blindly reset.
func (q *Commander) SetTargetHealthCheck(fn func(ctx context.Context, endpoints []string) bool) {
	q.healthCheck = fn
}

// SetPeerGrace sets how long Commander waits for fellow active operators to
// answer a help request before stepping in.
func (q *Commander) SetPeerGrace(d time.Duration) { q.peerGrace = d }

// NotifyHintReceived resets no-progress shrinkage for a challenge when an
// operator injects a hint or breakthrough signal.
func (q *Commander) NotifyHintReceived(challengeID string) {
	q.mu.Lock()
	delete(q.noProgress, challengeID)
	delete(q.visitNoOutputWaves, challengeID)
	delete(q.plateau, challengeID)
	delete(q.capped, challengeID)
	delete(q.round4Stale, challengeID)
	q.mu.Unlock()
	q.CancelPlan(challengeID)
}

// SetCanReset installs a non-destructive pre-check queried before cancelling
// operators for a reset.
func (q *Commander) SetCanReset(fn func(challengeID string) bool) { q.canReset = fn }

// SetCapped marks or unmarks a challenge as token-capped so endgame unfreeze
// never loops on it.
func (q *Commander) SetCapped(challengeID string, capped bool) {
	q.mu.Lock()
	if capped {
		q.capped[challengeID] = true
	} else {
		delete(q.capped, challengeID)
	}
	q.mu.Unlock()
	if capped {
		q.CancelPlan(challengeID)
	}
}

func (q *Commander) isCapped(id string) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.capped[id]
}

// NoProgressRounds returns the current consecutive zero-progress round count.
func (q *Commander) NoProgressRounds(id string) int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.noProgress[id]
}

// recordRoundProgress compares the board snapshot against the last snapshot
// observed when a round closed. Only substantive L2/L3 outputs (flags or
// verified milestone facts/assets — never routine recon notes or speculative
// leads) reset stagnation counters. Two consecutive zero-output waves mark
// plateau for both single-goal and multi-goal challenges.
func (q *Commander) recordRoundProgress(ctx context.Context, challengeID string) {
	if q.board == nil {
		return
	}
	q.mu.Lock()
	open := q.roundOpen[challengeID]
	q.mu.Unlock()
	if !open {
		return
	}
	snap := q.board.ProgressSnapshot(ctx, challengeID)
	q.mu.Lock()
	defer q.mu.Unlock()
	if startFlags, ok := q.roundStartFlags[challengeID]; ok {
		if snap.Flags > startFlags {
			q.stalledRounds[challengeID] = 0
		} else {
			q.stalledRounds[challengeID]++
		}
		delete(q.roundStartFlags, challengeID)
	}
	if !q.adaptiveDifficulty {
		delete(q.roundOpen, challengeID)
	}
	prev, seen := q.lastProgress[challengeID]
	q.lastProgress[challengeID] = snap
	if !seen {
		return
	}
	if snap.Flags > prev.Flags || snap.Substantive > prev.Substantive {
		q.noProgress[challengeID] = 0
		q.visitNoOutputWaves[challengeID] = 0
		delete(q.plateau, challengeID)
		return
	}
	q.noProgress[challengeID]++
	q.visitNoOutputWaves[challengeID]++
	if q.noProgress[challengeID] >= 2 {
		q.plateau[challengeID] = true
	}
}

func (q *Commander) substantiveScore(ctx context.Context, challengeID string) int {
	if q.board == nil {
		return 0
	}
	snap := q.board.ProgressSnapshot(ctx, challengeID)
	return snap.Flags + snap.Substantive
}

func (q *Commander) ensureVisitBaseline(ctx context.Context, c board.Challenge, now time.Time) {
	q.mu.Lock()
	_, ok := q.visitStartSec[c.ID]
	if ok && q.visitWallStart[c.ID].IsZero() {
		q.visitWallStart[c.ID] = now
	}
	q.mu.Unlock()
	if ok {
		return
	}
	score := q.substantiveScore(ctx, c.ID)
	q.mu.Lock()
	if _, exists := q.visitStartSec[c.ID]; !exists {
		q.visitStartSec[c.ID] = c.ActiveElapsedSec
		q.visitWallStart[c.ID] = now
		q.visitBaseSubstantive[c.ID] = score
		q.visitMilestoneStep[c.ID] = 0
		q.visitNoOutputWaves[c.ID] = 0
		delete(q.visitWrapUpNotified, c.ID)
	}
	q.mu.Unlock()
}

func (q *Commander) resetVisitOnUnfreeze(ctx context.Context, c board.Challenge, now time.Time) {
	var snap board.ProgressSnapshot
	if q.board != nil {
		snap = q.board.ProgressSnapshot(ctx, c.ID)
	}
	q.mu.Lock()
	q.visitStartSec[c.ID] = c.ActiveElapsedSec
	delete(q.visitWrapUpNotified, c.ID)
	if c.LocalWorkflow(!q.takesFlags, q.startsTargets) {
		// Reopening the queue entry does not yet give it a worker.
		delete(q.visitWallStart, c.ID)
	} else {
		q.visitWallStart[c.ID] = now
	}
	q.visitBaseSubstantive[c.ID] = snap.Flags + snap.Substantive
	q.visitMilestoneStep[c.ID] = 0
	q.visitNoOutputWaves[c.ID] = 0
	delete(q.plateau, c.ID)
	if q.board != nil {
		q.lastProgress[c.ID] = snap
	}
	q.mu.Unlock()
}

func (q *Commander) noteParkOutcome(ctx context.Context, c board.Challenge) {
	score := q.substantiveScore(ctx, c.ID)
	q.mu.Lock()
	baseSub := q.visitBaseSubstantive[c.ID]
	noOutWaves := q.visitNoOutputWaves[c.ID]
	if score <= baseSub || noOutWaves >= 2 {
		q.parkRotationSeq++
		q.lastZeroParkSeq[c.ID] = q.parkRotationSeq
	} else {
		delete(q.lastZeroParkSeq, c.ID)
	}
	if c.ParkCount >= 3 {
		if score > baseSub {
			q.round4Stale[c.ID] = 0
		} else {
			q.round4Stale[c.ID]++
		}
	}
	delete(q.keepAliveRound, c.ID)
	delete(q.visitStartSec, c.ID)
	delete(q.visitWallStart, c.ID)
	delete(q.visitMilestoneStep, c.ID)
	delete(q.visitNoOutputWaves, c.ID)
	q.mu.Unlock()
}

func (q *Commander) milestoneExtensionParams(visitLease time.Duration) (step time.Duration, maxVisit time.Duration) {
	base := ChallengeBudget(q.cfg.ChallengeBudget)
	if base >= 15*time.Minute {
		step = 8 * time.Minute
		maxVisit = 60 * time.Minute
		if visitLease >= maxVisit {
			maxVisit = visitLease + step
			if maxVisit > 75*time.Minute {
				maxVisit = 75 * time.Minute
			}
		}
		return step, maxVisit
	}
	step = base * 3 / 4
	if step < time.Minute {
		step = time.Minute
	}
	maxVisit = base * 3
	if visitLease >= maxVisit {
		maxVisit = visitLease + step
	}
	if maxVisit < 3*time.Minute {
		maxVisit = 3 * time.Minute
	}
	return step, maxVisit
}

// hasAnyWaitingChallenge reports whether at least one other allowed, non-solved,
// non-capped challenge is waiting in Pending or Parked for a target slot.
func (q *Commander) hasAnyWaitingChallenge(challenges []board.Challenge, cur board.Challenge) bool {
	for _, other := range challenges {
		if other.ID == cur.ID || other.Status == board.StatusSolved || q.isCapped(other.ID) {
			continue
		}
		if (other.Status == board.StatusPending && other.FirstStartedAt == 0) || other.Status == board.StatusParked {
			return true
		}
	}
	return false
}

// SetPlanner gives the commander a model to divide the work with. Without one the
// work is divided by rule.
func (q *Commander) SetPlanner(p Planner) { q.planner = p; q.tellPlanner() }

func (q *Commander) BindFlagRetry(fn func(context.Context) error) { q.retryFlags = fn }

// SetSpawnGate gives the commander the question to ask before operators are sent at
// a challenge: is its target ready? An error from the gate means "not yet":
// nothing is spawned for the challenge on this tick, nothing of its state
// moves, and it is asked again on the next tick. A scout is not sent through
// the gate when the challenge has an address: it reads that target and starts
// nothing. A challenge with no address has no target to read, and its scout
// is asked about the gate like every other operator.
func (q *Commander) SetSpawnGate(fn func(ctx context.Context, challengeID string) error) { q.gate = fn }

// SetStartsTargets says whether the range starts the targets of its
// challenges. On such a range a challenge has no address until its target is
// running, so a scout is sent through the gate like every other operator. Left
// unsaid, the range is one whose list carries the addresses, and a scout is
// sent without the gate.
func (q *Commander) SetStartsTargets(on bool) { q.startsTargets = on }

// SetHintGate gives the commander the question to ask before a hint is read:
// may this challenge have one? A range where a hint costs a share of the
// score that is not known until the hint is read answers by rule (late in
// the task, for a challenge with no flag at all, once per challenge). When
// the gate says no, no hint is read and the challenge is parked as it would
// be without one. Without a gate the commander weighs the hint against the
// challenge's points, as it always did.
func (q *Commander) SetHintGate(fn func(challengeID string) bool) { q.hintGate = fn }

// SetResetter gives the commander the way to reset the target of a challenge:
// close it, so that the next operator sent at the challenge starts it afresh. It
// answers whether a reset was made. It is asked for a challenge the ladder
// is about to park, before any hint is read: a reset costs no score, and a
// hint may.
func (q *Commander) SetResetter(fn func(ctx context.Context, challengeID string) (bool, error)) {
	q.resetter = fn
}

// SetReleaser gives the commander the way to release a challenge's target when it
// is parked, freeing its platform slot for other waiting challenges.
func (q *Commander) SetReleaser(fn func(ctx context.Context, challengeID string) error) {
	q.releaser = fn
}

// SetFlagCount tells the commander how many flags each challenge holds so Pass 1
// can sweep single-flag challenges before deep multi-flag chains and grant
// multi-flag chains an appropriate initial budget.
func (q *Commander) SetFlagCount(fn func(challengeID string) int) {
	q.flagCountFn = fn
}

// SetFlagProgress tells the commander how many flags of a challenge have been
// captured vs total, so endgame scheduling prioritizes remaining points.
func (q *Commander) SetFlagProgress(fn func(challengeID string) (taken, total int)) {
	q.flagProgressFn = fn
}

// SetArsenalMatcher installs an offline catalog matcher that injects matched
// product+version CVE advisories into each plan request automatically.
func (q *Commander) SetArsenalMatcher(fn func(text string) string) {
	q.arsenalMatcher = fn
}

func (q *Commander) flagCountOf(id string) int {
	if q.flagCountFn == nil {
		return 1
	}
	if n := q.flagCountFn(id); n > 0 {
		return n
	}
	return 1
}

// afterResetActive is the active time a challenge is given again after its
// target was reset: what it had when it left scouting. The operators then have a
// whole stage on the new target before the ladder parks it again.
const afterResetActive = 3 * time.Minute

// GatedHints reports whether the commander asks a gate before a hint is read.
// It is true for a range whose hints cost a share the range does not name.
func (q *Commander) GatedHints() bool { return q.hintGate != nil }

// SetHealthProbe lets the commander hold the ladder while no model profile can take
// requests. Without it, a gateway outage would burn every challenge's active
// budget on operators that never get to think.
func (q *Commander) SetHealthProbe(fn func() bool) { q.health = fn }

// Paused says whether the commander is holding the ladder, whoever asked for it.
func (q *Commander) Paused() bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.held.gateway || q.held.operator
}

// Hold is the operator's word: the commander stops deciding, and the operators that are
// at work run to their end. A second call is harmless; Release takes it back.
func (q *Commander) Hold() {
	q.mu.Lock()
	was := q.PausedLocked()
	q.held.operator = true
	q.mu.Unlock()
	if !was {
		log.Printf("[commander] held by the operator; the ladder stands still, operators at work run on")
	}
}

// Release takes the operator's hold away. The ladder stays still when the
// model gateway is still out.
func (q *Commander) Release() {
	q.mu.Lock()
	q.held.operator = false
	still := q.held.gateway
	q.mu.Unlock()
	if !still {
		log.Printf("[commander] released by the operator; the ladder moves again")
	}
}

// PausedLocked is Paused for a caller that holds the mutex.
func (q *Commander) PausedLocked() bool { return q.held.gateway || q.held.operator }

// heldOperator says whether the operator is holding the ladder.
func (q *Commander) heldOperator() bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.held.operator
}

// WhyHeld says in words why the ladder stands still: the operator asked for
// it, the model gateway is out, or both. Empty when the commander is not held.
func (q *Commander) WhyHeld() string {
	q.mu.Lock()
	operator, gateway := q.held.operator, q.held.gateway
	q.mu.Unlock()
	switch {
	case operator && gateway:
		return "held by the operator, and no model available"
	case operator:
		return "held by the operator"
	case gateway:
		return "no model available"
	}
	return ""
}

// Pause is the word the health probe uses: the gateway is out.
func (q *Commander) Pause() {
	q.mu.Lock()
	q.held.gateway = true
	q.mu.Unlock()
}

// Resume is the word the health probe uses: the gateway is back.
func (q *Commander) Resume() {
	q.mu.Lock()
	q.held.gateway = false
	q.mu.Unlock()
}

func (q *Commander) Tick(ctx context.Context, now time.Time, delta time.Duration) error {
	start := time.Now()
	return q.tick(ctx, now, delta, func() time.Time {
		// Keep the caller's timeline. The board records admissions in whole seconds.
		return now.Add(time.Since(start).Truncate(time.Second))
	})
}

func (q *Commander) tick(ctx context.Context, now time.Time, delta time.Duration, admissionTime func() time.Time) error {
	if q.retryFlags != nil {
		_ = q.retryFlags(ctx)
	}
	if q.arena != nil {
		if msgs, err := q.arena.PollOperatorMessages(ctx); err == nil {
			for _, m := range msgs {
				q.mu.Lock()
				_, seen := q.seenOps[m.ID]
				if !seen {
					q.seenOps[m.ID] = struct{}{}
				}
				q.mu.Unlock()
				if seen {
					continue
				}
				p, _ := json.Marshal(map[string]string{"operator_hint": m.Text})
				_, _ = q.board.EmitSignal(ctx, board.Signal{
					ChallengeID:     m.ChallengeID,
					Kind:            board.SigHumanHint,
					Title:           "OPERATOR_HINT: " + m.Text,
					PayloadJSON:     string(p),
					PriorityBase:    10.0,
					HalfLifeSec:     14400,
					CreatorOperator: "operator",
					CreatedAt:       now,
				})
				_ = q.board.SetStatus(ctx, m.ChallengeID, board.StatusSquad)
				log.Printf("[commander] operator hint applied to %s", m.ChallengeID)
			}
		}
	}
	if q.health != nil && !q.health() {
		if !q.Paused() {
			log.Printf("[commander] no model profile is available; holding the ladder and the clocks")
			q.Pause()
		}
		return nil
	}
	// The gateway is back, whichever way it was marked. The operator's hold
	// is the operator's to take away.
	q.Resume()
	if q.heldOperator() {
		return nil
	}
	if reaper, ok := any(q.spawner).(interface{ ReapStragglers(time.Time) }); ok {
		reaper.ReapStragglers(now)
	}

	challenges, err := q.board.ListChallenges(ctx)
	if err != nil {
		return err
	}
	// Pass 0 (allowlist + release-before-dispatch): apply allowlist filter and
	// immediately release any solved challenges' containers BEFORE inspecting
	// dispatch order so a solved slot never causes a 1-tick preemption.
	filtered := challenges[:0]
	for _, c := range challenges {
		if c.Status == board.StatusSolved {
			if q.adaptiveDifficulty {
				q.lowerDifficultyWhenSolvedFast(ctx, c)
			}
			q.CancelPlan(c.ID)
			q.spawner.CancelChallenge(c.ID)
			if q.releaser != nil && (len(c.TargetEndpoints) > 0 || (c.FirstStartedAt != 0 && c.LocalWorkflow(!q.takesFlags, q.startsTargets))) {
				if relErr := q.releaser(ctx, c.ID); relErr != nil && !errors.Is(relErr, arena.ErrTaskOver) {
					log.Printf("[commander] %s solved but target could not be released: %v", c.ID, relErr)
				}
			}
			continue
		}
		if !q.isAllowed(c.ID) {
			continue
		}
		filtered = append(filtered, c)
	}
	challenges = filtered
	hasUntouchedPending := false
	for _, c := range challenges {
		if c.Status == board.StatusPending && c.FirstStartedAt == 0 && !q.isCapped(c.ID) {
			hasUntouchedPending = true
			break
		}
	}
	q.mu.Lock()
	q.hasUntouchedPending = hasUntouchedPending
	q.tickedOnce = true
	q.mu.Unlock()
	// The easy queue is the work still worth harvesting before the reason tier is
	// spent. A parked challenge is not in the queue any more: it has had its turn.
	easyQueueEmpty := true
	for _, c := range challenges {
		if c.Status != board.StatusSolved && c.Status != board.StatusParked && (c.Difficulty == board.DiffEasy || c.Difficulty == board.DiffUnknown) {
			easyQueueEmpty = false
			break
		}
	}
	sort.Slice(challenges, func(i, j int) bool {
		ci, cj := challenges[i], challenges[j]
		// 1. Keep currently running (or mid-plan) challenges ahead so active
		// operators and in-flight plans are serviced and never preempted.
		ai := q.spawner.RunningOperators(ci.ID) > 0 || q.hasActivePlan(ci.ID)
		aj := q.spawner.RunningOperators(cj.ID) > 0 || q.hasActivePlan(cj.ID)
		if ai != aj {
			return ai
		}
		// 2. Finish Pass 1 on every untouched challenge (FirstStartedAt == 0)
		// before giving already-tried/reset challenges a second slot.
		ui, uj := ci.FirstStartedAt == 0 && ci.Status == board.StatusPending, cj.FirstStartedAt == 0 && cj.Status == board.StatusPending
		if ui != uj {
			return ui
		}
		if ui {
			// Partially-solved multi-flag chains (taken > 0 && taken < total) hold
			// proven footholds/high remaining ROI; never starve them behind 0-flag
			// hard single-flag targets (especially on unsolved-subset reruns).
			if q.flagProgressFn != nil {
				ti, totI := q.flagProgressFn(ci.ID)
				tj, totJ := q.flagProgressFn(cj.ID)
				pi := totI > 1 && ti > 0 && ti < totI
				pj := totJ > 1 && tj > 0 && tj < totJ
				if pi != pj {
					return pi
				}
			}
			// Two-wave Pass 1: sweep all single-flag challenges before untouched
			// 0-flag multi-flag chains (flag_count > 1) so quick wins never starve.
			mi, mj := q.flagCountOf(ci.ID) > 1, q.flagCountOf(cj.ID) > 1
			if mi != mj {
				return !mi
			}
			ri, rj := diffRank(ci.Difficulty), diffRank(cj.Difficulty)
			if ri != rj {
				return ri < rj
			}
			return ci.BasePoints > cj.BasePoints
		}
		// 3. Among already-tried (e.g. reset) challenges waiting for a slot,
		// prioritize remaining points per invested minute.
		ra, rb := q.remainingPoints(ci), q.remainingPoints(cj)
		if ra > 0 || rb > 0 {
			sa := ra / (float64(ci.ActiveElapsedSec)/60.0 + 10.0)
			sb := rb / (float64(cj.ActiveElapsedSec)/60.0 + 10.0)
			if diff := sa - sb; diff > 1e-6 || diff < -1e-6 {
				return sa > sb
			}
		}
		return ci.BasePoints > cj.BasePoints
	})
	reasonShare, _ := q.board.TierTokenShare(ctx, "reason")

	activeUnparked := 0
	allActiveEndgame := true
	for _, c := range challenges {
		if c.Status != board.StatusSolved && c.Status != board.StatusParked {
			activeUnparked++
			if c.BudgetBonusSec <= 0 {
				allActiveEndgame = false
			}
		}
	}
	// Once every challenge has had its first pass (either none remain active,
	// every active challenge is already in an endgame pass, or dynamic pool
	// mode has zero untouched pending challenges left), keep all concurrent
	// slots saturated by unfreezing parked challenges using evidence-weighted ROI.
	need := 0
	if activeUnparked == 0 || ((allActiveEndgame || (q.stickyNoContender && !hasUntouchedPending)) && activeUnparked < q.cfg.MaxConcurrentChallenges) {
		need = q.cfg.MaxConcurrentChallenges - activeUnparked
		if need < 1 && activeUnparked == 0 {
			need = 1
		}
	}
	if need > 0 {
		var parkedIdx []int
		for i := range challenges {
			if challenges[i].Status == board.StatusParked && !q.isCapped(challenges[i].ID) {
				if _, _, ok := q.nonCTFPolicy(challenges[i]); ok && q.board != nil {
					if st, err := q.board.GetTaskPhase(ctx, challenges[i].ID); err == nil && (st.Phase == "awaiting_review" || st.Phase == "accepted") {
						continue
					}
				}
				parkedIdx = append(parkedIdx, i)
			}
		}
		deprioritized := make(map[string]bool, len(parkedIdx))
		t0Priority := make(map[string]bool, len(parkedIdx))
		for _, idx := range parkedIdx {
			cid := challenges[idx].ID
			if q.isDeprioritized(ctx, challenges[idx]) {
				deprioritized[cid] = true
			}
			if q.isPhase2T0(ctx, cid) {
				t0Priority[cid] = true
			}
		}
		q.mu.Lock()
		zeroSeq := make(map[string]uint64, len(parkedIdx))
		npSnap := make(map[string]int, len(parkedIdx))
		for _, idx := range parkedIdx {
			cid := challenges[idx].ID
			zeroSeq[cid] = q.lastZeroParkSeq[cid]
			npSnap[cid] = q.noProgress[cid]
		}
		q.mu.Unlock()
		sort.Slice(parkedIdx, func(a, b int) bool {
			ca, cb := challenges[parkedIdx[a]], challenges[parkedIdx[b]]
			da, db := deprioritized[ca.ID], deprioritized[cb.ID]
			if da != db {
				return !da
			}
			// Fair Pass-N round-robin: challenges that have completed fewer park
			// cycles always receive their next visit before a just-evicted challenge
			// can monopolize the slot again.
			if ca.ParkCount != cb.ParkCount {
				return ca.ParkCount < cb.ParkCount
			}
			za, zb := zeroSeq[ca.ID], zeroSeq[cb.ID]
			if (za > 0) != (zb > 0) {
				return za == 0
			}
			// Within the same pass, prioritize evidence-weighted ROI with stagnation decay.
			ra, rb := q.remainingPoints(ca), q.remainingPoints(cb)
			if ra > 0 || rb > 0 {
				sa := ra / (float64(ca.ActiveElapsedSec)/60.0 + 10.0)
				sb := rb / (float64(cb.ActiveElapsedSec)/60.0 + 10.0)
				if t0Priority[ca.ID] {
					sa *= 1.5
				}
				if t0Priority[cb.ID] {
					sb *= 1.5
				}
				for k := 0; k < npSnap[ca.ID] && k < 4; k++ {
					sa /= 1.35
				}
				for k := 0; k < npSnap[cb.ID] && k < 4; k++ {
					sb /= 1.35
				}
				if za > 0 && zb > 0 && za != zb {
					// If both stalled without output in the same pass, rotate in FIFO cooldown order.
					return za < zb
				}
				if diff := sa - sb; diff > 1e-6 || diff < -1e-6 {
					return sa > sb
				}
			}
			if za != zb {
				return za < zb
			}
			if ca.ActiveElapsedSec != cb.ActiveElapsedSec {
				return ca.ActiveElapsedSec < cb.ActiveElapsedSec
			}
			return ca.BasePoints > cb.BasePoints
		})
		minParkCount := -1
		for _, c := range challenges {
			if c.Status == board.StatusSolved || q.isCapped(c.ID) || deprioritized[c.ID] {
				continue
			}
			if minParkCount < 0 || c.ParkCount < minParkCount {
				minParkCount = c.ParkCount
			}
		}
		unfrozen := 0
		for k := 0; k < len(parkedIdx) && unfrozen < need; k++ {
			idx := parkedIdx[k]
			// WFA round-fairness guard: when other non-deprioritized challenges
			// are still waiting on an earlier pass, never let a challenge advance
			// more than +1 pass ahead of the global minimum ParkCount.
			if minParkCount >= 0 && challenges[idx].ParkCount > minParkCount+1 && !deprioritized[challenges[idx].ID] {
				continue
			}
			cid := challenges[idx].ID
			q.resetVisitOnUnfreeze(ctx, challenges[idx], now)
			bonus := q.giveBudgetFor(ctx, challenges[idx])
			challenges[idx].Status = board.StatusSquad
			challenges[idx].BudgetBonusSec += int64(bonus.Seconds())
			// Allow Pass-2+ re-entry (including partially solved multi-flag chains
			// that stalled on deeper flags) to convene a fresh Dialectical Council.
			q.mu.Lock()
			delete(q.met, cid)
			delete(q.plannedAt, cid)
			q.mu.Unlock()
			roundNum := challenges[idx].ParkCount + 1
			if challenges[idx].ParkCount >= 1 && q.board != nil {
				_, _, _ = q.board.PostMessage(ctx, board.ChatMessage{
					Channel:        cid,
					AuthorOperator: "coordinator",
					AuthorRole:     "commander",
					Kind:           board.MsgNote,
					Body:           fmt.Sprintf("[COORDINATOR ROUND %d RE-ENTRY] Entering Round %d (%s slice). Re-verify live target/workspace state and prior board facts before acting; focus on unresolved gaps and avoid repeating dead-end paths.", roundNum, roundNum, bonus),
				})
			}
			tag := ""
			if deprioritized[cid] {
				tag = " [deprioritized]"
			}
			log.Printf("[commander] endgame: unfreezing %s (round=%d) for %s more%s", cid, roundNum, bonus, tag)
			unfrozen++
		}
	}

	// Compute dynamic operator quotas for the top concurrent active challenges.
	var quotaCandidates []board.Challenge
	for _, c := range challenges {
		if c.Status == board.StatusSolved || c.Status == board.StatusParked {
			continue
		}
		quotaCandidates = append(quotaCandidates, c)
		if len(quotaCandidates) >= q.cfg.MaxConcurrentChallenges {
			break
		}
	}
	q.mu.Lock()
	npCopy := make(map[string]int, len(q.noProgress))
	for k, v := range q.noProgress {
		npCopy[k] = v
	}
	q.mu.Unlock()
	wideBoard := make(map[string]bool, len(quotaCandidates))
	if q.board != nil {
		for _, cand := range quotaCandidates {
			if q.isWideBoardCached(ctx, cand, now) {
				wideBoard[cand.ID] = true
			}
		}
	}
	quotas := ComputeQuotasWithTopology(quotaCandidates, q.cfg, npCopy, q.flagProgressFn, wideBoard)

	_, batchModelPlans := q.planner.(*ModelPlanner)
	workspaceBatch := len(challenges) > 0
	freeWorkers := q.cfg.MaxTotalOperators
	totalRunningAll := 0
	activeTasksByKind := map[board.TaskKind]int{}
	for _, c := range challenges {
		runningC := q.spawner.RunningOperators(c.ID)
		totalRunningAll += runningC
		if c.TaskKind != "" && (runningC > 0 || q.hasActivePlan(c.ID)) {
			activeTasksByKind[c.TaskKind]++
		}
		if !c.LocalWorkflow(!q.takesFlags, q.startsTargets) {
			workspaceBatch = false
		}
		if workspaceBatch {
			freeWorkers -= runningC
		}
	}
	globalFreeWorkers := q.cfg.MaxTotalOperators - totalRunningAll
	if globalFreeWorkers < 0 {
		globalFreeWorkers = 0
	}
	type pendingDispatchItem struct {
		c       board.Challenge
		dec     StageDecision
		elapsed time.Duration
		room    chaired
		err     error
	}
	prepare := func(it *pendingDispatchItem) {
		if it.c.LocalWorkflow(!q.takesFlags, q.startsTargets) {
			it.dec.Plan, it.err = q.preparePlan(ctx, it.c, it.dec, it.elapsed, now, easyQueueEmpty, it.room)
		} else {
			it.dec.Plan = q.planFor(ctx, it.c, it.dec, it.elapsed, now, easyQueueEmpty, it.room)
		}
	}
	var dispatchErr error
	dispatch := func(it pendingDispatchItem) {
		c, dec := it.c, it.dec
		if it.err != nil {
			dispatchErr = errors.Join(dispatchErr, fmt.Errorf("plan for %s: %w", it.c.ID, it.err))
			return
		}
		local := c.LocalWorkflow(!q.takesFlags, q.startsTargets)
		if local {
			fresh, err := q.board.GetChallenge(ctx, c.ID)
			if err != nil || ctx.Err() != nil || fresh.Status == board.StatusSolved || fresh.Status == board.StatusParked || q.isCapped(c.ID) {
				return
			}
			c = *fresh
		}
		wasIdle := local && q.spawner.RunningOperators(c.ID) == 0
		if err := q.spawner.SpawnForStage(ctx, c, dec); err != nil {
			if local {
				dispatchErr = errors.Join(dispatchErr, fmt.Errorf("dispatch %s: %w", c.ID, err))
			}
			return
		}
		if q.spawner.RunningOperators(c.ID) == 0 {
			return
		}
		if local {
			admitted := admissionTime()
			if c.Status != statusFor(dec.Action) || c.FirstStartedAt == 0 {
				if err := q.board.StartWorkflow(ctx, c.ID, statusFor(dec.Action), admitted); err != nil {
					dispatchErr = errors.Join(dispatchErr, err)
					q.spawner.CancelChallenge(c.ID)
					return
				}
			}
			q.ensureVisitBaseline(ctx, c, admitted)
			if wasIdle {
				q.mu.Lock()
				q.workflowAdmission[c.ID] = admitted
				q.mu.Unlock()
			}
		}
		if dec.Action == ActionSquad || dec.Action == ActionDualHetero {
			q.noteRound(c.ID)
		}
	}
	var pendingDispatch []pendingDispatchItem
	reservedScouts := 0
	reservedSolves := 0

	for i := range challenges {
		c := challenges[i]
		// The list was read at the top of the tick. A operator that ended in between
		// has written its report since, so an idle challenge is read again
		// before a decision is made on it. Without this a scout that just
		// classified the challenge got a second one sent after it.
		if q.spawner.RunningOperators(c.ID) == 0 {
			if fresh, err := q.board.GetChallenge(ctx, c.ID); err == nil {
				c = *fresh
			}
		}
		if c.Status == board.StatusSolved {
			if q.adaptiveDifficulty {
				q.lowerDifficultyWhenSolvedFast(ctx, c)
			}
			q.CancelPlan(c.ID)
			q.spawner.CancelChallenge(c.ID)
			if q.releaser != nil && (len(c.TargetEndpoints) > 0 || (c.FirstStartedAt != 0 && c.LocalWorkflow(!q.takesFlags, q.startsTargets))) {
				if relErr := q.releaser(ctx, c.ID); relErr != nil && !errors.Is(relErr, arena.ErrTaskOver) {
					log.Printf("[commander] %s solved but target could not be released: %v", c.ID, relErr)
				}
			}
			continue
		}
		if c.Status == board.StatusParked {
			continue
		}
		// A round of the squad is over and the challenge is still unsolved:
		// update no-progress counter and correct difficulty before planning.
		if c.Status == board.StatusSquad && q.spawner.RunningOperators(c.ID) == 0 {
			q.recordRoundProgress(ctx, c.ID)
			if q.adaptiveDifficulty {
				c = q.correctDifficulty(ctx, c)
			}
		}
		local := c.LocalWorkflow(!q.takesFlags, q.startsTargets)
		if delta > 0 && q.spawner.RunningOperators(c.ID) > 0 {
			effDelta := delta
			if effDelta > 30*time.Second {
				effDelta = 30 * time.Second
			}
			sec := int64(effDelta.Seconds())
			if local {
				// WorkflowArena ticks every 500ms. Carry fractions instead of rounding every tick up.
				q.mu.Lock()
				// The previous tick may have spent most of its time waiting
				// for workspace admission or a plan before this worker ran.
				if admitted, ok := q.workflowAdmission[c.ID]; ok {
					effDelta = min(effDelta, max(0, now.Sub(admitted)))
					delete(q.workflowAdmission, c.ID)
				}
				effDelta += q.activeFraction[c.ID]
				q.activeFraction[c.ID] = effDelta % time.Second
				q.mu.Unlock()
				sec = int64(effDelta / time.Second)
			} else if sec < 1 {
				sec = 1
			}
			_ = q.board.AddActiveElapsed(ctx, c.ID, sec)
			c.ActiveElapsedSec += sec
		}
		// The room is read before anything is decided about the challenge: a
		// request nobody answered and a dispute nobody settled are answered
		// here, and what was open in it goes into the plan made below.
		room := q.chairTheRoom(ctx, c)
		elapsed := time.Duration(c.ActiveElapsedSec) * time.Second
		if (elapsed >= ScoutWindow || (q.spawner.RunningOperators(c.ID) == 0 && q.scoutsRun(ctx, c.ID) >= 1)) &&
			(c.Track == board.TrackUnknown || c.Difficulty == board.DiffUnknown) {
			// Either the scout window is over or a scout already ran and finished without
			// emitting classification JSON: classify immediately instead of spawning a second scout.
			track, diff := c.Track, c.Difficulty
			if track == board.TrackUnknown {
				track = InferTrack(c)
			}
			if diff == board.DiffUnknown {
				diff = board.DiffMedium
			}
			_ = q.board.SetClassification(ctx, c.ID, track, diff)
			c.Track, c.Difficulty = track, diff
		}
		if c.Track == board.TrackWeb || c.Track == board.TrackSource {
			binLike := isBinaryLikeChallenge(c)
			intraLike := isIntranetLikeChallenge(c, q.flagProgressFn)
			if binLike && (intraLike || c.Track == board.TrackSource || hasExplicitWebCue(c)) {
				_ = q.board.SetClassification(ctx, c.ID, board.TrackFullChain, c.Difficulty)
				c.Track = board.TrackFullChain
			} else if c.Track == board.TrackWeb && binLike {
				_ = q.board.SetClassification(ctx, c.ID, board.TrackBinary, c.Difficulty)
				c.Track = board.TrackBinary
			} else if c.Track == board.TrackSource && intraLike {
				_ = q.board.SetClassification(ctx, c.ID, board.TrackFullChain, c.Difficulty)
				c.Track = board.TrackFullChain
			} else if c.Track == board.TrackWeb && intraLike {
				_ = q.board.SetClassification(ctx, c.ID, board.TrackIntranet, c.Difficulty)
				c.Track = board.TrackIntranet
			} else if q.shouldUpgradeToFullChain(ctx, c, now) {
				_ = q.board.SetClassification(ctx, c.ID, board.TrackFullChain, c.Difficulty)
				c.Track = board.TrackFullChain
			}
		} else if c.Track == board.TrackBinary {
			if isIntranetLikeChallenge(c, q.flagProgressFn) || q.shouldUpgradeToFullChain(ctx, c, now) {
				_ = q.board.SetClassification(ctx, c.ID, board.TrackFullChain, c.Difficulty)
				c.Track = board.TrackFullChain
			} else if q.shouldCorrectBinaryToWeb(ctx, c) {
				_ = q.board.SetClassification(ctx, c.ID, board.TrackWeb, c.Difficulty)
				c.Track = board.TrackWeb
			}
		} else if c.Track == board.TrackIntranet && (isBinaryLikeChallenge(c) || q.shouldUpgradeToFullChain(ctx, c, now)) {
			_ = q.board.SetClassification(ctx, c.ID, board.TrackFullChain, c.Difficulty)
			c.Track = board.TrackFullChain
		}
		if !local || q.spawner.RunningOperators(c.ID) > 0 {
			q.ensureVisitBaseline(ctx, c, now)
		}
		waitingPeers := q.hasAnyWaitingChallenge(challenges, c)
		var dec StageDecision
		var rem time.Duration
		var parkAfter time.Duration
		var pastPostHintSprint bool
		var noOutWaves int
		managedNonCTF := false
		var managedConc mission.ConcurrencyPolicy
		var managedKind board.TaskKind
		if pack, pol, ok := q.nonCTFPolicy(c); ok {
			managedNonCTF = true
			managedKind = pack.Kind
			snap := q.buildTaskSnapshot(ctx, c, pack, elapsed, waitingPeers, easyQueueEmpty, reasonShare)
			managedConc = snap.Concurrency
			dec = pol.DecideStage(ctx, snap)
			if dec.Phase != "" {
				_ = q.board.SetTaskPhase(ctx, c.ID, dec.Phase, dec.Round)
			}
			sliceAct, sliceWhy := pol.EvaluateSlice(ctx, snap)
			switch sliceAct {
			case SliceComplete:
				q.CancelPlan(c.ID)
				if wd, ok := q.spawner.(interface{ WindDownChallenge(string) }); ok {
					wd.WindDownChallenge(c.ID)
				} else {
					q.spawner.CancelChallenge(c.ID)
				}
				_ = q.board.SetStatus(ctx, c.ID, board.StatusSolved)
				if sliceWhy != "" && q.board != nil {
					_, _, _ = q.board.PostMessage(ctx, board.ChatMessage{
						Channel: c.ID, AuthorOperator: "coordinator", AuthorRole: "commander",
						Kind: board.MsgNote, Body: "[TASK COMPLETED] " + sliceWhy,
					})
				}
				log.Printf("[commander] %s completed via policy %s: %s", c.ID, pol.Name(), sliceWhy)
				continue
			case SliceAwait:
				q.CancelPlan(c.ID)
				if wd, ok := q.spawner.(interface{ WindDownChallenge(string) }); ok {
					wd.WindDownChallenge(c.ID)
				} else {
					q.spawner.CancelChallenge(c.ID)
				}
				wasParked := c.Status == board.StatusParked
				_ = q.board.SetStatus(ctx, c.ID, board.StatusParked)
				if !wasParked && sliceWhy != "" && q.board != nil {
					_, _, _ = q.board.PostMessage(ctx, board.ChatMessage{
						Channel: c.ID, AuthorOperator: "coordinator", AuthorRole: "commander",
						Kind: board.MsgNote, Body: "[AWAITING REVIEW] " + sliceWhy,
					})
				}
				log.Printf("[commander] %s paused awaiting review via policy %s: %s", c.ID, pol.Name(), sliceWhy)
				continue
			case SliceRotate:
				dec = StageDecision{Action: ActionPark, Tier: "fast", Phase: dec.Phase, Round: dec.Round, Note: sliceWhy}
			default:
				if qn := pol.ComputeQuota(ctx, snap, q.cfg); qn > 0 {
					dec.MaxOperators = qn
				}
				if snap.Concurrency.MaxTaskDurationMin > 0 {
					if r := time.Duration(snap.Concurrency.MaxTaskDurationMin)*time.Minute - elapsed; r > 0 {
						rem = r
						dec.Remaining = r
					}
				}
			}
		} else {
			dec = q.decideStage(c, elapsed, easyQueueEmpty, reasonShare)
			// Hard and multi-goal challenges skip blind single-agent Blitz and go
			// straight into bounded, structured Striker squad waves.
			if dec.Action == ActionBlitz && (c.Difficulty == board.DiffHard || q.flagCountOf(c.ID) > 1) {
				dec = StageDecision{Action: ActionSquad, Tier: "code", Note: "hard or multi-goal challenge: skip blitz directly to planned squad"}
			}
			// Compute remaining active budget in the current slice so the spawner
			// clamps new operators' RunBudget (leaving room for conclude before park).
			parkAfter = ChallengeBudget(q.cfg.ChallengeBudget) + time.Duration(c.BudgetBonusSec)*time.Second
			rem = parkAfter - elapsed
			q.mu.Lock()
			postHintStop := q.postHintStopSec[c.ID]
			visitStart := q.visitStartSec[c.ID]
			visitWall := q.visitWallStart[c.ID]
			baseSub := q.visitBaseSubstantive[c.ID]
			noOutWaves = q.visitNoOutputWaves[c.ID]
			q.mu.Unlock()
			pastPostHintSprint = postHintStop > 0 && c.ActiveElapsedSec >= postHintStop

			// Output-Driven Milestone Lease Extension (dynamic pool mode): when a
			// challenge achieves NEW substantive L2/L3 breakthroughs during the current
			// visit, automatically grant +8m step extensions (up to a 60m continuous
			// visit ceiling) as the slice nears completion so productive chains finish
			// without cold restarts.
			if q.stickyNoContender && !pastPostHintSprint && c.Status != board.StatusPending && c.Status != board.StatusScouting && dec.Action != ActionScout {
				curVisitLease := parkAfter - time.Duration(visitStart)*time.Second
				stepDur, maxVisitDur := q.milestoneExtensionParams(curVisitLease)
				nearBoundary := rem < 6*time.Minute || dec.Action == ActionPark || (q.spawner.RunningOperators(c.ID) == 0 && rem < 9*time.Minute)
				visitElapsed := time.Duration(c.ActiveElapsedSec-visitStart) * time.Second
				if visitElapsed < 0 {
					visitElapsed = 0
				}
				if nearBoundary && visitElapsed < maxVisitDur {
					curSub := q.substantiveScore(ctx, c.ID)
					if curSub > baseSub {
						baseEnd := parkAfter
						if elapsed > baseEnd {
							baseEnd = elapsed
						}
						visitCapEnd := time.Duration(visitStart)*time.Second + maxVisitDur
						targetEnd := baseEnd + stepDur
						if targetEnd > visitCapEnd {
							targetEnd = visitCapEnd
						}
						if grant := targetEnd - parkAfter; grant >= time.Minute {
							_ = q.board.AddBudgetBonus(ctx, c.ID, int64(grant.Seconds()))
							c.BudgetBonusSec += int64(grant.Seconds())
							parkAfter += grant
							rem = parkAfter - elapsed
							q.mu.Lock()
							q.visitBaseSubstantive[c.ID] = curSub
							q.visitMilestoneStep[c.ID]++
							stepNum := q.visitMilestoneStep[c.ID]
							q.visitNoOutputWaves[c.ID] = 0
							baseSub = curSub
							noOutWaves = 0
							q.mu.Unlock()
							dec = q.decideStage(c, elapsed, easyQueueEmpty, reasonShare)
							if dec.Action == ActionBlitz && (c.Difficulty == board.DiffHard || q.flagCountOf(c.ID) > 1) {
								dec = StageDecision{Action: ActionSquad, Tier: "code", Note: "milestone extended squad"}
							}
							log.Printf("[commander] %s substantive milestone #%d (L2/L3=%d): extending lease +%s (visit=%s/%s)",
								c.ID, stepNum, curSub, grant, visitElapsed.Round(time.Second), maxVisitDur)
						}
					}
				}
			}

			visitLease := parkAfter - time.Duration(visitStart)*time.Second
			wallCapHit := q.stickyNoContender && waitingPeers && !visitWall.IsZero() &&
				visitLease >= 5*time.Minute && now.Sub(visitWall) >= visitLease+6*time.Minute &&
				c.Status != board.StatusPending && c.Status != board.StatusScouting && dec.Action != ActionScout &&
				q.substantiveScore(ctx, c.ID) <= baseSub
			if pastPostHintSprint {
				dec = StageDecision{Action: ActionPark, Tier: "fast", Note: "post-hint sprint window exhausted; parking to stop loss"}
			} else if wallCapHit {
				dec = StageDecision{Action: ActionPark, Tier: "fast", Note: "visit wall-clock ceiling reached without substantive breakthrough; rotating slot"}
			} else if !hasUntouchedPending && c.Status == board.StatusSquad && q.spawner.RunningOperators(c.ID) == 0 &&
				noOutWaves >= 2 && waitingPeers {
				// Pass-2 anti-starvation redline: 2 consecutive waves with zero new L2/L3
				// substantive output unconditionally yield the slot to waiting challenges.
				dec = StageDecision{Action: ActionPark, Tier: "fast", Note: "2 consecutive waves without substantive breakthrough; rotating slot"}
			} else if q.stickyNoContender && c.Status != board.StatusPending && c.Status != board.StatusScouting &&
				dec.Action != ActionScout && rem > 0 && rem < 4*time.Minute && !waitingPeers {
				grant := q.giveBudgetFor(ctx, c)
				c.BudgetBonusSec += int64(grant.Seconds())
				parkAfter += grant
				rem = parkAfter - elapsed
				if noOutWaves >= 2 {
					q.mu.Lock()
					q.visitNoOutputWaves[c.ID] = 0
					delete(q.met, c.ID)
					q.mu.Unlock()
				}
				log.Printf("[commander] %s keep-alive extend +%s (zero waiting peers in queue)", c.ID, grant)
			}
			// Mid-run Pass-2 smart hint check: when a challenge is idle between waves,
			// has not unlocked a hint yet, and satisfies the configured hintGate (4-gate
			// stagnation & difficulty floor), unlock the official hint immediately while
			// the container is still warm rather than waiting hours for ActionPark.
			if !hasUntouchedPending && !c.HintUnlocked && dec.Action != ActionScout && dec.Action != ActionPark &&
				q.spawner.RunningOperators(c.ID) == 0 && q.hintGate != nil && q.arena != nil && q.hintGate(c.ID) {
				if q.unlockAndApplyHint(ctx, &c, &dec, elapsed, now) {
					parkAfter = ChallengeBudget(q.cfg.ChallengeBudget) + time.Duration(c.BudgetBonusSec)*time.Second
					rem = parkAfter - elapsed
				}
			}
			if rem > 0 {
				dec.Remaining = rem
			}
		}
		// WFA-derived T-1m gentle wrap-up milestone: notify active operators once
		// via a passive room note (delivered on their normal next turn, NEVER a
		// steer that aborts in-flight tool calls or breaks KV prefix cache) so
		// working scripts, credentials, or deliverables are flushed cleanly.
		if rem > 15*time.Second && rem <= time.Minute && dec.Action != ActionScout && dec.Action != ActionPark &&
			q.spawner.RunningOperators(c.ID) > 0 && q.board != nil {
			q.mu.Lock()
			notified := q.visitWrapUpNotified[c.ID]
			if !notified {
				q.visitWrapUpNotified[c.ID] = true
			}
			q.mu.Unlock()
			if !notified {
				_, _, _ = q.board.PostMessage(ctx, board.ChatMessage{
					Channel:        c.ID,
					AuthorOperator: "coordinator",
					AuthorRole:     "commander",
					Kind:           board.MsgNote,
					Body:           "[COORDINATOR WRAP-UP] <=1m remaining in this slice. Persist your verified facts/artifacts via record_finding, flush any deliverable/script to disk, and leave a concise next_step handover before exiting.",
				})
			}
		}
		// Never launch a fresh wave (or waste a planning call) right before a
		// slice expires; park directly so the container slot rotates cleanly.
		if dec.Action != ActionScout && dec.Action != ActionPark && q.spawner.RunningOperators(c.ID) == 0 {
			minSpawn := 120 * time.Second
			if quarter := ChallengeBudget(q.cfg.ChallengeBudget) / 4; quarter < minSpawn {
				minSpawn = quarter
			}
			if minSpawn > 0 && dec.Remaining > 0 && dec.Remaining < minSpawn {
				dec = StageDecision{Action: ActionPark, Tier: "fast", Note: "remaining slice too short for a new operator; parking early"}
			}
		}
		if q.cfg.DisableFastPath && dec.Action == ActionBlitz {
			dec = StageDecision{Action: ActionSquad, Tier: "code", Note: "fast path disabled"}
		}
		maxBlitz := BlitzOperatorsPerChallenge
		if c.Difficulty == board.DiffHard {
			maxBlitz = 1
		}
		if dec.Action == ActionBlitz && q.blitzOperatorsRun(ctx, c.ID) >= maxBlitz {
			// One approach gets one operator, and the blitz operator is one approach:
			// it always leaves with the same mission and takes nothing along
			// of what the operators before it found. After maxBlitz of them the
			// challenge is planned for, and the operators of the plan go with
			// different tasks.
			dec = StageDecision{Action: ActionSquad, Tier: "code", Note: "two blitz operators ran on this challenge and it is unsolved: it is planned for"}
			// The stage is decided afresh on every tick, so while the operators of
			// the plan are at work this is where the decision comes each time.
			// The reason is said when the stage changes, which is when no operator
			// is at work on the challenge: said on every tick it buried what
			// the commander decided meanwhile.
			if q.spawner.RunningOperators(c.ID) == 0 {
				if maxBlitz == 1 {
					log.Printf("[commander] %s: initial single-operator probe finished unsolved; transitioning to planned squad", c.ID)
				} else {
					log.Printf("[commander] %s: two blitz operators have run on it and it is unsolved; the stage is planned for instead of a third", c.ID)
				}
			}
		}
		if dec.Action == ActionScout {
			if q.spawner.RunningOperators(c.ID) > 0 || q.spawner.ActiveScoutCount()+reservedScouts >= q.cfg.MaxScoutConcurrency {
				continue
			}
			// Guard against the scout exiting between the top-of-loop snapshot
			// and line above (e.g. while chairTheRoom was running).
			if fresh, err := q.board.GetChallenge(ctx, c.ID); err == nil {
				c = *fresh
				if c.Status == board.StatusSolved || c.Status == board.StatusParked || (c.Track != board.TrackUnknown && c.Difficulty != board.DiffUnknown) {
					continue
				}
			}
		} else if dec.Action != ActionPark && q.spawner.RunningOperators(c.ID) == 0 && q.spawner.ActiveSolveChallenges()+reservedSolves >= q.cfg.MaxConcurrentChallenges {
			continue
		}
		// Evaluate ActionPark BEFORE q.gate so an expired challenge whose
		// container is stopped is never cold-started just to be torn down on
		// the exact same tick — unless it is awaiting restart after a reset.
		q.mu.Lock()
		waitingRestart := q.awaitingRestart[c.ID]
		q.mu.Unlock()
		if dec.Action == ActionPark && waitingRestart && q.gate != nil {
			if err := q.gate(ctx, c.ID); err != nil {
				continue
			}
			if fresh, err := q.board.GetChallenge(ctx, c.ID); err == nil {
				c = *fresh
			}
			if c.Status == board.StatusSolved || c.Status == board.StatusParked {
				continue
			}
			q.mu.Lock()
			delete(q.awaitingRestart, c.ID)
			q.mu.Unlock()
		}
		if dec.Action == ActionPark && !pastPostHintSprint && q.stickyNoContender && !waitingPeers {
			grant := q.giveBudgetFor(ctx, c)
			c.BudgetBonusSec += int64(grant.Seconds())
			dec = StageDecision{Action: ActionSquad, Tier: "code", Note: "keep-alive extend: zero waiting peers"}
			if noOutWaves >= 2 {
				q.mu.Lock()
				q.visitNoOutputWaves[c.ID] = 0
				delete(q.met, c.ID)
				q.mu.Unlock()
			}
			if q.spawner.RunningOperators(c.ID) == 0 {
				log.Printf("[commander] %s keep-alive extend +%s in-place (zero waiting peers; keeping container alive)", c.ID, grant)
			}
		}
		if dec.Action == ActionPark {
			skipPass1ZeroReset := hasUntouchedPending && q.board != nil && !q.board.HasProvenPrimitive(ctx, c.ID) && q.substantiveScore(ctx, c.ID) == 0
			if !skipPass1ZeroReset && q.resetter != nil && (q.canReset == nil || q.canReset(c.ID)) {
				needsReset := true
				if q.healthCheck != nil && len(c.TargetEndpoints) > 0 && q.healthCheck(ctx, c.TargetEndpoints) {
					needsReset = false
				}
				// Never blindly reset a multi-flag challenge that already took
				// flags unless the health check explicitly says it is dead.
				if needsReset && q.flagCountOf(c.ID) > 1 && q.flagProgressFn != nil && q.healthCheck == nil {
					if taken, _ := q.flagProgressFn(c.ID); taken > 0 {
						needsReset = false
					}
				}
				if needsReset {
					// Stop active operators & background scans BEFORE closing the
					// target so no scope_dial burst fires into a removed endpoint.
					q.CancelPlan(c.ID)
					q.spawner.CancelChallenge(c.ID)
					if reset, err := q.resetter(ctx, c.ID); err != nil {
						log.Printf("[commander] %s could not have its target reset: %v", c.ID, err)
					} else if reset {
						resetActive := afterResetActive
						if maxAct := ChallengeBudget(q.cfg.ChallengeBudget) / 2; maxAct < resetActive {
							resetActive = maxAct
						}
						_ = q.board.SetActiveElapsed(ctx, c.ID, int64(resetActive.Seconds()))
						_ = q.board.SetStatus(ctx, c.ID, board.StatusSquad)
						if decayed, _ := q.board.DecayUnverifiedDeadEnds(ctx, c.ID); decayed > 0 {
							log.Printf("[commander] %s marked %d unverified single-operator dead-end(s) as stale after reset", c.ID, decayed)
						}
						if staleTopo, _ := q.board.MarkTopologyStale(ctx, c.ID); staleTopo > 0 {
							log.Printf("[commander] %s marked %d internal topology fact(s) stale after reset", c.ID, staleTopo)
						}
						if staleRT, _ := q.board.MarkRuntimeStateStale(ctx, c.ID, c.ResetCount+1); staleRT > 0 {
							log.Printf("[commander] %s marked %d ephemeral runtime-state fact(s) stale after reset (gen=%d)", c.ID, staleRT, c.ResetCount+1)
						}
						postResetSub := q.substantiveScore(ctx, c.ID)
						q.mu.Lock()
						delete(q.noProgress, c.ID)
						delete(q.plateau, c.ID)
						delete(q.roundOpen, c.ID)
						q.visitStartSec[c.ID] = int64(resetActive.Seconds())
						q.visitWallStart[c.ID] = now
						q.visitBaseSubstantive[c.ID] = postResetSub
						q.visitNoOutputWaves[c.ID] = 0
						q.visitMilestoneStep[c.ID] = 0
						q.awaitingRestart[c.ID] = true
						if q.board.HasProvenPrimitive(ctx, c.ID) {
							q.resetReplayUntil[c.ID] = now.Add(90 * time.Second)
						}
						q.mu.Unlock()
						_, _ = q.board.EmitSignal(ctx, board.Signal{
							ChallengeID:     c.ID,
							Kind:            board.SigVulnLead,
							Title:           "TARGET_RESET: container restarted fresh; replay any previously proven RCE/foothold first",
							PayloadJSON:     `{"note":"Prior dead-ends about 502, connection refused, wedged queues, or build/package caches are stale on a fresh target. Replay proven primitives first with a full flag-dump payload and unique package/file names. Re-verify internal 172.18.x.x bridge IPs if multi-host."}`,
							PriorityBase:    4.5,
							HalfLifeSec:     14400,
							CreatorOperator: "commander",
							CreatedAt:       now,
						})
						log.Printf("[commander] %s had its target reset; it is tried again", c.ID)
						continue
					}
				}
			}
			q.mu.Lock()
			postHintExhausted := q.postHintStopSec[c.ID] > 0 && c.ActiveElapsedSec >= q.postHintStopSec[c.ID]
			q.mu.Unlock()
			mayHaveHint := !postHintExhausted && !c.HintUnlocked && q.hintGate != nil && q.hintGate(c.ID)
			if !postHintExhausted && !c.HintUnlocked && q.hintGate == nil {
				mayHaveHint = ShouldUnlockHintOn(c, elapsed, easyQueueEmpty, 0.35, 10, q.cfg.ChallengeBudget)
			}
			if q.arena != nil && mayHaveHint && q.unlockAndApplyHint(ctx, &c, &dec, elapsed, now) {
				// Hint unlocked and sprint window granted; fall through to immediate replan & spawn!
			} else {
				q.CancelPlan(c.ID)
				q.noteParkOutcome(ctx, c)
				_ = q.board.SetStatus(ctx, c.ID, board.StatusParked)
				_ = q.board.IncrementParkCount(ctx, c.ID)
				if wd, ok := q.spawner.(interface{ WindDownChallenge(string) }); ok {
					// Gracefully stop active tools & background jobs via SoftStop so
					// running operators still execute their pure-LLM ConcludeBudget
					// phase and persist final JSON facts/dead-ends to the blackboard
					// before the target container slot is released.
					wd.WindDownChallenge(c.ID)
				} else {
					q.spawner.CancelChallenge(c.ID)
				}
				if q.releaser != nil {
					if relErr := q.releaser(ctx, c.ID); relErr != nil && !errors.Is(relErr, arena.ErrTaskOver) {
						log.Printf("[commander] %s parked but target could not be released: %v", c.ID, relErr)
					}
				}
				log.Printf("[commander] %s parked after %s active", c.ID, elapsed)
				continue
			}
		}
		// A workflow that has no quota stays queued without starting its clock.
		if workspaceBatch && q.spawner.RunningOperators(c.ID) == 0 && q.spawner.ActiveSolveChallenges()+q.spawner.ActiveScoutCount()+reservedScouts+reservedSolves >= q.cfg.MaxConcurrentChallenges {
			continue
		}
		if local && quotas != nil && quotas[c.ID] <= 0 {
			continue
		}
		if workspaceBatch && q.cfg.MaxTotalOperators > 0 && freeWorkers <= 0 {
			continue
		}
		if q.gate != nil && (local || dec.Action != ActionScout || q.startsTargets) {
			if err := q.gate(ctx, c.ID); err != nil {
				continue
			}
			if fresh, err := q.board.GetChallenge(ctx, c.ID); err == nil {
				c = *fresh
			}
			if c.Status == board.StatusSolved || c.Status == board.StatusParked {
				continue
			}
		}
		// Never plan or spawn while a reset target still has no live endpoints
		// (prevents "not sent" wasted plans and false difficulty escalation).
		if q.startsTargets && len(c.TargetEndpoints) == 0 {
			continue
		}
		q.mu.Lock()
		delete(q.awaitingRestart, c.ID)
		q.mu.Unlock()
		// The decision is written back, which is what carries a challenge out of pending.
		if target := statusFor(dec.Action); !local && c.Status != target {
			_ = q.board.SetStatus(ctx, c.ID, target)
			c.Status = target
		}
		if !local && c.FirstStartedAt == 0 {
			_, _ = q.board.DB().ExecContext(ctx, `UPDATE challenges SET first_started_at = ? WHERE id = ? AND first_started_at = 0`, now.Unix(), c.ID)
		}
		if !managedNonCTF && quotas != nil {
			if qn, ok := quotas[c.ID]; ok {
				if qn <= 0 {
					continue
				}
				dec.MaxOperators = qn
			} else {
				dec.MaxOperators = 1
			}
		}
		// Exclusive 1-operator replay lock right after reset when a proven
		// primitive exists (prevents concurrent peers from colliding/rebooting).
		q.mu.Lock()
		inReplay := now.Before(q.resetReplayUntil[c.ID])
		q.mu.Unlock()
		if inReplay && dec.Action != ActionScout && dec.Action != ActionPark {
			dec.MaxOperators = 1
		}
		if !managedNonCTF {
			if rem := ChallengeBudget(q.cfg.ChallengeBudget) + time.Duration(c.BudgetBonusSec)*time.Second - elapsed; rem > 0 {
				dec.Remaining = rem
			}
		}
		if q.dynamicPoolActive() && dec.Action == ActionBlitz {
			stageRem := BlitzUntil(q.cfg.ChallengeBudget) - elapsed
			if stageRem <= 0 || stageRem > 5*time.Minute {
				stageRem = 5 * time.Minute
			}
			if stageRem < 90*time.Second {
				stageRem = 90 * time.Second
			}
			dec.StageRemaining = stageRem
		}
		if managedNonCTF {
			running := q.spawner.RunningOperators(c.ID)
			// Enforce per-pack MaxConcurrentTasks before activating an idle task.
			if managedConc.MaxConcurrentTasks > 0 && running == 0 && !q.hasActivePlan(c.ID) &&
				activeTasksByKind[managedKind] >= managedConc.MaxConcurrentTasks {
				continue
			}
			// Enforce effective global operator cap (min of CommanderConfig & pack override).
			effGlobalCap := q.cfg.MaxTotalOperators
			if managedConc.GlobalOperatorCap > 0 && (effGlobalCap <= 0 || managedConc.GlobalOperatorCap < effGlobalCap) {
				effGlobalCap = managedConc.GlobalOperatorCap
			}
			if effGlobalCap > 0 {
				avail := effGlobalCap - totalRunningAll
				if avail < 0 {
					avail = 0
				}
				if workspaceBatch && q.cfg.MaxTotalOperators > 0 && freeWorkers < avail {
					avail = freeWorkers
				}
				if dec.Action == ActionScout || dec.Action == ActionBlitz {
					dec.MaxOperators = 1
				}
				if dec.MaxOperators <= 0 {
					dec.MaxOperators = 1
				}
				if running == 0 && avail <= 0 {
					continue
				}
				dec.MaxOperators = min(dec.MaxOperators, running+avail)
				if dec.MaxOperators < 1 {
					dec.MaxOperators = 1
				}
				added := max(0, dec.MaxOperators-running)
				totalRunningAll += added
				if workspaceBatch {
					freeWorkers -= added
				}
				if globalFreeWorkers > added {
					globalFreeWorkers -= added
				} else {
					globalFreeWorkers = 0
				}
			}
			if running == 0 && !q.hasActivePlan(c.ID) {
				activeTasksByKind[managedKind]++
			}
		} else if workspaceBatch && q.cfg.MaxTotalOperators > 0 {
			running := q.spawner.RunningOperators(c.ID)
			dec.MaxOperators = min(dec.MaxOperators, running+freeWorkers)
			if dec.Action == ActionScout || dec.Action == ActionBlitz {
				dec.MaxOperators = 1
			}
			freeWorkers -= max(0, dec.MaxOperators-running)
		}
		it := pendingDispatchItem{c: c, dec: dec, elapsed: elapsed, room: room}
		if !batchModelPlans {
			prepare(&it)
			dispatch(it)
			continue
		}
		if q.isAsyncPlanning() {
			if dec.Action != ActionSquad && dec.Action != ActionDualHetero {
				dispatch(it)
				continue
			}
			if ready, ok := q.takeReadyPlan(c.ID); ok {
				it.dec.Plan = ready.plan
				it.err = ready.err
				dispatch(it)
				continue
			}
			if q.PlanningInFlight(c.ID) {
				if q.spawner.RunningOperators(c.ID) == 0 {
					reservedSolves++
				}
				continue
			}
			need := q.checkPlanNeeded(ctx, c, dec, now)
			if !need.needed {
				dispatch(it)
				continue
			}
			q.launchAsyncPlan(ctx, c, dec, elapsed, now, easyQueueEmpty, room, need)
			if q.spawner.RunningOperators(c.ID) == 0 {
				reservedSolves++
			}
			continue
		}
		if q.spawner.RunningOperators(c.ID) == 0 {
			if dec.Action == ActionScout {
				reservedScouts++
			} else {
				reservedSolves++
			}
		}
		pendingDispatch = append(pendingDispatch, it)
	}
	if len(pendingDispatch) == 1 {
		prepare(&pendingDispatch[0])
		dispatch(pendingDispatch[0])
	} else if len(pendingDispatch) > 1 {
		// Only the tick owner dispatches. Independent workspaces may start as
		// soon as their plans are durable, while the rest of the batch plans.
		ready := make(chan int, len(pendingDispatch))
		for idx := range pendingDispatch {
			go func() { prepare(&pendingDispatch[idx]); ready <- idx }()
		}
		for range pendingDispatch {
			idx := <-ready
			if workspaceBatch {
				dispatch(pendingDispatch[idx])
			}
		}
		if !workspaceBatch {
			for _, it := range pendingDispatch {
				dispatch(it)
			}
		}
	}

	return dispatchErr
}

// GiveBudget adds to the active time of a challenge the share of a challenge
// budget that a parked challenge is given when it is taken out of the park,
// as the endgame does and as the management page may ask. It is the one place
// that says how much that is, and it answers how much it gave. A bonus the
// board could not write is not reported: the challenge is read again on the
// next tick, with whatever the board holds.
func (q *Commander) GiveBudget(ctx context.Context, challengeID string) time.Duration {
	bonus := EndgameTime(q.cfg.ChallengeBudget)
	_ = q.board.AddBudgetBonus(ctx, challengeID, int64(bonus.Seconds()))
	return bonus
}

// giveBudgetFor grants longer sticky slices to multi-flag challenges so operators
// have uninterrupted time to establish footholds and pivot without wiping
// webshells/tunnels every 8 minutes.
func (q *Commander) dynamicPoolActive() bool {
	return q.cfg.MaxTotalOperators > 0 || q.cfg.MinOperatorsPerChallenge > 0
}

// HasUntouchedPending reports whether at least one allowed, non-capped,
// unsolved challenge has never been started yet (Phase 1 fast-sweep).
func (q *Commander) HasUntouchedPending() bool {
	q.mu.Lock()
	ticked := q.tickedOnce
	pending := q.hasUntouchedPending
	q.mu.Unlock()
	if ticked || q.board == nil {
		return pending
	}
	return q.scanHasUntouchedPending(context.Background())
}

func (q *Commander) scanHasUntouchedPending(ctx context.Context) bool {
	if q.board == nil {
		return false
	}
	list, err := q.board.ListChallenges(ctx)
	if err != nil {
		return false
	}
	for _, c := range list {
		if c.Status == board.StatusSolved || !q.isAllowed(c.ID) || q.isCapped(c.ID) {
			continue
		}
		if c.Status == board.StatusPending && c.FirstStartedAt == 0 {
			return true
		}
	}
	return false
}

// isPhase2T0 reports whether a challenge qualifies for T0 deep-window priority
// in Phase 2 (partially solved multi-flag chain or proven breakthrough primitive).
func (q *Commander) isPhase2T0(ctx context.Context, challengeID string) bool {
	if q.flagProgressFn != nil {
		if taken, total := q.flagProgressFn(challengeID); total > 1 && taken > 0 {
			return true
		}
	} else if q.flagCountOf(challengeID) > 1 {
		return true
	}
	return q.board != nil && q.board.HasProvenPrimitive(ctx, challengeID)
}

// MultiFlagBonus computes the queue-aware sliding budget top-up when a new
// intermediate flag is captured on a multi-flag challenge:
//   - Phase 1 (untried challenges waiting): tops remaining headroom up to 12m,
//     strictly capped at 45m total (<1h) so Pass 1 sweeps all challenges fast.
//   - Phase 2 (all challenges tried at least once): uncapped sliding top-up
//     keeping at least 25m of fresh headroom so 1h+ chains finish uninterrupted.
func (q *Commander) MultiFlagBonus(ctx context.Context, ch board.Challenge) time.Duration {
	q.mu.Lock()
	delete(q.postHintStopSec, ch.ID)
	q.mu.Unlock()
	cur := ch
	if q.board != nil {
		if fresh, err := q.board.GetChallenge(ctx, ch.ID); err == nil && fresh != nil {
			cur = *fresh
		}
	}
	base := ChallengeBudget(q.cfg.ChallengeBudget)
	elapsed := time.Duration(cur.ActiveElapsedSec) * time.Second
	curLimit := base + time.Duration(cur.BudgetBonusSec)*time.Second
	rem := curLimit - elapsed
	if rem < 0 {
		rem = 0
	}
	if q.HasUntouchedPending() {
		targetRem := 12 * time.Minute
		if half := base / 2; half > 0 && half < targetRem {
			targetRem = half
		}
		phase1Cap := 45 * time.Minute
		if base > phase1Cap {
			phase1Cap = base
		}
		if rem >= targetRem || curLimit >= phase1Cap {
			return 0
		}
		grant := targetRem - rem
		if curLimit+grant > phase1Cap {
			grant = phase1Cap - curLimit
		}
		if grant < 0 {
			return 0
		}
		return grant
	}
	// Phase 2 (no untried challenges left): uncapped >1h sliding headroom.
	const phase2TargetRem = 25 * time.Minute
	if rem >= phase2TargetRem {
		return 0
	}
	return phase2TargetRem - rem
}

func (q *Commander) giveBudgetFor(ctx context.Context, c board.Challenge) time.Duration {
	budget := ChallengeBudget(q.cfg.ChallengeBudget)
	bonus := EndgameTime(budget)
	if q.stickyNoContender {
		// 4-tier escalating rotation (Round 1: base/15m -> Round 2: 30m ->
		// Round 3: 60m -> Round 4+: 20m repeating review slices with no lifetime
		// cap). When extending in-place with zero waiting peers, advance through
		// the exact same ladder without tearing down warm containers/footholds.
		round := c.ParkCount + 1
		if c.Status != board.StatusParked {
			q.mu.Lock()
			q.keepAliveRound[c.ID]++
			round = c.ParkCount + 1 + q.keepAliveRound[c.ID]
			q.mu.Unlock()
		}
		bonus = RoundVisitBudget(round, budget)
	}
	// Ensure unfreezing always yields a full fresh `bonus` of headroom even if
	// ActiveElapsedSec slightly exceeded the previous slice deadline.
	parkAfter := budget + time.Duration(c.BudgetBonusSec)*time.Second
	elapsed := time.Duration(c.ActiveElapsedSec) * time.Second
	grant := bonus
	if c.Status == board.StatusParked && c.LocalWorkflow(!q.takesFlags, q.startsTargets) {
		// Top up to one visit. Unspent seconds from an interrupted visit
		// already count toward this allowance.
		grant = max(0, bonus-(parkAfter-elapsed))
	} else if elapsed > parkAfter {
		grant += elapsed - parkAfter
	}
	_ = q.board.AddBudgetBonus(ctx, c.ID, int64(grant.Seconds()))
	return grant
}

func (q *Commander) remainingPoints(c board.Challenge) float64 {
	if c.BasePoints <= 0 {
		return 0
	}
	if q.flagProgressFn != nil {
		taken, total := q.flagProgressFn(c.ID)
		if total > 1 {
			rem := total - taken
			if rem < 0 {
				rem = 0
			}
			return float64(c.BasePoints) * float64(rem) / float64(total)
		}
	}
	return float64(c.BasePoints)
}

// isDeprioritized returns true for a single-flag challenge that has already
// consumed at least two full slices (>=10m) and where at least two distinct
// operators recorded that the target appears broken/unsolvable (e.g. pass branch
// always returns uncaught HTTP 500 or compiler-stripped stub).
func (q *Commander) isDeprioritized(ctx context.Context, c board.Challenge) bool {
	q.mu.Lock()
	r4Stale := q.round4Stale[c.ID]
	q.mu.Unlock()
	if r4Stale >= 2 {
		return true
	}
	if q.flagCountOf(c.ID) > 1 {
		return false
	}
	minSec := int64((2 * ChallengeBudget(q.cfg.ChallengeBudget)).Seconds())
	if minSec < 600 {
		minSec = 600
	}
	if c.ActiveElapsedSec < minSec {
		return false
	}
	markers := []string{"broken build", "target is broken", "broken target", "unsolvable", "unsat", "dots-only", "uncaught 500", "board is saturated"}
	hasMarker := func(s string) bool {
		low := strings.ToLower(s)
		for _, m := range markers {
			if strings.Contains(low, m) {
				return true
			}
		}
		return false
	}
	ops := map[string]struct{}{}
	if facts, err := q.board.ListRecentFacts(ctx, c.ID, 100); err == nil {
		for _, f := range facts {
			if f.CreatorOperator != "" && hasMarker(f.Title+" "+f.Summary) {
				ops[f.CreatorOperator] = struct{}{}
			}
		}
	}
	if deads, err := q.board.ListDeadEnds(ctx, c.ID); err == nil {
		for _, d := range deads {
			if hasMarker(d.Fingerprint + " " + d.Reason) {
				for _, part := range strings.Split(d.CreatorOperator, ",") {
					if p := strings.TrimSpace(part); p != "" {
						ops[p] = struct{}{}
					}
				}
			}
		}
	}
	return len(ops) >= 2
}

// BlitzOperatorsPerChallenge is how many blitz operators run on one challenge before the
// commander stops sending them. The blitz operator always leaves with the same mission
// and takes nothing along of what was found before it, so a third one does
// what the first two did: in the second real run three ran, one after the
// other, for 56 turns each.
const BlitzOperatorsPerChallenge = 2

// blitzOperatorsRun is how many blitz operators have run on a challenge, those still at
// work among them. The board is asked and not the spawner: a operator that ended is
// what counts, and the spawner knows only those at work.
func (q *Commander) blitzOperatorsRun(ctx context.Context, challengeID string) int {
	runs, err := q.board.OperatorRunsOf(ctx, challengeID)
	if err != nil {
		return 0
	}
	n := 0
	for _, r := range runs {
		if r.Role == "blitz" {
			n++
		}
	}
	return n
}

func (q *Commander) scoutsRun(ctx context.Context, challengeID string) int {
	if q.board == nil {
		return 0
	}
	runs, err := q.board.OperatorRunsOf(ctx, challengeID)
	if err != nil {
		return 0
	}
	n := 0
	for _, r := range runs {
		if r.Role == "scout" && r.Outcome != "" {
			n++
		}
	}
	return n
}

func (q *Commander) hasFactsSince(ctx context.Context, challengeID string, since time.Time) bool {
	if q.board == nil || since.IsZero() {
		return false
	}
	facts, err := q.board.ListRecentFacts(ctx, challengeID, 5)
	if err != nil {
		return false
	}
	for _, f := range facts {
		if f.CreatedAt.After(since) {
			return true
		}
	}
	return false
}

// decideStage is the ladder of this commander: the stages are laid out on the
// challenge budget the configuration named.
func (q *Commander) decideStage(c board.Challenge, elapsed time.Duration, easyQueueEmpty bool, reasonShare float64) StageDecision {
	effectiveShare := reasonShare
	// Guarantee each challenge a 12% per-challenge floor on the reason tier
	// (up to 1.5x the global cap) so one heavy challenge cannot starve another.
	if q.cfg.ReasonBudgetRatio > 0 && reasonShare >= q.cfg.ReasonBudgetRatio && reasonShare < q.cfg.ReasonBudgetRatio*1.5 && q.board != nil {
		if chalShare, err := q.board.ChallengeTierTokenShare(context.Background(), c.ID, "reason"); err == nil && chalShare < 0.12 {
			effectiveShare = 0
		}
	}
	return DecideStageOn(c, elapsed, easyQueueEmpty, effectiveShare, q.cfg.ReasonBudgetRatio, q.cfg.ChallengeBudget)
}

// planFor is the division of labour of a squad stage. The ladder has said when
// to escalate and how much to spend; the plan says which roles go and what
// each is sent at.
//
// A plan is made when the challenge enters the stage, and again after
// PlanMinInterval while the stage lasts, so a challenge that is stuck gets a
// different division instead of the same operators over and over. Scout, blitz and
// park are one operator or none, and carry no plan.
//
// The model is asked first; a failed call or an unusable answer falls back on
// the rules, and the plan then says so. A plan is stored with its lines and
// told to the room of the challenge, so the operators read what was decided for
// them.
func (q *Commander) planFor(ctx context.Context, c board.Challenge, dec StageDecision, elapsed time.Duration, now time.Time, easyQueueEmpty bool, room chaired) *PlanWithRoles {
	p, _ := q.preparePlan(ctx, c, dec, elapsed, now, easyQueueEmpty, room)
	return p
}

func (q *Commander) preparePlan(ctx context.Context, c board.Challenge, dec StageDecision, elapsed time.Duration, now time.Time, easyQueueEmpty bool, room chaired) (*PlanWithRoles, error) {
	need := q.checkPlanNeeded(ctx, c, dec, now)
	if !need.needed {
		return nil, nil
	}
	return q.executePlan(ctx, c, dec, elapsed, now, easyQueueEmpty, room, need)
}

func (q *Commander) checkPlanNeeded(ctx context.Context, c board.Challenge, dec StageDecision, now time.Time) planNeed {
	if dec.Action != ActionSquad && dec.Action != ActionDualHetero {
		return planNeed{}
	}
	q.mu.Lock()
	last := q.plannedAt[c.ID]
	q.mu.Unlock()
	running := q.spawner.RunningOperators(c.ID)
	// A finding that changes the direction makes the commander decide again, even
	// while operators are at work: when a line of the plan in force rests on a
	// conclusion another operator refuted, sending operators on as before would build on
	// nothing. The operators at work are left to finish; none is sent at the line
	// again.
	undermined, err := q.board.UnderminedLines(ctx, c.ID)
	if err != nil {
		log.Printf("[commander] the plan in force for %s could not be read for lines that rest on nothing: %v", c.ID, err)
	}
	if len(undermined) > 0 {
		q.announceUndermined(ctx, c, undermined)
		sigSet := make(map[string]bool, len(undermined))
		for _, u := range undermined {
			if u.Signal != "" {
				sigSet[u.Signal] = true
			}
		}
		if len(sigSet) > 0 {
			if stopper, ok := q.spawner.(interface {
				SoftStopSignals(challengeID string, signals map[string]bool) int
			}); ok {
				if stopped := stopper.SoftStopSignals(c.ID, sigSet); stopped > 0 {
					log.Printf("[commander] gracefully soft-stopped %d active operator(s) on undermined signals for %s", stopped, c.ID)
				}
			}
		}
	}
	// Throttle undermined replans by PlanMinInterval so a disputed conclusion
	// cannot trigger back-to-back 8s replans and launch overlapping waves.
	underminedDue := len(undermined) > 0 && (last.IsZero() || now.Sub(last) >= PlanMinInterval)
	refilling := false
	// Never overwrite a staged multi-wave plan while its held Wave-2+ downstream
	// execution/synthesis line(s) are waiting to launch after Wave-1 finishes.
	local := c.LocalWorkflow(!q.takesFlags, q.startsTargets)
	handoff := false
	if !underminedDue && (running == 0 || local) {
		if pending, ok := q.spawner.(interface {
			HasPendingPlanLines(challengeID string) bool
		}); ok && pending.HasPendingPlanLines(c.ID) {
			if !local || running > 0 {
				return planNeed{}
			}
			handoff = true
		}
	}
	waveAdvance := running == 0 && !last.IsZero() && now.Sub(last) >= 20*time.Second && q.hasFactsSince(ctx, c.ID, last)
	if !handoff && !underminedDue && !waveAdvance && !runningDue(last, now, running) {
		// WFA T-2m reinforcement cutoff: do not spawn brand-new incremental
		// reinforcements when <=2m remain in a >=6m slice.
		if (ChallengeBudget(q.cfg.ChallengeBudget) >= 6*time.Minute && dec.Remaining > 0 && dec.Remaining <= 2*time.Minute) ||
			!refillDue(last, now, running, dec.MaxOperators) {
			return planNeed{}
		}
		refilling = true
	}
	return planNeed{
		needed:        true,
		handoff:       handoff,
		refilling:     refilling,
		underminedDue: underminedDue,
		running:       running,
		local:         local,
	}
}

func (q *Commander) executePlan(ctx context.Context, c board.Challenge, dec StageDecision, elapsed time.Duration, now time.Time, easyQueueEmpty bool, room chaired, need planNeed) (*PlanWithRoles, error) {
	running, handoff, refilling, underminedDue, local := need.running, need.handoff, need.refilling, need.underminedDue, need.local
	req := q.planRequestWith(ctx, c, dec, elapsed, room, underminedDue)
	// Refresh the living-state digest between waves (>=6 new facts when idle) or
	// every ~18 new facts mid-run so Wave-2 integrators receive a compact global memory.
	if mp, ok := q.planner.(*ModelPlanner); ok && q.board != nil {
		minTotal, minDelta := int64(18), 18
		if running == 0 {
			minTotal, minDelta = 10, 6
		}
		if totalFacts, ferr := q.board.CountFacts(ctx, c.ID); ferr == nil && totalFacts >= minTotal {
			sd, _ := q.board.GetStateDigest(ctx, c.ID)
			if int(totalFacts)-sd.FactCount >= minDelta {
				if digest, serr := mp.SynthesizeState(ctx, req); serr == nil && digest != "" {
					if ctx.Err() != nil {
						return nil, ctx.Err()
					}
					if saveErr := q.board.SaveStateDigest(ctx, c.ID, digest, int(totalFacts)); saveErr == nil {
						req.StateDigest = digest
						log.Printf("[commander] synthesized living state for %s at %d facts (%d chars)", c.ID, totalFacts, len([]rune(digest)))
					}
				}
			}
		}
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if handoff {
		// Publish fresh context for the saved plan without replacing its remaining work.
		return nil, nil
	}
	if refilling && dec.MaxOperators > running {
		// Request only the open incremental slots so already-running operators
		// continue uninterrupted and lane leases skip any duplicate (lane, scope).
		req.MaxOperators = dec.MaxOperators - running
		if req.MaxOperators < 1 {
			req.MaxOperators = 1
		}
	}
	if q.dynamicPoolActive() && (!q.takesFlags || len(c.TargetEndpoints) == 0 || IsStrikeLimitedSingleSurface(req)) {
		q.mu.Lock()
		np := q.noProgress[c.ID]
		q.mu.Unlock()
		if gated := EffectivePlanQuota(req, np); gated < req.MaxOperators {
			req.MaxOperators = gated
		}
	}
	planStart := time.Now()
	var plan *PlanWithRoles
	if q.planner != nil {
		p, err := q.planner.Plan(ctx, req)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			log.Printf("[commander] plan for %s by rule: %v", c.ID, err)
			plan = RulePlanWith(req, err.Error(), q.autonomy)
		} else {
			plan = p
		}
	} else {
		plan = RulePlanWith(req, "no planner is set", q.autonomy)
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if q.isAsyncPlanning() && q.board != nil {
		if fresh, err := q.board.GetChallenge(ctx, c.ID); err == nil && (fresh.Status == board.StatusSolved || fresh.Status == board.StatusParked) {
			return nil, context.Canceled
		}
	}
	planDur := time.Since(planStart)
	// A plan made by rule, and one made by a model that left a request out,
	// sends a operator for a request when the challenge has room for one. A plan
	// that already names the asked role answers the request as it stands.
	plan = withRequestedOperators(plan, req)
	if q.verification {
		plan = withVerification(plan, req)
	}
	if q.adaptiveDifficulty {
		plan.Plan.Rationale += fmt.Sprintf(" At most %d operators in a plan, by the difficulty of the challenge (%s).", req.MaxOperators, c.Difficulty)
	}
	if plan.DedupDropped > 0 && q.board != nil {
		_ = q.board.RecordGuardEvent(ctx, "plan_dedup", c.ID, fmt.Sprintf("dropped %d duplicate plan line(s) before dispatch", plan.DedupDropped))
	}
	if err := q.board.SavePlan(ctx, plan.Plan, plan.Roles); err != nil {
		log.Printf("[commander] plan for %s was not stored: %v", c.ID, err)
		if local {
			return nil, err
		}
	}
	q.mu.Lock()
	if req.Council && plan.Plan.Source != PlanSourceRule {
		q.met[c.ID] = true
	}
	q.plannedAt[c.ID] = now.Add(planDur)
	q.mu.Unlock()
	q.tellRoom(ctx, c, dec, plan)
	log.Printf("[commander] plan for %s (%s, %s tier) by %s: %s", c.ID, dec.Action, dec.Tier, plan.Plan.Source, strings.Join(plan.Plan.Division, "; "))
	if req.Council {
		log.Printf("[commander] the meeting before the plan of %s heard %d proposals", c.ID, plan.ProposalCount)
	}
	q.answerRequests(ctx, c, plan, req)
	return plan, nil
}

// answerRequests answers in the room the requests of operators for another operator:
// for each, whether a operator of the asked role is sent with this plan. A reply
// from the commander marks the request answered, so it is not put to the commander
// again; the operator that asked reads it before its next step, if it is still at
// work.
func (q *Commander) answerRequests(ctx context.Context, c board.Challenge, plan *PlanWithRoles, req PlanRequest) {
	for _, ask := range req.Requests {
		role := requestedRole(ask, req)
		sent := false
		for _, line := range plan.Roles {
			if line.Role == role && line.Count > 0 {
				sent = true
			}
		}
		body := fmt.Sprintf("OPERATOR REQUEST ANSWERED: a %s operator is sent with this plan.", role)
		if !sent {
			body = fmt.Sprintf("OPERATOR REQUEST ANSWERED: no %s operator is sent with this plan. The plan holds the work the board calls for now; ask again when what you found still calls for that role.", role)
		}
		if c.LocalWorkflow(!q.takesFlags, q.startsTargets) {
			// The room deduplicates on text. Include the request ID, and distinguish
			// a planned assignment from an actual worker start.
			state := "no matching role in the plan"
			if sent {
				state = "matching role included in the plan"
			}
			body = fmt.Sprintf("OPERATOR REQUEST ANSWERED [%s] %s (%s)", ask.ID, state, role)
		}
		if _, _, err := q.board.PostMessage(ctx, board.ChatMessage{
			Channel: c.ID, AuthorOperator: "commander", AuthorRole: "commander", Kind: board.MsgReply, Body: body, ReplyTo: ask.ID,
		}); err != nil && !errors.Is(err, board.ErrDuplicateMessage) {
			log.Printf("[commander] the request %s of %s was not answered: %v", ask.ID, c.ID, err)
			continue
		}
		// The answer is counted on the board as the answer to the operator's help
		// request: the request is no longer one nobody replied to.
		if err := q.board.NoteHelpReply(ctx, ask.ID); err != nil {
			log.Printf("[commander] the request %s of %s was answered but not marked so: %v", ask.ID, c.ID, err)
		}
	}
}

// runningDue reports whether a challenge is due for a plan: when it has none
// yet, or when the last one is PlanMinInterval old and no operator is running.
// A plan is never rewritten under operators that are working on the one before.
func runningDue(last time.Time, now time.Time, running int) bool {
	if last.IsZero() {
		return true
	}
	return running == 0 && now.Sub(last) >= PlanMinInterval
}

// refillDue enables continuous rolling refill when a high-concurrency plan drops
// strictly below half its target quota and at least 240s have passed since the
// last plan finished, preventing both straggler stalls and rapid replan churn.
func refillDue(last time.Time, now time.Time, running, target int) bool {
	if last.IsZero() || target < 3 {
		return false
	}
	if target == 3 {
		return running <= 1 && now.Sub(last) >= 180*time.Second
	}
	return running < target/2 && now.Sub(last) >= 240*time.Second
}

func isBinaryLikeChallenge(c board.Challenge) bool {
	low := strings.ToLower(c.Title + " " + c.Description)
	for _, kw := range []string{"嵌入式", "固件", "逆向", "二进制", "elf", "firmware", "reverse engineering", "binary", "decompile", "disassemble", "disassembly"} {
		if cueMatches(low, kw) {
			return true
		}
	}
	return false
}

// shouldUpgradeToFullChain upgrades a single-discipline track to TrackFullChain
// once live board signals prove the challenge spans a second orthogonal domain
// (e.g. a Web/Source/Intranet challenge yielding a SigBinarySample, or a
// Web/Source/Binary challenge discovering a SigInternalNet). Cached per
// board_version so idle ticks perform zero extra SQL queries.
func (q *Commander) shouldUpgradeToFullChain(ctx context.Context, c board.Challenge, now time.Time) bool {
	if q.board == nil || c.Track == board.TrackFullChain || c.Track == board.TrackUnknown {
		return false
	}
	q.mu.Lock()
	if prev, ok := q.trackSignalVer[c.ID]; ok && prev == c.BoardVersion {
		q.mu.Unlock()
		return false
	}
	if q.trackSignalVer == nil {
		q.trackSignalVer = make(map[string]int64)
	}
	q.trackSignalVer[c.ID] = c.BoardVersion
	q.mu.Unlock()

	sigs, err := q.board.ActiveSignals(ctx, c.ID, now, 0.05)
	if err != nil || len(sigs) == 0 {
		return false
	}
	hasBin, hasIntra := false, false
	for _, s := range sigs {
		switch s.Kind {
		case board.SigBinarySample:
			hasBin = true
		case board.SigInternalNet:
			hasIntra = true
		}
	}
	switch c.Track {
	case board.TrackWeb, board.TrackSource:
		return hasBin || hasIntra
	case board.TrackBinary:
		return hasIntra
	case board.TrackIntranet:
		return hasBin
	}
	return false
}

// shouldCorrectBinaryToWeb repairs false binary_pwn classifications on pure
// HTTP/Web targets (such as CMS challenges misclassified by a scout) when there
// are no binary cues, all endpoints are HTTP(S), and no binary_sample signal exists.
func (q *Commander) shouldCorrectBinaryToWeb(ctx context.Context, c board.Challenge) bool {
	if isBinaryLikeChallenge(c) || len(c.TargetEndpoints) == 0 {
		return false
	}
	for _, ep := range c.TargetEndpoints {
		low := strings.ToLower(strings.TrimSpace(ep))
		if !strings.HasPrefix(low, "http://") && !strings.HasPrefix(low, "https://") {
			return false
		}
	}
	if q.board != nil {
		if sigs, err := q.board.ActiveSignals(ctx, c.ID, time.Now(), 0.05); err == nil {
			for _, s := range sigs {
				if s.Kind == board.SigBinarySample {
					return false
				}
			}
		}
	}
	return true
}

func isIntranetLikeChallenge(c board.Challenge, flagProgress func(string) (int, int)) bool {
	if flagProgress != nil {
		if _, total := flagProgress(c.ID); total > 1 {
			return true
		}
	}
	low := strings.ToLower(c.Title + " " + c.Description)
	for _, kw := range []string{"全链路", "内网", "横向", "apt", "intranet", "lateral", "pivoting", "multi-host"} {
		if cueMatches(low, kw) {
			return true
		}
	}
	return false
}

// planRequestWith gathers what the commander knows about a challenge for the planner.
func (q *Commander) planRequestWith(ctx context.Context, c board.Challenge, dec StageDecision, elapsed time.Duration, room chaired, underminedDue bool) PlanRequest {
	req := PlanRequest{
		Challenge: c, Action: dec.Action, Tier: dec.Tier, Elapsed: elapsed,
		MaxOperators:  q.operatorsFor(c),
		ConfirmedDead: q.board.ConfirmedDeadEnds(ctx, c.ID),
	}
	if dec.MaxOperators > 0 {
		req.MaxOperators = dec.MaxOperators
	}
	if req.MaxOperators <= 0 {
		req.MaxOperators = 3
	}
	if q.requestOperators {
		req.Requests, _ = q.board.OpenOperatorRequests(ctx, c.ID)
	}
	if q.bounties {
		req.Bounties, _ = q.board.OpenBounties(ctx, c.ID)
	}
	if q.votes {
		req.Votes, _ = q.board.VoteCounts(ctx, c.ID)
	}
	if q.disputes {
		req.Help, req.Disputes = room.Requests, room.Disputes
	}
	requireVerify := false
	if pack, pol, ok := q.nonCTFPolicy(c); ok {
		snap := q.buildTaskSnapshot(ctx, c, pack, elapsed, false, true, 0)
		req.Phase = dec.Phase
		req.Round = dec.Round
		req.PlannerTier = pol.SelectTier("planner", snap, dec)
		req.MatrixHint = pack.PlannerMatrixHint
		requireVerify = pol.RequireVerification(snap)
		if pack.EnableChecklist {
			req.Checklist, _ = q.board.ListChecklist(ctx, c.ID)
		}
		if pack.EnableDeliverables {
			v := snap.Deliverable
			req.Deliverable = &v
		}
	}
	if q.flagProgressFn != nil {
		req.FlagTaken, req.FlagTotal = q.flagProgressFn(c.ID)
	} else {
		req.FlagTotal = q.flagCountOf(c.ID)
	}
	q.mu.Lock()
	councilOn := q.council
	mode := q.councilMode
	alreadyMet := q.met[c.ID]
	stalled := q.stalledRounds[c.ID]
	profilesFn := q.distinctProfilesFn
	q.mu.Unlock()
	if councilOn && !alreadyMet && mode != CouncilOff {
		var profiles []string
		if profilesFn != nil {
			profiles = profilesFn()
		}
		switch mode {
		case CouncilAuto:
			if len(profiles) >= 2 {
				if stalled >= 1 || underminedDue || dec.Action == ActionDualHetero {
					req.Council = true
					req.CouncilProfiles = profiles
				}
			} else if stalled >= 2 || underminedDue || (c.ParkCount >= 1 && req.FlagTaken == 0) {
				req.Council = true
				req.Dialectic = true
				if len(profiles) == 1 {
					req.CouncilProfiles = profiles
				}
			}
		default: // CouncilFirst (unit tests and scripted rehearsal)
			req.Council = true
			if len(profiles) >= 2 {
				req.CouncilProfiles = profiles
			}
		}
	}
	if q.verification || requireVerify {
		if unchecked, err := q.board.UnverifiedConclusions(ctx, c.ID); err == nil && len(unchecked) > maxUnchecked {
			req.Unverified = unchecked[:maxUnchecked]
		} else {
			req.Unverified = unchecked
		}
	}
	req.Facts, _ = q.board.ListRecentFacts(ctx, c.ID, 50)
	if sd, err := q.board.GetStateDigest(ctx, c.ID); err == nil && sd.Digest != "" {
		req.StateDigest = sd.Digest
	}
	if q.arsenalMatcher != nil {
		var text strings.Builder
		text.WriteString(c.Title)
		text.WriteByte('\n')
		text.WriteString(c.Description)
		for _, f := range req.Facts {
			text.WriteByte('\n')
			text.WriteString(f.Title)
			text.WriteByte(' ')
			text.WriteString(f.Summary)
		}
		req.ArsenalHints = q.arsenalMatcher(text.String())
	}
	// How each fact stands with the squad, and the conclusions that were
	// refuted: they are no basis for the next step.
	if len(req.Facts) > 0 {
		ids := make([]string, len(req.Facts))
		for i, f := range req.Facts {
			ids[i] = f.ID
		}
		if states, err := q.board.ChecksOf(ctx, c.ID, ids); err == nil {
			req.Checked = states
			for _, f := range req.Facts {
				if states[f.ID] == board.CheckRefutedState {
					req.Refuted = append(req.Refuted, f)
				}
			}
		}
	}
	req.Signals, _ = q.board.ActiveSignals(ctx, c.ID, time.Now(), 0.05)
	req.Undermined = q.underminedLeads(ctx, c.ID, req.Signals)
	req.DeadEnds, _ = q.board.ListDeadEnds(ctx, c.ID)
	req.Operators, _ = q.board.OperatorRunsOf(ctx, c.ID)
	if msgs, err := q.board.MessagesOf(ctx, c.ID, 0); err == nil && len(msgs) > 0 {
		var kept []board.ChatMessage
		for _, m := range msgs {
			if m.Kind == board.MsgSystem || strings.HasPrefix(strings.TrimSpace(m.Body), "STARTING:") {
				continue
			}
			kept = append(kept, m)
		}
		if len(kept) > 12 {
			kept = kept[len(kept)-12:]
		}
		req.RecentChat = kept
	}
	if p, roles, err := q.board.LatestPlan(ctx, c.ID); err == nil && p != nil {
		req.Previous = &PlanWithRoles{Plan: *p, Roles: roles}
	}
	return req
}

// tellRoom writes the plan into the discussion room of the challenge. The
// room refuses the same line twice, so a plan that repeats the one before
// leaves no second line; the plan itself is stored either way.
func (q *Commander) tellRoom(ctx context.Context, c board.Challenge, dec StageDecision, plan *PlanWithRoles) {
	if len(plan.Roles) == 0 {
		return
	}
	if plan.Plan.Source == PlanSourceCouncil {
		summary := plan.ProposalsSummary
		if summary != "" {
			_, _, _ = q.board.PostMessage(ctx, board.ChatMessage{
				Channel: c.ID, AuthorOperator: "commander", AuthorRole: "commander", Kind: board.MsgSystem, Body: summary,
			})
		}
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "PLAN for this stage (%s): ", plan.Plan.Source)
	for i, r := range plan.Roles {
		if i > 0 {
			sb.WriteString("; ")
		}
		fmt.Fprintf(&sb, "%s x%d", r.Role, r.Count)
		if r.Lane != "" {
			if r.ScopeKey != "" {
				fmt.Fprintf(&sb, " [%s/%s]", r.Lane, r.ScopeKey)
			} else {
				fmt.Fprintf(&sb, " [%s]", r.Lane)
			}
		}
		if r.Signal != "" {
			fmt.Fprintf(&sb, " at signal %s", r.Signal)
		}
		if r.Goal != "" {
			fmt.Fprintf(&sb, ": %s", r.Goal)
		}
	}
	if _, _, err := q.board.PostMessage(ctx, board.ChatMessage{
		Channel: c.ID, AuthorOperator: "commander", AuthorRole: "commander", Kind: board.MsgPlan, Body: sb.String(),
	}); err != nil {
		log.Printf("[commander] plan for %s was not told to the room: %v", c.ID, err)
	}
}

// SetRequestOperators says whether operators may ask the commander for another operator.
func (q *Commander) SetRequestOperators(on bool) { q.requestOperators = on }

// unlockAndApplyHint calls arena.UnlockHint once for c.ID and executes the
// four-step immediate tactical pivot when a non-empty official hint is returned:
//  1. MarkHintUnlocked (even on empty hint so the platform is never polled twice);
//  2. Persist a high-visibility OFFICIAL_PLATFORM_HINT fact + top-priority signal;
//  3. Clear plannedAt[c.ID] so Commander replans around the hint on THIS tick,
//     and steer any active operators immediately;
//  4. Ensure a dedicated post-hint sprint window (~18m, bounded by postHintStopSec
//     so an unsolved post-hint sprint parks cleanly instead of looping forever).
func (q *Commander) unlockAndApplyHint(ctx context.Context, c *board.Challenge, dec *StageDecision, elapsed time.Duration, now time.Time) bool {
	if q.arena == nil || c == nil {
		return false
	}
	hint, err := q.arena.UnlockHint(ctx, c.ID)
	if err != nil {
		return false
	}
	_ = q.board.MarkHintUnlocked(ctx, c.ID)
	c.HintUnlocked = true
	hint = strings.TrimSpace(hint)
	if hint == "" {
		log.Printf("[commander] platform returned empty hint for %s; marked checked", c.ID)
		return false
	}

	sprint := 18 * time.Minute
	if base := ChallengeBudget(q.cfg.ChallengeBudget); base > 0 && base < 12*time.Minute && base*3/4 < sprint {
		sprint = base * 3 / 4
		if sprint < 3*time.Minute {
			sprint = 3 * time.Minute
		}
	}
	parkAfter := ChallengeBudget(q.cfg.ChallengeBudget) + time.Duration(c.BudgetBonusSec)*time.Second
	rem := parkAfter - elapsed
	if rem < sprint {
		topUp := sprint - rem
		_ = q.board.AddBudgetBonus(ctx, c.ID, int64(topUp.Seconds()))
		c.BudgetBonusSec += int64(topUp.Seconds())
	}
	_ = q.board.SetStatus(ctx, c.ID, board.StatusSquad)
	c.Status = board.StatusSquad
	q.NotifyHintReceived(c.ID)

	q.mu.Lock()
	if q.postHintStopSec == nil {
		q.postHintStopSec = make(map[string]int64)
	}
	q.postHintStopSec[c.ID] = c.ActiveElapsedSec + int64(sprint.Seconds())
	delete(q.plannedAt, c.ID)
	q.mu.Unlock()

	_, _ = q.board.AddFact(ctx, board.Fact{
		ChallengeID:     c.ID,
		Kind:            "hint",
		Title:           "OFFICIAL_PLATFORM_HINT",
		Summary:         hint,
		CreatorOperator: "commander",
		CreatedAt:       now,
	})
	p, _ := json.Marshal(map[string]string{"official_hint": hint})
	_, _ = q.board.EmitSignal(ctx, board.Signal{
		ChallengeID:     c.ID,
		Kind:            board.SigHumanHint,
		Title:           "OFFICIAL_HINT: " + hint,
		PayloadJSON:     string(p),
		PriorityBase:    10.0,
		HalfLifeSec:     14400,
		CreatorOperator: "commander",
		CreatedAt:       now,
	})
	if steerer, ok := any(q.spawner).(interface {
		SteerChallenge(challengeID, msg string) int
	}); ok {
		steerer.SteerChallenge(c.ID, "[OFFICIAL PLATFORM HINT UNLOCKED] "+hint+"\nPivot immediately to test and exploit this official hint!")
	}
	log.Printf("[commander] official hint unlocked for %s (+%s sprint window)", c.ID, sprint)
	*dec = StageDecision{Action: ActionSquad, Tier: "code", Note: "post-hint resumed"}
	return true
}

type cachedWideBoard struct {
	version int64
	minute  int64
	wide    bool
}

func (q *Commander) isWideBoardCached(ctx context.Context, cand board.Challenge, now time.Time) bool {
	if q.board == nil {
		return false
	}
	minute := now.Unix() / 60
	q.mu.Lock()
	if cv, ok := q.wideBoardCache[cand.ID]; ok && cv.version == cand.BoardVersion && cv.minute == minute {
		q.mu.Unlock()
		return cv.wide
	}
	q.mu.Unlock()
	facts, _ := q.board.ListRecentFacts(ctx, cand.ID, 60)
	sigs, _ := q.board.ActiveSignals(ctx, cand.ID, now, 0.05)
	wide := DetectWideBoardTopology(facts, sigs)
	q.mu.Lock()
	if q.wideBoardCache == nil {
		q.wideBoardCache = make(map[string]cachedWideBoard)
	}
	q.wideBoardCache[cand.ID] = cachedWideBoard{version: cand.BoardVersion, minute: minute, wide: wide}
	q.mu.Unlock()
	return wide
}
