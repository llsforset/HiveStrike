package commander

import (
	"context"
	"strings"
	"time"

	"github.com/llsforset/blacklance/internal/board"
	"github.com/llsforset/blacklance/internal/mission"
)

// EngagementPolicy orchestrates authorized security assessments (pentest) and
// white-box source-code audits (audit) via 4 coverage-driven phases instead of
// CTF time slices:
//   - Phase 1 (mapping): map endpoints/routes/modules and build task_checklists
//   - Phase 2 (wide_hunt): parallel orthogonal hunt across uncovered items (no Blitz)
//   - Phase 3 (verify_chain): mandatory independent Verifier confirmation & chaining
//   - Phase 4 (closure): converge cleanly when checklist + verification are complete
type EngagementPolicy struct{}

func (EngagementPolicy) Name() string { return "engagement" }

func (EngagementPolicy) DecideStage(_ context.Context, st TaskSnapshot) StageDecision {
	round := st.Round
	if round <= 0 {
		round = 1
	}

	phase := "wide_hunt"
	switch {
	case st.Checklist.Total == 0 && st.CompletedOps == 0:
		phase = "mapping"
	case st.Checklist.Pending > 0 || st.Checklist.Testing > 0:
		phase = "wide_hunt"
	case st.UnverifiedCnt > 0:
		phase = "verify_chain"
	case st.Checklist.Total > 0 && st.Checklist.Pending == 0 && st.Checklist.Testing == 0 && st.UnverifiedCnt == 0 && st.CompletedOps >= 1:
		phase = "closure"
	case st.CompletedOps >= 1 && st.NoOutputWaves >= 3:
		phase = "closure"
	default:
		phase = "wide_hunt"
	}

	tier := "code"
	if phase == "verify_chain" || st.Challenge.TaskKind == board.TaskAudit {
		tier = "reason"
	}
	return StageDecision{
		Action: ActionSquad,
		Tier:   tier,
		Phase:  phase,
		Round:  round,
		Note:   "engagement phase=" + phase,
	}
}

func (EngagementPolicy) ComputeQuota(_ context.Context, st TaskSnapshot, _ CommanderConfig) int {
	capQ := st.Concurrency.MaxOperatorsPerTask
	if capQ <= 0 {
		capQ = 6
	}
	if capQ > PlanMaxOperators {
		capQ = PlanMaxOperators
	}
	// Phase 1 mapping: 1-2 focused mapping operators (no blind fan-out before map exists).
	if st.Checklist.Total == 0 && st.CompletedOps == 0 {
		if capQ >= 2 {
			return 2
		}
		return 1
	}
	// Phase 3 verification-only tail: scale to unverified items (min 1).
	if st.Checklist.Pending == 0 && st.Checklist.Testing == 0 && st.UnverifiedCnt > 0 {
		q := st.UnverifiedCnt
		if q > capQ {
			q = capQ
		}
		if q < 1 {
			q = 1
		}
		return q
	}
	// Phase 2 wide hunt: scale directly with uncovered checklist items (plus 1
	// verifier slot if unverified findings are already queued), breaking the
	// old single-URL 2-operator narrow ceiling.
	open := st.Checklist.Pending + st.Checklist.Testing
	if open > 0 {
		q := open
		if st.UnverifiedCnt >= 2 {
			q++
		}
		if q < 2 && capQ >= 2 {
			q = 2
		}
		if q > capQ {
			q = capQ
		}
		return q
	}
	// Checklist not yet populated after wave 1: allow moderate parallel hunt.
	if st.NoOutputWaves >= 2 {
		return min(capQ, 2)
	}
	return min(capQ, max(2, capQ/2))
}

func (EngagementPolicy) SelectTier(role string, st TaskSnapshot, dec StageDecision) string {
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
		if dec.Phase == "verify_chain" {
			return "reason"
		}
		return "code"
	}
}

func (EngagementPolicy) EvaluateSlice(_ context.Context, st TaskSnapshot) (SliceAction, string) {
	// Hard duration safety cap.
	if st.Concurrency.MaxTaskDurationMin > 0 {
		limit := time.Duration(st.Concurrency.MaxTaskDurationMin) * time.Minute
		if st.Elapsed >= limit {
			return SliceComplete, "已达到单任务最长评估时长上限，自动收敛并输出报告"
		}
	}
	// Clean coverage convergence: all checklist items resolved + all findings verified.
	if st.CompletedOps >= 1 && st.RunningOps == 0 && st.UnverifiedCnt == 0 {
		if st.Checklist.Total > 0 && st.Checklist.Pending == 0 && st.Checklist.Testing == 0 {
			return SliceComplete, "覆盖清单已全部完成且独立核验收敛"
		}
		if st.NoOutputWaves >= 3 {
			return SliceComplete, "连续 3 轮无新增发现或攻击面，自动收敛收尾"
		}
	}
	// Long sessions never force-park on 15m slices (preserving active tunnels/sessions).
	if st.Concurrency.SliceMode == mission.SliceLongSession {
		return SliceContinue, ""
	}
	if st.WaitingPeers && st.RunningOps == 0 && st.NoOutputWaves >= 2 {
		return SliceRotate, "连续两轮无新进展，让出并发槽位"
	}
	return SliceContinue, ""
}

func (EngagementPolicy) StragglerTimeout(st TaskSnapshot, _ float64) time.Duration {
	if st.Concurrency.SliceMode == mission.SliceLongSession {
		return 30 * time.Minute
	}
	return 15 * time.Minute
}

func (EngagementPolicy) RequireVerification(_ TaskSnapshot) bool {
	return true
}
