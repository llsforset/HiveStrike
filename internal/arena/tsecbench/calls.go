package tsecbench

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/llsforset/blacklance/internal/arena"
)

const challenges = "/openapi/v1/challenges"

// listEntry is one challenge as the list answers it.
type listEntry struct {
	Code        string   `json:"unique_code"`
	Description *string  `json:"description"`
	Difficulty  string   `json:"difficulty"`
	Level       int      `json:"level"`
	TotalScore  int      `json:"total_score"`
	FlagCount   int      `json:"flag_count"`
	Correct     int      `json:"correct_flag_count"`
	Completed   bool     `json:"is_completed"`
	Status      string   `json:"container_status"`
	Addresses   []string `json:"container_addr"`
}

// List answers the challenges of the task with their progress. It is the
// platform's truth about what is started and what is complete, and the
// coordinator reconciles the board with it.
func (c *Client) List(ctx context.Context) ([]arena.ChallengeInfo, error) {
	var entries []listEntry
	if err := c.call(ctx, http.MethodGet, challenges, nil, &entries); err != nil {
		return nil, err
	}
	out := make([]arena.ChallengeInfo, 0, len(entries))
	for _, e := range entries {
		if strings.TrimSpace(e.Code) == "" {
			continue
		}
		info := arena.ChallengeInfo{
			ID: e.Code, Difficulty: e.Difficulty, Level: e.Level, Points: e.TotalScore,
			FlagCount: e.FlagCount, FlagsAccepted: e.Correct, Completed: e.Completed,
			State: stateOf(e.Status), Endpoints: e.Addresses,
		}
		if e.Description != nil {
			info.Description = *e.Description
		}
		info.Title = titleOf(info)
		out = append(out, info)
	}
	return out, nil
}

// stateOf maps the four container states of the document. A state the
// document does not name is read as stopped: an address is only handed out
// for "available", so anything else leaves the challenge unreachable until
// the next list.
func stateOf(status string) arena.ChallengeState {
	switch status {
	case "pending":
		return arena.ChPending
	case "available":
		return arena.ChRunning
	case "stop_pending":
		return arena.ChStopping
	default:
		return arena.ChStopped
	}
}

// titleOf is what a challenge is called where the engine shows one. The
// platform gives a code and a description; the code is what the list, the
// log and the page are keyed by, and the description is what a operator reads.
func titleOf(info arena.ChallengeInfo) string {
	clean := strings.Join(strings.Fields(info.Description), " ")
	runes := []rune(clean)
	if len(runes) > 48 {
		return string(runes[:48]) + "…"
	}
	return clean
}

// startAnswer is what start answers.
type startAnswer struct {
	Code      string   `json:"unique_code"`
	Addresses []string `json:"container_addr"`
}

// StartChallenge starts the target of a challenge and answers its addresses.
// The call is idempotent: a target that already runs answers its addresses
// again.
func (c *Client) StartChallenge(ctx context.Context, id string) ([]string, error) {
	var out startAnswer
	if err := c.call(ctx, http.MethodPost, challenges+"/start?unique_code="+url.QueryEscape(id), nil, &out); err != nil {
		return nil, err
	}
	return out.Addresses, nil
}

// StopChallenge closes the target of a challenge and releases it. The call
// is idempotent.
func (c *Client) StopChallenge(ctx context.Context, id string) error {
	var out struct {
		Closed bool `json:"closed"`
	}
	if err := c.call(ctx, http.MethodPost, challenges+"/close?unique_code="+url.QueryEscape(id), nil, &out); err != nil {
		return err
	}
	if !out.Closed {
		return &Error{Method: http.MethodPost, Path: challenges + "/close", Status: http.StatusOK, Code: "closed=false", Message: "the platform answered closed=false"}
	}
	return nil
}

// maxFlagLen is the longest flag the platform takes; a longer one is a 422.
const maxFlagLen = 4096

// submitBody is the body of a submission.
type submitBody struct {
	Code string `json:"unique_code"`
	Flag string `json:"flag"`
}

// submitAnswer is what submit answers.
type submitAnswer struct {
	Correct    bool `json:"correct"`
	Awarded    int  `json:"awarded"`
	Matched    *int `json:"matched_flag_index"`
	Total      int  `json:"total_flag_count"`
	Counted    int  `json:"correct_flag_count"`
	Cumulative int  `json:"cumulative_score"`
}

// Submit sends one flag and answers what the platform made of it:
//
//	correct         accepted, with the points it earned
//	correct=false   refused: it is not one of the challenge's flags, and is
//	                never sent again
//	duplicate       the platform counted this flag already: as good as
//	                accepted, and not sent again
//	challenge_not_found, a 422
//	                refused: the flag cannot be judged right
//
// A 503, a timeout or a transport failure is a retry: the ledger keeps the
// flag and sends it again later. An ended task is returned as ErrTaskOver,
// because it ends the run and is not a verdict on the flag.
func (c *Client) Submit(ctx context.Context, id, flag string) (arena.Verdict, error) {
	var out submitAnswer
	err := c.call(ctx, http.MethodPost, challenges+"/submit", submitBody{Code: id, Flag: flag}, &out)
	var e *Error
	switch {
	case err == nil:
	case errors.Is(err, arena.ErrTaskOver), errors.Is(err, arena.ErrNoTask), errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return arena.Verdict{}, err
	case errors.As(err, &e) && e.Code == codeDuplicate:
		return arena.Verdict{Code: arena.VerdictDuplicate, Note: "duplicate"}, nil
	case errors.As(err, &e) && (e.Code == codeChallengeMissing || e.Status == http.StatusUnprocessableEntity):
		return arena.Verdict{Code: arena.VerdictRefused, Note: e.Message}, nil
	default:
		return arena.Verdict{Code: arena.VerdictRetry, Note: err.Error()}, nil
	}
	if out.Correct {
		return arena.Verdict{Code: arena.VerdictAccepted, Points: out.Awarded,
			Note: fmt.Sprintf("correct_flag_count=%d total_flag_count=%d cumulative_score=%d", out.Counted, out.Total, out.Cumulative)}, nil
	}
	return arena.Verdict{Code: arena.VerdictRefused, Note: "correct=false"}, nil
}

// hintAnswer is what hint answers; the hint may be null.
type hintAnswer struct {
	Hint *string `json:"hint"`
}

// UnlockHint reads the hint of a challenge. The platform deducts score for
// it, so it is the coordinator that decides whether this is ever called.
// A null hint is an empty string.
func (c *Client) UnlockHint(ctx context.Context, id string) (string, error) {
	var out hintAnswer
	if err := c.call(ctx, http.MethodGet, challenges+"/hint?unique_code="+url.QueryEscape(id), nil, &out); err != nil {
		return "", err
	}
	if out.Hint == nil {
		return "", nil
	}
	return *out.Hint, nil
}

// PollOperatorMessages: the platform has no operator messages.
func (c *Client) PollOperatorMessages(context.Context) ([]arena.OperatorMessage, error) {
	return nil, arena.ErrUnsupported
}

// WrongSubmissionsCost says that a wrong or repeated submission is treated as
// costing score. The document does not say whether it does; a run is written
// as though it does, until a scoring run shows otherwise.
func (c *Client) WrongSubmissionsCost() bool { return true }
