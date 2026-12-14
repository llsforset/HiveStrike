package bees

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"github.com/llsforset/HiveStrike/internal/board"
)

// What the board says while a bee is working, handed to it through its inbox.

// boardNewsFor is what a working bee is told of the board between two model
// calls: a record that rests on one the bee has read was written since it
// left, or since it was last told. A bee that asked for the lead it holds
// and hears that another gave up on it stops following it; one that hears
// something came out of what it read goes on from there.
//
// Each record is handed over once. What was linked before the bee's first
// step is not news to it: it read the board when it left. With the
// board-read switch off a bee is told nothing here, as it was before.
func (sr *SwarmRunner) boardNewsFor(beeID, challengeID string) func() string {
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
			// The bee read the board when it left, before it was first asked.
			// What was linked by then it has seen.
			last, err := sr.board.LastLinkID(ctx)
			if err != nil {
				return ""
			}
			toldTo = last
			untold = false
			return ""
		}
		grown, err := sr.board.GrownFrom(ctx, beeID, challengeID, toldTo)
		if err != nil || len(grown) == 0 {
			return ""
		}
		toldTo = grown[len(grown)-1].Link
		var sb strings.Builder
		sb.WriteString("[BLACKBOARD. What was written since your last step that rests on a record you have read. Read the board (board_read) for the whole of it.]\n")
		for _, g := range grown {
			fmt.Fprintf(&sb, "* %s rests on %s", sr.board.RecordLabel(ctx, g.RecordRef, challengeID), sr.board.RecordLabel(ctx, g.RestsOn, challengeID))
			if g.Why != "" {
				fmt.Fprintf(&sb, ": %s", g.Why)
			}
			sb.WriteString("\n")
		}
		return board.RedactFlags(sb.String())
	}
}
