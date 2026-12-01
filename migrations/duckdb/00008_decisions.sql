-- The decisions of the decide service (atlas/rfc/0039-typed-decisions.md): one row per
-- Decide call. It holds a hash of the state and of the question names, never the state or
-- the questions, so the file can be read without reading what was decided about. The
-- answers are the settled answers: the pick, the probabilities, the confidence and whether
-- the call abstained.

-- +goose Up
CREATE TABLE decisions (
    id              VARCHAR PRIMARY KEY,    -- ULID
    decided_at      TIMESTAMPTZ NOT NULL,
    caller          VARCHAR NOT NULL,       -- the person, or loopback
    provider        VARCHAR NOT NULL,       -- local, jev or agent
    model           VARCHAR NOT NULL DEFAULT '',
    questions_hash  VARCHAR NOT NULL,       -- sha256 of the sorted question names
    state_hash      VARCHAR NOT NULL,       -- sha256 of the state
    answers         VARCHAR NOT NULL,       -- JSON: the answers by question name
    latency_ms      BIGINT NOT NULL,
    abstained       BOOLEAN NOT NULL        -- whether any answer abstained
);

CREATE INDEX decisions_decided_at ON decisions (decided_at);

-- +goose Down
DROP INDEX decisions_decided_at;
DROP TABLE decisions;
