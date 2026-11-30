-- The run table of a node (atlas/rfc/0024-run-table.md): one row per agent run and an
-- append-only log of what happened to it. A row changes state only by a compare and set
-- on its current state; every change adds the event with the run's next seq in the same
-- transaction, so a watcher that read up to seq N resumes with the events after N.

-- +goose Up
CREATE TABLE runs (
    id          VARCHAR PRIMARY KEY,    -- ULID
    task_id     VARCHAR,                -- the task the run serves; NULL for none
    agent       VARCHAR NOT NULL,       -- the agent's name in the agent registry
    base_commit VARCHAR NOT NULL DEFAULT '',
    peer        VARCHAR NOT NULL DEFAULT '', -- the peer it is assigned to; '' while queued
    state       VARCHAR NOT NULL CHECK (state IN ('queued', 'assigned', 'running', 'finished', 'failed', 'lost')),
    created_at  TIMESTAMPTZ NOT NULL,
    queued_at   TIMESTAMPTZ NOT NULL,   -- the last time it entered queued
    assigned_at TIMESTAMPTZ,
    started_at  TIMESTAMPTZ,
    ended_at    TIMESTAMPTZ,            -- finished, failed or lost
    lease_until TIMESTAMPTZ,            -- set while assigned or running
    exit_code   INTEGER,
    error       VARCHAR NOT NULL DEFAULT '',
    last_seq    BIGINT  NOT NULL        -- the seq of the run's newest event
);

CREATE TABLE run_events (
    run_id      VARCHAR NOT NULL,
    seq         BIGINT  NOT NULL,       -- 1, 2, 3 ... per run, with no gaps
    happened_at TIMESTAMPTZ NOT NULL,
    kind        VARCHAR NOT NULL,       -- 'state' for a transition, else what the writer names
    from_state  VARCHAR NOT NULL DEFAULT '',
    to_state    VARCHAR NOT NULL DEFAULT '',
    peer        VARCHAR NOT NULL DEFAULT '',
    text        VARCHAR NOT NULL DEFAULT '',
    PRIMARY KEY (run_id, seq)
);

-- +goose Down
DROP TABLE run_events;
DROP TABLE runs;
