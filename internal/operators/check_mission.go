package operators

import (
	"context"
	"fmt"
	"strings"
)

// What a operator sent to check a conclusion of another operator is told.
//
// A conclusion that matters — where a vulnerability is, where a flag may be,
// that a road is dead — is worth what its evidence is worth. The commander may
// send a operator to check one, and before the operator was given one sentence: "Do
// what the operator did again from its evidence and report whether it holds". It
// named no evidence, said nothing of how the other operator reasoned, and said
// nothing of how to tell a check that confirms a conclusion from one that
// does not; so no check could be read by the engine, and a conclusion that
// was refuted went on standing on the board.
//
// From here on the mission of a check is written by the engine from the
// board, and holds what a check needs:
//
//   - the conclusion as it stands, its title and its summary, and the id of
//     the artifact that holds its evidence. How the other operator reasoned is
//     not on the board and is not given: the operator reads the evidence and does
//     the work over itself.
//   - how to say what it found: a fact of kind "verification" that rests on
//     the conclusion, its title starting with board.CheckHolds when the
//     conclusion stands and with board.CheckRefuted when it does not.
//
// The line of the commander's plan is kept at the start of the mission, so that
// the room and the board say which conclusion is being checked.

const blindCheckWords = "BLIND CHECK "

// checkMission is the mission of a operator sent to check the conclusion claim:
// the commander's line, then what the check needs. When commanderLine uses
// blindCheckWords ("BLIND CHECK "), the mission runs in WFA-derived blind
// independent verification mode: the original author's verdict and summary are
// intentionally withheld to prevent anchoring/sycophancy bias.
func (sr *SquadRunner) checkMission(ctx context.Context, challengeID, claimID, commanderLine string) string {
	if strings.Contains(commanderLine, blindCheckWords) {
		return sr.checkBlindMission(ctx, challengeID, claimID, commanderLine)
	}
	var sb strings.Builder
	sb.WriteString(commanderLine)
	sb.WriteString("\n\n### CHECK THIS CONCLUSION YOURSELF\n")
	claim, err := sr.board.FactOf(ctx, challengeID, claimID)
	if err != nil || claim == nil {
		// The conclusion is not on the board. The commander's line still names it
		// by its title and its summary, which is all the operator can be given.
		sb.WriteString("The conclusion " + claimID + " is not on the board any more: there is nothing to check. Say so in your final answer and stop.\n")
		return sb.String()
	}
	fmt.Fprintf(&sb, "The conclusion %s, by %s: %s — %s\n", claim.ID, claim.CreatorOperator, claim.Title, claim.Summary)
	if claim.EvidenceArtifactID != "" {
		fmt.Fprintf(&sb, "The evidence it rests on is the artifact %s: read it with read_artifact.\n", claim.EvidenceArtifactID)
	} else {
		sb.WriteString("It rests on no artifact: all it says is its title and its summary.\n")
	}
	sb.WriteString(`You check it and do nothing else: you hold no lead and you open none.
Make up your own mind from the evidence and from doing the work over yourself. Do not go by how sure the other operator sounded, and do not take its word for what the evidence shows.
When you have checked it, say what you found in your final answer as ONE fact of kind "verification" whose based_on holds ` + claim.ID + `:
- when the conclusion stands, its title starts with "` + checkHolds + `" and its summary says what you did and saw;
- when it does not stand, its title starts with "` + checkRefuted + `" and its summary says what you did and saw that shows it wrong.
Give that fact the artifact of the output that shows what you saw.
`)
	return sb.String()
}

// checkBlindMission hides the prior operator's conclusion summary and author so
// the Verifier recomputes / re-tests purely from raw evidence or the live target
// before comparing against the original claim.
func (sr *SquadRunner) checkBlindMission(ctx context.Context, challengeID, claimID, commanderLine string) string {
	var sb strings.Builder
	sb.WriteString(commanderLine)
	sb.WriteString("\n\n### BLIND INDEPENDENT VERIFICATION (PRIOR VERDICT WITHHELD)\n")
	claim, err := sr.board.FactOf(ctx, challengeID, claimID)
	if err != nil || claim == nil {
		sb.WriteString("The target record " + claimID + " is no longer on the board: note this in your final answer and stop.\n")
		return sb.String()
	}
	fmt.Fprintf(&sb, "Target record to independently verify: %s (kind=%s, scope=%q).\n", claim.ID, claim.Kind, claim.Title)
	sb.WriteString("The prior operator's reasoning and verdict are INTENTIONALLY WITHHELD to prevent anchoring bias.\n")
	if claim.EvidenceArtifactID != "" {
		fmt.Fprintf(&sb, "Raw primary evidence artifact: %s (inspect via read_artifact, and independently re-verify against the primary source files or live target).\n", claim.EvidenceArtifactID)
	} else {
		sb.WriteString("No raw artifact was attached: independently verify directly against the primary workspace files or live target.\n")
	}
	sb.WriteString(`Independently derive your own result from scratch using primary records/observations ONLY.
After you reach your own independent conclusion, compare it with the target record scope and report ONE fact of kind "verification" whose based_on holds ` + claim.ID + ` (include "[BLIND]" in the title):
- if your independent work confirms it, start title with "` + checkHolds + ` [BLIND]" and cite a verbatim_quote + artifact_id of what you observed;
- if your independent work contradicts or refutes it, start title with "` + checkRefuted + ` [BLIND]" and cite a verbatim_quote + artifact_id proving the correct value/behavior.
`)
	return sb.String()
}

// checkClaimID is the id of the conclusion a commander's line sends a operator to
// check: the word after the words that mark a check, up to the first space or
// bracket. Empty when the line checks nothing.
func checkClaimID(line string) string {
	for _, marker := range []string{blindCheckWords, checkWords} {
		if i := strings.Index(line, marker); i >= 0 {
			rest := line[i+len(marker):]
			if j := strings.IndexAny(rest, " ("); j >= 0 {
				rest = rest[:j]
			}
			return strings.TrimSpace(rest)
		}
	}
	return ""
}
