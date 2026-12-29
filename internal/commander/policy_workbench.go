package commander

import (
	"context"
	"strings"
	"time"

	"github.com/llsforset/blacklance/internal/board"
	"github.com/llsforset/blacklance/internal/mission"
)

// WorkbenchPolicy orchestrates everyday office/document and structured local
// workflow tasks with orthogonal (Phase x Round) tracking:
//   - Phases: explore -> execute -> verify -> awaiting_review -> accepted
//   - Rounds: preserves WFA 4-round escalation (15m -> 30m -> 60m -> 20m review)
//   - Write safety: strict 1-writer + N read-only analysts (default 1+7 = 8,
//     hot-configurable per pack via the Web Console)
//   - Single authoritative completion: waits in awaiting_review until automated
//     checks pass and (when configured) human confirmation accepts the version.
type WorkbenchPolicy struct{}

func (WorkbenchPolicy) Name() string { return "workbench" }

func (WorkbenchPolicy) DecideStage(_ context.Context, st TaskSnapshot) StageDecision {
	round := st.Round
	if round <= 0 {
		round = st.Challenge.ParkCount + 1
	}
	if round <= 0 {
		round = 1
	}

	// Determine semantic work phase from authoritative deliverable verdict & board progress.
	phase := "explore"
	switch st.Deliverable.Status {
	case board.DelivAccepted:
		phase = "accepted"
	case board.DelivAwaitingReview:
		phase = "awaiting_review"
	case board.DelivChecking:
		phase = "verify"
	case board.DelivNeedsRevision:
		phase = "execute"
	default:
		if st.CompletedOps > 0 || st.Checklist.Total > 0 || st.Deliverable.LatestVersion > 0 {
			phase = "execute"
		}
	}

	tier := "code"
	if phase == "verify" {
		tier = "reason"
	}
	return StageDecision{
		Action: ActionSquad,
		Tier:   tier,
		Phase:  phase,
		Round:  round,
		Note:   "workbench phase=" + phase,
	}
}

func (WorkbenchPolicy) ComputeQuota(_ context.Context, st TaskSnapshot, cfg CommanderConfig) int {
	capQ := st.Concurrency.MaxOperatorsPerTask
	if capQ <= 0 {
		capQ = 8
	}
	if cfg.MaxOperatorsPerChallenge > 0 && capQ > cfg.MaxOperatorsPerChallenge && st.Concurrency.MaxOperatorsPerTask <= 0 {
		capQ = cfg.MaxOperatorsPerChallenge
	}
	if capQ > PlanMaxOperators {
		capQ = PlanMaxOperators
	}
	// If awaiting review or accepted, no active workers needed.
	if st.Deliverable.Status == board.DelivAccepted || st.Deliverable.Status == board.DelivAwaitingReview {
		return 0
	}
	// In single-writer verification phase, keep lean (1 verifier + optional reader).
	if st.Deliverable.Status == board.DelivChecking {
		return min(capQ, 2)
	}
	// Explore wave on a fresh workspace starts with up to min(capQ, 4) staged
	// read-only discovery + 1 writer; subsequent waves scale smoothly with
	// remaining checklist items while always capping concurrency cleanly.
	if st.CompletedOps == 0 {
		if capQ >= 4 {
			return min(capQ, 4)
		}
		return capQ
	}
	openItems := st.Checklist.Pending + st.Checklist.Testing
	if openItems > 0 {
		q := openItems + 1 // 1 writer + open read-only partitions
		if q > capQ {
			q = capQ
		}
		return q
	}
	if st.NoProgress >= 2 {
		return 1
	}
	if capQ > 2 {
		return min(capQ, 3)
	}
	return capQ
}

func (WorkbenchPolicy) SelectTier(role string, st TaskSnapshot, dec StageDecision) string {
	if !st.Pack.RoleBasedTier {
		if dec.Tier != "" {
			return dec.Tier
		}
		return "code"
	}
	switch strings.ToLower(strings.TrimSpace(role)) {
	case "scout", "triage":
		return "fast"
	case "planner", "council", RoleVerifier, RoleNeuroSym:
		return "reason"
	default:
		return "code"
	}
}

func (WorkbenchPolicy) EvaluateSlice(_ context.Context, st TaskSnapshot) (SliceAction, string) {
	// Authoritative acceptance gate: accepted deliverable closes the task cleanly.
	if st.Deliverable.LatestVersion > 0 {
		switch st.Deliverable.Status {
		case board.DelivAccepted:
			return SliceComplete, "交付版本已通过必需检查并确认验收"
		case board.DelivAwaitingReview:
			return SliceAwait, "自动校验已通过，等待人工确认交付或退回修订"
		}
	}
	// Hard safety duration ceiling.
	if st.Concurrency.MaxTaskDurationMin > 0 {
		limit := time.Duration(st.Concurrency.MaxTaskDurationMin) * time.Minute
		if st.Elapsed >= limit {
			return SliceAwait, "已达到单任务配置最长时长上限，暂停等待人工处理"
		}
	}
	// Respect WFA 4-round rotation only when waiting peers exist and slice_mode is escalating_rounds.
	if st.Concurrency.SliceMode == mission.SliceEscalatingRounds && st.WaitingPeers && st.RunningOps == 0 && st.NoOutputWaves >= 2 {
		return SliceRotate, "连续两轮无新产出，让出并发槽位轮转"
	}
	return SliceContinue, ""
}

func (WorkbenchPolicy) StragglerTimeout(st TaskSnapshot, _ float64) time.Duration {
	if st.Concurrency.SliceMode == mission.SliceLongSession {
		return 30 * time.Minute
	}
	return 15 * time.Minute
}

func (WorkbenchPolicy) RequireVerification(_ TaskSnapshot) bool {
	return true
}
