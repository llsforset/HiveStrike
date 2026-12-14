package board

import "context"

// BeeClaimed writes down that a bee run came to hold a lead. A bee sent in
// a direction, and not at a lead, holds none when it leaves; this is called
// when it takes one while it works, so the page and the queen see the lead
// of the run without reading the transcript. A run that is not on the board
// is left alone: nothing is an error here, the bee goes on with its lead held
// either way.
func (b *Board) BeeClaimed(ctx context.Context, runID, signalID string) error {
	_, err := b.db.ExecContext(ctx, `UPDATE bee_runs SET claimed_signal_id = ? WHERE id = ?`, signalID, runID)
	return err
}
