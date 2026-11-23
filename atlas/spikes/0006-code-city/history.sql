WITH RECURSIVE
head AS (SELECT coalesce(f.peeled_oid, f.target_oid) AS c
  FROM (SELECT snapshot_id FROM crawl_runs WHERE repo_id = '01a20911-a058-7465-a418-8e1b51b74c32' ORDER BY run_id DESC LIMIT 1) r
  JOIN snapshots s USING (snapshot_id) JOIN refs f ON f.snapshot_id = s.snapshot_id AND f.name = s.head_target),
p AS MATERIALIZED (SELECT commit_oid AS c, parent_oid AS a FROM commit_parents WHERE idx = 0),
fp(c, n) AS (SELECT c, 0 FROM head UNION ALL SELECT p.a, fp.n + 1 FROM fp JOIN p ON p.c = fp.c),
cm AS (SELECT fp.c AS commit_oid, fp.n, c.committer_ts, c.author_name,
         regexp_matches(lower(c.message), '\b(fix|fixes|fixed|bug|regression)\b') AS fix
       FROM fp JOIN commits c ON c.commit_oid = fp.c),
x AS (SELECT cm.*, x.status, x.path, x.old_oid, x.new_oid,
        regexp_extract(x.path, '[^/]*$') AS base, coalesce(x.new_oid, x.old_oid) AS oid
      FROM cm JOIN changes x ON x.commit_oid = cm.commit_oid AND coalesce(x.parent_idx, 0) = 0
      WHERE coalesce(x.new_mode, x.old_mode) <> '160000'),
-- An exact move (same blob, same file name, same commit) keeps its building: pair adds with deletes.
d AS (SELECT commit_oid, old_oid, base, path, row_number() OVER (PARTITION BY commit_oid, old_oid, base ORDER BY path) AS k
      FROM x WHERE status = 'D'),
a AS (SELECT commit_oid, new_oid, base, path, row_number() OVER (PARTITION BY commit_oid, new_oid, base ORDER BY path) AS k
      FROM x WHERE status = 'A'),
mv AS (SELECT a.commit_oid, a.path, d.path AS from_path
       FROM a JOIN d ON d.commit_oid = a.commit_oid AND d.old_oid = a.new_oid AND d.base = a.base AND d.k = a.k),
fv AS (SELECT path, blob_oid, any_value(language) AS language, bool_or(is_vendor) AS vendored,
         bool_or(is_generated) AS generated, bool_or(is_test) AS test, bool_or(is_documentation) AS docs
       FROM file_versions GROUP BY ALL)
SELECT x.n AS seq,
  greatest(0, (x.committer_ts - epoch(TIMESTAMP '2008-01-07')) // 604800)::SMALLINT AS week,
  x.committer_ts AS ts, x.path, x.status, mv.from_path, b.line_count AS lines, x.author_name AS author, x.fix,
  fv.language, fv.vendored, fv.generated, fv.test, fv.docs
FROM x
LEFT JOIN mv ON mv.commit_oid = x.commit_oid AND mv.path = x.path AND x.status = 'A'
LEFT JOIN blobs b ON b.blob_oid = x.new_oid
LEFT JOIN fv ON fv.path = x.path AND fv.blob_oid = x.oid
ORDER BY seq DESC, x.path
