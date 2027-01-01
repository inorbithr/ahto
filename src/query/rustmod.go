package query

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/inorbithr/ahto/src/adapters/duckdb"
	"github.com/inorbithr/ahto/src/filerole"
	"github.com/inorbithr/ahto/src/git"
	"github.com/inorbithr/ahto/src/perf"
)

// The SQL of the Rust module tree. Rust names a module by a path, crate::a::b, whose first
// segment is crate or the crate's own name (tokio::task::coop). The module is the directory
// src/a/b of the crate, or its file src/a/b.rs: ModKey is that name for a file, so both are
// tokio/src/task/coop. The call resolver (rx, in src/source) and the derive below
// (rustHiddenFor) read the same helpers, so a use path resolves one way.

// DirOf is the SQL of the directory of a path column: ” at the root.
func DirOf(col string) string { return `regexp_replace(` + col + `, '/?[^/]*$', '')` }

// ExtOf is the SQL of the extension of a path column, so a match stays in one language.
func ExtOf(col string) string { return `regexp_extract(` + col + `, '\.[^./]*$')` }

// SrcRoot is the SQL of the src directory of the crate a path column is in: tokio/src.
func SrcRoot(col string) string { return `regexp_extract(` + col + `, '^((?:.*?/)?src)/', 1)` }

// ModKey is the SQL of the module a Rust file is: a.rs and a/mod.rs are both a, lib.rs
// and main.rs the crate root.
func ModKey(col string) string {
	return `regexp_replace(` + col + `, '(/(mod|lib|main))?` + filerole.ExtRegexp(filerole.RustExts) + `$', '')`
}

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
// file at path col as Rust reads it: from crate, from self or super (one module up for each
// super), or relative to the module the file is.
func RustUseMod(file, up string) string {
	return `(CASE ` + PathHead(up) + `
      WHEN 'crate' THEN ` + ModAt(SrcRoot(file), up) + `
      WHEN 'self' THEN ` + ModAt(ModKey(file), up) + `
      WHEN 'super' THEN array_to_string(string_split(` + ModKey(file) + `, '/')[:-1 - (length(regexp_extract(` + up + `, '^super(::super\b)*')) + 2) // 7], '/')
        || regexp_replace(replace(` + up + `, '::', '/'), '^super(/super\b)*', '')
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

// DefinedName is the SQL of the name that the use row x (of calls or symbol_refs, written in
// col) is defined with: the last of its import path when a Rust use brought it in, which is
// open for a call of gate_open after use gate::open as gate_open; else the name as written.
func DefinedName(x, col string) string {
	return `(CASE WHEN ` + x + `.resolution = 'import' AND ` + x + `.qualifier IS NULL AND contains(` + x + `.import_path, '::') THEN regexp_extract(` + x + `.import_path, '[^:]*$') ELSE ` + x + `.` + col + ` END)`
}

// RustMountSQL is each file (path) of f that a #[path] attribute mounts, with the path that its
// module would have without the attribute (at), so super in it is the module that declares it.
var RustMountSQL = `SELECT ` + pathFile("i", "fi.path") + ` AS path, min(` + ModKey("fi.path") + ` || '/' || i.name || '.rs') AS at
  FROM imports i JOIN f fi ON fi.oid = i.blob_oid
  WHERE i.kind IN ('mod', 'pub_mod') AND NOT starts_with(i.path, 'self::') AND ` + filerole.EndsWith("fi.path", filerole.RustExts) + ` GROUP BY 1`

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

// rustHiddenSQL is, for the root trees %s (a list of quoted oids), the rows of the Rust module rules.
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
//
// rsb is the blob ids of the trees' .rs files; rimp and rsym are the rows of imports and symbols
// of those blobs only, cut before any join: the cost follows the Rust in the tree, not the
// lake (the demo head load derive cost 111 s, 32 to 42 s on trees with little Rust, 2026-12-10).
// A name over mostName bytes is left out of both, since the rows are held in memory: such an item is exported as the parser says.
// A mod is never left out, so its file stays hidden.
// rimp and rsym stay MATERIALIZED: rsym is read three times (mitok, rty, cand), and inlined it was
// 14% slower on the Mac (median 82 ms against 72 ms, 1,500-file tree, 2026-12-10).
var rustHiddenSQL = `WITH RECURSIVE roots(tree_oid) AS (SELECT unnest([%s])),
rsb AS MATERIALIZED (
  SELECT DISTINCT t.oid FROM tree_files t JOIN roots r ON r.tree_oid = t.tree_oid
  WHERE ` + filerole.EndsWith("t.path", filerole.RustExts) + `
), rimp AS MATERIALIZED (
  SELECT blob_oid, name, kind, path, start_byte FROM imports WHERE blob_oid IN (SELECT oid FROM rsb)
    AND (kind IN ('mod', 'pub_mod') OR greatest(strlen(name), strlen(path)) <= ` + strconv.Itoa(mostName) + `)
), rsym AS MATERIALIZED (
  SELECT blob_oid, name, container, kind, exported, start_byte, end_byte FROM symbols WHERE blob_oid IN (SELECT oid FROM rsb)
    AND greatest(strlen(name), strlen(container)) <= ` + strconv.Itoa(mostName) + `
),
ri AS MATERIALIZED (
  SELECT t.tree_oid, t.path AS fpath, t.oid, i.name, i.kind, i.path, i.start_byte
  FROM tree_files t JOIN roots r ON r.tree_oid = t.tree_oid JOIN rimp i ON i.blob_oid = t.oid
  WHERE ` + filerole.EndsWith("t.path", filerole.RustExts) + ` AND (i.kind IN ('mod', 'pub_mod', 'pub_use', 'mod_item', 'impl_path')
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
  WHERE ` + filerole.EndsWith("t.path", filerole.RustExts) + `
), mitok AS MATERIALIZED (
  SELECT DISTINCT mi.tree_oid, mi.fpath AS path, s.start_byte
  FROM ri mi JOIN rsym s ON s.blob_oid = mi.oid AND ltrim(coalesce(s.container, s.name), '*') = mi.name
    AND mi.start_byte BETWEEN s.start_byte AND s.end_byte
  JOIN rex ON rex.tree_oid = mi.tree_oid AND rex.mk = ` + ModKey("mi.fpath") + ` || '/' || replace(mi.path, '::', '/')
    AND (rex.item = '*' OR rex.item = mi.name)
  WHERE mi.kind = 'mod_item'
), rty AS MATERIALIZED (
  SELECT t.tree_oid, ` + SrcRoot("t.path") + ` AS root, ` + ModKey("t.path") + ` AS mk, s.name,
    bool_or((s.exported AND ((t.tree_oid, ` + ModKey("t.path") + `) NOT IN (SELECT tree_oid, mk FROM hid)
      OR EXISTS (SELECT 1 FROM rex WHERE rex.tree_oid = t.tree_oid AND rex.mk = ` + ModKey("t.path") + ` AND (rex.item = '*' OR rex.item = s.name))))
      OR (t.tree_oid, t.path, s.start_byte) IN (SELECT tree_oid, path, start_byte FROM mitok)) AS ex
  FROM tree_files t JOIN roots r ON r.tree_oid = t.tree_oid JOIN rsym s ON s.blob_oid = t.oid
  WHERE ` + filerole.EndsWith("t.path", filerole.RustExts) + ` AND s.container IS NULL AND s.kind IN ('type', 'struct', 'interface')
  GROUP BY ALL
), cand AS MATERIALIZED (
  SELECT DISTINCT t.tree_oid, t.path, t.oid, ` + SrcRoot("t.path") + ` AS root, ` + ModKey("t.path") + ` AS mk, ltrim(s.container, '*') AS name
  FROM tree_files t JOIN roots r ON r.tree_oid = t.tree_oid JOIN rsym s ON s.blob_oid = t.oid
  WHERE ` + filerole.EndsWith("t.path", filerole.RustExts) + ` AND s.container IS NOT NULL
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

// rustHiddenFor is the rows of rustHiddenSQL for the root tree tree: the Rust files a private
// out-of-line module hides and the items a pub use of another file brings back (issue 614). An
// item is exported only when plain pub on the whole path from the crate root, which the parse
// of one file cannot see. It is derived when a query first needs the tree (rustRows), not
// while the crawl parses: a sync paid 0.23 s for it on one changed .rs file (2026-12-03).
// A tree with no .rs file has no rows; ready is false while the tree has no tree_files rows or a
// .rs file is not parsed yet (a snapshot can show the crawl before the derive and the parse), and then nothing is kept for the tree.
func (r *Repo) rustHiddenFor(ctx context.Context, tree string, tm *rustTimes) (rows [][2]string, ready bool, err error) {
	t0 := time.Now()
	// The first read touches tree_files alone: a tree with no .rs file stops here and never
	// reads parse_status (a mark join against all of it ran for every file of the tree, and
	// its cost followed the size of the lake, not the Rust in the tree, 2026-12-10).
	res, err := r.e.SQL(ctx, `SELECT count(*), count(*) FILTER (WHERE `+filerole.EndsWith("path", filerole.RustExts)+`)
FROM tree_files WHERE tree_oid = $1`, tree)
	if err != nil || len(res.Rows) == 0 {
		return nil, false, err
	}
	total, n := res.Rows[0][0].(int64), res.Rows[0][1].(int64)
	var unparsed int64
	if total > 0 && n > 0 {
		// The blobs of the tree's .rs files, joined to parse_status from the small side, so
		// only their rows are read.
		res, err = r.e.SQL(ctx, `WITH rs AS MATERIALIZED (
  SELECT DISTINCT oid FROM tree_files WHERE tree_oid = $1 AND `+filerole.EndsWith("path", filerole.RustExts)+`
) SELECT (SELECT count(*) FROM rs) - (SELECT count(DISTINCT p.blob_oid) FROM parse_status p JOIN rs ON rs.oid = p.blob_oid)`, tree)
		if err != nil || len(res.Rows) == 0 {
			return nil, false, err
		}
		unparsed = res.Rows[0][0].(int64)
	}
	if tm != nil {
		tm.count = time.Since(t0)
	}
	// A tree tree_files does not have yet (a sync shows the new head before its files are
	// derived) is not a tree with no .rs file: nothing is kept for it, or its hidden items
	// would be served as exported for the rest of the snapshot.
	if total == 0 || unparsed > 0 {
		return nil, false, nil
	}
	if n == 0 {
		return nil, true, nil
	}
	if tm != nil {
		defer func(t time.Time) { tm.derive = time.Since(t) }(time.Now())
	}
	defer perf.Span(ctx, "rust.derive")()
	out, err := r.e.SQL(ctx, fmt.Sprintf(rustHiddenSQL, duckdb.QuoteText(tree)))
	if err != nil {
		return nil, false, err
	}
	rows = make([][2]string, 0, len(out.Rows))
	for _, row := range out.Rows {
		if p := row[1].(string); p != "" {
			rows = append(rows, [2]string{p, row[2].(string)})
		}
	}
	return rows, true, nil
}

// ExportedSQL is the SQL condition that the symbol s declared in the file at path (columns
// s.exported, s.name, s.container, s.start_byte) of the root tree of commit is exported: the
// parser's exported, and for a Rust file in a module a private mod x; hides, only an item a
// pub use of another file re-exports (the type itself, or the type a member is of). A tree
// with no derived rows (no Rust, or not parsed yet) answers as the parser does.
// The few rows of the tree are read once per tree (kept for the snapshot) and written into
// the condition as constants, so a query reads no table for them (a join or a subquery on
// a table join cost 11 ms a call on a tokio path, 2026-12-03).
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

// rustRows is the derived Rust rows of tree as constants of a condition, or nil when the tree
// has none (no Rust, or its Rust is not parsed yet): it is read as the parser wrote it, with
// main's plain query. The first query that needs a tree derives it once (rustHiddenFor, about
// 0.25 s on tokio), and the other queries of the snapshot read the cached rows; concurrent
// first queries of one tree wait for the one that derives.
func (r *Repo) rustRows(ctx context.Context, tree, under string) (*rustSets, error) {
	key := tree + rustKeySep + under
	if v, ok := r.rustTree.Get(key); ok {
		return v, nil
	}
	all, ready, err := r.rustAll(ctx, tree, nil)
	if err != nil || !ready {
		return nil, err
	}
	var rs *rustSets
	var hid, items, plus, bang []string
	for _, row := range all {
		p, item := row[0], row[1]
		if !strings.HasPrefix(p, under) {
			continue
		}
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
	if len(hid)+len(items)+len(plus)+len(bang) > 0 {
		rs = &rustSets{hid: strings.Join(hid, ", "), items: strings.Join(items, ", "),
			plus: strings.Join(plus, ", "), bang: strings.Join(bang, ", ")}
	}
	r.rustTree.Add(key, rs)
	return rs, nil
}

// rustAll is the rows of rustHiddenFor of tree, derived once per tree (when ready): the mutex makes a
// second caller wait for the first instead of running the rules again.
func (r *Repo) rustAll(ctx context.Context, tree string, tm *rustTimes) ([][2]string, bool, error) {
	t0 := time.Now()
	r.rustMu.Lock()
	defer r.rustMu.Unlock()
	if tm != nil {
		tm.wait = time.Since(t0)
	}
	if v, ok := r.rustFull.Get(tree); ok {
		return v, true, nil
	}
	all, ready, err := r.rustHiddenFor(ctx, tree, tm)
	if err != nil || !ready {
		return nil, false, err
	}
	r.e.rustDerives.Add(1)
	r.rustFull.Add(tree, all)
	return all, true, nil
}

// rustFileVersion is the format of the kept Rust rows; raise it when the layout or the derive SQL changes (the rows then differ with no snapshot moved).
const rustFileVersion = 2

// rustKind is the kept file of the Rust rows of a repository's head tree (keptfile.go): the
// tree id, then the (path, item) rows rustHiddenFor derived. The rows depend only on the
// tree's files and their parse, and the file is written once they are ready for the
// snapshot, so the snapshot, schema and format keep a file from outliving what it came from.
var rustKind = keptKind{prefix: "rust", magic: [4]byte{'A', 'H', 'R', 'R'}, version: rustFileVersion}

// writeRustFile keeps the rows of tree for r's repository and snapshot.
func (e *Engine) writeRustFile(r *Repo, tree string, rows [][2]string) bool {
	return e.writeKept(rustKind, r, func(w *keptWriter) {
		w.str(tree)
		w.u32(uint32(len(rows)))
		for _, row := range rows {
			w.str(row[0])
			w.str(row[1])
		}
	})
}

// readRustFile returns the kept rows of tree for r's repository and snapshot (never nil on a
// hit, a tree with no row has an empty list), or nil when there is no whole file for them.
func (e *Engine) readRustFile(r *Repo, tree string) [][2]string {
	d := e.readKept(rustKind, r)
	if d == nil || d.str() != tree {
		return nil
	}
	n := int(d.u32())
	if d.err != nil || n > len(d.s) {
		return nil
	}
	rows := make([][2]string, 0, n)
	for range n {
		p := d.str()
		rows = append(rows, [2]string{p, d.str()})
	}
	if d.err != nil || len(d.s) != 0 {
		return nil
	}
	return rows
}

// WarmRust derives the Rust rows of the default branch head's tree of each repository in repos,
// so the first exported_api call on a head finds them (the lazy derive cost +110 ms on the first
// call on tokio, 2026-12-03). The tree is the one IndexHeads read (its files say at once whether
// there is a .rs file); a repository IndexHeads skipped (a lake of one repository resolves its
// head the plain way) gets Head and commitTree, then one count query for a tree with no Rust.
// It goes through rustAll, so a query that arrives first and this share one derive: whichever
// comes second waits for the first. A tree that is not a head, or whose Rust is not parsed yet,
// is left to the lazy path. A repository whose derive fails does not stop the loop: the error is
// kept, the next repository is warmed, and the errors come back joined (a context cancel still
// stops the loop). The rows are kept in warm/ (rustKind) and read back at the next start of the
// same snapshot. WarmHeads and the chain warm-up share this loop (WarmEach).
func (e *Engine) WarmRust(ctx context.Context, repos []*Repo) error {
	defer perf.Span(ctx, "rust.warm")()
	return WarmEach(ctx, repos, func(r *Repo) error {
		defer e.observe("rust", r.Row.DisplayName, time.Now())
		var tree string
		if hf := r.hf.Load(); hf != nil {
			if !hf.hasExt(filerole.RustExts) {
				return nil
			}
			tree = hf.tree
		} else {
			c, err := r.Head(ctx, "commit")
			if err != nil {
				return nil //nolint:nilerr // a read of the head says why
			}
			if tree, err = r.commitTree(ctx, c); err != nil {
				return nil //nolint:nilerr // a read of the tree says why
			}
		}
		// The kept rows of this tree, snapshot and format stand in for the derive; a query that
		// already derived them keeps its own.
		if _, ok := r.rustFull.Get(tree); !ok {
			t0 := time.Now()
			if rows := e.readRustFile(r, tree); rows != nil {
				r.rustFull.Add(tree, rows)
				e.rustFiles.Add(1)
				e.observe("rust_kept", r.Row.DisplayName, t0)
				return nil
			}
		}
		// The time waiting for the repository's lock, reading tree_files and parse_status, and
		// deriving, as steps of their own: a slow 'rust' line says which of the three it was.
		var tm rustTimes
		rows, ready, err := r.rustAll(ctx, tree, &tm)
		e.observeDur("rust_lock_wait", r.Row.DisplayName, tm.wait)
		e.observeDur("rust_count", r.Row.DisplayName, tm.count)
		e.observeDur("rust_derive", r.Row.DisplayName, tm.derive)
		if err != nil {
			return fmt.Errorf("%s: %w", r.Row.DisplayName, err)
		}
		if ready {
			t0 := time.Now()
			if e.writeRustFile(r, tree, rows) {
				e.observe("rust_save", r.Row.DisplayName, t0)
			}
		}
		return nil
	})
}

// rustTimes are the parts of one WarmRust step: the wait for the repository's Rust lock, the
// count reads of the tree (tree_files and parse_status), and the derive itself.
type rustTimes struct{ wait, count, derive time.Duration }

// rustKeySep joins a path and an item in a key; a path holds no unit separator.
const rustKeySep = "\x1f"

// rustSets are the derived rows of one tree as the lists of an IN, one per kind of row,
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
