-- A run tied to its task and to its parent run (atlas/rfc/0056, section 3, step 1): the
-- parent a subagent run was started by, and the plain-text run record a host may write
-- (the harness and host labels, opaque to ahto, and the notification the run waits on).
-- task_id already exists. DuckDB adds no column with a constraint, so each has only its
-- default; NULL reads as ''.

-- +goose Up
ALTER TABLE runs ADD COLUMN parent_run_id VARCHAR DEFAULT '';
ALTER TABLE runs ADD COLUMN harness VARCHAR DEFAULT '';
ALTER TABLE runs ADD COLUMN host VARCHAR DEFAULT '';
ALTER TABLE runs ADD COLUMN waiting_on VARCHAR DEFAULT '';

-- +goose Down
ALTER TABLE runs DROP COLUMN waiting_on;
ALTER TABLE runs DROP COLUMN host;
ALTER TABLE runs DROP COLUMN harness;
ALTER TABLE runs DROP COLUMN parent_run_id;
