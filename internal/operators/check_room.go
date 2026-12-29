package operators

import (
	"context"
	"fmt"
	"strings"

	"github.com/llsforset/blacklance/internal/board"
)

// How a check of a conclusion is spoken in the room.

// The words that say in the room how a check came out.
const (
	checkSaidRefuted = "REFUTED"
	checkSaidHolds   = "STANDS"
)

// maxCheckSaidRunes is how much of what a checking operator wrote is said in the
// room: its finding, in its own words.
const maxCheckSaidRunes = 700

// sayCheckInTheRoom says in the room of the challenge, under the name of the
// operator that checked, what its checks found: which conclusion, whether it
// stands, and why. The operator wrote it on the board, as verifications that rest
// on the conclusion; the room is where the operators and the commander read what was
// said, and a conclusion that was refuted went on being built on because
// nothing was said there.
//
// A check is spoken once: the line is refused by the room when it was said
// already.
func (sr *SquadRunner) sayCheckInTheRoom(ctx context.Context, challengeID, operatorID, role string) {
	checks, err := sr.board.ChecksBy(ctx, challengeID, operatorID)
	if err != nil {
		sr.logf("[chat] the checks of %s could not be read to be said in the room: %v", operatorID, err)
		return
	}
	for _, c := range checks {
		claim, err := sr.board.FactOf(ctx, challengeID, c.Claim)
		if err != nil || claim == nil {
			continue
		}
		body := checkSaid(claim, c)
		if flagIn(body) {
			sr.logf("[chat] %s does not say in the room what its check found: the words carry a flag", operatorID)
			continue
		}
		if _, _, err := sr.board.PostMessage(ctx, board.ChatMessage{
			Channel: challengeID, AuthorOperator: operatorID, AuthorRole: role, Kind: board.MsgFinding, Body: body,
			BasedOn: []board.RecordRef{{Kind: board.RecFact, ID: c.Claim}},
		}); err != nil {
			// A line said already is refused by the room; that is not a fault.
			if err != board.ErrDuplicateMessage {
				sr.logf("[chat] the check of %s on %s was not said in the room: %v", operatorID, c.Claim, err)
			}
			continue
		}
		sr.logf("[chat] %s said of %s: %s", operatorID, c.Claim, clip(board.FirstLine(body), 160))
	}
}

// checkSaid is what one check says in the room.
func checkSaid(claim *board.Fact, c board.Check) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "I checked the conclusion %s (%s — %s). ", claim.ID, claim.Title, claim.Summary)
	switch c.State {
	case board.CheckRefutedState:
		sb.WriteString(checkSaidRefuted + ": it does not stand. " + clip(c.Title, maxCheckSaidRunes) + " " + clip(c.Summary, maxCheckSaidRunes))
	case board.CheckHoldsState:
		sb.WriteString(checkSaidHolds + ": " + clip(c.Summary, maxCheckSaidRunes))
	default:
		sb.WriteString("I could not tell. " + clip(c.Title, maxCheckSaidRunes) + " " + clip(c.Summary, maxCheckSaidRunes))
	}
	return sb.String()
}
