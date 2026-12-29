package tsecbench

import (
	"context"
	"errors"

	"github.com/llsforset/blacklance/internal/arena"
	"github.com/llsforset/blacklance/internal/board"
)

// The engine's ledger and commander speak to a platform through arena.Client:
// a submission is accepted or not, with an error when no answer arrived.
// This file is the bridge from the adapter's verdicts to that language. The
// calls themselves are in calls.go; nothing is asked of the platform here
// that Submit, UnlockHint and List do not already ask.

// errRetry is what a submission answers when the platform gave no usable
// answer. The ledger keeps the flag as pending and asks again.
var errRetry = errors.New("the platform did not answer the submission")

// ListChallenges is what the ledger and the page read as the challenge list.
// Only a range with nothing to start is listed here; a range with a lifecycle
// is read through the coordinator, which alone makes those calls.
func (c *Client) ListChallenges(ctx context.Context) ([]board.Challenge, error) {
	chals, err := c.List(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]board.Challenge, 0, len(chals))
	for _, ci := range chals {
		endpoints := ci.Endpoints
		if endpoints == nil {
			endpoints = []string{}
		}
		out = append(out, board.Challenge{
			ID: ci.ID, Title: ci.Title, Description: ci.Description,
			TargetEndpoints: endpoints, BasePoints: ci.Points,
		})
	}
	return out, nil
}

// SubmitFlag is the ledger's view of a submission. The verdicts mean:
//
//   - accepted: the platform took the flag.
//   - refused: a wrong flag. The ledger keeps it as rejected and never sends
//     it again, since a wrong submission is written as costing score.
//   - duplicate: the platform already holds this flag. It is a flag that was
//     accepted before, so it is answered as accepted: a challenge must not
//     stay open because its own flag was sent twice.
//   - retry: no usable answer. The flag stays pending on the ledger and is
//     sent again later.
func (c *Client) SubmitFlag(ctx context.Context, challengeID, flag string) (bool, string, error) {
	v, err := c.Submit(ctx, challengeID, flag)
	switch {
	case errors.Is(err, arena.ErrTaskOver), errors.Is(err, arena.ErrNoTask):
		// The task is over. Nothing more can be scored, so there is nothing
		// left to retry: the flag is recorded and the run ends.
		return false, "task over: " + err.Error(), nil
	}
	if err != nil {
		return false, v.Note, err
	}
	switch v.Code {
	case arena.VerdictAccepted, arena.VerdictDuplicate:
		return true, v.Note, nil
	case arena.VerdictRefused:
		return false, v.Note, nil
	}
	// VerdictRetry and no verdict at all: the ledger asks again.
	return false, v.Note, errRetry
}

var _ arena.Client = (*Client)(nil)

var _ arena.Range = (*Client)(nil)
