-- Record probes (atlas/prd/0005): a probe of kind 'record' follows the call that ran its
-- line and sends each site that call runs as one step. DuckDB changes no CHECK on a
-- table already there, so debug_probes is made again with the wider check and its rows
-- copied over. The table holds a few rows a day and nothing refers to it.

-- +goose Up
CREATE TABLE debug_probes_next (
    id           VARCHAR PRIMARY KEY,  -- ULID
    service      VARCHAR NOT NULL,     -- service.name of the build
    version      VARCHAR NOT NULL,     -- service.version of the build
    file         VARCHAR NOT NULL,     -- the path as the build reports code.file.path
    line         INTEGER NOT NULL,
    kind         VARCHAR NOT NULL CHECK (kind IN ('snapshot', 'logpoint', 'record')),
    message      VARCHAR NOT NULL,     -- a logpoint's text; '' for a snapshot or a record
    state        VARCHAR NOT NULL CHECK (state IN ('pending', 'live', 'done', 'expired', 'removed')),
    requested_by VARCHAR NOT NULL,     -- the person, else 'local'
    approved_by  VARCHAR NOT NULL,     -- '' until approved
    created_us   BIGINT  NOT NULL,
    approved_us  BIGINT  NOT NULL,     -- 0 until approved
    ended_us     BIGINT  NOT NULL,     -- 0 until done, expired or removed
    expires_us   BIGINT  NOT NULL,     -- a pending probe lapses then too
    hits         INTEGER NOT NULL,     -- a record probe counts each step as a hit
    max_hits     INTEGER NOT NULL
);
INSERT INTO debug_probes_next SELECT * FROM debug_probes;
DROP TABLE debug_probes;
ALTER TABLE debug_probes_next RENAME TO debug_probes;

-- +goose Down
-- The record probes go; their steps stay in debug_logs, like any probe's hits.
CREATE TABLE debug_probes_prev (
    id           VARCHAR PRIMARY KEY,
    service      VARCHAR NOT NULL,
    version      VARCHAR NOT NULL,
    file         VARCHAR NOT NULL,
    line         INTEGER NOT NULL,
    kind         VARCHAR NOT NULL CHECK (kind IN ('snapshot', 'logpoint')),
    message      VARCHAR NOT NULL,
    state        VARCHAR NOT NULL CHECK (state IN ('pending', 'live', 'done', 'expired', 'removed')),
    requested_by VARCHAR NOT NULL,
    approved_by  VARCHAR NOT NULL,
    created_us   BIGINT  NOT NULL,
    approved_us  BIGINT  NOT NULL,
    ended_us     BIGINT  NOT NULL,
    expires_us   BIGINT  NOT NULL,
    hits         INTEGER NOT NULL,
    max_hits     INTEGER NOT NULL
);
INSERT INTO debug_probes_prev SELECT * FROM debug_probes WHERE kind <> 'record';
DROP TABLE debug_probes;
ALTER TABLE debug_probes_prev RENAME TO debug_probes;
