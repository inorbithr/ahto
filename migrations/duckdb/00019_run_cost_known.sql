-- Whether a run's cost_usd is a price (atlas/rfc/0030, D): the usage event already says
-- (Usage.cost_known), but the stored run kept only the number, so a run whose agent gave
-- no price read back as $0. DuckDB adds no column with a constraint, so the column has
-- only its default. The honest reading of a row from before it: a cost above 0 was a
-- price, a cost of 0 (or none) is unknown, not free.

-- +goose Up
ALTER TABLE runs ADD COLUMN cost_known BOOLEAN DEFAULT false;
UPDATE runs SET cost_known = true WHERE cost_usd > 0;

-- +goose Down
ALTER TABLE runs DROP COLUMN cost_known;
