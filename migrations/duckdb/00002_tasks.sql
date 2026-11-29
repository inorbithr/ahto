-- The task tree of a node (atlas/rfc/0020-native-task-tree.md). task_ops is the
-- source of truth: an append-only log of every change. tasks and task_links are what
-- the ops add up to, kept so reads need not replay the log; ahto can rebuild them from
-- task_ops at any time.

-- +goose Up
CREATE TABLE task_ops (
    op_id   VARCHAR PRIMARY KEY,   -- hex SHA-256 of the op's fields
    peer_id VARCHAR NOT NULL,      -- the node that wrote it
    seq     BIGINT  NOT NULL,      -- that node's count of its own ops
    hlc     VARCHAR NOT NULL,      -- hybrid logical clock; ops apply in (hlc, peer_id) order
    task_id VARCHAR NOT NULL,
    kind    VARCHAR NOT NULL CHECK (kind IN ('create', 'set', 'move', 'state', 'link', 'unlink', 'comment', 'delete')),
    body    JSON    NOT NULL,
    sig     BLOB               -- ed25519 signature of op_id by the node's p2p key, when it has one
);

CREATE TABLE tasks (
    id            VARCHAR PRIMARY KEY,    -- ULID
    parent_id     VARCHAR,                -- NULL for a root (a project)
    rank          VARCHAR NOT NULL,       -- fractional index among siblings, compared as bytes
    title         VARCHAR NOT NULL,
    body          VARCHAR NOT NULL DEFAULT '',
    state         VARCHAR NOT NULL CHECK (state IN ('backlog', 'ready', 'doing', 'review', 'done', 'dropped')),
    size          VARCHAR NOT NULL DEFAULT '',
    hours         DOUBLE,
    start_on      DATE,
    due_on        DATE,
    labels        VARCHAR[] NOT NULL DEFAULT [],
    assignee      VARCHAR NOT NULL DEFAULT '',
    repository_id VARCHAR,
    acceptance    VARCHAR[] NOT NULL DEFAULT [],
    evidence      VARCHAR[] NOT NULL DEFAULT [],
    pr            VARCHAR NOT NULL DEFAULT '',
    deleted       BOOLEAN NOT NULL DEFAULT false, -- tombstone
    version       VARCHAR NOT NULL,       -- the hlc of the last op that changed the row (links and comments do not)
    created_at    TIMESTAMPTZ NOT NULL,
    created_by    VARCHAR NOT NULL,
    updated_at    TIMESTAMPTZ NOT NULL
);

CREATE TABLE task_links (
    from_id VARCHAR NOT NULL,
    to_id   VARCHAR NOT NULL,
    kind    VARCHAR NOT NULL CHECK (kind IN ('depends_on', 'relates', 'duplicates')),
    PRIMARY KEY (from_id, to_id, kind)
);

-- +goose Down
DROP TABLE task_links;
DROP TABLE tasks;
DROP TABLE task_ops;
