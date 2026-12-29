package app

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
)

// giveOperatorHints puts on the board what the operator wrote for the
// challenges of this run (config.OperatorHints: a challenge's id and the path
// of a file holding the words). It is called once the challenges are on the
// board and before the first tick, so that no operator leaves without the hint:
// the commander sends the scout about a second after the engine starts, and a
// hint written from the management page after that is one the scout never
// reads.
//
// The words go in as the management page puts them in (operator.Hint): a line
// in the room of the challenge and a lead on the board. They are the
// operator's and are not read as anything else, and a flag in them is neither
// submitted nor shown by this.
//
// A file may hold plain words, or a JSON object with the text under "text" and
// the challenge under "challenge", which is how the hint of the second real
// run was kept.
func (a *App) giveOperatorHints(ctx context.Context) error {
	for id, path := range a.cfg.OperatorHints {
		if strings.TrimSpace(id) == "" || strings.TrimSpace(path) == "" {
			continue
		}
		if _, err := a.board.GetChallenge(ctx, id); err != nil {
			// A challenge the range did not list has nothing to be told.
			a.logf("[operator] a hint was written for %s, which is not on the board; it is kept until a later sync gives it", id)
			continue
		}
		// Given once. The call is made after every sync, for a challenge
		// that came to the board late; one that has its hint keeps it.
		if a.hintsGiven[id] {
			continue
		}
		text, err := operatorHintText(path)
		if err != nil {
			return fmt.Errorf("operator_hints for %s: %w", id, err)
		}
		if text == "" {
			return fmt.Errorf("operator_hints for %s: %s holds no words", id, path)
		}
		if err := a.Operator().Hint(id, text); err != nil {
			return fmt.Errorf("operator_hints for %s: %w", id, err)
		}
		if a.hintsGiven == nil {
			a.hintsGiven = map[string]bool{}
		}
		a.hintsGiven[id] = true
	}
	return nil
}

// operatorHintText reads the words of a hint file. A file that is a JSON
// object with "text" gives that text; any other file gives its own words.
func operatorHintText(path string) (string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	var object struct {
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &object) == nil && strings.TrimSpace(object.Text) != "" {
		return strings.TrimSpace(object.Text), nil
	}
	return strings.TrimSpace(string(raw)), nil
}
