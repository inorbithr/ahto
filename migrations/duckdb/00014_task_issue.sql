-- A task links to a forge issue (atlas/rfc/0046-task-to-forge-issue-link.md). The link is a
-- column of tasks, set by the op log like every other field: "github.com/owner/repo#123", or
-- empty for none. What this node last read from the forge is node-local and never an op, so
-- it has a table of its own, keyed by task.

-- +goose Up
ALTER TABLE tasks ADD COLUMN issue VARCHAR DEFAULT '';

CREATE TABLE task_issue_sync (
    task_id     VARCHAR PRIMARY KEY,
    issue       VARCHAR NOT NULL,   -- the link this row was read for; a changed link starts over
    state       VARCHAR NOT NULL DEFAULT 'unknown',
    pr          VARCHAR NOT NULL DEFAULT '',
    read_at     TIMESTAMPTZ,
    synced_at   TIMESTAMPTZ,
    last_error  VARCHAR NOT NULL DEFAULT '',
    mirrored_op VARCHAR NOT NULL DEFAULT ''  -- the last state op written to the issue (or seen at the first read)
);

-- +goose Down
DROP TABLE task_issue_sync;
ALTER TABLE tasks DROP COLUMN issue;
