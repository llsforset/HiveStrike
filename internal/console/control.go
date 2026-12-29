package console

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
)

// Control is how the page acts on the running engine. A console that has none
// shows the squad and can change nothing, which is what a console over a board
// alone does.
//
// Every operation is the operator's own act, so the engine writes each one
// into its log and, where it is a word to the operators, into a room for the
// record.

// maxHintRunes is how long a hint from the page may be. A hint is read by every
// operator of the challenge after it; one that is too long is not a hint.
const maxHintRunes = 2000

// maxControlBody is the most a control request may carry. A control request is
// a challenge id and a few sentences; anything larger is not one.
const maxControlBody = 8 << 10

// ControlError is why an operation was refused, in words the page can show.
type ControlError struct {
	Status int    `json:"-"`
	Reason string `json:"reason"`
}

func (e *ControlError) Error() string { return e.Reason }

// Refused is the error of an operation the engine would not do, with the
// reason in its words.
func Refused(reason string) *ControlError {
	return &ControlError{Status: http.StatusConflict, Reason: reason}
}

// ErrNoControl is the answer of a console that cannot act.
var ErrNoControl = &ControlError{Status: http.StatusNotImplemented, Reason: "这个控制台只能查看，不能操作引擎"}

// Operator is what the engine lets the operator do from the page. A method
// that fails returns a *ControlError; anything else is reported as a failure
// of the engine without its words.
type Operator interface {
	// Hold stops the commander from deciding. The operators at work run to their end.
	Hold() error
	// Release lets the commander decide again.
	Release() error
	// Hint writes the operator's words to a challenge: a line in its room and
	// a lead of its own on the board, so a operator that leaves after it reads it.
	Hint(challengeID, text string) error
	// Redispatch stops the operators on a challenge and lets the commander decide on it
	// again at the next tick.
	Redispatch(challengeID string) error
	// Say writes the operator's words into the global room.
	Say(text string) error
}

// ChannelSpeaker is an optional extension of Operator supporting posting and
// replying inside a specific channel (challenge room or global).
type ChannelSpeaker interface {
	SayIn(channel, text, replyTo string) error
}

// AllowlistController is an optional extension of Operator supporting runtime
// challenge allowlist updates.
type AllowlistController interface {
	Allowlist() []string
	SetAllowlist(ids []string) error
}

// SetOperator gives the console the engine's operator. Without one the control
// endpoints answer that the console can only show.
func (c *Console) SetOperator(op Operator) { c.operator = op }

// withOperator is SetOperator in the line a console is built on.
func (c *Console) withOperator(op Operator) *Console {
	c.operator = op
	return c
}

// controlView is the answer to an operation that was done.
type controlView struct {
	OK     bool   `json:"ok"`
	Action string `json:"action"`
	// Held is whether the commander is held after the call. It is read from the
	// engine, so it says what is true, not what was asked.
	Held *bool `json:"held,omitempty"`
}

// apiControl is POST /api/control/{action}. The body is JSON with three fields:
// challenge (for hint and redispatch), text (the words of a hint or of a line
// in the global room) and, for say, no challenge at all.
func (c *Console) apiControl(w http.ResponseWriter, r *http.Request) {
	if reason, ok := fromTheConsole(r); !ok {
		writeControlError(w, &ControlError{Status: http.StatusForbidden, Reason: reason})
		return
	}
	op := c.operator
	if op == nil {
		writeControlError(w, ErrNoControl)
		return
	}
	var in struct {
		Challenge  string   `json:"challenge"`
		Channel    string   `json:"channel"`
		ReplyTo    string   `json:"reply_to"`
		Text       string   `json:"text"`
		Challenges []string `json:"challenges"`
	}
	dec := json.NewDecoder(io.LimitReader(r.Body, maxControlBody))
	if err := dec.Decode(&in); err != nil {
		writeControlError(w, &ControlError{Status: http.StatusBadRequest, Reason: "请求不是合法的 JSON"})
		return
	}
	action := r.PathValue("action")
	// A challenge is named by the two operations that take one. Both refuse a
	// name that is not on the board before anything is done.
	if action == "hint" || action == "redispatch" {
		in.Challenge = strings.TrimSpace(in.Challenge)
		if _, err := c.board.GetChallenge(r.Context(), in.Challenge); err != nil {
			writeControlError(w, &ControlError{Status: http.StatusNotFound, Reason: "黑板上没有这道题"})
			return
		}
	}
	var held *bool
	switch action {
	case "hold":
		if err := op.Hold(); err != nil {
			writeControlError(w, err)
			return
		}
	case "release":
		if err := op.Release(); err != nil {
			writeControlError(w, err)
			return
		}
	case "hint":
		in.Text = strings.TrimSpace(in.Text)
		if in.Text == "" {
			writeControlError(w, &ControlError{Status: http.StatusBadRequest, Reason: "提示是空的"})
			return
		}
		if len([]rune(in.Text)) > maxHintRunes {
			writeControlError(w, &ControlError{Status: http.StatusBadRequest, Reason: "提示太长了"})
			return
		}
		if err := op.Hint(in.Challenge, in.Text); err != nil {
			writeControlError(w, err)
			return
		}
	case "redispatch":
		if err := op.Redispatch(in.Challenge); err != nil {
			writeControlError(w, err)
			return
		}
	case "say":
		// A line in the global room is a word to every operator, so it is kept as
		// short as a hint and refuses to be empty for the same reason.
		in.Text = strings.TrimSpace(in.Text)
		if in.Text == "" {
			writeControlError(w, &ControlError{Status: http.StatusBadRequest, Reason: "这句话是空的"})
			return
		}
		if len([]rune(in.Text)) > maxHintRunes {
			writeControlError(w, &ControlError{Status: http.StatusBadRequest, Reason: "这句话太长了"})
			return
		}
		ch := strings.TrimSpace(in.Channel)
		replyTo := strings.TrimSpace(in.ReplyTo)
		if (ch != "" && ch != "global") || replyTo != "" {
			if ch == "" {
				ch = "global"
			}
			sp, ok := op.(ChannelSpeaker)
			if !ok {
				writeControlError(w, &ControlError{Status: http.StatusNotImplemented, Reason: "当前引擎不支持指定频道或回复"})
				return
			}
			if err := sp.SayIn(ch, in.Text, replyTo); err != nil {
				writeControlError(w, err)
				return
			}
		} else if err := op.Say(in.Text); err != nil {
			writeControlError(w, err)
			return
		}
	case "allowlist":
		ac, ok := op.(AllowlistController)
		if !ok {
			writeControlError(w, &ControlError{Status: http.StatusNotImplemented, Reason: "当前引擎不支持白名单控制"})
			return
		}
		if err := ac.SetAllowlist(in.Challenges); err != nil {
			writeControlError(w, err)
			return
		}
	default:
		http.NotFound(w, r)
		return
	}
	// Hold and release answer with what is true of the commander afterwards.
	if action == "hold" || action == "release" {
		if c.state != nil {
			paused, _ := c.state.CommanderState()
			held = &paused
		}
	}
	writeJSON(w, controlView{OK: true, Action: action, Held: held})
}

// fromTheConsole says whether a control request is the console's own. A page on
// another site can make a browser send a POST to this address, so the request
// itself has to say where it is from.
//
//   - The body must be JSON. A cross-site form cannot send that content type;
//     a script can, but only after a preflight, and the console answers no
//     preflight with a permission.
//   - When the request says where it is from (Origin, and the browser's own
//     Sec-Fetch-Site), it must be this console's origin. A request that says
//     nothing about its origin is one sent without a browser. From the host
//     itself that is the operator's own tool: the console listens on the
//     loopback interface only, unless a password is set, and then such a
//     request waits for the password like every other.
func fromTheConsole(r *http.Request) (reason string, ok bool) {
	contentType := strings.TrimSpace(strings.SplitN(r.Header.Get("Content-Type"), ";", 2)[0])
	if contentType != "application/json" {
		return "控制请求必须是 JSON", false
	}
	if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" && site != "none" {
		return "控制请求来自另一个站点", false
	}
	if origin := r.Header.Get("Origin"); origin != "" && origin != "https://"+r.Host && origin != "http://"+r.Host {
		return "控制请求来自另一个站点", false
	}
	return "", true
}

// writeControlError answers a refused operation with its status and its words.
// An error that is not a ControlError is a failure of the engine, and its
// words are not for a page: the log of the engine has them.
func writeControlError(w http.ResponseWriter, err error) {
	var ce *ControlError
	if !errors.As(err, &ce) {
		ce = &ControlError{Status: http.StatusInternalServerError, Reason: "引擎没有执行这次操作"}
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(ce.Status)
	writeJSON(w, ce)
}
