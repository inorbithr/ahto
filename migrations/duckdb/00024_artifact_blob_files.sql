-- The blobs this node stores for artifacts (atlas/rfc/0066-artifacts-on-the-signed-log.md,
-- phase 4). The bytes are files in the blob store; this table says which project each upload
-- counts against and when it went idle, for the per-project cap and the retention sweep. It is
-- not a view of the op log: a rebuild leaves it alone.

-- +goose Up
CREATE TABLE artifact_blob_files (
    project    VARCHAR     NOT NULL,
    sha256     VARCHAR     NOT NULL,
    bytes      BIGINT      NOT NULL,
    media_type VARCHAR     NOT NULL,
    stored_at  TIMESTAMPTZ NOT NULL,
    idle_since TIMESTAMPTZ,              -- when the sweep first found no live version naming it; null while one does
    PRIMARY KEY (project, sha256)
);

-- +goose Down
DROP TABLE artifact_blob_files;
