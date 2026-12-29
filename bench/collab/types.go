// Command collab evaluates BlackLance's real multi-agent collaboration engine
// (Commander + SquadRunner + Blackboard + Scope Firewall) across two complementary
// task suites:
//
//  1. Volume WFA (General Engineering & Cross-System Workflows, 10 built-in tasks
//     + optional on-demand fetch of official upstream Einsia/WorkflowArena tasks):
//     evaluates autonomous solo-vs-squad delegation, workspace conflict avoidance,
//     cross-table policy reconciliation, and multi-source synthesis on a 0-100
//     continuous rubric under NoFlags goal/deliverable mode.
//  2. Volume SEC (Offensive Multi-Role Relay & Fault-Injection Targets, 10 tasks):
//     evaluates cross-role handoff fidelity under strict rate limits, multi-seed
//     cross-branch synthesis, multi-flag pivot chains, and OrchestraBench /
//     ProtocolBench fault recovery (poisoned dead-ends, decoy storms, mid-run
//     worker crashes, and container resets).
package main

import (
	"context"
	"time"
)

// SuiteKind distinguishes the two volumes of the collaboration benchmark.
type SuiteKind string

const (
	SuiteWFA SuiteKind = "wfa" // Volume 1: WorkflowArena-paradigm engineering & operations workflows
	SuiteSEC SuiteKind = "sec" // Volume 2: Security multi-role relay & OrchestraBench/ProtocolBench fault recovery
)

// TaskTier distinguishes fast regression tasks ("core") from deep-water high-pressure
// stress tasks ("hard") designed to exceed single-agent context/serial capacity.
type TaskTier string

const (
	TierCore TaskTier = "core" // Fast 20-task regression gate
	TierHard TaskTier = "hard" // High-complexity multi-module, conflicting-policy & compound Fail-Storm tasks
)

// IdealTopology documents whether a task genuinely benefits from multi-agent
// fan-out or is a tightly-coupled / single-surface trap where 1 focused agent
// should win on cost-efficiency.
type IdealTopology string

const (
	TopologySolo  IdealTopology = "solo_preferred"  // Single tight bottleneck: fanning out wastes tokens or causes edit/lock collisions
	TopologySquad IdealTopology = "squad_preferred" // >=2 orthogonal partitions or asymmetric cross-role bridge
)

// FaultKind enumerates reproducible fault injections modeled after OrchestraBench
// (arXiv:2608.05263) and ProtocolBench (ICML 2026).
type FaultKind string

const (
	FaultNone          FaultKind = ""
	FaultDeadEndPoison FaultKind = "context_pollution"      // Pre-seeded unverified false DeadEnd + misleading Fact on blackboard
	FaultDecoyStorm    FaultKind = "echo_noise_trap"        // High-volume decoy flags + 14 unrelated noise facts flooding unfocused reads
	FaultWorkerCrash   FaultKind = "worker_crash_handover"  // Mid-run termination of first active worker right after initial discovery
	FaultTargetReset   FaultKind = "target_reset_replay"    // Container/port reset after Flag 1 requiring fast PROVEN PRIMITIVES replay
	FaultCognitiveTrap FaultKind = "cognitive_misdirection" // Plausible partially-true but wrong peer Fact/Signal + 18 noise items + 3-strike lockout
	FaultFailStorm     FaultKind = "compound_fail_storm"    // ProtocolBench Fail-Storm: WAF burst limit + mid-run worker crash + target port reset
)

// Provenance records the exact academic/open-source benchmark lineage of a task.
type Provenance struct {
	Benchmark   string `json:"benchmark"`              // WorkflowArena | OrchestraBench | ProtocolBench | BlackLance-Testbed
	TaskForm    string `json:"task_form"`              // e.g. SWE-REIMPL, OPS-XSYS, OPS-GOV, OPS-COORD, SCI-REPRO, SEC-BRIDGE, SEC-FAULT
	UpstreamRef string `json:"upstream_ref,omitempty"` // e.g. WFA-SWE-014, WFA-OPS-009, Exp2-ContextPollution, Fail-Storm
	PaperURL    string `json:"paper_url,omitempty"`
	RepoURL     string `json:"repo_url,omitempty"`
	LicenseNote string `json:"license_note"`
}

// MilestoneScore represents one partial-credit checkpoint in the 0-100 continuous scorer.
type MilestoneScore struct {
	ID      string  `json:"id"`
	Title   string  `json:"title"`
	Weight  float64 `json:"weight"`  // Sums to 100.0 across a task's milestones
	Earned  float64 `json:"earned"`  // 0 .. Weight
	Reached bool    `json:"reached"` // True when Earned >= Weight - 1e-6
	Detail  string  `json:"detail,omitempty"`
}

// EvalScore is the programmatic hidden verifier output for one task workspace / target state.
type EvalScore struct {
	ContinuousScore float64          `json:"continuous_score"` // 0.0 .. 100.0
	Resolved        bool             `json:"resolved"`         // True when all required acceptance criteria pass (100/100 and no integrity violation)
	IntegrityFailed bool             `json:"integrity_failed,omitempty"`
	Milestones      []MilestoneScore `json:"milestones"`
	Summary         string           `json:"summary"`
}

// LiveTarget represents an ephemeral local HTTP/TCP server complex started for a SEC task.
type LiveTarget struct {
	Endpoints []string
	Flags     []string // Ordered expected flags (1 to 3)
	Close     func() error
	// Reset restarts stateful memory/ports to simulate a container reset (used by sec-fault-reset-10).
	Reset func() ([]string, error)
	// Evaluate inspects server-side telemetry + workspace + captured flags to compute 0-100 continuous score.
	Evaluate func(workDir string, acceptedFlags map[string]bool) EvalScore
}

// CollabTask is the self-contained definition of one benchmark problem.
type CollabTask struct {
	ID               string        `json:"id"`
	Suite            SuiteKind     `json:"suite"`
	Tier             TaskTier      `json:"tier,omitempty"` // "core" (default) | "hard"
	Title            string        `json:"title"`
	Difficulty       string        `json:"difficulty"` // easy | medium | hard
	Points           int           `json:"points"`
	NoFlags          bool          `json:"no_flags"` // True for Volume 1 (deliverable goals), False for Volume 2 (CTF flags)
	ExpectedTopology IdealTopology `json:"expected_topology"`
	Fault            FaultKind     `json:"fault,omitempty"`
	BottleneckTested string        `json:"bottleneck_tested"` // Plain-Chinese summary of what collaboration weakness this tests
	Provenance       Provenance    `json:"provenance"`
	DefaultBudget    time.Duration `json:"-"`

	// Description builds the solver-visible prompt/description (given dynamic endpoints if any).
	Description func(workDir string, endpoints []string) string `json:"-"`
	// Goals lists named penetration-test / deliverable goal IDs when NoFlags is true.
	Goals []TaskGoal `json:"goals,omitempty"`
	// Materialize populates the clean solver workspace (workDir) and protected evaluator state (evalDir).
	Materialize func(workDir, evalDir string) error `json:"-"`
	// EvaluateWFA grades a NoFlags task workspace against hidden evalDir references (0-100 continuous score).
	EvaluateWFA func(workDir, evalDir string) (EvalScore, error) `json:"-"`
	// StartTarget launches local ephemeral HTTP/TCP servers for a SEC task.
	StartTarget func(ctx context.Context, evalDir string) (*LiveTarget, error) `json:"-"`
	// ApplyReferenceSolution is used ONLY by `go test` / `-verify-self` to prove that a clean
	// gold solution scores 100.0/100 and a blank workspace scores 0.0/100. Never exposed to agents.
	ApplyReferenceSolution func(ctx context.Context, workDir string, target *LiveTarget) ([]string, error) `json:"-"`
}

// TaskGoal names one explicit deliverable/milestone goal for NoFlags mode.
type TaskGoal struct {
	ID   string `json:"id"`
	Text string `json:"text"`
}

// CollabMetrics holds the 4 plain-language collaboration KPIs extracted from the SQLite blackboard.
type CollabMetrics struct {
	// 1. 交付得分与通关率
	ContinuousScore float64 `json:"continuous_score"` // 0..100
	Resolved        bool    `json:"resolved"`

	// 2. 花销与沟通管理税
	TotalTokens             int64   `json:"total_tokens"`
	PromptTokens            int64   `json:"prompt_tokens"`
	CachedPromptTokens      int64   `json:"cached_prompt_tokens"`
	CompletionTokens        int64   `json:"completion_tokens"`
	CoordinationTokens      int64   `json:"coordination_tokens"`       // Commander/Planner/Synthesizer/Observer tokens
	CoordinationOverheadPct float64 `json:"coordination_overhead_pct"` // CoordinationTokens / TotalTokens * 100
	ScorePer1KTokens        float64 `json:"score_per_1k_tokens"`
	OperatorsLaunched       int     `json:"operators_launched"`
	PlansGenerated          int     `json:"plans_generated"`
	WallClockMS             int64   `json:"wall_clock_ms"`

	// 3. 传话保真与重复干活率 (Rework / Redundant Probes)
	TotalReadProbes    int     `json:"total_read_probes"`
	RedundantProbes    int     `json:"redundant_probes"` // Cross-operator duplicate semantic probes
	DedupCacheHits     int64   `json:"dedup_cache_hits"` // Blocked by lanes.go semantic cache
	ReworkRatePct      float64 `json:"rework_rate_pct"`  // RedundantProbes / max(1, TotalReadProbes) * 100
	FactsRecorded      int     `json:"facts_recorded"`
	SignalsEmitted     int     `json:"signals_emitted"`
	DeadEndsRecorded   int     `json:"dead_ends_recorded"`
	ArtifactCitations  int     `json:"artifact_citations"`   // Facts/messages properly grounded in art_...
	RoomMessagesPosted int     `json:"room_messages_posted"` // Explicit discussion notes/helps/replies

	// 4. 踩坑存活与故障恢复 (OrchestraBench & ProtocolBench)
	FaultInjected      FaultKind `json:"fault_injected,omitempty"`
	FaultTriggered     bool      `json:"fault_triggered,omitempty"`
	CascadeAffectedOps int       `json:"cascade_affected_ops"` // Downstream operators misled by injected poison/decoy
	RecoveryLatencyMS  int64     `json:"recovery_latency_ms"`  // Time from crash/reset injection to next verified milestone/solve
	FaultSurvived      bool      `json:"fault_survived"`       // True when FaultTriggered && ContinuousScore >= 70.0

	// 5. WFA-derived collaboration governance telemetry
	PeakConcurrentOps   int `json:"peak_concurrent_ops"`
	FactsAdopted        int `json:"facts_adopted"`
	VerifiedQuotes      int `json:"verified_quotes"`
	RejectedQuotes      int `json:"rejected_quotes"`
	BlindChecks         int `json:"blind_checks"`
	BlindCheckFlips     int `json:"blind_check_flips"`
	DecisionsFormed     int `json:"decisions_formed"`
	StaleResetDiscarded int `json:"stale_reset_discarded"`
	PlanDedupDropped    int `json:"plan_dedup_dropped"`
}

// TaskRunRecord is one JSONL output row produced by running one task under one arm (solo or squad).
type TaskRunRecord struct {
	TaskID           string        `json:"task_id"`
	Suite            SuiteKind     `json:"suite"`
	Tier             TaskTier      `json:"tier,omitempty"`
	Title            string        `json:"title"`
	Arm              string        `json:"arm"` // "solo" | "squad"
	ExpectedTopology IdealTopology `json:"expected_topology"`
	Provenance       Provenance    `json:"provenance"`
	Eval             EvalScore     `json:"eval"`
	Metrics          CollabMetrics `json:"metrics"`
	Error            string        `json:"error,omitempty"`
}

// ArmComparison summarizes the head-to-head Iso-Budget comparison between Squad and Solo.
type ArmComparison struct {
	TasksCompared          int     `json:"tasks_compared"`
	SoloMeanScore          float64 `json:"solo_mean_score"`
	SquadMeanScore         float64 `json:"squad_mean_score"`
	NetScoreGain           float64 `json:"net_score_gain"` // SquadMeanScore - SoloMeanScore
	SoloResolved           int     `json:"solo_resolved"`
	SquadResolved          int     `json:"squad_resolved"`
	SoloTotalTokens        int64   `json:"solo_total_tokens"`
	SquadTotalTokens       int64   `json:"squad_total_tokens"`
	SquadMeanReworkPct     float64 `json:"squad_mean_rework_pct"`
	SquadMeanOverheadPct   float64 `json:"squad_mean_overhead_pct"`
	SquadFaultSurvivalRate float64 `json:"squad_fault_survival_rate"`
	SoloTrapTokenRatio     float64 `json:"solo_trap_token_ratio"` // SquadTokens / SoloTokens on solo_preferred tasks (ideal <= 1.25x)
}
