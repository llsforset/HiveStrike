package board

import (
	"strings"
	"time"
)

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
	TaskCTF       TaskKind = "ctf"
	TaskPentest   TaskKind = "pentest"
	TaskAudit     TaskKind = "audit"
	TaskWorkflow  TaskKind = "workflow"
	TaskWorkbench TaskKind = "workbench"
)

const (
	WritePolicySingleWriter = "single_writer_copy_on_write"
	WritePolicyParallel     = "parallel_orthogonal"
)

// IsSecurityMode reports whether this task kind belongs to offensive security
// or security code-audit scenarios where security tactical playbooks apply.
func (k TaskKind) IsSecurityMode() bool {
	switch k {
	case TaskCTF, TaskPentest, TaskAudit:
		return true
	default:
		return false
	}
}

type Challenge struct {
	ID               string
	Title            string
	Description      string
	TargetEndpoints  []string
	AllowedCIDRs     []string
	TaskKind         TaskKind
	WritePolicy      string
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

// EffectiveTaskKind returns the explicit TaskKind if set (preserving custom
// mission pack slugs such as "workbench" or "spreadsheet"), otherwise infers
// the mode from range flags and network targets so legacy configs keep working.
func (c Challenge) EffectiveTaskKind(noFlags bool) TaskKind {
	if k := TaskKind(strings.ToLower(strings.TrimSpace(string(c.TaskKind)))); k != "" {
		return k
	}
	if !noFlags {
		return TaskCTF
	}
	if len(c.TargetEndpoints) > 0 || len(c.AllowedCIDRs) > 0 {
		return TaskPentest
	}
	return TaskWorkflow
}

// LocalWorkflow identifies file-based / local workbench tasks. Security modes
// with network endpoints or CTF flags return false; custom non-security local
// templates without network addresses return true.
func (c Challenge) LocalWorkflow(noFlags, startsTargets bool) bool {
	if c.TaskKind != "" {
		k := TaskKind(strings.ToLower(strings.TrimSpace(string(c.TaskKind))))
		if k == TaskWorkflow || k == TaskWorkbench {
			return true
		}
		if k == TaskPentest || k == TaskCTF {
			return false
		}
		if !k.IsSecurityMode() && len(c.TargetEndpoints) == 0 && len(c.AllowedCIDRs) == 0 {
			return true
		}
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
