-- A task names the absolute folders it is about, usually a project's working folders, so a
-- ListTasks or ListNext with folder finds the project of an agent's working folder
-- (atlas/rfc/0020-native-task-tree.md, "Folder scope"). Set by the op log like labels.

-- +goose Up
ALTER TABLE tasks ADD COLUMN folders VARCHAR[] DEFAULT [];

-- +goose Down
ALTER TABLE tasks DROP COLUMN folders;
