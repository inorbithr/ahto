package source

import (
	"bufio"
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/inorbithr/ahto/src/function"
	"github.com/inorbithr/ahto/src/git"
	"github.com/inorbithr/ahto/src/query"
)

// The agent tools are composite, bounded built-ins that answer what an agent otherwise
// writes SQL over the parse tables for (a follow-up of an MCP play,
// 2026-11-27): explain_symbol, symbol_history, similar_code and impact. They share one
// definition match, one caller match and one symbol-history query, so they agree on what
// "the symbol", "a caller" and "a change of it" mean. Calls and references are matched by
// name and package, not by a type checker: a call of a method is matched by its name
// alone and marked so.

// agentTools are the agent tools, for Builtins.
func (s *Server) agentTools() []function.Builtin {
	nameParams := []function.Param{
		{Name: "name", Type: function.ParamString, Required: true, Description: "the symbol's name, such as Open or ServeHTTP; a method may be written Type.Method or Type::Method, a package function pkg.Func (the function in a directory named pkg, when no type pkg holds it; the tree at the commit decides, also for the history); an empty part such as T..Run is refused"},
		{Name: "container", Type: function.ParamString, Description: "the receiver type or class of a method, or the type of a field; empty matches any"},
		{Name: "path", Type: function.ParamPath, Description: "a directory or file the definition is at or under; empty is the whole tree"},
	}
	// changeParams are the params of a change (addChange): a diff or paths, else a name, else a path.
	changeParams := append([]function.Param{
		{Name: "diff", Type: function.ParamString, Description: "a unified diff, as git diff prints it"},
		{Name: "paths", Type: function.ParamString, Description: "changed paths, separated by commas or spaces"},
		{Name: "name", Type: function.ParamString, Description: "with no diff and no paths: the symbol to change, as explain_symbol takes it"},
	}, nameParams[1], function.Param{Name: "path", Type: function.ParamPath,
		Description: "with a name, the directory or file its definition is under; alone, the directory or file to change"})
	return append([]function.Builtin{
		s.lake(function.Builtin{
			Name: "explain_symbol", Title: "Explain a symbol", Category: function.CategoryQuality, Pure: true, Version: s.feedsVersion,
			Description: "Everything about one symbol in one answer: its definitions (kind, container, signature), doc, callers, callees, references, the tests that reach it, " +
				"the commits that changed it, its owners, the files most often changed in those same commits (co_change) and the CVE or GHSA fixes among them (security). The section column says which; each section has at most limit rows, and a section cut short ends with a more row " +
				"that says how many were left out. A method call is matched by name and ranked by how near it is (detail says: in package, via an import, by name only). " +
				"A caller or reference detail ends with \"of Name at path:line\" only when the name has several definitions. " +
				"A name the tree does not define answers one not_found row. " +
				"section names the sections to answer and skips the rest (section=caller,test counts the call sites; each test row says its calls apart from references); empty answers all.",
			Tags:    []string{"agent", "symbol", "callers", "callees", "definition", "owners", "tests", "co-change", "security"},
			Params:  append(append([]function.Param{}, nameParams...), sectionParam, sectionLimit(20)),
			Columns: append(append([]function.Col{}, sectionCols...), matchedCol),
		}, agentQuery(explainSymbol)),
		s.lake(function.Builtin{
			Name: "symbol_history", Title: "Symbol history", Category: function.CategoryHistory, Pure: true,
			Description: "The first-parent commits that added, removed or changed a symbol (its signature, its body or its place), newest first, with the author and the subject. " +
				"changes=all lists the commits that touched its file without changing it too.",
			Tags: []string{"agent", "symbol", "history", "blame", "log"},
			Params: append(append([]function.Param{}, nameParams...),
				function.Param{Name: "changes", Type: function.ParamChoice, Default: "changed", Choices: []string{"changed", "all"}, Description: "only the commits that changed the symbol, or every commit of its file"},
				limitParam(100)),
			Columns: []function.Col{{Name: "commit_oid", Type: function.Text, Description: "the commit's full id"}, {Name: "time", Type: function.Int, Description: "author time, Unix seconds"},
				authorCol, {Name: "subject", Type: function.Text, Description: "the commit's subject line"},
				{Name: "body", Type: function.Text, Description: "the commit message after the subject line, trimmed, cut at 2048 characters (a cut body ends with …); empty when there is none"},
				{Name: "path", Type: function.Text, Description: "the file the symbol was in at the commit"},
				{Name: "kind", Type: function.Text, Description: "the kind of symbol, such as function, method, type, constant, variable or field"}, {Name: "container", Type: function.Text, Description: "the receiver type or class of a method"},
				{Name: "change", Type: function.Text, Description: "added, removed, signature, body, moved or touched; not_found when a pkg prefix matches nothing (the hint is in subject)"},
				{Name: "signature", Type: function.Text, Description: "the symbol's signature at the commit"}, {Name: "line", Type: function.Int, Description: "the line the name was declared on at the commit"}, {Name: "lines", Type: function.Int, Description: "lines of the symbol at the commit"}, matchedCol},
		}, agentQuery(symbolHistory)),
		s.lake(function.Builtin{
			Name: "similar_code", Title: "Similar code", Category: function.CategoryQuality, Pure: true,
			Description: "The functions and methods most like one: the same body whitespace aside (match exact, score 1), or calling mostly the same things " +
				"(match calls, score the Jaccard overlap of the called names). Use it to find the other copies before fixing one. " +
				"Only an exact copy is looked for when the definition calls fewer than 3 names. An answer with no match is one row: the definition compared " +
				"(match none, shared_calls the names it calls), or match not_found when the tree has no function or method of the name.",
			Tags: []string{"agent", "duplicate", "clone", "similar", "refactor"},
			Params: append(append([]function.Param{}, nameParams...),
				function.Param{Name: "min_score", Type: function.ParamInt, Default: "50", Min: 1, Max: 100, Description: "the least overlap of called names, in percent"},
				limitParam(50)),
			Columns: []function.Col{pathCol, {Name: "line", Type: function.Int, Description: "the line the name is declared on, after any doc comment"}, {Name: "name", Type: function.Text, Description: "the symbol's name"},
				{Name: "container", Type: function.Text, Description: "the receiver type or class of a method; empty for a function"}, {Name: "lines", Type: function.Int, Description: "lines of the function, its doc comment included"}, {Name: "match", Type: function.Text, Description: "exact (same body), calls (calls the same names), none or not_found"},
				{Name: "score", Type: function.Float, Description: "1 for an exact copy, else the overlap of the called names, 0 to 1"}, {Name: "same_signature", Type: function.Bool, Description: "whether it has the same signature as the definition compared"}, {Name: "shared_calls", Type: function.Int, Description: "how many of the called names it calls too"}, matchedCol},
		}, agentQuery(similarCode)),
		s.lake(function.Builtin{
			Name: "impact", Title: "Impact of a change", Category: function.CategoryQuality, Pure: true,
			Description: "The blast radius of a change, from a unified diff (git diff), a list of paths, a symbol name or a directory: the symbols it changes, their callers, " +
				"the tests that reach them (the ones that call or use a changed symbol first, then the other tests in a changed directory), and the files usually changed with these. The diff is read against the commit (its old side); a path without a diff counts as changed whole. " +
				"name and path are read only when there is no diff and no paths: a name is the change of its definitions, a path alone every file at or under it. " +
				"Each section has at most limit rows; a section cut short ends with a more row that says how many were left out. A caller detail ends with \"of Name at path:line\" only when several symbols match.",
			Tags: []string{"agent", "diff", "blast-radius", "review", "tests", "co-change"},
			Params: append(append(append([]function.Param{}, changeParams...), function.Param{Name: "tests", Type: function.ParamChoice, Choices: []string{"all", "direct"}, Default: "all",
				Description: "all lists the tests that call or use a changed symbol first, then the other tests in a changed directory; direct lists only the first"}), sectionLimit(50)),
			Columns: sectionCols,
		}, agentQuery(impact)),
		s.lake(function.Builtin{
			Name: "explain_change", Title: "Explain a change", Category: function.CategoryQuality, Pure: true, Version: s.feedsVersion,
			Description: "Call it before changing code. For a symbol name alone it is explain_symbol: the definition, callers, callees, tests, history, owners, co-changes and security fixes. " +
				"For a diff, paths or a directory it is impact (changed symbols, callers, tests, co-changes) plus the commits that changed these files (history) and their authors (owner; " +
				"detail says the only author when there is one). Each section has at most limit rows; a section cut short ends with a more row. " +
				"To ask for some sections of a symbol only, call explain_symbol with section.",
			Tags:    []string{"agent", "change", "symbol", "callers", "tests", "history", "owners", "co-change", "blast-radius"},
			Params:  append(append([]function.Param{}, changeParams...), sectionLimit(20)),
			Columns: append(append([]function.Col{}, sectionCols...), matchedCol),
		}, agentQuery(explainChange)),
		s.lake(function.Builtin{
			Name: "relevant_tests", Title: "Relevant tests", Category: function.CategoryQuality, Pure: true,
			Description: "The tests to run for a change (a diff, paths, a symbol name or a directory, read as impact reads them): the tests that call or use a changed symbol, nearest first, " +
				"then the other test files in the changed directories. command is the go test or pytest line that runs it, empty for other languages.",
			Tags:   []string{"agent", "tests", "change", "diff", "blast-radius", "review"},
			Params: append(append([]function.Param{}, changeParams...), limitParam(200)),
			Columns: []function.Col{pathCol,
				{Name: "line", Type: function.Int, Description: "the first line in the file that calls or uses the change; empty for a test file taken from the directory"},
				{Name: "test", Type: function.Text, Description: "the test function that calls or uses the change; empty when none is known"},
				{Name: "why", Type: function.Text, Description: "why the test is listed: calls or uses a changed symbol, or in the directory of the change; not_found: and a hint when nothing matched"},
				{Name: "command", Type: function.Text, Description: "the go test or pytest line that runs it; empty for other languages"}},
		}, agentQuery(relevantTests)),
	}, s.runTools()...)
}

// sectionCols are the columns of a sectioned answer (cut).
var sectionCols = []function.Col{{Name: "section", Type: function.Text, Description: "which part of the answer the row is in; more says how many rows a section left out"}, {Name: "path", Type: function.Text, Description: "the file the row is about"}, {Name: "line", Type: function.Int, Description: "the line the row is about"},
	{Name: "name", Type: function.Text, Description: "the item the row is about"}, {Name: "detail", Type: function.Text, Description: "the row's value or explanation"}}

// sectionParam is explain_symbol's section param (sectionsOf checks it).
var sectionParam = function.Param{Name: "section", Type: function.ParamString,
	Description: "only these sections, separated by commas (" + strings.Join(explainSections, ", ") + "); empty answers every section"}

// sectionLimit is limitParam for a sectioned answer: it counts per section, and every
// section can fill it, so it caps at 500.
func sectionLimit(def int) function.Param {
	p := limitParam(def)
	p.Max, p.Description = 500, "the most rows per section"
	return p
}

// parts are the named queries of an agent tool, as the CTEs of one query in order, with
// their args (positional, so in the same order) and what each holds.
type parts struct {
	ctes    []string
	args    []any
	release []func()
}

// add puts n as the table name.
func (p *parts) add(name string, n query.Named) {
	p.ctes = append(p.ctes, name+" AS ("+n.SQL+")")
	p.args = append(p.args, n.Args...)
	if n.Release != nil {
		p.release = append(p.release, n.Release)
	}
}

// sql puts the query sel as the table name.
func (p *parts) sql(name, sel string, args ...any) { p.add(name, query.Named{SQL: sel, Args: args}) }

// free releases what the parts hold.
func (p *parts) free() {
	for _, r := range p.release {
		r()
	}
}

// agentTool builds the parts and the final query of an agent tool.
type agentTool func(ctx context.Context, r *query.Repo, c git.OID, call function.BuiltinCall, p *parts) (string, []any, error)

// agentQuery is the lake query of an agent tool: its parts as CTEs in front of its final
// query, released together.
func agentQuery(build agentTool) lakeQuery {
	return func(ctx context.Context, r *query.Repo, c git.OID, call function.BuiltinCall) (query.Named, error) {
		if _, _, _, err := symbolName(call); err != nil {
			return query.Named{}, err
		}
		p := &parts{}
		sel, args, err := build(ctx, r, c, call, p)
		if err != nil {
			p.free()
			return query.Named{}, err
		}
		return query.Named{SQL: "WITH " + strings.Join(p.ctes, ",\n") + "\n" + sel, Args: append(p.args, args...), Release: p.free}, nil
	}
}

// files adds the files of the tree at c as f, and h, the changes of the first-parent
// history from c, when history.
func files(ctx context.Context, r *query.Repo, c git.OID, p *parts, history bool, historyPath string) error {
	f, err := r.FindQuery(ctx, c, "", "")
	if err != nil {
		return err
	}
	p.add("f", f)
	if !history {
		return nil
	}
	h, err := r.ChangesQuery(ctx, c, historyPath)
	if err != nil {
		return err
	}
	p.add("h", h)
	return nil
}

// dirOf is the SQL of the directory of a path column: ” at the root.
func dirOf(col string) string { return `regexp_replace(` + col + `, '/?[^/]*$', '')` }

// underDir is the SQL that says path expression x is the directory d (an expression, or
// ?) or ends in it as a whole segment: an import path or a directory named like d.
func underDir(x, d string) string {
	return `(` + x + ` = ` + d + ` OR ends_with(` + x + `, '/' || ` + d + `))`
}

// importOf is the SQL that says import path x names the directory d: as underDir does,
// or d is x under a src root, as in GOROOT (import "net/url" is the directory src/net/url
// of golang/go). Only that root: a bare suffix would let import "net/url" name
// src/cmd/internal/net/url. A file found only under vendor/ is not parsed, so it holds no callee.
func importOf(x, d string) string {
	return `(` + underDir(x, d) + ` OR ` + d + ` = ('src/' || ` + x + `) OR ends_with(` + d + `, '/src/' || ` + x + `))`
}

// extOf is the SQL of the extension of a path column, so a match stays in one language.
func extOf(col string) string { return `regexp_extract(` + col + `, '\.[^./]*$')` }

// Rust names a module by a path, crate::a::b, whose first segment is crate or the crate's
// own name (tokio::task::coop). The module is the directory src/a/b of the crate, or its
// file src/a/b.rs: modKey is that name for a file, so both are tokio/src/task/coop.
// srcRoot is the crate's src directory of a path under one, '' elsewhere.

// srcRoot is the SQL of the src directory of the crate a path column is in: tokio/src.
func srcRoot(col string) string { return `regexp_extract(` + col + `, '^((?:.*?/)?src)/', 1)` }

// modKey is the SQL of the module a Rust file is: a.rs and a/mod.rs are both a, lib.rs
// and main.rs the crate root.
func modKey(col string) string { return `regexp_replace(` + col + `, '(/(mod|lib|main))?\.rs$', '')` }

// pathHead and pathRest are the SQL of the first segment of a path::like::this and the
// rest after it (without its ::).
func pathHead(x string) string { return `regexp_extract(` + x + `, '^[^:]*')` }
func pathRest(x string) string { return `regexp_replace(` + x + `, '^[^:]*(::)?', '')` }

// modAt is the SQL of the module key that the path x names, written in the crate whose
// src directory is root: the root, then the path without its head, as directories.
func modAt(root, x string) string {
	return `(` + root + ` || CASE WHEN ` + pathRest(x) + ` = '' THEN '' ELSE '/' || replace(` + pathRest(x) + `, '::', '/') END)`
}

// rustExportsSQL is rx: for each definition of d that is a Rust item outside a type, the
// modules that name it (mk): the module it is in, and each module that re-exports it
// with a use of it (pub use coop::consume_budget in task/mod.rs), through any chain of
// them. A use is read from the imports table, which does not say whether it is pub, so a
// private use of the name in a module counts too; a call through that module path would
// not compile, so nothing is lost. A use is a re-export when the path it names, read as
// Rust reads it (crate::, self::, super:: or relative to the module it is in), is a module
// that names the definition. A glob use (use a::*) re-exports all of a.
var rustExportsSQL = `WITH RECURSIVE ux AS (
  SELECT i.name, i.alias, fi.path, CASE WHEN i.name = '*' THEN i.path ELSE regexp_replace(i.path, '::[^:]*$', '') END AS up
  FROM imports i JOIN f fi ON fi.oid = i.blob_oid
  WHERE ` + extOf("fi.path") + ` = '.rs' AND ` + importRow + ` AND (i.name = '*' OR i.name IN (SELECT name FROM d) AND i.alias IS NULL AND i.path LIKE '%::%')
), r(blob_oid, idx, mk) AS (
  SELECT d.blob_oid, d.idx, ` + modKey("d.path") + `
  FROM d WHERE d.container IS NULL AND d.kind <> 'field' AND ` + extOf("d.path") + ` = '.rs'
  UNION
  SELECT r.blob_oid, r.idx, ` + modKey("u.path") + `
  FROM r JOIN d ON d.blob_oid = r.blob_oid AND d.idx = r.idx JOIN ux u ON u.name = d.name OR u.name = '*'
  WHERE ` + rustUseMod("u.path", "u.up") + ` = r.mk
) SELECT * FROM r`

// rustUseMod is the SQL of the module key that the module path up names, written in the
// file at path col as Rust reads it: from crate, from self or super, or relative to the
// module the file is.
func rustUseMod(file, up string) string {
	return `(CASE ` + pathHead(up) + `
      WHEN 'crate' THEN ` + modAt(srcRoot(file), up) + `
      WHEN 'self' THEN ` + modAt(modKey(file), up) + `
      WHEN 'super' THEN ` + modAt(dirOf(modKey(file)), up) + `
      ELSE ` + modKey(file) + ` || '/' || replace(` + up + `, '::', '/') END)`
}

// importRow is the SQL condition that the imports row i is an import or a pub use, not the
// record of an out-of-line mod x; (kind mod or pub_mod).
const importRow = `(i.kind IS NULL OR i.kind = 'pub_use')`

// modTarget is the SQL of the module key that the out-of-line module row i (kind mod or
// pub_mod) of the file at path col is the file of. Its path is self::a::x, the module x
// below the key of the file (below the inline module a, when there is one), or the value of
// a #[path = "f.rs"] attribute, read from the directory of the declaring file.
func modTarget(i, col string) string {
	rel := `replace(regexp_replace(` + i + `.path, '^self::', ''), '::', '/')`
	return `(CASE WHEN starts_with(` + i + `.path, 'self::') THEN ` + pathBase(col) + ` || '/' || ` + rel + ` ELSE ` + modKey(pathFile(i, col)) + ` END)`
}

// pathFile is the SQL of the file that a #[path] value (i.path) names, from the directory of
// the declaring file at path col, with ./ and up to 8 levels of ../ folded.
func pathFile(i, col string) string {
	x := dirOf(col) + ` || '/' || ` + i + `.path`
	for n := 0; n < 4; n++ {
		x = `regexp_replace(` + x + `, '(^|/)\./', '\1', 'g')`
	}
	for n := 0; n < 8; n++ {
		x = `regexp_replace(` + x + `, '[^/.][^/]*/\.\./', '', 'g')`
	}
	return x
}

// pathBase is the SQL of the key that the children (mod x;) of the file at path col are
// below: the key of the file, but the directory of the file when it is mounted by a
// #[path] attribute (its key is in pk of pathkeys), as Rust reads them.
func pathBase(col string) string {
	return `(CASE WHEN ` + modKey(col) + ` IN (SELECT k FROM pathkeys) THEN ` + dirOf(col) + ` ELSE ` + modKey(col) + ` END)`
}

// rustReexportsSQL is the CTEs (it starts with WITH RECURSIVE, for overFiles) over the tree t that add hid, rex, rty and rsx (the exported flag of each Rust symbol of f), the cross-file module tree of the Rust
// files of t. mod x; in a file, or in an inline module of it, or with #[path], is the module
// of the file it names (modTarget). hid is the keys (mk) of the modules a private mod x;
// hides, and every module below one, even by a pub mod. rex is the items that a plain pub
// use re-exports from a module (mk): the item (name), or * for a glob, read by the path it is
// written with, so other::imp::Foo does not name this imp. A module is a file or an inline
// module (the file's key, then the module path). A pub use in a hidden module counts only
// for what that module itself exports, so a chain of pub use through hidden files holds.
// rty is each type of a crate (root) with its module (mk) and whether it is exported, for the members written
// elsewhere (an impl of a crate-private type is not exported); rsx reads it (the near rule of memberRuleSQL).
var rustReexportsSQL = `WITH RECURSIVE rsf AS MATERIALIZED (
  SELECT path, oid FROM t WHERE ` + extOf("t.path") + ` = '.rs'
), pathkeys(k) AS (
  SELECT ` + modKey(pathFile("i", "t.path")) + `
  FROM rsf t JOIN imports i ON i.blob_oid = t.oid
  WHERE i.kind IN ('mod', 'pub_mod') AND NOT starts_with(i.path, 'self::') AND ` + extOf("t.path") + ` = '.rs'
), mods AS MATERIALIZED (
  SELECT ` + modKey("t.path") + ` AS pk, ` + modTarget("i", "t.path") + ` AS mk, i.kind
  FROM rsf t JOIN imports i ON i.blob_oid = t.oid
  WHERE i.kind IN ('mod', 'pub_mod') AND ` + extOf("t.path") + ` = '.rs'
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
    ` + modKey("t.path") + ` IN (SELECT mk FROM hid) AS hidden
  FROM rsf t JOIN imports i ON i.blob_oid = t.oid
  WHERE i.kind = 'pub_use' AND ` + extOf("t.path") + ` = '.rs' AND (i.name = '*' OR i.path LIKE '%::%')
), rex(mk, item) AS (
  SELECT ` + rustUseMod("path", "up") + `, item FROM uses WHERE NOT hidden
  UNION
  SELECT ` + rustUseMod("u.path", "u.up") + `, CASE WHEN u.item = '*' THEN r.item ELSE u.item END
  FROM uses u JOIN rex r ON r.mk = ` + modKey("u.path") + ` AND (r.item = '*' OR u.item = '*' OR r.item = u.item)
  WHERE u.hidden
), rty AS MATERIALIZED (
  SELECT ` + srcRoot("f.path") + ` AS root, ` + modKey("f.path") + ` AS mk, s.name, ` + exportedSQL("s", "f") + ` AS ex
  FROM rsf f JOIN symbols s ON s.blob_oid = f.oid
  WHERE ` + extOf("f.path") + ` = '.rs' AND s.container IS NULL AND s.kind IN ('type', 'struct', 'interface')
), rsx AS MATERIALIZED (
  SELECT f.path, s.blob_oid, s.idx, (` + exportedSQL("s", "f") + ` AND ` + memberRuleSQL("s", "f") + `) AS ok
  FROM f JOIN symbols s ON s.blob_oid = f.oid
  WHERE ` + extOf("f.path") + ` = '.rs'
)`

// exportedSQL is the SQL condition that the symbol s of the file f is exported: the
// parser's exported, and for a Rust file not hidden by a private out-of-line module (hid),
// or else re-exported by a pub use of another file (rex): the type itself, or the type a
// member is of; or the item of an inline module that a pub use of another file names (a
// mod_item row, by its bytes). Read with rustReexportsSQL (mit is its mod_item rows).
func exportedSQL(s, f string) string {
	item := `ltrim(coalesce(` + s + `.container, ` + s + `.name), '*')`
	viaUse := func(mk string) string {
		return `EXISTS (SELECT 1 FROM rex WHERE rex.mk = ` + mk + ` AND (rex.item = '*' OR rex.item = ` + item + `))`
	}
	return `((` + s + `.exported AND (` + modKey(f+".path") + ` NOT IN (SELECT mk FROM hid) OR ` + viaUse(modKey(f+".path")) + `))
    OR EXISTS (SELECT 1 FROM mit mi WHERE mi.blob_oid = ` + s + `.blob_oid AND mi.name = ` + item + `
      AND mi.start_byte BETWEEN ` + s + `.start_byte AND ` + s + `.end_byte
      AND ` + viaUse(modKey(f+".path")+` || '/' || replace(mi.path, '::', '/')`) + `))`
}

// memberRuleSQL is the SQL condition, in rsx, that a member of a Rust type written in another
// file than the type is exported only when that type is (a type not found in the crate leaves
// the member as it was). Read with rty and uim.
func memberRuleSQL(s, f string) string {
	name := `ltrim(` + s + `.container, '*')`
	root := srcRoot(f + ".path")
	// near is the condition that the crate type r is the one the impl names: the type of
	// that name in the impl's own module, the one a use brings in (use crate::a::S, or
	// use crate::a::S as T), or the one the impl's path names (impl Tr for crate::a::S).
	near := func(r string) string {
		return `(` + r + `.root = ` + root + ` AND ((` + r + `.name = ` + name + ` AND ` + r + `.mk = ` + modKey(f+".path") + `) OR EXISTS (
      SELECT 1 FROM uim ui WHERE ui.blob_oid = ` + s + `.blob_oid AND ui.name = ` + name + `
        AND (((ui.kind IS NULL OR ui.kind = 'pub_use') AND ui.path LIKE '%::%'
          AND ` + r + `.name = regexp_replace(ui.path, '^.*::', '')
          AND ` + r + `.mk = ` + rustUseMod(f+".path", `regexp_replace(ui.path, '::[^:]*$', '')`) + `)
        OR (ui.kind = 'impl_path' AND ` + r + `.name = ` + name + ` AND ` + r + `.mk = ` + rustUseMod(f+".path", "ui.path") + `)))))`
	}
	return `(` + s + `.container IS NULL
    OR EXISTS (SELECT 1 FROM rty WHERE rty.ex AND ` + near("rty") + `)
    OR (NOT EXISTS (SELECT 1 FROM rty r2 WHERE ` + near("r2") + `)
      AND (NOT EXISTS (SELECT 1 FROM rty r3 WHERE r3.root = ` + root + ` AND r3.name = ` + name + `)
        OR EXISTS (SELECT 1 FROM rty r4 WHERE r4.root = ` + root + ` AND r4.name = ` + name + ` AND r4.ex))))`
}

// memberExportedSQL is the SQL condition that the symbol s of the file f is exported, for
// the query that joins rsx (LEFT JOIN rsx ON rsx.path = f.path AND rsx.blob_oid = s.blob_oid
// AND rsx.idx = s.idx): the parser's exported for a file that is not Rust, rsx.ok for a Rust
// one. The Rust work is only in rsx, so a path with no Rust file costs nothing more.
func memberExportedSQL(s, f string) string {
	return `(CASE WHEN ` + extOf(f+".path") + ` = '.rs' THEN coalesce(rsx.ok, false) ELSE ` + s + `.exported END)`
}

// rsxJoin is the join of rsx to the symbols s of the files f, for memberExportedSQL.
const rsxJoin = ` LEFT JOIN rsx ON rsx.path = f.path AND rsx.blob_oid = s.blob_oid AND rsx.idx = s.idx`

// rustOf is the SQL that says the call or reference row x, in the file at path col, names
// the definition d (a Rust item outside a type) through a module path: written whole
// (tokio::task::coop::consume_budget(), qualifier tokio::task::coop), through a module
// imported (use tokio::task; task::consume_budget()), or by the name imported (use
// tokio::task::coop::consume_budget). The path starts at crate or at the name of the
// crate d is in (tokio, written tokio_util for the directory tokio-util), and its module
// names d, or re-exports it (rx).
func rustOf(x, col string) string {
	mod := `(CASE WHEN ` + x + `.resolution = 'import' AND ` + x + `.qualifier IS NULL THEN regexp_replace(` + x + `.import_path, '::[^:]*$', '')
      WHEN ` + x + `.resolution = 'import' THEN ` + x + `.import_path || CASE WHEN ` + pathRest(x+".qualifier") + ` = '' THEN '' ELSE '::' || ` + pathRest(x+".qualifier") + ` END
      WHEN ` + x + `.resolution = 'none' THEN ` + x + `.qualifier END)`
	root := srcRoot("d.path")
	return `(d.container IS NULL AND ` + extOf(col) + ` = '.rs' AND ` + extOf("d.path") + ` = '.rs' AND ` + root + ` <> ''
    AND ` + mod + ` IS NOT NULL
    AND (` + pathHead(mod) + ` = 'crate' AND ` + srcRoot(col) + ` = ` + root + `
      OR replace(` + pathHead(mod) + `, '_', '-') = regexp_extract(` + root + `, '([^/]+)/src$', 1))
    AND EXISTS (SELECT 1 FROM rx WHERE rx.blob_oid = d.blob_oid AND rx.idx = d.idx AND rx.mk = ` + modAt(root, mod) + `))`
}

// isTest is the SQL that says a path column is a test file, by the common conventions.
func isTest(col string) string {
	return `regexp_matches(` + col + `, '(_test\.go|_test\.py|(^|/)test_[^/]*\.py|\.(test|spec)\.[cm]?[jt]sx?|Tests?\.(java|kt|cs)|_test\.(rs|c|cc|cpp))$')`
}

// symbolCols are the columns of a definition table, read from symbols s in the tree f;
// addSymbols adds line, the line of the declaration itself (a function's func line),
// since start_line counts from the doc comment.
var symbolCols = `f.path, ` + dirOf("f.path") + ` AS dir, s.blob_oid, s.idx, s.kind, s.name, s.container,
  s.start_line::BIGINT AS start_line, s.name_line, s.end_line::BIGINT AS end_line, s.signature, s.body_hash, s.doc`

// addSymbols adds name, the definitions SELECT symbolCols from (a FROM, WHERE and QUALIFY
// clause over f and symbols s) with line: the line after the last line of the
// definition's doc comment, else start_line. The line comes from query.DeclLineSQL, the
// same expression every other declaration view uses.
func addSymbols(p *parts, name, from string, args ...any) {
	p.sql(name+"_s", `SELECT `+symbolCols+` `+from, args...)
	p.sql(name, `SELECT ds.path, ds.dir, ds.blob_oid, ds.idx, ds.kind, ds.name, ds.container, ds.start_line,
  `+query.DeclLineSQL("ds")+` AS line, ds.end_line, ds.signature, ds.body_hash, ds.doc FROM `+name+`_s ds`)
}

// symbolName is the name and container params as the symbols table has them: a leading
// star of the container is ignored, and a name written Type.Method (or Type::Method), as
// the answers print a method, is split at its last dot into the name and the container
// (the segment before the dot). fromName says the container came from the name only, so
// a package-qualified function (pkg.Func) may still match when no such container exists.
// A name with an empty part (T..Run, .Run, T.) and a dotted name whose container
// disagrees with the container param are refused.
func symbolName(call function.BuiltinCall) (name, container string, fromName bool, err error) {
	name, container = call.Args["name"], strings.TrimLeft(call.Args["container"], "*")
	dotted := strings.ReplaceAll(name, "::", ".")
	if !strings.Contains(dotted, ".") {
		return name, container, false, nil
	}
	parts := strings.Split(dotted, ".")
	if slices.Contains(parts, "") {
		return "", "", false, status.Errorf(codes.InvalidArgument, "name %q has an empty part; write Type.Method (or Type::Method), or the bare name", name)
	}
	prefix := parts[len(parts)-2]
	if container != "" && container != prefix && container != strings.Join(parts[:len(parts)-1], ".") {
		return "", "", false, status.Errorf(codes.InvalidArgument, "name %q is of container %q but container is %q; give one of them, or the same", name, prefix, container)
	}
	return parts[len(parts)-1], prefix, container == "", nil
}

// inPath is the condition on path column col of the path param, and its args: the path
// itself or under it, or anything when empty.
func inPath(col string, call function.BuiltinCall) (string, []any) {
	path := call.Args["path"]
	return `(? = '' OR ` + col + ` = ? OR starts_with(` + col + `, ? || '/'))`, []any{path, path, path}
}

// addRule adds rule, one row that says how the name param matches, in the tree f at the
// path param: name (a bare name, any container), container (the container param, or the
// Type of Type.Method), directory (pkg.Func where no container pkg holds Func: the plain
// function Func in a directory named pkg), or none (pkg is neither). The tree at the
// commit decides, also for the history, which reads older versions of it.
func addRule(p *parts, call function.BuiltinCall) {
	name, container, fromName, _ := symbolName(call)
	if !fromName {
		how := "name"
		if container != "" {
			how = "container"
		}
		p.sql("rule", `SELECT ? AS rule`, how)
		return
	}
	scope, scopeArgs := inPath("f.path", call)
	const from = `SELECT 1 FROM f JOIN symbols s ON s.blob_oid = f.oid WHERE s.name = ? AND `
	args := append([]any{name, container}, scopeArgs...)
	args = append(args, name, container, container)
	p.sql("rule", `SELECT CASE WHEN EXISTS (`+from+`ltrim(coalesce(s.container, ''), '*') = ? AND `+scope+`) THEN 'container'
  WHEN EXISTS (`+from+`s.container IS NULL AND `+underDir(dirOf("f.path"), "?")+` AND `+scope+`) THEN 'directory'
  ELSE 'none' END AS rule`, append(args, scopeArgs...)...)
}

// noMatchHint is the detail of a not_found answer for pkg.Func where rule is none.
func noMatchHint(call function.BuiltinCall) string {
	name, container, _, _ := symbolName(call)
	return fmt.Sprintf("no type or directory %q holds %q; call again with name %q to search everywhere", container, name, name)
}

// The columns many built-ins share, so each says the same thing everywhere.
var (
	pathCol     = function.Col{Name: "path", Type: function.Text, Description: "the file's path from the repository root"}
	languageCol = function.Col{Name: "language", Type: function.Text, Description: "the file's language; empty when unknown"}
	roleCol     = function.Col{Name: "role", Type: function.Text, Description: "what the file is for: vendor, generated, ci, test, build, deploy, docs, config, asset, data or code"}
	authorCol   = function.Col{Name: "author", Type: function.Text, Description: "the commit's author"}
)

// noSymbolHint is the detail of the not_found row of explain_symbol: the commit it read,
// that a branch other than the one that commit is on was not read, and how to ask for
// one. The lake crawls only the branches it was told to (the default branch, unless the
// repository was added with branches or all_branches), and a call reads one commit.
func noSymbolHint(c git.OID) string {
	return fmt.Sprintf("no symbol of this name at commit %s; only that commit was read, not other branches, so code only on an unmerged branch or in a worktree is not found. "+
		"To read a branch: crawl it (source_add_repository with branches or all_branches), then call again with commit_oid set to its name or commit id. source_search finds the name as text",
		c.String()[:min(12, len(c))])
}

// ofTarget ends the detail of a caller or reference row with the definition it is of
// ("of F at p/f.go:4") only when the tree has more than one (non-field) definition of the
// name: with one, the definition row says it, and the sentence repeated on every row.
const ofTarget = ` || CASE WHEN (SELECT count(*) FROM d WHERE kind <> 'field') > 1 THEN ' of ' || d_name || ' at ' || d_path || ':' || d_line ELSE '' END`

// matchedSQL is the matched column: the rule of addRule, null for name, the usual one.
const matchedSQL = `(SELECT nullif(rule, 'name') FROM rule)`

// matchedCol is the column that says which rule matched the name, in the three tools that take one.
var matchedCol = function.Col{Name: "matched", Type: function.Text, Description: "how the name matched when not by name: container, or directory (pkg.Func, the function in a directory named pkg); none when pkg is neither; empty for a name"}

// symbolCond is the condition on the symbols table sym of the name and container params,
// and its args; path is the path column of sym's file. A name written pkg.Func follows
// the rule of addRule, which the query must have added.
func symbolCond(sym, path string, call function.BuiltinCall) (string, []any) {
	name, container, fromName, _ := symbolName(call)
	if !fromName {
		return sym + `.name = ? AND (? = '' OR ltrim(coalesce(` + sym + `.container, ''), '*') = ?)`, []any{name, container, container}
	}
	return sym + `.name = ? AND CASE (SELECT rule FROM rule) WHEN 'container' THEN ltrim(coalesce(` + sym + `.container, ''), '*') = ?
    WHEN 'directory' THEN ` + sym + `.container IS NULL AND ` + underDir(dirOf(path), "?") + ` ELSE false END`, []any{name, container, container, container}
}

// nameMatch is the condition on symbols s in the tree f of the name, container and path params.
func nameMatch(call function.BuiltinCall) (string, []any) {
	cond, args := symbolCond("s", "f.path", call)
	scope, scopeArgs := inPath("f.path", call)
	return cond + ` AND ` + scope, append(args, scopeArgs...)
}

// addDefinitions adds d, the definitions of the name, container and path params at the
// tree f: at most max, code before tests and declarations before fields.
func addDefinitions(p *parts, call function.BuiltinCall, max int) {
	cond, args := nameMatch(call)
	addSymbols(p, "d", `FROM f JOIN symbols s ON s.blob_oid = f.oid WHERE `+cond+`
QUALIFY row_number() OVER (ORDER BY s.kind = 'field', `+isTest("f.path")+`, f.path, s.start_line) <= `+strconv.Itoa(max), args...)
}

// callersSQL is the calls in the tree f of a definition of d: one row per call site,
// with the definition (d_path, d_line, d_name), the call (path, line, how) and the
// function or method it is in (caller). A call is a caller when it names the definition
// in its file (same_file), through an import of the definition's directory (import), from
// another file of its directory unqualified (package), or, for a method, calls the name
// on a value in a file of the same language. No type checker says which method a value
// has, so a method call is ranked by how near it is (near, 0 the nearest): in the
// definition's directory (method in package), in a file that imports it (method via an
// import), else by the name alone (method by name only). One type is known without a
// type checker: a Go parameter's, written in the caller's signature. A method call on a
// parameter of the method's type ranks first (method of a parameter of its type), and one
// on a parameter of another type (t.Run with t *testing.T) is not a caller.
var callersSQL = `SELECT d_path, d_line, d_name, path, line, caller,
  CASE near WHEN 1 THEN 'method in package' WHEN 2 THEN 'method via an import' WHEN 3 THEN 'method by name only' ELSE how END AS how, near
FROM (SELECT *, CASE WHEN fit THEN 'method of a parameter of its type' ELSE how0 END AS how,
    CASE WHEN fit THEN 0 ELSE near0 END AS near
  FROM (SELECT d.path AS d_path, d.line AS d_line, coalesce(d.container || '.', '') || d.name AS d_name,
  cf.path, c.start_line::BIGINT AS line, coalesce(cs.container || '.', '') || coalesce(cs.name, '') AS caller,
  CASE WHEN c.resolution = 'same_file' THEN 'same_file' WHEN c.resolution = 'import' THEN 'import'
    WHEN d.container IS NULL AND c.qualifier IS NOT NULL THEN 'module path'
    WHEN d.container IS NULL THEN 'package' ELSE 'method' END AS how0,
  CASE WHEN c.resolution IN ('same_file', 'import') OR d.container IS NULL THEN 0
    WHEN ` + dirOf("cf.path") + ` = d.dir THEN 1
    WHEN di.blob_oid IS NOT NULL THEN 2
    ELSE 3 END AS near0,
  CASE WHEN d.container IS NOT NULL AND c.resolution = 'local' AND ends_with(cf.path, '.go') AND c.qualifier NOT LIKE '%.%' THEN
    ltrim(regexp_extract_all(cs.signature, '` + goParam + `', 2)[list_position(regexp_extract_all(cs.signature, '` + goParam + `', 1), c.qualifier)], '*')
    END AS ptype,
  ptype = ltrim(d.container, '*') OR ends_with(ptype, '.' || ltrim(d.container, '*')) AS fit
FROM d JOIN calls c ON c.callee = d.name JOIN f cf ON cf.oid = c.blob_oid
LEFT JOIN symbols cs ON cs.blob_oid = c.blob_oid AND cs.idx = c.caller_idx
LEFT JOIN (SELECT DISTINCT i.blob_oid, dd.dir FROM (SELECT DISTINCT dir FROM d WHERE dir <> '') dd
  JOIN imports i ON ` + importRow + ` AND ` + importOf("i.path", "dd.dir") + ` JOIN f fi ON fi.oid = i.blob_oid) di ON di.blob_oid = c.blob_oid AND di.dir = d.dir
WHERE d.kind <> 'field' AND (
  (c.resolution = 'same_file' AND c.blob_oid = d.blob_oid AND c.target_symbol_idx = d.idx)
  OR (d.container IS NULL AND c.resolution = 'import' AND d.dir <> '' AND ` + importOf("c.import_path", "d.dir") + `)
  OR (d.container IS NULL AND c.resolution = 'none' AND c.qualifier IS NULL AND ` + dirOf("cf.path") + ` = d.dir
    AND ` + `regexp_extract(cf.path, '\.[^./]*$')` + ` = ` + `regexp_extract(d.path, '\.[^./]*$')` + `)
  OR ` + rustOf("c", "cf.path") + `
  OR (d.container IS NOT NULL AND c.qualifier IS NOT NULL AND c.resolution IN ('local', 'none')
    AND ` + `regexp_extract(cf.path, '\.[^./]*$')` + ` = ` + `regexp_extract(d.path, '\.[^./]*$')` + `))) WHERE fit IS NOT FALSE)`

// goParam matches one "name Type" of a Go signature, the name in group 1 and the type's
// name (a pointer's star and a package qualifier kept, type arguments left out) in group
// 2. The names of a group (a, b T) but the last are not matched, so their type stays
// unknown.
const goParam = `[(,] ?([A-Za-z_][A-Za-z0-9_]*) (\*?[A-Za-z_][A-Za-z0-9_.]*)`

// refsSQL is the references in the tree f to a definition of d that is not a method, by
// the rules of callersSQL: one row per use, with the symbol it is in (user).
var refsSQL = `SELECT d.path AS d_path, d.line AS d_line, d.name AS d_name, rf.path, x.start_line::BIGINT AS line,
  coalesce(us.container || '.', '') || coalesce(us.name, '') AS user, x.kind
FROM d JOIN symbol_refs x ON x.name = d.name JOIN f rf ON rf.oid = x.blob_oid
LEFT JOIN symbols us ON us.blob_oid = x.blob_oid AND us.idx = x.symbol_idx
WHERE d.container IS NULL AND d.kind <> 'field' AND (
  (x.resolution = 'same_file' AND x.blob_oid = d.blob_oid AND x.target_symbol_idx = d.idx)
  OR (x.resolution = 'import' AND d.dir <> '' AND ` + importOf("x.import_path", "d.dir") + `)
  OR ` + rustOf("x", "rf.path") + `
  OR (x.resolution = 'none' AND x.qualifier IS NULL AND ` + dirOf("rf.path") + ` = d.dir
    AND ` + `regexp_extract(rf.path, '\.[^./]*$')` + ` = ` + `regexp_extract(d.path, '\.[^./]*$')` + `))`

// addUses adds callers and refs, the calls of and references to the definitions d, each
// only when asked, and rx, the Rust modules that name them, which both read.
func addUses(p *parts, callers, refs bool) {
	if callers || refs {
		p.sql("rx", rustExportsSQL)
	}
	if callers {
		p.sql("callers", callersSQL)
	}
	if refs {
		p.sql("refs", refsSQL)
	}
}

// addHistory adds v, the versions of the symbols of the name and container params in the
// changes h (at most one per commit, path, kind and container), and x, every commit of
// the paths they are in with the change it made to each: added, removed, signature,
// body, moved or touched (the file changed, the symbol did not), or NULL when the symbol
// was in neither version. paths narrows v to the paths of d.
func addHistory(p *parts, call function.BuiltinCall, onlyD bool) {
	cond, args := symbolCond("s", "h.path", call)
	narrow := ""
	if onlyD {
		narrow = ` AND h.path IN (SELECT path FROM d)`
	}
	p.sql("v", `SELECT h.pos, h.path, s.kind, s.container, s.signature, s.body_hash, s.start_line::BIGINT AS start_line, `+query.DeclLineSQL("s")+` AS line, s.end_line::BIGINT AS end_line
FROM h JOIN symbols s ON s.blob_oid = h.new_oid
WHERE `+cond+` AND s.kind <> 'field'`+narrow+`
QUALIFY row_number() OVER (PARTITION BY h.pos, h.path, s.kind, s.container ORDER BY s.start_line) = 1`, args...)
	p.sql("k", `SELECT DISTINCT path, kind, container FROM v`)
	p.sql("w", `SELECT h.commit_oid, h.pos, h.path, h.author_name, h.author_email, h.author_ts, h.subject, k.kind, k.container,
  v.signature, v.body_hash, v.start_line, v.line, v.end_line, v.pos IS NOT NULL AS present
FROM h JOIN k ON k.path = h.path
LEFT JOIN v ON v.pos = h.pos AND v.path = h.path AND v.kind = k.kind AND v.container IS NOT DISTINCT FROM k.container`)
	p.sql("x", `SELECT *, CASE
    WHEN present AND NOT coalesce(was, false) THEN 'added'
    WHEN NOT present AND coalesce(was, false) THEN 'removed'
    WHEN NOT present THEN NULL
    WHEN signature IS DISTINCT FROM old_signature THEN 'signature'
    WHEN body_hash IS DISTINCT FROM old_body THEN 'body'
    WHEN start_line IS DISTINCT FROM old_line THEN 'moved'
    ELSE 'touched' END AS change
FROM (SELECT *, lead(present) OVER o AS was, lead(signature) OVER o AS old_signature, lead(body_hash) OVER o AS old_body,
    lead(start_line) OVER o AS old_line
  FROM w WINDOW o AS (PARTITION BY path, kind, container ORDER BY pos))`)
}

// bodyAt is how many characters of a commit body a history row of a section carries,
// flattened onto the row's line; symbol_history and changes_since answer it whole (up to
// query.BodyCap).
const bodyAt = 300

// addBodies puts the bodies of the commits of the rows of the table from (its commit_oid
// column, kept by where) as the table bd.
func addBodies(p *parts, from, where string, n int) {
	p.sql("bd", query.BodySQL("SELECT commit_oid FROM "+from+" WHERE "+where, n))
}

// withBody is the text of a history row, the subject, followed by the body flattened to
// one line and cut at bodyAt (the cut marked), when the commit has one.
func withBody(subject string) string {
	flat := `regexp_replace(bd.body, '\s+', ' ', 'g')`
	return `left(` + query.HideEmailsSQL(subject) + `, 120) || CASE WHEN coalesce(bd.body, '') = '' THEN '' ELSE ' | ' || left(` + flat + `, ` + strconv.Itoa(bodyAt) +
		`) || CASE WHEN length(` + flat + `) > ` + strconv.Itoa(bodyAt) + ` THEN '` + query.BodyCut + `' ELSE '' END END`
}

// symbolHistory is symbol_history.
func symbolHistory(ctx context.Context, r *query.Repo, c git.OID, call function.BuiltinCall, p *parts) (string, []any, error) {
	if err := files(ctx, r, c, p, true, call.Args["path"]); err != nil {
		return "", nil, err
	}
	addRule(p, call)
	addHistory(p, call, false)
	addBodies(p, "x", "change IS NOT NULL", query.BodyCap)
	// A name whose pkg prefix is neither a type nor a directory answers one not_found row
	// (change not_found, the hint in subject), as explain_symbol and similar_code do.
	return `SELECT commit_oid, time, author, subject, body, path, kind, container, change, signature, line, lines, matched FROM (
SELECT pos, commit_oid, author_ts::BIGINT AS time, ` + query.HideEmailsSQL("author_name") + ` AS author, left(` + query.HideEmailsSQL("subject") + `, 200) AS subject,
  coalesce(bd.body, '') AS body, path, kind, container, change, signature, line, (end_line - start_line + 1)::BIGINT AS lines, ` + matchedSQL + ` AS matched
FROM x LEFT JOIN bd USING (commit_oid) WHERE change IS NOT NULL AND (? = 'all' OR change <> 'touched')
UNION ALL
SELECT -1, NULL::VARCHAR, NULL::BIGINT, NULL::VARCHAR, ?, NULL::VARCHAR, NULL::VARCHAR, NULL::VARCHAR, NULL::VARCHAR, 'not_found', NULL::VARCHAR, NULL::BIGINT, NULL::BIGINT, rule
FROM rule WHERE rule = 'none'
) ORDER BY pos, path, kind, container LIMIT ` + limit(call), []any{call.Args["changes"], noMatchHint(call)}, nil
}

// explainSections are the sections of explain_symbol, in answer order (the o of u).
var explainSections = []string{"definition", "doc", "caller", "callee", "reference", "test", "history", "owner", "co_change", "security"}

// listItems splits a comma or space separated list param into its items.
func listItems(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ' ' || r == '\n' || r == '\t' })
}

// sectionsOf is the sections the section param asks for: all of them when it is empty,
// else the named ones, and an error that lists the names when one is not a section.
func sectionsOf(call function.BuiltinCall) (func(...string) bool, error) {
	asked := listItems(call.Args["section"])
	for _, n := range asked {
		if !slices.Contains(explainSections, n) {
			return nil, fmt.Errorf("section is a comma-separated list of %s, not %q", strings.Join(explainSections, ", "), n)
		}
	}
	return func(names ...string) bool {
		return len(asked) == 0 || slices.ContainsFunc(names, func(n string) bool { return slices.Contains(asked, n) })
	}, nil
}

// explainSymbol is explain_symbol. A section the section param leaves out is not built:
// not its branch of u, and not the tables only it reads (the commit history for history,
// owner, co_change and security; callers and references for caller, reference and test).
func explainSymbol(ctx context.Context, r *query.Repo, c git.OID, call function.BuiltinCall, p *parts) (string, []any, error) {
	want, err := sectionsOf(call)
	if err != nil {
		return "", nil, err
	}
	hist := want("history", "owner", "co_change", "security")
	if err := files(ctx, r, c, p, hist, call.Args["path"]); err != nil {
		return "", nil, err
	}
	addRule(p, call)
	addDefinitions(p, call, 10)
	if hist {
		addHistory(p, call, true)
	}
	if want("history") {
		addBodies(p, "h", "true", query.BodyCap)
	}
	addUses(p, want("caller", "test"), want("reference", "test"))
	all := "h"
	if hist {
		// sc is the commits that changed the symbol; its co-changes are counted over the
		// whole history, not only the path the definition was looked for under.
		p.sql("sc", `SELECT DISTINCT commit_oid FROM x WHERE change IS NOT NULL AND change <> 'touched'`)
		if call.Args["path"] != "" && want("co_change") {
			ha, err := r.ChangesQuery(ctx, c, "")
			if err != nil {
				return "", nil, err
			}
			p.add("ha", ha)
			all = "ha"
		}
	}
	// Each section in one shape (section, path, line, name, detail), ranked within it.
	branches := map[string]string{
		"definition": `
  SELECT 1, 'definition', path, line, coalesce(container || '.', '') || name,
    kind || coalesce(' ' || signature, '') || ' (' || (end_line - start_line + 1) || ' lines)',
    row_number() OVER (ORDER BY kind = 'field', path, start_line) FROM d`,
		"doc": `
  SELECT 2, 'doc', path, start_line, coalesce(container || '.', '') || name, left(` + query.HideEmailsSQL("doc") + `, 500),
    row_number() OVER (ORDER BY path, start_line) FROM d WHERE doc IS NOT NULL`,
		"caller": `
  SELECT 3, 'caller', path, line, caller, how || ' call'` + ofTarget + `,
    row_number() OVER (ORDER BY near, path, line) FROM callers WHERE NOT ` + isTest("path"),
		"callee": `
  SELECT 4, 'callee', d.path, min(c.start_line)::BIGINT, coalesce(c.qualifier || '.', '') || c.callee,
    c.resolution || coalesce(' ' || c.import_path, '') || ', ' || count(*) || ' call(s)',
    row_number() OVER (ORDER BY min(c.start_line), coalesce(c.qualifier || '.', '') || c.callee)
  FROM d JOIN calls c ON c.blob_oid = d.blob_oid AND c.caller_idx = d.idx WHERE c.callee <> ''
  GROUP BY d.path, c.qualifier, c.callee, c.resolution, c.import_path`,
		"reference": `
  SELECT 5, 'reference', path, line, "user", kind || ' use'` + ofTarget + `,
    row_number() OVER (ORDER BY path, line) FROM refs WHERE NOT ` + isTest("path"),
		// A test row counts the calls and the references in the test; when it has
		// references, the calls are said apart, so section=caller,test counts call sites.
		"test": `
  SELECT 6, 'test', path, min(line), test,
    count(*) || ' use(s)' || CASE WHEN count(*) FILTER (WHERE is_call) < count(*) THEN ' (' || count(*) FILTER (WHERE is_call) || ' call(s))' ELSE '' END,
    row_number() OVER (ORDER BY min(near), path, min(line))
  FROM (SELECT path, line, caller AS test, near, true AS is_call FROM callers UNION ALL SELECT path, line, "user", 0, false FROM refs)
  WHERE ` + isTest("path") + ` GROUP BY path, test`,
		"history": `
  SELECT 7, 'history', path, line, ` + query.HideEmailsSQL("author_name") + `,
    change || ' in ' || left(commit_oid, 12) || ' at ' || strftime(to_timestamp(author_ts), '%Y-%m-%d') || ': ' || ` + withBody("subject") + `,
    row_number() OVER (ORDER BY pos, path) FROM x LEFT JOIN bd USING (commit_oid) WHERE change IS NOT NULL AND change <> 'touched'`,
		"owner": `
  SELECT 8, 'owner', NULL, NULL, ` + query.HideEmailsSQL("author_name") + `, count(DISTINCT commit_oid) || ' change(s), last ' || strftime(to_timestamp(max(author_ts)), '%Y-%m-%d'),
    row_number() OVER (ORDER BY count(DISTINCT commit_oid) DESC, max(author_ts) DESC)
  FROM x WHERE change IS NOT NULL AND change <> 'touched' GROUP BY author_name`,
		"co_change": `
  SELECT 9, 'co_change', path, NULL, NULL, n || ' of ' || (SELECT count(*) FROM sc) || ' commits that changed it',
    row_number() OVER (ORDER BY n DESC, path)
  FROM (` + query.CoChangeSQL(all, "sc", "SELECT path FROM d") + `)`,
		"security": `
  SELECT 10, 'security', NULL, NULL, coalesce(cve, advisory_id),
    coalesce(severity, 'no advisory') || CASE WHEN kev THEN ', known exploited' ELSE '' END || ', fixed in ' || left(commit_oid, 12) || ': ' || left(` + query.HideEmailsSQL("subject") + `, 120),
    row_number() OVER (ORDER BY kev DESC, rank DESC, author_time DESC, commit_oid)
  FROM (` + fixesSQL("SELECT commit_oid FROM sc") + `)`,
	}
	u := `
  SELECT 0 AS o, 'not_found' AS section, NULL::VARCHAR AS path, NULL::BIGINT AS line, ? AS name,
    CASE WHEN (SELECT rule FROM rule) = 'none' THEN ? ELSE ? END AS detail, 1 AS rn
  WHERE NOT EXISTS (SELECT 1 FROM d)`
	for _, n := range explainSections {
		if want(n) {
			u += "\n  UNION ALL" + branches[n]
		}
	}
	p.sql("u", u, call.Args["name"], noMatchHint(call), noSymbolHint(c))
	return cut(call, ", "+matchedSQL+" AS matched"), nil, nil
}

// cut is the final query of a sectioned answer u (o, section, path, line, name, detail,
// rn), with the columns extra (an expression list led by a comma) after the five: the first limit rows of each section, and after a section cut short one more row,
// whose name is the section and whose detail says how many rows were left out. A row
// with rn 0 or less is always kept and not counted.
func cut(call function.BuiltinCall, extra string) string {
	n := limit(call)
	return `SELECT section, path, line, name, detail` + extra + ` FROM (
  SELECT o, rn, section, path, line, name, detail FROM u WHERE rn <= ` + n + `
  UNION ALL
  SELECT o, ` + n + ` + 1, 'more', NULL, NULL, section, (count(*) - ` + n + `) || ' more of ' || count(*) || '; raise limit to see them'
  FROM u WHERE rn > 0 GROUP BY o, section HAVING count(*) > ` + n + `
) ORDER BY o, rn`
}

// similarCode is similar_code.
func similarCode(ctx context.Context, r *query.Repo, c git.OID, call function.BuiltinCall, p *parts) (string, []any, error) {
	if err := files(ctx, r, c, p, false, ""); err != nil {
		return "", nil, err
	}
	addRule(p, call)
	cond, args := nameMatch(call)
	// t is the one function or method compared, as explain_symbol orders definitions.
	addSymbols(p, "t", `FROM f JOIN symbols s ON s.blob_oid = f.oid WHERE s.kind IN ('function', 'method') AND `+cond+`
QUALIFY row_number() OVER (ORDER BY `+isTest("f.path")+`, f.path, s.start_line) = 1`, args...)
	// tc is the names it calls; o the other functions and methods of its language.
	p.sql("tc", `SELECT DISTINCT coalesce(c.qualifier || '.', '') || c.callee AS k FROM t JOIN calls c ON c.blob_oid = t.blob_oid AND c.caller_idx = t.idx WHERE c.callee <> ''`)
	p.sql("o", `SELECT f.path, s.blob_oid, s.idx, s.name, s.container, s.start_line::BIGINT AS start_line, s.name_line, s.end_line::BIGINT AS end_line, s.body_hash, s.signature
FROM f JOIN symbols s ON s.blob_oid = f.oid, t
WHERE s.kind IN ('function', 'method') AND `+extOf("f.path")+` = `+extOf("t.path")+` AND NOT (s.blob_oid = t.blob_oid AND s.idx = t.idx)`)
	// shared is the candidates that call at least one of the names, with their own count.
	p.sql("shared", `SELECT o.blob_oid, o.idx, count(DISTINCT tc.k) AS shared FROM o
JOIN calls c ON c.blob_oid = o.blob_oid AND c.caller_idx = o.idx JOIN tc ON tc.k = coalesce(c.qualifier || '.', '') || c.callee
GROUP BY o.blob_oid, o.idx`)
	p.sql("own", `SELECT c.blob_oid, c.caller_idx AS idx, count(DISTINCT coalesce(c.qualifier || '.', '') || c.callee) AS n
FROM calls c JOIN shared s ON s.blob_oid = c.blob_oid AND s.idx = c.caller_idx WHERE c.callee <> '' GROUP BY 1, 2`)
	min := strconv.Itoa(call.Int("min_score"))
	p.sql("res", `SELECT path, line, name, container, lines, match, score, same_signature, shared_calls FROM (
  SELECT o.path, `+query.DeclLineSQL("o")+` AS line, o.name, o.container, (o.end_line - o.start_line + 1)::BIGINT AS lines,
    CASE WHEN o.body_hash = t.body_hash THEN 'exact' ELSE 'calls' END AS match,
    CASE WHEN o.body_hash = t.body_hash THEN 1.0
      ELSE coalesce(sh.shared, 0) / (tn.n + coalesce(own.n, 0) - coalesce(sh.shared, 0))::DOUBLE END AS score,
    o.signature IS NOT DISTINCT FROM t.signature AS same_signature, coalesce(sh.shared, 0)::BIGINT AS shared_calls
  FROM o CROSS JOIN t CROSS JOIN (SELECT count(*) AS n FROM tc) tn
  LEFT JOIN shared sh ON sh.blob_oid = o.blob_oid AND sh.idx = o.idx
  LEFT JOIN own ON own.blob_oid = o.blob_oid AND own.idx = o.idx
  WHERE o.body_hash = t.body_hash OR (sh.shared IS NOT NULL AND tn.n >= 3))
WHERE match = 'exact' OR score * 100 >= `+min+`
ORDER BY score DESC, same_signature DESC, path, line LIMIT `+limit(call))
	// An answer with no match says why in one row: the definition compared (match none,
	// shared_calls the names it calls), or not_found.
	return `SELECT path, line, name, container, lines, match, score, same_signature, shared_calls, ` + matchedSQL + ` AS matched FROM (
  SELECT 0 AS o, * FROM res
  UNION ALL
  SELECT 1, t.path, t.line, t.name, t.container, (t.end_line - t.start_line + 1)::BIGINT, 'none', NULL, NULL, (SELECT count(*) FROM tc)
  FROM t WHERE NOT EXISTS (SELECT 1 FROM res)
  UNION ALL
  SELECT 2, NULL, NULL, CASE WHEN (SELECT rule FROM rule) = 'none' THEN ? ELSE ? END, NULL, NULL, 'not_found', NULL, NULL, NULL WHERE NOT EXISTS (SELECT 1 FROM t)
) ORDER BY o, score DESC, same_signature DESC, path, line`, []any{noMatchHint(call), call.Args["name"]}, nil
}

// maxImpactRanges is the most changed ranges impact reads: a diff past it is refused,
// since an answer to it would be most of the tree.
const maxImpactRanges = 2000

// lineRange is a changed range of a path, in the old side's lines; a whole file is 0 to
// maxLine.
type lineRange struct {
	path   string
	lo, hi int
}

// maxLine is past the last line of any file.
const maxLine = 1 << 31

// changedRanges reads the changed ranges of a unified diff, against its old side: each
// hunk gives the lines it removes or inserts at, context left out. A new file counts
// whole at its new path, so its directory's tests and co-changes still answer.
func changedRanges(diff string) ([]lineRange, error) {
	var out []lineRange
	var path string
	old, lo, hi := 0, 0, 0
	flush := func() {
		if path != "" && hi > 0 {
			out = append(out, lineRange{path, lo, hi})
		}
		lo, hi = 0, 0
	}
	mark := func(a, b int) {
		if a < 1 {
			a = 1
		}
		if hi == 0 || a < lo {
			lo = a
		}
		if b > hi {
			hi = b
		}
	}
	sc := bufio.NewScanner(strings.NewReader(diff))
	sc.Buffer(make([]byte, 64*1024), 16<<20)
	var newPath string
	for sc.Scan() {
		line := sc.Text()
		switch {
		case strings.HasPrefix(line, "--- "):
			flush()
			path = diffPath(line[4:], "a/")
		case strings.HasPrefix(line, "+++ "):
			newPath = diffPath(line[4:], "b/")
			if path == "" && newPath != "" {
				// A new file: no old side.
				out = append(out, lineRange{newPath, 0, maxLine})
			}
		case strings.HasPrefix(line, "@@ "):
			flush()
			var a, b, cc, d int
			if _, err := fmt.Sscanf(hunkOld(line), "-%d,%d +%d,%d", &a, &b, &cc, &d); err != nil {
				if _, err := fmt.Sscanf(hunkOld(line), "-%d", &a); err != nil {
					return nil, status.Errorf(codes.InvalidArgument, "diff: a hunk header %q does not parse", line)
				}
			}
			old = a
			if b == 0 && strings.HasPrefix(hunkOld(line), fmt.Sprintf("-%d,0", a)) {
				old = a + 1 // an insertion after line a
			}
		case strings.HasPrefix(line, "-"):
			if path != "" {
				mark(old, old)
			}
			old++
		case strings.HasPrefix(line, "+"):
			if path != "" {
				mark(old-1, old)
			}
		case strings.HasPrefix(line, " "):
			old++
		}
		if len(out) > maxImpactRanges {
			return nil, status.Errorf(codes.InvalidArgument, "diff: more than %d changed ranges; give fewer paths", maxImpactRanges)
		}
	}
	flush()
	if err := sc.Err(); err != nil {
		return nil, status.Errorf(codes.InvalidArgument, "diff: %v", err)
	}
	return out, nil
}

// hunkOld is the ranges of a hunk header "@@ -a,b +c,d @@ ...": "-a,b +c,d".
func hunkOld(line string) string {
	s := strings.TrimPrefix(line, "@@ ")
	if i := strings.Index(s, " @@"); i >= 0 {
		s = s[:i]
	}
	return s
}

// diffPath is the path of a --- or +++ line without its a/ or b/ prefix and any tab and
// time after it; "" for /dev/null.
func diffPath(s, prefix string) string {
	if i := strings.IndexByte(s, '\t'); i >= 0 {
		s = s[:i]
	}
	s = strings.Trim(strings.TrimSpace(s), `"`)
	if s == "/dev/null" {
		return ""
	}
	return strings.TrimPrefix(s, prefix)
}

// The targets of a change (addChange).
const (
	targetRanges = iota // the changed lines of a diff, or whole files from paths
	targetPath          // every file at or under the path param
	targetSymbol        // the definitions of the name param
)

// addChange adds what a change reaches, for impact, explain_change and relevant_tests:
// chg (path, lo, hi), the changed lines; d, the symbols they change; callers and refs of
// d; touched, the first-parent commits that changed a path of chg; and f and h (files).
// The target is the diff and the paths when given, else the definitions of the name param
// (the symbol's own lines are the change), else every file at or under the path param.
func addChange(ctx context.Context, r *query.Repo, c git.OID, call function.BuiltinCall, p *parts) (int, error) {
	ranges, err := changedRanges(call.Args["diff"])
	if err != nil {
		return 0, err
	}
	for _, path := range listItems(call.Args["paths"]) {
		if path = strings.Trim(path, "/"); path != "" {
			ranges = append(ranges, lineRange{path, 0, maxLine})
		}
	}
	target := targetRanges
	switch {
	case len(ranges) > 0:
	case call.Args["name"] != "":
		target = targetSymbol
	case strings.Trim(call.Args["path"], "/") != "":
		target = targetPath
	default:
		return 0, status.Error(codes.InvalidArgument, "give a diff, paths, a name or a path")
	}
	if len(ranges) > maxImpactRanges {
		return 0, status.Errorf(codes.InvalidArgument, "more than %d changed ranges; give fewer paths", maxImpactRanges)
	}
	if err := files(ctx, r, c, p, true, ""); err != nil {
		return 0, err
	}
	switch target {
	case targetSymbol:
		addRule(p, call)
		addDefinitions(p, call, 10)
		p.sql("chg", `SELECT DISTINCT path, start_line AS lo, end_line AS hi FROM d`)
	default:
		if target == targetPath {
			path := strings.Trim(call.Args["path"], "/")
			p.sql("chg", `SELECT path, 0::BIGINT AS lo, ?::BIGINT AS hi FROM f WHERE path = ? OR starts_with(path, ? || '/')`, int64(maxLine), path, path)
		} else {
			values := make([]string, len(ranges))
			var args []any
			for i, g := range ranges {
				values[i] = "(?::VARCHAR, ?::BIGINT, ?::BIGINT)"
				args = append(args, g.path, g.lo, g.hi)
			}
			p.sql("chg", `SELECT * FROM (VALUES `+strings.Join(values, ", ")+`) v(path, lo, hi)`, args...)
		}
		// d is the changed symbols: each declaration a range overlaps, fields left to their type.
		addSymbols(p, "d", `FROM chg JOIN f ON f.path = chg.path JOIN symbols s ON s.blob_oid = f.oid
WHERE s.kind <> 'field' AND s.start_line <= chg.hi AND s.end_line >= chg.lo
QUALIFY row_number() OVER (PARTITION BY s.blob_oid, s.idx, f.path ORDER BY chg.lo) = 1`)
	}
	addUses(p, true, true)
	p.sql("touched", `SELECT DISTINCT h.commit_oid FROM h WHERE h.path IN (SELECT path FROM chg)`)
	return target, nil
}

// notFound is the not_found section (o 0) of a change target, and its args: the name
// matches no definition, the path no file, or a path of the diff or paths is not in the
// tree.
func notFound(c git.OID, call function.BuiltinCall, target int) (string, []any) {
	switch target {
	case targetSymbol:
		return `SELECT 0 AS o, 'not_found' AS section, NULL::VARCHAR AS path, NULL::BIGINT AS line, ?::VARCHAR AS name,
    CASE WHEN (SELECT rule FROM rule) = 'none' THEN ? ELSE ? END AS detail, 1 AS rn
  WHERE NOT EXISTS (SELECT 1 FROM d)`, []any{call.Args["name"], noMatchHint(call), noSymbolHint(c)}
	case targetPath:
		return `SELECT 0 AS o, 'not_found' AS section, ?::VARCHAR AS path, NULL::BIGINT AS line, NULL::VARCHAR AS name,
    'no file at or under this path at the commit' AS detail, 1 AS rn WHERE NOT EXISTS (SELECT 1 FROM chg)`, []any{strings.Trim(call.Args["path"], "/")}
	}
	return `SELECT 0 AS o, 'not_found' AS section, path, NULL::BIGINT AS line, NULL::VARCHAR AS name, 'no such file at the commit' AS detail,
    row_number() OVER (ORDER BY path) AS rn FROM (SELECT DISTINCT path FROM chg WHERE path NOT IN (SELECT path FROM f))`, nil
}

// changeSections adds u, the sectioned answer of a change (addChange): not_found, the
// changed symbols, their callers (outside the changed files, unless the target is a
// symbol), the tests that reach them, the co-changed files and, when explain, the
// commits that changed these files (history) and their authors (owner).
func changeSections(c git.OID, call function.BuiltinCall, p *parts, target int, explain bool) {
	nf, args := notFound(c, call, target)
	// The tests of a changed directory that reach no changed symbol come after the ones that
	// do (a directory can hold 19 test files of which 2 reach the change), or not at all.
	sameDir := ""
	if call.Args["tests"] != "direct" {
		sameDir = `
    UNION ALL SELECT f.path, 'in a changed directory' FROM f WHERE ` + dirOf("f.path") + ` IN (SELECT ` + dirOf("path") + ` FROM chg)`
	}
	callers := "callers WHERE path NOT IN (SELECT path FROM chg)"
	if target == targetSymbol {
		callers = "callers"
	}
	sql := nf + `
  UNION ALL
  SELECT 1, 'symbol', path, line, coalesce(container || '.', '') || name,
    kind || coalesce(' ' || signature, ''), row_number() OVER (ORDER BY path, start_line) FROM d
  UNION ALL
  SELECT 2, 'caller', path, line, caller, how || ' call'` + ofTarget + `,
    row_number() OVER (ORDER BY near, ` + isTest("path") + `, path, line)
  FROM ` + callers + `
  UNION ALL
  SELECT 3, 'test', path, NULL, NULL, string_agg(DISTINCT why, ', ' ORDER BY why),
    row_number() OVER (ORDER BY bool_or(why <> 'in a changed directory') DESC, path)
  FROM (SELECT path, 'calls ' || d_name AS why FROM callers UNION ALL SELECT path, 'uses ' || d_name FROM refs` + sameDir + `)
  WHERE ` + isTest("path") + ` GROUP BY path
  UNION ALL
  SELECT 4, 'co_change', path, NULL, NULL, n || ' of ' || (SELECT count(*) FROM touched) || ' commits that changed these',
    row_number() OVER (ORDER BY n DESC, path)
  FROM (` + query.CoChangeSQL("h", "touched", "SELECT path FROM chg") + `)`
	if explain {
		addBodies(p, "h", "path IN (SELECT path FROM chg)", query.BodyCap)
		sql += `
  UNION ALL
  SELECT 5, 'history', min(path), NULL, ` + query.HideEmailsSQL("author_name") + `,
    left(commit_oid, 12) || ' at ' || strftime(to_timestamp(author_ts), '%Y-%m-%d') || ': ' || ` + withBody("subject") + `,
    row_number() OVER (ORDER BY pos) FROM h LEFT JOIN bd USING (commit_oid) WHERE path IN (SELECT path FROM chg) GROUP BY commit_oid, pos, author_name, author_ts, subject, bd.body
  UNION ALL
  SELECT 6, 'owner', NULL, NULL, ` + query.HideEmailsSQL("author_name") + `,
    count(DISTINCT commit_oid) || ' change(s), last ' || strftime(to_timestamp(max(author_ts)), '%Y-%m-%d') ||
    CASE WHEN count(*) OVER () = 1 THEN ', the only author' ELSE '' END,
    row_number() OVER (ORDER BY count(DISTINCT commit_oid) DESC, max(author_ts) DESC)
  FROM h WHERE path IN (SELECT path FROM chg) GROUP BY author_name`
	}
	p.sql("u", sql, args...)
}

// impact is impact.
func impact(ctx context.Context, r *query.Repo, c git.OID, call function.BuiltinCall, p *parts) (string, []any, error) {
	target, err := addChange(ctx, r, c, call, p)
	if err != nil {
		return "", nil, err
	}
	changeSections(c, call, p, target, false)
	return cut(call, ""), nil, nil
}

// explainChange is explain_change: explain_symbol for a name alone, else the impact of
// the change with the history and the owners of the files it changes.
func explainChange(ctx context.Context, r *query.Repo, c git.OID, call function.BuiltinCall, p *parts) (string, []any, error) {
	if call.Args["name"] != "" && call.Args["diff"] == "" && call.Args["paths"] == "" {
		return explainSymbol(ctx, r, c, call, p)
	}
	target, err := addChange(ctx, r, c, call, p)
	if err != nil {
		return "", nil, err
	}
	changeSections(c, call, p, target, true)
	return cut(call, ", NULL::VARCHAR AS matched"), nil, nil
}

// testCommand is the SQL of the command that runs test (a column, may be NULL or empty)
// in the test file path: go test for Go, pytest for Python, NULL for the rest.
func testCommand(path, test string) string {
	return `CASE WHEN ends_with(` + path + `, '_test.go') THEN 'go test ./' || ` + dirOf(path) + ` ||
    CASE WHEN regexp_matches(coalesce(` + test + `, ''), '^(Test|Fuzz|Example)[A-Za-z0-9_]*$') THEN ' -run ''^' || ` + test + ` || '$''' ELSE '' END
  WHEN ends_with(` + path + `, '.py') THEN 'pytest ' || ` + path + ` || CASE WHEN coalesce(` + test + `, '') <> '' THEN '::' || replace(` + test + `, '.', '::') ELSE '' END
  END`
}

// relevantTests is relevant_tests: the tests that call or use what a change reaches,
// nearest first, then the other test files in the changed directories.
func relevantTests(ctx context.Context, r *query.Repo, c git.OID, call function.BuiltinCall, p *parts) (string, []any, error) {
	target, err := addChange(ctx, r, c, call, p)
	if err != nil {
		return "", nil, err
	}
	nf, args := notFound(c, call, target)
	p.sql("nf", nf, args...)
	p.sql("linked", `SELECT path, min(line)::BIGINT AS line, nullif(test, '') AS test, string_agg(DISTINCT why, ', ' ORDER BY why) AS why, min(near) AS near
FROM (SELECT path, line, caller AS test, 'calls ' || d_name AS why, near FROM callers
  UNION ALL SELECT path, line, "user", 'uses ' || d_name, 0 FROM refs)
WHERE `+isTest("path")+` GROUP BY path, test`)
	return `SELECT path, line, test, why, command FROM (
  SELECT 0 AS o, 0 AS near, path, NULL::BIGINT AS line, name AS test, 'not_found: ' || detail AS why, NULL::VARCHAR AS command FROM nf
  UNION ALL
  SELECT 1, near, path, line, test, why, ` + testCommand("path", "test") + ` FROM linked
  UNION ALL
  SELECT 2, 99, f.path, NULL, NULL, 'in the directory of the change', ` + testCommand("f.path", "NULL::VARCHAR") + `
  FROM f WHERE ` + isTest("f.path") + ` AND ` + dirOf("f.path") + ` IN (SELECT ` + dirOf("path") + ` FROM chg)
    AND f.path NOT IN (SELECT path FROM linked)
) ORDER BY o, near, path, line NULLS FIRST LIMIT ` + limit(call), nil, nil
}
