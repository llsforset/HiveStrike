-- What the blackboard knows beyond its records: how the records are joined,
-- which operator ran when, what was said in the tactical channels, and what
-- the Commander planned. Every row here is written on a recorded event.

CREATE TABLE IF NOT EXISTS links (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    src_kind TEXT NOT NULL,
    src_id TEXT NOT NULL,
    dst_kind TEXT NOT NULL,
    dst_id TEXT NOT NULL,
    kind TEXT NOT NULL,
    challenge_id TEXT NOT NULL,
    evidence TEXT NOT NULL DEFAULT '',
    created_at INTEGER NOT NULL,
    UNIQUE (src_kind, src_id, dst_kind, dst_id, kind)
);
CREATE INDEX IF NOT EXISTS idx_links_chal ON links(challenge_id, id);
CREATE INDEX IF NOT EXISTS idx_links_dst ON links(dst_kind, dst_id);

-- One row per operator deployment, written on launch and closed on exit.
CREATE TABLE IF NOT EXISTS operator_runs (
    id TEXT PRIMARY KEY,
    challenge_id TEXT NOT NULL,
    role TEXT NOT NULL,
    tier TEXT NOT NULL,
    profile_id TEXT NOT NULL DEFAULT '',
    started_at INTEGER NOT NULL,
    started_ns INTEGER NOT NULL,
    ended_at INTEGER NOT NULL DEFAULT 0,
    mission TEXT NOT NULL DEFAULT '',
    claimed_signal_id TEXT NOT NULL DEFAULT '',
    outcome TEXT NOT NULL DEFAULT '',
    turns INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_operator_runs_chal ON operator_runs(challenge_id, started_ns);

-- Each inspection the observer took at an active operator.
CREATE TABLE IF NOT EXISTS operator_looks (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    operator_id TEXT NOT NULL,
    challenge_id TEXT NOT NULL DEFAULT '',
    at INTEGER NOT NULL,
    ran TEXT NOT NULL DEFAULT '',
    by_who TEXT NOT NULL DEFAULT '',
    action TEXT NOT NULL DEFAULT '',
    working TEXT NOT NULL DEFAULT '',
    reason TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_operator_looks_op ON operator_looks(operator_id, id);

CREATE TABLE IF NOT EXISTS dead_way_parts (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    dead_id TEXT NOT NULL,
    challenge_id TEXT NOT NULL,
    kind TEXT NOT NULL,
    text TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_dead_way_parts_dead ON dead_way_parts(dead_id);

-- Records an operator had read when deployed (its causal cone baseline).
CREATE TABLE IF NOT EXISTS operator_reads (
    operator_id TEXT NOT NULL,
    rec_kind TEXT NOT NULL,
    rec_id TEXT NOT NULL,
    PRIMARY KEY (operator_id, rec_kind, rec_id)
);

-- A tactical plan issued by the Commander for one challenge at one stage.
CREATE TABLE IF NOT EXISTS plans (
    id TEXT PRIMARY KEY,
    challenge_id TEXT NOT NULL,
    action TEXT NOT NULL,
    tier TEXT NOT NULL,
    source TEXT NOT NULL,
    rationale TEXT NOT NULL,
    division TEXT NOT NULL,
    board_version INTEGER NOT NULL DEFAULT 0,
    created_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_plans_chal ON plans(challenge_id, created_at);

CREATE TABLE IF NOT EXISTS plan_roles (
    plan_id TEXT NOT NULL,
    idx INTEGER NOT NULL,
    role TEXT NOT NULL,
    count INTEGER NOT NULL,
    lane TEXT NOT NULL DEFAULT '',
    scope_key TEXT NOT NULL DEFAULT '',
    focus TEXT NOT NULL DEFAULT '',
    goal TEXT NOT NULL DEFAULT '',
    accept_check TEXT NOT NULL DEFAULT '',
    deps_json TEXT NOT NULL DEFAULT '[]',
    read_only INTEGER NOT NULL DEFAULT 0,
    signal_id TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (plan_id, idx)
);

-- Per-operator tool execution audit log.
CREATE TABLE IF NOT EXISTS operator_calls (
    operator_id TEXT NOT NULL,
    idx INTEGER NOT NULL,
    turn INTEGER NOT NULL,
    tool TEXT NOT NULL,
    arguments TEXT NOT NULL,
    result TEXT NOT NULL,
    at INTEGER NOT NULL,
    PRIMARY KEY (operator_id, idx)
);

-- Tactical channels (one per challenge plus global HQ broadcast).
CREATE TABLE IF NOT EXISTS chat_messages (
    channel TEXT NOT NULL,
    seq INTEGER NOT NULL,
    id TEXT NOT NULL,
    author_operator TEXT NOT NULL,
    author_role TEXT NOT NULL DEFAULT '',
    kind TEXT NOT NULL,
    body TEXT NOT NULL,
    reply_to TEXT NOT NULL DEFAULT '',
    based_on_json TEXT NOT NULL DEFAULT '[]',
    artifact_id TEXT NOT NULL DEFAULT '',
    relay_of TEXT NOT NULL DEFAULT '',
    dedup_key TEXT NOT NULL,
    created_at INTEGER NOT NULL,
    PRIMARY KEY (channel, seq)
);
CREATE INDEX IF NOT EXISTS idx_chat_id ON chat_messages(id);
CREATE INDEX IF NOT EXISTS idx_chat_dedup ON chat_messages(channel, dedup_key);

CREATE TABLE IF NOT EXISTS chat_reads (
    operator_id TEXT NOT NULL,
    message_id TEXT NOT NULL,
    PRIMARY KEY (operator_id, message_id)
);

CREATE TABLE IF NOT EXISTS help_requests (
    message_id TEXT PRIMARY KEY,
    channel TEXT NOT NULL,
    operator_id TEXT NOT NULL,
    status TEXT NOT NULL DEFAULT 'open',
    reply_count INTEGER NOT NULL DEFAULT 0,
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_help_status ON help_requests(status, created_at);
