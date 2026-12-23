-- The history of the owner's agent programs (atlas/rfc/0053, "the first slice"). The file
-- history.duckdb; every row names its owner. No keys and no indexes: the one writer holds a
-- lock and looks before it adds, and a day of events is what sealing will take over later.

-- +goose Up
CREATE TABLE history_owners (
    owner VARCHAR NOT NULL,
    size_removed_events UBIGINT NOT NULL,
    size_removed_bytes UBIGINT NOT NULL,
    size_removed_at TIMESTAMPTZ,
    age_removed_events UBIGINT NOT NULL,
    age_removed_bytes UBIGINT NOT NULL,
    held_back UBIGINT NOT NULL,
    -- Nothing older is taken for a session that keeps no event: the end by size.
    size_floor TIMESTAMPTZ
);

CREATE TABLE history_sessions (
    owner VARCHAR NOT NULL,
    id VARCHAR NOT NULL,
    program VARCHAR NOT NULL,
    title VARCHAR NOT NULL,
    project VARCHAR NOT NULL
);

CREATE TABLE history_events (
    owner VARCHAR NOT NULL,
    id VARCHAR NOT NULL,
    session_id VARCHAR NOT NULL,
    happened TIMESTAMPTZ NOT NULL,
    position UBIGINT NOT NULL,
    version UINTEGER NOT NULL,
    program VARCHAR NOT NULL,
    model VARCHAR NOT NULL,
    thread VARCHAR NOT NULL,
    parent VARCHAR NOT NULL,
    project VARCHAR NOT NULL,
    kind VARCHAR NOT NULL,
    who VARCHAR NOT NULL,
    whom VARCHAR NOT NULL,
    tool VARCHAR NOT NULL,
    file VARCHAR NOT NULL,
    command VARCHAR NOT NULL,
    text VARCHAR NOT NULL,
    error VARCHAR NOT NULL,
    call_id VARCHAR NOT NULL,
    ref VARCHAR NOT NULL,
    source VARCHAR NOT NULL,
    bytes UBIGINT NOT NULL,
    tokens_in UBIGINT NOT NULL,
    tokens_out UBIGINT NOT NULL,
    tokens_cached UBIGINT NOT NULL,
    cost_micros UBIGINT NOT NULL,
    duration_ms UBIGINT NOT NULL,
    -- history_parts.part_no in the body's order; 0 is an empty slot.
    parts BIGINT[] NOT NULL,
    withheld_slots UINTEGER[] NOT NULL,
    withheld_reasons UINTEGER[] NOT NULL,
    held_back UTINYINT NOT NULL,
    -- What the row counts against history.max_bytes.
    size BIGINT NOT NULL
);

CREATE TABLE history_parts (
    owner VARCHAR NOT NULL,
    part_no BIGINT NOT NULL,
    digest BLOB NOT NULL,
    raw_bytes BIGINT NOT NULL,
    stored_bytes BIGINT NOT NULL,
    data BLOB NOT NULL, -- one zstd frame
    put_at TIMESTAMPTZ NOT NULL,
    -- No event has named it yet: it counts against its own limit, not history.max_bytes.
    waiting BOOLEAN NOT NULL
);

CREATE TABLE history_forgotten (
    owner VARCHAR NOT NULL,
    what VARCHAR NOT NULL, -- 'session', 'all', or 'event' for one removed id
    id VARCHAR NOT NULL,
    at_time TIMESTAMPTZ NOT NULL,
    done_at TIMESTAMPTZ -- set when the file holds no byte of what was forgotten
);

-- One row: what the file still holds of rows that left.
CREATE TABLE history_file (
    removed BOOLEAN NOT NULL, -- rows left since the file was last written anew
    rewritten_at TIMESTAMPTZ
);
INSERT INTO history_file VALUES (false, NULL);

-- +goose Down
DROP TABLE history_file;
DROP TABLE history_forgotten;
DROP TABLE history_parts;
DROP TABLE history_events;
DROP TABLE history_sessions;
DROP TABLE history_owners;
