package operators

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/llsforset/blacklance/internal/arsenal"
	"github.com/llsforset/blacklance/internal/board"
	"github.com/llsforset/blacklance/internal/commander"
	"github.com/llsforset/blacklance/internal/config"
	"github.com/llsforset/blacklance/internal/llm"
	"github.com/llsforset/blacklance/internal/mcp"
	"github.com/llsforset/blacklance/internal/observer"
	"github.com/llsforset/blacklance/internal/rtk"
	"github.com/llsforset/blacklance/internal/runtime"
	"github.com/llsforset/blacklance/internal/skills"
	"github.com/llsforset/blacklance/internal/validator"
)

const (
	ctfBaseMaxTurns           = 64
	ctfBreakthroughExtraTurns = 12
	ctfMaxBreakthroughExt     = 2
	ctfBreakthroughMinTurn    = 10
	ctfBreakthroughCooldown   = 6
	ctfBreakthroughExtraTime  = 4 * time.Minute
	pentestMaxCompactions     = 4
	defaultHistoryRoom        = 120000
	dedupCacheTTL             = 10 * time.Minute
)

type RunnerStats struct {
	Active              int            `json:"active"`
	Done                int            `json:"done"`
	Launched            map[string]int `json:"launched"`
	LaunchedByChallenge map[string]int `json:"launched_by_challenge"`
	Completed           map[string]int `json:"completed"`
	Solved              int            `json:"solved"`
	DedupHits           int64          `json:"dedup_hits"`
	ActiveOperators     int            `json:"active_operators"`
}

type SquadRunner struct {
	board      *board.Board
	router     *llm.Router
	filter     *rtk.Filter
	observer   *observer.Observer
	validator  *validator.Validator
	extraTools []runtime.Tool
	mcp        *mcp.Manager
	workRoot   string

	mu              sync.Mutex
	proxyURL        string
	socksURL        string
	maxOperators    int
	features        config.Features
	budgetScale     float64
	historyRoom     int
	autoSubmit      bool
	noFlags         bool
	startsTargets   bool
	targetRunningFn func(string) bool
	flagsOutFn      func(string) bool
	flagProgressFn  func(string) (int, int)
	multiFlagBonus  func(int) time.Duration
	arsenalCat      *arsenal.Catalog
	arsenalMatcher  func(string) string
	skillPaths      []string
	logf            func(string, ...any)

	seq             atomic.Int64
	dedupHits       atomic.Int64
	wg              sync.WaitGroup
	chalCtx         map[string]context.Context
	chalCancel      map[string]context.CancelFunc
	running         map[string]int
	sessions        map[string]map[string]*runtime.Session
	bg              map[string]*runtime.BackgroundRegistry
	finalized       map[string]bool
	probeCache      map[string]map[string]cachedProbe
	launched        map[string]int
	launchedByChal  map[string]int
	completed       map[string]int
	solvedCount     int
	autoSubmitted   int64
	manualSubmitted int64
}

type cachedProbe struct {
	operatorID string
	result     string
	at         time.Time
}

func NewSquadRunner(
	b *board.Board,
	router *llm.Router,
	filter *rtk.Filter,
	obs *observer.Observer,
	val *validator.Validator,
	extraTools []runtime.Tool,
	mcpMgr *mcp.Manager,
	workRoot, proxyURL, socksURL string,
	maxOperators int,
) *SquadRunner {
	if maxOperators <= 0 {
		maxOperators = 5
	}
	sr := &SquadRunner{
		board:        b,
		router:       router,
		filter:       filter,
		observer:     obs,
		validator:    val,
		extraTools:   extraTools,
		mcp:          mcpMgr,
		workRoot:     workRoot,
		proxyURL:     proxyURL,
		socksURL:     socksURL,
		maxOperators: maxOperators,
		features:     config.DefaultFeatures(),
		budgetScale:  1.0,
		historyRoom:  defaultHistoryRoom,
		autoSubmit:   true,
		logf:         log.Printf,
		chalCtx:      make(map[string]context.Context),
		chalCancel:   make(map[string]context.CancelFunc),
		running:      make(map[string]int),
		sessions:     make(map[string]map[string]*runtime.Session),
		bg:           make(map[string]*runtime.BackgroundRegistry),
		finalized:    make(map[string]bool),
		probeCache:   make(map[string]map[string]cachedProbe),
		launched:     make(map[string]int),
		launchedByChal: make(map[string]int),
		completed:    make(map[string]int),
	}
	if b != nil {
		sr.seq.Store(b.MaxOperatorRunSeq(context.Background()))
	}
	return sr
}

// Configuration setters called by internal/app.
func (sr *SquadRunner) SetFeatures(f config.Features)               { sr.mu.Lock(); sr.features = f; sr.mu.Unlock() }
func (sr *SquadRunner) SetMaxNotes(_ int)                           {}
func (sr *SquadRunner) SetSkillPaths(paths []string)                { sr.mu.Lock(); sr.skillPaths = append([]string(nil), paths...); sr.mu.Unlock() }
func (sr *SquadRunner) SetBudgetScale(s float64)                    { sr.mu.Lock(); sr.budgetScale = BudgetScale(s); sr.mu.Unlock() }
func (sr *SquadRunner) BudgetScale() float64                        { sr.mu.Lock(); defer sr.mu.Unlock(); return sr.budgetScale }
func (sr *SquadRunner) SetHistoryRoom(n int)                        { sr.mu.Lock(); if n > 0 { sr.historyRoom = n }; sr.mu.Unlock() }
func (sr *SquadRunner) HistoryRoom() int                            { sr.mu.Lock(); defer sr.mu.Unlock(); return sr.historyRoom }
func (sr *SquadRunner) SetAutoSubmit(v bool)                        { sr.mu.Lock(); sr.autoSubmit = v; sr.mu.Unlock() }
func (sr *SquadRunner) SetNoFlags(v bool)                           { sr.mu.Lock(); sr.noFlags = v; sr.mu.Unlock() }
func (sr *SquadRunner) SetStartsTargets(v bool)                     { sr.mu.Lock(); sr.startsTargets = v; sr.mu.Unlock() }
func (sr *SquadRunner) SetTargetRunning(fn func(string) bool)       { sr.mu.Lock(); sr.targetRunningFn = fn; sr.mu.Unlock() }
func (sr *SquadRunner) SetFlagsOutstanding(fn func(string) bool)    { sr.mu.Lock(); sr.flagsOutFn = fn; sr.mu.Unlock() }
func (sr *SquadRunner) SetFlagProgress(fn func(string) (int, int))  { sr.mu.Lock(); sr.flagProgressFn = fn; sr.mu.Unlock() }
func (sr *SquadRunner) SetMultiFlagBonus(fn func(int) time.Duration){ sr.mu.Lock(); sr.multiFlagBonus = fn; sr.mu.Unlock() }
func (sr *SquadRunner) SetArsenalCatalog(cat *arsenal.Catalog)      { sr.mu.Lock(); sr.arsenalCat = cat; sr.mu.Unlock() }
func (sr *SquadRunner) SetArsenalMatcher(fn func(string) string)    { sr.mu.Lock(); sr.arsenalMatcher = fn; sr.mu.Unlock() }
func (sr *SquadRunner) SetLogf(fn func(string, ...any)) {
	sr.mu.Lock()
	if fn != nil {
		sr.logf = fn
	}
	sr.mu.Unlock()
}
func (sr *SquadRunner) SetProxies(httpURL, socksURL string) {
	sr.mu.Lock()
	sr.proxyURL = httpURL
	sr.socksURL = socksURL
	sr.mu.Unlock()
}

func (sr *SquadRunner) DedupHits() int64 { return sr.dedupHits.Load() }

func (sr *SquadRunner) Features() config.Features {
	sr.mu.Lock()
	defer sr.mu.Unlock()
	return sr.features
}

func (sr *SquadRunner) CapturePath() bool {
	sr.mu.Lock()
	defer sr.mu.Unlock()
	return sr.autoSubmit && !sr.noFlags
}

func (sr *SquadRunner) RunningOperatorIDs() []string {
	sr.mu.Lock()
	defer sr.mu.Unlock()
	var ids []string
	for _, m := range sr.sessions {
		for id := range m {
			ids = append(ids, id)
		}
	}
	return ids
}

func (sr *SquadRunner) RunningOperators(challengeID string) int {
	sr.mu.Lock()
	defer sr.mu.Unlock()
	return sr.running[challengeID]
}

func (sr *SquadRunner) ActiveSolveChallenges() int {
	sr.mu.Lock()
	defer sr.mu.Unlock()
	n := 0
	for _, r := range sr.running {
		if r > 0 {
			n++
		}
	}
	return n
}

func (sr *SquadRunner) ActiveScoutCount() int { return 0 }

func (sr *SquadRunner) Stats() RunnerStats {
	sr.mu.Lock()
	defer sr.mu.Unlock()
	st := RunnerStats{
		Launched:            make(map[string]int, len(sr.launched)),
		LaunchedByChallenge: make(map[string]int, len(sr.launchedByChal)),
		Completed:           make(map[string]int, len(sr.completed)),
		Solved:              sr.solvedCount,
		DedupHits:           sr.dedupHits.Load(),
	}
	for k, v := range sr.launched {
		st.Launched[k] = v
	}
	for k, v := range sr.launchedByChal {
		st.LaunchedByChallenge[k] = v
	}
	for k, v := range sr.completed {
		st.Completed[k] = v
		st.Done += v
	}
	for _, r := range sr.running {
		st.ActiveOperators += r
		st.Active += r
	}
	return st
}

func (sr *SquadRunner) UnfinalizeChallenge(challengeID string) {
	sr.mu.Lock()
	delete(sr.finalized, challengeID)
	sr.mu.Unlock()
}

func (sr *SquadRunner) SteerChallenge(challengeID, msg string) int {
	sr.mu.Lock()
	var list []*runtime.Session
	for _, s := range sr.sessions[challengeID] {
		list = append(list, s)
	}
	sr.mu.Unlock()
	for _, s := range list {
		s.Steer(msg)
	}
	return len(list)
}

func (sr *SquadRunner) WindDownChallenge(challengeID string) {
	sr.mu.Lock()
	var list []*runtime.Session
	for _, s := range sr.sessions[challengeID] {
		list = append(list, s)
	}
	sr.mu.Unlock()
	for _, s := range list {
		s.SoftStop()
	}
}

func (sr *SquadRunner) Redispatch(challengeID string) int {
	n := sr.RunningOperators(challengeID)
	sr.CancelChallenge(challengeID)
	return n
}

func (sr *SquadRunner) CancelChallenge(challengeID string) {
	sr.mu.Lock()
	cancel := sr.chalCancel[challengeID]
	delete(sr.chalCancel, challengeID)
	delete(sr.chalCtx, challengeID)
	bg := sr.bg[challengeID]
	delete(sr.bg, challengeID)
	mode := board.TaskCTF
	if sr.noFlags {
		mode = board.TaskPentest
	}
	workDir := sr.workDirFor(board.Challenge{ID: challengeID})
	sr.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if bg != nil {
		bg.KillAll()
	}
	// Deterministically materialize CHECKPOINT.md when a workspace parks/rotates.
	_ = WriteCheckpoint(context.Background(), sr.board, workDir, challengeID, mode, "slice_rotate_or_cancel")
}

func (sr *SquadRunner) CancelAll() {
	sr.mu.Lock()
	ids := make([]string, 0, len(sr.chalCancel))
	for id := range sr.chalCancel {
		ids = append(ids, id)
	}
	sr.mu.Unlock()
	for _, id := range ids {
		sr.CancelChallenge(id)
	}
}

func (sr *SquadRunner) WaitIdle(ctx context.Context) error {
	done := make(chan struct{})
	go func() {
		sr.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// SpawnForStage launches unified Operators (and an optional Verifier when
// stalled or >=4 slots) up to dec.MaxOperators. There are NO Scout/Blitz roles
// and NO rigid central lane plans: each operator self-claims an unclaimed
// orthogonal Intel signal on startup.
func (sr *SquadRunner) SpawnForStage(ctx context.Context, ch board.Challenge, dec commander.StageDecision) error {
	sr.mu.Lock()
	if sr.startsTargets && sr.targetRunningFn != nil && !sr.targetRunningFn(ch.ID) {
		sr.mu.Unlock()
		return nil
	}
	if sr.finalized[ch.ID] {
		sr.mu.Unlock()
		return nil
	}
	running := sr.running[ch.ID]
	targetSlots := dec.MaxOperators
	if targetSlots <= 0 {
		targetSlots = 1
	}
	if targetSlots > sr.maxOperators {
		targetSlots = sr.maxOperators
	}
	toLaunch := targetSlots - running
	if toLaunch <= 0 {
		sr.mu.Unlock()
		return nil
	}
	chalCtx := sr.ensureChalCtxLocked(ctx, ch.ID)
	sr.mu.Unlock()

	for i := 0; i < toLaunch; i++ {
		role := RoleOperator
		tier := dec.Tier
		if tier == "" {
			tier = "code"
		}
		// Assign 1 Verifier when stalled/re-entering (NeedVerifier) or wide (>=4).
		if (dec.NeedVerifier || targetSlots >= 4) && i == toLaunch-1 && running+i > 0 {
			role = RoleVerifier
			tier = "reason"
		}
		sr.mu.Lock()
		sr.running[ch.ID]++
		sr.launched[string(role)]++
		sr.launchedByChal[ch.ID]++
		sr.mu.Unlock()

		sr.wg.Add(1)
		go func(r OperatorRole, tr string) {
			defer sr.wg.Done()
			sr.runOperator(chalCtx, ch, r, tr, dec.Remaining)
		}(role, tier)
	}
	return nil
}

func (sr *SquadRunner) ensureChalCtxLocked(parent context.Context, challengeID string) context.Context {
	if c, ok := sr.chalCtx[challengeID]; ok && c.Err() == nil {
		return c
	}
	c, cancel := context.WithCancel(parent)
	sr.chalCtx[challengeID] = c
	sr.chalCancel[challengeID] = cancel
	return c
}

func (sr *SquadRunner) workDirFor(ch board.Challenge) string {
	if strings.TrimSpace(ch.WorkspaceDir) != "" {
		return ch.WorkspaceDir
	}
	safe := regexp.MustCompile(`[^a-zA-Z0-9._-]+`).ReplaceAllString(ch.ID, "_")
	return filepath.Join(sr.workRoot, safe)
}

func (sr *SquadRunner) bgRegistry(ctx context.Context, challengeID, workDir string, onFlags runtime.FlagsFunc) *runtime.BackgroundRegistry {
	sr.mu.Lock()
	defer sr.mu.Unlock()
	if reg, ok := sr.bg[challengeID]; ok {
		return reg
	}
	reg := runtime.NewBackgroundRegistry(ctx, challengeID, workDir, sr.proxyURL, sr.socksURL, sr.filter, onFlags)
	sr.bg[challengeID] = reg
	return reg
}

// claimNextUnclaimed atomically claims the highest-priority UNCLAIMED Intel
// signal for operatorID. Verifiers prioritize [council] angles first.
func (sr *SquadRunner) claimNextUnclaimed(ctx context.Context, ch board.Challenge, role OperatorRole, operatorID string, ttl time.Duration) (board.RankedSignal, bool) {
	if sr.board == nil {
		return board.RankedSignal{}, false
	}
	now := time.Now()
	sigs, err := sr.board.ActiveSignals(ctx, ch.ID, now, 0.20)
	if err != nil || len(sigs) == 0 {
		return board.RankedSignal{}, false
	}
	claims := sr.board.ActiveSignalClaims(ctx, ch.ID, now)
	tryPass := func(wantCouncil bool) (board.RankedSignal, bool) {
		for _, s := range sigs {
			if claims[s.ID] != "" {
				continue
			}
			isCouncil := s.Kind == board.SigCouncilAngle
			if wantCouncil && !isCouncil {
				continue
			}
			if ok, err := sr.board.ClaimSignalLease(ctx, s.ID, operatorID, "primary", ttl, now); err == nil && ok {
				return s, true
			}
		}
		return board.RankedSignal{}, false
	}
	if role == RoleVerifier {
		if s, ok := tryPass(true); ok {
			return s, true
		}
	}
	return tryPass(false)
}

func (sr *SquadRunner) runOperator(ctx context.Context, ch board.Challenge, role OperatorRole, tier string, sliceRem time.Duration) {
	defer func() {
		sr.mu.Lock()
		sr.running[ch.ID]--
		if sr.running[ch.ID] < 0 {
			sr.running[ch.ID] = 0
		}
		sr.completed[string(role)]++
		sr.mu.Unlock()
	}()

	seq := sr.seq.Add(1)
	operatorID := fmt.Sprintf("%s-%d", role, seq)
	spec := BudgetFor(role, sr.BudgetScale())
	if sliceRem > 0 && sliceRem < spec.RunBudget+spec.ConcludeBudget {
		if rb := sliceRem - spec.ConcludeBudget; rb >= 90*time.Second {
			spec.RunBudget = rb
		}
	}
	mode := ch.EffectiveTaskKind(sr.noFlags)
	workDir := sr.workDirFor(ch)
	_ = os.MkdirAll(workDir, 0o777)

	// Self-claim an unclaimed high-weight Intel signal if available.
	leaseTTL := spec.RunBudget + 2*time.Minute
	claimedSig, hasClaim := sr.claimNextUnclaimed(ctx, ch, role, operatorID, leaseTTL)
	claimedID := ""
	mission := "Full-stack autonomous recon and exploitation on workspace targets."
	if hasClaim {
		claimedID = claimedSig.ID
		mission = fmt.Sprintf("Self-claimed Intel [%s][%s @%s]: %s", claimedSig.ID, claimedSig.Kind, claimedSig.Target, claimedSig.Title)
	} else if role == RoleVerifier {
		mission = "Independent verification of unverified findings and exploration of orthogonal attack surfaces."
	}

	if sr.board != nil {
		_ = sr.board.StartOperatorRun(ctx, board.OperatorRun{
			ID: operatorID, ChallengeID: ch.ID, Role: string(role), Tier: tier,
			StartedAt: time.Now().Unix(), Mission: mission, Claimed: claimedID,
		})
	}

	// Wire live flag auto-capture callback.
	onFlags := sr.makeFlagCapture(ch, operatorID)

	// Load skills and Tier-3 on-demand MCP servers (ONLY the 4 approved security MCPs).
	sr.mu.Lock()
	skillPaths := append([]string(nil), sr.skillPaths...)
	proxyURL, socksURL := sr.proxyURL, sr.socksURL
	arsenalCat := sr.arsenalCat
	histRoom := sr.historyRoom
	sr.mu.Unlock()

	var loadedSkills []skills.Skill
	var skillRoots []string
	skillsPrompt := ""
	if len(skillPaths) > 0 {
		res := skills.LoadSkills(skills.LoadOptions{Paths: skillPaths, WorkspaceDir: workDir})
		loadedSkills = skills.FilterForTaskKind(res.Skills, string(mode))
		skillsPrompt = skills.FormatSkillsForPrompt(loadedSkills, "read_file")
		for _, sk := range loadedSkills {
			skillRoots = append(skillRoots, sk.BaseDir)
		}
	}

	vaultText := ""
	var sigsNow []board.RankedSignal
	if sr.board != nil {
		vaultText = sr.board.RenderVaultSection(ctx, "global", ch.ID, mode == board.TaskPentest)
		sigsNow, _ = sr.board.ActiveSignals(ctx, ch.ID, time.Now(), 0.20)
	}

	bashTool := runtime.NewBashTool(workDir, proxyURL, socksURL, sr.filter, ch.ID, onFlags)
	pyTool := runtime.NewPyREPLTool(workDir, proxyURL, socksURL, ch.TargetEndpoints, sr.filter, ch.ID, onFlags)
	defer pyTool.Close()

	dedupShell := &dedupBashTool{inner: bashTool, sr: sr, challengeID: ch.ID, operatorID: operatorID}
	readRoots := append([]string{workDir}, skillRoots...)
	tools := []runtime.Tool{
		dedupShell,
		pyTool,
		runtime.NewReadFileToolWithVision(false, readRoots...),
		runtime.NewWriteFileTool(workDir),
		runtime.NewEditFileTool(workDir),
	}
	tools = append(tools, sr.bgRegistry(ctx, ch.ID, workDir, onFlags).Tools()...)
	tools = append(tools, sr.extraTools...)
	if sr.mcp != nil {
		if wanted := SelectOnDemandMCPs(ch, vaultText, sigsNow); len(wanted) > 0 {
			tools = append(tools, sr.mcp.DirectToolsInDir(wanted, sr.filter, ch.ID, workDir, proxyURL, onFlags)...)
		}
	}
	if !sr.noFlags && sr.validator != nil {
		tools = append(tools, &submitFlagTool{sr: sr, ch: ch, operatorID: operatorID})
	}
	tools = append(tools,
		&recordFindingTool{board: sr.board, challenge: ch.ID, operatorID: operatorID, role: role, mode: mode, arsenalCat: arsenalCat},
		&claimIntelTool{board: sr.board, challenge: ch.ID, operatorID: operatorID, leaseTTL: leaseTTL, onClaimed: func(sid string) { claimedID = sid }},
		&boardReadTool{board: sr.board, challenge: ch.ID, mode: mode},
		&readArtifactTool{board: sr.board, challenge: ch.ID},
		&peerPulseTool{board: sr.board, challenge: ch.ID, operatorID: operatorID, role: string(role)},
	)
	if skillsPrompt != "" {
		tools = append(tools, runtime.NewLoadSkillTool(loadedSkills))
	}

	// Build sibling challenge IP blocklist for CTF isolation.
	var peerIPs []string
	if mode == board.TaskCTF && sr.board != nil {
		if all, err := sr.board.ListChallenges(ctx); err == nil {
			peerIPs = commander.PeerTargetIPs(all, ch.ID)
		}
	}

	// Initial prompt: compact board (Vault + Findings + Hot Intel with [CLAIMED]) + CHECKPOINT.md if present.
	boardView := ""
	if sr.board != nil {
		boardView, _ = sr.board.RenderCompactBoard(ctx, ch.ID, time.Now())
	}
	var initPrompt strings.Builder
	initPrompt.WriteString(boardView)
	if cp := ReadCheckpoint(workDir); cp != "" {
		initPrompt.WriteString("\n### PRIOR SHIFT CHECKPOINT.md\n")
		initPrompt.WriteString(cp)
		initPrompt.WriteString("\n")
	}
	if hasClaim {
		fmt.Fprintf(&initPrompt, "\n### YOUR SELF-CLAIMED INTEL LEAD\n- [%s][%s @%s] %s\nPayload: %s\nFocus exclusively on this lead first; call claim_intel(action=\"resolve\") when done and claim the next unclaimed signal.\n",
			claimedSig.ID, claimedSig.Kind, claimedSig.Target, claimedSig.Title, claimedSig.PayloadJSON)
	} else {
		initPrompt.WriteString("\n### STARTING ASSIGNMENT\nNo open Intel leads exist yet. Perform targeted recon, persist discovered hosts/services/fingerprints into Vault via record_finding (triggering automatic M:N CVE matching), emit orthogonal leads via record_finding(kind=\"signal\"), and exploit directly.\n")
	}

	// Configure session: 120K -> ~48K compaction with pinned Vault block, 64 + 2x12 turns, L1/L2 Inspector.
	var observerOffCourse atomic.Bool
	extUsed := 0
	lastBreakthroughTurn := 0
	lastSubCount := 0
	if sr.board != nil {
		lastSubCount = sr.board.ProgressSnapshot(ctx, ch.ID).Substantive
	}

	var sess *runtime.Session
	startedAt := time.Now()
	opCtx, opCancel := context.WithCancel(ctx)
	defer opCancel()

	callIdx := 0
	var callsMu sync.Mutex
	var compactionCompleter runtime.Completer
	if sr.router != nil && sr.features.LLMCompaction {
		compactionCompleter = sr.router
	}
	compactionTarget := 0
	compactionKeep := 0
	if histRoom >= 100_000 {
		compactionTarget = 48_000
		compactionKeep = 8
	}

	var warmContinue func(elapsed time.Duration, turns int) string
	if mode == board.TaskCTF {
		warmContinue = func(elapsed time.Duration, turns int) string {
			rem := spec.RunBudget - elapsed
			if elapsed < 30*time.Second || rem < 4*time.Minute || turns >= ctfBaseMaxTurns-10 {
				return ""
			}
			sr.mu.Lock()
			done := sr.finalized[ch.ID]
			sr.mu.Unlock()
			if done {
				return ""
			}
			if next, ok := sr.claimNextUnclaimed(opCtx, ch, role, operatorID, leaseTTL); ok {
				claimedID = next.ID
				_ = sr.board.OperatorClaimed(context.Background(), operatorID, next.ID)
				return fmt.Sprintf("[SELF-CLAIM CONTINUE] You still have %s remaining. Auto-claimed next unclaimed Intel [%s][%s @%s]: %s. Proceed directly on this lead.",
					rem.Round(time.Minute), next.ID, next.Kind, next.Target, next.Title)
			}
			return ""
		}
	}

	sess = runtime.NewSession(runtime.SessionConfig{
		ChallengeID:            ch.ID,
		OperatorID:             operatorID,
		Tier:                   tier,
		SystemPrompt:           BuildPrompt(role, PromptOptions{Mode: mode, TakesFlags: !sr.noFlags, SkillsPrompt: skillsPrompt, PeerIPs: peerIPs}),
		RunBudget:              spec.RunBudget,
		ConcludeBudget:         spec.ConcludeBudget,
		ContextWindow:          sr.router.WindowForTier(tier, ""),
		HistoryRoom:            histRoom,
		Completer:              sr.router,
		CompactionCompleter:    compactionCompleter,
		CompactionTier:         "fast",
		Tools:                  tools,
		MaxTurns:               ctfBaseMaxTurns,
		CompactionTargetTokens: compactionTarget,
		CompactionKeepRounds:   compactionKeep,
		PinnedContext: func() string {
			if sr.board == nil {
				return ""
			}
			return sr.board.RenderVaultSection(context.Background(), "global", ch.ID, mode == board.TaskPentest)
		},
		OnBreakthroughCheck: func(turn int, _ time.Duration) (int, time.Duration) {
			if extUsed >= ctfMaxBreakthroughExt || observerOffCourse.Load() || sr.board == nil {
				return 0, 0
			}
			if turn < ctfBreakthroughMinTurn || (lastBreakthroughTurn > 0 && turn-lastBreakthroughTurn < ctfBreakthroughCooldown) {
				return 0, 0
			}
			cur := sr.board.ProgressSnapshot(context.Background(), ch.ID).Substantive
			if cur <= lastSubCount {
				return 0, 0
			}
			lastSubCount = cur
			lastBreakthroughTurn = turn
			extUsed++
			return ctfBreakthroughExtraTurns, ctfBreakthroughExtraTime
		},
		InboxWithAck: func() (string, func()) {
			if sr.board == nil {
				return "", nil
			}
			msgs, err := sr.board.UnreadFor(context.Background(), operatorID, ch.ID)
			if err != nil || len(msgs) == 0 {
				return "", nil
			}
			txt, ids := formatInboxPulses(msgs)
			return txt, func() { _ = sr.board.MarkOperatorReadBatch(context.Background(), operatorID, ids) }
		},
		WarmContinue:        warmContinue,
		ThinkingPrefixCache: sr.router != nil && sr.router.TierUsesThinking(tier, ""),
		PreserveToolPrefix:  true,
		OnToolCall: func(ev runtime.TraceEvent) {
			if sr.board == nil {
				return
			}
			callsMu.Lock()
			callIdx++
			idx := callIdx
			callsMu.Unlock()
			_ = sr.board.RecordOperatorCall(context.Background(), board.OperatorCall{
				OperatorID: operatorID, Idx: idx, Turn: ev.Turn,
				Tool: ev.ToolName, Arguments: ev.Arguments, Result: ev.Summary,
			})
		},
		OnTurnComplete: func(turn int, trace []runtime.TraceEvent) {
			if sr.board != nil && (turn == 1 || turn%3 == 0) {
				sr.board.UpdateOperatorTurns(context.Background(), operatorID, turn)
			}
			if sr.observer == nil || !sr.features.Observer {
				return
			}
			view := observer.OperatorView{
				Role:      string(role),
				Mission:   mission,
				Ran:       time.Since(startedAt),
				Challenge: observer.ChallengeView{Title: ch.Title, Description: ch.Description, Targets: ch.TargetEndpoints, TaskKind: string(mode)},
				Trace:     trace,
			}
			apply := func(dec observer.Decision) {
				switch dec.Action {
				case "steer":
					observerOffCourse.Store(true)
					sess.Steer("[INSPECTOR STEER] " + dec.Guidance)
				case "kill":
					observerOffCourse.Store(true)
					sr.logf("[inspector] stopping %s on %s: %s", operatorID, ch.ID, dec.Reason)
					sess.SoftStop()
				default:
					observerOffCourse.Store(false)
				}
			}
			if dec, hit := sr.observer.CheckDeterministic(opCtx, ch.ID, operatorID, view); hit {
				apply(dec)
				return
			}
			go func(tr []runtime.TraceEvent) {
				view.Trace = tr
				apply(sr.observer.InspectModel(opCtx, ch.ID, operatorID, view))
			}(append([]runtime.TraceEvent(nil), trace...))
		},
	})

	sr.mu.Lock()
	if sr.sessions[ch.ID] == nil {
		sr.sessions[ch.ID] = map[string]*runtime.Session{}
	}
	sr.sessions[ch.ID][operatorID] = sess
	sr.mu.Unlock()

	defer func() {
		sr.mu.Lock()
		delete(sr.sessions[ch.ID], operatorID)
		sr.mu.Unlock()
		if sr.observer != nil {
			sr.observer.Forget(operatorID)
		}
		if claimedID != "" && sr.board != nil {
			_ = sr.board.ReleaseLease(context.Background(), claimedID, "primary")
		}
	}()

	res, runErr := sess.Run(opCtx, initPrompt.String())
	outcome := "completed"
	if runErr != nil {
		outcome = "error"
	} else if res.TimedOut {
		outcome = "timeout"
	}
	if sr.board != nil {
		_ = sr.board.FinishOperatorRun(context.Background(), operatorID, outcome, res.Turns)
	}
	// Pentest shift handover: after >=4 compactions or timeout, flush CHECKPOINT.md.
	if (mode == board.TaskPentest && res.Compactions >= pentestMaxCompactions) || res.TimedOut {
		_ = WriteCheckpoint(context.Background(), sr.board, workDir, ch.ID, mode, outcome)
	}
}

func (sr *SquadRunner) makeFlagCapture(ch board.Challenge, operatorID string) runtime.FlagsFunc {
	return func(flags []string, artifactID, _ string) {
		sr.mu.Lock()
		auto := sr.autoSubmit && !sr.noFlags && sr.validator != nil
		sr.mu.Unlock()
		if !auto {
			return
		}
		for _, fl := range flags {
			ok, proven, _, err := sr.validator.VerifyAndSubmitArtifact(context.Background(), ch.ID, fl, artifactID)
			if err == nil && ok {
				sr.mu.Lock()
				sr.autoSubmitted++
				sr.mu.Unlock()
				sr.markSolved(ch, operatorID, fl, proven)
			}
		}
	}
}

func (sr *SquadRunner) markSolved(ch board.Challenge, operatorID, flag, artifactID string) {
	sr.mu.Lock()
	outstanding := sr.flagsOutFn != nil && sr.flagsOutFn(ch.ID)
	if !outstanding {
		if sr.finalized[ch.ID] {
			sr.mu.Unlock()
			return
		}
		sr.finalized[ch.ID] = true
		sr.solvedCount++
	}
	sr.mu.Unlock()

	if sr.board != nil {
		sr.board.BroadcastKeyAsset(context.Background(), ch.ID, operatorID, "flag", "Flag verified and accepted", artifactID)
		if !outstanding {
			_ = sr.board.MarkSolved(context.Background(), ch.ID, flag)
		}
	}
	if !outstanding {
		sr.CancelChallenge(ch.ID)
	}
}

type submitFlagTool struct {
	sr         *SquadRunner
	ch         board.Challenge
	operatorID string
}

func (t *submitFlagTool) Def() llm.ToolDef {
	return llm.ToolDef{
		Name:        "submit_flag",
		Description: "Verify and submit a captured flag backed by a real artifact_id.",
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"flag":        map[string]any{"type": "string"},
				"artifact_id": map[string]any{"type": "string"},
			},
			"required": []string{"flag", "artifact_id"},
		},
	}
}

func (t *submitFlagTool) IsReadOnly() bool { return false }

func (t *submitFlagTool) Execute(ctx context.Context, raw string) (string, error) {
	var in struct {
		Flag       string `json:"flag"`
		ArtifactID string `json:"artifact_id"`
	}
	if err := json.Unmarshal([]byte(raw), &in); err != nil {
		return "error: invalid JSON: " + err.Error(), nil
	}
	ok, proven, reason, err := t.sr.validator.VerifyAndSubmitArtifact(ctx, t.ch.ID, strings.TrimSpace(in.Flag), strings.TrimSpace(in.ArtifactID))
	if err != nil {
		return "error: " + err.Error(), nil
	}
	if !ok {
		return "rejected: " + reason, nil
	}
	t.sr.mu.Lock()
	t.sr.manualSubmitted++
	t.sr.mu.Unlock()
	t.sr.markSolved(t.ch, t.operatorID, strings.TrimSpace(in.Flag), proven)
	return "verified_and_accepted (artifact=" + proven + ")", nil
}

// dedupBashTool prevents sibling operators on the same challenge from executing
// identical stateless probe commands within dedupCacheTTL.
type dedupBashTool struct {
	inner       runtime.Tool
	sr          *SquadRunner
	challengeID string
	operatorID  string
}

func (d *dedupBashTool) Def() llm.ToolDef { return d.inner.Def() }
func (d *dedupBashTool) IsReadOnly() bool { return d.inner.IsReadOnly() }

func (d *dedupBashTool) Execute(ctx context.Context, argsJSON string) (string, error) {
	var in struct {
		Command string `json:"command"`
	}
	_ = json.Unmarshal([]byte(argsJSON), &in)
	cmd := strings.TrimSpace(in.Command)
	cacheable := isCacheableProbe(cmd)
	if cacheable {
		d.sr.mu.Lock()
		if m := d.sr.probeCache[d.challengeID]; m != nil {
			if hit, ok := m[cmd]; ok && hit.operatorID != d.operatorID && time.Since(hit.at) < dedupCacheTTL {
				d.sr.mu.Unlock()
				d.sr.dedupHits.Add(1)
				return fmt.Sprintf("[DEDUP] Identical probe already run by %s %s ago. Reuse cached result:\n%s",
					hit.operatorID, time.Since(hit.at).Round(time.Second), board.ClipRunes(hit.result, 1200)), nil
			}
		}
		d.sr.mu.Unlock()
	}
	out, err := d.inner.Execute(ctx, argsJSON)
	if cacheable && err == nil && out != "" {
		d.sr.mu.Lock()
		if d.sr.probeCache[d.challengeID] == nil {
			d.sr.probeCache[d.challengeID] = map[string]cachedProbe{}
		}
		d.sr.probeCache[d.challengeID][cmd] = cachedProbe{operatorID: d.operatorID, result: out, at: time.Now()}
		d.sr.mu.Unlock()
	}
	return out, err
}

func isCacheableProbe(cmd string) bool {
	if cmd == "" || strings.Contains(cmd, ">") || strings.Contains(cmd, "rm ") || strings.Contains(cmd, "mv ") {
		return false
	}
	low := strings.ToLower(cmd)
	for _, prefix := range []string{"curl ", "nmap ", "httpx ", "whatweb ", "dig ", "whois "} {
		if strings.HasPrefix(low, prefix) {
			return true
		}
	}
	return false
}
