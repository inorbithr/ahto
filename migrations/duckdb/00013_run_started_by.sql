-- Who started a run (atlas/rfc/0042, G23): the person the gateway signed in, a nullable
-- column of runs, so a member reads the runs it started and no one else's. NULL is a run
-- started with identity off or made before this column: no backfill, and only a network
-- admin reads such a run through the run built-ins.

-- +goose Up
ALTER TABLE runs ADD COLUMN started_by VARCHAR;

-- +goose Down
ALTER TABLE runs DROP COLUMN started_by;
