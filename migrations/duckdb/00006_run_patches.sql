-- What an agent run changed (atlas/rfc/0033-agent-runs-in-sql.md). The run's patch
-- summary lands in run_patches in the same transaction as its patch event, at run end;
-- the diff itself is never stored, only its hash. Every text in it was cleaned like an
-- event's text. runs gains the sandbox provider and the repository the run worked on.
-- DuckDB adds no column with a constraint, so both have only their default, which the
-- rows already there take; the store always writes them.

-- +goose Up
ALTER TABLE runs ADD COLUMN provider VARCHAR DEFAULT ''; -- the sandbox provider, '' for none
ALTER TABLE runs ADD COLUMN repo VARCHAR DEFAULT '';     -- the repository URL, '' for none

CREATE TABLE run_patches (
    run_id         VARCHAR PRIMARY KEY,
    files          VARCHAR[] NOT NULL,  -- the paths the diff touches
    commands       VARCHAR[] NOT NULL,  -- the commands the agent ran
    hosts          VARCHAR[] NOT NULL,  -- the hosts it reached
    refused_hosts  VARCHAR[] NOT NULL,  -- the hosts egress refused
    base_commit    VARCHAR NOT NULL,    -- the commit the run started from
    diff_sha256    VARCHAR NOT NULL,    -- the hash of the whole diff
    diff_truncated BOOLEAN NOT NULL,    -- the diff was cut at its size limit
    lists_cut      BOOLEAN NOT NULL     -- a list was cut at its size limit
);

-- +goose Down
DROP TABLE run_patches;
ALTER TABLE runs DROP COLUMN repo;
ALTER TABLE runs DROP COLUMN provider;
