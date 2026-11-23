package query

import (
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
