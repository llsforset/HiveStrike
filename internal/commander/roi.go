package commander

import (
	"time"

	"github.com/llsforset/blacklance/internal/board"
)

const (
	DefaultChallengeBudget = 25 * time.Minute
	MilestoneLeaseStep     = 8 * time.Minute
	MaxMilestoneLeases     = 3
	CouncilStallThreshold  = 12 * time.Minute
)

type StageAction string

const (
	ActionWork StageAction = "work"
	ActionPark StageAction = "park"
	ActionHold StageAction = "hold"
)

type StageDecision struct {
	Action       StageAction
	Tier         string // "code" | "reason"
	Note         string
	MaxOperators int
	NeedVerifier bool
	Remaining    time.Duration
}

func ChallengeBudget(cfg time.Duration) time.Duration {
	if cfg > 0 {
		return cfg
	}
	return DefaultChallengeBudget
}

// MultiFlagBonus grants extra slice headroom per additional flag on multi-flag targets.
func MultiFlagBonus(flagTotal int) time.Duration {
	if flagTotal <= 1 {
		return 0
	}
	return time.Duration(flagTotal-1) * 10 * time.Minute
}

// DecideStageOn determines whether an active challenge continues working with
// unified Operators or parks to rotate the slot. There are NO Scout/Blitz stages:
// every challenge starts directly with unified Operators (scaling 1 -> 3/5).
func DecideStageOn(ch board.Challenge, elapsed time.Duration, easyQueueEmpty bool, reasonShare, reasonCap float64, budget time.Duration) StageDecision {
	if ch.TaskKind == board.TaskPentest {
		return StageDecision{Action: ActionWork, Tier: "code", Note: "pentest continuous session"}
	}
	parkAfter := ChallengeBudget(budget) + time.Duration(ch.BudgetBonusSec)*time.Second
	if elapsed >= parkAfter {
		return StageDecision{Action: ActionPark, Tier: "code", Note: "active slice exhausted; park and rotate"}
	}
	tier := "code"
	needVerifier := false
	if time.Duration(ch.StalledActiveSec)*time.Second >= CouncilStallThreshold || ch.ParkCount > 0 {
		needVerifier = true
		if easyQueueEmpty && reasonCap > 0 && reasonShare < reasonCap {
			tier = "reason"
		}
	}
	return StageDecision{
		Action:       ActionWork,
		Tier:         tier,
		NeedVerifier: needVerifier,
		Remaining:    parkAfter - elapsed,
		Note:         "unified self-claim operator pool",
	}
}

// ShouldUnlockHintOn evaluates whether unlocking a TSecBench hint has positive ROI.
func ShouldUnlockHintOn(ch board.Challenge, elapsed time.Duration, easyQueueEmpty bool, deltaSolveProb, tokenPenaltyPts float64, budget time.Duration) bool {
	if ch.HintUnlocked || ch.HintCost <= 0 || ch.BasePoints <= 0 {
		return false
	}
	// Avoid buying hints immediately at t=0 before initial exploration.
	minWait := ChallengeBudget(budget) / 2
	if minWait < 5*time.Minute {
		minWait = 5 * time.Minute
	}
	if elapsed < minWait && !easyQueueEmpty {
		return false
	}
	expectedGain := float64(ch.BasePoints) * deltaSolveProb
	return expectedGain > float64(ch.HintCost)+tokenPenaltyPts
}

func stallQuotaCap(c board.Challenge, baseBudget time.Duration) int {
	if c.HintUnlocked || (baseBudget > 0 && baseBudget < 12*time.Minute) {
		return 0
	}
	stalled := time.Duration(c.StalledActiveSec) * time.Second
	switch {
	case stalled >= 40*time.Minute:
		return 2
	case stalled >= 20*time.Minute:
		return 3
	default:
		return 0
	}
}
