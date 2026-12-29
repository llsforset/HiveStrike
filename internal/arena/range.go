package arena

import (
	"context"
	"errors"
)

// This file is the line between the engine and a range. The engine (the
// commander, the operators, the blackboard and the fence) is written once; everything
// that differs between ranges is behind Range. A new range is a package that
// implements it and one line in app.Wire.
//
// The client of the Alibaba competition has become AliCTF; the built-in
// testbed implements the same interface; TSecBench lives in
// internal/arena/tsecbench.

// ErrUnsupported is what a range answers to a call it has no endpoint for.
// A range without hints answers it from Hint, one without operator messages
// from PollMessages.
var ErrUnsupported = errors.New("this range does not offer this call")

// ErrRangeDown is a call that did not reach the range or that the range could
// not answer (a timeout, a 5xx, a 503 "resource_unavailable"). It says
// nothing about the thing that was asked, so the caller may try again.
var ErrRangeDown = errors.New("the range did not answer")

// ErrTaskOver is the answer of a scoring task that has run out of time or was
// stopped: every call of the task answers invalid_state from then on.
var ErrTaskOver = errors.New("the scoring task has ended")

// ErrNoTask is the answer of a range that does not know the task: the token is
// missing, wrong, or belongs to no task. Nothing can be scored until it is
// fixed, so it is what -check refuses on.
var ErrNoTask = errors.New("the range does not know this task (check the token)")

// ErrQueueFull is StartChallenge on a range whose targets are all started:
// the call is well formed and may be made again when a target is released.
var ErrQueueFull = errors.New("every target slot of the range is taken")

// ChallengeState is what the range says about the target of a challenge.
type ChallengeState string

const (
	// ChStopped is a target that is not started, or that was closed.
	ChStopped ChallengeState = "stopped"
	// ChPending is a target that is starting and has no address yet.
	ChPending ChallengeState = "pending"
	// ChRunning is a target with an address a operator can reach.
	ChRunning ChallengeState = "available"
	// ChStopping is a target that is being closed.
	ChStopping ChallengeState = "stop_pending"
)

// VerdictCode is what one submission of a flag came to.
type VerdictCode string

const (
	// VerdictAccepted: the range took the flag and counted it.
	VerdictAccepted VerdictCode = "accepted"
	// VerdictRefused: the range judged the flag and it is not one of the
	// challenge's flags. It is never sent again.
	VerdictRefused VerdictCode = "refused"
	// VerdictDuplicate: the range already counted this flag. It is as good
	// as accepted and is not sent again.
	VerdictDuplicate VerdictCode = "duplicate"
	// VerdictRetry: the range did not judge the flag. It stays on the ledger
	// and is sent again later.
	VerdictRetry VerdictCode = "retry"
)

// Verdict is the range's answer to one submission.
type Verdict struct {
	Code VerdictCode
	// Points is what this submission earned. Zero for anything but accepted.
	Points int
	// Note is the range's own words, kept for the ledger and the log.
	Note string
}

// ChallengeInfo is what a range knows about a challenge: its identity and its
// progress. It never carries the engine's own columns (status, track,
// clocks), which belong to the commander and the board.
type ChallengeInfo struct {
	ID          string
	Title       string
	Description string
	// Difficulty is the range's grade of the challenge in the range's own
	// words ("easy", "medium", "hard"). It is a hint for the commander's
	// classification and never replaces it.
	Difficulty string
	Level      int
	Points     int
	// FlagCount is how many flags the challenge has; FlagsAccepted how many
	// the range has counted.
	FlagCount     int
	FlagsAccepted int
	Completed     bool
	State         ChallengeState
	// Endpoints holds the target addresses while the target runs; the
	// coordinator writes them into the challenge row and the scope.
	Endpoints []string
	// TaskKind names the task mode or custom mission pack slug ("ctf",
	// "pentest", "audit", "workflow", "workbench", etc.).
	TaskKind string
	// WritePolicy declares the explicit write concurrency policy for this task
	// (e.g. "single_writer_copy_on_write" or "parallel_orthogonal").
	WritePolicy string
	// WorkspaceDir optionally points at an existing local directory (e.g. a
	// source repo to audit or a local workflow folder).
	WorkspaceDir string
}

// Capabilities says which calls a range has.
type Capabilities struct {
	// Lifecycle: targets are started and stopped. Without it the list carries
	// the addresses and nothing is ever started.
	HasLifecycle bool
	// TracksProgress: the range says of each challenge how far it is, in
	// FlagCount and FlagsAccepted, and Completed when nothing is left to do.
	// The engine reads the list and marks a challenge the range says is
	// complete as solved. A range with a lifecycle tracks progress; so does a
	// penetration test, where what is counted is the goals of a target.
	TracksProgress bool
	// NoFlags: the range has no flag. Nothing is submitted anywhere, no operator
	// is offered submit_flag, and what ends a challenge is what the range
	// says of it. The zero value says the range takes flags, as every range
	// did before this field.
	NoFlags bool
	// MultiFlag: a challenge has several flags and is complete only when the
	// range says so.
	MultiFlag   bool
	HasHints    bool
	HasMessages bool
	// MaxStarted is the most targets that may run at once. Zero means no limit.
	MaxStarted int
	// Timed says the scoring task ends at a deadline, after which the range
	// takes no more answers. How long the task lasts is the configuration's
	// (task_deadline): the document says nothing about when the platform
	// created the task, so the engine counts from its own start.
	Timed bool
}

// Range is what a range offers the engine. Every range answers them; one
// whose targets need no lifecycle answers StartChallenge and StopChallenge
// without a call. UnlockHint and PollOperatorMessages answer
// ErrUnsupported where the range has no such endpoint; their names are the
// ones Client has always had, so a range that already was a Client needs no
// second spelling of them.
type Range interface {
	// List answers the challenges of the task with their progress. It is the
	// range's truth: the engine reconciles what it believes with it.
	List(ctx context.Context) ([]ChallengeInfo, error)
	// StartChallenge starts the target of a challenge and answers its
	// addresses. It is idempotent: a target that already runs answers its
	// addresses again.
	StartChallenge(ctx context.Context, id string) ([]string, error)
	// StopChallenge closes the target of a challenge and releases it. It is
	// idempotent.
	StopChallenge(ctx context.Context, id string) error
	// Submit sends one flag and answers what the range made of it.
	Submit(ctx context.Context, id, flag string) (Verdict, error)
	// UnlockHint answers the hint of a challenge, or ErrUnsupported. A hint
	// may cost score; the coordinator decides whether it is ever asked for.
	UnlockHint(ctx context.Context, id string) (string, error)
	// PollOperatorMessages answers the operator messages the range holds, or
	// ErrUnsupported.
	PollOperatorMessages(ctx context.Context) ([]OperatorMessage, error)
	Capabilities() Capabilities
}

// Penalises is implemented by a range where a wrong or repeated submission
// lowers the score. The coordinator then does not submit a flag on sight.
type Penalises interface {
	WrongSubmissionsCost() bool
}
