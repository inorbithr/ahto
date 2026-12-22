-- The title a peer holds: the title of the last artifact.create or artifact.retitle op on the
-- network chain (atlas/rfc/0066-artifacts-on-the-signed-log.md). A reader who may not see
-- private artifacts is answered it, so a title set while an artifact was private is not shown
-- after it is shared again. Last change wins by hlc, as title does.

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

-- +goose Down
ALTER TABLE artifacts DROP COLUMN net_title_hlc;
ALTER TABLE artifacts DROP COLUMN net_title;
