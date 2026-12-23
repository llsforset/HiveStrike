package queen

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

	"github.com/llsforset/HiveStrike/internal/arena"
	"github.com/llsforset/HiveStrike/internal/board"
)

type BeeSpawner interface {
	SpawnForStage(ctx context.Context, ch board.Challenge, dec StageDecision) error
	CancelChallenge(challengeID string)
	ActiveSolveChallenges() int
	ActiveScoutCount() int
	RunningBees(challengeID string) int
}

type QueenConfig struct {
	MaxConcurrentChallenges int
	MaxScoutConcurrency     int
	ReasonBudgetRatio       float64
	DisableFastPath         bool
	// MaxBeesPerChallenge is how many bees a plan may name for one challenge.
	// It is the limit the swarm enforces; 0 means 3.
	MaxBeesPerChallenge int
	// Dynamic operator pool (BLACKLANCE v2). When both MaxTotalOperators and
	// MaxOperatorsPerChallenge are <= 0, legacy MaxBeesPerChallenge applies.
	MaxTotalOperators        int
	MinOperatorsPerChallenge int
	MaxOperatorsPerChallenge int
	// ChallengeBudget is how much active time a challenge is given before
	// the ladder parks it. The stages of the ladder divide it in the
	// proportion they always had. Zero means the default, which
	// ChallengeBudget names.
	ChallengeBudget time.Duration
}

type Queen struct {
	board      *board.Board
	arena      arena.Client
	spawner    BeeSpawner
	cfg        QueenConfig
	retryFlags func(context.Context) error
	health     func() bool
	// planner divides the work of a swarm stage. Nil means the queen divides
	// it by rule.
	planner Planner
	// gate is asked before bees are sent at a challenge. A range that
	// starts its targets answers here whether the challenge's target is
	// running; nil means nothing has to be started.
	gate func(ctx context.Context, challengeID string) error
	// startsTargets says whether the range starts the targets of its
	// challenges, as opposed to listing their addresses. See
	// SetStartsTargets.
	startsTargets bool
	// hintGate is asked before a hint is read for a challenge. Nil means the
	// queen decides by its own rule on the challenge's points; otherwise the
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
	// toldUndermined is, by challenge id, the set of refuted leads the queen
	// already told the room of when lines of the plan in force rested on them.
	// A set is told once: the room would refuse the same line again, and the
	// queen must go on to divide the work again.
	toldUndermined map[string]string
	// autonomy says plans name directions and the bees choose their leads.
	autonomy bool
	// requestBees says the queen reads the requests of bees for other bees
	// and answers them.
	requestBees bool
	// verification says the queen sends a bee to check a conclusion no other
	// bee checked.
	verification bool
	// takesFlags says whether the range takes flags; it is told to whichever
	// planner is set, as autonomy is. It is true until the queen is told
	// otherwise, as every range took flags before.
	takesFlags bool
	// bounties says the unclaimed bounties of a challenge are put to the
	// queen as directions.
	bounties bool
	// votes says the queen is told of the votes of the bees on the board
	// before it plans.
	votes bool
	// disputes says the queen reads what the room left open before it
	// plans: help requests no bee answered and disputes nobody settled.
	disputes bool
	// council says whether a deliberation meeting is enabled, councilMode
	// selects when it convenes ("first" | "auto" | "off"), and
	// distinctProfilesFn returns healthy distinct planning profile IDs.
	council            bool
	councilMode        CouncilMode
	distinctProfilesFn func() []string
	// roundStartFlags and stalledRounds track swarm rounds that closed with
	// zero newly captured flags so CouncilAuto convenes once on genuine stall.
	roundStartFlags map[string]int
	stalledRounds   map[string]int
	// hasUntouchedPending tracks whether Phase-1 untried challenges remain in
	// queue; breakthroughExtended records one-time Phase-2 >1h mid-run boosts.
	hasUntouchedPending  bool
	tickedOnce           bool
	breakthroughExtended map[string]bool
	// adaptiveDifficulty says the difficulty is corrected as the work goes,
	// and the number of bees follows it.
	adaptiveDifficulty bool
	// roundOpen holds, for each challenge that was sent a round of the
	// swarm, that the round is not yet looked at for a raise of the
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
	// capped holds challenges parked by token cap so endgame unfreeze skips them.
	capped map[string]bool
	// plateau marks single-flag challenges with >=4 consecutive zero-progress
	// rounds so they yield slots to other contenders.
	plateau map[string]bool
}

// SetAdaptiveDifficulty says whether the difficulty of a challenge is
// corrected as the work goes: raised when a round of the swarm ends without
// a flag, lowered when the challenge is solved fast. The number of bees a
// plan may name follows the difficulty only while it is on.
func (q *Queen) SetAdaptiveDifficulty(on bool) { q.adaptiveDifficulty = on }

// SetDisputes says whether the queen reads what the room left open before it
// plans: help requests no bee answered and disputes nobody settled.
func (q *Queen) SetDisputes(on bool) { q.disputes = on }

// CouncilMode controls when the queen convenes a multi-role deliberation
// meeting before dividing swarm work.
type CouncilMode string

const (
	CouncilOff   CouncilMode = "off"
	CouncilFirst CouncilMode = "first"
	CouncilAuto  CouncilMode = "auto"
)

// SetCouncil says whether the queen holds a short meeting before the first
// plan of a challenge: bees of different roles are asked how they would go
// on, and the queen divides the work with their proposals in hand.
func (q *Queen) SetCouncil(on bool) {
	q.mu.Lock()
	q.council = on
	if !on {
		q.councilMode = CouncilOff
	} else if q.councilMode == "" || q.councilMode == CouncilOff {
		q.councilMode = CouncilFirst
	}
	q.mu.Unlock()
}

// SetCouncilPolicy configures adaptive or explicit council deliberation along
// with an optional dynamic provider of healthy distinct planning profile IDs.
func (q *Queen) SetCouncilPolicy(mode CouncilMode, distinctProfiles func() []string) {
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

// SetVotes says whether the queen is told of the votes of the bees on the
// board before it plans.
func (q *Queen) SetVotes(on bool) { q.votes = on }

// SetBounties says whether the unclaimed bounties of a challenge are put to
// the queen as directions.
func (q *Queen) SetBounties(on bool) { q.bounties = on }

// SetVerification says whether the queen sends a bee to check what another
// bee concluded.
func (q *Queen) SetVerification(on bool) {
	q.verification = on
	q.tellPlanner()
}

// SetTakesFlags says whether the range takes flags. On one that takes none,
// a penetration test, the queen's question says that a target is done by
// its goals and says nothing of flags.
func (q *Queen) SetTakesFlags(on bool) {
	q.takesFlags = on
	q.tellPlanner()
}

// TakesFlags says whether the range the queen works on takes flags.
func (q *Queen) TakesFlags() bool { return q.takesFlags }

// tellPlanner hands the planner the says that are kept on the queen, so
// that they hold whatever planner is set and whenever it was set.
func (q *Queen) tellPlanner() {
	p, ok := q.planner.(*ModelPlanner)
	if !ok {
		return
	}
	p.SetAutonomy(q.autonomy)
	p.SetTakesFlags(q.takesFlags)
	p.SetVerification(q.verification)
}

// SetAutonomy says whether plans name directions instead of leads. It is
// what the model is asked for, and what the rule plan writes; the bees take
// the leads themselves (bees.SwarmRunner.SetFeatures, Autonomy).
func (q *Queen) SetAutonomy(on bool) {
	q.autonomy = on
	q.tellPlanner()
}

func New(b *board.Board, arenaClient arena.Client, spawner BeeSpawner, cfg QueenConfig) *Queen {
	if cfg.MaxConcurrentChallenges <= 0 {
		cfg.MaxConcurrentChallenges = 3
	}
	if cfg.MaxScoutConcurrency <= 0 {
		cfg.MaxScoutConcurrency = 6
	}
	if cfg.ReasonBudgetRatio <= 0 {
		cfg.ReasonBudgetRatio = 0.25
	}
	return &Queen{
		board:     b,
		arena:     arenaClient,
		spawner:   spawner,
		cfg:       cfg,
		seenOps:   make(map[string]struct{}),
		plannedAt: make(map[string]time.Time),
		met:       make(map[string]bool),

		toldUndermined: make(map[string]string),
		// Every range took flags before there were others: a queen told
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
		breakthroughExtended: make(map[string]bool),
		peerGrace:            150 * time.Second,
		stickyNoContender:    cfg.MaxTotalOperators > 0 || cfg.MaxOperatorsPerChallenge > 0,
	}
}

// SetAllowlist restricts the Commander to the given challenge IDs (empty = all).
func (q *Queen) SetAllowlist(ids []string) {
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
func (q *Queen) Allowlist() []string {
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

func (q *Queen) isAllowed(id string) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.allowlist) == 0 {
		return true
	}
	return q.allowlist[id]
}

// SetTargetHealthCheck sets an optional liveness probe used before resetting a
// target container on slice expiry. Healthy containers are not blindly reset.
func (q *Queen) SetTargetHealthCheck(fn func(ctx context.Context, endpoints []string) bool) {
	q.healthCheck = fn
}

// SetPeerGrace sets how long Commander waits for fellow active operators to
// answer a help request before stepping in.
func (q *Queen) SetPeerGrace(d time.Duration) { q.peerGrace = d }

// NotifyHintReceived resets no-progress shrinkage for a challenge when an
// operator injects a hint or breakthrough signal.
func (q *Queen) NotifyHintReceived(challengeID string) {
	q.mu.Lock()
	delete(q.noProgress, challengeID)
	delete(q.plateau, challengeID)
	delete(q.capped, challengeID)
	q.mu.Unlock()
}

// SetStickyNoContender toggles in-place slice extension when no contender wants
// the container slot.
func (q *Queen) SetStickyNoContender(on bool) {
	q.mu.Lock()
	q.stickyNoContender = on
	q.mu.Unlock()
}

// SetCanReset installs a non-destructive pre-check queried before cancelling
// operators for a reset.
func (q *Queen) SetCanReset(fn func(challengeID string) bool) { q.canReset = fn }

// SetCapped marks or unmarks a challenge as token-capped so endgame unfreeze
// never loops on it.
func (q *Queen) SetCapped(challengeID string, capped bool) {
	q.mu.Lock()
	if capped {
		q.capped[challengeID] = true
	} else {
		delete(q.capped, challengeID)
	}
	q.mu.Unlock()
}

func (q *Queen) isCapped(id string) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.capped[id]
}

// NoProgressRounds returns the current consecutive zero-progress round count.
func (q *Queen) NoProgressRounds(id string) int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.noProgress[id]
}

// recordRoundProgress compares the board snapshot against the last snapshot
// observed when a round closed. Consecutive zero-progress rounds trigger the
// soft operator cap shrink (8 -> 4 -> 2) and plateau flag at >=4 rounds.
func (q *Queen) recordRoundProgress(ctx context.Context, challengeID string) {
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
	isSingleFlag := q.flagCountOf(challengeID) <= 1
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
	// Once a single-flag challenge has accumulated plenty of facts, restating
	// findings without capturing a flag should not keep noProgress pinned at 0.
	saturatedSingle := isSingleFlag && prev.Facts >= 25
	if snap.Flags > prev.Flags || (!saturatedSingle && (snap.Facts > prev.Facts || snap.Signals > prev.Signals)) {
		q.noProgress[challengeID] = 0
		delete(q.plateau, challengeID)
		return
	}
	q.noProgress[challengeID]++
	if q.noProgress[challengeID] >= 4 {
		q.plateau[challengeID] = true
	}
}

// hasContender reports whether another allowed, non-capped, non-solved
// challenge is waiting for a slot with a compelling claim (untouched pending
// challenge, or parked challenge with >= 1.25x ROI or when current is plateaued).
func (q *Queen) hasContender(challenges []board.Challenge, cur board.Challenge) bool {
	curROI := q.roiScore(cur)
	q.mu.Lock()
	curPlateau := q.plateau[cur.ID]
	q.mu.Unlock()
	for _, other := range challenges {
		if other.ID == cur.ID || other.Status == board.StatusSolved || q.isCapped(other.ID) {
			continue
		}
		if other.Status == board.StatusPending && other.FirstStartedAt == 0 {
			return true
		}
		if other.Status == board.StatusParked {
			q.mu.Lock()
			otherPlateau := q.plateau[other.ID]
			q.mu.Unlock()
			if otherPlateau {
				continue
			}
			if curPlateau {
				return true
			}
			if q.roiScore(other) >= curROI*1.25 {
				return true
			}
		}
	}
	return false
}

func (q *Queen) roiScore(c board.Challenge) float64 {
	return q.remainingPoints(c) / (float64(c.ActiveElapsedSec)/60.0 + 10.0)
}

// SetPlanner gives the queen a model to divide the work with. Without one the
// work is divided by rule.
func (q *Queen) SetPlanner(p Planner) { q.planner = p; q.tellPlanner() }

func (q *Queen) BindFlagRetry(fn func(context.Context) error) { q.retryFlags = fn }

// SetSpawnGate gives the queen the question to ask before bees are sent at
// a challenge: is its target ready? An error from the gate means "not yet":
// nothing is spawned for the challenge on this tick, nothing of its state
// moves, and it is asked again on the next tick. A scout is not sent through
// the gate when the challenge has an address: it reads that target and starts
// nothing. A challenge with no address has no target to read, and its scout
// is asked about the gate like every other bee.
func (q *Queen) SetSpawnGate(fn func(ctx context.Context, challengeID string) error) { q.gate = fn }

// SetStartsTargets says whether the range starts the targets of its
// challenges. On such a range a challenge has no address until its target is
// running, so a scout is sent through the gate like every other bee. Left
// unsaid, the range is one whose list carries the addresses, and a scout is
// sent without the gate.
func (q *Queen) SetStartsTargets(on bool) { q.startsTargets = on }

// SetHintGate gives the queen the question to ask before a hint is read:
// may this challenge have one? A range where a hint costs a share of the
// score that is not known until the hint is read answers by rule (late in
// the task, for a challenge with no flag at all, once per challenge). When
// the gate says no, no hint is read and the challenge is parked as it would
// be without one. Without a gate the queen weighs the hint against the
// challenge's points, as it always did.
func (q *Queen) SetHintGate(fn func(challengeID string) bool) { q.hintGate = fn }

// SetResetter gives the queen the way to reset the target of a challenge:
// close it, so that the next bee sent at the challenge starts it afresh. It
// answers whether a reset was made. It is asked for a challenge the ladder
// is about to park, before any hint is read: a reset costs no score, and a
// hint may.
func (q *Queen) SetResetter(fn func(ctx context.Context, challengeID string) (bool, error)) {
	q.resetter = fn
}

// SetReleaser gives the queen the way to release a challenge's target when it
// is parked, freeing its platform slot for other waiting challenges.
func (q *Queen) SetReleaser(fn func(ctx context.Context, challengeID string) error) {
	q.releaser = fn
}

// SetFlagCount tells the queen how many flags each challenge holds so Pass 1
// can sweep single-flag challenges before deep multi-flag chains and grant
// multi-flag chains an appropriate initial budget.
func (q *Queen) SetFlagCount(fn func(challengeID string) int) {
	q.flagCountFn = fn
}

// SetFlagProgress tells the queen how many flags of a challenge have been
// captured vs total, so endgame scheduling prioritizes remaining points.
func (q *Queen) SetFlagProgress(fn func(challengeID string) (taken, total int)) {
	q.flagProgressFn = fn
}

// SetArsenalMatcher installs an offline catalog matcher that injects matched
// product+version CVE advisories into each plan request automatically.
func (q *Queen) SetArsenalMatcher(fn func(text string) string) {
	q.arsenalMatcher = fn
}

func (q *Queen) flagCountOf(id string) int {
	if q.flagCountFn == nil {
		return 1
	}
	if n := q.flagCountFn(id); n > 0 {
		return n
	}
	return 1
}

// afterResetActive is the active time a challenge is given again after its
// target was reset: what it had when it left scouting. The bees then have a
// whole stage on the new target before the ladder parks it again.
const afterResetActive = 3 * time.Minute

// GatedHints reports whether the queen asks a gate before a hint is read.
// It is true for a range whose hints cost a share the range does not name.
func (q *Queen) GatedHints() bool { return q.hintGate != nil }

// SetHealthProbe lets the queen hold the ladder while no model profile can take
// requests. Without it, a gateway outage would burn every challenge's active
// budget on bees that never get to think.
func (q *Queen) SetHealthProbe(fn func() bool) { q.health = fn }

// Paused says whether the queen is holding the ladder, whoever asked for it.
func (q *Queen) Paused() bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.held.gateway || q.held.operator
}

// Hold is the operator's word: the queen stops deciding, and the bees that are
// at work run to their end. A second call is harmless; Release takes it back.
func (q *Queen) Hold() {
	q.mu.Lock()
	was := q.PausedLocked()
	q.held.operator = true
	q.mu.Unlock()
	if !was {
		log.Printf("[queen] held by the operator; the ladder stands still, bees at work run on")
	}
}

// Release takes the operator's hold away. The ladder stays still when the
// model gateway is still out.
func (q *Queen) Release() {
	q.mu.Lock()
	q.held.operator = false
	still := q.held.gateway
	q.mu.Unlock()
	if !still {
		log.Printf("[queen] released by the operator; the ladder moves again")
	}
}

// PausedLocked is Paused for a caller that holds the mutex.
func (q *Queen) PausedLocked() bool { return q.held.gateway || q.held.operator }

// heldOperator says whether the operator is holding the ladder.
func (q *Queen) heldOperator() bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.held.operator
}

// WhyHeld says in words why the ladder stands still: the operator asked for
// it, the model gateway is out, or both. Empty when the queen is not held.
func (q *Queen) WhyHeld() string {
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
func (q *Queen) Pause() {
	q.mu.Lock()
	q.held.gateway = true
	q.mu.Unlock()
}

// Resume is the word the health probe uses: the gateway is back.
func (q *Queen) Resume() {
	q.mu.Lock()
	q.held.gateway = false
	q.mu.Unlock()
}

func (q *Queen) Tick(ctx context.Context, now time.Time, delta time.Duration) error {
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
					ChallengeID:   m.ChallengeID,
					Kind:          board.SigHumanHint,
					Title:         "OPERATOR_HINT: " + m.Text,
					PayloadJSON:   string(p),
					PheromoneBase: 10.0,
					HalfLifeSec:   14400,
					CreatorBee:    "operator",
					CreatedAt:     now,
				})
				_ = q.board.SetStatus(ctx, m.ChallengeID, board.StatusSwarm)
				log.Printf("[queen] operator hint applied to %s", m.ChallengeID)
			}
		}
	}
	if q.health != nil && !q.health() {
		if !q.Paused() {
			log.Printf("[queen] no model profile is available; holding the ladder and the clocks")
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
			q.spawner.CancelChallenge(c.ID)
			if q.releaser != nil && len(c.TargetEndpoints) > 0 {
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
		// 1. Keep currently running challenges ahead so active bees are serviced
		// and never preempted mid-flight.
		ai, aj := q.spawner.RunningBees(ci.ID) > 0, q.spawner.RunningBees(cj.ID) > 0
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
			// Two-wave Pass 1: sweep all single-flag challenges before long
			// multi-flag chains (flag_count > 1) so no quick wins starve waiting
			// for a slot.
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
		sort.Slice(parkedIdx, func(a, b int) bool {
			ca, cb := challenges[parkedIdx[a]], challenges[parkedIdx[b]]
			da, db := deprioritized[ca.ID], deprioritized[cb.ID]
			if da != db {
				return !da
			}
			// Prioritize remaining points per invested minute, giving T0 targets
			// (partially solved multi-flag chains or proven primitives) a 1.6x boost.
			ra, rb := q.remainingPoints(ca), q.remainingPoints(cb)
			if ra > 0 || rb > 0 {
				sa := ra / (float64(ca.ActiveElapsedSec)/60.0 + 10.0)
				sb := rb / (float64(cb.ActiveElapsedSec)/60.0 + 10.0)
				if t0Priority[ca.ID] {
					sa *= 1.6
				}
				if t0Priority[cb.ID] {
					sb *= 1.6
				}
				if diff := sa - sb; diff > 1e-6 || diff < -1e-6 {
					return sa > sb
				}
			}
			if ca.ActiveElapsedSec != cb.ActiveElapsedSec {
				return ca.ActiveElapsedSec < cb.ActiveElapsedSec
			}
			return ca.BasePoints > cb.BasePoints
		})
		for k := 0; k < len(parkedIdx) && k < need; k++ {
			idx := parkedIdx[k]
			cid := challenges[idx].ID
			bonus := q.giveBudgetFor(ctx, challenges[idx])
			challenges[idx].Status = board.StatusSwarm
			challenges[idx].BudgetBonusSec += int64(bonus.Seconds())
			taken := q.flagCountOf(cid)
			if q.flagProgressFn != nil {
				taken, _ = q.flagProgressFn(cid)
			}
			if taken == 0 {
				// Allow Endgame Pass-2 re-entry on a 0-point challenge to convene a
				// fresh Dialectical Debate to escape the Pass-1 local optimum.
				q.mu.Lock()
				delete(q.met, cid)
				q.mu.Unlock()
			}
			tag := ""
			if deprioritized[cid] {
				tag = " [deprioritized]"
			}
			log.Printf("[queen] endgame: unfreezing %s for %s more%s", cid, bonus, tag)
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
			facts, _ := q.board.ListRecentFacts(ctx, cand.ID, 60)
			sigs, _ := q.board.ActiveSignals(ctx, cand.ID, now, 0.05)
			if DetectWideBoardTopology(facts, sigs) {
				wideBoard[cand.ID] = true
			}
		}
	}
	quotas := ComputeQuotasWithTopology(quotaCandidates, q.cfg, npCopy, q.flagProgressFn, wideBoard)

	for i := range challenges {
		c := challenges[i]
		// The list was read at the top of the tick. A bee that ended in between
		// has written its report since, so an idle challenge is read again
		// before a decision is made on it. Without this a scout that just
		// classified the challenge got a second one sent after it.
		if q.spawner.RunningBees(c.ID) == 0 {
			if fresh, err := q.board.GetChallenge(ctx, c.ID); err == nil {
				c = *fresh
			}
		}
		if c.Status == board.StatusSolved {
			if q.adaptiveDifficulty {
				q.lowerDifficultyWhenSolvedFast(ctx, c)
			}
			q.spawner.CancelChallenge(c.ID)
			if q.releaser != nil && len(c.TargetEndpoints) > 0 {
				if relErr := q.releaser(ctx, c.ID); relErr != nil && !errors.Is(relErr, arena.ErrTaskOver) {
					log.Printf("[queen] %s solved but target could not be released: %v", c.ID, relErr)
				}
			}
			continue
		}
		if c.Status == board.StatusParked {
			continue
		}
		// A round of the swarm is over and the challenge is still unsolved:
		// update no-progress counter and correct difficulty before planning.
		if c.Status == board.StatusSwarm && q.spawner.RunningBees(c.ID) == 0 {
			q.recordRoundProgress(ctx, c.ID)
			if q.adaptiveDifficulty {
				c = q.correctDifficulty(ctx, c)
			}
		}
		if delta > 0 && q.spawner.RunningBees(c.ID) > 0 {
			effDelta := delta
			if effDelta > 30*time.Second {
				effDelta = 30 * time.Second
			}
			sec := int64(effDelta.Seconds())
			if sec < 1 {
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
		if elapsed >= ScoutWindow && (c.Track == board.TrackUnknown || c.Difficulty == board.DiffUnknown) {
			// The scout window is over and nobody classified the challenge. Guess
			// from the text so the ladder and the role selection keep moving.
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
		if c.Track == board.TrackWeb && isBinaryLikeChallenge(c) {
			_ = q.board.SetClassification(ctx, c.ID, board.TrackBinary, c.Difficulty)
			c.Track = board.TrackBinary
		} else if c.Track == board.TrackWeb && isIntranetLikeChallenge(c, q.flagProgressFn) {
			_ = q.board.SetClassification(ctx, c.ID, board.TrackIntranet, c.Difficulty)
			c.Track = board.TrackIntranet
		}
		dec := q.decideStage(c, elapsed, easyQueueEmpty, reasonShare)
		// Narrow single-target Hard challenges run 1 initial code-tier single-operator
		// probe before fanning out into a multi-agent swarm (only when dynamic pool
		// scheduling is active and the challenge has not already entered swarm).
		if q.dynamicPoolActive() && !q.cfg.DisableFastPath && c.Difficulty == board.DiffHard &&
			c.Status != board.StatusSwarm && elapsed < BlitzUntil(q.cfg.ChallengeBudget) {
			isWide := q.flagCountOf(c.ID) > 1 ||
				len(c.TargetEndpoints) > 1 ||
				c.Track == board.TrackIntranet ||
				c.Track == board.TrackFullChain ||
				c.Track == board.TrackSource ||
				wideBoard[c.ID]
			if !isWide && q.blitzBeesRun(ctx, c.ID) == 0 {
				dec = StageDecision{Action: ActionBlitz, Tier: "code", Note: "narrow single-target hard challenge: initial single-operator probe"}
			}
		}
		// Compute remaining active budget in the current slice so the spawner
		// clamps new bees' RunBudget (leaving room for conclude before park).
		parkAfter := ChallengeBudget(q.cfg.ChallengeBudget) + time.Duration(c.BudgetBonusSec)*time.Second
		rem := parkAfter - elapsed
		// Phase 2 (!hasUntouchedPending): once all challenges have been tried at
		// least once, grant a one-time +25m mid-run extension past 1 hour when a
		// challenge newly achieves a proven breakthrough primitive on the board.
		if q.stickyNoContender && !hasUntouchedPending && c.Status != board.StatusPending && c.Status != board.StatusScouting &&
			dec.Action != ActionScout && rem > 0 && rem < 25*time.Minute && q.board != nil && q.board.HasProvenPrimitive(ctx, c.ID) {
			q.mu.Lock()
			alreadyBoosted := q.breakthroughExtended[c.ID]
			if !alreadyBoosted {
				q.breakthroughExtended[c.ID] = true
			}
			q.mu.Unlock()
			if !alreadyBoosted {
				boost := 25*time.Minute - rem
				_ = q.board.AddBudgetBonus(ctx, c.ID, int64(boost.Seconds()))
				c.BudgetBonusSec += int64(boost.Seconds())
				parkAfter += boost
				rem = parkAfter - elapsed
				log.Printf("[commander] %s phase-2 breakthrough extend +%s (allowing >1h continuous finish)", c.ID, boost)
			}
		}
		if q.stickyNoContender && c.Status != board.StatusPending && c.Status != board.StatusScouting &&
			dec.Action != ActionScout && rem > 0 && rem < 6*time.Minute && !q.hasContender(challenges, c) {
			grant := q.giveBudgetFor(ctx, c)
			c.BudgetBonusSec += int64(grant.Seconds())
			parkAfter += grant
			rem = parkAfter - elapsed
			log.Printf("[commander] %s proactive sticky extend +%s (avoiding slice-boundary truncation)", c.ID, grant)
		}
		if rem > 0 {
			dec.Remaining = rem
		}
		// Never launch a fresh wave (or waste a planning call) right before a
		// slice expires; park directly so the container slot rotates cleanly.
		if dec.Action != ActionScout && dec.Action != ActionPark && q.spawner.RunningBees(c.ID) == 0 {
			minSpawn := 120 * time.Second
			if quarter := ChallengeBudget(q.cfg.ChallengeBudget) / 4; quarter < minSpawn {
				minSpawn = quarter
			}
			if minSpawn > 0 && dec.Remaining > 0 && dec.Remaining < minSpawn {
				dec = StageDecision{Action: ActionPark, Tier: "fast", Note: "remaining slice too short for a new bee; parking early"}
			}
		}
		if q.cfg.DisableFastPath && dec.Action == ActionBlitz {
			dec = StageDecision{Action: ActionSwarm, Tier: "code", Note: "fast path disabled"}
		}
		maxBlitz := BlitzBeesPerChallenge
		if c.Difficulty == board.DiffHard {
			maxBlitz = 1
		}
		if dec.Action == ActionBlitz && q.blitzBeesRun(ctx, c.ID) >= maxBlitz {
			// One approach gets one bee, and the blitz bee is one approach:
			// it always leaves with the same mission and takes nothing along
			// of what the bees before it found. After maxBlitz of them the
			// challenge is planned for, and the bees of the plan go with
			// different tasks.
			dec = StageDecision{Action: ActionSwarm, Tier: "code", Note: "two blitz bees ran on this challenge and it is unsolved: it is planned for"}
			// The stage is decided afresh on every tick, so while the bees of
			// the plan are at work this is where the decision comes each time.
			// The reason is said when the stage changes, which is when no bee
			// is at work on the challenge: said on every tick it buried what
			// the queen decided meanwhile.
			if q.spawner.RunningBees(c.ID) == 0 {
				if maxBlitz == 1 {
					log.Printf("[queen] %s: initial single-operator probe finished unsolved; transitioning to planned swarm", c.ID)
				} else {
					log.Printf("[queen] %s: two blitz bees have run on it and it is unsolved; the stage is planned for instead of a third", c.ID)
				}
			}
		}
		if dec.Action == ActionScout {
			if q.spawner.RunningBees(c.ID) > 0 || q.spawner.ActiveScoutCount() >= q.cfg.MaxScoutConcurrency {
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
		} else if q.spawner.RunningBees(c.ID) == 0 && q.spawner.ActiveSolveChallenges() >= q.cfg.MaxConcurrentChallenges {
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
		if dec.Action == ActionPark && q.stickyNoContender && !q.hasContender(challenges, c) {
			grant := q.giveBudgetFor(ctx, c)
			c.BudgetBonusSec += int64(grant.Seconds())
			dec = StageDecision{Action: ActionSwarm, Tier: "code", Note: "sticky extend: no contender waiting"}
			if q.spawner.RunningBees(c.ID) == 0 {
				log.Printf("[commander] %s sticky extend +%s in-place (no contender; keeping container alive)", c.ID, grant)
			}
		}
		if dec.Action == ActionPark {
			if q.resetter != nil && (q.canReset == nil || q.canReset(c.ID)) {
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
					q.spawner.CancelChallenge(c.ID)
					if reset, err := q.resetter(ctx, c.ID); err != nil {
						log.Printf("[commander] %s could not have its target reset: %v", c.ID, err)
					} else if reset {
						resetActive := afterResetActive
						if maxAct := ChallengeBudget(q.cfg.ChallengeBudget) / 2; maxAct < resetActive {
							resetActive = maxAct
						}
						_ = q.board.SetActiveElapsed(ctx, c.ID, int64(resetActive.Seconds()))
						_ = q.board.SetStatus(ctx, c.ID, board.StatusSwarm)
						if decayed, _ := q.board.DecayUnverifiedDeadEnds(ctx, c.ID); decayed > 0 {
							log.Printf("[commander] %s marked %d unverified single-operator dead-end(s) as stale after reset", c.ID, decayed)
						}
						if staleTopo, _ := q.board.MarkTopologyStale(ctx, c.ID); staleTopo > 0 {
							log.Printf("[commander] %s marked %d internal topology fact(s) stale after reset", c.ID, staleTopo)
						}
						q.mu.Lock()
						delete(q.noProgress, c.ID)
						delete(q.plateau, c.ID)
						delete(q.roundOpen, c.ID)
						q.awaitingRestart[c.ID] = true
						if q.board.HasProvenPrimitive(ctx, c.ID) {
							q.resetReplayUntil[c.ID] = now.Add(90 * time.Second)
						}
						q.mu.Unlock()
						_, _ = q.board.EmitSignal(ctx, board.Signal{
							ChallengeID:   c.ID,
							Kind:          board.SigVulnLead,
							Title:         "TARGET_RESET: container restarted fresh; replay any previously proven RCE/foothold first",
							PayloadJSON:   `{"note":"Prior dead-ends about 502, connection refused, wedged queues, or build/package caches are stale on a fresh target. Replay proven primitives first with a full flag-dump payload and unique package/file names. Re-verify internal 172.18.x.x bridge IPs if multi-host."}`,
							PheromoneBase: 4.5,
							HalfLifeSec:   14400,
							CreatorBee:    "commander",
							CreatedAt:     now,
						})
						log.Printf("[commander] %s had its target reset; it is tried again", c.ID)
						continue
					}
				}
			}
			mayHaveHint := q.hintGate != nil && q.hintGate(c.ID)
			if q.hintGate == nil {
				mayHaveHint = ShouldUnlockHintOn(c, elapsed, easyQueueEmpty, 0.35, 10, q.cfg.ChallengeBudget)
			}
			if q.arena != nil && mayHaveHint {
				if hint, err := q.arena.UnlockHint(ctx, c.ID); err == nil && hint != "" {
					_ = q.board.MarkHintUnlocked(ctx, c.ID)
					_ = q.board.SetActiveElapsed(ctx, c.ID, int64(CodeUntil(q.cfg.ChallengeBudget).Seconds()))
					_ = q.board.SetStatus(ctx, c.ID, board.StatusSwarm)
					q.NotifyHintReceived(c.ID)
					p, _ := json.Marshal(map[string]string{"hint_chest": hint})
					_, _ = q.board.EmitSignal(ctx, board.Signal{
						ChallengeID: c.ID, Kind: board.SigHumanHint, Title: "HINT_CHEST: " + hint,
						PayloadJSON: string(p), PheromoneBase: 10.0, HalfLifeSec: 14400, CreatorBee: "queen", CreatedAt: now,
					})
					log.Printf("[queen] hint chest opened for %s", c.ID)
					dec = StageDecision{Action: ActionSwarm, Tier: "code", Note: "post-hint resumed"}
				}
			} else {
				_ = q.board.SetStatus(ctx, c.ID, board.StatusParked)
				_ = q.board.IncrementParkCount(ctx, c.ID)
				if q.releaser != nil {
					// Give active operators a brief gentle wind-down when supported
					// (without stalling the tick long) before tearing down.
					q.spawner.CancelChallenge(c.ID)
				} else if wd, ok := q.spawner.(interface{ WindDownChallenge(string) }); ok {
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
		if q.gate != nil && (dec.Action != ActionScout || q.startsTargets) {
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
		if target := statusFor(dec.Action); c.Status != target {
			_ = q.board.SetStatus(ctx, c.ID, target)
			c.Status = target
		}
		if c.FirstStartedAt == 0 {
			_, _ = q.board.DB().ExecContext(ctx, `UPDATE challenges SET first_started_at = ? WHERE id = ? AND first_started_at = 0`, now.Unix(), c.ID)
			// Multi-flag chains get a compact +8m initial Pass-1 window while
			// untried challenges are queuing (preventing >1h Pass-1 slot locks),
			// or +18m when all challenges have already been started.
			if q.flagCountOf(c.ID) > 1 && c.BudgetBonusSec == 0 {
				multiInitBonus := 18 * time.Minute
				if hasUntouchedPending {
					multiInitBonus = 8 * time.Minute
				}
				_ = q.board.AddBudgetBonus(ctx, c.ID, int64(multiInitBonus.Seconds()))
				c.BudgetBonusSec += int64(multiInitBonus.Seconds())
			}
		}
		if quotas != nil {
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
		dec.Plan = q.planFor(ctx, c, dec, elapsed, now, easyQueueEmpty, room)
		if rem := ChallengeBudget(q.cfg.ChallengeBudget) + time.Duration(c.BudgetBonusSec)*time.Second - elapsed; rem > 0 {
			dec.Remaining = rem
		}
		if err := q.spawner.SpawnForStage(ctx, c, dec); err == nil && (dec.Action == ActionSwarm || dec.Action == ActionDualHetero) {
			if q.spawner.RunningBees(c.ID) > 0 {
				q.noteRound(c.ID)
			}
		}
	}
	return nil
}

// GiveBudget adds to the active time of a challenge the share of a challenge
// budget that a parked challenge is given when it is taken out of the park,
// as the endgame does and as the management page may ask. It is the one place
// that says how much that is, and it answers how much it gave. A bonus the
// board could not write is not reported: the challenge is read again on the
// next tick, with whatever the board holds.
func (q *Queen) GiveBudget(ctx context.Context, challengeID string) time.Duration {
	bonus := EndgameTime(q.cfg.ChallengeBudget)
	_ = q.board.AddBudgetBonus(ctx, challengeID, int64(bonus.Seconds()))
	return bonus
}

// giveBudgetFor grants longer sticky slices to multi-flag challenges so bees
// have uninterrupted time to establish footholds and pivot without wiping
// webshells/tunnels every 8 minutes.
func (q *Queen) dynamicPoolActive() bool {
	return q.cfg.MaxTotalOperators > 0 || q.cfg.MaxOperatorsPerChallenge > 0
}

// HasUntouchedPending reports whether at least one allowed, non-capped,
// unsolved challenge has never been started yet (Phase 1 fast-sweep).
func (q *Queen) HasUntouchedPending() bool {
	q.mu.Lock()
	ticked := q.tickedOnce
	pending := q.hasUntouchedPending
	q.mu.Unlock()
	if ticked || q.board == nil {
		return pending
	}
	return q.scanHasUntouchedPending(context.Background())
}

func (q *Queen) scanHasUntouchedPending(ctx context.Context) bool {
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
func (q *Queen) isPhase2T0(ctx context.Context, challengeID string) bool {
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
func (q *Queen) MultiFlagBonus(ctx context.Context, ch board.Challenge) time.Duration {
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

func (q *Queen) giveBudgetFor(ctx context.Context, c board.Challenge) time.Duration {
	budget := ChallengeBudget(q.cfg.ChallengeBudget)
	bonus := EndgameTime(budget)
	untouchedWaiting := q.HasUntouchedPending()
	if q.stickyNoContender && !untouchedWaiting && budget >= 10*time.Minute {
		// Phase 2 (all challenges tried at least once): unlock 60m continuous
		// deep windows for T0 targets (multi-flag / proven primitive) and 45m
		// for standard T1 targets, enabling 1h+ uninterrupted solving.
		if q.isPhase2T0(ctx, c.ID) || q.flagCountOf(c.ID) > 1 {
			if deep := 60 * time.Minute; deep > bonus {
				bonus = deep
			}
		} else if deep := 45 * time.Minute; deep > bonus {
			bonus = deep
		}
	} else if q.flagCountOf(c.ID) > 1 {
		if budget >= 10*time.Minute {
			if sticky := 40 * time.Minute; sticky > bonus {
				bonus = sticky
			}
		} else {
			bonus *= 2
		}
	} else if budget >= 10*time.Minute && q.stickyNoContender {
		if sticky := 25 * time.Minute; sticky > bonus {
			bonus = sticky
		}
	}
	// Ensure unfreezing always yields a full fresh `bonus` of headroom even if
	// ActiveElapsedSec slightly exceeded the previous slice deadline.
	parkAfter := budget + time.Duration(c.BudgetBonusSec)*time.Second
	elapsed := time.Duration(c.ActiveElapsedSec) * time.Second
	grant := bonus
	if elapsed > parkAfter {
		grant += elapsed - parkAfter
	}
	_ = q.board.AddBudgetBonus(ctx, c.ID, int64(grant.Seconds()))
	return grant
}

func (q *Queen) remainingPoints(c board.Challenge) float64 {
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
// bees recorded that the target appears broken/unsolvable (e.g. pass branch
// always returns uncaught HTTP 500 or compiler-stripped stub).
func (q *Queen) isDeprioritized(ctx context.Context, c board.Challenge) bool {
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
	bees := map[string]struct{}{}
	if facts, err := q.board.ListRecentFacts(ctx, c.ID, 100); err == nil {
		for _, f := range facts {
			if f.CreatorBee != "" && hasMarker(f.Title+" "+f.Summary) {
				bees[f.CreatorBee] = struct{}{}
			}
		}
	}
	if deads, err := q.board.ListDeadEnds(ctx, c.ID); err == nil {
		for _, d := range deads {
			if hasMarker(d.Fingerprint + " " + d.Reason) {
				for _, part := range strings.Split(d.CreatorBee, ",") {
					if p := strings.TrimSpace(part); p != "" {
						bees[p] = struct{}{}
					}
				}
			}
		}
	}
	return len(bees) >= 2
}

// BlitzBeesPerChallenge is how many blitz bees run on one challenge before the
// queen stops sending them. The blitz bee always leaves with the same mission
// and takes nothing along of what was found before it, so a third one does
// what the first two did: in the second real run three ran, one after the
// other, for 56 turns each.
const BlitzBeesPerChallenge = 2

// blitzBeesRun is how many blitz bees have run on a challenge, those still at
// work among them. The board is asked and not the spawner: a bee that ended is
// what counts, and the spawner knows only those at work.
func (q *Queen) blitzBeesRun(ctx context.Context, challengeID string) int {
	runs, err := q.board.BeeRunsOf(ctx, challengeID)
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

// decideStage is the ladder of this queen: the stages are laid out on the
// challenge budget the configuration named.
func (q *Queen) decideStage(c board.Challenge, elapsed time.Duration, easyQueueEmpty bool, reasonShare float64) StageDecision {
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

// planFor is the division of labour of a swarm stage. The ladder has said when
// to escalate and how much to spend; the plan says which roles go and what
// each is sent at.
//
// A plan is made when the challenge enters the stage, and again after
// PlanMinInterval while the stage lasts, so a challenge that is stuck gets a
// different division instead of the same bees over and over. Scout, blitz and
// park are one bee or none, and carry no plan.
//
// The model is asked first; a failed call or an unusable answer falls back on
// the rules, and the plan then says so. A plan is stored with its lines and
// told to the room of the challenge, so the bees read what was decided for
// them.
func (q *Queen) planFor(ctx context.Context, c board.Challenge, dec StageDecision, elapsed time.Duration, now time.Time, easyQueueEmpty bool, room chaired) *PlanWithRoles {
	if dec.Action != ActionSwarm && dec.Action != ActionDualHetero {
		return nil
	}
	q.mu.Lock()
	last := q.plannedAt[c.ID]
	q.mu.Unlock()
	running := q.spawner.RunningBees(c.ID)
	// A finding that changes the direction makes the queen decide again, even
	// while bees are at work: when a line of the plan in force rests on a
	// conclusion another bee refuted, sending bees on as before would build on
	// nothing. The bees at work are left to finish; none is sent at the line
	// again.
	undermined, err := q.board.UnderminedLines(ctx, c.ID)
	if err != nil {
		log.Printf("[queen] the plan in force for %s could not be read for lines that rest on nothing: %v", c.ID, err)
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
					log.Printf("[queen] gracefully soft-stopped %d active operator(s) on undermined signals for %s", stopped, c.ID)
				}
			}
		}
	}
	// Throttle undermined replans by PlanMinInterval so a disputed conclusion
	// cannot trigger back-to-back 8s replans and launch overlapping waves.
	underminedDue := len(undermined) > 0 && (last.IsZero() || now.Sub(last) >= PlanMinInterval)
	refilling := false
	if !underminedDue && !runningDue(last, now, running) {
		if !refillDue(last, now, running, dec.MaxOperators) {
			return nil
		}
		refilling = true
	}
	req := q.planRequestWith(ctx, c, dec, elapsed, room, underminedDue)
	// Periodically refresh the living-state digest every ~20 new facts so both
	// Commander and newly launched specialists share a compact global memory.
	if mp, ok := q.planner.(*ModelPlanner); ok && q.board != nil {
		if totalFacts, ferr := q.board.CountFacts(ctx, c.ID); ferr == nil && totalFacts >= 18 {
			sd, _ := q.board.GetStateDigest(ctx, c.ID)
			if int(totalFacts)-sd.FactCount >= 20 {
				if digest, serr := mp.SynthesizeState(ctx, req); serr == nil && digest != "" {
					if saveErr := q.board.SaveStateDigest(ctx, c.ID, digest, int(totalFacts)); saveErr == nil {
						req.StateDigest = digest
						log.Printf("[commander] synthesized living state for %s at %d facts (%d chars)", c.ID, totalFacts, len([]rune(digest)))
					}
				}
			}
		}
	}
	if refilling && dec.MaxOperators > running {
		// Request only the open incremental slots so already-running operators
		// continue uninterrupted and lane leases skip any duplicate (lane, scope).
		req.MaxBees = dec.MaxOperators - running
		if req.MaxBees < 1 {
			req.MaxBees = 1
		}
	}
	planStart := time.Now()
	var plan *PlanWithRoles
	if q.planner != nil {
		p, err := q.planner.Plan(ctx, req)
		if err != nil {
			log.Printf("[queen] plan for %s by rule: %v", c.ID, err)
			plan = RulePlanWith(req, err.Error(), q.autonomy)
		} else {
			plan = p
		}
	} else {
		plan = RulePlanWith(req, "no planner is set", q.autonomy)
	}
	planDur := time.Since(planStart)
	// The challenge has had its meeting when a plan came out of it. A plan
	// made by rule, because the model answered nothing usable, leaves the
	// meeting to be held with the next plan.
	if req.Council && plan.Plan.Source != PlanSourceRule {
		q.mu.Lock()
		q.met[c.ID] = true
		q.mu.Unlock()
	}
	// A plan made by rule, and one made by a model that left a request out,
	// sends a bee for a request when the challenge has room for one. A plan
	// that already names the asked role answers the request as it stands.
	plan = withRequestedBees(plan, req)
	if q.verification {
		plan = withVerification(plan, req)
	}
	if q.adaptiveDifficulty {
		plan.Plan.Rationale += fmt.Sprintf(" At most %d bees in a plan, by the difficulty of the challenge (%s).", req.MaxBees, c.Difficulty)
	}
	if err := q.board.SavePlan(ctx, plan.Plan, plan.Roles); err != nil {
		log.Printf("[queen] plan for %s was not stored: %v", c.ID, err)
	}
	q.mu.Lock()
	q.plannedAt[c.ID] = now.Add(planDur)
	q.mu.Unlock()
	q.tellRoom(ctx, c, dec, plan)
	log.Printf("[queen] plan for %s (%s, %s tier) by %s: %s", c.ID, dec.Action, dec.Tier, plan.Plan.Source, strings.Join(plan.Plan.Division, "; "))
	if req.Council {
		log.Printf("[queen] the meeting before the plan of %s heard %d proposals", c.ID, plannerProposals(q.planner))
	}
	q.answerRequests(ctx, c, plan, req)
	return plan
}

// answerRequests answers in the room the requests of bees for another bee:
// for each, whether a bee of the asked role is sent with this plan. A reply
// from the queen marks the request answered, so it is not put to the queen
// again; the bee that asked reads it before its next step, if it is still at
// work.
func (q *Queen) answerRequests(ctx context.Context, c board.Challenge, plan *PlanWithRoles, req PlanRequest) {
	for _, ask := range req.Requests {
		role := requestedRole(ask, req)
		sent := false
		for _, line := range plan.Roles {
			if line.Role == role && line.Count > 0 {
				sent = true
			}
		}
		body := fmt.Sprintf("BEE REQUEST ANSWERED: a %s bee is sent with this plan.", role)
		if !sent {
			body = fmt.Sprintf("BEE REQUEST ANSWERED: no %s bee is sent with this plan. The plan holds the work the board calls for now; ask again when what you found still calls for that role.", role)
		}
		if _, _, err := q.board.PostMessage(ctx, board.ChatMessage{
			Channel: c.ID, AuthorBee: "queen", AuthorRole: "queen", Kind: board.MsgReply, Body: body, ReplyTo: ask.ID,
		}); err != nil && !errors.Is(err, board.ErrDuplicateMessage) {
			log.Printf("[queen] the request %s of %s was not answered: %v", ask.ID, c.ID, err)
			continue
		}
		// The answer is counted on the board as the answer to the bee's help
		// request: the request is no longer one nobody replied to.
		if err := q.board.NoteHelpReply(ctx, ask.ID); err != nil {
			log.Printf("[queen] the request %s of %s was answered but not marked so: %v", ask.ID, c.ID, err)
		}
	}
}

// runningDue reports whether a challenge is due for a plan: when it has none
// yet, or when the last one is PlanMinInterval old and no bee is running.
// A plan is never rewritten under bees that are working on the one before.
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
	if last.IsZero() || target < 4 {
		return false
	}
	return running < target/2 && now.Sub(last) >= 240*time.Second
}

func isBinaryLikeChallenge(c board.Challenge) bool {
	low := strings.ToLower(c.Title + " " + c.Description)
	for _, kw := range []string{"嵌入式", "固件", "逆向", "二进制", "elf", "firmware", "reverse engineering", "binary", "decompile", "disassembl"} {
		if strings.Contains(low, kw) {
			return true
		}
	}
	return false
}

func isIntranetLikeChallenge(c board.Challenge, flagProgress func(string) (int, int)) bool {
	if flagProgress != nil {
		if _, total := flagProgress(c.ID); total > 1 {
			return true
		}
	}
	low := strings.ToLower(c.Title + " " + c.Description)
	for _, kw := range []string{"全链路", "内网", "横向", "apt", "intranet", "lateral", "pivoting", "multi-host"} {
		if strings.Contains(low, kw) {
			return true
		}
	}
	return false
}

// planRequest gathers what the queen knows about a challenge for the planner.
// room is what the queen found in the room of the challenge on this tick,
// before it answered anything: the planner is told of a request the queen
// answered in the room as of one nobody answered, because the answer says
// that the request goes into the plan.
func (q *Queen) planRequest(ctx context.Context, c board.Challenge, dec StageDecision, elapsed time.Duration, room chaired) PlanRequest {
	return q.planRequestWith(ctx, c, dec, elapsed, room, false)
}

func (q *Queen) planRequestWith(ctx context.Context, c board.Challenge, dec StageDecision, elapsed time.Duration, room chaired, underminedDue bool) PlanRequest {
	req := PlanRequest{
		Challenge: c, Action: dec.Action, Tier: dec.Tier, Elapsed: elapsed,
		MaxBees:       q.beesFor(c),
		ConfirmedDead: q.board.ConfirmedDeadEnds(ctx, c.ID),
	}
	if dec.MaxOperators > 0 {
		req.MaxBees = dec.MaxOperators
	}
	if req.MaxBees <= 0 {
		req.MaxBees = 3
	}
	if q.requestBees {
		req.Requests, _ = q.board.OpenBeeRequests(ctx, c.ID)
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
	if q.flagProgressFn != nil {
		req.FlagTaken, req.FlagTotal = q.flagProgressFn(c.ID)
	} else {
		req.FlagTaken = q.flagCountOf(c.ID)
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
	if q.verification {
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
	// How each fact stands with the swarm, and the conclusions that were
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
	req.Bees, _ = q.board.BeeRunsOf(ctx, c.ID)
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

// plannerProposals is how many proposals the planner heard at its last
// meeting.
func plannerProposals(p Planner) int {
	m, ok := p.(*ModelPlanner)
	if !ok {
		return 0
	}
	return len(m.proposals)
}

// tellRoom writes the plan into the discussion room of the challenge. The
// room refuses the same line twice, so a plan that repeats the one before
// leaves no second line; the plan itself is stored either way.
func (q *Queen) tellRoom(ctx context.Context, c board.Challenge, dec StageDecision, plan *PlanWithRoles) {
	if len(plan.Roles) == 0 {
		return
	}
	if plan.Plan.Source == PlanSourceCouncil {
		if mp, ok := q.planner.(*ModelPlanner); ok {
			if summary := mp.ProposalsSummary(); summary != "" {
				_, _, _ = q.board.PostMessage(ctx, board.ChatMessage{
					Channel: c.ID, AuthorBee: "queen", AuthorRole: "queen", Kind: board.MsgSystem, Body: summary,
				})
			}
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
		Channel: c.ID, AuthorBee: "queen", AuthorRole: "queen", Kind: board.MsgPlan, Body: sb.String(),
	}); err != nil {
		log.Printf("[queen] plan for %s was not told to the room: %v", c.ID, err)
	}
}

// SetRequestBees says whether bees may ask the queen for another bee.
func (q *Queen) SetRequestBees(on bool) { q.requestBees = on }
