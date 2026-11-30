-- Line probes (atlas/studies/0030): a request that a running service capture what it
-- holds at one line, the first few times the line runs, without pausing. A probe starts
-- pending; only a person approves it, and then it is live until it reaches its hit limit
-- (done), its expiry (expired) or someone removes it (removed). The service polls the
-- live probes of its build and sends each hit as an OTLP log record that carries the
-- probe's id, kept in debug_logs with the column added below. Times are microseconds
-- since the Unix epoch.

-- +goose Up
CREATE TABLE debug_probes (
    id           VARCHAR PRIMARY KEY,  -- ULID
    service      VARCHAR NOT NULL,     -- service.name of the build
    version      VARCHAR NOT NULL,     -- service.version of the build
    file         VARCHAR NOT NULL,     -- the path as the build reports code.file.path
    line         INTEGER NOT NULL,
    kind         VARCHAR NOT NULL CHECK (kind IN ('snapshot', 'logpoint')),
    message      VARCHAR NOT NULL,     -- a logpoint's text; '' for a snapshot
    state        VARCHAR NOT NULL CHECK (state IN ('pending', 'live', 'done', 'expired', 'removed')),
    requested_by VARCHAR NOT NULL,     -- the person, else 'local'
    approved_by  VARCHAR NOT NULL,     -- '' until approved
    created_us   BIGINT  NOT NULL,
    approved_us  BIGINT  NOT NULL,     -- 0 until approved
    ended_us     BIGINT  NOT NULL,     -- 0 until done, expired or removed
    expires_us   BIGINT  NOT NULL,     -- a pending probe lapses then too
    hits         INTEGER NOT NULL,
    max_hits     INTEGER NOT NULL
);

-- No index past the key: the table holds a few rows a day, and DuckDB rewrites an
-- indexed row on every update. DuckDB adds no column with a constraint, so probe_id has
-- only its default, which the rows already there take; the store always writes it.
ALTER TABLE debug_logs ADD COLUMN probe_id VARCHAR DEFAULT ''; -- ahto.probe.id, '' for none

-- +goose Down
ALTER TABLE debug_logs DROP COLUMN probe_id;
DROP TABLE debug_probes;
