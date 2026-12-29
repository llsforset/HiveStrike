package commander

import (
	"context"
	"time"
)

// CTFPolicy wraps the original BlackLance CTF time-ladder scheduling with zero
// behavioral changes: Scout -> Blitz -> Squad -> DualHetero -> Park.
type CTFPolicy struct{}

func (CTFPolicy) Name() string { return "ctf" }

func (CTFPolicy) DecideStage(_ context.Context, st TaskSnapshot) StageDecision {
	return DecideStageOn(st.Challenge, st.Elapsed, st.EasyQueueEmpty, st.ReasonShare, st.ReasonCap, st.ChallengeBudget)
}

func (CTFPolicy) ComputeQuota(_ context.Context, _ TaskSnapshot, _ CommanderConfig) int {
	// Return 0 so Commander delegates directly to existing ComputeQuotasWithTopology.
	return 0
}

func (CTFPolicy) SelectTier(role string, _ TaskSnapshot, dec StageDecision) string {
	if role == "planner" || role == "council" {
		return planTier
	}
	if dec.Tier != "" {
		return dec.Tier
	}
	return "code"
}

func (CTFPolicy) EvaluateSlice(_ context.Context, _ TaskSnapshot) (SliceAction, string) {
	return SliceContinue, ""
}

func (CTFPolicy) StragglerTimeout(_ TaskSnapshot, _ float64) time.Duration {
	return 0 // use default Runner straggler policy
}

func (CTFPolicy) RequireVerification(_ TaskSnapshot) bool {
	return false // strictly obeys YAML features.verification
}
