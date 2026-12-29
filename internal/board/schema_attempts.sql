-- Lead attempt history recorded when an operator claims and settles a signal.
--   open       the operator is currently working on the lead
--   progress   the operator produced a downstream fact/signal or solved the lead
--   failed     the operator exhausted the approach without progress
--   timeout    the operator timed out or was stopped before concluding

CREATE TABLE IF NOT EXISTS signal_attempts (
    id TEXT PRIMARY KEY,
    challenge_id TEXT NOT NULL,
    signal_id TEXT NOT NULL,
    operator_id TEXT NOT NULL,
    role TEXT NOT NULL DEFAULT '',
    approach TEXT NOT NULL DEFAULT '',
    outcome TEXT NOT NULL DEFAULT 'open',
    note TEXT NOT NULL DEFAULT '',
    started_at INTEGER NOT NULL,
    ended_at INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_attempts_signal ON signal_attempts(signal_id, started_at);
CREATE INDEX IF NOT EXISTS idx_attempts_chal ON signal_attempts(challenge_id, signal_id);

CREATE INDEX IF NOT EXISTS idx_links_src ON links(src_kind, src_id);
