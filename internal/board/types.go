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
	StatusSwarm    ChallengeStatus = "swarm"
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

type Challenge struct {
	ID               string
	Title            string
	Description      string
	TargetEndpoints  []string
	AllowedCIDRs     []string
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
	CreatorBee         string
	CreatedAt          time.Time
}

type Signal struct {
	ID                 string
	ChallengeID        string
	Kind               SignalKind
	Title              string
	PayloadJSON        string
	EvidenceArtifactID string
	PheromoneBase      float64
	HalfLifeSec        float64
	Resolved           bool
	CreatorBee         string
	CreatedAt          time.Time
}

type RankedSignal struct {
	Signal
	EffectiveWeight float64
}

type DeadEnd struct {
	ID          string
	ChallengeID string
	Fingerprint string
	Reason      string
	CreatorBee  string
	CreatedAt   time.Time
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
	BeeID            string
	ModelID          string
	Tier             string
	PromptTokens     int
	CompletionTokens int
	CostUSD          float64
}
