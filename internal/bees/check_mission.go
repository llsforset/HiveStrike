package bees

import (
	"context"
	"fmt"
	"strings"
)

// What a bee sent to check a conclusion of another bee is told.
//
// A conclusion that matters — where a vulnerability is, where a flag may be,
// that a road is dead — is worth what its evidence is worth. The queen may
// send a bee to check one, and before the bee was given one sentence: "Do
// what the bee did again from its evidence and report whether it holds". It
// named no evidence, said nothing of how the other bee reasoned, and said
// nothing of how to tell a check that confirms a conclusion from one that
// does not; so no check could be read by the engine, and a conclusion that
// was refuted went on standing on the board.
//
// From here on the mission of a check is written by the engine from the
// board, and holds what a check needs:
//
//   - the conclusion as it stands, its title and its summary, and the id of
//     the artifact that holds its evidence. How the other bee reasoned is
//     not on the board and is not given: the bee reads the evidence and does
//     the work over itself.
//   - how to say what it found: a fact of kind "verification" that rests on
//     the conclusion, its title starting with board.CheckHolds when the
//     conclusion stands and with board.CheckRefuted when it does not.
//
// The line of the queen's plan is kept at the start of the mission, so that
// the room and the board say which conclusion is being checked.

// checkMission is the mission of a bee sent to check the conclusion claim:
// the queen's line, then what the check needs.
func (sr *SwarmRunner) checkMission(ctx context.Context, challengeID, claimID, queenLine string) string {
	var sb strings.Builder
	sb.WriteString(queenLine)
	sb.WriteString("\n\n### CHECK THIS CONCLUSION YOURSELF\n")
	claim, err := sr.board.FactOf(ctx, challengeID, claimID)
	if err != nil || claim == nil {
		// The conclusion is not on the board. The queen's line still names it
		// by its title and its summary, which is all the bee can be given.
		sb.WriteString("The conclusion " + claimID + " is not on the board any more: there is nothing to check. Say so in your final answer and stop.\n")
		return sb.String()
	}
	fmt.Fprintf(&sb, "The conclusion %s, by %s: %s — %s\n", claim.ID, claim.CreatorBee, claim.Title, claim.Summary)
	if claim.EvidenceArtifactID != "" {
		fmt.Fprintf(&sb, "The evidence it rests on is the artifact %s: read it with read_artifact.\n", claim.EvidenceArtifactID)
	} else {
		sb.WriteString("It rests on no artifact: all it says is its title and its summary.\n")
	}
	sb.WriteString(`You check it and do nothing else: you hold no lead and you open none.
Make up your own mind from the evidence and from doing the work over yourself. Do not go by how sure the other bee sounded, and do not take its word for what the evidence shows.
When you have checked it, say what you found in your final answer as ONE fact of kind "verification" whose based_on holds ` + claim.ID + `:
- when the conclusion stands, its title starts with "` + checkHolds + `" and its summary says what you did and saw;
- when it does not stand, its title starts with "` + checkRefuted + `" and its summary says what you did and saw that shows it wrong.
Give that fact the artifact of the output that shows what you saw.
`)
	return sb.String()
}

// checkClaimID is the id of the conclusion a queen's line sends a bee to
// check: the word after the words that mark a check, up to the first space or
// bracket. Empty when the line checks nothing.
func checkClaimID(line string) string {
	i := strings.Index(line, checkWords)
	if i < 0 {
		return ""
	}
	rest := line[i+len(checkWords):]
	if j := strings.IndexAny(rest, " ("); j >= 0 {
		rest = rest[:j]
	}
	return strings.TrimSpace(rest)
}
