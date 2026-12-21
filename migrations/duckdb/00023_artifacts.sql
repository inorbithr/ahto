-- Artifacts on the one op log (atlas/rfc/0066-artifacts-on-the-signed-log.md, phase 2).
-- task_ops keeps its columns but loses the CHECK on kind: the kinds of the log are now a
-- list the code checks (opKinds, artifactKinds), so a new kind is no schema change. The
-- artifact tables are views of the artifact.* ops, rebuilt from them like tasks.

-- +goose Up
CREATE TABLE task_ops_new (
    op_id     VARCHAR PRIMARY KEY,
    peer_id   VARCHAR NOT NULL,
    seq       BIGINT  NOT NULL,
    hlc       VARCHAR NOT NULL,
    task_id   VARCHAR NOT NULL,
    kind      VARCHAR NOT NULL,
    body      JSON    NOT NULL,
    sig       BLOB,
    scope     VARCHAR DEFAULT '',
    network   VARCHAR DEFAULT '',
    prev_hash VARCHAR DEFAULT ''
);
INSERT INTO task_ops_new SELECT op_id, peer_id, seq, hlc, task_id, kind, body, sig, scope, network, prev_hash FROM task_ops;
DROP TABLE task_ops;
ALTER TABLE task_ops_new RENAME TO task_ops;

CREATE TABLE artifacts (
    id          VARCHAR PRIMARY KEY,
    project     VARCHAR NOT NULL,
    kind        VARCHAR NOT NULL,           -- picture, image or code
    title       VARCHAR NOT NULL,
    title_hlc   VARCHAR NOT NULL,           -- the hlc of the op that set the title: last change wins
    private     BOOLEAN NOT NULL DEFAULT false,
    private_hlc VARCHAR NOT NULL,
    deleted     BOOLEAN NOT NULL DEFAULT false, -- tombstone: versions and comments stay
    created_at  TIMESTAMPTZ NOT NULL,
    created_by  VARCHAR NOT NULL
);

CREATE TABLE artifact_versions (
    id          VARCHAR PRIMARY KEY,        -- the op id
    artifact_id VARCHAR NOT NULL,
    n           BIGINT  NOT NULL,           -- the author's number for this artifact
    author      VARCHAR NOT NULL,
    parents     VARCHAR[] NOT NULL DEFAULT [],
    body_kind   VARCHAR NOT NULL,           -- picture, blob, code or site
    body        JSON    NOT NULL,           -- the picture, or the blob, code or site object
    note        VARCHAR NOT NULL DEFAULT '',
    hlc         VARCHAR NOT NULL
);

CREATE TABLE artifact_blobs (
    version_id  VARCHAR NOT NULL,
    artifact_id VARCHAR NOT NULL,
    project     VARCHAR NOT NULL,
    sha256      VARCHAR NOT NULL,
    bytes       BIGINT  NOT NULL,
    media_type  VARCHAR NOT NULL
);

CREATE TABLE artifact_comments (
    id          VARCHAR PRIMARY KEY,        -- the op id
    artifact_id VARCHAR NOT NULL,
    version_id  VARCHAR NOT NULL,
    element     VARCHAR NOT NULL DEFAULT '', -- "node:<id>" or "edge:<from>-><to>"; empty is the whole picture
    text        VARCHAR NOT NULL,
    reply_to    VARCHAR NOT NULL DEFAULT '',
    via         VARCHAR NOT NULL DEFAULT '',
    device_id   VARCHAR NOT NULL DEFAULT '',
    author      VARCHAR NOT NULL,
    resolved    BOOLEAN NOT NULL DEFAULT false,
    resolved_hlc VARCHAR NOT NULL DEFAULT '',
    hlc         VARCHAR NOT NULL
);

-- +goose Down
DROP TABLE artifact_comments;
DROP TABLE artifact_blobs;
DROP TABLE artifact_versions;
DROP TABLE artifacts;
-- task_ops keeps no CHECK on kind; the old one is not restored.
