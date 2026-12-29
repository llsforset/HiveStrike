package app

import "time"

// deadlineMargin is how long before a task's deadline a run stops. It is
// what the engine has left to close the targets it still holds and to send
// the flags that were found last: a call made after the deadline is refused
// by the range, and a target left running holds a slot the task no longer
// uses.
const deadlineMargin = 2 * time.Minute

// runDuration is how long a run may last, given the duration the
// configuration asks for and the deadline of the task it scores on. A
// duration of zero, or none, means the run waits for a signal.
//
// The task's deadline is the outer bound whatever the configuration asks
// for: a run that outlasts its task spends operators and tokens on a task that
// takes no more answers. A range with no deadline, which is deadline <= 0,
// bounds nothing. A task shorter than the margin is run for its whole
// length: there is nothing to save a part of it for.
//
// The second answer is true when nothing bounds the run.
func runDuration(configured, deadline time.Duration) (time.Duration, bool) {
	if deadline <= 0 {
		return configured, configured <= 0
	}
	bound := deadline - deadlineMargin
	if bound <= 0 {
		bound = deadline
	}
	if configured > 0 && configured < bound {
		return configured, false
	}
	return bound, false
}
