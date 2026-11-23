WITH h AS (SELECT path, oid FROM head_files('01a20911-a058-7465-a418-8e1b51b74c32') WHERE kind <> 'commit'),
fv AS (SELECT path, blob_oid, any_value(language) AS language FROM file_versions GROUP BY ALL),
ch AS (SELECT x.path, count(*)::INTEGER AS churn, max(c.committer_ts) AS last_ts
       FROM changes x JOIN commits c USING (commit_oid)
       WHERE coalesce(x.parent_idx, 0) = 0 GROUP BY x.path)
SELECT h.path, b.size, b.line_count AS lines, fv.language, coalesce(ch.churn, 0) AS churn, ch.last_ts
FROM h LEFT JOIN blobs b ON b.blob_oid = h.oid
LEFT JOIN fv ON fv.path = h.path AND fv.blob_oid = h.oid
LEFT JOIN ch ON ch.path = h.path
ORDER BY h.path
