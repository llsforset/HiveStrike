PRAGMA journal_mode = WAL;
PRAGMA synchronous = NORMAL;
PRAGMA foreign_keys = ON;
PRAGMA busy_timeout = 5000;

CREATE TABLE IF NOT EXISTS challenges (
    id TEXT PRIMARY KEY,
    title TEXT NOT NULL,
    description TEXT NOT NULL,
    target_endpoints_json TEXT NOT NULL,
    allowed_cidrs_json TEXT NOT NULL,
    track TEXT NOT NULL DEFAULT 'unknown',
    difficulty TEXT NOT NULL DEFAULT 'unknown',
    status TEXT NOT NULL DEFAULT 'pending',
    base_points INTEGER NOT NULL DEFAULT 100,
    hint_cost INTEGER NOT NULL DEFAULT 0,
    hint_unlocked INTEGER NOT NULL DEFAULT 0,
    first_started_at INTEGER NOT NULL DEFAULT 0,
    elapsed_sec INTEGER NOT NULL DEFAULT 0,
    active_elapsed_sec INTEGER NOT NULL DEFAULT 0,
    budget_bonus_sec INTEGER NOT NULL DEFAULT 0,
    container_starts INTEGER NOT NULL DEFAULT 0,
    reset_count INTEGER NOT NULL DEFAULT 0,
    park_count INTEGER NOT NULL DEFAULT 0,
    flag_submitted TEXT NOT NULL DEFAULT '',
    board_version INTEGER NOT NULL DEFAULT 1,
    task_kind TEXT NOT NULL DEFAULT '',
    write_policy TEXT NOT NULL DEFAULT '',
    workspace_dir TEXT NOT NULL DEFAULT '',
    updated_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS artifacts (
    id TEXT PRIMARY KEY,
    challenge_id TEXT NOT NULL,
    kind TEXT NOT NULL,
    file_path TEXT NOT NULL,
    sha256 TEXT NOT NULL,
    size_bytes INTEGER NOT NULL,
    created_at INTEGER NOT NULL,
    FOREIGN KEY (challenge_id) REFERENCES challenges(id) ON DELETE CASCADE
);

CREATE TABLE IF NOT EXISTS facts (
    id TEXT PRIMARY KEY,
    challenge_id TEXT NOT NULL,
    kind TEXT NOT NULL,
    title TEXT NOT NULL,
    summary TEXT NOT NULL,
    evidence_artifact_id TEXT NOT NULL DEFAULT '',
    creator_operator TEXT NOT NULL,
    created_at INTEGER NOT NULL,
    FOREIGN KEY (challenge_id) REFERENCES challenges(id) ON DELETE CASCADE
);

CREATE TABLE IF NOT EXISTS signals (
    id TEXT PRIMARY KEY,
    challenge_id TEXT NOT NULL,
    kind TEXT NOT NULL,
    title TEXT NOT NULL,
    payload_json TEXT NOT NULL,
    evidence_artifact_id TEXT NOT NULL DEFAULT '',
    priority_base REAL NOT NULL DEFAULT 1.0,
    half_life_sec REAL NOT NULL DEFAULT 3600.0,
    resolved INTEGER NOT NULL DEFAULT 0,
    creator_operator TEXT NOT NULL,
    created_at INTEGER NOT NULL,
    FOREIGN KEY (challenge_id) REFERENCES challenges(id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS idx_signals_chal_res ON signals(challenge_id, resolved);

CREATE TABLE IF NOT EXISTS signal_leases (
    signal_id TEXT NOT NULL,
    angle TEXT NOT NULL DEFAULT 'primary',
    owner_operator TEXT NOT NULL,
    expires_at INTEGER NOT NULL,
    PRIMARY KEY (signal_id, angle),
    FOREIGN KEY (signal_id) REFERENCES signals(id) ON DELETE CASCADE
);

CREATE TABLE IF NOT EXISTS dead_ends (
    id TEXT PRIMARY KEY,
    challenge_id TEXT NOT NULL,
    fingerprint TEXT NOT NULL,
    reason TEXT NOT NULL,
    creator_operator TEXT NOT NULL,
    created_at INTEGER NOT NULL,
    FOREIGN KEY (challenge_id) REFERENCES challenges(id) ON DELETE CASCADE
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_dead_ends_unique ON dead_ends(challenge_id, fingerprint);

CREATE TABLE IF NOT EXISTS campaign_memory (
    id TEXT PRIMARY KEY,
    track TEXT NOT NULL,
    family_tag TEXT NOT NULL,
    fingerprint TEXT NOT NULL,
    winning_chain TEXT NOT NULL,
    pitfalls TEXT NOT NULL DEFAULT '',
    success_count INTEGER NOT NULL DEFAULT 1,
    updated_at INTEGER NOT NULL
);

CREATE VIRTUAL TABLE IF NOT EXISTS campaign_memory_fts USING fts5(
    id UNINDEXED,
    track,
    family_tag,
    fingerprint,
    winning_chain,
    content='campaign_memory',
    content_rowid='rowid',
    tokenize='trigram'
);

CREATE TRIGGER IF NOT EXISTS cm_ai AFTER INSERT ON campaign_memory BEGIN
    INSERT INTO campaign_memory_fts(rowid, id, track, family_tag, fingerprint, winning_chain)
    VALUES (new.rowid, new.id, new.track, new.family_tag, new.fingerprint, new.winning_chain);
END;

CREATE TRIGGER IF NOT EXISTS cm_au AFTER UPDATE ON campaign_memory BEGIN
    INSERT INTO campaign_memory_fts(campaign_memory_fts, rowid, id, track, family_tag, fingerprint, winning_chain)
    VALUES ('delete', old.rowid, old.id, old.track, old.family_tag, old.fingerprint, old.winning_chain);
    INSERT INTO campaign_memory_fts(rowid, id, track, family_tag, fingerprint, winning_chain)
    VALUES (new.rowid, new.id, new.track, new.family_tag, new.fingerprint, new.winning_chain);
END;

CREATE TABLE IF NOT EXISTS flag_ledger (
    flag_value TEXT PRIMARY KEY,
    challenge_id TEXT NOT NULL,
    artifact_id TEXT NOT NULL,
    status TEXT NOT NULL DEFAULT 'pending',
    attempts INTEGER NOT NULL DEFAULT 0,
    last_response TEXT NOT NULL DEFAULT '',
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS token_ledger (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    challenge_id TEXT NOT NULL,
    operator_id TEXT NOT NULL,
    model_id TEXT NOT NULL,
    tier TEXT NOT NULL,
    prompt_tokens INTEGER NOT NULL,
    completion_tokens INTEGER NOT NULL,
    cost_usd REAL NOT NULL,
    created_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_token_ledger_chal ON token_ledger(challenge_id);
CREATE INDEX IF NOT EXISTS idx_token_ledger_operator ON token_ledger(operator_id);

CREATE TABLE IF NOT EXISTS guard_events (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    created_at INTEGER NOT NULL,
    kind TEXT NOT NULL,
    challenge_id TEXT NOT NULL DEFAULT '',
    detail TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_guard_events_kind ON guard_events(kind, created_at);
