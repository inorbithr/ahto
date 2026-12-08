-- The node's note that it is about to file an issue for a task (atlas/rfc/0046, D2). It is
-- written before the create call and removed once the link is stored, so a retry, a restart
-- or a lagging search index never files a second issue. Node-local; never an op.

-- +goose Up
CREATE TABLE task_issue_intent (
    task_id    VARCHAR PRIMARY KEY,
    repo       VARCHAR NOT NULL,
    started_at TIMESTAMPTZ NOT NULL
);

-- +goose Down
DROP TABLE task_issue_intent;
