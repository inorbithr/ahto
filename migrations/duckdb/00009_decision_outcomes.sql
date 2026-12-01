-- What a provider's probabilities are checked against (atlas/rfc/0039-typed-decisions.md):
-- whether the provider's numbers are calibrated, and the real outcome of a decision once it
-- is known. Outcomes are the answers to the questions (an option, a position, true or
-- false), never the state.

-- +goose Up
ALTER TABLE decisions ADD COLUMN calibrated BOOLEAN DEFAULT FALSE;   -- the provider's numbers are calibrated
ALTER TABLE decisions ADD COLUMN outcomes VARCHAR DEFAULT '';        -- JSON: what really happened, by question name
ALTER TABLE decisions ADD COLUMN outcome_at TIMESTAMPTZ;             -- when the outcome was recorded

-- +goose Down
-- DuckDB cannot drop a column of a table that has an index.
DROP INDEX decisions_decided_at;
ALTER TABLE decisions DROP COLUMN outcome_at;
ALTER TABLE decisions DROP COLUMN outcomes;
ALTER TABLE decisions DROP COLUMN calibrated;
CREATE INDEX decisions_decided_at ON decisions (decided_at);
