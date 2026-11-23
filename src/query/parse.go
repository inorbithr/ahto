package query

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/0x19/ahto/src/adapters/duckdb"
	"github.com/0x19/ahto/src/lake"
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

// parseViews are the views over the parsing tables that need the files of the manifest.
// syntax_tree gives syntax_nodes back its absolute form: node_idx is the row's place in
// its blob (row order, file by file), parent_idx is node_idx minus parent_delta (NULL for
// the root), and start_byte is the running sum of start_delta.
func parseViews(dir string, m lake.Manifest) []string {
	files := m.Files(lake.TableSyntaxNodes)
	if len(files) == 0 {
		sel := make([]string, len(syntaxTreeColumns))
		for i, c := range syntaxTreeColumns {
			sel[i] = fmt.Sprintf("CAST(NULL AS %s) AS %s", c.Type, duckdb.QuoteName(c.Name))
		}
		return []string{"CREATE VIEW syntax_tree AS SELECT " + strings.Join(sel, ", ") + " WHERE false"}
	}
	return []string{`CREATE VIEW syntax_tree AS
SELECT blob_oid, node_idx, CASE WHEN parent_delta = 0 THEN NULL ELSE node_idx - parent_delta END AS parent_idx,
  depth, kind, name, name_raw, start_byte, start_byte + len AS end_byte
FROM (
  SELECT blob_oid, parent_delta, depth, kind, name, name_raw, len,
    row_number() OVER w - 1 AS node_idx,
    CAST(sum(start_delta) OVER (w ROWS UNBOUNDED PRECEDING) AS BIGINT) AS start_byte
  FROM ` + readParquet(dir, files, true) + `
  WINDOW w AS (PARTITION BY blob_oid ORDER BY filename, file_row_number))`}
}

// Supersede drops from the parsing tables every row the lake holds for the blobs oids,
// which run r parsed again (a parse.Version bump or ahto parse --rebuild): each table that
// loses rows is staged anew in r without them, and r's files must replace the table's
// files (the tables it returns go to ManifestChange.Replace). Published with r's new rows,
// each blob keeps only its latest parse, so no view counts a blob twice.
func Supersede(ctx context.Context, l *lake.Lake, r *lake.Run, oids []string) (replace []string, err error) {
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
	for _, t := range lake.ParseTables {
		if len(mt.m.Files(t)) == 0 {
			continue
		}
		var lose int64
		q := fmt.Sprintf("SELECT count(*) FROM %s AS t WHERE NOT (%s)", duckdb.QuoteName(t), keep)
		if err := mt.e.db.QueryRowContext(ctx, q).Scan(&lose); err != nil {
			return nil, fmt.Errorf("query: supersede: %s: %w", t, err)
		}
		if lose == 0 {
			continue
		}
		replace = append(replace, t)
		want := mt.m.Rows(t) - lose
		if want == 0 {
			continue // every old row goes: r's files alone are the table
		}
		n, err := mt.rewrite(ctx, t, keep, CompactFileBytes)
		if err != nil {
			return nil, err
		}
		if n != want {
			return nil, fmt.Errorf("query: supersede: %s kept %d rows, not %d", t, n, want)
		}
	}
	return replace, nil
}
