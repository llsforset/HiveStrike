package arena

import (
	"context"
	"errors"

	"github.com/llsforset/HiveStrike/internal/board"
)

// ErrNotSelected is what a selection answers for a challenge that was not
// selected: the engine was told to work on some challenges of a range and on
// no other, and nothing may be done with any other.
var ErrNotSelected = errors.New("this challenge is not among the selected ones")

// Only answers a range that is the one it wraps, for the challenges whose ids
// are selected and for no other. A run on a range of dozens of challenges can
// be made on one of them: the list holds the selected challenges only, and
// nothing can be started, stopped, submitted to or asked a hint of on any
// other. What the range is otherwise is kept: the engine asks a range for
// optional interfaces (the platform a ledger submits through, whether a wrong
// submission costs score), and the selection answers those as the range does.
//
// An empty selection is no selection: the range is answered as it is.
func Only(rng Range, ids []string) Range {
	kept := make(map[string]bool, len(ids))
	for _, id := range ids {
		if id != "" {
			kept[id] = true
		}
	}
	if len(kept) == 0 {
		return rng
	}
	sel := &selection{rng: rng, ids: kept}
	// A range where a wrong submission costs score is one still. The engine
	// submits nothing on sight on such a range, so the selection says so too;
	// a range where it costs nothing is not made to say it does.
	var out Range = sel
	if _, ok := rng.(Penalises); ok {
		out = &penalisingSelection{selection: sel}
	}
	// The ledger submits flags through the older interface of a platform.
	// The selection is that too when the range is one, for the selected
	// challenges only.
	if c, ok := rng.(Client); ok {
		out = &selectionClient{sel: sel, Range: out, Client: c}
	}
	return out
}

// selection is a range seen through the challenges selected of it. It is the
// platform a ledger submits through when the range is one: that interface is
// answered for the selected challenges only, so a flag of no other reaches
// the range through it.
type selection struct {
	rng Range
	ids map[string]bool
}

func (s *selection) selected(id string) error {
	if s.ids[id] {
		return nil
	}
	return ErrNotSelected
}

func (s *selection) List(ctx context.Context) ([]ChallengeInfo, error) {
	chals, err := s.rng.List(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]ChallengeInfo, 0, len(chals))
	for _, ci := range chals {
		if s.ids[ci.ID] {
			out = append(out, ci)
		}
	}
	return out, nil
}

func (s *selection) StartChallenge(ctx context.Context, id string) ([]string, error) {
	if err := s.selected(id); err != nil {
		return nil, err
	}
	return s.rng.StartChallenge(ctx, id)
}

func (s *selection) StopChallenge(ctx context.Context, id string) error {
	if err := s.selected(id); err != nil {
		return err
	}
	return s.rng.StopChallenge(ctx, id)
}

func (s *selection) Submit(ctx context.Context, id, flag string) (Verdict, error) {
	if err := s.selected(id); err != nil {
		return Verdict{}, err
	}
	return s.rng.Submit(ctx, id, flag)
}

func (s *selection) UnlockHint(ctx context.Context, id string) (string, error) {
	if err := s.selected(id); err != nil {
		return "", err
	}
	return s.rng.UnlockHint(ctx, id)
}

func (s *selection) PollOperatorMessages(ctx context.Context) ([]OperatorMessage, error) {
	return s.rng.PollOperatorMessages(ctx)
}

func (s *selection) Capabilities() Capabilities { return s.rng.Capabilities() }

// selectionClient is the older interface of a platform, for the selected
// challenges only. The ledger submits flags through it. A range that is not
// a platform has none of it: the engine then submits nothing through a
// ledger, as for any range that is no platform. The range it answers as a
// range is the selection, with what the range is otherwise kept.
type selectionClient struct {
	sel *selection
	Range
	Client
}

// PollOperatorMessages is named by the range's interface and by the
// platform's. The range's is answered: the messages are the range's, and the
// same call.
func (c *selectionClient) PollOperatorMessages(ctx context.Context) ([]OperatorMessage, error) {
	return c.Range.PollOperatorMessages(ctx)
}

// WrongSubmissionsCost says what the range says. It is named here as well
// because the range's answer of it is behind the embedded interface, which
// carries the methods of a range and no other.
func (c *selectionClient) WrongSubmissionsCost() bool {
	p, ok := c.Range.(Penalises)
	return ok && p.WrongSubmissionsCost()
}

func (c *selectionClient) ListChallenges(ctx context.Context) ([]board.Challenge, error) {
	chals, err := c.Client.ListChallenges(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]board.Challenge, 0, len(chals))
	for _, ch := range chals {
		if c.sel.ids[ch.ID] {
			out = append(out, ch)
		}
	}
	return out, nil
}

func (c *selectionClient) SubmitFlag(ctx context.Context, id, flag string) (bool, string, error) {
	if err := c.sel.selected(id); err != nil {
		return false, "", err
	}
	return c.Client.SubmitFlag(ctx, id, flag)
}

func (c *selectionClient) UnlockHint(ctx context.Context, id string) (string, error) {
	if err := c.sel.selected(id); err != nil {
		return "", err
	}
	return c.Client.UnlockHint(ctx, id)
}

// penalisingSelection is a selection of a range where a wrong or repeated
// submission lowers the score.
type penalisingSelection struct {
	*selection
}

func (s *penalisingSelection) WrongSubmissionsCost() bool { return true }
