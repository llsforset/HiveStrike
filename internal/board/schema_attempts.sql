-- What the blackboard remembers about leads: how each one was tried. A
-- signal on its own says only that somebody once thought a lead worth
-- following; this says who followed it, how, and what came of it. Every row
-- is written by the engine on a recorded event (a bee's claim, the end of
-- that bee's run) and none of it is inferred.
--
--   open       the bee is still working on the lead
--   progress   the bee got further along the lead (a fact or a lead that
--              rests on it was written), or the lead was solved
--   failed     the bee worked the lead and nothing came of it
--   timeout    the bee ran out of time or was stopped before it could tell

CREATE TABLE IF NOT EXISTS signal_attempts (
    id TEXT PRIMARY KEY,
    challenge_id TEXT NOT NULL,
    signal_id TEXT NOT NULL,
    bee_id TEXT NOT NULL,
    role TEXT NOT NULL DEFAULT '',
    approach TEXT NOT NULL DEFAULT '',
    outcome TEXT NOT NULL DEFAULT 'open',
    note TEXT NOT NULL DEFAULT '',
    started_at INTEGER NOT NULL,
    ended_at INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_attempts_signal ON signal_attempts(signal_id, started_at);
CREATE INDEX IF NOT EXISTS idx_attempts_chal ON signal_attempts(challenge_id, signal_id);

-- A link joins two records of one challenge. Looking up what grew out of a
-- record (for a bee that has read it) walks the links by their source.
CREATE INDEX IF NOT EXISTS idx_links_src ON links(src_kind, src_id);
