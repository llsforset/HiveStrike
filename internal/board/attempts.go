package board

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// A lead remembers how often it was tried, by whom and how. The rows are
// written by the engine at two moments: when a bee claims a signal (the
// attempt opens) and when that bee's run ends (the attempt is closed with
// how it went).

// How an attempt on a lead ended.
const (
	// OutcomeOpen: the bee is still working on the lead.
	OutcomeOpen = "open"
	// OutcomeProgress: the bee got further along the lead. A fact or a lead
	// that rests on it was written, or the lead was solved.
	OutcomeProgress = "progress"
	// OutcomeFailed: the bee worked the lead and nothing came of it.
	OutcomeFailed = "failed"
	// OutcomeTimeout: the bee ran out of time or was stopped before it could
	// tell how it went.
	OutcomeTimeout = "timeout"
)

// ErrNoSignal is what an attempt is refused with: it names no signal, or one
// that is not a signal of its challenge.
var ErrNoSignal = errors.New("no such signal on this challenge")

// Attempt is one bee's try at one lead.
type Attempt struct {
	ID          string
	ChallengeID string
	SignalID    string
	BeeID       string
	Role        string
	// Approach is how the bee meant to work the lead, in its own words or
	// the queen's: what is tried, so that the same thing is not sent again.
	Approach string
	Outcome  string
	// Note is what the bee said of how it went, when it said something.
	Note      string
	StartedAt time.Time
	EndedAt   time.Time
}

// OpenAttempt writes down that a bee set to work on a signal, and answers the
// id of the attempt. The signal must be one of the challenge.
func (b *Board) OpenAttempt(ctx context.Context, a Attempt) (string, error) {
	ok, err := b.exists(ctx, `SELECT COUNT(*) FROM signals WHERE id = ? AND challenge_id = ?`, a.SignalID, a.ChallengeID)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", ErrNoSignal
	}
	if a.ID == "" {
		a.ID = newID("try")
	}
	if a.Outcome == "" {
		a.Outcome = OutcomeOpen
	}
	if a.StartedAt.IsZero() {
		a.StartedAt = time.Now()
	}
	_, err = b.db.ExecContext(ctx, `
		INSERT INTO signal_attempts (id, challenge_id, signal_id, bee_id, role, approach, outcome, note, started_at, ended_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		a.ID, a.ChallengeID, a.SignalID, a.BeeID, clipRunes(a.Role, 40), clipRunes(a.Approach, 300),
		a.Outcome, clipRunes(a.Note, 400), a.StartedAt.Unix(), unixOrZero(a.EndedAt))
	if err != nil {
		return "", err
	}
	// An attempt is part of what the board shows of a lead.
	b.bumpVersion(ctx, a.ChallengeID)
	return a.ID, nil
}

// CloseAttempt writes how an attempt went. An attempt is closed once: the
// first word on it stands, whatever a second call says.
func (b *Board) CloseAttempt(ctx context.Context, id, outcome, note string) error {
	if !knownOutcome(outcome) || outcome == OutcomeOpen {
		return errors.New("an attempt is closed with progress, failed or timeout")
	}
	now := time.Now().Unix()
	res, err := b.db.ExecContext(ctx, `
		UPDATE signal_attempts SET outcome = ?, note = ?, ended_at = ?
		WHERE id = ? AND outcome = 'open'`,
		outcome, clipRunes(note, 400), now, id)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return nil
	}
	// The challenge of the attempt, for the cached view.
	var challengeID string
	_ = b.db.QueryRowContext(ctx, `SELECT challenge_id FROM signal_attempts WHERE id = ?`, id).Scan(&challengeID)
	if challengeID != "" {
		b.bumpVersion(ctx, challengeID)
	}
	return nil
}

func knownOutcome(outcome string) bool {
	switch outcome {
	case OutcomeOpen, OutcomeProgress, OutcomeFailed, OutcomeTimeout:
		return true
	}
	return false
}

func unixOrZero(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.Unix()
}

func (b *Board) queryAttempts(ctx context.Context, where string, args ...any) ([]Attempt, error) {
	rows, err := b.db.QueryContext(ctx, `
		SELECT id, challenge_id, signal_id, bee_id, role, approach, outcome, note, started_at, ended_at
		FROM signal_attempts WHERE `+where+` ORDER BY started_at ASC, id ASC`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Attempt
	for rows.Next() {
		var a Attempt
		var started, ended int64
		if err := rows.Scan(&a.ID, &a.ChallengeID, &a.SignalID, &a.BeeID, &a.Role, &a.Approach, &a.Outcome, &a.Note, &started, &ended); err != nil {
			return nil, err
		}
		a.StartedAt = time.Unix(started, 0)
		a.EndedAt = time.Unix(ended, 0)
		out = append(out, a)
	}
	return out, rows.Err()
}

// AttemptsOf is every attempt on a signal, oldest first.
func (b *Board) AttemptsOf(ctx context.Context, signalID string) ([]Attempt, error) {
	return b.queryAttempts(ctx, `signal_id = ?`, signalID)
}

// OpenAttempts is the attempts on a signal whose bees are still working.
func (b *Board) OpenAttempts(ctx context.Context, signalID string) ([]Attempt, error) {
	return b.queryAttempts(ctx, `signal_id = ? AND outcome = 'open'`, signalID)
}

// SignalHistory is what is known of how a signal was tried.
type SignalHistory struct {
	// Tries is how many attempts were made on the signal, open ones included.
	Tries int
	// Worked says whether any attempt got further along the signal.
	Worked bool
	// Open is how many bees are working on it now.
	Open int
	// Failed is how many attempts on it came to nothing.
	Failed int
	// FailedApproaches are the approaches that failed on it, in order, each
	// named once.
	FailedApproaches []string
	// LastNote is what the bee that ended last said of how it went.
	LastNote string
}

// SignalHistory says how a signal was tried. A signal that was never tried
// has an empty history.
func (b *Board) SignalHistory(ctx context.Context, signalID string) (SignalHistory, error) {
	attempts, err := b.AttemptsOf(ctx, signalID)
	if err != nil {
		return SignalHistory{}, err
	}
	h := SignalHistory{Tries: len(attempts)}
	seen := map[string]bool{}
	for i := len(attempts) - 1; i >= 0; i-- {
		a := attempts[i]
		switch a.Outcome {
		case OutcomeOpen:
			h.Open++
		case OutcomeProgress:
			h.Worked = true
		case OutcomeFailed:
			h.Failed++
			key := strings.ToLower(strings.TrimSpace(a.Approach))
			if key != "" && !seen[key] {
				seen[key] = true
				h.FailedApproaches = append(h.FailedApproaches, a.Approach)
			}
		}
	}
	// What the bee that ended last said. The attempts are read newest first
	// here, so the first note met is the newest.
	for _, a := range attempts {
		if a.Outcome != OutcomeOpen {
			h.LastNote = a.Note
			break
		}
	}
	return h, nil
}

// AttemptsWrittenSince is the attempts on a challenge that were closed after
// the unix moment since. It is what tells a bee that a lead it has read was
// made to work, or given up on, while it was working.
func (b *Board) AttemptsClosedSince(ctx context.Context, challengeID string, since int64) ([]Attempt, error) {
	return b.queryAttempts(ctx, `challenge_id = ? AND ended_at > ? AND outcome != 'open'`, challengeID, since)
}

// triesLine is one line under a signal on the compact board, saying how the
// signal was tried. Empty when it never was.
func (b *Board) triesLine(ctx context.Context, signalID string) string {
	h, err := b.SignalHistory(ctx, signalID)
	if err != nil || h.Tries == 0 {
		return ""
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "  tried %d time", h.Tries)
	if h.Tries != 1 {
		sb.WriteString("s")
	}
	if h.Open > 0 {
		fmt.Fprintf(&sb, ", %d open now", h.Open)
	}
	if h.Worked {
		sb.WriteString(", it worked once")
	}
	sb.WriteString("\n")
	for _, failed := range h.FailedApproaches {
		fmt.Fprintf(&sb, "    failed before: %s (do not try this again)\n", failed)
	}
	if h.LastNote != "" {
		fmt.Fprintf(&sb, "    last bee said: %s\n", h.LastNote)
	}
	return sb.String()
}

// workingOn lists, for each lead of the challenge that a bee is working on
// now, who is on it and with what approach.
func (b *Board) workingOn(ctx context.Context, challengeID string) string {
	rows, err := b.db.QueryContext(ctx, `
		SELECT signal_id, bee_id, role, approach FROM signal_attempts
		WHERE challenge_id = ? AND outcome = 'open' ORDER BY signal_id, started_at`, challengeID)
	if err != nil {
		return ""
	}
	defer rows.Close()
	bySignal := map[string][]string{}
	var order []string
	for rows.Next() {
		var signal, bee, role, approach string
		if err := rows.Scan(&signal, &bee, &role, &approach); err != nil {
			return ""
		}
		if _, ok := bySignal[signal]; !ok {
			order = append(order, signal)
		}
		line := bee
		if role != "" {
			line = role + " " + bee
		}
		if approach != "" {
			line += ": " + approach
		}
		bySignal[signal] = append(bySignal[signal], line)
	}
	if err := rows.Err(); err != nil {
		return ""
	}
	var sb strings.Builder
	for _, signal := range order {
		for _, line := range bySignal[signal] {
			fmt.Fprintf(&sb, "- [%s] %s\n", signal, line)
		}
	}
	return sb.String()
}

// DeadEndsSince is the dead ends of a challenge written after the unix
// moment since, oldest first. A bee that left at that moment wrote them.
func (b *Board) DeadEndsSince(ctx context.Context, challengeID string, since int64) ([]DeadEnd, error) {
	rows, err := b.db.QueryContext(ctx, `
		SELECT id, challenge_id, fingerprint, reason, creator_bee, created_at
		FROM dead_ends WHERE challenge_id = ? AND created_at > ? ORDER BY created_at ASC, id ASC`, challengeID, since)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []DeadEnd
	for rows.Next() {
		var d DeadEnd
		var ts int64
		if err := rows.Scan(&d.ID, &d.ChallengeID, &d.Fingerprint, &d.Reason, &d.CreatorBee, &ts); err != nil {
			return nil, err
		}
		d.CreatedAt = time.Unix(ts, 0)
		out = append(out, d)
	}
	return out, rows.Err()
}
