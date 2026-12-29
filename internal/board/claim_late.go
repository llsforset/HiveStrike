package board

import (
	"context"
	"database/sql"
)

// OperatorClaimed writes down that a operator run came to hold a lead. A operator sent in
// a direction, and not at a lead, holds none when it leaves; this is called
// when it takes one while it works, so the page and the commander see the lead
// of the run without reading the transcript. A run that is not on the board
// is left alone: nothing is an error here, the operator goes on with its lead held
// either way.
func (b *Board) OperatorClaimed(ctx context.Context, runID, signalID string) error {
	_, err := b.db.ExecContext(ctx, `UPDATE operator_runs SET claimed_signal_id = ? WHERE id = ?`, signalID, runID)
	return err
}

// LeadHeldBy is the lead a operator run came to hold, and "" when it holds none
// or the run is not on the board. It is read while the operator works, to tell it
// when the board says something of the lead it holds.
func (b *Board) LeadHeldBy(ctx context.Context, runID string) (string, error) {
	var lead string
	err := b.db.QueryRowContext(ctx, `SELECT claimed_signal_id FROM operator_runs WHERE id = ?`, runID).Scan(&lead)
	if err == sql.ErrNoRows {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return lead, nil
}
