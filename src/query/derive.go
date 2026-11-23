package query

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/0x19/ahto/src/adapters/duckdb"

	"github.com/0x19/ahto/src/lake"
)

// Derived is what Derive wrote to one table.
type Derived struct {
	Table string `json:"table"`
	// Rows is the number of rows written; Rebuilt is whether the table was written anew.
	Rows    int64 `json:"rows"`
	Rebuilt bool  `json:"rebuilt"`
}

// pathChangesQuery is the rows of path_changes for the changes whose commit `which`
// holds (a condition on the changes aliased c), sorted by the table's key. commits,
// blobs and file_versions hold one row per key in a lake the crawl wrote, but each is
// cut to one row per key here so every row of changes gives exactly one row.
const pathChangesQuery = `WITH m AS (
  SELECT commit_oid, any_value(author_name) AS author_name, any_value(author_email) AS author_email,
         any_value(author_ts) AS author_ts, any_value(split_part(message, chr(10), 1)) AS subject
  FROM commits WHERE commit_oid IN (SELECT commit_oid FROM changes c WHERE %[1]s) GROUP BY commit_oid),
b AS (
  SELECT blob_oid, any_value(size) AS size, any_value(line_count) AS line_count,
         any_value(is_binary) AS is_binary, any_value(utf8_valid) AS utf8_valid
  FROM blobs GROUP BY blob_oid),
v AS (
  SELECT path, path_raw, blob_oid, mode, any_value(language) AS language, any_value(is_vendor) AS is_vendor,
         any_value(is_generated) AS is_generated, any_value(is_test) AS is_test,
         any_value(is_documentation) AS is_documentation, any_value(symlink_target) AS symlink_target
  FROM file_versions GROUP BY path, path_raw, blob_oid, mode)
SELECT c.path, c.path_raw, c.commit_oid, c.status, c.new_mode, c.new_oid,
       m.author_name, m.author_email, m.author_ts, m.subject,
       b.size, b.line_count, b.is_binary, b.utf8_valid,
       v.language, v.is_vendor, v.is_generated, v.is_test, v.is_documentation, v.symlink_target
FROM changes c
LEFT JOIN m ON m.commit_oid = c.commit_oid
LEFT JOIN b ON b.blob_oid = c.new_oid AND c.new_mode <> '160000'
LEFT JOIN v ON v.blob_oid = c.new_oid AND v.mode = c.new_mode
  AND v.path IS NOT DISTINCT FROM c.path AND v.path_raw IS NOT DISTINCT FROM c.path_raw
WHERE %[1]s
ORDER BY c.path, c.path_raw, c.commit_oid`

// Derive brings the read models up to date (atlas/rfc/0005, Built in chunk 2). It adds
// to tree_files the head tree of each repository that tree_files does not have yet (a
// crawl writes the tree it brings; a lake crawled before tree_files has none), and brings
// path_changes up to date with changes: it appends the rows of the commits path_changes
// does not have yet, or writes the table anew when it does not match. The lake must be
// open for writing. A crawl runs it after it publishes; ahto storage derive runs it on a
// lake crawled before.
func Derive(ctx context.Context, l *lake.Lake) ([]Derived, error) {
	tf, err := deriveTreeFiles(ctx, l)
	if err != nil {
		return nil, err
	}
	m := l.Current()
	have, want := m.Rows(lake.TablePathChanges), m.Rows(lake.TableChanges)
	if have == want {
		return []Derived{tf, {Table: lake.TablePathChanges}}, nil
	}
	pc, err := derivePathChanges(ctx, l, have == 0 || have > want, have, want)
	if errors.Is(err, errMismatch) && !pc.Rebuilt {
		// The appended rows do not add up: write the table anew.
		pc, err = derivePathChanges(ctx, l, true, have, want)
	}
	return []Derived{tf, pc}, err
}

// deriveTreeFiles flattens, with the files_at walk, the head trees of the repositories
// that tree_files does not have.
func deriveTreeFiles(ctx context.Context, l *lake.Lake) (Derived, error) {
	d := Derived{Table: lake.TableTreeFiles}
	m := l.Current()
	var repos []string
	for id, st := range m.Repos {
		if !st.Removed && st.LastSnapshot != "" {
			repos = append(repos, duckdb.QuoteText(id))
		}
	}
	if len(repos) == 0 {
		return d, nil
	}
	slices.Sort(repos)
	e, err := open(ctx, l, true, "")
	if err != nil {
		return d, err
	}
	res, err := e.SQL(ctx, fmt.Sprintf(`SELECT DISTINCT t FROM (SELECT head_tree(r) AS t FROM (VALUES (%s)) v(r))
WHERE t IS NOT NULL AND t NOT IN (SELECT tree_oid FROM tree_files) ORDER BY t`, strings.Join(repos, "), (")))
	_ = e.Close()
	if err != nil || len(res.Rows) == 0 {
		return d, err
	}
	mt, err := begin(ctx, l)
	if err != nil {
		return d, err
	}
	for i, row := range res.Rows {
		root := duckdb.QuoteText(row[0].(string))
		var n int64
		n, err = mt.export(ctx, lake.TableTreeFiles, fmt.Sprintf("derive-%s-%d", lake.TableTreeFiles, i),
			fmt.Sprintf(`SELECT %s AS tree_oid, path, NULL::BLOB AS path_raw, mode, kind, oid FROM files_at(%[1]s)
ORDER BY path`, root), 0)
		d.Rows += n
		if err != nil {
			break
		}
	}
	return d, mt.finish(ctx, lake.ManifestChange{}, err)
}

var errMismatch = errors.New("path_changes does not match changes")

func derivePathChanges(ctx context.Context, l *lake.Lake, rebuild bool, have, want int64) (Derived, error) {
	d := Derived{Table: lake.TablePathChanges, Rebuilt: rebuild}
	mt, err := begin(ctx, l)
	if err != nil {
		return d, err
	}
	which := "c.commit_oid NOT IN (SELECT DISTINCT commit_oid FROM path_changes)"
	if rebuild {
		which, have = "true", 0
	}
	d.Rows, err = mt.export(ctx, lake.TablePathChanges, "derive-"+lake.TablePathChanges,
		fmt.Sprintf(pathChangesQuery, which), CompactFileBytes)
	if err == nil && have+d.Rows != want {
		err = fmt.Errorf("query: %w: it would hold %d rows, changes holds %d", errMismatch, have+d.Rows, want)
	}
	c := lake.ManifestChange{}
	if rebuild {
		c.Replace = []string{lake.TablePathChanges}
	}
	return d, mt.finish(ctx, c, err)
}

// derived is whether path_changes matches changes in m, so browse.go may read it.
func derived(m lake.Manifest) bool {
	n := m.Rows(lake.TableChanges)
	return n > 0 && m.Rows(lake.TablePathChanges) == n
}
