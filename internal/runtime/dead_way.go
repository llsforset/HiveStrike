package runtime

import (
	"context"
	"strings"
)

// DeadWay is a method recorded as dead on the challenge a bee is at, as the
// bash tool knows it: what was tried, how much of it, why it leads nowhere,
// and the words that tell it in a command.
type DeadWay struct {
	Method  string
	Scope   string
	Why     string
	Matches []string
}

// DeadWaysFunc answers the methods recorded as dead on the challenge of the
// tool.
type DeadWaysFunc func(ctx context.Context) []DeadWay

// SetDeadWays turns on the check of dead methods for this tool. A nil function
// turns it off.
func (b *BashTool) SetDeadWays(fn DeadWaysFunc) { b.deadWays = fn }

// deadWayRefusal says whether a command uses a method recorded as dead on the
// challenge of the tool, and answers what the bee is told when it does.
//
// A method is known in a command by the words the bee that found it wrote
// down, and only when every one of them is in the command: one word alone is
// not the method. A method with no words is not known in a command, and
// nothing is refused on a guess.
func (b *BashTool) deadWayRefusal(ctx context.Context, command string) string {
	return matchDeadWays(ctx, b.deadWays, command)
}

func matchDeadWays(ctx context.Context, fn DeadWaysFunc, command string) string {
	if fn == nil {
		return ""
	}
	low := strings.ToLower(command)
	for _, w := range fn(ctx) {
		if len(w.Matches) == 0 {
			continue
		}
		uses := true
		for _, word := range w.Matches {
			if !strings.Contains(low, strings.ToLower(word)) {
				uses = false
				break
			}
		}
		if !uses {
			continue
		}
		text := "This method was already tried on this challenge and found dead: " + w.Method
		if w.Scope != "" {
			text += " (tried: " + w.Scope + ")"
		}
		if w.Why != "" {
			text += ". " + w.Why
		}
		return text + ". Take another method. The dead methods of this challenge are on the board (board_read)."
	}
	return ""
}
