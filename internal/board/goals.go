package board

import (
	"context"
	"regexp"
	"strings"
)

// FactKindGoalMet is the kind of the fact by which a bee says, on a range
// that takes no flag (a penetration test), that a goal of the test was
// reached on its target. Its title names the goal (GoalFactTitle) and it
// rests on the artifact that proves it, as every fact a bee reports does.
const FactKindGoalMet = "goal_met"

// goalFactPrefix starts the title of a fact that says a goal was reached.
const goalFactPrefix = "goal "

// reGoalID is the shape of a goal id in the title of a goal fact. It is the
// shape an id may have in a scope file, so that a title can be read back
// into the one id it names and nothing more.
var reGoalID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// GoalFactTitle is the title of the fact that says goal id was reached.
func GoalFactTitle(id string) string { return goalFactPrefix + id }

// goalOfFact reads the goal a goal fact names, and whether its title names
// one at all.
func goalOfFact(title string) (string, bool) {
	if !strings.HasPrefix(title, goalFactPrefix) {
		return "", false
	}
	id := strings.TrimPrefix(title, goalFactPrefix)
	if !reGoalID.MatchString(id) {
		return "", false
	}
	return id, true
}

// GoalReached is one goal of a challenge that a bee says was reached.
type GoalReached struct {
	// ID is the goal, as the scope file names it.
	ID string
	// Checked says whether another bee wrote a verification that rests on
	// a fact of this goal. A check by the bee that wrote the fact is no
	// check.
	Checked bool
}

// GoalsReached lists the goals of a challenge that hold a goal fact on the
// board, each once, oldest first, and for each whether another bee checked
// it. Nothing is asked of whether the goal is one the scope names: a goal
// the scope does not name is still reported here, and the range leaves it
// out of its count.
func (b *Board) GoalsReached(ctx context.Context, challengeID string) ([]GoalReached, error) {
	rows, err := b.db.QueryContext(ctx, `
		SELECT f.title, EXISTS (
			SELECT 1 FROM links l JOIN facts v ON v.id = l.dst_id
			WHERE l.challenge_id = f.challenge_id AND l.kind = ? AND l.src_kind = ? AND l.src_id = f.id
			  AND l.dst_kind = ? AND v.kind = ? AND v.creator_bee != f.creator_bee)
		FROM facts f
		WHERE f.challenge_id = ? AND f.kind = ?
		ORDER BY f.created_at, f.rowid`, LinkBasedOn, RecFact, RecFact, FactKindVerification, challengeID, FactKindGoalMet)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []GoalReached
	seen := map[string]bool{}
	for rows.Next() {
		var title string
		var checked bool
		if err := rows.Scan(&title, &checked); err != nil {
			return nil, err
		}
		id, ok := goalOfFact(title)
		if !ok {
			continue
		}
		if seen[id] {
			// A second fact of the same goal: the goal is checked when
			// any fact of it is.
			if checked {
				for i := range out {
					if out[i].ID == id {
						out[i].Checked = true
					}
				}
			}
			continue
		}
		seen[id] = true
		out = append(out, GoalReached{ID: id, Checked: checked})
	}
	return out, rows.Err()
}
