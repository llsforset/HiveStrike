package arena

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/llsforset/blacklance/internal/board"
)

type OperatorMessage struct {
	ID          string `json:"id"`
	ChallengeID string `json:"challenge_id"`
	Text        string `json:"text"`
}

type Client interface {
	ListChallenges(ctx context.Context) ([]board.Challenge, error)
	SubmitFlag(ctx context.Context, challengeID, flag string) (accepted bool, rawResp string, err error)
	UnlockHint(ctx context.Context, challengeID string) (hintText string, err error)
	PollOperatorMessages(ctx context.Context) ([]OperatorMessage, error)
}

type HTTPClient struct {
	BaseURL string
	Token   string
	HC      *http.Client
}

func NewHTTPClient(baseURL, token string) *HTTPClient {
	return &HTTPClient{
		BaseURL: strings.TrimRight(baseURL, "/"),
		Token:   token,
		HC:      &http.Client{Timeout: 15 * time.Second},
	}
}

// challengeDTO is the platform's view of a challenge. Only metadata comes from
// the platform; track, difficulty and status belong to the commander and are never
// decoded from a response. Field names are the only thing to adjust on the
// official debug day.
type challengeDTO struct {
	ID          string   `json:"id"`
	Title       string   `json:"title"`
	Description string   `json:"description"`
	Targets     []string `json:"target_endpoints"`
	AllowedCIDR []string `json:"allowed_cidrs"`
	BasePoints  int      `json:"base_points"`
	HintCost    int      `json:"hint_cost"`
}

// httpError is a non-2xx answer from the platform. It keeps the status and the
// body, so that a caller can tell a verdict from an outage and the log can
// show what the platform said.
type httpError struct {
	Method, Path string
	Status       int
	Body         string
}

func (e *httpError) Error() string {
	return fmt.Sprintf("arena %s %s returned %d: %s", e.Method, e.Path, e.Status, e.Body)
}

func (c *HTTPClient) doJSON(ctx context.Context, method, path string, in any, out any) error {
	var body *bytes.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	} else {
		body = bytes.NewReader(nil)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.BaseURL+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	resp, err := c.HC.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return &httpError{Method: method, Path: path, Status: resp.StatusCode, Body: strings.TrimSpace(string(raw))}
	}
	if out != nil {
		return json.NewDecoder(resp.Body).Decode(out)
	}
	return nil
}

func (c *HTTPClient) ListChallenges(ctx context.Context) ([]board.Challenge, error) {
	var resp struct {
		Challenges []challengeDTO `json:"challenges"`
	}
	if err := c.doJSON(ctx, http.MethodGet, "/api/v1/challenges", nil, &resp); err != nil {
		return nil, err
	}
	out := make([]board.Challenge, 0, len(resp.Challenges))
	for _, d := range resp.Challenges {
		if strings.TrimSpace(d.ID) == "" {
			continue
		}
		out = append(out, board.Challenge{
			ID:              d.ID,
			Title:           d.Title,
			Description:     d.Description,
			TargetEndpoints: d.Targets,
			AllowedCIDRs:    d.AllowedCIDR,
			BasePoints:      d.BasePoints,
			HintCost:        d.HintCost,
		})
	}
	return out, nil
}

// SubmitFlag asks the platform about one flag. An answer that judges the flag
// comes back as a refusal and not as an error: a refusal is never retried,
// because every retry would be one more wrong submission. An exhausted rate
// limit, a server error or a credential problem says nothing about the flag,
// so those stay errors and the ledger keeps the flag for a later attempt.
func (c *HTTPClient) SubmitFlag(ctx context.Context, challengeID, flag string) (bool, string, error) {
	var resp struct {
		Accepted bool   `json:"accepted"`
		Message  string `json:"message"`
	}
	err := c.doJSON(ctx, http.MethodPost, "/api/v1/flags", map[string]string{
		"challenge_id": challengeID, "flag": flag,
	}, &resp)
	var he *httpError
	if errors.As(err, &he) {
		if judgesTheFlag(he.Status) {
			return false, fmt.Sprintf("http %d: %s", he.Status, he.Body), nil
		}
		return false, "", err
	}
	return resp.Accepted, resp.Message, err
}

// judgesTheFlag reports whether a non-2xx status is the platform's verdict on
// the flag itself.
func judgesTheFlag(status int) bool {
	switch status {
	case http.StatusRequestTimeout, http.StatusTooEarly, http.StatusUnauthorized,
		http.StatusForbidden, http.StatusTooManyRequests:
		return false
	}
	return status >= 400 && status < 500
}

func (c *HTTPClient) UnlockHint(ctx context.Context, challengeID string) (string, error) {
	var resp struct {
		Hint string `json:"hint"`
	}
	err := c.doJSON(ctx, http.MethodPost, "/api/v1/challenges/"+challengeID+"/hint", nil, &resp)
	return resp.Hint, err
}

func (c *HTTPClient) PollOperatorMessages(ctx context.Context) ([]OperatorMessage, error) {
	var resp struct {
		Messages []OperatorMessage `json:"messages"`
	}
	err := c.doJSON(ctx, http.MethodGet, "/api/v1/operator/messages", nil, &resp)
	return resp.Messages, err
}

// Capabilities names what the competition platform offers: hints and
// operator messages, one flag per challenge, targets that are always there
// in the list and no end of the task. Start and Stop answer nothing, so the
// client is a Range without a call for either.
func (c *HTTPClient) Capabilities() Capabilities {
	return Capabilities{HasHints: true, HasMessages: true}
}

// StartChallenge answers no address: this platform hands out the targets in
// its list and there is nothing to start.
func (c *HTTPClient) StartChallenge(context.Context, string) ([]string, error) { return nil, nil }

// StopChallenge is nothing: there is no target to release.
func (c *HTTPClient) StopChallenge(context.Context, string) error { return nil }

// List is ListChallenges as a Range answers it. The platform says nothing
// about progress; the challenge counts as having the one flag the engine
// submits for it.
func (c *HTTPClient) List(ctx context.Context) ([]ChallengeInfo, error) {
	chals, err := c.ListChallenges(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]ChallengeInfo, 0, len(chals))
	for _, ch := range chals {
		out = append(out, ChallengeInfo{
			ID: ch.ID, Title: ch.Title, Description: ch.Description, Points: ch.BasePoints,
			FlagCount: 1, State: ChRunning, Endpoints: ch.TargetEndpoints,
		})
	}
	return out, nil
}

// Submit sends a flag and answers what the platform made of it. A transport
// failure is a VerdictRetry and not an error: the ledger keeps the flag.
func (c *HTTPClient) Submit(ctx context.Context, id, flag string) (Verdict, error) {
	accepted, note, err := c.SubmitFlag(ctx, id, flag)
	if err != nil {
		return Verdict{Code: VerdictRetry, Note: err.Error()}, nil
	}
	if accepted {
		return Verdict{Code: VerdictAccepted, Note: note}, nil
	}
	return Verdict{Code: VerdictRefused, Note: note}, nil
}
