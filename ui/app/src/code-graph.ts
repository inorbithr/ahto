// The Canvas lens's code graph (atlas/prd/0002-ahto-ui-code-browser.md, chunk 29), written for ahto on
// 2026-11-24. Pure, so test/code-graph.test.ts checks it on its own: the SQL the lens sends through RunQuery
// over the lake's parse tables (src/lake/parse.go: tree_files, symbols, calls, imports, blob_contents), the
// rules that resolve a call to the symbol it names, the board document, how edges roll up to the nodes on
// the board, and the layout (dagre, folders and files laid out inside their
// frames).
//
// Resolving calls. The lake says how each call was resolved; the graph follows only what it can name:
//   same_file    target_symbol_idx is a symbol in the same file.
//   none         a bare call (no qualifier) in the package: a function or type of that name in the same folder.
//   import       a call through an import of this module (go.mod's module path): a function or type of that
//                name in the imported folder.
//   local, predeclared and calls through values or methods need types to resolve; they are counted, not drawn.
import { Graph, layout } from "@dagrejs/dagre";
import { oneLine } from "./format.ts";

// ── Ids ──────────────────────────────────────────────────────────────────────

export type NodeKind = "package" | "file" | "symbol" | "note";

/** A folder (a Go package), a file, a symbol in a file (`Type.Method` for a method), a note. */
export const pkgId = (dir: string) => `p:${dir}`;
export const fileId = (path: string) => `f:${path}`;
export const symId = (path: string, qual: string) => `s:${path}#${qual}`;
export const qualOf = (name: string, container?: string | null) => (container ? `${container}.${name}` : name);

export type Ref =
  | { kind: "package"; dir: string }
  | { kind: "file"; path: string }
  | { kind: "symbol"; path: string; qual: string }
  | { kind: "note"; id: string };

export function refOf(id: string): Ref {
  if (id.startsWith("p:")) return { kind: "package", dir: id.slice(2) };
  if (id.startsWith("f:")) return { kind: "file", path: id.slice(2) };
  if (id.startsWith("s:")) {
    const at = id.indexOf("#");
    return { kind: "symbol", path: id.slice(2, at), qual: id.slice(at + 1) };
  }
  return { kind: "note", id };
}

export const dirOf = (path: string) => (path.includes("/") ? path.slice(0, path.lastIndexOf("/")) : "");
export const baseOf = (path: string) => path.slice(path.lastIndexOf("/") + 1);

/** The node one level up: a symbol's file, a file's folder. Folders and notes stand on the board itself. */
export function parentId(id: string): string | null {
  const r = refOf(id);
  return r.kind === "symbol" ? fileId(r.path) : r.kind === "file" ? pkgId(dirOf(r.path)) : null;
}

/** The folder a node's code is in. */
export function dirOfId(id: string): string | null {
  const r = refOf(id);
  return r.kind === "package" ? r.dir : r.kind === "note" ? null : dirOf(r.path);
}

// ── SQL ──────────────────────────────────────────────────────────────────────

/** A string as an SQL literal. */
export const lit = (s: string) => `'${s.replace(/'/g, "''")}'`;
const list = (xs: readonly string[]) => (xs.length ? xs.map(lit).join(", ") : "NULL");

/** The files at a commit, each with its folder. `once` keeps the list for a query that names it twice. */
const filesAt = (commit: string, once = false) =>
  `f AS ${once ? "MATERIALIZED " : ""}(SELECT tf.path, tf.oid, CASE WHEN strpos(tf.path, '/') > 0 THEN regexp_extract(tf.path, '^(.*)/[^/]*$', 1) ELSE '' END AS dir ` +
  `FROM commits c JOIN tree_files tf ON tf.tree_oid = c.tree_oid WHERE c.commit_oid = ${lit(commit)} AND tf.kind IN ('file', 'exec'))`;

/** The kinds a bare or imported name can call or convert to: never a method or a field. */
const NAMED = "('function', 'type', 'struct', 'interface', 'constant', 'variable')";
/** The kinds a call outside Go can name: the above, and a method through its type. */
const CALLABLE = "('function', 'type', 'struct', 'interface', 'constant', 'variable', 'method')";

// Languages. Go resolves through go.mod; the others resolve a call by name (below).
const C_EXT = ["c", "h", "cc", "cpp", "cxx", "hpp", "hh", "hxx", "m", "mm"];
const JS_EXT = ["js", "jsx", "ts", "tsx", "mjs", "cjs", "mts", "cts"];
const PY_EXT = ["py", "pyi"];
const HDR_EXT = ["h", "hh", "hpp", "hxx", "pyi"];
const extSql = (col: string) => `lower(regexp_extract(${col}, '\\.([^./]+)$', 1))`;

/** A language the running gateway parses, as GET /v1/base/info lists it (GetInfoResponse.parsed_languages):
 *  "C" with [".c", ".h"]. Older gateways leave the list out. */
export type ParsedLanguage = { name: string; parser?: string; extensions: readonly string[] };

/** The extensions ahto parses, for a gateway too old to list them: a copy of `extensions` in
 *  src/parse/languages.go. Any other file has no functions to show. */
const CODE_EXT = new Set([
  "go", "rs", "c", "h", "cc", "cpp", "cxx", "c++", "hh", "hpp", "hxx", "h++", "php", "js", "mjs", "cjs", "jsx", "ts", "mts", "cts", "tsx",
  "py", "pyi", "java", "sol", "cairo", "fc", "func", "nr", "circom", "tact", "move", "sw",
]);
const extOf = (path: string) => /\.([^./]+)$/.exec(path)?.[1]?.toLowerCase() ?? "";
/** The language of `path` among those the gateway lists, or undefined. */
const langOf = (path: string, langs: readonly ParsedLanguage[]) => {
  const ext = `.${extOf(path)}`;
  return langs.find((l) => l.extensions.some((e) => e.toLowerCase() === ext));
};
/** Whether the server parses `path`: by the gateway's own list when it gave one (a build without cgo lists
 *  Go only), else by the copy above. */
export const isCode = (path: string, langs?: readonly ParsedLanguage[]) =>
  langs?.length ? langOf(path, langs) !== undefined : CODE_EXT.has(extOf(path));

/** Why code files show no functions when the lake has no parse of them. A server that lists the files'
 *  languages parses them but has not reached this copy yet (a new repository, or a parse still queued
 *  behind another): say that, so it does not read as a language the server cannot parse. */
export function noParseText(paths: readonly string[], langs?: readonly ParsedLanguage[], board = false): string {
  const many = board;
  const names = langs?.length ? [...new Set(paths.flatMap((p) => langOf(p, langs)?.name ?? []))] : [];
  if (!names.length) return many ? "No file on the board is parsed on this server yet, so there are no functions or calls to show." : "Not parsed on this server, so no functions yet.";
  const list = names.length > 1 ? `${names.slice(0, -1).join(", ")} and ${names[names.length - 1]}` : names[0];
  return `This server parses ${list} but has not parsed ${many ? "these files" : "this file"} yet. ${many ? "Functions and calls" : "Its functions"} show once it does.`;
}

/** A file's language family: files of one family call each other (C with its headers, JS with TS). */
export function familyOf(path: string): string {
  const e = /\.([^./]+)$/.exec(path)?.[1]?.toLowerCase() ?? "";
  return C_EXT.includes(e) ? "c" : JS_EXT.includes(e) ? "js" : PY_EXT.includes(e) ? "py" : e;
}
const famSql = (col: string) =>
  `CASE WHEN ${extSql(col)} IN (${list(C_EXT)}) THEN 'c' WHEN ${extSql(col)} IN (${list(JS_EXT)}) THEN 'js' ` +
  `WHEN ${extSql(col)} IN (${list(PY_EXT)}) THEN 'py' ELSE ${extSql(col)} END`;
/** 1 for a file that declares what another defines: a C header, a .d.ts, a .pyi. */
const hdrSql = (col: string) => `CASE WHEN ${extSql(col)} IN (${list(HDR_EXT)}) OR ends_with(${col}, '.d.ts') THEN 1 ELSE 0 END`;
/** A file's name before its first dot. */
const stemSql = (col: string) => `regexp_extract(${col}, '([^/.]+)[^/]*$', 1)`;

/** The definitions outside Go that a call can name: per family, container and name, the one exported
 *  definition of the commit, the one outside a header when a header declares it too. A name defined twice
 *  names nothing. `names` is a query of the names wanted. */
const uniqueIn = (from: string, names: string) =>
  `SELECT fam, coalesce(container, '') AS ck, name, arg_min(path, hdr) AS path, arg_min(dir, hdr) AS dir, arg_min(kind, hdr) AS kind FROM ${from} ` +
  `WHERE fam <> 'go' AND exported AND kind IN ${CALLABLE} AND name IN (${names}) GROUP BY ALL HAVING count(*) FILTER (WHERE hdr = 0) = 1 OR count(*) = 1`;

/** Whether call `k` (with path and fam) names definition `u`, outside Go. The join puts fam and name first.
 *  - A bare name the file does not import: only in C and the languages without imports, for a top-level name.
 *  - A bare name the file imports: a top-level name whose file or folder the import path names.
 *  - `Type.method` or `Type::method`: a method of that type.
 *  - `module.name` through an import: a top-level name of the file that module is.
 *  - `module::name` in Rust, with or without a `use`: a top-level name of that module's file. */
const byName = (k: string, u: string) => {
  const q = `coalesce(${k}.qualifier, '')`;
  const last = `regexp_extract(${k}.qualifier, '([^.:\\\\]+)$', 1)`;
  const segs = `string_split_regex(${k}.import_path, '[./:\\\\]+')`;
  const base = `regexp_extract(${u}.dir, '([^/]+)$', 1)`;
  // The module a file is: its stem, or its folder for mod.rs, index.* and __init__.py.
  const module = `CASE WHEN ${stemSql(`${u}.path`)} IN ('mod', 'index', '__init__') THEN ${base} ELSE ${stemSql(`${u}.path`)} END`;
  const local =
    `(starts_with(${k}.import_path, '.') OR regexp_matches(${k}.import_path, '^(crate|super|self)(::|$)') ` +
    `OR list_contains(${segs}, ${stemSql(`${u}.path`)}) OR list_contains(${segs}, ${base}))`;
  return (
    `${u}.path <> ${k}.path AND (` +
    `(${q} = '' AND ${u}.ck = '' AND ${k}.resolution = 'none' AND ${k}.fam NOT IN ('js', 'py', 'rs')) OR ` +
    `(${q} = '' AND ${u}.ck = '' AND ${k}.resolution = 'import' AND ${local}) OR ` +
    `(${q} <> '' AND ${u}.ck = ${last} AND (${k}.resolution = 'none' OR ${local})) OR ` +
    `(${q} <> '' AND ${u}.ck = '' AND ${k}.resolution = 'import' AND ${module} = ${last} AND ${local}) OR ` +
    `(${q} <> '' AND ${u}.ck = '' AND ${k}.resolution = 'none' AND ${k}.fam = 'rs' AND ${module} = ${last}))`
  );
};

/** The folder an import names inside the module, or NULL when it is outside it. */
const importDir = (col: string, mod: string) =>
  mod
    ? `CASE WHEN ${col} = ${lit(mod)} THEN '' WHEN starts_with(${col}, ${lit(mod + "/")}) THEN substr(${col}, ${mod.length + 2}) END`
    : "NULL";

/** go.mod at the root, for the module path. */
export const moduleSql = (commit: string) =>
  `WITH ${filesAt(commit)} SELECT b.text FROM f JOIN blob_contents b ON b.blob_oid = f.oid WHERE f.path = 'go.mod' LIMIT 1`;

/** The module path go.mod declares, "" when there is none. */
export function moduleOf(gomod: string): string {
  const m = /^\s*module\s+("?)([^\s"]+)\1/m.exec(gomod);
  return m ? m[2] : "";
}

export const SYMBOL_COLUMNS = ["path", "kind", "name", "container", "start_line", "end_line", "exported", "signature", "doc"] as const;

/** Every symbol of these files, in file order. */
export const symbolsSql = (commit: string, paths: readonly string[]) =>
  `WITH ${filesAt(commit)} SELECT f.path, s.kind, s.name, s.container, s.start_line, s.end_line, s.exported, s.signature, s.doc ` +
  `FROM f JOIN symbols s ON s.blob_oid = f.oid WHERE f.path IN (${list(paths)}) ORDER BY f.path, s.idx`;

/** The callers and the count per pair, for a query whose calls `t` are resolved and whose symbols `sy` are
 *  read. Files with the same content share a blob, so a symbol is matched by its path. */
const countEdges = (fresh: readonly string[]) =>
  `SELECT t.path AS fp, cs.container AS fc, cs.name AS fn, t.tp, t.tc, t.tn, count(*) AS n ` +
  `FROM t LEFT JOIN sy cs ON cs.path = t.path AND cs.idx = t.caller_idx WHERE t.dir IN (${list(fresh)}) OR t.td IN (${list(fresh)}) GROUP BY ALL`;

/** The calls between code in the folders `all`, resolved to the symbols they name, counted per pair. Only
 *  pairs with an end in `fresh` (the folders new to the board) are counted, so a board that grows asks only
 *  for what it lacks. The caller is NULL for a call outside any function (a package variable's value).
 *  Go resolves by folder and go.mod, every language within a file; namedEdgesSql has the rest. Symbols and
 *  calls are the lake's largest tables, so each is read once and the reads are kept. */
export function edgesSql(commit: string, mod: string, all: readonly string[], fresh: readonly string[] = all): string {
  const go = `${extSql("f.path")} = 'go'`;
  return (
    `WITH ${filesAt(commit, true)}, ` +
    `k AS MATERIALIZED (SELECT f.path, f.dir, k.caller_idx, k.callee, k.qualifier, k.import_path, k.resolution, k.target_symbol_idx FROM f JOIN calls k ON k.blob_oid = f.oid ` +
    `WHERE f.dir IN (${list(all)}) AND k.callee <> '' AND (k.resolution = 'same_file' OR (${go} AND k.resolution IN ('none', 'import')))), ` +
    `sy AS MATERIALIZED (SELECT f.path, f.dir, ${go} AS go, s.idx, s.name, s.container, s.kind FROM f JOIN symbols s ON s.blob_oid = f.oid WHERE f.dir IN (${list(all)})), ` +
    `d AS (SELECT path, dir, name, container FROM sy WHERE go AND container IS NULL AND kind IN ${NAMED}), ` +
    `t AS (` +
    `SELECT k.path, k.dir, k.caller_idx, k.path AS tp, k.dir AS td, s.container AS tc, s.name AS tn FROM k JOIN sy s ON s.path = k.path AND s.idx = k.target_symbol_idx WHERE k.resolution = 'same_file' ` +
    `UNION ALL SELECT k.path, k.dir, k.caller_idx, d.path, d.dir, d.container, d.name FROM k JOIN d ON d.dir = k.dir AND d.name = k.callee WHERE k.resolution = 'none' AND coalesce(k.qualifier, '') = '' ` +
    `UNION ALL SELECT k.path, k.dir, k.caller_idx, d.path, d.dir, d.container, d.name FROM k JOIN d ON d.dir = ${importDir("k.import_path", mod)} AND d.name = k.callee WHERE k.resolution = 'import') ` +
    countEdges(fresh)
  );
}

/** The kinds of file (by extension) in some folders, so a board without other languages skips namedEdgesSql. */
export const extensionsSql = (commit: string, dirs: readonly string[]) =>
  `WITH ${filesAt(commit)} SELECT DISTINCT ${extSql("f.path")} AS ext FROM f WHERE f.dir IN (${list(dirs)})`;

/** The language families namedEdgesSql is asked for: those the server parses, without Go. */
export const namedFamilies = (exts: readonly string[], langs?: readonly ParsedLanguage[]): string[] =>
  [...new Set(exts.filter((e) => e && isCode(`x.${e}`, langs)).map((e) => familyOf(`x.${e}`)))].filter((f) => f !== "go").sort();

/** The calls from one file to another outside Go, resolved by name (byName), with edgesSql's columns and
 *  its meaning of `all` and `fresh`. `fams` are the language families read. A name must be unique in the
 *  whole commit, so this reads the definitions of every folder, and is a request of its own. */
export function namedEdgesSql(commit: string, fams: readonly string[], all: readonly string[], fresh: readonly string[] = all): string {
  return (
    `WITH ${filesAt(commit, true)}, ` +
    `g AS MATERIALIZED (SELECT * FROM (SELECT f.*, ${famSql("f.path")} AS fam, ${hdrSql("f.path")} AS hdr FROM f) c WHERE fam IN (${list(fams)})), ` +
    `k AS MATERIALIZED (SELECT g.path, g.dir, g.fam, k.caller_idx, k.callee, k.qualifier, k.import_path, k.resolution FROM g JOIN calls k ON k.blob_oid = g.oid ` +
    `WHERE g.dir IN (${list(all)}) AND k.resolution IN ('none', 'import') AND k.callee <> ''), ` +
    `sy AS MATERIALIZED (SELECT g.path, g.dir, g.fam, g.hdr, s.idx, s.name, s.container, s.kind, s.exported FROM g JOIN symbols s ON s.blob_oid = g.oid ` +
    `WHERE g.dir IN (${list(all)}) OR (s.exported AND s.kind IN ${CALLABLE} AND s.name IN (SELECT callee FROM k))), ` +
    `u AS (${uniqueIn("sy", "SELECT callee FROM k")}), ` +
    `t AS (SELECT k.path, k.dir, k.caller_idx, u.path AS tp, u.dir AS td, nullif(u.ck, '') AS tc, u.name AS tn FROM k JOIN u ON u.fam = k.fam AND u.name = k.callee ` +
    `WHERE u.dir IN (${list(all)}) AND ${byName("k", "u")}) ` +
    countEdges(fresh)
  );
}

/** The folders of this module that files in these folders import. */
export const importsSql = (commit: string, mod: string, dirs: readonly string[]) =>
  `WITH ${filesAt(commit)}, i AS (SELECT f.path, ${importDir("i.path", mod)} AS target FROM f JOIN imports i ON i.blob_oid = f.oid WHERE f.dir IN (${list(dirs)})) ` +
  `SELECT DISTINCT path, target FROM i WHERE target IS NOT NULL AND target <> regexp_extract(path, '^(.*)/[^/]*$', 1) ORDER BY path, target`;

/** The files of the whole commit that import this folder. */
export const importersSql = (commit: string, mod: string, dir: string) =>
  `WITH ${filesAt(commit)} SELECT DISTINCT f.path FROM f JOIN imports i ON i.blob_oid = f.oid WHERE i.path = ${lit(mod && dir ? `${mod}/${dir}` : mod)} ORDER BY f.path LIMIT 500`;

/** The symbol `qual` of `path` in a query that has read its symbols as `sy`: its index. */
const meOf = (path: string, qual: string) => {
  const dot = qual.indexOf(".");
  const [container, name] = dot < 0 ? ["", qual] : [qual.slice(0, dot), qual.slice(dot + 1)];
  return {
    name,
    container,
    cte: `me AS (SELECT idx FROM sy WHERE path = ${lit(path)} AND name = ${lit(name)} AND coalesce(container, '') = ${lit(container)} ORDER BY idx LIMIT 1)`,
  };
};

/** The files a question about one symbol can need, picked before the large tables are read: a filter on
 *  names alone would go through the calls and symbols of every file of the commit. */
const pick = (name: string, where: string) => `${name} AS MATERIALIZED (SELECT f.* FROM f WHERE ${where})`;

/** The calls of the picked files `from` where `where` holds, read once. */
const callsIn = (from: string, where: string) =>
  `c AS MATERIALIZED (SELECT f.path, f.dir, ${famSql("f.path")} AS fam, k.caller_idx, k.callee, k.qualifier, k.import_path, k.resolution, k.target_symbol_idx, k.start_line ` +
  `FROM ${from} f JOIN calls k ON k.blob_oid = f.oid WHERE ${where})`;

/** The symbols of the picked files `from` where `where` holds, with what uniqueIn needs, read once. */
const symsIn = (from: string, where: string) =>
  `sy AS MATERIALIZED (SELECT f.path, f.dir, ${famSql("f.path")} AS fam, ${hdrSql("f.path")} AS hdr, s.idx, s.name, s.container, s.kind, s.exported ` +
  `FROM ${from} f JOIN symbols s ON s.blob_oid = f.oid WHERE ${where})`;

/** Who calls the symbol, across the whole commit: per calling symbol (NULL outside any function), how many
 *  times and the first line. In Go a method is found only through calls in its own file the lake resolved;
 *  in the other languages a call names the symbol by the rules of byName, when it is the one definition. */
export function callersSql(commit: string, mod: string, path: string, qual: string): string {
  const me = meOf(path, qual);
  const dir = dirOf(path);
  const fam = familyOf(path);
  const go = fam === "go";
  const pkg = lit(dir ? `${mod}/${dir}` : mod);
  const same = `f.path = ${lit(path)} AND k.resolution = 'same_file'`;
  const near = `f.dir = ${lit(dir)} AND f.path <> ${lit(path)} AND k.resolution = 'none' AND coalesce(k.qualifier, '') = ''`;
  const imported = `k.resolution = 'import' AND k.import_path = ${pkg}`;
  // The files such a call can be in: the languages other than Go name each other within their family.
  const own = `f.path = ${lit(path)}`;
  const importers = mod ? ` OR f.path IN (SELECT f.path FROM f JOIN imports i ON i.blob_oid = f.oid WHERE i.path = ${pkg})` : "";
  const files = !go ? `${famSql("f.path")} = ${lit(fam)}` : me.container ? own : `f.dir = ${lit(dir)}${importers}`;
  // The calls that can name it from another file, by the callee's name alone.
  const others = !go ? "k.resolution IN ('none', 'import')" : me.container ? "" : mod ? `((${near}) OR (${imported}))` : near;
  const where = others ? `(${same}) OR (k.callee = ${lit(me.name)} AND ${others})` : same;
  const mine = `${own} OR f.path IN (SELECT path FROM c)`;
  const syms = go
    ? `${pick("sw", mine)}, ${symsIn("sw", "true")}`
    : symsIn("w", `${mine} OR (s.exported AND s.kind IN ${CALLABLE} AND s.name = ${lit(me.name)})`);
  const hits = [`SELECT c.* FROM c JOIN me ON c.target_symbol_idx = me.idx WHERE c.resolution = 'same_file'`];
  if (go && others) hits.push(`SELECT c.* FROM c WHERE c.resolution <> 'same_file'`);
  if (!go)
    hits.push(
      `SELECT c.* FROM c JOIN u ON u.fam = c.fam AND u.name = c.callee WHERE c.resolution <> 'same_file' AND u.path = ${lit(path)} AND u.ck = ${lit(me.container)} AND ${byName("c", "u")}`,
    );
  return (
    `WITH ${filesAt(commit, true)}, ${pick("w", files)}, ${callsIn("w", where)}, ${syms}, ${me.cte}, ` +
    (go ? "" : `u AS (${uniqueIn("sy", lit(me.name))}), `) +
    `k AS (${hits.join(" UNION ALL ")}) ` +
    `SELECT k.path, cs.kind, cs.container, cs.name, min(k.start_line) AS line, count(*) AS n FROM k ` +
    `LEFT JOIN sy cs ON cs.path = k.path AND cs.idx = k.caller_idx GROUP BY ALL ORDER BY n DESC, k.path LIMIT 300`
  );
}

/** What the symbol calls: each callee as the lake has it, with the symbol it resolves to when the rules
 *  above name one (tp is NULL otherwise), how many times and the first line. */
export function calleesSql(commit: string, mod: string, path: string, qual: string): string {
  const me = meOf(path, qual);
  const fam = familyOf(path);
  const go = fam === "go";
  const own = `f.path = ${lit(path)}`;
  // The files a callee can be in: in Go this folder and those the calls import, else the language's family.
  const files = go
    ? `f.dir = ${lit(dirOf(path))} OR f.dir IN (SELECT ${importDir("import_path", mod)} FROM c WHERE resolution = 'import')`
    : `${famSql("f.path")} = ${lit(fam)}`;
  // The definitions a call can name: Go's named kinds at the top level, the other languages' by uniqueIn.
  const defs = go ? `s.container IS NULL AND s.kind IN ${NAMED} AND ${extSql("f.path")} = 'go'` : `s.exported AND s.kind IN ${CALLABLE}`;
  return (
    `WITH ${filesAt(commit, true)}, ${pick("o", own)}, ${callsIn("o", "k.callee <> ''")}, ${pick("w", files)}, ` +
    `${symsIn("w", `${own} OR (${defs} AND s.name IN (SELECT callee FROM c))`)}, ${me.cte}, ` +
    `k AS (SELECT c.* FROM c JOIN me ON c.caller_idx = me.idx), ` +
    `d AS (SELECT path, dir, kind, name FROM sy WHERE fam = 'go' AND container IS NULL AND kind IN ${NAMED}), ` +
    `u AS (${uniqueIn("sy", "SELECT callee FROM k")}) ` +
    `SELECT k.callee, k.qualifier, k.import_path, k.resolution, ` +
    `CASE WHEN sf.name IS NOT NULL THEN ${lit(path)} ELSE coalesce(nd.path, im.path, un.path) END AS tp, ` +
    `CASE WHEN sf.name IS NOT NULL THEN sf.container WHEN un.name IS NOT NULL THEN nullif(un.ck, '') END AS tc, ` +
    `coalesce(sf.name, nd.name, im.name, un.name) AS tn, coalesce(sf.kind, nd.kind, im.kind, un.kind) AS tk, ` +
    `count(*) AS n, min(k.start_line) AS line FROM k ` +
    `LEFT JOIN sy sf ON k.resolution = 'same_file' AND sf.path = k.path AND sf.idx = k.target_symbol_idx ` +
    `LEFT JOIN d nd ON k.fam = 'go' AND k.resolution = 'none' AND coalesce(k.qualifier, '') = '' AND nd.dir = k.dir AND nd.name = k.callee ` +
    `LEFT JOIN d im ON k.fam = 'go' AND k.resolution = 'import' AND im.dir = ${importDir("k.import_path", mod)} AND im.name = k.callee ` +
    `LEFT JOIN u un ON un.fam = k.fam AND un.name = k.callee AND k.fam <> 'go' AND k.resolution IN ('none', 'import') AND ${byName("k", "un")} ` +
    `GROUP BY ALL ORDER BY tp NULLS LAST, n DESC LIMIT 300`
  );
}

/** Whether the lake parsed each file: a status per path, or NULL for a file no parser has seen. */
export const parsedSql = (commit: string, paths: readonly string[]) =>
  `WITH ${filesAt(commit)} SELECT f.path, any_value(p.status) AS status FROM f LEFT JOIN parse_status p ON p.blob_oid = f.oid WHERE f.path IN (${list(paths)}) GROUP BY f.path`;

/** parsedSql's rows: path to its status, or null when it was never parsed. */
export const parsedFrom = (rows: readonly (readonly unknown[])[]): Map<string, string | null> =>
  new Map(rows.map((r) => [String(r[0] ?? ""), r[1] == null ? null : String(r[1])]));

// ── Rows ─────────────────────────────────────────────────────────────────────

type Row = readonly unknown[];
const str = (v: unknown) => (typeof v === "string" ? v : v == null ? "" : String(v));
const int = (v: unknown) => (typeof v === "number" ? v : typeof v === "string" && v ? Number(v) : 0);

export type Sym = {
  path: string;
  kind: string;
  name: string;
  container: string;
  qual: string;
  line: number;
  end: number;
  exported: boolean;
  signature: string;
  doc: string;
};

export const symbolsFrom = (rows: readonly Row[]): Sym[] =>
  rows.map((r) => ({
    path: str(r[0]),
    kind: str(r[1]),
    name: str(r[2]),
    container: str(r[3]),
    qual: qualOf(str(r[2]), str(r[3])),
    line: int(r[4]),
    end: int(r[5]),
    exported: r[6] === true,
    signature: str(r[7]),
    doc: str(r[8]),
  }));

export type EdgeKind = "calls" | "imports";
/** An edge between two nodes of the graph, with how many calls or imports it stands for. */
export type GraphEdge = { from: string; to: string; kind: EdgeKind; n: number };

/** edgesSql's rows: symbol to symbol, or file to symbol for a call outside any function. */
export const callEdgesFrom = (rows: readonly Row[]): GraphEdge[] =>
  rows.map((r) => ({
    from: r[2] ? symId(str(r[0]), qualOf(str(r[2]), str(r[1]))) : fileId(str(r[0])),
    to: symId(str(r[3]), qualOf(str(r[5]), str(r[4]))),
    kind: "calls",
    n: int(r[6]) || 1,
  }));

/** importsSql's rows: a file to the folder it imports. */
export const importEdgesFrom = (rows: readonly Row[]): GraphEdge[] =>
  rows.map((r) => ({ from: fileId(str(r[0])), to: pkgId(str(r[1])), kind: "imports", n: 1 }));

export type Caller = { path: string; kind: string; qual: string; line: number; n: number };
export const callersFrom = (rows: readonly Row[]): Caller[] =>
  rows.map((r) => ({ path: str(r[0]), kind: str(r[1]), qual: r[3] ? qualOf(str(r[3]), str(r[2])) : "", line: int(r[4]), n: int(r[5]) }));

export type Callee = {
  callee: string;
  qualifier: string;
  importPath: string;
  resolution: string;
  /** The symbol it resolves to, when it does. */
  to: { path: string; qual: string; kind: string } | null;
  n: number;
  line: number;
};
export const calleesFrom = (rows: readonly Row[]): Callee[] =>
  rows.map((r) => ({
    callee: str(r[0]),
    qualifier: str(r[1]),
    importPath: str(r[2]),
    resolution: str(r[3]),
    to: r[4] ? { path: str(r[4]), qual: qualOf(str(r[6]), str(r[5])), kind: str(r[7]) } : null,
    n: int(r[8]) || 1,
    line: int(r[9]),
  }));

// ── The board ────────────────────────────────────────────────────────────────

/** One thing on the board. x and y are kept only once it was moved by hand (pinned), relative to the frame it
 *  sits in; everything else is laid out. A folder or file with its children on the board is a frame; folded, it
 *  hides them and their edges come to it. */
export type BoardItem = {
  id: string;
  x?: number;
  y?: number;
  pinned?: boolean;
  folded?: boolean;
  /** A note's text. */
  text?: string;
  /** A symbol's kind and line, so it draws before its file's symbols are read. */
  sk?: string;
  line?: number;
};

/** The board, in the shape of the Canvas documents (`iohr.canvas` version 3: items, links, threads).
 *  Its code items (p:, f:, s: ids) are this lens's own until the document schema takes them. */
export type Board = {
  schema: "iohr.canvas";
  version: 3;
  canvas_id: string;
  repo: string;
  direction: "LR" | "TB";
  items: BoardItem[];
  links: [];
  threads: [];
};

export const newBoard = (repo: string, id = `cnv_${Date.now().toString(36)}`): Board => ({
  schema: "iohr.canvas",
  version: 3,
  canvas_id: id,
  repo,
  direction: "LR",
  items: [],
  links: [],
  threads: [],
});

/** A stored board, or the first board's notes and pins (`ahto.canvas.<repo>`, a list of note, file and folder
 *  cards) carried over; anything unreadable is a new board. */
export function readBoard(repo: string, raw: string | null, old: string | null): Board {
  try {
    const b = boardFrom(raw ? JSON.parse(raw) : null, repo);
    if (b) return b;
  } catch {
    /* a new board */
  }
  const b = newBoard(repo);
  try {
    const items: unknown = old ? JSON.parse(old) : [];
    if (Array.isArray(items))
      for (const i of items as { id?: string; kind?: string; text?: string }[]) {
        if (i.kind === "note") b.items.push({ id: `n:${i.id ?? b.items.length}`, text: i.text ?? "" });
        else if (i.kind === "file" && i.text) b.items.push({ id: fileId(i.text) });
        else if (i.kind === "folder") b.items.push({ id: pkgId(i.text ?? "") });
      }
  } catch {
    /* nothing to carry */
  }
  return b;
}

/** A board from a value read back (localStorage, a history entry), or null when it is not one. */
export function boardFrom(v: unknown, repo: string): Board | null {
  const b = v as Partial<Board> | null;
  if (!b || typeof b !== "object" || b.schema !== "iohr.canvas" || !Array.isArray(b.items)) return null;
  return {
    ...newBoard(repo, typeof b.canvas_id === "string" ? b.canvas_id : undefined),
    direction: b.direction === "TB" ? "TB" : "LR",
    items: b.items.filter((i) => i && typeof i.id === "string"),
  };
}

// ── History ──────────────────────────────────────────────────────────────────

/** Where the board was looked at from: React Flow's viewport. */
export type View = { x: number; y: number; zoom: number };

/** What one browser history entry of the Canvas lens holds (history.state.canvas). Each change made by hand
 *  pushes an entry, so the browser's Back and Forward (the mouse's side buttons, ⌘[ and ⌘], a swipe) step
 *  through the board's changes; the entry it lands on gives the board back as it was. `n` counts entries in
 *  this tab; `back` says the entry before this one is the canvas too; `label` names the change that made it. */
export type CanvasStep = { repo: string; path: string; board: Board; sel: string | null; n: number; back: boolean; label?: string; view?: View };

const finite = (x: unknown): x is number => typeof x === "number" && Number.isFinite(x);

/** The canvas step in a history entry's state for this repository, or null when the entry holds none. */
export function stepOf(state: unknown, repo: string): CanvasStep | null {
  const s = state && typeof state === "object" ? (state as { canvas?: Partial<CanvasStep> }).canvas : null;
  if (!s || typeof s !== "object" || s.repo !== repo || typeof s.path !== "string" || !finite(s.n)) return null;
  const board = boardFrom(s.board, repo);
  if (!board) return null;
  const v = s.view;
  return {
    repo,
    path: s.path,
    board,
    sel: typeof s.sel === "string" ? s.sel : null,
    n: s.n,
    back: s.back === true,
    label: typeof s.label === "string" ? s.label : undefined,
    view: v && finite(v.x) && finite(v.y) && finite(v.zoom) && v.zoom > 0 ? { x: v.x, y: v.y, zoom: v.zoom } : undefined,
  };
}

/** Lines `from` to `to` of a text (1-based, both kept), at most `max` of them: the text, the first and last
 *  line it holds, and whether lines were cut from the end. A range past the text is clamped to it. */
export function sliceLines(text: string, from: number, to: number, max: number): { text: string; from: number; to: number; cut: boolean } {
  const all = text.replace(/\r\n?/g, "\n").replace(/\n$/, "").split("\n");
  const a = Math.min(Math.max(1, Math.floor(from) || 1), all.length);
  const want = Math.min(Math.max(a, Math.floor(to) || a), all.length);
  const b = Math.min(want, a + Math.max(1, max) - 1);
  return { text: all.slice(a - 1, b).join("\n"), from: a, to: b, cut: b < want };
}

/** Adds what is not on the board yet. */
export function addItems(b: Board, items: readonly BoardItem[]): Board {
  const have = new Set(b.items.map((i) => i.id));
  const add = items.filter((i) => !have.has(i.id) && (have.add(i.id), true));
  return add.length ? { ...b, items: [...b.items, ...add] } : b;
}

/** Removes the nodes and everything inside them. */
export function removeItems(b: Board, ids: readonly string[]): Board {
  const gone = new Set(ids);
  const inside = (id: string): boolean => {
    for (let p = parentId(id); p; p = parentId(p)) if (gone.has(p)) return true;
    return false;
  };
  return { ...b, items: b.items.filter((i) => !gone.has(i.id) && !inside(i.id)) };
}

/** The board with one item changed; the same board when nothing would change, so a no-op is no step. */
export function patchItem(b: Board, id: string, patch: Partial<BoardItem>): Board {
  const it = b.items.find((i) => i.id === id);
  if (!it || (Object.keys(patch) as (keyof BoardItem)[]).every((k) => it[k] === patch[k])) return b;
  return { ...b, items: b.items.map((i) => (i === it ? { ...i, ...patch } : i)) };
}

/** The nodes to draw: what is on the board and not inside a folded frame. A node's frame is its nearest
 *  ancestor on the board, so a symbol sits straight in its folder's frame when its file is not there. */
export function visibleOf(b: Board): { items: BoardItem[]; frameOf: Map<string, string>; frames: Set<string> } {
  const on = new Map(b.items.map((i) => [i.id, i]));
  const frameOf = new Map<string, string>();
  const hidden = (id: string) => {
    for (let p = parentId(id); p; p = parentId(p)) if (on.get(p)?.folded) return true;
    return false;
  };
  const items = b.items.filter((i) => !hidden(i.id));
  for (const i of items)
    for (let p = parentId(i.id); p; p = parentId(p))
      if (on.has(p)) {
        frameOf.set(i.id, p);
        break;
      }
  return { items, frameOf, frames: new Set(frameOf.values()) };
}

/** Edges between the drawn nodes: each end goes up to the nearest node on the board (a call between two
 *  functions of files that are only on the board as files is a call between those files), the ones that end
 *  where they start are dropped and the rest counted together. */
export function rollUp(edges: readonly GraphEdge[], drawn: ReadonlySet<string>): GraphEdge[] {
  const up = (id: string) => {
    for (let p: string | null = id; p; p = parentId(p)) if (drawn.has(p)) return p;
    return null;
  };
  const out = new Map<string, GraphEdge>();
  for (const e of edges) {
    const from = up(e.from);
    const to = up(e.to);
    if (!from || !to || from === to) continue;
    // A node inside a frame drawn to the frame itself says nothing the frame does not.
    if (parentId(from) === to || parentId(to) === from) continue;
    const key = `${e.kind}\u0000${from}\u0000${to}`;
    const had = out.get(key);
    if (had) had.n += e.n;
    else out.set(key, { from, to, kind: e.kind, n: e.n });
  }
  return [...out.values()];
}

// ── Layout ───────────────────────────────────────────────────────────────────

export type Size = { w: number; h: number };
export type Placed = { id: string; x: number; y: number; w: number; h: number; parent?: string };

/** A frame's header and padding around what it holds. */
export const FRAME_HEAD = 34;
export const FRAME_PAD = 16;
/** Gaps between cards packed in rows, and how much wider than tall those rows aim to be. */
const GAP_X = 22;
const GAP_Y = 18;
const SHELF_ASPECT = 2.2;

/** Lays the board out the way the Mac's Canvas does (dagre: layers, fewest crossings), inside out: what each
 *  frame holds first, so the frame has a size, then the frames and nodes around them. Positions are top-left,
 *  relative to the frame a node sits in. Pinned nodes keep where they were put. */
export function layoutBoard(
  items: readonly BoardItem[],
  frameOf: ReadonlyMap<string, string>,
  edges: readonly GraphEdge[],
  sizeOf: (id: string) => Size,
  direction: "LR" | "TB" = "LR",
): Map<string, Placed> {
  const kids = new Map<string, BoardItem[]>();
  for (const i of items) {
    const f = frameOf.get(i.id) ?? "";
    kids.set(f, [...(kids.get(f) ?? []), i]);
  }
  const placed = new Map<string, Placed>();
  const sizes = new Map<string, Size>();
  /** The child of `frame` that holds `id` (itself or a frame around it). */
  const childIn = (frame: string, id: string): string | null => {
    for (let p: string | undefined = id; p; p = frameOf.get(p)) if ((frameOf.get(p) ?? "") === frame) return p;
    return null;
  };
  const place = (frame: string): Size => {
    const list = kids.get(frame) ?? [];
    for (const i of list) sizes.set(i.id, kids.has(i.id) ? place(i.id) : sizeOf(i.id));
    // What is linked inside this frame goes through dagre; what is not would all land in one rank (a single
    // tall column), so it is packed in rows under the linked part instead.
    const links: [string, string][] = [];
    for (const e of edges) {
      const a = childIn(frame, e.from);
      const b = childIn(frame, e.to);
      if (a && b && a !== b) links.push([a, b]);
    }
    const linked = new Set(links.flat());
    const auto = new Map<string, { x: number; y: number }>();
    let top = 0;
    let wide = 0;
    if (linked.size) {
      const g = new Graph({ multigraph: false });
      g.setGraph({ rankdir: direction, nodesep: 22, ranksep: 56, edgesep: 12, marginx: 0, marginy: 0 });
      g.setDefaultEdgeLabel(() => ({}));
      for (const i of list) {
        if (!linked.has(i.id)) continue;
        const s = sizes.get(i.id)!;
        g.setNode(i.id, { width: s.w, height: s.h });
      }
      for (const [a, b] of links) g.setEdge(a, b);
      layout(g);
      for (const i of list) {
        if (!linked.has(i.id)) continue;
        const n = g.node(i.id);
        const s = sizes.get(i.id)!;
        auto.set(i.id, { x: n.x - s.w / 2, y: n.y - s.h / 2 });
        top = Math.max(top, n.y + s.h / 2);
        wide = Math.max(wide, n.x + s.w / 2);
      }
      top += GAP_Y * 2;
    }
    const loose = list.filter((i) => !linked.has(i.id));
    if (loose.length) {
      const area = loose.reduce((a, i) => a + (sizes.get(i.id)!.w + GAP_X) * (sizes.get(i.id)!.h + GAP_Y), 0);
      const most = Math.max(...loose.map((i) => sizes.get(i.id)!.w));
      const row = Math.max(wide, most, Math.sqrt(area * SHELF_ASPECT));
      let x = 0;
      let y = top;
      let tall = 0;
      for (const i of loose) {
        const s = sizes.get(i.id)!;
        if (x > 0 && x + s.w > row) {
          x = 0;
          y += tall + GAP_Y;
          tall = 0;
        }
        auto.set(i.id, { x, y });
        x += s.w + GAP_X;
        tall = Math.max(tall, s.h);
      }
    }
    let right = 0;
    let bottom = 0;
    for (const i of list) {
      const s = sizes.get(i.id)!;
      const pin = i.pinned && i.x !== undefined && i.y !== undefined ? { x: i.x, y: i.y } : null;
      const at = auto.get(i.id)!;
      const inset = frame ? { x: FRAME_PAD, y: FRAME_HEAD } : { x: 0, y: 0 };
      const x = pin ? pin.x : at.x + inset.x;
      const y = pin ? pin.y : at.y + inset.y;
      placed.set(i.id, { id: i.id, x, y, w: s.w, h: s.h, parent: frame || undefined });
      right = Math.max(right, x + s.w);
      bottom = Math.max(bottom, y + s.h);
    }
    return { w: Math.max(right + FRAME_PAD, 220), h: Math.max(bottom + FRAME_PAD, FRAME_HEAD + 40) };
  };
  place("");
  return placed;
}

// ── Picking ──────────────────────────────────────────────────────────────────

/** A file the lake reads code from (symbols, calls, imports). */
export const CODE_FILE = /\.(go|ts|tsx|js|jsx|mjs|py|rs|java|kt|swift|c|h|cc|cpp|hpp|rb|cs|php|scala|zig|proto|sql)$/;

/** A folder's files worth a card: its code files, or every file when it holds no code. */
export function worthFiles(files: readonly string[]): string[] {
  const code = files.filter((f) => CODE_FILE.test(f));
  return code.length ? code : [...files];
}

/** What a folder opens to: its subfolders, then the files worth a card, up to `max` cards. A repository's
 *  root often holds only folders and a licence, so the folders come first. */
export function folderItems(files: readonly string[], dirs: readonly string[], max = 48): { id: string }[] {
  return [...dirs.map(pkgId), ...worthFiles(files).map(fileId)].slice(0, max).map((id) => ({ id }));
}

/** The symbols of a file worth a node when it is opened: its functions, types and methods, exported first,
 *  in file order, up to `max`. A name a file defines twice (C's `typedef struct x {…} x;`) is one node, the
 *  first in the file, since the node's id is the file and the name. */
export function pickSymbols(syms: readonly Sym[], max = 24): Sym[] {
  const seen = new Set<string>();
  const worth = syms.filter((s) => ["function", "method", "type", "struct", "interface"].includes(s.kind) && !seen.has(s.qual) && (seen.add(s.qual), true));
  const ranked = [...worth.filter((s) => s.exported), ...worth.filter((s) => !s.exported)].slice(0, max);
  const keep = new Set(ranked);
  return worth.filter((s) => keep.has(s));
}

/** A function's callers and callees, the busiest first: callers, the calls the lake resolves to code in this
 *  repository, and the calls it does not (the standard library, other modules, dynamic calls). */
export function rankCalls(c: { callers: readonly Caller[]; callees: readonly Callee[] }): { callers: Caller[]; resolved: Resolved[]; outside: Callee[] } {
  const busy = (a: { n: number }, b: { n: number }) => b.n - a.n;
  return {
    callers: [...c.callers].sort(busy),
    resolved: c.callees.filter((x): x is Resolved => !!x.to).sort(busy),
    outside: c.callees.filter((x) => !x.to).sort(busy),
  };
}

/** A caller's card: the function it is in, or its file when the call is outside any function. */
export const callerItem = (c: Caller): BoardItem => (c.qual ? { id: symId(c.path, c.qual), sk: c.kind } : { id: fileId(c.path) });
/** A call the lake resolved to a symbol in this repository. */
export type Resolved = Callee & { to: NonNullable<Callee["to"]> };
/** A resolved callee's card. */
export const calleeItem = (c: Resolved): BoardItem => ({ id: symId(c.to.path, c.to.qual), sk: c.to.kind });

export type CallSide = "callers" | "calls" | "both";

/** The cards digging into a function puts on the board: its `max` busiest callers, the `max` busiest calls into
 *  this repository, or both. */
export function callItems(c: { callers: readonly Caller[]; callees: readonly Callee[] }, side: CallSide, max: number): BoardItem[] {
  const k = rankCalls(c);
  return [
    ...(side === "calls" ? [] : k.callers.slice(0, max).map(callerItem)),
    ...(side === "callers" ? [] : k.resolved.slice(0, max).map(calleeItem)),
  ];
}

// ── The helper card ─────────────────────────────────────────────────────────

export type Rect = { x: number; y: number; w: number; h: number };
const clamp = (v: number, lo: number, hi: number) => Math.max(lo, Math.min(v, hi));

/** Where the helper card next to a selected node goes, in the canvas's pixels: under the node when it fits,
 *  else above, else to its right, else to its left, else over it; always inside the pane less `pad` (the
 *  toolbar on top, the zoom bar below). Null when the node is off screen. */
export function placeHelper(
  node: Rect,
  pane: { w: number; h: number },
  card: { w: number; h: number },
  pad: { top: number; bottom: number; side: number },
  gap = 10,
): { x: number; y: number } | null {
  if (node.x + node.w < 0 || node.y + node.h < 0 || node.x > pane.w || node.y > pane.h) return null;
  const minY = pad.top;
  const maxY = pane.h - pad.bottom - card.h;
  const cx = clamp(node.x + node.w / 2 - card.w / 2, pad.side, pane.w - pad.side - card.w);
  const below = node.y + node.h + gap;
  if (below <= maxY) return { x: cx, y: Math.max(minY, below) };
  const above = node.y - gap - card.h;
  if (above >= minY) return { x: cx, y: Math.min(above, maxY) };
  const right = node.x + node.w + gap;
  if (right + card.w <= pane.w - pad.side) return { x: right, y: clamp(node.y, minY, maxY) };
  const left = node.x - gap - card.w;
  if (left >= pad.side) return { x: left, y: clamp(node.y, minY, maxY) };
  return { x: cx, y: clamp(below, minY, maxY) };
}

/**
 * How far to move the view down (negative: up) so a node is not behind the helper's bottom sheet on a
 * phone: its bottom just above the sheet, or its top under the toolbar when it is taller than the room.
 * Zero when it is already in plain view.
 */
export function clearOfSheet(node: Rect, sheetTop: number, top: number, gap = 8): number {
  const room = sheetTop - gap;
  if (node.y + node.h > room) return Math.max(room - (node.y + node.h), top - node.y);
  if (node.y < top) return top - node.y;
  return 0;
}

/** What copying a node gives: its name, and where it is (a function's `path:line` once its line is known). */
export function copyTexts(id: string, line?: number): { name: string; path: string } | null {
  const r = refOf(id);
  if (r.kind === "package") return { name: r.dir ? baseOf(r.dir) : ".", path: r.dir || "." };
  if (r.kind === "file") return { name: baseOf(r.path), path: r.path };
  if (r.kind === "symbol") return { name: r.qual, path: line ? `${r.path}:${line}` : r.path };
  return null;
}

/** A signature cut into its parameters, for showing a long one a parameter per line. */
export type SignatureParts = { params: { name: string; type: string }[]; results: string };

/**
 * Cuts a signature as the lake keeps it into its parameters and its results: Go's
 * `(unit *SourceUnit[Node[X]], fn Node[T], ) Node[T]` (the lake keeps no function name; a multi-line
 * list ends in a comma), TypeScript's `(a: string): void`, Python's `(x: int = 3) -> str`. Commas inside
 * brackets or generics do not cut. Null when it has no parameter list to cut.
 */
export function splitSignature(sig: string): SignatureParts | null {
  const s = oneLine(sig);
  const open = s.indexOf("(");
  if (open < 0) return null;
  const params: string[] = [];
  let depth = 0;
  let from = open + 1;
  let close = -1;
  for (let i = open + 1; i < s.length && close < 0; i++) {
    const c = s[i];
    // `<` opens only a generic (`Array<T>`), not Go's `<-chan` or `chan<-`.
    if (c === "(" || c === "[" || c === "{" || (c === "<" && /[\w$]/.test(s[i - 1] ?? "") && s[i + 1] !== "-")) depth++;
    else if ((c === ")" || c === "]" || c === "}" || (c === ">" && s[i - 1] !== "=" && s[i - 1] !== "-")) && depth > 0) depth--;
    else if (c === ")") close = i;
    else if (c === "," && depth === 0) {
      params.push(s.slice(from, i));
      from = i + 1;
    }
  }
  if (close < 0) return null;
  params.push(s.slice(from, close));
  const results = s
    .slice(close + 1)
    .trim()
    .replace(/^(:|->|=>)\s*/, "");
  return {
    params: params
      .map((p) => p.trim())
      .filter(Boolean)
      .map((p) => {
        const typed = /^(\.{3}|\*{1,2})?([A-Za-z_$][\w$]*\??)\s*:\s*(.+)$/.exec(p);
        if (typed) return { name: (typed[1] ?? "") + typed[2], type: typed[3] };
        const named = /^([A-Za-z_][\w]*)\s+(\S.*)$/.exec(p);
        return named ? { name: named[1], type: named[2] } : { name: "", type: p };
      }),
    results,
  };
}

/** The first line of a doc comment, for a one-line summary. */
export const firstLine = (doc: string) => doc.trim().split("\n")[0]?.trim() ?? "";

/** The kind's colour family, the Mac's Explore → Code palette: a function, a method, a type, a test. */
export function toneOf(kind: string, path = ""): "unit" | "file" | "function" | "method" | "type" | "test" | "note" {
  if (kind === "package") return "unit";
  if (kind === "file") return /_test\.go$|\.test\.[jt]sx?$|_test\.py$/.test(path) ? "test" : "file";
  if (kind === "note") return "note";
  if (kind === "method" || kind === "interface_method") return "method";
  if (kind === "function") return /(^|\/)[^/]*_test\.go$/.test(path) ? "test" : "function";
  return "type";
}
