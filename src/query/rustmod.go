package query

// ExtOf is the SQL of the extension of a path column, so a match stays in one language.
func ExtOf(col string) string { return `regexp_extract(` + col + `, '\.[^./]*$')` }

// Rust names a module by a path, crate::a::b, whose first segment is crate or the crate's
// own name (tokio::task::coop). The module is the directory src/a/b of the crate, or its
// file src/a/b.rs: ModKey is that name for a file, so both are tokio/src/task/coop.
// SrcRoot is the crate's src directory of a path under one, '' elsewhere.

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
      WHEN 'super' THEN ` + ModAt(`regexp_replace(`+ModKey(file)+`, '/?[^/]*$', '')`, up) + `
      ELSE ` + ModKey(file) + ` || '/' || replace(` + up + `, '::', '/') END)`
}

// ImportRow is the SQL condition that the imports row i is an import or a pub use, not the
// record of an out-of-line mod x; (kind mod or pub_mod).
const ImportRow = `(i.kind IS NULL OR i.kind = 'pub_use')`

// RustReexportsSQL is the CTEs (it starts with WITH RECURSIVE, for overFiles and the search) over the tree t (path, oid) that add hid and rex, the cross-file module tree of the Rust
// files of t. mod x; in a file is the module x of it: the file a.rs or a/mod.rs, key
// ModKey/x. hid is the keys (mk) of the modules a private mod x; hides, and every module
// below one, even by a pub mod. rex is the items that a plain pub use re-exports from a
// module (mk): the item (name), or * for a glob, read by the path it is written with, so
// other::imp::Foo does not name this imp. A pub use in a hidden module is not counted.
var RustReexportsSQL = `WITH RECURSIVE mods AS (
  SELECT ` + ModKey("t.path") + ` AS pk, i.name, i.kind
  FROM t JOIN imports i ON i.blob_oid = t.oid
  WHERE i.kind IN ('mod', 'pub_mod') AND ` + ExtOf("t.path") + ` = '.rs'
), hid(mk) AS (
  SELECT pk || '/' || name FROM mods WHERE kind = 'mod'
  UNION
  SELECT m.pk || '/' || m.name FROM mods m JOIN hid h ON h.mk = m.pk
), uses AS (
  SELECT t.path, CASE WHEN i.name = '*' THEN i.path ELSE regexp_replace(i.path, '::[^:]*$', '') END AS up,
    CASE WHEN i.name = '*' THEN '*' ELSE regexp_extract(i.path, '[^:]*$') END AS item
  FROM t JOIN imports i ON i.blob_oid = t.oid
  WHERE i.kind = 'pub_use' AND ` + ExtOf("t.path") + ` = '.rs' AND (i.name = '*' OR i.path LIKE '%::%')
    AND ` + ModKey("t.path") + ` NOT IN (SELECT mk FROM hid)
), rex AS (
  SELECT ` + RustUseMod("path", "up") + ` AS mk, item FROM uses
)`

// ExportedSQL is the SQL condition that the symbol s of the file at f is exported: the
// parser's exported, and for a Rust file not hidden by a private out-of-line module (hid),
// or else re-exported by a pub use of another file (rex): the type itself, or the type a
// member is of. Read with RustReexportsSQL. Search ranking (SearchSymbols, the search index)
// and exported_api read it, so they agree. The extension test comes first so that a file
// that is not Rust pays for no module lookup.
func ExportedSQL() string {
	return `(s.exported AND (` + ExtOf("f.path") + ` <> '.rs' OR ` + ModKey("f.path") + ` NOT IN (SELECT mk FROM hid)
    OR EXISTS (SELECT 1 FROM rex WHERE rex.mk = ` + ModKey("f.path") + ` AND (rex.item = '*' OR rex.item = ltrim(coalesce(s.container, s.name), '*')))))`
}
