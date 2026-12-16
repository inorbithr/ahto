-- What a run keeps after its caller left (atlas/rfc/0030, B1): the whole final answer in
-- the run's row (cut at runs.max_answer_kib, with its length before the cut), the diff of
-- its patch in run_diffs (cut by runs.max_diff_mib; the oldest are emptied, not deleted,
-- once the total passes runs.diff_budget_mib), and on an event row whether its text was
-- cut at 8 KiB and how long it was. DuckDB adds no column with a constraint, so each
-- has only its default.

-- +goose Up
ALTER TABLE runs ADD COLUMN answer VARCHAR DEFAULT '';
ALTER TABLE runs ADD COLUMN answer_truncated BOOLEAN DEFAULT false;
ALTER TABLE runs ADD COLUMN answer_bytes BIGINT DEFAULT 0;

ALTER TABLE run_events ADD COLUMN truncated BOOLEAN DEFAULT false;
ALTER TABLE run_events ADD COLUMN full_bytes BIGINT DEFAULT 0;

CREATE TABLE run_diffs (
    run_id     VARCHAR PRIMARY KEY,
    diff       BLOB NOT NULL,          -- git diff --binary; empty once dropped
    size       BIGINT NOT NULL,        -- its length in bytes, kept after a drop
    dropped    BOOLEAN NOT NULL,       -- emptied to stay inside the total budget
    created_at TIMESTAMPTZ NOT NULL
);

-- +goose Down
DROP TABLE run_diffs;
ALTER TABLE run_events DROP COLUMN full_bytes;
ALTER TABLE run_events DROP COLUMN truncated;
ALTER TABLE runs DROP COLUMN answer_bytes;
ALTER TABLE runs DROP COLUMN answer_truncated;
ALTER TABLE runs DROP COLUMN answer;
