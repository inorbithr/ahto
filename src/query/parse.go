package query

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/inorbithr/ahto/src/adapters/duckdb"
	"github.com/inorbithr/ahto/src/lake"
)

// The parsing tables (atlas/rfc/0004, Built (Phase 3 for Go)) join the maintenance maps
// here: every row is keyed by blob_oid, so a table is sorted by it and loses the rows of
// the blobs GC drops. Rows with equal keys keep their order, which syntax_nodes needs:
// its row order inside a blob is the node order.
func init() {
	for _, t := range []string{lake.TableSymbols, lake.TableImports, lake.TableSymbolRefs, lake.TableCalls, lake.TableComments} {
		sortKeys[t] = "blob_oid, idx"
	}
	sortKeys[lake.TableParseStatus] = "blob_oid"
	sortKeys[lake.TableSyntaxNodes] = "blob_oid"
	for _, t := range lake.ParseTables {
		gcKeep[t] = "t.blob_oid NOT IN (SELECT oid FROM drop_blobs)"
	}
	gcSeen[lake.SeenParsed] = "drop_blobs"
	seenSources[lake.SeenParsed] = "SELECT DISTINCT blob_oid FROM parse_status"
}

// syntaxTreeColumns are the columns of the syntax_tree view.
var syntaxTreeColumns = []lake.Column{
	{Name: "blob_oid", Type: "VARCHAR"}, {Name: "node_idx", Type: "BIGINT"}, {Name: "parent_idx", Type: "BIGINT"},
	{Name: "depth", Type: "INTEGER"}, {Name: "kind", Type: "VARCHAR"}, {Name: "name", Type: "VARCHAR"},
	{Name: "name_raw", Type: "BLOB"}, {Name: "start_byte", Type: "BIGINT"}, {Name: "end_byte", Type: "BIGINT"},
}

// parseView is the select of the syntax_tree view, which gives syntax_nodes back its
// absolute form: node_idx is the row's place in its blob (row order, file by file),
// parent_idx is node_idx minus parent_delta (NULL for the root), and start_byte is the
// running sum of start_delta.
func parseView(dir string, m lake.Manifest) string {
	files := m.Files(lake.TableSyntaxNodes)
	if len(files) == 0 {
		sel := make([]string, len(syntaxTreeColumns))
		for i, c := range syntaxTreeColumns {
			sel[i] = fmt.Sprintf("CAST(NULL AS %s) AS %s", c.Type, duckdb.QuoteName(c.Name))
		}
		return "SELECT " + strings.Join(sel, ", ") + " WHERE false"
	}
	return parseSelect(readParquet(dir, files, true))
}

// parseSelect is the select of the syntax_tree view over src, the rows of syntax_nodes
// with filename and file_row_number, every row of a blob from one lake.
func parseSelect(src string) string {
	return `SELECT blob_oid, node_idx, CASE WHEN parent_delta = 0 THEN NULL ELSE node_idx - parent_delta END AS parent_idx,
  depth, kind, name, name_raw, start_byte, start_byte + len AS end_byte
FROM (
  SELECT blob_oid, parent_delta, depth, kind, name, name_raw, len,
    row_number() OVER w - 1 AS node_idx,
    CAST(sum(start_delta) OVER (w ROWS UNBOUNDED PRECEDING) AS BIGINT) AS start_byte
  FROM ` + src + `
  WINDOW w AS (PARTITION BY blob_oid ORDER BY filename, file_row_number))`
}

// Supersede drops from the parsing tables every row the lake holds for the blobs oids,
// which run r parsed again (a parse.Version bump or ahto parse --rebuild). It works one
// file at a time: a file that holds none of them stays, a file that holds only them goes,
// and a file that holds some is staged anew in r without them, its rows in their order.
// The files it returns, by table, go to ManifestChange.Drop. Published with r's new rows,
// each blob keeps only its latest parse, so no view counts a blob twice. No step sorts or
// reads a whole table: a sort of every symbol_refs row filled DuckDB's memory and its
// spill on a large lake (2026-11-29).
func Supersede(ctx context.Context, l *lake.Lake, r *lake.Run, oids []string) (drop map[string][]string, err error) {
	if len(oids) == 0 {
		return nil, nil
	}
	mt, err := onRun(ctx, l, r)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, mt.e.Close()) }()
	exec := func(stmt string) error {
		if _, err := mt.e.db.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("query: supersede: %w", err)
		}
		return nil
	}
	if err := exec("CREATE TEMP TABLE superseded(oid VARCHAR)"); err != nil {
		return nil, err
	}
	for start := 0; start < len(oids); start += 4096 {
		vals := make([]string, 0, 4096)
		for _, o := range oids[start:min(start+4096, len(oids))] {
			vals = append(vals, "("+duckdb.QuoteText(o)+")")
		}
		if err := exec("INSERT INTO superseded VALUES " + strings.Join(vals, ", ")); err != nil {
			return nil, err
		}
	}
	const keep = "t.blob_oid NOT IN (SELECT oid FROM superseded)"
	drop = map[string][]string{}
	for _, t := range lake.ParseTables {
		files := mt.m.Files(t)
		if len(files) == 0 {
			continue
		}
		lose, err := mt.lostRows(ctx, files, keep)
		if err != nil {
			return nil, fmt.Errorf("query: supersede: %s: %w", t, err)
		}
		for i, f := range mt.m.Tables[t] {
			n := lose[f.Path]
			if n == 0 {
				continue
			}
			drop[t] = append(drop[t], f.Path)
			want := f.Rows - n
			if want == 0 {
				continue // every row of the file goes
			}
			q := fmt.Sprintf("SELECT * FROM %s AS t WHERE %s", readParquet(mt.e.dir, []string{f.Path}, false), keep)
			got, _, err := mt.stage(ctx, t, fmt.Sprintf("supersede-%s-%d", t, i), q, CompactFileBytes)
			if err != nil {
				return nil, err
			}
			if got != want {
				return nil, fmt.Errorf("query: supersede: %s kept %d rows of %s, not %d", t, got, f.Path, want)
			}
		}
	}
	return drop, nil
}

// lostRows counts, by file, the rows of files that keep does not hold.
func (mt *maintenance) lostRows(ctx context.Context, files []string, keep string) (map[string]int64, error) {
	rel := make(map[string]string, len(files))
	for _, f := range files {
		rel[filepath.Join(mt.e.dir, filepath.FromSlash(f))] = f
	}
	rows, err := mt.e.db.QueryContext(ctx, fmt.Sprintf("SELECT filename, count(*) FROM %s AS t WHERE NOT (%s) GROUP BY filename",
		readParquet(mt.e.dir, files, true), keep))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[string]int64{}
	for rows.Next() {
		var name string
		var n int64
		if err := rows.Scan(&name, &n); err != nil {
			return nil, err
		}
		f, ok := rel[name]
		if !ok {
			return nil, fmt.Errorf("a row from %s, not a file of the table", name)
		}
		out[f] = n
	}
	return out, rows.Err()
}
