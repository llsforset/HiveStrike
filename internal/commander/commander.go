package commander

import (
	"context"
	"log"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/llsforset/blacklance/internal/arena"
	"github.com/llsforset/blacklance/internal/board"
)

type OperatorSpawner interface {
	SpawnForStage(ctx context.Context, ch board.Challenge, dec StageDecision) error
	CancelChallenge(challengeID string)
	ActiveSolveChallenges() int
	ActiveScoutCount() int
	RunningOperators(challengeID string) int
}

type CommanderConfig struct {
	MaxConcurrentChallenges  int
	MaxTotalOperators        int
	MinOperatorsPerChallenge int
	MaxOperatorsPerChallenge int
	ReasonBudgetRatio        float64
	ChallengeBudget          time.Duration
	CouncilPolicy            CouncilPolicy
	CouncilProfiles          []string
}

type Commander struct {
	board      *board.Board
	arena      arena.Client
	spawner    OperatorSpawner
	completer  Completer
	cfg        CommanderConfig
	takesFlags bool
	startsTgts bool

	mu                 sync.Mutex
	allowlist          map[string]bool
	globalHold         bool
	held               map[string]string
	capped             map[string]bool
	flagCounts         map[string]int
	flagProgressFn     func(string) (int, int)
	healthProbe        func() bool
	gate               func(ctx context.Context, challengeID string) error
	releaser           func(ctx context.Context, challengeID string) error
	hintGate           func(ctx context.Context, ch board.Challenge, elapsed time.Duration) error
	resetter           func(ctx context.Context, challengeID string) error
	canReset           func(challengeID string) bool
	healthCheck        func(ctx context.Context, endpoints []string) bool
	latencyProbe       func(ctx context.Context, endpoints []string) (bool, time.Duration)
	targetHealth       map[string]*targetHealthState
	lastTick           time.Time
	milestoneExtUsed   map[string]int
	councilRanAt       map[string]time.Time
	councilInFlight    map[string]bool
	lastResetAt        map[string]time.Time
	lastProgressAt     map[string]time.Time
	pendingFlagRetryFn func(ctx context.Context) error
	peerGrace          time.Duration
	councilPolicy      CouncilPolicy
	councilProfiles    []string
	councilProfileFn   func() []string
}

func New(b *board.Board, arenaClient arena.Client, spawner OperatorSpawner, cfg CommanderConfig) *Commander {
	if cfg.MaxConcurrentChallenges <= 0 {
		cfg.MaxConcurrentChallenges = 3
	}
	if cfg.MaxTotalOperators <= 0 {
		cfg.MaxTotalOperators = DefaultMaxTotalOperators
	}
	if cfg.MaxOperatorsPerChallenge <= 0 {
		cfg.MaxOperatorsPerChallenge = MultiHostOperatorCap
	}
	if cfg.ReasonBudgetRatio <= 0 {
		cfg.ReasonBudgetRatio = 0.35
	}
	if cfg.CouncilPolicy == "" {
		cfg.CouncilPolicy = CouncilAuto
	}
	return &Commander{
		board:            b,
		arena:            arenaClient,
		spawner:          spawner,
		cfg:              cfg,
		takesFlags:       true,
		held:             make(map[string]string),
		capped:           make(map[string]bool),
		flagCounts:       make(map[string]int),
		targetHealth:     make(map[string]*targetHealthState),
		milestoneExtUsed: make(map[string]int),
		councilRanAt:     make(map[string]time.Time),
		councilInFlight:  make(map[string]bool),
		lastResetAt:      make(map[string]time.Time),
		lastProgressAt:   make(map[string]time.Time),
		councilPolicy:    cfg.CouncilPolicy,
		councilProfiles:  cfg.CouncilProfiles,
	}
}

func (q *Commander) SetCompleter(c Completer, profiles []string) {
	q.mu.Lock()
	q.completer = c
	if len(profiles) > 0 {
		q.councilProfiles = profiles
	}
	q.mu.Unlock()
}

func (q *Commander) SetCouncilPolicy(p CouncilPolicy, profileFn ...func() []string) {
	q.mu.Lock()
	q.councilPolicy = p
	if len(profileFn) > 0 && profileFn[0] != nil {
		q.councilProfileFn = profileFn[0]
	}
	q.mu.Unlock()
}

func (q *Commander) SetHealthProbe(fn func() bool) {
	q.mu.Lock()
	q.healthProbe = fn
	q.mu.Unlock()
}

func (q *Commander) MultiFlagBonus(flagTotal int) time.Duration { return MultiFlagBonus(flagTotal) }

func (q *Commander) SetTakesFlags(v bool)         { q.mu.Lock(); q.takesFlags = v; q.mu.Unlock() }
func (q *Commander) SetStartsTargets(v bool)      { q.mu.Lock(); q.startsTgts = v; q.mu.Unlock() }
func (q *Commander) SetPeerGrace(d time.Duration) { q.mu.Lock(); q.peerGrace = d; q.mu.Unlock() }
func (q *Commander) SetSpawnGate(fn func(ctx context.Context, id string) error) {
	q.mu.Lock()
	q.gate = fn
	q.mu.Unlock()
}
func (q *Commander) SetReleaser(fn func(ctx context.Context, id string) error) {
	q.mu.Lock()
	q.releaser = fn
	q.mu.Unlock()
}
func (q *Commander) SetHintGate(fn func(ctx context.Context, ch board.Challenge, elapsed time.Duration) error) {
	q.mu.Lock()
	q.hintGate = fn
	q.mu.Unlock()
}
func (q *Commander) SetResetter(fn func(ctx context.Context, id string) error) {
	q.mu.Lock()
	q.resetter = fn
	q.mu.Unlock()
}
func (q *Commander) SetCanReset(fn func(id string) bool) {
	q.mu.Lock()
	q.canReset = fn
	q.mu.Unlock()
}
func (q *Commander) SetTargetHealthCheck(fn func(ctx context.Context, endpoints []string) bool) {
	q.mu.Lock()
	q.healthCheck = fn
	q.mu.Unlock()
}
func (q *Commander) SetFlagProgress(fn func(string) (int, int)) {
	q.mu.Lock()
	q.flagProgressFn = fn
	q.mu.Unlock()
}
func (q *Commander) SetFlagCount(id string, total int) {
	q.mu.Lock()
	q.flagCounts[id] = total
	q.mu.Unlock()
}
func (q *Commander) BindFlagRetry(fn func(ctx context.Context) error) {
	q.mu.Lock()
	q.pendingFlagRetryFn = fn
	q.mu.Unlock()
}

func (q *Commander) SetAllowlist(ids []string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(ids) == 0 {
		q.allowlist = nil
		return
	}
	m := make(map[string]bool, len(ids))
	for _, id := range ids {
		if s := strings.TrimSpace(id); s != "" {
			m[s] = true
		}
	}
	q.allowlist = m
}

func (q *Commander) Allowlist() []string {
	q.mu.Lock()
	defer q.mu.Unlock()
	out := make([]string, 0, len(q.allowlist))
	for id := range q.allowlist {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

func (q *Commander) Hold() {
	q.mu.Lock()
	q.globalHold = true
	q.mu.Unlock()
}

func (q *Commander) Release() {
	q.mu.Lock()
	q.globalHold = false
	q.mu.Unlock()
}

func (q *Commander) Paused() bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.globalHold
}

func (q *Commander) WhyHeld() string {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.globalHold {
		return "paused"
	}
	return ""
}

func (q *Commander) ChallengePaused(challengeID string) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	_, ok := q.held[challengeID]
	return ok
}

func (q *Commander) SetCapped(challengeID string, capped bool) {
	q.mu.Lock()
	if capped {
		q.capped[challengeID] = true
	} else {
		delete(q.capped, challengeID)
	}
	q.mu.Unlock()
	if capped && q.spawner != nil {
		q.spawner.CancelChallenge(challengeID)
	}
}

func (q *Commander) GiveBudget(ctx context.Context, challengeID string) error {
	extra := 15 * time.Minute
	if q.board == nil {
		return nil
	}
	if err := q.board.AddBudgetBonus(ctx, challengeID, int64(extra.Seconds())); err != nil {
		return err
	}
	if ch, err := q.board.GetChallenge(ctx, challengeID); err == nil && ch.Status == board.StatusParked {
		_ = q.board.SetStatus(ctx, challengeID, board.StatusSquad)
	}
	return nil
}

func (q *Commander) NotifyHintReceived(challengeID string) {
	if q.board != nil {
		ctx := context.Background()
		_ = q.board.SetStalledActive(ctx, challengeID, 0)
		_ = q.board.AddBudgetBonus(ctx, challengeID, int64((15 * time.Minute).Seconds()))
	}
}

func (q *Commander) flagCountOf(id string) int {
	q.mu.Lock()
	fn := q.flagProgressFn
	n := q.flagCounts[id]
	q.mu.Unlock()
	if fn != nil {
		if _, tot := fn(id); tot > 0 {
			return tot
		}
	}
	if n <= 0 {
		return 1
	}
	return n
}

func (q *Commander) syncArena(ctx context.Context) {
	if q.arena == nil || q.board == nil {
		return
	}
	list, err := q.arena.ListChallenges(ctx)
	if err != nil {
		return
	}
	for _, ac := range list {
		if ac.TaskKind == "" {
			if !q.takesFlags {
				ac.TaskKind = board.TaskPentest
			} else {
				ac.TaskKind = board.TaskCTF
			}
		}
		_ = q.board.UpsertChallenge(ctx, ac)
	}
}

// Tick executes one outer-shell scheduling cycle:
//  1. Sync challenges from arena
//  2. Account active slice time + L2 breakthrough leases (+8m, max 3)
//  3. Handle target health resets, smart hints, and 2-seat dialectic Council on stall
//  4. Order challenges (untried easy->medium->hard, then parked easy->medium->hard)
//  5. Enforce platform challenge slot limit (3) & global operator pool (15)
//  6. Compute elastic per-challenge quota (1 -> 3 single-host / 5 multi-host)
//     strictly from unclaimed orthogonal Intel signals and spawn unified Operators!
func (q *Commander) Tick(ctx context.Context) error {
	now := time.Now()
	q.syncArena(ctx)

	q.mu.Lock()
	var deltaSec int64
	if !q.lastTick.IsZero() {
		if d := now.Sub(q.lastTick); d > 0 && d < 5*time.Minute {
			deltaSec = int64(d.Seconds())
		}
	}
	q.lastTick = now
	retryFn := q.pendingFlagRetryFn
	allow := q.allowlist
	hp := q.healthProbe
	globallyPaused := q.globalHold
	q.mu.Unlock()

	if retryFn != nil {
		_ = retryFn(ctx)
	}
	if globallyPaused || (hp != nil && !hp()) {
		return nil
	}
	all, err := q.board.ListChallenges(ctx)
	if err != nil {
		return err
	}

	// Filter allowlist & compute global running operator count.
	var challenges []board.Challenge
	totalRunning := 0
	waitingPeers := false
	easyQueueEmpty := true
	for _, c := range all {
		if allow != nil && !allow[c.ID] {
			continue
		}
		challenges = append(challenges, c)
		r := q.spawner.RunningOperators(c.ID)
		totalRunning += r
		if c.Status != board.StatusSolved && !q.ChallengePaused(c.ID) && !q.isCapped(c.ID) {
			if r == 0 && (c.Status == board.StatusPending || c.Status == board.StatusParked) {
				waitingPeers = true
			}
			if c.Difficulty == board.DiffEasy {
				easyQueueEmpty = false
			}
		}
	}

	reasonShare, _ := q.board.TierTokenShare(ctx, "reason")

	// Deterministic priority order: active first, then untried (easy->med->hard),
	// then parked re-entry (easy->med->hard).
	diffRank := func(d board.Difficulty) int {
		switch d {
		case board.DiffEasy:
			return 0
		case board.DiffMedium:
			return 1
		case board.DiffHard:
			return 2
		default:
			return 1
		}
	}
	sort.SliceStable(challenges, func(i, j int) bool {
		ri := q.spawner.RunningOperators(challenges[i].ID) > 0
		rj := q.spawner.RunningOperators(challenges[j].ID) > 0
		if ri != rj {
			return ri
		}
		pi := challenges[i].ParkCount
		pj := challenges[j].ParkCount
		if pi != pj {
			return pi < pj
		}
		di, dj := diffRank(challenges[i].Difficulty), diffRank(challenges[j].Difficulty)
		if di != dj {
			return di < dj
		}
		return challenges[i].ID < challenges[j].ID
	})

	activeChals := 0
	for _, c := range challenges {
		if c.Status == board.StatusSquad || q.spawner.RunningOperators(c.ID) > 0 {
			activeChals++
		}
	}

	globalFree := max(0, q.cfg.MaxTotalOperators-totalRunning)

	for i := range challenges {
		c := challenges[i]
		if c.Status == board.StatusSolved || q.ChallengePaused(c.ID) || q.isCapped(c.ID) {
			continue
		}
		running := q.spawner.RunningOperators(c.ID)

		// Active clock + L2 breakthrough lease (+8m, max 3) + stall counter.
		if running > 0 && deltaSec > 0 {
			_ = q.board.AddActiveElapsed(ctx, c.ID, deltaSec)
			c.ActiveElapsedSec += deltaSec
			c.StalledActiveSec += deltaSec
			advanced, _, _, _ := q.board.SyncMilestoneProgress(ctx, c.ID)
			if advanced {
				c.StalledActiveSec = 0
				q.mu.Lock()
				used := q.milestoneExtUsed[c.ID]
				if used < MaxMilestoneLeases {
					q.milestoneExtUsed[c.ID] = used + 1
					q.mu.Unlock()
					_ = q.board.AddBudgetBonus(ctx, c.ID, int64(MilestoneLeaseStep.Seconds()))
					c.BudgetBonusSec += int64(MilestoneLeaseStep.Seconds())
					log.Printf("[commander] L2 milestone lease #%d/%d on %s (+%s)", used+1, MaxMilestoneLeases, c.ID, MilestoneLeaseStep)
				} else {
					q.mu.Unlock()
				}
			}
		}

		// Target health probe & auto-reset when container stalls >=2m.
		if running > 0 && q.scheduleTargetHealthProbe(ctx, c, now) {
			q.tryResetTarget(ctx, c, now)
		}

		// Smart hint check on stalled CTF targets.
		elapsed := time.Duration(c.ActiveElapsedSec) * time.Second
		if c.TaskKind == board.TaskCTF && !c.HintUnlocked && c.HintCost > 0 && running > 0 {
			q.mu.Lock()
			hg := q.hintGate
			q.mu.Unlock()
			if hg != nil && ShouldUnlockHintOn(c, elapsed, easyQueueEmpty, 0.45, 0, q.cfg.ChallengeBudget) {
				if err := hg(ctx, c, elapsed); err == nil {
					_ = q.board.MarkHintUnlocked(ctx, c.ID)
					q.NotifyHintReceived(c.ID)
					c.HintUnlocked = true
				}
			}
		}

		// Decide stage: ActionWork or ActionPark (no Scout/Blitz!).
		dec := DecideStageOn(c, elapsed, easyQueueEmpty, reasonShare, q.cfg.ReasonBudgetRatio, q.cfg.ChallengeBudget)

		// If no other challenges are waiting, do not needlessly park an active challenge.
		if dec.Action == ActionPark && !waitingPeers {
			_ = q.board.AddBudgetBonus(ctx, c.ID, int64((15 * time.Minute).Seconds()))
			dec.Action = ActionWork
			dec.Remaining = 15 * time.Minute
		}

		if dec.Action == ActionPark {
			q.parkChallenge(ctx, c)
			activeChals = max(0, activeChals-1)
			globalFree += running
			continue
		}

		// Enforce concurrent challenge slot limit before activating an idle challenge.
		pol := PolicyFor(c.EffectiveTaskKind(!q.takesFlags), q.cfg.MaxConcurrentChallenges)
		if c.Status != board.StatusSquad && running == 0 {
			if activeChals >= pol.MaxChallenges {
				continue
			}
		}

		// Start container via spawn gate if required.
		q.mu.Lock()
		gate := q.gate
		q.mu.Unlock()
		if gate != nil && (c.Status != board.StatusSquad || len(c.TargetEndpoints) == 0) {
			if err := gate(ctx, c.ID); err != nil {
				continue
			}
			if fresh, err := q.board.GetChallenge(ctx, c.ID); err == nil {
				c = *fresh
			}
			if c.Status == board.StatusSolved || c.Status == board.StatusParked {
				continue
			}
		}
		if q.startsTgts && len(c.TargetEndpoints) == 0 {
			continue
		}

		if c.Status != board.StatusSquad {
			_ = q.board.SetStatus(ctx, c.ID, board.StatusSquad)
			c.Status = board.StatusSquad
			activeChals++
			// Grant multi-flag bonus on first activation.
			if c.ParkCount == 0 && c.BudgetBonusSec == 0 {
				if bonus := MultiFlagBonus(q.flagCountOf(c.ID)); bonus > 0 {
					_ = q.board.AddBudgetBonus(ctx, c.ID, int64(bonus.Seconds()))
					c.BudgetBonusSec += int64(bonus.Seconds())
				}
			}
		}

		// 2-seat dialectic Council: ONLY runs on stall (>=12m) or cross-slice retry (auto mode).
		q.maybeTriggerCouncil(ctx, c, now)

		// Compute elastic self-claim concurrency strictly from unclaimed orthogonal Intel!
		targetQuota := ComputeElasticQuota(ctx, q.board, c, running, globalFree, q.cfg, q.flagCountOf(c.ID), q.targetWorkerCap(c.ID), now)
		if targetQuota <= running {
			continue
		}
		dec.MaxOperators = targetQuota
		if err := q.spawner.SpawnForStage(ctx, c, dec); err == nil {
			after := q.spawner.RunningOperators(c.ID)
			if added := after - running; added > 0 {
				globalFree = max(0, globalFree-added)
			}
		}
	}
	return nil
}

func (q *Commander) parkChallenge(ctx context.Context, c board.Challenge) {
	log.Printf("[commander] parking %s after slice exhaustion (elapsed=%ds)", c.ID, c.ActiveElapsedSec)
	q.spawner.CancelChallenge(c.ID)
	q.resetTargetHealthState(c.ID)
	_ = q.board.IncrementParkCount(ctx, c.ID)
	_ = q.board.SetStatus(ctx, c.ID, board.StatusParked)
	// Grant next visit a fresh 25m slice window.
	_ = q.board.AddBudgetBonus(ctx, c.ID, int64(ChallengeBudget(q.cfg.ChallengeBudget).Seconds()))
	q.mu.Lock()
	q.milestoneExtUsed[c.ID] = 0
	rel := q.releaser
	q.mu.Unlock()
	if rel != nil {
		_ = rel(ctx, c.ID)
	}
}

func (q *Commander) tryResetTarget(ctx context.Context, c board.Challenge, now time.Time) {
	q.mu.Lock()
	resetter := q.resetter
	canReset := q.canReset
	last := q.lastResetAt[c.ID]
	q.mu.Unlock()
	if resetter == nil || (canReset != nil && !canReset(c.ID)) || (!last.IsZero() && now.Sub(last) < 5*time.Minute) {
		return
	}
	q.mu.Lock()
	q.lastResetAt[c.ID] = now
	q.mu.Unlock()
	q.spawner.CancelChallenge(c.ID)
	q.resetTargetHealthState(c.ID)
	if err := resetter(ctx, c.ID); err == nil {
		_ = q.board.IncrementResetCount(ctx, c.ID)
		_, _ = q.board.MarkTopologyStale(ctx, c.ID)
	}
}

func (q *Commander) maybeTriggerCouncil(ctx context.Context, c board.Challenge, now time.Time) {
	q.mu.Lock()
	pol := q.councilPolicy
	comp := q.completer
	profs := append([]string(nil), q.councilProfiles...)
	if len(profs) == 0 && q.councilProfileFn != nil {
		profs = q.councilProfileFn()
	}
	if pol == CouncilOff || comp == nil || q.councilInFlight[c.ID] {
		q.mu.Unlock()
		return
	}
	last := q.councilRanAt[c.ID]
	stalled := time.Duration(c.StalledActiveSec)*time.Second >= CouncilStallThreshold
	reentry := c.ParkCount > 0 && last.IsZero()
	shouldRun := (pol == CouncilFirst && last.IsZero()) || (pol == CouncilAuto && (stalled || reentry) && (last.IsZero() || now.Sub(last) >= 15*time.Minute))
	if !shouldRun {
		q.mu.Unlock()
		return
	}
	q.councilInFlight[c.ID] = true
	q.councilRanAt[c.ID] = now
	q.mu.Unlock()

	go func() {
		defer func() {
			q.mu.Lock()
			delete(q.councilInFlight, c.ID)
			q.mu.Unlock()
		}()
		RunDialecticCouncil(ctx, comp, q.board, c, profs)
	}()
}

func (q *Commander) isCapped(id string) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.capped[id]
}

func (q *Commander) HasUntouchedPending(ctx context.Context) bool {
	all, err := q.board.ListChallenges(ctx)
	if err != nil {
		return false
	}
	q.mu.Lock()
	allow := q.allowlist
	q.mu.Unlock()
	for _, c := range all {
		if allow != nil && !allow[c.ID] {
			continue
		}
		if c.Status == board.StatusPending && c.FirstStartedAt == 0 {
			return true
		}
	}
	return false
}
