package query

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/inorbithr/ahto/src/adapters/duckdb"
	"github.com/inorbithr/ahto/src/git"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/perf"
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

// pathFile is the SQL of the file that a #[path = "f.rs"] value (i.path) names, from the
// directory of the declaring file at path col, with ./ and up to 8 levels of ../ folded.
func pathFile(i, col string) string {
	x := DirOf(col) + ` || '/' || ` + i + `.path`
	for n := 0; n < 4; n++ {
		x = `regexp_replace(` + x + `, '(^|/)\./', '\1', 'g')`
	}
	for n := 0; n < 8; n++ {
		x = `regexp_replace(` + x + `, '[^/.][^/]*/\.\./', '', 'g')`
	}
	return x
}

// modTarget is the SQL of the module key that the out-of-line module row i (kind mod or
// pub_mod) of the file at path col is the file of. Its path is self::a::x, the module x below
// the key of the file (below the inline module a, when there is one), or the value of a
// #[path] attribute, read from the directory of the declaring file. A file that a #[path]
// mounts (its key is in pathkeys) has its children in its own directory, as Rust reads them.
func modTarget(i, tree, col string) string {
	rel := `replace(regexp_replace(` + i + `.path, '^self::', ''), '::', '/')`
	base := `(CASE WHEN (` + tree + `, ` + ModKey(col) + `) IN (SELECT tree_oid, k FROM pathkeys) THEN ` + DirOf(col) + ` ELSE ` + ModKey(col) + ` END)`
	return `(CASE WHEN starts_with(` + i + `.path, 'self::') THEN ` + base + ` || '/' || ` + rel + ` ELSE ` + ModKey(pathFile(i, col)) + ` END)`
}

// rustHiddenSQL is, for the root trees %s (a list of quoted oids), the rows of rust_hidden.
// mod x; in a file, or in an inline module of it, or with #[path], is the module of the file
// it names (modTarget). hid is the keys (mk) of the modules a private mod x; hides, and
// every module below one, even by a pub mod. rex is the items that a plain pub use
// re-exports from a module (mk): the item (name), or * for a glob, read by the path it is
// written with, so other::imp::Foo does not name this imp. A module is a file or an inline
// module (the file's key, then the module path). A pub use in a hidden module counts only for
// what that module itself exports, so a chain of pub use (and pub use ... as Alias) through
// hidden files holds. rty is each type of a crate (root) with its module (mk) and whether it
// is exported, for the members written elsewhere. The rows:
//   - a file of a hidden module: item ” (hf), and one row per item a pub use brings back;
//   - '!' || Type: the members of Type written in this file are not exported, because the
//     type is crate-private (the type the impl names: its own module, or the one a use or
//     the impl's path brings in; else the one of that name in the crate);
//   - '+' || start_byte: the item at that byte, in an inline module of the file, is exported
//     because a pub use of another file names the module;
//   - path ” and item ” for the tree itself (it is done), so a tree with nothing to say is
//     not read again.
var rustHiddenSQL = `WITH RECURSIVE roots(tree_oid) AS (SELECT unnest([%s])),
ri AS MATERIALIZED (
  SELECT t.tree_oid, t.path AS fpath, t.oid, i.name, i.kind, i.path, i.start_byte
  FROM tree_files t JOIN roots r ON r.tree_oid = t.tree_oid JOIN imports i ON i.blob_oid = t.oid
  WHERE ` + ExtOf("t.path") + ` = '.rs' AND (i.kind IN ('mod', 'pub_mod', 'pub_use', 'mod_item', 'impl_path')
    OR (i.kind IS NULL AND i.path LIKE '%%::%%'))
), pathkeys AS MATERIALIZED (
  SELECT DISTINCT tree_oid, ` + ModKey(pathFile("m", "m.fpath")) + ` AS k
  FROM ri m WHERE m.kind IN ('mod', 'pub_mod') AND NOT starts_with(m.path, 'self::')
), mods AS MATERIALIZED (
  SELECT m.tree_oid, ` + ModKey("m.fpath") + ` AS pk, ` + modTarget("m", "m.tree_oid", "m.fpath") + ` AS mk, m.kind
  FROM ri m WHERE m.kind IN ('mod', 'pub_mod')
), hid(tree_oid, mk) AS (
  SELECT tree_oid, mk FROM mods WHERE kind = 'mod'
  UNION
  SELECT m.tree_oid, m.mk FROM mods m JOIN hid h ON h.tree_oid = m.tree_oid AND h.mk = m.pk
), uses AS MATERIALIZED (
  SELECT tree_oid, fpath, CASE WHEN name = '*' THEN path ELSE regexp_replace(path, '::[^:]*$', '') END AS up,
    CASE WHEN name = '*' THEN '*' ELSE regexp_extract(path, '[^:]*$') END AS item,
    (tree_oid, ` + ModKey("fpath") + `) IN (SELECT tree_oid, mk FROM hid) AS hidden
  FROM ri WHERE kind = 'pub_use' AND (name = '*' OR path LIKE '%%::%%')
), rex(tree_oid, mk, item) AS (
  SELECT tree_oid, ` + RustUseMod("fpath", "up") + `, item FROM uses WHERE NOT hidden
  UNION
  SELECT u.tree_oid, ` + RustUseMod("u.fpath", "u.up") + `, CASE WHEN u.item = '*' THEN r.item ELSE u.item END
  FROM uses u JOIN rex r ON r.tree_oid = u.tree_oid AND r.mk = ` + ModKey("u.fpath") + ` AND (r.item = '*' OR u.item = '*' OR r.item = u.item)
  WHERE u.hidden
), hf AS (
  SELECT t.tree_oid, t.path FROM tree_files t JOIN hid h ON h.tree_oid = t.tree_oid AND h.mk = ` + ModKey("t.path") + `
  WHERE ` + ExtOf("t.path") + ` = '.rs'
), mitok AS MATERIALIZED (
  SELECT DISTINCT mi.tree_oid, mi.fpath AS path, s.start_byte
  FROM ri mi JOIN symbols s ON s.blob_oid = mi.oid AND ltrim(coalesce(s.container, s.name), '*') = mi.name
    AND mi.start_byte BETWEEN s.start_byte AND s.end_byte
  JOIN rex ON rex.tree_oid = mi.tree_oid AND rex.mk = ` + ModKey("mi.fpath") + ` || '/' || replace(mi.path, '::', '/')
    AND (rex.item = '*' OR rex.item = mi.name)
  WHERE mi.kind = 'mod_item'
), rty AS MATERIALIZED (
  SELECT t.tree_oid, ` + SrcRoot("t.path") + ` AS root, ` + ModKey("t.path") + ` AS mk, s.name,
    bool_or((s.exported AND ((t.tree_oid, ` + ModKey("t.path") + `) NOT IN (SELECT tree_oid, mk FROM hid)
      OR EXISTS (SELECT 1 FROM rex WHERE rex.tree_oid = t.tree_oid AND rex.mk = ` + ModKey("t.path") + ` AND (rex.item = '*' OR rex.item = s.name))))
      OR (t.tree_oid, t.path, s.start_byte) IN (SELECT tree_oid, path, start_byte FROM mitok)) AS ex
  FROM tree_files t JOIN roots r ON r.tree_oid = t.tree_oid JOIN symbols s ON s.blob_oid = t.oid
  WHERE ` + ExtOf("t.path") + ` = '.rs' AND s.container IS NULL AND s.kind IN ('type', 'struct', 'interface')
  GROUP BY ALL
), cand AS MATERIALIZED (
  SELECT DISTINCT t.tree_oid, t.path, t.oid, ` + SrcRoot("t.path") + ` AS root, ` + ModKey("t.path") + ` AS mk, ltrim(s.container, '*') AS name
  FROM tree_files t JOIN roots r ON r.tree_oid = t.tree_oid JOIN symbols s ON s.blob_oid = t.oid
  WHERE ` + ExtOf("t.path") + ` = '.rs' AND s.container IS NOT NULL
), near AS MATERIALIZED (
  SELECT c.tree_oid, c.path, c.name, r.ex FROM cand c JOIN rty r
    ON r.tree_oid = c.tree_oid AND r.root = c.root AND r.name = c.name AND r.mk = c.mk
  UNION ALL
  SELECT c.tree_oid, c.path, c.name, r.ex FROM cand c JOIN ri ui ON ui.tree_oid = c.tree_oid AND ui.fpath = c.path AND ui.name = c.name
    AND (ui.kind IS NULL OR ui.kind = 'pub_use') AND ui.path LIKE '%%::%%'
  JOIN rty r ON r.tree_oid = c.tree_oid AND r.root = c.root AND r.name = regexp_replace(ui.path, '^.*::', '')
    AND r.mk = ` + RustUseMod("c.path", `regexp_replace(ui.path, '::[^:]*$', '')`) + `
  UNION ALL
  SELECT c.tree_oid, c.path, c.name, r.ex FROM cand c JOIN ri ui ON ui.tree_oid = c.tree_oid AND ui.fpath = c.path AND ui.kind = 'impl_path' AND ui.name = c.name
  JOIN rty r ON r.tree_oid = c.tree_oid AND r.root = c.root AND r.name = c.name AND r.mk = ` + RustUseMod("c.path", "ui.path") + `
), nearv AS MATERIALIZED (
  SELECT tree_oid, path, name, bool_or(ex) AS ex FROM near GROUP BY ALL
), anyv AS MATERIALIZED (
  SELECT tree_oid, root, name, bool_or(ex) AS ex FROM rty GROUP BY ALL
)
SELECT tree_oid, path, '' AS item FROM hf
UNION
SELECT c.tree_oid, c.path, '!' || c.name FROM cand c
  LEFT JOIN nearv n ON n.tree_oid = c.tree_oid AND n.path = c.path AND n.name = c.name
  LEFT JOIN anyv a ON a.tree_oid = c.tree_oid AND a.root = c.root AND a.name = c.name
WHERE (n.ex IS NOT NULL AND NOT n.ex) OR (n.ex IS NULL AND a.ex IS NOT NULL AND NOT a.ex)
UNION
SELECT hf.tree_oid, hf.path, rex.item FROM hf JOIN rex ON rex.tree_oid = hf.tree_oid AND rex.mk = ` + ModKey("hf.path") + `
UNION
SELECT tree_oid, path, '+' || start_byte FROM mitok
UNION
SELECT tree_oid, '', '' FROM roots
`

// rustHiddenBatch is how many root trees one rustHiddenSQL reads: it joins the imports of
// every .rs file of them.
const rustHiddenBatch = 16

// rustDeriveMemory is the most memory the engine of DeriveRustHidden takes (the lake's
// query_memory, half the machine's by default, let it grow 67 MB over a tokio parse).
const rustDeriveMemory = "128MB"

// DeriveRustHidden adds to rust_hidden the root trees of tree_files with a .rs file that
// it does not have yet and whose .rs files are all parsed (parse.Run calls it when it ends, for
// the imports exist only then), once per tree: the Rust files a private out-of-line module hides
// and the items a pub use of another file brings back (issue 614). An item is exported
// only when plain pub on the whole path from the crate root, which the parse of one file
// cannot see; the readers of symbols.exported (exported_api, search) read this table.
func DeriveRustHidden(ctx context.Context, l *lake.Lake) (Derived, error) {
	defer perf.Span(ctx, "rust.derive")()
	d := Derived{Table: lake.TableRustHidden}
	e, err := openMem(ctx, l, true, "", rustDeriveMemory)
	if err != nil {
		return d, err
	}
	// One query selects the trees and, for a tree whose .rs files (paths and blobs) are those of
	// a tree already derived, that tree's rows: the same answer, so they are copied instead of
	// reading the imports again (a commit that touches no .rs file, the same tree seen from
	// another ref). A tree with no such twin comes back with null columns.
	endSel := perf.Span(ctx, "rust.select")
	res, err := e.SQL(ctx, `WITH sig AS (
  SELECT tree_oid, md5(string_agg(path || ':' || oid, ',' ORDER BY path)) AS s
  FROM tree_files WHERE `+ExtOf("path")+` = '.rs' GROUP BY tree_oid),
sel AS (
  SELECT DISTINCT tree_oid FROM tree_files WHERE `+ExtOf("path")+` = '.rs'
  AND tree_oid NOT IN (SELECT tree_oid FROM rust_hidden)
  AND tree_oid NOT IN (SELECT tree_oid FROM tree_files WHERE `+ExtOf("path")+` = '.rs' AND oid NOT IN (SELECT blob_oid FROM parse_status)))
SELECT sel.tree_oid, h.tree_oid, h.path, h.item
FROM sel JOIN sig n ON n.tree_oid = sel.tree_oid
LEFT JOIN sig o ON o.s = n.s AND o.tree_oid IN (SELECT tree_oid FROM rust_hidden)
LEFT JOIN rust_hidden h ON h.tree_oid = o.tree_oid
ORDER BY sel.tree_oid`)
	endSel()
	if err != nil || len(res.Rows) == 0 {
		return d, errors.Join(err, e.Close())
	}
	var rows []lake.RustHiddenRow
	seen := map[string]string{}
	var todo [][]any
	for _, r := range res.Rows {
		n := r[0].(string)
		if r[1] == nil {
			if _, ok := seen[n]; !ok {
				seen[n] = ""
				todo = append(todo, r)
			}
			continue
		}
		o := r[1].(string)
		if from, ok := seen[n]; ok && from != o {
			continue
		}
		seen[n] = o
		rows = append(rows, lake.RustHiddenRow{TreeOID: n, Path: r[2].(string), Item: r[3].(string)})
	}
	for i := 0; i < len(todo); i += rustHiddenBatch {
		var q []string
		for _, r := range todo[i:min(i+rustHiddenBatch, len(todo))] {
			q = append(q, duckdb.QuoteText(r[0].(string)))
		}
		endRules := perf.Span(ctx, "rust.rules")
		out, err := e.SQL(ctx, fmt.Sprintf(rustHiddenSQL, strings.Join(q, ", ")))
		endRules()
		if err != nil {
			return d, errors.Join(err, e.Close())
		}
		for _, r := range out.Rows {
			rows = append(rows, lake.RustHiddenRow{TreeOID: r[0].(string), Path: r[1].(string), Item: r[2].(string)})
		}
	}
	endClose := perf.Span(ctx, "rust.close")
	err = e.Close()
	endClose()
	if err != nil {
		return d, err
	}
	defer perf.Span(ctx, "rust.write")()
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
// s.exported, s.name, s.container, s.start_byte) of the root tree of commit is exported: the
// parser's exported, and for a Rust file in a module a private mod x; hides, only an item a
// pub use of another file re-exports (the type itself, or the type a member is of). A tree
// rust_hidden has no row for (not derived yet, or no Rust) answers as the parser does.
// The few rows of the tree are read once per tree (kept for the snapshot) and written into
// the condition as constants, so a query reads no table for them (a join or a subquery on
// rust_hidden cost 11 ms a call on a tokio path, 2026-12-03).
func (r *Repo) ExportedSQL(ctx context.Context, commit git.OID, s, path string) (string, error) {
	return r.ExportedSQLUnder(ctx, commit, s, path, "")
}

// ExportedSQLUnder is ExportedSQL for a query that keeps only the files whose path starts
// with under (the exported_api path): the constants hold the rows of those files alone, so
// the condition is small (the rows of all of tokio doubled a call's time, 2026-12-03). A
// file outside under gets a wrong answer the query drops.
func (r *Repo) ExportedSQLUnder(ctx context.Context, commit git.OID, s, path, under string) (string, error) {
	tree, err := r.commitTree(ctx, commit)
	if err != nil {
		return "", err
	}
	rs, err := r.rustRows(ctx, tree, under)
	if err != nil {
		return "", err
	}
	if rs == nil {
		return s + ".exported", nil
	}
	return rs.exportedIn(s, path), nil
}

// rustRows is the rust_hidden rows of tree as constants of a condition, or nil when the tree
// has none besides the done row (no Rust, or not derived yet): it is read as the parser
// wrote it, with main's plain query. A lake whose manifest has no rust_hidden rows at all
// answers without a query.
func (r *Repo) rustRows(ctx context.Context, tree, under string) (*rustSets, error) {
	if r.e.m.Rows(lake.TableRustHidden) == 0 {
		return nil, nil
	}
	key := tree + rustKeySep + under
	if v, ok := r.rustTree.Get(key); ok {
		return v, nil
	}
	res, err := r.e.SQL(ctx, "SELECT path, item FROM rust_hidden WHERE tree_oid = $1 AND path <> '' AND starts_with(path, $2)", tree, under)
	if err != nil {
		return nil, err
	}
	var rs *rustSets
	if len(res.Rows) > 0 {
		rs = &rustSets{}
		var hid, items, plus, bang []string
		for _, row := range res.Rows {
			p, item := row[0].(string), row[1].(string)
			switch {
			case item == "":
				hid = append(hid, duckdb.QuoteText(p))
			case item[0] == '+':
				plus = append(plus, duckdb.QuoteText(p+rustKeySep+item))
			case item[0] == '!':
				bang = append(bang, duckdb.QuoteText(p+rustKeySep+item))
			default:
				items = append(items, duckdb.QuoteText(p+rustKeySep+item))
			}
		}
		rs.hid, rs.items = strings.Join(hid, ", "), strings.Join(items, ", ")
		rs.plus, rs.bang = strings.Join(plus, ", "), strings.Join(bang, ", ")
	}
	r.rustTree.Add(key, rs)
	return rs, nil
}

// rustKeySep joins a path and an item in a key; a path holds no unit separator.
const rustKeySep = "\x1f"

// rustSets are the rows of rust_hidden of one tree as the lists of an IN, one per kind of row,
// so a probe reads only the rows of its kind: hid the paths of the files in a hidden module,
// items the re-exported items (path, separator, item), plus the inline modules a pub use
// exports ('+' and the start byte), bang the members of a crate-private type ('!' and the
// type).
type rustSets struct{ hid, items, plus, bang string }

func (rs *rustSets) exportedIn(s, path string) string {
	in := func(x, list string) string {
		if list == "" {
			return `false`
		}
		return `(` + path + ` || chr(31) || ` + x + `) IN (` + list + `)`
	}
	hidden := `false`
	if rs.hid != "" {
		hidden = path + ` IN (` + rs.hid + `)`
	}
	item := `ltrim(coalesce(` + s + `.container, ` + s + `.name), '*')`
	c := `((` + s + `.exported AND (NOT ` + hidden + ` OR ` + in(`'*'`, rs.items) + ` OR ` + in(item, rs.items) + `))`
	if rs.plus != "" {
		c += `
    OR ` + in(`'+' || `+s+`.start_byte`, rs.plus)
	}
	c += `)`
	if rs.bang != "" {
		c += `
    AND NOT coalesce(` + in(`'!' || ltrim(`+s+`.container, '*')`, rs.bang) + `, false)`
	}
	return `(` + c + `)`
}

// treeList is the quoted tree oids of the first column of rows, for an IN list.
func treeList(rows [][]any) string {
	q := make([]string, len(rows))
	for i, r := range rows {
		q[i] = duckdb.QuoteText(r[0].(string))
	}
	return strings.Join(q, ", ")
}
