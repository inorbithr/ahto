-- The op log gets the v3 hash fields (atlas/rfc/0066-artifacts-on-the-signed-log.md):
-- scope names what an op is about, network and prev_hash are the other v3 inputs. An
-- op written before this has all three empty and keeps its v1 hash.

-- +goose Up
ALTER TABLE task_ops ADD COLUMN scope VARCHAR DEFAULT '';
ALTER TABLE task_ops ADD COLUMN network VARCHAR DEFAULT '';
ALTER TABLE task_ops ADD COLUMN prev_hash VARCHAR DEFAULT '';

-- +goose Down
ALTER TABLE task_ops DROP COLUMN prev_hash;
ALTER TABLE task_ops DROP COLUMN network;
ALTER TABLE task_ops DROP COLUMN scope;
