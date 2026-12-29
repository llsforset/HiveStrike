package operators

import (
	"strings"

	"github.com/llsforset/blacklance/internal/board"
)

// What a operator is told of the other operators at work on the lead it holds. Several
// operators may work one lead, each in another way; the same way is not sent
// twice, so a operator that joins a lead is told how the others took it.

// othersOnLeadText names the operators at work on a lead other than the operator itself,
// with the approach each took, and asks for an approach of its own. Empty
// when the operator is alone on the lead.
//
// A operator that leaves with its lead already held reads this on the board it
// leaves with, under the operators at work now. A operator that takes its lead while it
// works cannot: the board it left with is from before, so the tool it takes
// the lead with says it.
func othersOnLeadText(open []board.Attempt, operatorID string) string {
	var lines []string
	for _, a := range open {
		if a.OperatorID == operatorID {
			continue
		}
		line := a.OperatorID
		if a.Role != "" {
			line = a.Role + " " + a.OperatorID
		}
		if a.Approach != "" {
			line += " (" + a.Approach + ")"
		}
		lines = append(lines, line)
	}
	if len(lines) == 0 {
		return ""
	}
	return " Other operators at work on this lead now, each with its own approach: " + strings.Join(lines, "; ") + ". Take an approach that differs from theirs."
}
