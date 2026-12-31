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
	StatusPending ChallengeStatus = "pending"
	StatusSquad   ChallengeStatus = "squad"
	StatusParked  ChallengeStatus = "parked"
	StatusSolved  ChallengeStatus = "solved"
)

type SignalKind string

const (
	SigAttackSurface SignalKind = "attack_surface"
	SigVulnLead      SignalKind = "vuln_lead"
	SigCVECandidate  SignalKind = "cve_candidate"
	SigCredential    SignalKind = "credential"
	SigShellSession  SignalKind = "shell_session"
	SigInternalNet   SignalKind = "internal_net"
	SigBinarySample  SignalKind = "binary_sample"
	SigSourceRepo    SignalKind = "source_repo"
	SigAIAgentTarget SignalKind = "ai_agent_target"
	SigCouncilAngle  SignalKind = "council_angle"
	SigHumanHint     SignalKind = "human_hint"
)

func DefaultHalfLifeSec(k SignalKind) float64 {
	switch k {
	case SigShellSession:
		return 1800
	case SigVulnLead, SigCVECandidate, SigCouncilAngle, SigAIAgentTarget:
		return 3600
	case SigCredential, SigInternalNet:
		return 5400
	case SigHumanHint:
		return 14400
	default:
		return 7200
	}
}

// TaskKind restricts the platform strictly to two security modes:
// "ctf" (competitive batch challenges) and "pentest" (black-box, intranet, or
// white-box source/binary security assessments).
type TaskKind string

const (
	TaskCTF     TaskKind = "ctf"
	TaskPentest TaskKind = "pentest"
)

func NormalizeTaskKind(raw string, noFlags bool) TaskKind {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "pentest", "audit", "whitebox", "intranet":
		return TaskPentest
	case "ctf":
		return TaskCTF
	default:
		if noFlags {
			return TaskPentest
		}
		return TaskCTF
	}
}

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
	StalledActiveSec int64
	MilestoneMask    int64
	MilestoneFlags   int
}

func (c Challenge) EffectiveTaskKind(noFlags bool) TaskKind {
	return NormalizeTaskKind(string(c.TaskKind), noFlags)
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

// Fact unifies verified security findings and mechanisms (stored in `facts`).
type Fact struct {
	ID                 string
	ChallengeID        string
	Kind               string
	Title              string
	Summary            string
	Target             string
	VulnClass          string
	Severity           string // critical|high|medium|low|info
	ReproSteps         string
	VerificationStatus string // unverified|verified|refuted
	VerifiedBy         string
	EvidenceArtifactID string
	CreatorOperator    string
	CreatedAt          time.Time
}

type Signal struct {
	ID                 string
	ChallengeID        string
	Kind               SignalKind
	Target             string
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

type TokenUsageEntry struct {
	ChallengeID      string
	OperatorID       string
	ModelID          string
	Tier             string
	PromptTokens     int
	CompletionTokens int
	CostUSD          float64
}

type TierTokens struct {
	Prompt     int64
	Completion int64
	Total      int64
	Tokens     int64
	Calls      int
	CostUSD    float64
}

type LedgerFloor struct {
	ID    int64
	Token int64
}

type ProgressSnapshot struct {
	Flags       int
	Substantive int
	TotalFacts  int
	Signals     int
}

const (
	MilestoneAuthAccess   int64 = 1 << 0
	MilestoneExecFoothold int64 = 1 << 1
	MilestoneVulnProof    int64 = 1 << 2
	MilestoneOther        int64 = 1 << 3
)

type OperatorRun struct {
	ID          string `json:"id"`
	ChallengeID string `json:"challenge_id"`
	Role        string `json:"role"`
	Tier        string `json:"tier"`
	ProfileID   string `json:"profile_id"`
	StartedAt   int64  `json:"started_at"`
	EndedAt     int64  `json:"ended_at"`
	Mission     string `json:"mission"`
	Claimed     string `json:"claimed"`
	Outcome     string `json:"outcome"`
	Turns       int    `json:"turns"`
}

type OperatorCall struct {
	OperatorID string `json:"operator_id"`
	Idx        int    `json:"idx"`
	Turn       int    `json:"turn"`
	Tool       string `json:"tool"`
	Arguments  string `json:"arguments"`
	Result     string `json:"result"`
	At         int64  `json:"at"`
}

type GraphCall struct {
	Idx       int    `json:"idx"`
	Turn      int    `json:"turn"`
	Tool      string `json:"tool"`
	Arguments string `json:"arguments"`
	Result    string `json:"result"`
	At        int64  `json:"at"`
	Refused   bool   `json:"refused"`
	Cancelled bool   `json:"cancelled"`
}

func GraphCallOf(c OperatorCall) GraphCall {
	low := strings.ToLower(c.Result)
	return GraphCall{
		Idx: c.Idx, Turn: c.Turn, Tool: c.Tool, Arguments: c.Arguments, Result: c.Result, At: c.At,
		Refused:   strings.Contains(low, "refused") || strings.Contains(low, "blocked"),
		Cancelled: strings.Contains(low, "context canceled") || strings.Contains(low, "cancelled"),
	}
}

type OperatorLook struct {
	ID          int64  `json:"id"`
	OperatorID  string `json:"operator_id"`
	ChallengeID string `json:"challenge_id"`
	At          int64  `json:"at"`
	Ran         string `json:"ran"`
	By          string `json:"by"`
	Action      string `json:"action"`
	Working     string `json:"working"`
	Reason      string `json:"reason"`
}

type Carried struct {
	Requests int64 `json:"requests"`
	Prompt   int64 `json:"prompt"`
	Output   int64 `json:"output"`
	Input    int64 `json:"input"`
	Largest  int64 `json:"largest"`
}
