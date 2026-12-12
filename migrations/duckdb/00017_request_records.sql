-- The request record of the gateway (atlas/rfc/0049, A2): one row per keyed write a caller
-- sent with an Idempotency-Key, so a retry after a restart gets the first answer, or is
-- refused, and never applies twice. The record is local: it is never exported, never synced
-- to a peer and never in a backup bundle (atlas/adr/0074). Only the gateway's own file uses
-- it; every store file carries the table because they share one migration set, and an empty
-- table costs nothing. A downgraded binary ignores it.

-- +goose Up
CREATE TABLE request_records (
    scope        VARCHAR PRIMARY KEY,     -- sha256 of client, person, token hash and key; never the key itself
    method       VARCHAR NOT NULL,
    fingerprint  BLOB NOT NULL,           -- sha256 of the rpc and the request
    state        VARCHAR NOT NULL,        -- pending or done; stale and expired are read from the rest
    answer       BLOB,                    -- the first answer; NULL once it is gone (ttl, max_bytes, too large)
    operation_id VARCHAR NOT NULL DEFAULT '',
    caller       VARCHAR NOT NULL DEFAULT '', -- keyed hash of the person (else the client address): the share of one caller
    boot_epoch   VARCHAR NOT NULL,        -- the process that wrote the row as pending
    created      TIMESTAMPTZ NOT NULL,
    settled      TIMESTAMPTZ,
    replays      BIGINT NOT NULL DEFAULT 0,
    last_replay  TIMESTAMPTZ
);

-- Values of the record that must outlive a process: the key of the token hash.
CREATE TABLE request_meta (
    name  VARCHAR PRIMARY KEY,
    value VARCHAR NOT NULL
);

-- +goose Down
DROP TABLE request_meta;
DROP TABLE request_records;
