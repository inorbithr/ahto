package query

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/inorbithr/ahto/src/adapters/duckdb"
	"github.com/inorbithr/ahto/src/git"
	"github.com/inorbithr/ahto/src/lake"
)

// Derived is what Derive wrote to one table.
type Derived struct {
	Table string `json:"table"`
	// Rows is the number of rows written; Rebuilt is whether the table was written anew.
	Rows    int64 `json:"rows"`
	Rebuilt bool  `json:"rebuilt"`
}

// pathChangesQuery is the rows of path_changes for the changes whose commit `which`
// holds (%[1]s, a condition on the changes aliased c), unsorted: derivePathChanges sorts
// them in a second step, because the join's hash tables and the sort do not fit in
// lake.limits.query_memory together on a large lake (study 0007). commits,
// blobs and file_versions hold one row per key in a lake the crawl wrote, but each is
// cut to one row per key here so every row of changes gives exactly one row. %[2]s
// limits blobs and file_versions to the blobs of those changes when it appends.
const pathChangesQuery = `WITH m AS (
  SELECT commit_oid, any_value(author_name) AS author_name, any_value(author_email) AS author_email,
         any_value(author_ts) AS author_ts, any_value(split_part(message, chr(10), 1)) AS subject
  FROM commits WHERE commit_oid IN (SELECT commit_oid FROM changes c WHERE %[1]s) GROUP BY commit_oid),
b AS (
  SELECT blob_oid, any_value(size) AS size, any_value(line_count) AS line_count,
         any_value(is_binary) AS is_binary, any_value(utf8_valid) AS utf8_valid
  FROM blobs %[2]s GROUP BY blob_oid),
v AS (
  SELECT path, path_raw, blob_oid, mode, any_value(language) AS language, any_value(is_vendor) AS is_vendor,
         any_value(is_generated) AS is_generated, any_value(is_test) AS is_test,
         any_value(is_documentation) AS is_documentation, any_value(symlink_target) AS symlink_target
  FROM file_versions %[2]s GROUP BY path, path_raw, blob_oid, mode)
SELECT c.path, c.path_raw, c.commit_oid, c.status, c.new_mode, c.new_oid,
       m.author_name, m.author_email, m.author_ts, m.subject,
       b.size, b.line_count, b.is_binary, b.utf8_valid,
       v.language, v.is_vendor, v.is_generated, v.is_test, v.is_documentation, v.symlink_target
FROM changes c
LEFT JOIN m ON m.commit_oid = c.commit_oid
LEFT JOIN b ON b.blob_oid = c.new_oid AND c.new_mode <> '160000'
LEFT JOIN v ON v.blob_oid = c.new_oid AND v.mode = c.new_mode
  AND v.path IS NOT DISTINCT FROM c.path AND v.path_raw IS NOT DISTINCT FROM c.path_raw
WHERE %[1]s`

// Derive brings the read models up to date (atlas/rfc/0005, Built in chunks 2 and 3). It
// adds to tree_files the root tree of each crawled ref tip that tree_files does not have
// yet (deriveTreeFiles), and brings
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

// tipRootsQuery is the root trees tree_files does not have yet of every ref the last
// snapshots %[1]s (pairs of snapshot and repository) selected, and of each repository's
// head tree, with a repository whose mirror has the tree. An annotated tag is peeled.
// %[2]s is "" or tagRootsQuery, the unselected tags (lake.derive.tag_trees). The third
// column is true when only an unselected tag asked for the root.
const tipRootsQuery = `WITH v(snap, repo) AS (VALUES %[1]s),
roots AS (
  SELECT c.tree_oid AS root, v.repo, false AS tag
  FROM v JOIN refs f ON f.snapshot_id = v.snap AND f.selected
  JOIN commits c ON c.commit_oid IN (coalesce(f.peeled_oid, f.fetched_oid), coalesce(f.peeled_oid, f.target_oid))
  UNION ALL
  SELECT head_tree(v.repo), v.repo, false FROM v%[2]s)
SELECT root, min(repo), bool_and(tag) FROM roots
WHERE root IS NOT NULL AND root NOT IN (SELECT tree_oid FROM tree_files)
GROUP BY root ORDER BY root`

// tagRootsQuery adds to tipRootsQuery the root tree of every tag of the last snapshots that
// the crawl did not select, when the lake already has the commit it points at (an
// annotated tag by its peeled id): a release tag is usually reachable from a branch, so no
// fetch is needed. A tag whose commit the lake lacks is left out. A tag whose commit the
// lake has from another repository can be missing from this mirror: its ls-tree fails and
// the root is skipped, so it does not stop Derive.
const tagRootsQuery = `
  UNION ALL
  SELECT c.tree_oid, v.repo, true
  FROM v JOIN refs f ON f.snapshot_id = v.snap AND NOT f.selected AND f.name LIKE 'refs/tags/%%'
  JOIN commits c ON c.commit_oid = coalesce(f.peeled_oid, f.target_oid)`

// deriveTreeFiles adds to tree_files the root tree of every ref tip the last crawl of
// each repository selected (--branch, --tag, --ref, --all-branches) and of its head, once
// per root tree, listing each one with git ls-tree in a mirror that has it. With
// lake.derive.tag_trees it also does the tags the crawl did not select. It is the one
// writer of tree_files.
func deriveTreeFiles(ctx context.Context, l *lake.Lake) (Derived, error) {
	d := Derived{Table: lake.TableTreeFiles}
	m := l.Current()
	var pairs []string
	for id, st := range m.Repos {
		if !st.Removed && st.LastSnapshot != "" {
			pairs = append(pairs, "("+duckdb.QuoteText(st.LastSnapshot)+", "+duckdb.QuoteText(id)+")")
		}
	}
	if len(pairs) == 0 {
		return d, nil
	}
	slices.Sort(pairs)
	e, err := open(ctx, l, true, "", stageMemory(l))
	if err != nil {
		return d, err
	}
	var tags string
	if l.Settings().Derive.TagTrees {
		tags = tagRootsQuery
	}
	res, err := e.SQL(ctx, fmt.Sprintf(tipRootsQuery, strings.Join(pairs, ", "), tags))
	_ = e.Close()
	if err != nil || len(res.Rows) == 0 {
		return d, err
	}
	runner, err := git.NewRunner(l.Settings().Git, git.Target{})
	if err != nil {
		return d, err
	}
	r, err := l.Begin(ctx)
	if err != nil {
		return d, err
	}
	w := lake.NewTableWriter[lake.TreeFileRow](l, r, lake.TableTreeFiles)
	err = func() error {
		for _, row := range res.Rows {
			root := git.OID(row[0].(string))
			dir, err := l.MirrorDir(row[1].(string))
			if err != nil {
				return err
			}
			files, err := runner.ListTree(ctx, dir, root)
			if err != nil {
				if tagOnly, _ := row[2].(bool); tagOnly {
					continue
				}
				return fmt.Errorf("query: listing tree %s: %w", root, err)
			}
			rows := make([]lake.TreeFileRow, len(files))
			for i, f := range files {
				rows[i] = lake.TreeFileRow{TreeOID: string(root), Mode: f.Mode, Kind: f.Kind(), OID: string(f.OID)}
				rows[i].Path, rows[i].PathRaw = lake.Text(f.Path)
			}
			n, err := w.Write(rows...)
			d.Rows += int64(n)
			if err != nil {
				return err
			}
		}
		return w.Close()
	}()
	if err != nil {
		w.Abort()
		return d, errors.Join(err, r.Abort())
	}
	if err := r.Publish(ctx, lake.ManifestChange{}); err != nil {
		return d, errors.Join(err, r.Abort())
	}
	return d, nil
}

var errMismatch = errors.New("path_changes does not match changes")

func derivePathChanges(ctx context.Context, l *lake.Lake, rebuild bool, have, want int64) (Derived, error) {
	d := Derived{Table: lake.TablePathChanges, Rebuilt: rebuild}
	mt, err := begin(ctx, l)
	if err != nil {
		return d, err
	}
	which := "c.commit_oid NOT IN (SELECT DISTINCT commit_oid FROM path_changes)"
	only := "WHERE blob_oid IN (SELECT new_oid FROM changes c WHERE " + which + ")"
	if rebuild {
		which, only, have = "true", "", 0
	}
	// The joined rows go to one unsorted file in the run's directory, which the publish or
	// the abort removes; the export sorts that file on its own, so the sort can spill.
	stage := filepath.Join(mt.e.dir, filepath.FromSlash(mt.r.Dir()), "derive-"+lake.TablePathChanges+"-unsorted.parquet")
	var staged int64
	if staged, err = mt.e.db.ExportParquet(ctx, fmt.Sprintf(pathChangesQuery, which, only), stage, duckdb.ParquetOptions{}); err == nil {
		var size int64
		if fi, serr := os.Stat(stage); serr == nil {
			size = fi.Size()
		}
		d.Rows, err = mt.exportSorted(ctx, lake.TablePathChanges, "derive-"+lake.TablePathChanges,
			sortedSource{from: readParquet("", []string{stage}, false), cols: "*", rows: staged, bytes: size}, CompactFileBytes)
		_ = os.Remove(stage)
	}
	if err == nil && have+d.Rows != want {
		err = fmt.Errorf("query: %w: it would hold %d rows, changes holds %d", errMismatch, have+d.Rows, want)
	}
	c := lake.ManifestChange{}
	if rebuild {
		c.Replace = []string{lake.TablePathChanges}
	}
	return d, mt.finish(ctx, c, err)
}

// ReadModelsCurrent is whether path_changes matches changes in m, so browse.go may read it and a
// sync that found nothing new need not derive again.
func ReadModelsCurrent(m lake.Manifest) bool {
	n := m.Rows(lake.TableChanges)
	return n > 0 && m.Rows(lake.TablePathChanges) == n
}
