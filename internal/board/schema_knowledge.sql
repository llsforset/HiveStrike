-- What the blackboard knows beyond its records: how the records are joined,
-- who ran when, what was said in the discussion rooms, and what the queen
-- planned. Every row here is written down by someone (a bee, the queen, the
-- engine on a recorded event) and none of it is inferred.

-- A link joins two records of one challenge.
--   based_on   the author of the destination says it built on the source
--              (based_on in a bee's final report or in a chat message; the
--              engine checks that each id exists on this challenge)
--   replies    a chat message answers another chat message
--   same_evidence  both records carry the same evidence artifact id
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

-- One row per bee run, written when the bee leaves and closed when it ends.
-- The transcripts hold every word of it; this row is what a page needs to
-- place it, and what keeps the claim on a signal after the lease is released.
CREATE TABLE IF NOT EXISTS bee_runs (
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
CREATE INDEX IF NOT EXISTS idx_bee_runs_chal ON bee_runs(challenge_id, started_ns);

-- Each look the observer took at a bee: when, how long the bee had run, by
-- which rule or by the model, what was done, and what the bee was doing. It
-- is written for the page, so that a person sees the observer at work.
CREATE TABLE IF NOT EXISTS bee_looks (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    bee_id TEXT NOT NULL,
    challenge_id TEXT NOT NULL DEFAULT '',
    at INTEGER NOT NULL,
    ran TEXT NOT NULL DEFAULT '',
    by_who TEXT NOT NULL DEFAULT '',
    action TEXT NOT NULL DEFAULT '',
    working TEXT NOT NULL DEFAULT '',
    reason TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_bee_looks_bee ON bee_looks(bee_id, id);

-- What a dead end is told in beyond its method, one row each: how much of
-- the method was tried (kind scope), why it leads nowhere (kind why), and a
-- word that tells the method in a command (kind match, as many as there are
-- words). The fence reads the matches to know a command that uses a method
-- recorded as dead, when the operator asked for that.
CREATE TABLE IF NOT EXISTS dead_way_parts (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    dead_id TEXT NOT NULL,
    challenge_id TEXT NOT NULL,
    kind TEXT NOT NULL,
    text TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_dead_way_parts_dead ON dead_way_parts(dead_id);

-- What a bee had read when it left: the records the board rendered into its
-- mission message. A record written later is not in it.
CREATE TABLE IF NOT EXISTS bee_reads (
    bee_id TEXT NOT NULL,
    rec_kind TEXT NOT NULL,
    rec_id TEXT NOT NULL,
    PRIMARY KEY (bee_id, rec_kind, rec_id)
);

-- A plan is what the queen decided for one challenge at one stage: who goes,
-- and where each one is sent. The ladder still decides when to escalate and
-- how much to spend; a plan decides the roles and the directions.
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
    signal_id TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (plan_id, idx)
);

-- What a bee asked its tools and what came back, one row per call, written
-- when the bee ends. The result is cut to a summary and carries the marks the
-- tools write: a refusal by a fence, a command cancelled before it finished,
-- a tool that failed. Target text sits in it, so a page shows it as text and
-- never as markup.
CREATE TABLE IF NOT EXISTS bee_calls (
    bee_id TEXT NOT NULL,
    idx INTEGER NOT NULL,
    turn INTEGER NOT NULL,
    tool TEXT NOT NULL,
    arguments TEXT NOT NULL,
    result TEXT NOT NULL,
    at INTEGER NOT NULL,
    PRIMARY KEY (bee_id, idx)
);

-- Discussion rooms. One channel per challenge (named by the challenge id)
-- and the global channel. seq counts inside a channel, so a message is
-- named "channel#seq" and that name is what a reply or a based_on refers to.
-- dedup_key is the body reduced to its letters and digits: the same message
-- is not accepted twice in one channel, whoever sends it.
CREATE TABLE IF NOT EXISTS chat_messages (
    channel TEXT NOT NULL,
    seq INTEGER NOT NULL,
    id TEXT NOT NULL,
    author_bee TEXT NOT NULL,
    author_role TEXT NOT NULL DEFAULT '',
    kind TEXT NOT NULL,
    body TEXT NOT NULL,
    reply_to TEXT NOT NULL DEFAULT '',
    based_on_json TEXT NOT NULL DEFAULT '[]',
    artifact_id TEXT NOT NULL DEFAULT '',
    -- relay_of names the challenge-channel message a copy in the global
    -- channel was published from.
    relay_of TEXT NOT NULL DEFAULT '',
    dedup_key TEXT NOT NULL,
    created_at INTEGER NOT NULL,
    PRIMARY KEY (channel, seq)
);
CREATE INDEX IF NOT EXISTS idx_chat_id ON chat_messages(id);
CREATE INDEX IF NOT EXISTS idx_chat_dedup ON chat_messages(channel, dedup_key);

-- Who has been handed which message, so a bee is told each one only once.
CREATE TABLE IF NOT EXISTS chat_reads (
    bee_id TEXT NOT NULL,
    message_id TEXT NOT NULL,
    PRIMARY KEY (bee_id, message_id)
);

-- A help request and how it stands. Open until the bee that asked says it is
-- done or leaves; answered as soon as a reply arrives.
CREATE TABLE IF NOT EXISTS help_requests (
    message_id TEXT PRIMARY KEY,
    channel TEXT NOT NULL,
    bee_id TEXT NOT NULL,
    status TEXT NOT NULL DEFAULT 'open',
    reply_count INTEGER NOT NULL DEFAULT 0,
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_help_status ON help_requests(status, created_at);
