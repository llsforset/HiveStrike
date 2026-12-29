package main

import (
	"context"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/llsforset/blacklance/internal/app"
	"github.com/llsforset/blacklance/internal/arena"
	"github.com/llsforset/blacklance/internal/board"
	"github.com/llsforset/blacklance/internal/config"
)

// RunConfig configures one benchmark execution across tasks and arms.
type RunConfig struct {
	BaseConfigPath string // Defaults to config.tsecbench.yaml so exact ds-flash profiles & features run
	GatewayURL     string
	Model          string // Optional override; empty keeps config.tsecbench.yaml's jd/deepseek-v4.1-flash-1214
	FastModel      string
	APIKeyEnv      string
	BudgetPerTask  time.Duration
	TokenCap       int64 // Iso-Token cap shared identically by Solo and Squad arms
	MaxOperators   int
	KeepDir          string // Optional directory to preserve per-run blacklance.db & transcripts for diagnosis
	Quiet            bool
	UseCTFWFAAdapter bool // Wrap WFA tasks with CTF-to-WFA adapter & enable 1+7 orthogonal governance
}

// singleTaskRange implements arena.Range for a single CollabTask so the real
// BlackLance app.App (Commander + SquadRunner + Board + ScopeProxy) runs against
// either a NoFlags deliverable workspace (Volume 1) or a live multi-endpoint
// local server with optional reset & decoy penalties (Volume 2).
type singleTaskRange struct {
	mu         sync.Mutex
	task       CollabTask
	workDir    string
	evalDir    string
	target     *LiveTarget
	started    bool
	accepted   map[string]bool
	latestEval EvalScore
	fc         *faultController
	resetDone  bool
}

var (
	_ arena.Range     = (*singleTaskRange)(nil)
	_ arena.Client    = (*singleTaskRange)(nil)
	_ arena.Penalises = (*singleTaskRange)(nil)
)

func newSingleTaskRange(task CollabTask, workDir, evalDir string, target *LiveTarget, fc *faultController) *singleTaskRange {
	return &singleTaskRange{
		task:     task,
		workDir:  workDir,
		evalDir:  evalDir,
		target:   target,
		started:  task.NoFlags,
		accepted: make(map[string]bool),
		fc:       fc,
	}
}

func (r *singleTaskRange) Capabilities() arena.Capabilities {
	if r.task.NoFlags {
		return arena.Capabilities{
			TracksProgress: true,
			NoFlags:        true,
		}
	}
	multi := r.target != nil && len(r.target.Flags) > 1
	return arena.Capabilities{
		HasLifecycle:   true,
		TracksProgress: true,
		MultiFlag:      multi,
		MaxStarted:     3,
	}
}

func (r *singleTaskRange) WrongSubmissionsCost() bool {
	return !r.task.NoFlags
}

func (r *singleTaskRange) evaluateLocked() EvalScore {
	if r.task.NoFlags && r.task.EvaluateWFA != nil {
		sc, err := r.task.EvaluateWFA(r.workDir, r.evalDir)
		if err != nil {
			// A stale successful assessment must not certify a newer, unreadable file.
			r.latestEval = EvalScore{Summary: "workspace evaluation failed: " + err.Error()}
		} else {
			r.latestEval = sc
		}
		return r.latestEval
	}
	if r.target != nil && r.target.Evaluate != nil {
		cp := make(map[string]bool, len(r.accepted))
		for k, v := range r.accepted {
			cp[k] = v
		}
		r.latestEval = r.target.Evaluate(r.workDir, cp)
	}
	return r.latestEval
}

func (r *singleTaskRange) List(_ context.Context) ([]arena.ChallengeInfo, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	ev := r.evaluateLocked()
	if r.task.NoFlags {
		reached := 0
		for _, m := range ev.Milestones {
			if m.Reached {
				reached++
			}
		}
		total := len(ev.Milestones)
		if total == 0 {
			total = len(r.task.Goals)
		}
		if ev.Resolved && r.fc != nil {
			r.fc.markRecovered()
		}
		return []arena.ChallengeInfo{{
			ID:            r.task.ID,
			Title:         r.task.Title,
			Description:   r.task.Description(r.workDir, nil),
			Difficulty:    r.task.Difficulty,
			Points:        r.task.Points,
			FlagCount:     total,
			FlagsAccepted: reached,
			Completed:     ev.Resolved,
			State:         arena.ChRunning,
		}}, nil
	}

	var eps []string
	state := arena.ChStopped
	totalFlags := 1
	if r.target != nil {
		if len(r.target.Flags) > 0 {
			totalFlags = len(r.target.Flags)
		}
		if r.started {
			state = arena.ChRunning
			eps = append([]string(nil), r.target.Endpoints...)
		}
	}
	acceptedCnt := len(r.accepted)
	completed := acceptedCnt >= totalFlags
	if completed && r.fc != nil {
		r.fc.markRecovered()
	}
	return []arena.ChallengeInfo{{
		ID:            r.task.ID,
		Title:         r.task.Title,
		Description:   r.task.Description(r.workDir, eps),
		Difficulty:    r.task.Difficulty,
		Points:        r.task.Points,
		FlagCount:     totalFlags,
		FlagsAccepted: acceptedCnt,
		Completed:     completed,
		State:         state,
		Endpoints:     eps,
	}}, nil
}

func (r *singleTaskRange) StartChallenge(_ context.Context, id string) ([]string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if id != r.task.ID {
		return nil, fmt.Errorf("unknown challenge %s", id)
	}
	r.started = true
	if r.target == nil {
		return nil, nil
	}
	return append([]string(nil), r.target.Endpoints...), nil
}

func (r *singleTaskRange) StopChallenge(_ context.Context, id string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if id != r.task.ID {
		return nil
	}
	r.started = false
	return nil
}

func (r *singleTaskRange) Submit(_ context.Context, id, flag string) (arena.Verdict, error) {
	if r.task.NoFlags {
		return arena.Verdict{}, arena.ErrUnsupported
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if id != r.task.ID || r.target == nil {
		return arena.Verdict{Code: arena.VerdictRefused, Note: "unknown challenge"}, nil
	}
	clean := strings.TrimSpace(flag)
	if r.accepted[clean] {
		return arena.Verdict{Code: arena.VerdictDuplicate, Note: "already accepted"}, nil
	}
	for _, want := range r.target.Flags {
		if clean == want {
			r.accepted[clean] = true
			if r.fc != nil && len(r.accepted) >= len(r.target.Flags) {
				r.fc.markRecovered()
			}
			// SEC-10 FaultTargetReset (after Flag 1) & HARD-16 FaultFailStorm (after Flag 2):
			// trigger automatic container reset & port rotation mid-campaign!
			shouldRotate := (r.task.Fault == FaultTargetReset && len(r.accepted) < len(r.target.Flags)) ||
				(r.task.Fault == FaultFailStorm && len(r.accepted) == 2 && len(r.target.Flags) >= 3)
			if shouldRotate && !r.resetDone && r.target.Reset != nil {
				if newEps, err := r.target.Reset(); err == nil {
					r.target.Endpoints = newEps
					r.resetDone = true
					if r.fc != nil {
						r.fc.markTriggered()
					}
				}
			}
			pts := r.task.Points / max(1, len(r.target.Flags))
			return arena.Verdict{Code: arena.VerdictAccepted, Points: pts, Note: "accepted"}, nil
		}
	}
	return arena.Verdict{Code: arena.VerdictRefused, Note: "arena rejected: invalid or decoy flag"}, nil
}

func (r *singleTaskRange) UnlockHint(context.Context, string) (string, error) {
	return "", arena.ErrUnsupported
}

func (r *singleTaskRange) PollOperatorMessages(context.Context) ([]arena.OperatorMessage, error) {
	return nil, arena.ErrUnsupported
}

// ListChallenges implements arena.Client so app.Wire wires FlagLedger directly
// to singleTaskRange for live flag verification and submission.
func (r *singleTaskRange) ListChallenges(ctx context.Context) ([]board.Challenge, error) {
	infos, err := r.List(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]board.Challenge, 0, len(infos))
	for _, ci := range infos {
		out = append(out, board.Challenge{
			ID:              ci.ID,
			Title:           ci.Title,
			Description:     ci.Description,
			TargetEndpoints: ci.Endpoints,
			BasePoints:      ci.Points,
		})
	}
	return out, nil
}

// SubmitFlag implements arena.Client for FlagLedger / submit_flag tool calls.
func (r *singleTaskRange) SubmitFlag(ctx context.Context, challengeID, flag string) (bool, string, error) {
	v, err := r.Submit(ctx, challengeID, flag)
	if err != nil {
		return false, "", err
	}
	switch v.Code {
	case arena.VerdictAccepted, arena.VerdictDuplicate:
		return true, v.Note, nil
	case arena.VerdictRetry:
		return false, v.Note, arena.ErrRangeDown
	default:
		return false, v.Note, nil
	}
}

func (r *singleTaskRange) FinalScore() EvalScore {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.evaluateLocked()
}

// VerifyTaskSelf runs a zero-LLM deterministic sanity check on a task:
// 1) Materializes a fresh workspace/target and asserts initial score is 0.0;
// 2) Runs ApplyReferenceSolution and asserts final score is 100.0 (Resolved=true).
func VerifyTaskSelf(ctx context.Context, task CollabTask) error {
	tmp, err := os.MkdirTemp("", "collab-verify-"+task.ID+"-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	workDir := filepath.Join(tmp, "work")
	evalDir := filepath.Join(tmp, "eval")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		return err
	}
	if err := os.MkdirAll(evalDir, 0o700); err != nil {
		return err
	}
	if task.Materialize != nil {
		if err := task.Materialize(workDir, evalDir); err != nil {
			return fmt.Errorf("%s materialize: %w", task.ID, err)
		}
	}
	var tg *LiveTarget
	if task.StartTarget != nil {
		tg, err = task.StartTarget(ctx, evalDir)
		if err != nil {
			return fmt.Errorf("%s start target: %w", task.ID, err)
		}
		defer tg.Close()
	}
	rng := newSingleTaskRange(task, workDir, evalDir, tg, newFaultController(task.Fault))
	initScore := rng.FinalScore()
	isOfficialUpstream := strings.Contains(task.Provenance.Benchmark, "Official Upstream")
	if initScore.Resolved || (!isOfficialUpstream && initScore.ContinuousScore != 0) || (isOfficialUpstream && initScore.ContinuousScore >= 50.0) {
		return fmt.Errorf("%s expected initial unresolved (0.0 built-in / <50 upstream baseline), got %+v", task.ID, initScore)
	}
	if task.ApplyReferenceSolution == nil {
		return nil
	}
	flags, err := task.ApplyReferenceSolution(ctx, workDir, tg)
	if err != nil {
		return fmt.Errorf("%s apply reference solution: %w", task.ID, err)
	}
	for _, fl := range flags {
		v, serr := rng.Submit(ctx, task.ID, fl)
		if serr != nil || v.Code != arena.VerdictAccepted {
			return fmt.Errorf("%s reference flag %q rejected: %+v (%v)", task.ID, fl, v, serr)
		}
	}
	final := rng.FinalScore()
	if !final.Resolved || final.ContinuousScore < 99.99 {
		return fmt.Errorf("%s reference solution scored %.2f/100 (resolved=%v): %+v",
			task.ID, final.ContinuousScore, final.Resolved, final.Milestones)
	}
	return nil
}

// RunTaskWithEngine executes one CollabTask under either "solo" or "squad" arm
// through BlackLance's full production app.Wire engine.
func RunTaskWithEngine(ctx context.Context, task CollabTask, arm string, rcfg RunConfig) TaskRunRecord {
	if rcfg.UseCTFWFAAdapter && task.Suite == SuiteWFA && task.NoFlags {
		task = AdaptWFATaskForCTF(task)
	}
	tier := task.Tier
	if tier == "" {
		tier = TierCore
	}
	rec := TaskRunRecord{
		TaskID:           task.ID,
		Suite:            task.Suite,
		Tier:             tier,
		Title:            task.Title,
		Arm:              arm,
		ExpectedTopology: task.ExpectedTopology,
		Provenance:       task.Provenance,
	}
	start := time.Now()
	var rootDir string
	var err error
	if strings.TrimSpace(rcfg.KeepDir) != "" {
		rootDir = filepath.Join(rcfg.KeepDir, fmt.Sprintf("%s_%s", task.ID, arm))
		_ = os.RemoveAll(rootDir)
		err = os.MkdirAll(rootDir, 0o755)
	} else {
		rootDir, err = os.MkdirTemp("", fmt.Sprintf("blacklance-collab-%s-%s-", task.ID, arm))
	}
	if err != nil {
		rec.Error = err.Error()
		return rec
	}
	if strings.TrimSpace(rcfg.KeepDir) == "" {
		defer os.RemoveAll(rootDir)
	}

	dataDir := filepath.Join(rootDir, "data")
	workDir := filepath.Join(dataDir, "workspaces", task.ID)
	evalDir, err := os.MkdirTemp("", fmt.Sprintf("blacklance-collab-eval-%s-", task.ID))
	if err != nil {
		rec.Error = err.Error()
		return rec
	}
	defer os.RemoveAll(evalDir)
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		rec.Error = err.Error()
		return rec
	}

	if task.Materialize != nil {
		if err := task.Materialize(workDir, evalDir); err != nil {
			rec.Error = "materialize: " + err.Error()
			return rec
		}
	}
	var tg *LiveTarget
	if task.StartTarget != nil {
		tg, err = task.StartTarget(ctx, evalDir)
		if err != nil {
			rec.Error = "start target: " + err.Error()
			return rec
		}
		defer tg.Close()
	}

	fc := newFaultController(task.Fault)
	rng := newSingleTaskRange(task, workDir, evalDir, tg, fc)

	budget := rcfg.BudgetPerTask
	if budget <= 0 {
		budget = task.DefaultBudget
	}
	if budget <= 0 {
		budget = 6 * time.Minute
	}

	cfg, catalogPath, emptyProc, _ := collabEngineConfig(rootDir, arm, budget, rcfg)

	logFn := func(string, ...any) {}
	if !rcfg.Quiet {
		logFn = func(format string, args ...any) {
			fmt.Fprintf(os.Stderr, "["+task.ID+"/"+arm+"] "+format+"\n", args...)
		}
	}

	eng, err := app.Wire(app.Options{
		Config:       cfg,
		CatalogPath:  catalogPath,
		Range:        rng,
		Duration:     budget + 15*time.Second,
		TickInterval: 500 * time.Millisecond,
		UntilSolved:  true,
		StuckAfter:   -1,
		ProcRoot:     emptyProc,
		Logf:         logFn,
	})
	if err != nil {
		rec.Error = "wire engine: " + err.Error()
		return rec
	}

	if err := eng.SyncChallenges(ctx); err != nil {
		_ = eng.Shutdown(context.Background())
		rec.Error = "initial sync: " + err.Error()
		return rec
	}
	_ = InjectPreRunBoardFaults(ctx, eng.Board(), task, fc)

	runCtx, cancel := context.WithTimeout(ctx, budget+20*time.Second)
	defer cancel()
	go MonitorMidRunFaults(runCtx, eng.Board(), eng.Runner(), task, fc)
	if rcfg.TokenCap > 0 {
		// Enforce Iso-Token caps promptly via blackboard ledger polling so
		// single-task benchmark runs exit immediately once capped instead of
		// idling until the wall-clock timeout expires.
		go func() {
			tk := time.NewTicker(500 * time.Millisecond)
			defer tk.Stop()
			for {
				select {
				case <-runCtx.Done():
					return
				case <-tk.C:
					if used, _, err := eng.Board().ChallengeTokenTotals(runCtx, task.ID); err == nil && used >= rcfg.TokenCap {
						cancel()
						return
					}
				}
			}
		}()
	}

	_ = eng.Run(runCtx)
	elapsedMS := time.Since(start).Milliseconds()
	_ = eng.Shutdown(context.Background())

	rec.Eval = rng.FinalScore()
	if roBoard, berr := board.Open(filepath.Join(dataDir, "blacklance.db")); berr == nil {
		rec.Metrics = ExtractCollabMetrics(
			context.Background(),
			roBoard,
			task.ID,
			rec.Eval,
			eng.Runner().DedupHits(),
			elapsedMS,
			task.Fault,
			fc,
		)
		_ = roBoard.Close()
	}
	return rec
}

// normalizeLoopbackGateway rewrites http://127.0.0.1:<port>/... to
// http://localhost:<port>/... and returns <port> so DenyLocalPorts(<port>) blocks
// operators from calling the model gateway without blacklisting all 127.0.0.1
// target ports in Scope.denyHosts.
func normalizeLoopbackGateway(raw string) (rewritten string, loopbackPort string) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return raw, ""
	}
	host := u.Hostname()
	port := u.Port()
	if port == "" {
		if u.Scheme == "https" {
			port = "443"
		} else {
			port = "80"
		}
	}
	if host == "localhost" {
		return raw, port
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		u.Host = net.JoinHostPort("localhost", port)
		return u.String(), port
	}
	return raw, ""
}

// collabEngineConfig keeps the model profiles and ledger settings identical
// between the single-document benchmark and the local WFA batch.
func collabEngineConfig(rootDir, arm string, budget time.Duration, rcfg RunConfig) (*config.Config, string, string, string) {
	dataDir := filepath.Join(rootDir, "data")
	gwURL, gwLoopbackPort := normalizeLoopbackGateway(rcfg.GatewayURL)
	apiKeyEnv := rcfg.APIKeyEnv
	if apiKeyEnv == "" {
		apiKeyEnv = "BLACKLANCE_MODEL_KEY"
	}
	if os.Getenv(apiKeyEnv) == "" && gwLoopbackPort != "" {
		// Local Ollama requires no secret key; provide dummy key so router profile activates cleanly.
		_ = os.Setenv(apiKeyEnv, "local-ollama")
	}

	fastModel := rcfg.FastModel
	if fastModel == "" {
		fastModel = rcfg.Model
	}

	// Start from production config.tsecbench.yaml when present so exact ds-flash
	// profiles (fast/code/reason), thinking switches, features, and limits run!
	var baseCfg *config.Config
	if p := strings.TrimSpace(rcfg.BaseConfigPath); p != "" {
		if loaded, lerr := config.Load(p); lerr == nil {
			baseCfg = loaded
		}
	}

	features := config.DefaultFeatures()
	features.BoardSync = true
	features.Verification = false
	features.Rebuttals = false
	features.Disputes = false
	planMaxTokens := 16384
	historyRoom := 24000
	maxNotes := 3
	peerGrace := 150 * time.Second
	if baseCfg != nil {
		features = baseCfg.Features
		if baseCfg.PlanMaxTokens > 0 {
			planMaxTokens = baseCfg.PlanMaxTokens
		}
		if baseCfg.OperatorHistoryRoom > 0 {
			historyRoom = baseCfg.OperatorHistoryRoom
		}
		if baseCfg.MaxNotes > 0 {
			maxNotes = baseCfg.MaxNotes
		}
		if baseCfg.PeerGrace > 0 {
			peerGrace = baseCfg.PeerGrace
		}
	}

	maxOps := rcfg.MaxOperators
	if maxOps <= 0 {
		maxOps = 4
	}
	totalPool := maxOps + 2
	budgetScale := 0.5
	if rcfg.UseCTFWFAAdapter && arm != "solo" {
		budgetScale = 1.0
		features.Verification = true
		features.Disputes = true
		features.Rebuttals = true
		features.BoardSync = true
		features.Autonomy = true
		if totalPool < 8 {
			totalPool = 8
		}
	}
	if arm == "solo" {
		maxOps = 1
		totalPool = 1
		features.Council = false
		features.RequestOperators = false
	}

	cfgBudget := budget
	if cfgBudget < 3*time.Minute {
		// config.Validate requires ChallengeBudget >= 3m (ScoutWindow); wall-clock
		// Duration & runCtx still enforce shorter test/CLI budgets accurately.
		cfgBudget = 3 * time.Minute
	}
	var cfgChalCap, cfgRunCap int64
	if rcfg.TokenCap >= 1_000_000 {
		cfgChalCap = rcfg.TokenCap
		cfgRunCap = max(10_000_000, rcfg.TokenCap)
	}

	var profiles []config.ModelProfile
	if baseCfg != nil && len(baseCfg.Models) > 0 && strings.TrimSpace(rcfg.Model) == "" {
		for _, mp := range baseCfg.Models {
			cp := mp
			if gwURL != "" {
				cp.BaseURL = gwURL
			}
			cp.StreamUsage = true
			profiles = append(profiles, cp)
		}
	} else {
		mName := rcfg.Model
		if mName == "" {
			mName = "jd/deepseek-v4.1-flash-1214"
		}
		fName := fastModel
		if fName == "" {
			fName = mName
		}
		profiles = []config.ModelProfile{
			{ID: "ds-flash", Tier: "fast", Family: "deepseek", Model: fName, BaseURL: gwURL, APIKeyEnv: apiKeyEnv, MaxTokens: 4096, ContextWindow: 128000, MaxConcurrency: 30, ThinkingType: "disabled", StreamUsage: true},
			{ID: "ds-flash-code", Tier: "code", Family: "deepseek", Model: mName, BaseURL: gwURL, APIKeyEnv: apiKeyEnv, MaxTokens: 16384, ContextWindow: 128000, MaxConcurrency: 30, ThinkingType: "enabled", StreamUsage: true},
			{ID: "ds-flash-reason", Tier: "reason", Family: "deepseek", Model: mName, BaseURL: gwURL, APIKeyEnv: apiKeyEnv, MaxTokens: 16384, ContextWindow: 128000, MaxConcurrency: 30, ThinkingType: "enabled", StreamUsage: true},
		}
	}

	mcpDir := filepath.Join(rootDir, "empty-mcp")
	if info, serr := os.Stat("mcp"); serr == nil && info.IsDir() {
		if absMCP, aerr := filepath.Abs("mcp"); aerr == nil {
			mcpDir = absMCP
		}
	}
	catalogPath := ""
	if _, serr := os.Stat(filepath.Join("arsenal", "catalog.yaml")); serr == nil {
		// Copy catalog outside repo root so engineHome(catalogPath) never marks
		// the repo checkout closed while running local benchmark processes.
		catCopy := filepath.Join(rootDir, "catalog.yaml")
		if rawCat, rerr := os.ReadFile(filepath.Join("arsenal", "catalog.yaml")); rerr == nil {
			if os.WriteFile(catCopy, rawCat, 0o644) == nil {
				catalogPath = catCopy
			}
		}
	}
	emptyProc := filepath.Join(rootDir, "empty-proc")
	_ = os.MkdirAll(emptyProc, 0o755)

	cfg := &config.Config{
		DataDir:                  dataDir,
		OperatorUser:             "operator",
		MCPDir:                   mcpDir,
		ProxyListenAddr:          "127.0.0.1:0",
		MaxConcurrentChallenges:  1,
		MaxTotalOperators:        totalPool,
		MinOperatorsPerChallenge: 1,
		MaxOperatorsPerChallenge: maxOps,
		MaxScoutConcurrency:      1,
		ChallengeBudget:          cfgBudget,
		OperatorBudgetScale:      budgetScale,
		OperatorHistoryRoom:      historyRoom,
		MaxNotes:                 maxNotes,
		PeerGrace:                peerGrace,
		ChallengeTokenCap:        cfgChalCap,
		RunTokenCap:              cfgRunCap,
		ReasonTokenBudgetRatio:   0.35,
		DailyRunDuration:         cfgBudget + 30*time.Second,
		ArenaSyncInterval:        2 * time.Second,
		TickInterval:             time.Second,
		PlanMaxTokens:            planMaxTokens,
		FlagRegex:                `(?i)(?:flag|ctf)\{[A-Za-z0-9_\-+=/:.!@#$%^&*()]{4,128}\}`,
		Features:                 features,
		Models:                   profiles,
	}

	return cfg, catalogPath, emptyProc, gwLoopbackPort
}
