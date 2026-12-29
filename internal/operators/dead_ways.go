package operators

import (
	"context"
	"fmt"
	"strings"
)

// deadWaysNote is what a operator is told in its mission of the methods that were
// found dead on its challenge, and of how many operators ran there before it.
// Empty for a challenge nothing was found dead on.
//
// The board says the same when the operator reads it. The mission says it too,
// because the operators of the second real run read the board and went and did
// what it said was dead: the mission is what a operator is sent at, and it is read
// first.
//
// A scout is told too. It is the first operator of a challenge and then there is
// nothing to say; but a challenge is scouted again after its target was
// reset, and what was found dead before is no less dead on the new target
// for being unsaid.
func (sr *SquadRunner) deadWaysNote(ctx context.Context, challengeID string, _ OperatorRole) string {
	ways, err := sr.board.DeadWays(ctx, challengeID)
	if err != nil || len(ways) == 0 {
		return ""
	}
	// The operators that ended on this challenge before this one left. The run of
	// the operator being sent is not written yet.
	before := 0
	if runs, err := sr.board.OperatorRunsOf(ctx, challengeID); err == nil {
		before = len(runs)
	}
	// The most recent methods, and no more than a mission can hold.
	shown := ways
	if len(shown) > maxDeadWaysInMission {
		shown = shown[:maxDeadWaysInMission]
	}
	lines := make([]string, 0, len(shown))
	for _, w := range shown {
		line := "- " + w.Method
		if w.Scope != "" {
			line += " (tried: " + w.Scope + ")"
		}
		if w.Why != "" {
			line += ": " + w.Why
		}
		lines = append(lines, line)
	}
	if before == 0 {
		// A method can be on the board with no run to its name: the
		// operator's hint names methods not to retry, or the board was
		// written by hand. It is no less dead for that.
		return " These methods were found dead on this challenge; do not take them, take another:" +
			strings.Join(append([]string{"\n"}, lines...), "\n")
	}
	noun := "operators"
	if before == 1 {
		noun = "operator"
	}
	return fmt.Sprintf(" Before you, %d %s ran on this challenge and found these methods dead; do not take them again, take another:%s",
		before, noun, strings.Join(append([]string{"\n"}, lines...), "\n"))
}

// maxDeadWaysInMission is how many dead methods a mission names. The board
// holds them all.
const maxDeadWaysInMission = 6
