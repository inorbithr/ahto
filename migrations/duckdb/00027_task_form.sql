-- A project (a root task) says what ahto does with a task whose text does not say what done
-- means: nothing, tell or refuse (atlas/rfc/0067). Set by the op log like folders.

-- +goose Up
ALTER TABLE tasks ADD COLUMN form VARCHAR DEFAULT '';
-- A store that imported a setting while it was older kept the op and had no column for it:
-- work its rows out again from the log, so the setting is not lost.
INSERT OR REPLACE INTO schema_info (key, value)
SELECT 'task_rebuild', '1' WHERE EXISTS (SELECT 1 FROM task_ops WHERE contains(CAST(body AS VARCHAR), '"form":'));

-- +goose Down
ALTER TABLE tasks DROP COLUMN form;
