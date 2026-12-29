package board

import (
	"context"
	"strings"
	"time"
)

// DeadWay is a dead end told in three parts: the method that was tried, how
// much of it, and why it leads nowhere. A operator that reads it knows what not to
// do again and how far the trying went.
type DeadWay struct {
	ChallengeID     string
	CreatorOperator string
	// Method is what was tried, in a few words.
	Method string
	// Scope is how much of it was tried.
	Scope string
	// Why says why it leads nowhere.
	Why string
	// Matches are words that tell the method in a command: a command that
	// holds all of them uses the method. The fence reads them when it is
	// asked to keep a operator off a method that is dead on its challenge.
	Matches []string
}

// methodKey is a method as the board tells one from another: small letters,
// single spaces, and nothing but spaces at either end. The signs inside a
// method stay, for they are part of it: /api/admin is not apiadmin. Operators name
// one method in many ways, and a trailing space once made one dead end into
// two.
func methodKey(method string) string {
	return strings.Trim(strings.Join(strings.Fields(strings.ToLower(method)), " "), " .,;:!-–—")
}

// DeadWayText is what a dead end says on the board and to a operator: the method,
// how much of it was tried, and why it leads nowhere.
func DeadWayText(w DeadWay) string {
	text := methodKey(w.Method)
	if strings.TrimSpace(w.Scope) != "" {
		text += " (tried: " + strings.TrimSpace(w.Scope) + ")"
	}
	if strings.TrimSpace(w.Why) != "" {
		text += ". " + strings.TrimSpace(w.Why)
	}
	return text
}

// RecordDeadWay puts a dead end on the board as a method, how much of it was
// tried and why it leads nowhere. One method is on the board of a challenge
// once: a later account of the same method, in whatever words, takes the
// place of the earlier. It answers the id of the dead end. A method with no
// words to it is not recorded.
func (b *Board) RecordDeadWay(ctx context.Context, w DeadWay) (string, error) {
	key := methodKey(w.Method)
	if key == "" {
		return "", errNoMethod
	}
	id, err := b.RecordDeadEnd(ctx, DeadEnd{
		ChallengeID: w.ChallengeID, Fingerprint: key, Reason: DeadWayText(w),
		CreatorOperator: w.CreatorOperator, CreatedAt: time.Now(),
	})
	if err != nil {
		return "", err
	}
	if err := b.saveDeadWayParts(ctx, id, w.ChallengeID, w); err != nil {
		return id, err
	}
	b.bumpVersion(ctx, w.ChallengeID)
	return id, nil
}

var errNoMethod = &methodError{}

type methodError struct{}

func (*methodError) Error() string { return "a dead end needs a method" }

// The kinds of what a dead end is told in beyond its method.
const (
	wayMatch = "match"
	wayScope = "scope"
	wayWhy   = "why"
)

// saveDeadWayParts replaces what a dead end is told in beyond its method: its
// scope, its reason, and the words that tell its method in a command.
func (b *Board) saveDeadWayParts(ctx context.Context, id, challengeID string, w DeadWay) error {
	if _, err := b.db.ExecContext(ctx, `DELETE FROM dead_way_parts WHERE dead_id = ?`, id); err != nil {
		return err
	}
	parts := [][2]string{{wayScope, strings.TrimSpace(w.Scope)}, {wayWhy, strings.TrimSpace(w.Why)}}
	seen := map[string]struct{}{}
	for _, word := range w.Matches {
		word = strings.ToLower(strings.TrimSpace(word))
		if word == "" || len(word) > 200 {
			continue
		}
		if _, dup := seen[word]; dup {
			continue
		}
		seen[word] = struct{}{}
		parts = append(parts, [2]string{wayMatch, word})
	}
	for _, p := range parts {
		if p[1] == "" {
			continue
		}
		if _, err := b.db.ExecContext(ctx, `INSERT INTO dead_way_parts (dead_id, challenge_id, kind, text) VALUES (?, ?, ?, ?)`, id, challengeID, p[0], p[1]); err != nil {
			return err
		}
	}
	return nil
}

// DeadWays answers the active methods recorded as dead on a challenge, newest
// first, skipping unverified entries decayed after a target reset. Uses a
// single batched query for dead_way_parts and caches by board_version.
func (b *Board) DeadWays(ctx context.Context, challengeID string) ([]DeadWay, error) {
	var ver int64
	_ = b.db.QueryRowContext(ctx, `SELECT board_version FROM challenges WHERE id = ?`, challengeID).Scan(&ver)
	b.cacheMu.RLock()
	if cv, ok := b.deadWaysCache[challengeID]; ok && cv.version == ver && ver > 0 {
		out := append([]DeadWay(nil), cv.ways...)
		b.cacheMu.RUnlock()
		return out, nil
	}
	b.cacheMu.RUnlock()

	deads, err := b.AllDeadEnds(ctx, challengeID)
	if err != nil {
		return nil, err
	}
	partsByDead := make(map[string][]struct{ kind, text string })
	if len(deads) > 0 {
		rows, err := b.db.QueryContext(ctx, `SELECT dead_id, kind, text FROM dead_way_parts WHERE challenge_id = ? ORDER BY id ASC`, challengeID)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var did, kind, text string
			if err := rows.Scan(&did, &kind, &text); err != nil {
				rows.Close()
				return nil, err
			}
			partsByDead[did] = append(partsByDead[did], struct{ kind, text string }{kind, text})
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	out := make([]DeadWay, 0, len(deads))
	for _, d := range deads {
		// Unverified single-operator dead-ends decayed on target reset should
		// not remain hard-blocked by DeadMethodGuard.
		if strings.HasPrefix(d.Reason, "[stale-unverified]") && !strings.Contains(d.CreatorOperator, ",") {
			continue
		}
		w := DeadWay{ChallengeID: d.ChallengeID, CreatorOperator: d.CreatorOperator, Method: d.Fingerprint}
		for _, p := range partsByDead[d.ID] {
			switch p.kind {
			case wayScope:
				w.Scope = p.text
			case wayWhy:
				w.Why = p.text
			case wayMatch:
				w.Matches = append(w.Matches, p.text)
			}
		}
		out = append(out, w)
	}
	if ver > 0 {
		b.cacheMu.Lock()
		if b.deadWaysCache == nil {
			b.deadWaysCache = make(map[string]cachedDeadWays)
		}
		b.deadWaysCache[challengeID] = cachedDeadWays{version: ver, ways: append([]DeadWay(nil), out...)}
		b.cacheMu.Unlock()
	}
	return out, nil
}
