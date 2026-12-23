// Package tsecbench is the range adapter of the TSecBench platform (the
// Tencent range). It speaks the five endpoints under /openapi/v1/challenges
// and nothing else. When a target is started or closed, how many run at
// once, and whether a hint is ever read are decisions of the coordinator in
// internal/arena; this package only makes the calls and names their answers.
//
// Two answers of the platform need care:
//
//   - task_not_found is not about one challenge. It means the token is
//     missing or wrong, and nothing can be scored until it is fixed, so it
//     is ErrNoTask.
//   - invalid_state means "the task has ended" on every endpoint but one:
//     on start it also means "every target slot is taken". The client
//     answers ErrQueueFull for a start, and the caller tells the two apart
//     by whether other calls still work.
package tsecbench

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

	"github.com/llsforset/HiveStrike/internal/arena"
)

// Client is one scoring task on the TSecBench platform.
type Client struct {
	// BaseURL and Token are what the platform issued for the task.
	BaseURL string
	Token   string
	// HC makes the calls. Its timeout bounds one attempt.
	HC *http.Client
	// RetryWait is how long a call waits before it is made again after a
	// 503, another 5xx, a timeout or a transport failure. The document asks
	// for these retries: start and close allocate and release resources and
	// are idempotent.
	RetryWait time.Duration
	// MaxAttempts is the most times one call is made.
	MaxAttempts int
}

// MaxStarted is the most targets the platform runs for one task at a time.
const MaxStarted = 3

// New answers a client for the task.
func New(baseURL, token string) *Client {
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	base = strings.TrimSuffix(base, "/openapi/v1/challenges")
	base = strings.TrimSuffix(base, "/openapi/v1")
	return &Client{
		BaseURL:     base,
		Token:       strings.TrimSpace(token),
		HC:          &http.Client{Timeout: 20 * time.Second},
		RetryWait:   2 * time.Second,
		MaxAttempts: 4,
	}
}

// Capabilities names what the platform offers.
func (c *Client) Capabilities() arena.Capabilities {
	return arena.Capabilities{
		HasLifecycle: true, MultiFlag: true, HasHints: true, MaxStarted: MaxStarted,
		// The task ends at its deadline: every call after it answers
		// invalid_state.
		Timed: true,
		// The platform says of each challenge how many of its flags were
		// taken, and when it is complete.
		TracksProgress: true,
	}
}

// The error codes of the document.
const (
	codeTaskNotFound     = "task_not_found"
	codeChallengeMissing = "challenge_not_found"
	codeInvalidState     = "invalid_state"
	codeDuplicate        = "duplicate"
)

// Error is an answer of the platform that was not a success, with the code
// of its body when there was one.
type Error struct {
	Method, Path string
	Status       int
	Code         string
	Message      string
	// Raw is the body as it came, for the log.
	Raw string
}

func (e *Error) Error() string {
	return fmt.Sprintf("tsecbench %s %s answered %d %s: %s", e.Method, e.Path, e.Status, e.Code, firstLine(e.Message))
}

// Is reports whether err is an answer of the platform with the given code.
func Is(err error, code string) bool {
	var e *Error
	return errors.As(err, &e) && e.Code == code
}

// maxBody bounds what is read of one answer.
const maxBody = 1 << 20

// call makes a call with retries and reads a 2xx answer into out. A 503,
// another 5xx, a timeout or a transport failure is made again up to
// MaxAttempts times, waiting RetryWait between attempts.
//
// Every other answer is returned at once as the error the caller can decide
// on: ErrNoTask for task_not_found, ErrTaskOver for invalid_state outside
// start, ErrQueueFull for invalid_state on start, an *Error for the rest.
func (c *Client) call(ctx context.Context, method, path string, in, out any) error {
	var last error
	for attempt := 1; attempt <= c.attempts(); attempt++ {
		if attempt > 1 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(c.wait()):
			}
		}
		status, body, err := c.once(ctx, method, path, in)
		switch {
		case err != nil:
			last = err
		case status >= 200 && status < 300:
			if out == nil {
				return nil
			}
			return json.Unmarshal(body, out)
		case status == http.StatusServiceUnavailable || status >= 500:
			last = &Error{Method: method, Path: path, Status: status,
				Code: codeOf(body), Message: messageOf(body), Raw: clip(string(body))}
		default:
			return signed(method, path, status, body)
		}
	}
	return last
}

// signed turns an answer that is not retried into the error the caller
// decides on.
func signed(method, path string, status int, body []byte) error {
	e := &Error{Method: method, Path: path, Status: status,
		Code: codeOf(body), Message: messageOf(body), Raw: clip(string(body))}
	switch e.Code {
	case codeTaskNotFound:
		return fmt.Errorf("%w: %s", arena.ErrNoTask, e.Message)
	case codeInvalidState:
		if pathOnly(path) == challenges+"/start" {
			// The task may still be running with every slot taken.
			return fmt.Errorf("%w: %s", arena.ErrQueueFull, e.Message)
		}
		return fmt.Errorf("%w: %s", arena.ErrTaskOver, e.Message)
	}
	return e
}

// once makes one attempt of a call.
func (c *Client) once(ctx context.Context, method, path string, in any) (status int, body []byte, err error) {
	var reader io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return 0, nil, err
		}
		reader = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.BaseURL+path, reader)
	if err != nil {
		return 0, nil, err
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("BENCHMARK_TOKEN", c.Token)
	resp, err := c.HC.Do(req)
	if err != nil {
		// A timeout or a transport failure says nothing about the call.
		return 0, nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return resp.StatusCode, nil, err
	}
	return resp.StatusCode, raw, nil
}

func (c *Client) attempts() int {
	if c.MaxAttempts <= 0 {
		return 4
	}
	return c.MaxAttempts
}

func (c *Client) wait() time.Duration {
	if c.RetryWait <= 0 {
		return 2 * time.Second
	}
	return c.RetryWait
}

// codeOf and messageOf read the business error of the document out of a body
// that may also be a framework error (a "detail" array) or not JSON at all.
func codeOf(body []byte) string {
	var e struct {
		Code string `json:"code"`
	}
	_ = json.Unmarshal(body, &e)
	return e.Code
}

func messageOf(body []byte) string {
	var e struct {
		Message string `json:"message"`
		Detail  []struct {
			Msg string `json:"msg"`
		} `json:"detail"`
	}
	if err := json.Unmarshal(body, &e); err != nil {
		return clip(string(body))
	}
	if e.Message != "" {
		return e.Message
	}
	var msgs []string
	for _, d := range e.Detail {
		msgs = append(msgs, d.Msg)
	}
	return strings.Join(msgs, "; ")
}

// pathOnly is a path without its query, so that a code is read against the
// endpoint and not against the query the call carried.
func pathOnly(path string) string {
	if i := strings.IndexByte(path, '?'); i >= 0 {
		return path[:i]
	}
	return path
}

func firstLine(s string) string {
	if i := strings.IndexAny(s, "\r\n"); i >= 0 {
		return s[:i]
	}
	return s
}

func clip(s string) string {
	if len(s) > 512 {
		return s[:512] + "..."
	}
	return s
}
