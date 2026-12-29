package board

import (
	"context"
	"math"
	"sort"
	"time"
)

// The order a operator is sent at the leads of its challenge. The priority of a
// signal says how strong a lead was when it was written and how long ago; how
// it went since is kept in the attempts and the links. Both are read here.

// How much the history of a lead may move its weight. The limits keep a lead
// that everybody cites from shutting out the rest, and keep a lead that failed
// often from vanishing: it is tried again once the others were.
const (
	// claimRefCap is the most that being referenced may add to a lead's
	// weight: as much again as it is on its own.
	claimRefCap = 1.0
	// claimRefStep is what each record resting on the lead adds, up to the cap.
	claimRefStep = 0.25
	// claimFailFactor is what one failed attempt multiplies the weight by.
	// Three failures bring a lead to about a third.
	claimFailFactor = 0.7
	// claimWorkedFactor is what a lead that worked once is multiplied by.
	claimWorkedFactor = 1.5
	// What the doubts of the operators multiply a lead's weight by. One operator that
	// doubts it is a doubt; several are a lead the squad does not trust.
	// The floor is the most they may take, so that a doubted lead is still
	// tried once the others were. A confirming vote adds nothing, so no operator
	// can talk a lead up.
	claimDoubtOne  = 0.6
	claimDoubtMany = 0.4
)

// ClaimSignal is a lead as the claim order sees it: the signal, its strength
// by priority, and the weight the leads are tried in.
type ClaimSignal struct {
	RankedSignal
	// ClaimWeight is the effective weight moved by the lead's history: lower
	// for every attempt that failed, higher when one worked or other records
	// rest on the lead.
	// rest on the lead, and lower when operators doubt it.
	ClaimWeight float64
}

// RankedForClaim is the open leads of a challenge in the order a operator should
// try them: strongest first, with the history of each lead taken into account.
// A lead that failed before ranks lower, one that worked ranks higher, and one
// that other records rest on ranks higher by a capped amount.
func (b *Board) RankedForClaim(ctx context.Context, challengeID string, now time.Time) ([]ClaimSignal, error) {
	sigs, err := b.ActiveSignals(ctx, challengeID, now, 0.05)
	if err != nil {
		return nil, err
	}
	out := make([]ClaimSignal, 0, len(sigs))
	for _, s := range sigs {
		weight := s.EffectiveWeight
		if standing, err := b.leadStanding(ctx, s); err == nil {
			weight *= standing
		}
		out = append(out, ClaimSignal{RankedSignal: s, ClaimWeight: weight})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].ClaimWeight > out[j].ClaimWeight })
	return out, nil
}

// leadStanding is what the history of a lead multiplies its strength by. A
// lead that was never tried, that nothing rests on and that nobody voted on
// stands at 1. The votes are kept apart from the rest: their doubts bring a
// lead down to a floor of their own, and do not give back what a failed
// attempt took.
func (b *Board) leadStanding(ctx context.Context, s RankedSignal) (float64, error) {
	h, err := b.SignalHistory(ctx, s.ID)
	if err != nil {
		return 1, err
	}
	standing := math.Pow(claimFailFactor, float64(h.Failed))
	if h.Worked {
		standing *= claimWorkedFactor
	}
	// What rests on the lead: a record whose based_on names it. A chat message
	// that names it is not a record that came out of it.
	refs, err := b.countRow(ctx, `SELECT COUNT(*) FROM links WHERE src_kind = ? AND src_id = ? AND kind = ? AND dst_kind != ?`,
		RecSignal, s.ID, LinkBasedOn, RecChat)
	if err != nil {
		return standing, err
	}
	standing *= 1 + math.Min(claimRefStep*float64(refs), claimRefCap)
	// What the operators say of the lead: a doubt is worth hearing, several are
	// worth stepping aside for. Confirming it adds nothing.
	counts, err := b.VotesOf(ctx, s.ChallengeID, signalRef(s.ID))
	if err != nil {
		return standing, err
	}
	doubt := 1.0
	if counts.Questions > 0 {
		doubt = claimDoubtOne
	}
	// More doubts do not take more: claimDoubtMany is the floor.
	if counts.Questions > 1 {
		doubt = claimDoubtMany
	}
	return standing * doubt, nil
}

// signalRef is one lead as a record a vote is on.
func signalRef(signalID string) RecordRef {
	return RecordRef{Kind: RecSignal, ID: signalID}
}
