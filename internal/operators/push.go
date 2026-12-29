package operators

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"github.com/llsforset/blacklance/internal/board"
)

// What the board says while a operator is working, handed to it through its inbox.

// boardNewsFor is what a working operator is told of the board between two model
// calls: a record that rests on one the operator has read was written since it
// left, or since it was last told. A operator that asked for the lead it holds
// and hears that another gave up on it stops following it; one that hears
// something came out of what it read goes on from there.
//
// Each record is handed over once. What was linked before the operator's first
// step is not news to it: it read the board when it left. With the
// board-read switch off a operator is told nothing here, as it was before.
func (sr *SquadRunner) boardNewsFor(operatorID, challengeID string) func() string {
	if !sr.features.BoardRead {
		return nil
	}
	ctx := context.Background()
	var mu sync.Mutex
	var toldTo int64
	untold := true
	return func() string {
		mu.Lock()
		defer mu.Unlock()
		if untold {
			// The operator read the board when it left, before it was first asked.
			// What was linked by then it has seen.
			last, err := sr.board.LastLinkID(ctx)
			if err != nil {
				return ""
			}
			toldTo = last
			untold = false
			return ""
		}
		grown, err := sr.board.GrownFrom(ctx, operatorID, challengeID, toldTo)
		if err != nil {
			return ""
		}
		// What the board holds now. The cursor moves to it whatever is said:
		// a link that is news of nobody is not news later either.
		upto, err := sr.board.LastLinkID(ctx)
		if err != nil {
			return ""
		}
		if upto < toldTo {
			upto = toldTo
		}
		// Whether the lead the operator holds came to rest on nothing since it was
		// last told: another operator checked the conclusion the lead grew out of,
		// and refuted it. That is news of its own work, said as such.
		own, err := sr.leadUnderminedSince(ctx, operatorID, challengeID, toldTo, upto)
		if err != nil || (len(grown) == 0 && own == "") {
			return ""
		}
		toldTo = upto
		var sb strings.Builder
		sb.WriteString("[BLACKBOARD. What was written since your last step that rests on a record you have read. Read the board (board_read) for the whole of it.]\n")
		for _, g := range grown {
			fmt.Fprintf(&sb, "* %s rests on %s", sr.board.RecordLabel(ctx, g.RecordRef, challengeID), sr.board.RecordLabel(ctx, g.RestsOn, challengeID))
			if g.Why != "" {
				fmt.Fprintf(&sb, ": %s", g.Why)
			}
			sb.WriteString("\n")
		}
		sb.WriteString(own)
		return board.RedactFlags(sb.String())
	}
}

// leadUnderminedSince is what a operator is told when, between two links of the
// board, the lead it holds came to rest on a conclusion another operator refuted.
// The check is a fact that rests on the conclusion, joined by a link of the
// board; its id says when it was written. Nothing is said when the operator holds
// no lead, or when the refutation was written before the operator's last step.
func (sr *SquadRunner) leadUnderminedSince(ctx context.Context, operatorID, challengeID string, after, upto int64) (string, error) {
	lead, err := sr.board.LeadHeldBy(ctx, operatorID)
	if err != nil || lead == "" {
		return "", err
	}
	refuted, err := sr.board.LeadRestsOnRefutedSince(ctx, challengeID, lead, after, upto)
	if err != nil || !refuted {
		return "", err
	}
	return fmt.Sprintf("* The lead you hold (%s) grew out of a conclusion another operator checked and REFUTED. It is no basis for your work: do not go on following it. Record what you tried as a dead end, and take another lead or open one of your own.\n", lead), nil
}
