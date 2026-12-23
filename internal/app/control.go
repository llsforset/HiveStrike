package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/llsforset/HiveStrike/internal/board"
	"github.com/llsforset/HiveStrike/internal/config"
	"github.com/llsforset/HiveStrike/internal/console"
)

// operator is the engine's hand, reached from the management page. Each thing
// it does is the operator's own act, so each is written into the log of the
// engine. It changes nothing about what a bee may do: the fences, the scope and
// the flag gate stand as they do without it.
type operator struct {
	app *App
}

// Operator is the console's hand on this engine.
func (a *App) Operator() console.Operator { return &operator{app: a} }

func (o *operator) Hold() error {
	o.app.queen.Hold()
	o.app.logf("[operator] the queen is held from the management page")
	return nil
}

func (o *operator) Release() error {
	o.app.queen.Release()
	o.app.logf("[operator] the queen is released from the management page")
	return nil
}

// Hint writes the operator's words where the bees of a challenge read: a line
// in its room, and a lead on the board. A bee that is at work reads the room
// before its next turn; a bee that leaves later reads the lead on the board.
//
// The words are the operator's and nothing else is done with them. They are not
// read as a command to the engine, and a flag in them is neither submitted nor
// shown: the board keeps the lead's text and the page takes a flag out of what
// it shows.
func (o *operator) Hint(challengeID, text string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := o.app.board.GetChallenge(ctx, challengeID); err != nil {
		return console.Refused("这道题不在黑板上了")
	}
	if text == "" {
		return console.Refused("提示是空的")
	}
	// The room line comes first, and it is what says whether the hint is new.
	// The same words posted twice are one line in the room (the board refuses
	// the second), and so they are one lead on the board: a bee that reads the
	// hint twice gains nothing, and a board with the same lead twice sends
	// two bees at it.
	_, _, err := o.app.board.PostMessage(ctx, board.ChatMessage{
		Channel: challengeID, AuthorBee: "operator", AuthorRole: "operator", Kind: board.MsgNote, Body: text,
	})
	if errors.Is(err, board.ErrDuplicateMessage) {
		return console.Refused("这条提示已经发过了")
	}
	if err != nil {
		return fmt.Errorf("write the hint into the room of %s: %w", challengeID, err)
	}
	// A lead stands for a bee that leaves after the hint. Its strength is that
	// of a hint from the platform, and it fades over the same hours.
	payload, _ := json.Marshal(map[string]string{"operator_hint": text})
	if _, err := o.app.board.EmitSignal(ctx, board.Signal{
		ChallengeID: challengeID, Kind: board.SigHumanHint,
		Title:       "OPERATOR_HINT: " + clipRunes(text, 160),
		PayloadJSON: string(payload), PheromoneBase: 10.0, HalfLifeSec: 14400, CreatorBee: "operator",
	}); err != nil {
		return fmt.Errorf("put the hint on the board for %s: %w", challengeID, err)
	}
	if o.app.queen != nil {
		o.app.queen.NotifyHintReceived(challengeID)
	}
	o.app.logf("[operator] a hint for %s was written from the management page (%d characters)", challengeID, len([]rune(text)))
	return nil
}

// Redispatch stops the bees of a challenge and lets the queen decide on it
// again. The challenge is put back into the swarm stage unless it is solved:
// a parked one is taken out of the park, and a solved one is left alone.
func (o *operator) Redispatch(challengeID string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ch, err := o.app.board.GetChallenge(ctx, challengeID)
	if err != nil {
		return console.Refused("这道题不在黑板上了")
	}
	if ch.Status == board.StatusSolved {
		return console.Refused("这道题已经解出，不再派遣")
	}
	stopped := o.app.spawner.Redispatch(challengeID)
	// A challenge that was parked is given time to work in, as the endgame
	// unfreezing does (the bonus puts it back into the swarm stage); one that
	// is already in the swarm keeps its clocks.
	if ch.Status == board.StatusParked {
		o.app.queen.GiveBudget(ctx, challengeID)
		// A parked challenge is not told apart by why it was parked. When the
		// token cap parked it, the operator's word releases it for this run:
		// the next check would park it again before a bee left.
		o.app.releaseCap(challengeID)
	}
	o.app.logf("[operator] redispatch asked for %s from the management page; %d bees stopped", challengeID, stopped)
	return nil
}

// Say writes the operator's words into the global room, which every bee reads
// at its next turn. Nothing is put on the board for them: a lead belongs to one
// challenge, and words for every bee are none.
//
// The room refuses the same line twice, whoever sends it, so the same words are
// not handed to a bee a second time.
func (o *operator) Say(text string) error {
	return o.SayIn(board.GlobalChannel, text, "")
}

// SayIn writes the operator's words into a specific channel ("global" or a
// challenge room), optionally replying to an existing message ref/id.
func (o *operator) SayIn(channel, text, replyTo string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	text = strings.TrimSpace(text)
	if text == "" {
		return console.Refused("这句话是空的")
	}
	channel = strings.TrimSpace(channel)
	if channel == "" {
		channel = board.GlobalChannel
	}
	if channel != board.GlobalChannel {
		if _, err := o.app.board.GetChallenge(ctx, channel); err != nil {
			return console.Refused("目标讨论室不存在")
		}
	}
	kind := board.MsgNote
	replyTo = strings.TrimSpace(replyTo)
	if replyTo != "" {
		kind = board.MsgReply
	}
	_, _, err := o.app.board.PostMessage(ctx, board.ChatMessage{
		Channel: channel, AuthorBee: "operator", AuthorRole: "operator", Kind: kind, Body: text, ReplyTo: replyTo,
	})
	if errors.Is(err, board.ErrDuplicateMessage) {
		return console.Refused("这句话已经发过了")
	}
	if errors.Is(err, board.ErrInvalidReplyTarget) {
		return console.Refused("要回复的消息不在该频道中")
	}
	if err != nil {
		return fmt.Errorf("write the operator's line into %s: %w", channel, err)
	}
	o.app.logf("[operator] posted to %s from console (%d characters)", channel, len([]rune(text)))
	return nil
}

// Allowlist returns the currently active challenge allowlist (empty = all).
func (o *operator) Allowlist() []string {
	if o.app.queen == nil {
		return nil
	}
	return o.app.queen.Allowlist()
}

// SetAllowlist updates the Commander's active challenge allowlist at runtime.
func (o *operator) SetAllowlist(ids []string) error {
	if o.app.queen == nil {
		return console.Refused("指挥官尚未初始化")
	}
	norm := config.NormalizeChallengeIDs(ids)
	o.app.queen.SetAllowlist(norm)
	o.app.mu.Lock()
	o.app.cfg.ChallengeAllowlist = norm
	o.app.mu.Unlock()
	if len(norm) == 0 {
		o.app.logf("[operator] allowlist cleared: all challenges enabled")
	} else {
		o.app.logf("[operator] allowlist updated: %s", strings.Join(norm, ", "))
	}
	return nil
}

// clipRunes cuts a text to n characters.
func clipRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}
