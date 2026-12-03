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

// DirOf is the SQL of the directory of a path column: ” at the root.
func DirOf(col string) string { return `regexp_replace(` + col + `, '/?[^/]*$', '')` }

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

// ModTarget is the SQL of the module key that the out-of-line module row i (kind mod or
// pub_mod) of the file at path col is the file of. Its path is self::a::x, the module x
// below the key of the file (below the inline module a, when there is one), or the value of
// a #[path = "f.rs"] attribute, read from the directory of the declaring file.
func ModTarget(i, col string) string {
	rel := `replace(regexp_replace(` + i + `.path, '^self::', ''), '::', '/')`
	return `(CASE WHEN starts_with(` + i + `.path, 'self::') THEN ` + PathBase(col) + ` || '/' || ` + rel + ` ELSE ` + ModKey(PathFile(i, col)) + ` END)`
}

// PathFile is the SQL of the file that a #[path] value (i.path) names, from the directory of
// the declaring file at path col, with ./ and up to 8 levels of ../ folded.
func PathFile(i, col string) string {
	x := DirOf(col) + ` || '/' || ` + i + `.path`
	for n := 0; n < 4; n++ {
		x = `regexp_replace(` + x + `, '(^|/)\./', '\1', 'g')`
	}
	for n := 0; n < 8; n++ {
		x = `regexp_replace(` + x + `, '[^/.][^/]*/\.\./', '', 'g')`
	}
	return x
}

// PathBase is the SQL of the key that the children (mod x;) of the file at path col are
// below: the key of the file, but the directory of the file when it is mounted by a
// #[path] attribute (its key is in pk of pathkeys), as Rust reads them.
func PathBase(col string) string {
	return `(CASE WHEN ` + ModKey(col) + ` IN (SELECT k FROM pathkeys) THEN ` + DirOf(col) + ` ELSE ` + ModKey(col) + ` END)`
}

// RustReexportsSQL is the CTEs (it starts with WITH RECURSIVE, for overFiles and the search) over the tree t (path, oid) that add hid, rex, rty, mit and uim, the cross-file module tree of the Rust
// files of t. mod x; in a file, or in an inline module of it, or with #[path], is the module
// of the file it names (ModTarget). hid is the keys (mk) of the modules a private mod x;
// hides, and every module below one, even by a pub mod. rex is the items that a plain pub
// use re-exports from a module (mk): the item (name), or * for a glob, read by the path it is
// written with, so other::imp::Foo does not name this imp. A module is a file or an inline
// module (the file's key, then the module path). A pub use in a hidden module counts only
// for what that module itself exports, so a chain of pub use through hidden files holds.
// rty is each type of a crate (root) with its module (mk) and whether it is exported, for the members written
// elsewhere (an impl of a crate-private type is not exported); rsx reads it (the near rule of MemberRuleSQL).
var RustReexportsSQL = `WITH RECURSIVE rsf AS MATERIALIZED (
  SELECT path, oid FROM t WHERE ` + ExtOf("t.path") + ` = '.rs'
), pathkeys(k) AS (
  SELECT ` + ModKey(PathFile("i", "t.path")) + `
  FROM rsf t JOIN imports i ON i.blob_oid = t.oid
  WHERE i.kind IN ('mod', 'pub_mod') AND NOT starts_with(i.path, 'self::') AND ` + ExtOf("t.path") + ` = '.rs'
), mods AS MATERIALIZED (
  SELECT ` + ModKey("t.path") + ` AS pk, ` + ModTarget("i", "t.path") + ` AS mk, i.kind
  FROM rsf t JOIN imports i ON i.blob_oid = t.oid
  WHERE i.kind IN ('mod', 'pub_mod') AND ` + ExtOf("t.path") + ` = '.rs'
), hid(mk) AS (
  SELECT mk FROM mods WHERE kind = 'mod'
  UNION
  SELECT m.mk FROM mods m JOIN hid h ON h.mk = m.pk
), mit AS MATERIALIZED (
  SELECT DISTINCT mi.blob_oid, mi.name, mi.start_byte, mi.path
  FROM rsf JOIN imports mi ON mi.blob_oid = rsf.oid WHERE mi.kind = 'mod_item'
), uim AS MATERIALIZED (
  SELECT DISTINCT ui.blob_oid, ui.name, ui.kind, ui.path
  FROM rsf JOIN imports ui ON ui.blob_oid = rsf.oid WHERE ui.kind IS NULL OR ui.kind IN ('pub_use', 'impl_path')
), uses AS MATERIALIZED (
  SELECT t.path, CASE WHEN i.name = '*' THEN i.path ELSE regexp_replace(i.path, '::[^:]*$', '') END AS up,
    CASE WHEN i.name = '*' THEN '*' ELSE regexp_extract(i.path, '[^:]*$') END AS item,
    ` + ModKey("t.path") + ` IN (SELECT mk FROM hid) AS hidden
  FROM rsf t JOIN imports i ON i.blob_oid = t.oid
  WHERE i.kind = 'pub_use' AND ` + ExtOf("t.path") + ` = '.rs' AND (i.name = '*' OR i.path LIKE '%::%')
), rex(mk, item) AS (
  SELECT ` + RustUseMod("path", "up") + `, item FROM uses WHERE NOT hidden
  UNION
  SELECT ` + RustUseMod("u.path", "u.up") + `, CASE WHEN u.item = '*' THEN r.item ELSE u.item END
  FROM uses u JOIN rex r ON r.mk = ` + ModKey("u.path") + ` AND (r.item = '*' OR u.item = '*' OR r.item = u.item)
  WHERE u.hidden
), rty AS MATERIALIZED (
  SELECT ` + SrcRoot("f.path") + ` AS root, ` + ModKey("f.path") + ` AS mk, s.name, ` + exportedSQL("s", "f") + ` AS ex
  FROM rsf f JOIN symbols s ON s.blob_oid = f.oid
  WHERE ` + ExtOf("f.path") + ` = '.rs' AND s.container IS NULL AND s.kind IN ('type', 'struct', 'interface')
)`

// RustMembersSQL adds rsx to RustReexportsSQL, the exported flag of each Rust symbol of the files
// f (the member rule included), for a query that joins it (RsxJoin) over many symbols. It
// starts with a comma.
var RustMembersSQL = `, rsx AS MATERIALIZED (
  SELECT f.path, s.blob_oid, s.idx, (` + exportedSQL("s", "f") + ` AND ` + MemberRuleSQL("s", "f") + `) AS ok
  FROM f JOIN symbols s ON s.blob_oid = f.oid
  WHERE ` + ExtOf("f.path") + ` = '.rs'
)`

// exportedSQL is the SQL condition that the symbol s of the file f is exported: the
// parser's exported, and for a Rust file not hidden by a private out-of-line module (hid),
// or else re-exported by a pub use of another file (rex): the type itself, or the type a
// member is of; or the item of an inline module that a pub use of another file names (a
// mod_item row, by its bytes). Read with RustReexportsSQL (mit is its mod_item rows).
func exportedSQL(s, f string) string {
	item := `ltrim(coalesce(` + s + `.container, ` + s + `.name), '*')`
	viaUse := func(mk string) string {
		return `EXISTS (SELECT 1 FROM rex WHERE rex.mk = ` + mk + ` AND (rex.item = '*' OR rex.item = ` + item + `))`
	}
	return `((` + s + `.exported AND (` + ModKey(f+".path") + ` NOT IN (SELECT mk FROM hid) OR ` + viaUse(ModKey(f+".path")) + `))
    OR EXISTS (SELECT 1 FROM mit mi WHERE mi.blob_oid = ` + s + `.blob_oid AND mi.name = ` + item + `
      AND mi.start_byte BETWEEN ` + s + `.start_byte AND ` + s + `.end_byte
      AND ` + viaUse(ModKey(f+".path")+` || '/' || replace(mi.path, '::', '/')`) + `))`
}

// MemberRuleSQL is the SQL condition, in rsx, that a member of a Rust type written in another
// file than the type is exported only when that type is (a type not found in the crate leaves
// the member as it was). Read with rty and uim.
func MemberRuleSQL(s, f string) string {
	name := `ltrim(` + s + `.container, '*')`
	root := SrcRoot(f + ".path")
	// near is the condition that the crate type r is the one the impl names: the type of
	// that name in the impl's own module, the one a use brings in (use crate::a::S, or
	// use crate::a::S as T), or the one the impl's path names (impl Tr for crate::a::S).
	near := func(r string) string {
		return `(` + r + `.root = ` + root + ` AND ((` + r + `.name = ` + name + ` AND ` + r + `.mk = ` + ModKey(f+".path") + `) OR EXISTS (
      SELECT 1 FROM uim ui WHERE ui.blob_oid = ` + s + `.blob_oid AND ui.name = ` + name + `
        AND (((ui.kind IS NULL OR ui.kind = 'pub_use') AND ui.path LIKE '%::%'
          AND ` + r + `.name = regexp_replace(ui.path, '^.*::', '')
          AND ` + r + `.mk = ` + RustUseMod(f+".path", `regexp_replace(ui.path, '::[^:]*$', '')`) + `)
        OR (ui.kind = 'impl_path' AND ` + r + `.name = ` + name + ` AND ` + r + `.mk = ` + RustUseMod(f+".path", "ui.path") + `)))))`
	}
	return `(` + s + `.container IS NULL
    OR EXISTS (SELECT 1 FROM rty WHERE rty.ex AND ` + near("rty") + `)
    OR (NOT EXISTS (SELECT 1 FROM rty r2 WHERE ` + near("r2") + `)
      AND (NOT EXISTS (SELECT 1 FROM rty r3 WHERE r3.root = ` + root + ` AND r3.name = ` + name + `)
        OR EXISTS (SELECT 1 FROM rty r4 WHERE r4.root = ` + root + ` AND r4.name = ` + name + ` AND r4.ex))))`
}

// MemberExportedSQL is the SQL condition that the symbol s of the file f is exported, for
// the query that joins rsx (LEFT JOIN rsx ON rsx.path = f.path AND rsx.blob_oid = s.blob_oid
// AND rsx.idx = s.idx): the parser's exported for a file that is not Rust, rsx.ok for a Rust
// one. The Rust work is only in rsx, so a path with no Rust file costs nothing more.
func MemberExportedSQL(s, f string) string {
	return `(CASE WHEN ` + ExtOf(f+".path") + ` = '.rs' THEN coalesce(rsx.ok, false) ELSE ` + s + `.exported END)`
}

// RsxJoin is the join of rsx to the symbols s of the files f, for MemberExportedSQL.
const RsxJoin = ` LEFT JOIN rsx ON rsx.path = f.path AND rsx.blob_oid = s.blob_oid AND rsx.idx = s.idx`

// SearchExportedSQL is the SQL condition that the symbol s of the file f (a row of t) is
// exported, for a query over the matches only (the search): the parser's exported for a file
// that is not Rust, and for a Rust one the module-tree rule and the member rule, the same
// that rsx holds for exported_api, so the two agree on a Rust impl member. Read with
// RustReexportsSQL alone.
func SearchExportedSQL(s, f string) string {
	return `(CASE WHEN ` + ExtOf(f+".path") + ` = '.rs' THEN ` + exportedSQL(s, f) + ` AND ` + MemberRuleSQL(s, f) + ` ELSE ` + s + `.exported END)`
}
