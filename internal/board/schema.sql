PRAGMA journal_mode = WAL;
PRAGMA synchronous = NORMAL;
PRAGMA foreign_keys = ON;
PRAGMA busy_timeout = 5000;

-- 1. Challenges / Workspaces (CTF targets or Pentest engagements)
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
    task_kind TEXT NOT NULL DEFAULT 'ctf',
    workspace_dir TEXT NOT NULL DEFAULT '',
    stalled_active_sec INTEGER NOT NULL DEFAULT 0,
    milestone_mask INTEGER NOT NULL DEFAULT 0,
    milestone_flags INTEGER NOT NULL DEFAULT 0,
    updated_at INTEGER NOT NULL
);

-- 2. Artifacts on disk (>4KB raw command outputs, source dumps, scripts)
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

-- 3. Core Security Table 1: Two-Level Asset & Credential Vault (task + workspace)
CREATE TABLE IF NOT EXISTS vault_items (
    id TEXT PRIMARY KEY,
    scope TEXT NOT NULL DEFAULT 'workspace',
    task_id TEXT NOT NULL DEFAULT '',
    workspace_id TEXT NOT NULL DEFAULT '',
    kind TEXT NOT NULL,
    target TEXT NOT NULL DEFAULT '',
    title TEXT NOT NULL,
    data_json TEXT NOT NULL DEFAULT '{}',
    status TEXT NOT NULL DEFAULT 'candidate',
    artifact_id TEXT NOT NULL DEFAULT '',
    created_by TEXT NOT NULL DEFAULT '',
    updated_at INTEGER NOT NULL DEFAULT 0
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_vault_dedup ON vault_items(scope, task_id, workspace_id, kind, target, title);
CREATE INDEX IF NOT EXISTS idx_vault_lookup ON vault_items(workspace_id, scope, status, updated_at);

-- 4. Core Security Table 2: Verified Findings / Security Mechanisms
CREATE TABLE IF NOT EXISTS facts (
    id TEXT PRIMARY KEY,
    challenge_id TEXT NOT NULL,
    kind TEXT NOT NULL,
    title TEXT NOT NULL,
    summary TEXT NOT NULL,
    target TEXT NOT NULL DEFAULT '',
    vuln_class TEXT NOT NULL DEFAULT '',
    severity TEXT NOT NULL DEFAULT 'info',
    repro_steps TEXT NOT NULL DEFAULT '',
    verification_status TEXT NOT NULL DEFAULT 'unverified',
    verified_by TEXT NOT NULL DEFAULT '',
    evidence_artifact_id TEXT NOT NULL DEFAULT '',
    creator_operator TEXT NOT NULL,
    created_at INTEGER NOT NULL,
    FOREIGN KEY (challenge_id) REFERENCES challenges(id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS idx_facts_chal ON facts(challenge_id, created_at);

-- 5. Core Security Table 3: Shared Intel Pool + Exclusive Claim Leases
CREATE TABLE IF NOT EXISTS signals (
    id TEXT PRIMARY KEY,
    challenge_id TEXT NOT NULL,
    kind TEXT NOT NULL,
    target TEXT NOT NULL DEFAULT '',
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

-- 6. Core Security Table 4: Objective Non-Blocking Attempts Log
CREATE TABLE IF NOT EXISTS attempts (
    id TEXT PRIMARY KEY,
    workspace_id TEXT NOT NULL,
    target TEXT NOT NULL DEFAULT '',
    action TEXT NOT NULL,
    exact_scope TEXT NOT NULL DEFAULT '',
    observed TEXT NOT NULL DEFAULT '',
    artifact_id TEXT NOT NULL DEFAULT '',
    operator_id TEXT NOT NULL DEFAULT '',
    created_at INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_attempts_ws ON attempts(workspace_id, created_at);

-- 7. Execution, Telemetry, Provenance Guard, and Lightweight Peer Pulse
CREATE TABLE IF NOT EXISTS flag_ledger (
    flag_value TEXT PRIMARY KEY,
    challenge_id TEXT NOT NULL,
    artifact_id TEXT NOT NULL,
    status TEXT NOT NULL DEFAULT 'pending',
    attempts INTEGER NOT NULL DEFAULT 0,
    last_response TEXT NOT NULL DEFAULT '',
    run_id TEXT NOT NULL DEFAULT '',
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_flag_ledger_chal ON flag_ledger(challenge_id, status);

CREATE TABLE IF NOT EXISTS token_ledger (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    challenge_id TEXT NOT NULL,
    operator_id TEXT NOT NULL,
    model_id TEXT NOT NULL,
    tier TEXT NOT NULL,
    prompt_tokens INTEGER NOT NULL,
    completion_tokens INTEGER NOT NULL,
    cost_usd REAL NOT NULL,
    run_id TEXT NOT NULL DEFAULT '',
    created_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_token_ledger_chal ON token_ledger(challenge_id, created_at);
CREATE INDEX IF NOT EXISTS idx_token_ledger_operator ON token_ledger(operator_id);

CREATE TABLE IF NOT EXISTS guard_events (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    created_at INTEGER NOT NULL,
    kind TEXT NOT NULL,
    challenge_id TEXT NOT NULL DEFAULT '',
    detail TEXT NOT NULL,
    run_id TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_guard_events_chal ON guard_events(challenge_id, kind);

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
    turns INTEGER NOT NULL DEFAULT 0,
    run_id TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_operator_runs_chal ON operator_runs(challenge_id, started_ns);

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

CREATE TABLE IF NOT EXISTS chat_messages (
    channel TEXT NOT NULL,
    seq INTEGER NOT NULL,
    id TEXT NOT NULL,
    author_operator TEXT NOT NULL,
    author_role TEXT NOT NULL DEFAULT '',
    kind TEXT NOT NULL,
    body TEXT NOT NULL,
    reply_to TEXT NOT NULL DEFAULT '',
    artifact_id TEXT NOT NULL DEFAULT '',
    dedup_key TEXT NOT NULL,
    run_id TEXT NOT NULL DEFAULT '',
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

CREATE TABLE IF NOT EXISTS runs (
    id TEXT PRIMARY KEY,
    label TEXT NOT NULL DEFAULT '',
    mode TEXT NOT NULL DEFAULT '',
    started_at INTEGER NOT NULL,
    ended_at INTEGER NOT NULL DEFAULT 0,
    status TEXT NOT NULL DEFAULT 'running',
    allowlist_json TEXT NOT NULL DEFAULT '[]',
    models_json TEXT NOT NULL DEFAULT '[]',
    summary_json TEXT NOT NULL DEFAULT '{}'
);

CREATE TABLE IF NOT EXISTS message_translations (
    cache_key TEXT NOT NULL,
    lang TEXT NOT NULL,
    body TEXT NOT NULL,
    created_at INTEGER NOT NULL,
    PRIMARY KEY (cache_key, lang)
);

-- 8. Console / Egress / Masking / Manual Pentest Persistence
CREATE TABLE IF NOT EXISTS app_settings (
    key TEXT PRIMARY KEY,
    value TEXT NOT NULL,
    updated_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS data_mask_hits (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    kind TEXT NOT NULL,
    category TEXT NOT NULL,
    by_finder TEXT NOT NULL,
    action TEXT NOT NULL,
    head TEXT NOT NULL,
    placeholder TEXT NOT NULL,
    value TEXT NOT NULL,
    session_id TEXT NOT NULL DEFAULT '',
    length INTEGER NOT NULL DEFAULT 0,
    created_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_data_mask_hits_created ON data_mask_hits(created_at DESC);

CREATE TABLE IF NOT EXISTS remote_servers (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL,
    host TEXT NOT NULL,
    port INTEGER NOT NULL DEFAULT 22,
    username TEXT NOT NULL DEFAULT 'root',
    auth_type TEXT NOT NULL DEFAULT 'password',
    secret_enc TEXT NOT NULL DEFAULT '',
    passphrase_enc TEXT NOT NULL DEFAULT '',
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS egress_profiles (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL,
    active INTEGER NOT NULL DEFAULT 0,
    config_json TEXT NOT NULL,
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS egress_command_lists (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL,
    commands_json TEXT NOT NULL,
    is_default INTEGER NOT NULL DEFAULT 0,
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS manual_tasks (
    id TEXT PRIMARY KEY,
    title TEXT NOT NULL,
    kind TEXT NOT NULL DEFAULT 'pentest',
    write_policy TEXT NOT NULL DEFAULT '',
    addresses_json TEXT NOT NULL DEFAULT '[]',
    workspace_dir TEXT NOT NULL DEFAULT '',
    role TEXT NOT NULL DEFAULT '',
    goals_json TEXT NOT NULL DEFAULT '[]',
    rules_json TEXT NOT NULL DEFAULT '[]',
    forbidden_json TEXT NOT NULL DEFAULT '[]',
    credentials_json TEXT NOT NULL DEFAULT '[]',
    deliverables_json TEXT NOT NULL DEFAULT '[]',
    status TEXT NOT NULL DEFAULT 'active',
    session_id TEXT NOT NULL DEFAULT '',
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS user_chat_sessions (
    id TEXT PRIMARY KEY,
    title TEXT NOT NULL,
    task_id TEXT NOT NULL DEFAULT '',
    draft_json TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL DEFAULT 'draft',
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS user_chat_messages (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    session_id TEXT NOT NULL,
    role TEXT NOT NULL,
    body TEXT NOT NULL,
    meta_json TEXT NOT NULL DEFAULT '',
    created_at INTEGER NOT NULL,
    FOREIGN KEY (session_id) REFERENCES user_chat_sessions(id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS idx_user_chat_messages_sess ON user_chat_messages(session_id, id ASC);
