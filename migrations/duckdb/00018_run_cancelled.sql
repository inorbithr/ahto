-- The cancelled state of a run (atlas/rfc/0030, C): a run stopped on request ends
-- cancelled and keeps what it had. The state column carries a CHECK that names the
-- states, and DuckDB cannot drop or change a CHECK, so the table is rebuilt without it:
-- the transition table in src/runs/state.go is the one list of states (the store is the
-- only writer). Every column and every row is kept, with the same defaults. Nothing else
-- references runs.

-- +goose Up
CREATE TABLE runs_new (
    id          VARCHAR PRIMARY KEY,
    task_id     VARCHAR,
    agent       VARCHAR NOT NULL,
    base_commit VARCHAR NOT NULL DEFAULT '',
    peer        VARCHAR NOT NULL DEFAULT '',
    state       VARCHAR NOT NULL,
    created_at  TIMESTAMPTZ NOT NULL,
    queued_at   TIMESTAMPTZ NOT NULL,
    assigned_at TIMESTAMPTZ,
    started_at  TIMESTAMPTZ,
    ended_at    TIMESTAMPTZ,            -- finished, failed, lost or cancelled
    lease_until TIMESTAMPTZ,
    exit_code   INTEGER,
    error       VARCHAR NOT NULL DEFAULT '',
    last_seq    BIGINT  NOT NULL,
    provider    VARCHAR DEFAULT '',
    repo        VARCHAR DEFAULT '',
    model       VARCHAR DEFAULT '',
    input_tokens  BIGINT DEFAULT 0,
    output_tokens BIGINT DEFAULT 0,
    cached_tokens BIGINT DEFAULT 0,
    cost_usd    DOUBLE DEFAULT 0,
    turns       INTEGER DEFAULT 0,
    tool_calls  INTEGER DEFAULT 0,
    failed_tool_calls INTEGER DEFAULT 0,
    started_by  VARCHAR,
    answer      VARCHAR DEFAULT '',
    answer_truncated BOOLEAN DEFAULT false,
    answer_bytes BIGINT DEFAULT 0
);
INSERT INTO runs_new
SELECT id, task_id, agent, base_commit, peer, state, created_at, queued_at, assigned_at, started_at, ended_at,
       lease_until, exit_code, error, last_seq, provider, repo, model, input_tokens, output_tokens, cached_tokens,
       cost_usd, turns, tool_calls, failed_tool_calls, started_by, answer, answer_truncated, answer_bytes
FROM runs;
DROP TABLE runs;
ALTER TABLE runs_new RENAME TO runs;

-- +goose Down
-- A cancelled run reads as failed again, then the CHECK of 00004 comes back.
UPDATE runs SET state = 'failed' WHERE state = 'cancelled';
CREATE TABLE runs_old (
    id          VARCHAR PRIMARY KEY,
    task_id     VARCHAR,
    agent       VARCHAR NOT NULL,
    base_commit VARCHAR NOT NULL DEFAULT '',
    peer        VARCHAR NOT NULL DEFAULT '',
    state       VARCHAR NOT NULL CHECK (state IN ('queued', 'assigned', 'running', 'finished', 'failed', 'lost')),
    created_at  TIMESTAMPTZ NOT NULL,
    queued_at   TIMESTAMPTZ NOT NULL,
    assigned_at TIMESTAMPTZ,
    started_at  TIMESTAMPTZ,
    ended_at    TIMESTAMPTZ,
    lease_until TIMESTAMPTZ,
    exit_code   INTEGER,
    error       VARCHAR NOT NULL DEFAULT '',
    last_seq    BIGINT  NOT NULL,
    provider    VARCHAR DEFAULT '',
    repo        VARCHAR DEFAULT '',
    model       VARCHAR DEFAULT '',
    input_tokens  BIGINT DEFAULT 0,
    output_tokens BIGINT DEFAULT 0,
    cached_tokens BIGINT DEFAULT 0,
    cost_usd    DOUBLE DEFAULT 0,
    turns       INTEGER DEFAULT 0,
    tool_calls  INTEGER DEFAULT 0,
    failed_tool_calls INTEGER DEFAULT 0,
    started_by  VARCHAR,
    answer      VARCHAR DEFAULT '',
    answer_truncated BOOLEAN DEFAULT false,
    answer_bytes BIGINT DEFAULT 0
);
INSERT INTO runs_old
SELECT id, task_id, agent, base_commit, peer, state, created_at, queued_at, assigned_at, started_at, ended_at,
       lease_until, exit_code, error, last_seq, provider, repo, model, input_tokens, output_tokens, cached_tokens,
       cost_usd, turns, tool_calls, failed_tool_calls, started_by, answer, answer_truncated, answer_bytes
FROM runs;
DROP TABLE runs;
ALTER TABLE runs_old RENAME TO runs;
