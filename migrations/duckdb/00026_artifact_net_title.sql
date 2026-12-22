-- The title a peer holds: the title of the last artifact.create or artifact.retitle op on the
-- network chain (atlas/rfc/0066-artifacts-on-the-signed-log.md). A reader who may not see
-- private artifacts is answered it, so a title set while an artifact was private is not shown
-- after it is shared again. Last change wins by hlc, as title does. A version or a comment is
-- on_chain when the op that wrote it is on the network chain, the rows a peer holds; a reader
-- who may not see private artifacts is answered those only.

-- +goose Up
ALTER TABLE artifacts ADD COLUMN net_title VARCHAR;
ALTER TABLE artifacts ADD COLUMN net_title_hlc VARCHAR DEFAULT '';
UPDATE artifacts SET net_title = l.title, net_title_hlc = l.hlc FROM (
    SELECT task_id, title, hlc FROM (
        SELECT task_id, json_extract_string(body, '$.title') AS title, hlc,
               row_number() OVER (PARTITION BY task_id ORDER BY hlc DESC, peer_id DESC) AS rn
        FROM task_ops WHERE network <> '' AND kind IN ('artifact.create', 'artifact.retitle')
    ) WHERE rn = 1
) l WHERE artifacts.id = l.task_id;

ALTER TABLE artifact_versions ADD COLUMN on_chain BOOLEAN DEFAULT false;
ALTER TABLE artifact_comments ADD COLUMN on_chain BOOLEAN DEFAULT false;
UPDATE artifact_versions SET on_chain = true FROM task_ops o WHERE o.op_id = artifact_versions.id AND o.network <> '';
UPDATE artifact_comments SET on_chain = true FROM task_ops o WHERE o.op_id = artifact_comments.id AND o.network <> '';

-- +goose Down
ALTER TABLE artifact_comments DROP COLUMN on_chain;
ALTER TABLE artifact_versions DROP COLUMN on_chain;
ALTER TABLE artifacts DROP COLUMN net_title_hlc;
ALTER TABLE artifacts DROP COLUMN net_title;
