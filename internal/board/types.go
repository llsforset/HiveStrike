package board

import "time"

type Track string

const (
	TrackUnknown   Track = "unknown"
	TrackWeb       Track = "web"
	TrackSource    Track = "source_audit"
	TrackBinary    Track = "binary_pwn"
	TrackSocial    Track = "social_sim"
	TrackAIAgent   Track = "ai_agent"
	TrackIntranet  Track = "intranet"
	TrackFullChain Track = "full_chain"
)

type Difficulty string

const (
	DiffUnknown Difficulty = "unknown"
	DiffEasy    Difficulty = "easy"
	DiffMedium  Difficulty = "medium"
	DiffHard    Difficulty = "hard"
)

type ChallengeStatus string

const (
	StatusPending  ChallengeStatus = "pending"
	StatusScouting ChallengeStatus = "scouting"
	StatusBlitz    ChallengeStatus = "blitz"
	StatusSquad    ChallengeStatus = "squad"
	StatusParked   ChallengeStatus = "parked"
	StatusSolved   ChallengeStatus = "solved"
)

type SignalKind string

const (
	SigAttackSurface SignalKind = "attack_surface"
	SigVulnLead      SignalKind = "vuln_lead"
	SigCredential    SignalKind = "credential"
	SigShellSession  SignalKind = "shell_session"
	SigInternalNet   SignalKind = "internal_net"
	SigBinarySample  SignalKind = "binary_sample"
	SigSourceRepo    SignalKind = "source_repo"
	SigAIAgentTarget SignalKind = "ai_agent_target"
	SigHumanHint     SignalKind = "human_hint"
)

func DefaultHalfLifeSec(k SignalKind) float64 {
	switch k {
	case SigShellSession:
		return 1800
	case SigVulnLead, SigAIAgentTarget:
		return 3600
	case SigCredential, SigInternalNet:
		return 5400
	case SigHumanHint:
		return 14400
	default:
		return 7200
	}
}

type TaskKind string

const (
	TaskCTF      TaskKind = "ctf"
	TaskPentest  TaskKind = "pentest"
	TaskAudit    TaskKind = "audit"
	TaskWorkflow TaskKind = "workflow"
)

type Challenge struct {
	ID               string
	Title            string
	Description      string
	TargetEndpoints  []string
	AllowedCIDRs     []string
	TaskKind         TaskKind
	WorkspaceDir     string
	Track            Track
	Difficulty       Difficulty
	Status           ChallengeStatus
	BasePoints       int
	HintCost         int
	HintUnlocked     bool
	FirstStartedAt   int64
	ElapsedSec       int64
	FlagSubmitted    string
	BoardVersion     int64
	ActiveElapsedSec int64
	BudgetBonusSec   int64
	ContainerStarts  int
	ResetCount       int
	ParkCount        int
}

// EffectiveTaskKind returns the explicit TaskKind if set, otherwise infers the
// mode from range flags and network targets so legacy CTF and manual configs
// keep working with zero configuration changes.
func (c Challenge) EffectiveTaskKind(noFlags bool) TaskKind {
	switch c.TaskKind {
	case TaskCTF, TaskPentest, TaskAudit, TaskWorkflow:
		return c.TaskKind
	}
	if !noFlags {
		return TaskCTF
	}
	if len(c.TargetEndpoints) > 0 || len(c.AllowedCIDRs) > 0 {
		return TaskPentest
	}
	return TaskWorkflow
}

// LocalWorkflow identifies file-based tasks. Manual ranges also set NoFlags,
// but have target addresses. Pending targets can temporarily lack addresses.
func (c Challenge) LocalWorkflow(noFlags, startsTargets bool) bool {
	if c.TaskKind == TaskWorkflow {
		return true
	}
	if c.TaskKind == TaskPentest || c.TaskKind == TaskCTF {
		return false
	}
	return noFlags && !startsTargets && len(c.TargetEndpoints) == 0 && len(c.AllowedCIDRs) == 0
}

type Artifact struct {
	ID          string
	ChallengeID string
	Kind        string
	FilePath    string
	SHA256      string
	SizeBytes   int64
	CreatedAt   time.Time
}

type Fact struct {
	ID                 string
	ChallengeID        string
	Kind               string
	Title              string
	Summary            string
	EvidenceArtifactID string
	CreatorOperator    string
	CreatedAt          time.Time
}

type Signal struct {
	ID                 string
	ChallengeID        string
	Kind               SignalKind
	Title              string
	PayloadJSON        string
	EvidenceArtifactID string
	PriorityBase       float64
	HalfLifeSec        float64
	Resolved           bool
	CreatorOperator    string
	CreatedAt          time.Time
}

type RankedSignal struct {
	Signal
	EffectiveWeight float64
}

type DeadEnd struct {
	ID              string
	ChallengeID     string
	Fingerprint     string
	Reason          string
	CreatorOperator string
	CreatedAt       time.Time
}

type CampaignMemory struct {
	ID           string
	Track        Track
	FamilyTag    string
	Fingerprint  string
	WinningChain string
	Pitfalls     string
	SuccessCount int
	UpdatedAt    time.Time
}

type TokenUsageEntry struct {
	ChallengeID      string
	OperatorID       string
	ModelID          string
	Tier             string
	PromptTokens     int
	CompletionTokens int
	CostUSD          float64
}
