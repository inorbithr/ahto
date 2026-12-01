-- The model a run used and what it used (atlas/rfc/0016, "Pinned models per job kind"):
-- columns of runs, so cost per model is one SQL query. They replace the free text of the
-- usage event. DuckDB adds no column with a constraint, so each has only its default,
-- which the rows already there take ('' and 0: not recorded); the store always writes
-- them. The tokens and cost are set when the run ends.

-- +goose Up
ALTER TABLE runs ADD COLUMN model VARCHAR DEFAULT '';
ALTER TABLE runs ADD COLUMN input_tokens BIGINT DEFAULT 0;
ALTER TABLE runs ADD COLUMN output_tokens BIGINT DEFAULT 0;
ALTER TABLE runs ADD COLUMN cached_tokens BIGINT DEFAULT 0;
ALTER TABLE runs ADD COLUMN cost_usd DOUBLE DEFAULT 0;
ALTER TABLE runs ADD COLUMN turns INTEGER DEFAULT 0;

-- +goose Down
ALTER TABLE runs DROP COLUMN turns;
ALTER TABLE runs DROP COLUMN cost_usd;
ALTER TABLE runs DROP COLUMN cached_tokens;
ALTER TABLE runs DROP COLUMN output_tokens;
ALTER TABLE runs DROP COLUMN input_tokens;
ALTER TABLE runs DROP COLUMN model;
