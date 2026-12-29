package board

import "context"

// What grew out of what a operator has read, while it was working. A operator sees the
// board when it leaves, and can read it again; in between the others write to
// it. What rests on a record the operator read is what may change its own work: a
// lead it was following was given up on, or something came out of it.

// GrownRecord is one record that rests on one the operator read.
type GrownRecord struct {
	RecordRef
	// Text is what the record says: a fact's title, a lead's title, a dead
	// end's fingerprint.
	Text string
	// Why is what a dead end says of why the lead was given up on.
	Why string
	// RestsOn is the record the operator read that this one rests on.
	RestsOn RecordRef
	// Link is the id of the link that joins them. What a operator was told of is
	// kept as the last link handed over, so that each is handed over once
	// however close together they were written.
	Link int64
}

// GrownFrom is what rests, by a based_on link written after the link after, on
// a record the operator has read on the challenge. Oldest first. A chat message is
// not among them: messages reach a operator through its inbox.
func (b *Board) GrownFrom(ctx context.Context, operatorID, challengeID string, afterLink int64) ([]GrownRecord, error) {
	rows, err := b.db.QueryContext(ctx, `
		SELECT l.id, l.dst_kind, l.dst_id, l.src_kind, l.src_id
		FROM links l
		JOIN operator_reads r ON r.operator_id = ? AND r.rec_kind = l.src_kind AND r.rec_id = l.src_id
		WHERE l.challenge_id = ? AND l.kind = ? AND l.id > ? AND l.dst_kind != ?
		ORDER BY l.id`,
		operatorID, challengeID, LinkBasedOn, afterLink, RecChat)
	if err != nil {
		return nil, err
	}
	var out []GrownRecord
	for rows.Next() {
		var g GrownRecord
		if err := rows.Scan(&g.Link, &g.Kind, &g.ID, &g.RestsOn.Kind, &g.RestsOn.ID); err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, g)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	// The board holds one connection: the rows are closed before a record's
	// text is read.
	rows.Close()
	for i := range out {
		out[i].Text = b.recordText(ctx, out[i].Kind, out[i].ID, challengeID)
		if out[i].Kind == RecDead {
			_ = b.db.QueryRowContext(ctx, `SELECT reason FROM dead_ends WHERE id = ? AND challenge_id = ?`, out[i].ID, challengeID).Scan(&out[i].Why)
		}
	}
	return out, nil
}

// LastLinkID is the id of the last link written on the board, 0 when there is
// none. It is the mark of what a operator saw when it left: what was linked before
// it started working is not news to it.
func (b *Board) LastLinkID(ctx context.Context) (int64, error) {
	var id int64
	err := b.db.QueryRowContext(ctx, `SELECT COALESCE(MAX(id), 0) FROM links`).Scan(&id)
	return id, err
}
