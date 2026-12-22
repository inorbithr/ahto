-- GetBlob asks which versions name a hash for a caller who may not see private artifacts
-- (atlas/rfc/0066-artifacts-on-the-signed-log.md); the index makes that lookup a seek, not a scan.

-- +goose Up
CREATE INDEX artifact_blobs_sha256 ON artifact_blobs (sha256);

-- +goose Down
DROP INDEX artifact_blobs_sha256;
