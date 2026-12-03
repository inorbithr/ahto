-- How many tool calls a run made and how many failed: columns of runs next to its usage
-- (00007), so a query can sum them. Counted from the run's tool_call and tool_result events
-- and set when the run ends; rows made before take 0 (not recorded).

-- +goose Up
ALTER TABLE runs ADD COLUMN tool_calls INTEGER DEFAULT 0;
ALTER TABLE runs ADD COLUMN failed_tool_calls INTEGER DEFAULT 0;

-- +goose Down
ALTER TABLE runs DROP COLUMN failed_tool_calls;
ALTER TABLE runs DROP COLUMN tool_calls;
