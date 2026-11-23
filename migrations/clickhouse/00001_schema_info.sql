-- schema_info holds facts about this database's schema as key and value pairs,
-- starting with which program owns it. ClickHouse has no transactions, so every
-- ClickHouse migration says NO TRANSACTION, each statement stands alone, and
-- IF [NOT] EXISTS makes a rerun after a failure safe. The latest row per key wins
-- (ReplacingMergeTree on updated_at).

-- +goose NO TRANSACTION

-- +goose Up
CREATE TABLE IF NOT EXISTS schema_info (
    key        String,
    value      String,
    updated_at DateTime64(3, 'UTC') DEFAULT now64(3)
) ENGINE = ReplacingMergeTree(updated_at) ORDER BY key;
INSERT INTO schema_info (key, value) VALUES ('owner', 'ahto');

-- +goose Down
DROP TABLE IF EXISTS schema_info;
