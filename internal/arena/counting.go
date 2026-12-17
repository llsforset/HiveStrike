package arena

import (
	"context"
	"strings"
	"sync/atomic"
)

// CountingClient wraps the platform client and counts what submissions did.
// The ledger keeps flags for every run on the same blackboard; this is the
// number for the run at hand.
type CountingClient struct {
	Client
	accepted   atomic.Int64
	duplicates atomic.Int64
	refused    atomic.Int64
	failed     atomic.Int64
}

func NewCountingClient(c Client) *CountingClient { return &CountingClient{Client: c} }

func (c *CountingClient) SubmitFlag(ctx context.Context, challengeID, flag string) (bool, string, error) {
	accepted, raw, err := c.Client.SubmitFlag(ctx, challengeID, flag)
	switch {
	case err != nil:
		c.failed.Add(1)
	case accepted && strings.EqualFold(strings.TrimSpace(raw), "duplicate"):
		c.duplicates.Add(1)
	case accepted:
		c.accepted.Add(1)
	default:
		c.refused.Add(1)
	}
	return accepted, raw, err
}

// Stats reports newly accepted (non-duplicate), refused and undelivered submissions.
func (c *CountingClient) Stats() (accepted, refused, failed int) {
	return int(c.accepted.Load()), int(c.refused.Load()), int(c.failed.Load())
}

// Duplicates reports submissions the platform marked as already captured.
func (c *CountingClient) Duplicates() int {
	return int(c.duplicates.Load())
}
