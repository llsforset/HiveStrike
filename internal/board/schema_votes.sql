-- What the blackboard remembers about votes. A bee that has seen the evidence
-- a record rests on may say of the record that it holds (confirm) or that it
-- doubts it (question); each vote names the evidence the bee saw. One bee has
-- one vote on one record: a later vote takes the place of the earlier one.
-- Every row is written by a bee through its tool, and the record voted on and
-- the evidence it names are checked against the board before the row is
-- written, so nothing here is inferred or made up.
CREATE TABLE IF NOT EXISTS record_votes (
    challenge_id TEXT NOT NULL,
    record_kind TEXT NOT NULL,
    record_id TEXT NOT NULL,
    bee_id TEXT NOT NULL,
    stance TEXT NOT NULL,
    evidence_json TEXT NOT NULL DEFAULT '[]',
    created_at INTEGER NOT NULL,
    PRIMARY KEY (record_kind, record_id, bee_id)
);
CREATE INDEX IF NOT EXISTS idx_votes_chal ON record_votes(challenge_id, record_id);

-- A rebuttal is a reply that says another message of the room is wrong. The
-- engine writes the row when it posts the rebuttal a bee wrote in its final
-- report; a reply that says "noted" is no rebuttal and has no row. The row
-- is what tells a dispute (a rebuttal its author never answered) from any
-- other reply.
CREATE TABLE IF NOT EXISTS rebuttals (
    message_id TEXT PRIMARY KEY,
    challenge_id TEXT NOT NULL
);

-- A ruling is the queen's word on a message of a room: a dispute nobody
-- settled, a conclusion a bee doubted. One row per message: the queen rules
-- on a message once, whatever it has to say later. line_id is the queen's
-- line in the room that says it, so that the bees read the ruling where the
-- message stands.
CREATE TABLE IF NOT EXISTS rulings (
    message_id TEXT PRIMARY KEY,
    challenge_id TEXT NOT NULL,
    line_id TEXT NOT NULL DEFAULT '',
    body TEXT NOT NULL DEFAULT '',
    created_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_rulings_chal ON rulings(challenge_id);

-- The difficulty of a challenge is lowered for a solve that came fast once.
-- The solved challenge and its short time stay the same on every tick of the
-- queen, so the board keeps that the correction was made.
CREATE TABLE IF NOT EXISTS difficulty_lowered (
    challenge_id TEXT PRIMARY KEY,
    at INTEGER NOT NULL
);
