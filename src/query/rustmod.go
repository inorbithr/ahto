package query

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/inorbithr/ahto/src/adapters/duckdb"
	"github.com/inorbithr/ahto/src/git"
	"github.com/inorbithr/ahto/src/lake"
)

// The SQL of the Rust module tree. Rust names a module by a path, crate::a::b, whose first
// segment is crate or the crate's own name (tokio::task::coop). The module is the directory
// src/a/b of the crate, or its file src/a/b.rs: ModKey is that name for a file, so both are
// tokio/src/task/coop. The call resolver (rx, in src/source) and the derive step below
// (DeriveRustHidden) read the same helpers, so a use path resolves one way.

// DirOf is the SQL of the directory of a path column: ” at the root.
func DirOf(col string) string { return `regexp_replace(` + col + `, '/?[^/]*$', '')` }

// ExtOf is the SQL of the extension of a path column, so a match stays in one language.
func ExtOf(col string) string { return `regexp_extract(` + col + `, '\.[^./]*$')` }

// SrcRoot is the SQL of the src directory of the crate a path column is in: tokio/src.
func SrcRoot(col string) string { return `regexp_extract(` + col + `, '^((?:.*?/)?src)/', 1)` }

// ModKey is the SQL of the module a Rust file is: a.rs and a/mod.rs are both a, lib.rs
// and main.rs the crate root.
func ModKey(col string) string { return `regexp_replace(` + col + `, '(/(mod|lib|main))?\.rs$', '')` }

// PathHead and PathRest are the SQL of the first segment of a path::like::this and the
// rest after it (without its ::).
func PathHead(x string) string { return `regexp_extract(` + x + `, '^[^:]*')` }
func PathRest(x string) string { return `regexp_replace(` + x + `, '^[^:]*(::)?', '')` }

// ModAt is the SQL of the module key that the path x names, written in the crate whose
// src directory is root: the root, then the path without its head, as directories.
func ModAt(root, x string) string {
	return `(` + root + ` || CASE WHEN ` + PathRest(x) + ` = '' THEN '' ELSE '/' || replace(` + PathRest(x) + `, '::', '/') END)`
}

// RustUseMod is the SQL of the module key that the module path up names, written in the
// file at path col as Rust reads it: from crate, from self or super, or relative to the
// module the file is.
func RustUseMod(file, up string) string {
	return `(CASE ` + PathHead(up) + `
      WHEN 'crate' THEN ` + ModAt(SrcRoot(file), up) + `
      WHEN 'self' THEN ` + ModAt(ModKey(file), up) + `
      WHEN 'super' THEN ` + ModAt(DirOf(ModKey(file)), up) + `
      ELSE ` + ModKey(file) + ` || '/' || replace(` + up + `, '::', '/') END)`
}

// ImportRow is the SQL condition that the imports row i is an import or a pub use, not the
// record of an out-of-line mod x; (kind mod or pub_mod).
const ImportRow = `(i.kind IS NULL OR i.kind = 'pub_use')`

// rustHiddenSQL is, for the root trees %s (a list of quoted oids), the rows of rust_hidden.
// mod x; in a file is the module x of it: the file a.rs or a/mod.rs, key ModKey/x. hid is
// the keys (mk) of the modules a private mod x; hides, and every module below one, even by a
// pub mod. rex is the items that a plain pub use re-exports from a module (mk): the item
// (name), or * for a glob, read by the path it is written with, so other::imp::Foo does not
// name this imp. A pub use in a hidden module is not counted. A file of a hidden module is
// a row with item ” and one row per item a pub use re-exports from it; a tree is also
// a row with path ” and item ” (it is done), so a tree with nothing hidden is not read again.
var rustHiddenSQL = `WITH RECURSIVE roots(tree_oid) AS (SELECT unnest([%s])),
ri AS MATERIALIZED (
  SELECT t.tree_oid, t.path, i.name, i.kind, i.path AS ipath
  FROM tree_files t JOIN roots r ON r.tree_oid = t.tree_oid JOIN imports i ON i.blob_oid = t.oid
  WHERE ` + ExtOf("t.path") + ` = '.rs' AND i.kind IN ('mod', 'pub_mod', 'pub_use')
), mods AS MATERIALIZED (
  SELECT tree_oid, ` + ModKey("path") + ` AS pk, name, kind FROM ri WHERE kind IN ('mod', 'pub_mod')
), hid(tree_oid, mk) AS MATERIALIZED (
  SELECT tree_oid, pk || '/' || name FROM mods WHERE kind = 'mod'
  UNION
  SELECT m.tree_oid, m.pk || '/' || m.name FROM mods m JOIN hid h ON h.tree_oid = m.tree_oid AND h.mk = m.pk
), rex AS MATERIALIZED (
  SELECT u.tree_oid, ` + RustUseMod("u.path", "u.up") + ` AS mk, u.item FROM (
    SELECT tree_oid, path, CASE WHEN name = '*' THEN ipath ELSE regexp_replace(ipath, '::[^:]*$', '') END AS up,
      CASE WHEN name = '*' THEN '*' ELSE regexp_extract(ipath, '[^:]*$') END AS item
    FROM ri
    WHERE kind = 'pub_use' AND (name = '*' OR ipath LIKE '%%::%%')
      AND (tree_oid, ` + ModKey("path") + `) NOT IN (SELECT tree_oid, mk FROM hid)) u
), hf AS (
  SELECT t.tree_oid, t.path FROM tree_files t JOIN hid h ON h.tree_oid = t.tree_oid AND h.mk = ` + ModKey("t.path") + `
  WHERE ` + ExtOf("t.path") + ` = '.rs'
), rty AS MATERIALIZED (
  SELECT t.tree_oid, ` + SrcRoot("t.path") + ` AS root, s.name,
    bool_or(s.exported AND ((t.tree_oid, ` + ModKey("t.path") + `) NOT IN (SELECT tree_oid, mk FROM hid)
      OR EXISTS (SELECT 1 FROM rex WHERE rex.tree_oid = t.tree_oid AND rex.mk = ` + ModKey("t.path") + ` AND (rex.item = '*' OR rex.item = s.name)))) AS ex
  FROM tree_files t JOIN roots r ON r.tree_oid = t.tree_oid JOIN symbols s ON s.blob_oid = t.oid
  WHERE ` + ExtOf("t.path") + ` = '.rs' AND s.container IS NULL AND s.kind IN ('type', 'struct', 'interface')
  GROUP BY ALL
)
SELECT tree_oid, path, '' AS item FROM hf
UNION
SELECT DISTINCT t.tree_oid, t.path, '!' || ltrim(s.container, '*')
FROM tree_files t JOIN roots r ON r.tree_oid = t.tree_oid JOIN symbols s ON s.blob_oid = t.oid
JOIN rty ON rty.tree_oid = t.tree_oid AND rty.root = ` + SrcRoot("t.path") + ` AND rty.name = ltrim(s.container, '*')
WHERE ` + ExtOf("t.path") + ` = '.rs' AND s.container IS NOT NULL AND NOT rty.ex
UNION
SELECT hf.tree_oid, hf.path, rex.item FROM hf JOIN rex ON rex.tree_oid = hf.tree_oid AND rex.mk = ` + ModKey("hf.path") + `
UNION
SELECT tree_oid, '', '' FROM roots
`

// rustHiddenBatch is how many root trees one rustHiddenSQL reads: it joins the imports of
// every .rs file of them.
const rustHiddenBatch = 16

// DeriveRustHidden adds to rust_hidden the root trees of tree_files with a .rs file that
// it does not have yet and whose .rs files are all parsed (parse.Run calls it when it ends, for
// the imports exist only then), once per tree: the Rust files a private out-of-line module hides
// and the items a pub use of another file brings back (issue 614). An item is exported
// only when plain pub on the whole path from the crate root, which the parse of one file
// cannot see; the readers of symbols.exported (exported_api, search) read this table.
func DeriveRustHidden(ctx context.Context, l *lake.Lake) (Derived, error) {
	d := Derived{Table: lake.TableRustHidden}
	e, err := open(ctx, l, true, "")
	if err != nil {
		return d, err
	}
	res, err := e.SQL(ctx, `SELECT DISTINCT tree_oid FROM tree_files WHERE `+ExtOf("path")+` = '.rs'
  AND tree_oid NOT IN (SELECT tree_oid FROM rust_hidden)
  AND tree_oid NOT IN (SELECT tree_oid FROM tree_files WHERE `+ExtOf("path")+` = '.rs' AND oid NOT IN (SELECT blob_oid FROM parse_status))
ORDER BY tree_oid`)
	if err != nil || len(res.Rows) == 0 {
		return d, errors.Join(err, e.Close())
	}
	var rows []lake.RustHiddenRow
	for i := 0; i < len(res.Rows); i += rustHiddenBatch {
		var q []string
		for _, r := range res.Rows[i:min(i+rustHiddenBatch, len(res.Rows))] {
			q = append(q, duckdb.QuoteText(r[0].(string)))
		}
		out, err := e.SQL(ctx, fmt.Sprintf(rustHiddenSQL, strings.Join(q, ", ")))
		if err != nil {
			return d, errors.Join(err, e.Close())
		}
		for _, r := range out.Rows {
			rows = append(rows, lake.RustHiddenRow{TreeOID: r[0].(string), Path: r[1].(string), Item: r[2].(string)})
		}
	}
	if err := e.Close(); err != nil {
		return d, err
	}
	r, err := l.Begin(ctx)
	if err != nil {
		return d, err
	}
	w := lake.NewTableWriter[lake.RustHiddenRow](l, r, lake.TableRustHidden)
	n, err := w.Write(rows...)
	d.Rows = int64(n)
	if err == nil {
		err = w.Close()
	} else {
		w.Abort()
	}
	if err == nil {
		err = r.Publish(ctx, lake.ManifestChange{})
	}
	if err != nil {
		return d, errors.Join(err, r.Abort())
	}
	return d, nil
}

// ExportedSQL is the SQL condition that the symbol s declared in the file at path (columns
// s.exported, s.name, s.container) of the root tree of commit is exported: the parser's
// exported, and for a Rust file in a module a private mod x; hides, only an item a pub use
// of another file re-exports (the type itself, or the type a member is of). A tree
// rust_hidden has no row for (not derived yet, or no Rust) answers as the parser does.
func (r *Repo) ExportedSQL(ctx context.Context, commit git.OID, s, path string) (string, error) {
	tree, err := r.commitTree(ctx, commit)
	if err != nil {
		return "", err
	}
	return exportedIn(tree, s, path), nil
}

func exportedIn(tree, s, path string) string {
	// Uncorrelated sets, so DuckDB reads the few rows of the tree once (a correlated EXISTS
	// per symbol cost 10 ms on a path with no Rust, 2026-12-03).
	h := `(SELECT path, item FROM rust_hidden WHERE tree_oid = ` + duckdb.QuoteText(tree) + `)`
	item := `ltrim(coalesce(` + s + `.container, ` + s + `.name), '*')`
	return `(` + s + `.exported AND (` + path + ` NOT IN (SELECT path FROM ` + h + ` WHERE item = '')
    OR (` + path + `, '*') IN ` + h + ` OR (` + path + `, ` + item + `) IN ` + h + `)
    AND NOT coalesce((` + path + `, '!' || ltrim(` + s + `.container, '*')) IN ` + h + `, false))`
}
