-- schema_info holds facts about this database's schema as key and value pairs,
-- starting with which program owns it.

-- +goose Up
CREATE TABLE schema_info (
    key        VARCHAR     PRIMARY KEY,
    value      VARCHAR     NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT current_timestamp
);
INSERT INTO schema_info (key, value) VALUES ('owner', 'ahto');

-- +goose Down
DROP TABLE schema_info;
