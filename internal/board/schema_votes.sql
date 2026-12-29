-- Evidence-backed operator votes (confirm / question) on blackboard records.
CREATE TABLE IF NOT EXISTS record_votes (
    challenge_id TEXT NOT NULL,
    record_kind TEXT NOT NULL,
    record_id TEXT NOT NULL,
    operator_id TEXT NOT NULL,
    stance TEXT NOT NULL,
    evidence_json TEXT NOT NULL DEFAULT '[]',
    created_at INTEGER NOT NULL,
    PRIMARY KEY (record_kind, record_id, operator_id)
);
CREATE INDEX IF NOT EXISTS idx_votes_chal ON record_votes(challenge_id, record_id);

CREATE TABLE IF NOT EXISTS rebuttals (
    message_id TEXT PRIMARY KEY,
    challenge_id TEXT NOT NULL
);

-- Commander rulings on unresolved channel disputes or doubted conclusions.
CREATE TABLE IF NOT EXISTS rulings (
    message_id TEXT PRIMARY KEY,
    challenge_id TEXT NOT NULL,
    line_id TEXT NOT NULL DEFAULT '',
    body TEXT NOT NULL DEFAULT '',
    created_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_rulings_chal ON rulings(challenge_id);

CREATE TABLE IF NOT EXISTS difficulty_lowered (
    challenge_id TEXT PRIMARY KEY,
    at INTEGER NOT NULL
);
