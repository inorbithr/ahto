package source

import (
	"bufio"
	"context"
	"crypto/sha256"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/inorbithr/ahto/src/adapters/duckdb"
	"github.com/inorbithr/ahto/src/filerole"
	"github.com/inorbithr/ahto/src/function"
	"github.com/inorbithr/ahto/src/git"
	lrucache "github.com/inorbithr/ahto/src/internal/lru"
	"github.com/inorbithr/ahto/src/query"
	"github.com/inorbithr/ahto/src/testcmd"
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
	explainParams := append(slices.Clone(nameParams), sectionParam, sectionLimit(20))
	explainParams[0].Description = "up to 8 names, separated by commas or spaces, or one name that has them in it, as the title of a test; each " + explainParams[0].Description
	// changeParams are the params of a change (addChange): a diff or paths, else a name, else a path.
	changeParams := append([]function.Param{
		{Name: "diff", Type: function.ParamString, Description: "a unified diff, as git diff prints it"},
		{Name: "paths", Type: function.ParamString, Description: "changed paths, separated by commas or spaces"},
		{Name: "name", Type: function.ParamString, Description: "with no diff and no paths: the symbol to change, as explain_symbol takes it"},
	}, nameParams[1], function.Param{Name: "path", Type: function.ParamPath,
		Description: "with a name, the directory or file its definition is under; alone, the directory or file to change"})
	return append([]function.Builtin{
		s.lake(function.Builtin{
			Name: "explain_symbol", Title: "Explain a symbol", Category: function.CategoryQuality, Pure: true, Version: s.explainVersion,
			FileText: codeAsked,
			Description: "Everything about a symbol in one answer, or about up to 8 at once (name \"Parse, Counts\"): its definitions (kind, container, signature), doc, callers, callees, references, the tests that reach it and " +
				"the CVE or GHSA fixes among its commits (security). Ask by section for its history, owners and the files changed with it (co_change), for the lines of its definitions (code), or for a type's methods and fields (member). " +
				"The section column says which; each section has at most limit rows, and a section cut short ends with a more row. A method call is matched by name and ranked by how near it is (detail says how). " +
				"A caller or reference detail ends with \"of Name at path:line\" only when the name has several definitions. A name the tree does not define answers one not_found row; a not_read row says that files of the newest commit are still being read. " +
				"section names the sections to answer and skips the rest (section=caller,test counts the call sites).",
			Tags:    []string{"agent", "symbol", "callers", "callees", "definition", "owners", "tests", "co-change", "security", "members", "methods"},
			Params:  explainParams,
			Columns: append(append([]function.Col{}, sectionCols...), matchedCol),
		}, s.explain),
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
			Name: "similar_code", Title: "Similar code", Category: function.CategoryQuality, Pure: true, Version: s.comingVersion,
			Description: "The functions and methods most like one: the same body whitespace aside (match exact, score 1), or calling mostly the same things " +
				"(match calls, score the Jaccard overlap of the called names). Use it to find the other copies before fixing one. " +
				"Only an exact copy is looked for when the definition calls fewer than 3 names. An answer with no match is one row: the definition compared " +
				"(match none, shared_calls the names it calls), or match not_found when the tree has no function or method of the name (not_read while files of the commit are still being read).",
			Tags: []string{"agent", "duplicate", "clone", "similar", "refactor"},
			Params: append(append([]function.Param{}, nameParams...),
				function.Param{Name: "min_score", Type: function.ParamInt, Default: "50", Min: 1, Max: 100, Description: "the least overlap of called names, in percent"},
				limitParam(50)),
			Columns: []function.Col{pathCol, {Name: "line", Type: function.Int, Description: "the line the name is declared on, after any doc comment"}, {Name: "name", Type: function.Text, Description: "the symbol's name"},
				{Name: "container", Type: function.Text, Description: "the receiver type or class of a method; empty for a function"}, {Name: "lines", Type: function.Int, Description: "lines of the function, its doc comment included"}, {Name: "match", Type: function.Text, Description: "exact (same body), calls (calls the same names), none or not_found"},
				{Name: "score", Type: function.Float, Description: "1 for an exact copy, else the overlap of the called names, 0 to 1"}, {Name: "same_signature", Type: function.Bool, Description: "whether it has the same signature as the definition compared"}, {Name: "shared_calls", Type: function.Int, Description: "how many of the called names it calls too"}, matchedCol},
		}, agentQuery(similarCode)),
		s.lake(function.Builtin{
			Name: "impact", Title: "Impact of a change", Category: function.CategoryQuality, Pure: true, Version: s.comingVersion,
			Description: "The blast radius of a change, from a unified diff (git diff), a list of paths, a symbol name or a directory: the symbols it changes, their callers, " +
				"the tests that reach them (the ones that call or use a changed symbol first, then the other tests in a changed directory), and the files usually changed with these. The diff is read against the commit (its old side); a path without a diff counts as changed whole. " +
				"name and path are read only when there is no diff and no paths: a name is the change of its definitions, a path alone every file at or under it. " +
				"Each section has at most limit rows; a section cut short ends with a more row that says how many were left out. A caller detail ends with \"of Name at path:line\" only when several symbols match. " +
				"With signatures=yes a symbol row also carries signature and exported, so a caller can pick targets without parsing the file again; by default those two columns are empty, which keeps the answer fast.",
			Tags: []string{"agent", "diff", "blast-radius", "review", "tests", "co-change"},
			Params: append(append(append([]function.Param{}, changeParams...), function.Param{Name: "tests", Type: function.ParamChoice, Choices: []string{"all", "direct"}, Default: "all",
				Description: "all lists the tests that call or use a changed symbol first, then the other tests in a changed directory; direct lists only the first"},
				function.Param{Name: "signatures", Type: function.ParamChoice, Choices: []string{"no", "yes"}, Default: "no",
					Description: "yes fills signature and exported on the symbol rows (it reads the declaration lines from the file text); no leaves them empty"}), sectionLimit(50)),
			Columns: append(append([]function.Col{}, sectionCols...),
				function.Col{Name: "signature", Type: function.Text, Description: "symbol rows: the declaration as written up to its body, for example func (s *Server) Open(ctx context.Context, name string) (*Engine, error); the declaration line alone for a type; empty on other rows"},
				function.Col{Name: "exported", Type: function.Bool, Description: "symbol rows: whether the symbol is visible outside its file or package by its language's rule (Go upper-case first letter, TypeScript and JavaScript export or default export); empty on other rows"}),
		}, agentQuery(impact)),
		s.lake(function.Builtin{
			Name: "explain_change", Title: "Explain a change", Category: function.CategoryQuality, Pure: true, Version: func(repo string) string { return s.feedsVersion(repo) + "\x00" + s.comingVersion(repo) },
			Description: "Call it before changing code. For a symbol name alone it is explain_symbol: the definition, callers, callees, tests, history, owners, co-changes and security fixes. " +
				"For a diff, paths or a directory it is impact (changed symbols, callers, tests, co-changes) plus the commits that changed these files (history) and their authors (owner; " +
				"detail says the only author when there is one). Each section has at most limit rows; a section cut short ends with a more row. " +
				"To ask for some sections of a symbol only, call explain_symbol with section.",
			Tags:    []string{"agent", "change", "symbol", "callers", "tests", "history", "owners", "co-change", "blast-radius"},
			Params:  append(append([]function.Param{}, changeParams...), sectionLimit(20)),
			Columns: append(append([]function.Col{}, sectionCols...), matchedCol),
		}, agentQuery(explainChange)),
		s.lake(function.Builtin{
			Name: "relevant_tests", Title: "Relevant tests", Category: function.CategoryQuality, Pure: true, Version: s.comingVersion,
			Description: "The tests to run for a change (a diff, paths, a symbol name or a directory, read as impact reads them): the tests that call or use a changed symbol, nearest first (may call: only the name says so), " +
				"then the other test files in the changed directories. command is the line that runs it: go test, pytest, cargo test (with --manifest-path of the nearest Cargo.toml), or cd <package> && npx vitest run or npx jest on the test file (with -t '<title>' when the test is an it() or test() title that is plain words), gradle test --tests or mvn test -Dtest for Java and Kotlin, dotnet test --filter for C#, ctest -R for C and C++ (each from the nearest build file); only when the package shows its runner, and a name that is not plain words adds no filter; empty for other languages or when unsure. Rust tests inside src (mod tests, #[test]) and calls from tests/*.rs into another crate's src count.",
			Tags: []string{"agent", "tests", "change", "diff", "blast-radius", "review"},
			Params: append(append([]function.Param{}, changeParams...), limitParam(200),
				function.Param{Name: "reaches", Type: function.ParamChoice, Choices: []string{"no", "yes"}, Default: "no",
					Description: "yes: fill the reaches column"}),
			Columns: []function.Col{pathCol,
				{Name: "line", Type: function.Int, Description: "the first line in the file that calls or uses the change; empty for a test file taken from the directory"},
				{Name: "test", Type: function.Text, Description: "the test function that calls or uses the change; empty when none is known"},
				{Name: "why", Type: function.Text, Description: "why the test is listed: calls or uses a changed symbol, or in the directory of the change; not_found: and a hint when nothing matched"},
				{Name: "command", Type: function.Text, Description: "the go test, pytest, cargo test, npx vitest/jest, gradle, mvn, dotnet test or ctest line that runs it; empty for other languages"},
				{Name: "reaches", Type: function.Text, Description: "with reaches=yes, the changed files whose symbols this test calls or uses, one per line; empty for a test taken from the directory"}},
		}, agentQuery(relevantTests)),
	}, s.runTools()...)
}

// sectionCols are the columns of a sectioned answer (cut).
var sectionCols = []function.Col{{Name: "section", Type: function.Text, Description: "which part of the answer the row is in; more says how many rows a section left out"}, {Name: "path", Type: function.Text, Description: "the file the row is about"}, {Name: "line", Type: function.Int, Description: "the line the row is about"},
	{Name: "name", Type: function.Text, Description: "the item the row is about"}, {Name: "detail", Type: function.Text, Description: "the row's value or explanation"}}

// sectionParam is explain_symbol's section param (sectionsOf checks it).
var sectionParam = function.Param{Name: "section", Type: function.ParamString,
	Description: "only these sections, separated by commas (" + strings.Join(explainSections, ", ") + "); empty answers all but " + strings.Join(askedSections, ", ") + " (all: every one); code adds the definitions' lines"}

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
	tables  []query.HeadTable
	names   []string
	ctes    []string
	args    []any
	release []func()
	// ordered keeps explain_symbol's o and rn in the answer, to order it among others'.
	ordered bool
	// unread says which files are not parsed yet, empty when all are.
	unread string
	// decls are the definitions whose lines section code asks for.
	decls []codeDecl
	// defs are the rows readDefs reads, when they were read for several names at once (readAllDefs).
	defs [][]any
}

// add puts n as the table name.
func (p *parts) add(name string, n query.Named) {
	p.names = append(p.names, name)
	p.ctes = append(p.ctes, n.SQL)
	p.args = append(p.args, n.Args...)
	if n.Release != nil {
		p.release = append(p.release, n.Release)
	}
}

// kept says that p reads the table of the name from what is kept of the commit.
func (p *parts) kept(name string) bool {
	return slices.ContainsFunc(p.tables, func(t query.HeadTable) bool { return t.Table == name })
}

// head puts the tables that follow from the files alone, those not kept for this commit.
func (p *parts) head(tables []query.KeepTable) {
	for _, t := range tables {
		if !p.kept(t.Table) {
			p.sql(t.Table, t.SQL)
		}
	}
}

// sql puts the query sel as the table name.
func (p *parts) sql(name, sel string, args ...any) { p.add(name, query.Named{SQL: sel, Args: args}) }

// has says whether a part is named name.
func (p *parts) has(name string) bool { return slices.Contains(p.names, name) }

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
		if err := r.IndexNear(ctx, c); err != nil {
			return query.Named{}, err
		}
		p := &parts{tables: r.HeadTables(c), unread: unreadHint(ctx, r, c)}
		sel, args, err := build(ctx, r, c, call, p)
		if err != nil {
			p.free()
			return query.Named{}, err
		}
		return query.Named{SQL: p.with(sel), Args: append(p.args, args...), Release: p.free}, nil
	}
}

// with is the parts as the CTEs of the query sel. A part that the later parts and sel
// name more than once is materialized: computed once, not once per use (explain_symbol's
// sections read d, callers, refs and x from several branches of one union).
func (p *parts) with(sel string) string {
	var b strings.Builder
	b.WriteString("WITH ")
	// The narrowed tables come first, each under its table's name, so the text of every
	// query reads them in place of the tables. Only those the query names are added.
	sep := ""
	for _, t := range p.tables {
		if wordUses(sel, t.Table, 1) == 0 && !slices.ContainsFunc(p.ctes, func(c string) bool { return wordUses(c, t.Table, 1) > 0 }) {
			continue
		}
		b.WriteString(sep + t.Table + " AS NOT MATERIALIZED (SELECT * FROM " + t.From + " t)")
		sep = ",\n"
	}
	if sep == "" && len(p.names) == 0 {
		return sel
	}
	for i, name := range p.names {
		if i > 0 || sep != "" {
			b.WriteString(",\n")
		}
		b.WriteString(name)
		uses := wordUses(sel, name, 2)
		for _, later := range p.ctes[i+1:] {
			if uses > 1 {
				break
			}
			uses += wordUses(later, name, 2-uses)
		}
		if uses > 1 {
			b.WriteString(" AS MATERIALIZED (")
		} else {
			b.WriteString(" AS (")
		}
		b.WriteString(p.ctes[i])
		b.WriteString(")")
	}
	b.WriteString("\n")
	b.WriteString(sel)
	return b.String()
}

// wordUses is how many times name occurs in s as a whole word (not inside a longer
// identifier), counting up to max.
func wordUses(s, name string, max int) int {
	n := 0
	for i := 0; n < max; {
		j := strings.Index(s[i:], name)
		if j < 0 {
			break
		}
		j += i
		end := j + len(name)
		if (j == 0 || !identByte(s[j-1])) && (end == len(s) || !identByte(s[end])) {
			n++
		}
		i = end
	}
	return n
}

func identByte(c byte) bool {
	return c == '_' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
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

// The Rust module helpers are the query package's, the same the lazy derive (Repo.rustRows) reads.
var (
	dirOf      = query.DirOf
	extOf      = query.ExtOf
	srcRoot    = query.SrcRoot
	modKey     = query.ModKey
	pathHead   = query.PathHead
	pathRest   = query.PathRest
	modAt      = query.ModAt
	rustUseMod = query.RustUseMod
)

const importRow = query.ImportRow

// rustExportsSQL is rx: for each definition of d that is a Rust item outside a type, the
// modules that name it (mk): the module it is in, and each module that re-exports it
// with a use of it (pub use coop::consume_budget in task/mod.rs), through any chain of
// them. A use is read from the imports table, which does not say whether it is pub, so a
// private use of the name in a module counts too; a call through that module path would
// not compile, so nothing is lost. A use is a re-export when the path it names, read as
// Rust reads it (crate::, self::, super:: or relative to the module it is in), is a module
// that names the definition. A glob use (use a::*) re-exports all of a. A module that uses
// a module (use crate::index;) also names that module's items under it (a::index), which is
// how a call reads them through use super::*: one step, outside the recursion.
var rustExportsSQL = `WITH RECURSIVE ux AS (
  SELECT name, src, up FROM rsu WHERE name = '*' OR item AND name IN (SELECT name FROM d)
), r(blob_oid, idx, mk) AS (
  SELECT d.blob_oid, d.idx, unnest([` + modKey("d.path") + `, ` + modKey("mounts.at") + `])
  FROM d LEFT JOIN mounts ON mounts.path = d.path
  WHERE d.container IS NULL AND d.kind <> 'field' AND ` + extOf("d.path") + ` IN (` + filerole.ExtsSQL(filerole.RustExts) + `)
  UNION
  SELECT r.blob_oid, r.idx, u.src
  FROM r JOIN d ON d.blob_oid = r.blob_oid AND d.idx = r.idx JOIN ux u ON u.name = d.name OR u.name = '*'
  WHERE u.up = r.mk
) SELECT * FROM r
UNION
SELECT r.blob_oid, r.idx, u.src || '/' || u.name FROM r JOIN rsu u ON u.target = r.mk WHERE u.name NOT IN ('', '*', '_')`

// rustTables is what the Rust rules read of the files alone, whatever the question, so the tables of a
// head are kept (keepHead). rsu is the uses of the Rust files: the module each is in (src), the module it
// names (target), the module the used item is in (up), and whether it names an item by its own name (item).
// Reading them took most of the time of a name in a tree with some Rust (2026-12-29).
var rustTables = []query.KeepTable{
	{Table: "rsu", SQL: `SELECT DISTINCT i.name, i.alias IS NULL AND i.path LIKE '%::%' AS item, ` + modKey("fi.path") + ` AS src,
  ` + rustUseMod("fi.path", "i.path") + ` AS target,
  ` + rustUseMod("fi.path", "(CASE WHEN i.name = '*' THEN i.path ELSE regexp_replace(i.path, '::[^:]*$', '') END)") + ` AS up
FROM imports i JOIN f fi ON fi.oid = i.blob_oid
WHERE ` + extOf("fi.path") + ` IN (` + filerole.ExtsSQL(filerole.RustExts) + `) AND ` + importRow},
	{Table: "crates", SQL: cratesSQL},
}

// cratesSQL is crates: the package name of each Cargo.toml (dir, with a trailing slash and
// empty at the root, and cn, the name with - for _), so a test that names its crate by the
// package name (use foo_bar::add) reaches a crate whose folder is named otherwise, or that
// is at the root of the repository. blob_contents may not hold the file; then it has no row.
const cratesSQL = `SELECT regexp_replace(f.path, '[^/]*$', '') AS dir,
  replace(regexp_extract(c.text, '(?m)^\s*name\s*=\s*"([^"]+)"', 1), '_', '-') AS cn
FROM f JOIN blob_contents c ON c.blob_oid = f.oid WHERE f.path = 'Cargo.toml' OR ends_with(f.path, '/Cargo.toml')`

// rustOf is the SQL that says the call or reference row x, in the file at path col, names
// the definition d (a Rust item outside a type) through a module path: written whole
// (tokio::task::coop::consume_budget(), qualifier tokio::task::coop), through a module
// imported (use tokio::task; task::consume_budget()), by the name imported (use
// tokio::task::coop::consume_budget), or through a glob use its scope sees (use super::*,
// use crate::a::*; the parser lists them in import_path of an unresolved call). The path
// starts at crate or at the name of the crate d is in (tokio, written tokio_util for the
// directory tokio-util), and its module names d, or re-exports it (rx).
func rustOf(x, col string) string {
	mod := `(CASE WHEN ` + x + `.resolution = 'import' AND ` + x + `.qualifier IS NULL THEN regexp_replace(` + x + `.import_path, '::[^:]*$', '')
      WHEN ` + x + `.resolution = 'import' THEN ` + x + `.import_path || CASE WHEN ` + pathRest(x+".qualifier") + ` = '' THEN '' ELSE '::' || ` + pathRest(x+".qualifier") + ` END
      WHEN ` + x + `.resolution = 'none' THEN ` + x + `.qualifier END)`
	root := srcRoot("d.path")
	// crate says the path p starts in the crate d is in.
	crate := func(p string) string {
		return `(` + pathHead(p) + ` = 'crate' AND ` + srcRoot(col) + ` = ` + root + `
      OR replace(` + pathHead(p) + `, '_', '-') = regexp_extract(` + root + `, '([^/]+)/src$', 1)
      OR replace(` + pathHead(p) + `, '_', '-') IN (SELECT cn FROM crates WHERE crates.dir = regexp_replace(` + root + `, 'src$', '')))`
	}
	// A path from self or super is in import_path whole, as read from the file's own module;
	// mod is whole too.
	glob := `(g.g || CASE WHEN ` + x + `.resolution = 'import' OR ` + x + `.qualifier IS NULL OR ` + pathHead(x+".qualifier") + ` IN ('self', 'super') THEN '' ELSE '::' || ` + x + `.qualifier END)`
	named := func(mk string) string {
		return `EXISTS (SELECT 1 FROM rx WHERE rx.blob_oid = d.blob_oid AND rx.idx = d.idx AND rx.mk = ` + mk + `)`
	}
	return `(d.container IS NULL AND ` + extOf(col) + ` IN (` + filerole.ExtsSQL(filerole.RustExts) + `) AND ` + extOf("d.path") + ` IN (` + filerole.ExtsSQL(filerole.RustExts) + `) AND ` + root + ` <> ''
    AND (` + mod + ` IS NOT NULL AND ` + crate(mod) + `
      AND ` + named(modAt(root, mod)) + `
    OR (` + x + `.resolution = 'none' AND ` + x + `.import_path IS NOT NULL OR ` + x + `.resolution = 'import' AND ` + pathHead(x+".import_path") + ` IN ('self', 'super')) AND EXISTS (
      SELECT 1 FROM (SELECT unnest(string_split(CASE ` + x + `.resolution WHEN 'import' THEN ` + mod + ` ELSE ` + x + `.import_path END, ',')) AS g) g
      LEFT JOIN mounts ON mounts.path = ` + col + ` AND starts_with(g.g, 'super')
      JOIN rx ON rx.blob_oid = d.blob_oid AND rx.idx = d.idx
      WHERE CASE WHEN ` + pathHead("g.g") + ` IN ('self', 'super') THEN rx.mk = ` + rustUseMod("coalesce(mounts.at, "+col+")", glob) + `
        ELSE ` + crate(glob) + ` AND rx.mk = ` + modAt(root, glob) + ` END)))`
}

// relImportOf is the SQL that says the call or reference row x, in the file at path col,
// names the definition d through a relative import of a JS or TS file (import { f } from
// './a', '../lib/a.js', or a folder with an index file): the import path is resolved against
// the folder of col, one level up for each ../, and compared with d's path without its
// extension or with d's folder. A test written in JS or TS imports what it tests, so without
// this a test is never a caller of a function in another file.
func relImportOf(x, col string) string {
	// The parser writes the import path of a name as <module>#<name>; the module is what resolves.
	ip := `regexp_replace(` + x + `.import_path, '#.*$', '')`
	target := relPath(`regexp_replace(`+ip+`, '`+filerole.JSExtRegexp+`$', '')`, col)
	return `(d.container IS NULL AND ` + x + `.resolution = 'import' AND starts_with(` + ip + `, '.')
    AND ` + extOf("d.path") + ` IN (` + filerole.JSExtsSQL + `) AND ` + extOf(col) + ` IN (` + filerole.JSExtsSQL + `)
    AND (` + target + ` = regexp_replace(d.path, '\.[^./]+$', '') OR ` + target + ` = d.dir))`
}

// swiftOf is the SQL that says the call or reference row x, in the file at path col, names
// the definition d (a Swift item outside a type) by its bare name within one Swift module.
// Swift files import modules, not files, so a module's files see each other from any
// folder, and its tests (Tests/<M>Tests) see Sources/<M> with @testable import. A module
// is read from the Swift Package Manager layout; outside it only the rule of one folder
// (useOf) applies. Visibility is not read: a fileprivate name can match from another file.
func swiftOf(x, col string) string {
	exts := filerole.ExtsSQL(filerole.SwiftExts)
	def := `regexp_extract(d.path, '^((.*/)?Sources/[^/]+)/', 1)`
	use := `regexp_replace(regexp_extract(` + col + `, '^((.*/)?(Sources/[^/]+|Tests/[^/]+Tests))/', 1), 'Tests/([^/]+)Tests$', 'Sources/\1')`
	return `(d.container IS NULL AND ` + x + `.resolution = 'none' AND ` + x + `.qualifier IS NULL
    AND ` + extOf("d.path") + ` IN (` + exts + `) AND ` + extOf(col) + ` IN (` + exts + `)
    AND ` + def + ` <> '' AND ` + use + ` = ` + def + `)`
}

// dartReachSQL is dx: which Dart files see which definitions of d (target, a file of d),
// and how: u is the file that uses, name the one name shown ('*' for all) and alias the
// import prefix, empty for none. A file sees what its library imports, what those files
// export (through any chain) and their parts, and the other files of its own library
// (part, part of). A uri is relative to the file, or package:<name>/ and then a path under
// lib of the pubspec.yaml of that name (the folder's name when the lake does not hold the
// file's text). r starts at the files of d and goes back to who exports them, so that it
// never walks what the tree exports elsewhere. hide is not read, so a hidden name can still match.
var dartReachSQL = `WITH RECURSIVE df AS (
  SELECT path, oid FROM f WHERE ` + extOf("path") + ` IN (` + filerole.ExtsSQL(filerole.DartExts) + `)
), dp AS (
  SELECT regexp_replace(f.path, '[^/]*$', '') AS dir,
    coalesce(nullif(regexp_extract(c.text, '(?m)^name:[ \t]*["'']?([A-Za-z0-9_]+)', 1), ''), regexp_extract(f.path, '([^/]+)/[^/]+$', 1)) AS name
  FROM f LEFT JOIN blob_contents c ON c.blob_oid = f.oid WHERE f.path = 'pubspec.yaml' OR ends_with(f.path, '/pubspec.yaml')
), di AS (
  SELECT df.path AS src, i.kind, i.name, coalesce(i.alias, '') AS alias, i.path AS uri
  FROM df JOIN imports i ON i.blob_oid = df.oid
), ed AS (
  SELECT di.src, t.path AS dst, di.kind, di.name, di.alias
  FROM di JOIN df t ON t.path = ` + relPath("di.uri", "di.src") + ` WHERE NOT contains(di.uri, ':')
  UNION ALL
  SELECT di.src, t.path, di.kind, di.name, di.alias
  FROM di JOIN dp ON dp.name = regexp_extract(di.uri, '^package:([^/]+)/', 1)
    JOIN df t ON t.path = dp.dir || 'lib/' || regexp_extract(di.uri, '^package:[^/]+/(.*)$', 1)
), lp AS (
  SELECT src AS lib, dst AS part FROM ed WHERE kind = 'part'
  UNION SELECT dst, src FROM ed WHERE kind = 'part_of'
), nx AS (
  SELECT src, dst FROM ed WHERE kind = 'export' UNION SELECT lib, part FROM lp
), r(entry, target) AS (
  SELECT path, path FROM d WHERE path IN (SELECT path FROM df)
  UNION
  SELECT nx.src, r.target FROM r JOIN nx ON nx.dst = r.entry
), iu AS (
  SELECT src AS u, dst AS entry, name, alias FROM ed WHERE kind IS NULL
  UNION ALL
  SELECT lp.part, ed.dst, ed.name, ed.alias FROM lp JOIN ed ON ed.src = lp.lib AND ed.kind IS NULL
), lm AS (
  SELECT lib, part AS file FROM lp UNION SELECT lib, lib FROM lp
), dx AS (
  SELECT iu.u, r.target, iu.name, iu.alias FROM iu JOIN r ON r.entry = iu.entry
  UNION
  SELECT a.file, b.file, '*', '' FROM lm a JOIN lm b ON b.lib = a.lib AND b.file <> a.file
) SELECT * FROM dx WHERE target IN (SELECT path FROM d)`

// dartOf is the SQL that says the call or reference row x, in the file at path col, names
// the Dart definition d through an import, export or part (dx), or is a call of a member
// through the type's name where that name was imported (show, or behind a prefix).
func dartOf(x, col string) string {
	exts := filerole.ExtsSQL(filerole.DartExts)
	return `(` + extOf("d.path") + ` IN (` + exts + `) AND ` + extOf(col) + ` IN (` + exts + `) AND (
    d.container IS NULL AND ` + x + `.resolution IN ('none', 'import')
      AND EXISTS (SELECT 1 FROM dx WHERE dx.u = ` + col + ` AND dx.target = d.path AND (dx.name = '*' OR dx.name = d.name) AND dx.alias = coalesce(` + x + `.qualifier, ''))
    OR d.container IS NOT NULL AND ` + x + `.resolution = 'import'
      AND (` + x + `.qualifier = d.container OR ends_with(` + x + `.qualifier, '.' || d.container))))`
}

// relPath is the SQL of the path that the relative path p names from the file at path col,
// one folder up for each ../.
func relPath(p, col string) string {
	dir := `(CASE WHEN ` + dirOf(col) + ` = '' THEN []::VARCHAR[] ELSE string_split(` + dirOf(col) + `, '/') END)`
	ups := `((length(` + p + `) - length(replace(` + p + `, '../', ''))) // 3)`
	rest := `regexp_replace(` + p + `, '^(\./|\.\./)+', '')`
	return `array_to_string(list_concat(list_slice(` + dir + `, 1, greatest(0, len(` + dir + `) - ` + ups + `)), [` + rest + `]), '/')`
}

// useOf is the SQL that says the call or reference row x, in the file at path col, names
// the definition d outside a method's own rule, by the rules callers and references share:
// in the same file (the parser resolved it), through an import of d's directory, or by
// a bare name in d's own directory and language (one package; not in Dart, where a file sees
// its neighbour only through an import). The JS, Rust, Swift and Dart
// rules (relImportOf, rustOf, swiftOf, dartOf) are added as branches of the site queries (langBranches).
func useOf(x, col string) string {
	return `((` + x + `.resolution = 'same_file' AND ` + x + `.blob_oid = d.blob_oid AND ` + x + `.target_symbol_idx = d.idx)
  OR (d.container IS NULL AND ` + x + `.resolution = 'import' AND d.dir <> '' AND ` + importOf(x+".import_path", "d.dir") + `)
  OR (d.container IS NULL AND ` + x + `.resolution = 'none' AND ` + x + `.qualifier IS NULL AND ` + dirOf(col) + ` = d.dir
    AND ` + extOf(col) + ` = ` + extOf("d.path") + ` AND ` + extOf(col) + ` NOT IN (` + filerole.ExtsSQL(filerole.DartExts) + `)))`
}

// isTest is the SQL that says a path column is a test file, by the common conventions.
func isTest(col string) string {
	return `regexp_matches(` + col + `, '` + filerole.TestFilePattern + `')`
}

// isTestFile is isTest plus, when poly, Rust integration tests (tests/<file>.rs), for relevant_tests
// only: its list of tests. explain_symbol and impact keep isTest, so their answers do not change.
// A tree with no .rs file (poly false) cannot hold one, so it keeps the narrower, cheaper test.
func isTestFile(col string, poly bool) string {
	if !poly {
		return isTest(col)
	}
	return `(` + isTest(col) + ` OR regexp_matches(` + col + `, '` + filerole.RustIntegrationTest + `'))`
}

// symbolCols are the columns of a definition table, read from symbols s in the tree f;
// addSymbols adds line, the line of the declaration itself (a function's func line),
// since start_line counts from the doc comment.
var symbolCols = `f.path, ` + dirOf("f.path") + ` AS dir, s.blob_oid, s.idx, s.kind, s.name, s.container,
  s.start_line::BIGINT AS start_line, s.name_line, s.end_line::BIGINT AS end_line, s.signature, s.body_hash, s.doc, s.exported`

// nsymCols is the columns of symbols that nsym (addRule) keeps: those symbolCols and
// DeclLineSQL read.
const nsymCols = `blob_oid, idx, kind, name, container, start_line, name_line, end_line, signature, body_hash, doc, exported`

// addSymbols adds name, the definitions SELECT symbolCols from (a FROM, WHERE and QUALIFY
// clause over f and symbols s, or nsym s for a name) with line: the line after the last
// line of the definition's doc comment, else start_line. The line comes from
// query.DeclLineSQL, the same expression every other declaration view uses.
// outside says that code outside the definition's directory can name it: Go lets a name that
// does not start with a capital be used only in its own package, which is its directory.
func addSymbols(p *parts, name, from string, args ...any) {
	p.sql(name+"_s", `SELECT `+symbolCols+` `+from, args...)
	// _dc reads the doc comments of the rows of _s that have no name_line only (query.DocEndSQL).
	p.sql(name+"_dc", query.DocEndSQL(`SELECT blob_oid, idx FROM `+name+`_s WHERE name_line IS NULL`))
	p.sql(name, `SELECT ds.path, ds.dir, ds.blob_oid, ds.idx, ds.kind, ds.name, ds.container, ds.start_line,
  `+query.DeclLineFromSQL("ds", "dc.l")+` AS line, ds.end_line, ds.signature, ds.body_hash, ds.doc, ds.exported,
  NOT `+filerole.EndsWith("ds.path", filerole.GoExts)+` OR regexp_matches(ds.name, '^\p{Lu}') AS outside
FROM `+name+`_s ds LEFT JOIN `+name+`_dc dc ON dc.blob_oid = ds.blob_oid AND dc.symbol_idx = ds.idx`)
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
	if s := name + container; !utf8.ValidString(s) || strings.Contains(s, "\x00") {
		return "", "", false, status.Error(codes.InvalidArgument, "name and container are UTF-8 text without a zero byte")
	}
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
//
// It adds nsym first: the symbols of the bare name in the files of f. The parts of a name
// (rule, the definitions d or t) read nsym, not symbols, so the table, sorted by blob and
// not by name, is read for the name once per query instead of once per part. At the head,
// nsym reads only the head files that declare the name (query.Repo.HeadUses): those files'
// symbols first, which reads a few row groups of the table, then the name among them.
// Elsewhere it scans the table for the name.
func addRule(p *parts, r *query.Repo, c git.OID, call function.BuiltinCall) {
	name, container, fromName, _ := symbolName(call)
	if h := usesOfName(r, c, name)(query.UseSymbols); h.ok {
		p.sql("nsb", `SELECT `+nsymCols+` FROM symbols WHERE true`+h.in("blob_oid"))
		p.sql("nsym", `SELECT * FROM nsb WHERE name = ?`, name)
	} else {
		p.sql("nsym", `SELECT `+nsymCols+` FROM symbols WHERE name = ?`, name)
	}
	if !fromName {
		how := "name"
		if container != "" {
			how = "container"
		}
		p.sql("rule", `SELECT ? AS rule`, how)
		return
	}
	scope, scopeArgs := inPath("f.path", call)
	const from = `SELECT 1 FROM f JOIN nsym s ON s.blob_oid = f.oid WHERE s.name = ? AND `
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

// unreadHint says that files of the commit c, or of a newer head that c answers for, are not parsed
// yet; it is empty when all are. It also says that a newer commit is being fetched. A count that fails says nothing: the question is still answered.
func unreadHint(ctx context.Context, r *query.Repo, c git.OID) string {
	if h, ok := r.Held(); ok && h.Commit == c {
		return fmt.Sprintf("%d file(s) of the newest commit %s are still being read and this answer is from commit %s; ask again in a moment", h.Files, short(h.Newest), short(c))
	}
	if n, err := r.Unread(ctx, c, parsedSources()); err == nil && n > 0 {
		return fmt.Sprintf("%d file(s) of commit %s are not read yet, so names, callers and references can be missing; ask again in a moment", n, short(c))
	}
	if next := r.Fetching(ctx, c); next != "" {
		return fmt.Sprintf("the newer commit %s is being fetched and this answer is from commit %s; ask again in a moment", short(next), short(c))
	}
	return ""
}

// nameRow is the first section (o 0) of an answer about a name, and its args: not_found when the
// tree has no definition of it, and not_read, with or without one, while files are not parsed yet.
// unless is notFound's.
func nameRow(c git.OID, call function.BuiltinCall, unless, unread string) (string, []any) {
	const cols = ` AS section, NULL::VARCHAR AS path, NULL::BIGINT AS line, ?::VARCHAR AS name, CASE WHEN `
	if unread != "" {
		return `SELECT 0 AS o, 'not_read'` + cols + `EXISTS (SELECT 1 FROM d) THEN ? ELSE ? END AS detail, 1 AS rn`,
			[]any{call.Args["name"], unread, "no symbol of this name yet: " + unread}
	}
	if unless != "" {
		unless = " AND NOT (" + unless + ")"
	}
	return `SELECT 0 AS o, 'not_found'` + cols + `(SELECT rule FROM rule) = 'none' THEN ? ELSE ? END AS detail, 1 AS rn
  WHERE NOT EXISTS (SELECT 1 FROM d)` + unless, []any{call.Args["name"], noMatchHint(call), noSymbolHint(c)}
}

func short(c git.OID) string { return c.String()[:min(12, len(c))] }

// The ORDER BY tails the agent tools share, one definition each, so two tools never order
// the same rows differently (#820, #823, #842).

// symbolKeys breaks ties between definition rows after the path: position, name, container
// and index in the file. prefix is the table alias ("s." or "").
func symbolKeys(prefix string) string {
	return prefix + "start_line, " + prefix + "name, " + prefix + "container, " + prefix + "idx"
}

// nearByName is the near of a call that only the name links to the definition.
const nearByName = "3"

// whyCalls is why a test is listed for a call of table t (callers or cc) that is as near as the
// column near says: a call that only the name links is a guess, and says so.
func whyCalls(t, near string) string {
	return "CASE WHEN " + t + near + " = " + nearByName + " THEN 'may call ' || " + t + "d_name || ' (by name only)' ELSE 'calls ' || " + t + "d_name END"
}

// callerKeys breaks ties between caller rows, after near (explain_change puts test code last
// between the two).
const callerKeys = `path, line, caller, how, d_path, d_line, d_name`

// ownerKeys ranks authors: most changes, then latest change, then name.
const ownerKeys = `count(DISTINCT commit_oid) DESC, max(author_ts) DESC, author_name`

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
// tree f, read from nsym (addRule): at most max, code before tests and declarations
// before fields.
func addDefinitions(p *parts, call function.BuiltinCall, max int) {
	cond, args := nameMatch(call)
	addSymbols(p, "d", `FROM f JOIN nsym s ON s.blob_oid = f.oid WHERE `+cond+`
QUALIFY row_number() OVER (ORDER BY s.kind = 'field', `+isTest("f.path")+`, f.path, `+symbolKeys("s.")+`) <= `+strconv.Itoa(max), args...)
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
// on a parameter of another type (t.Run with t *testing.T) is not a caller. A Swift
// receiver is read before this, in callSitesSQL (swiftCalls). A Go method whose name is not
// exported can be called only from its own directory (its package), so a call of the name
// from another one is not a caller (goReach).
var callersSQL = `SELECT d_path, d_line, d_name, path, line, caller, ckind,
  CASE near WHEN 1 THEN 'method in package' WHEN 2 THEN 'method via an import' WHEN 3 THEN 'method by name only' ELSE how END AS how, near, start_byte
FROM (SELECT *, CASE WHEN fit THEN 'method of a parameter of its type' ELSE how0 END AS how,
    CASE WHEN fit THEN 0 ELSE near0 END AS near
  FROM (SELECT cc.*, coalesce(us.container || '.', '') || coalesce(us.name, '') AS caller, us.kind AS ckind,
  CASE WHEN d_container IS NOT NULL AND resolution = 'local' AND ` + filerole.EndsWith("path", filerole.GoExts) + ` AND qualifier NOT LIKE '%.%' THEN
    ltrim(regexp_extract_all(us.signature, '` + goParam + `', 2)[list_position(regexp_extract_all(us.signature, '` + goParam + `', 1), qualifier)], '*')
    END AS ptype,
  ptype = ltrim(d_container, '*') OR ends_with(ptype, '.' || ltrim(d_container, '*')) AS fit
FROM cc LEFT JOIN us ON us.blob_oid = cc.blob_oid AND us.idx = cc.caller_idx) WHERE fit IS NOT FALSE)`

// siteCols are the columns a rule reads of a call or a reference.
const siteCols = `blob_oid, start_line, start_byte, qualifier, import_path, resolution, target_symbol_idx`

// callSitesSQL is cc, the call sites callersSQL reads before it names the function each is
// in: the symbols are looked up only in the files of these calls (us), not joined whole.
// di, the files that import a definition's directory, only matters to a method (near0 is
// 0 for anything else), so it reads the imports of methods' directories only. A name
// (nameIs) is the one name every row of d has, written into the query as a constant.
// A tree with Swift files adds Type(...) and then reads what a Swift receiver says
// (swiftCalls) over all of these rows.
func callSitesSQL(l langs, name string, h headBlobs) string {
	// Swift's rules also read the name the call is by and what the source says of a local's type.
	var callee string
	if l.sw {
		callee = " c.callee, c.receiver_type,"
	}
	called := "c.callee"
	if l.rs {
		called = query.DefinedName("c", "callee")
	}
	sel := func(calls, imports, on, filter, where string) string {
		return `SELECT d.path AS d_path, d.line AS d_line, coalesce(d.container || '.', '') || d.name AS d_name,
  d.container AS d_container, cf.path, c.start_line::BIGINT AS line, c.start_byte, c.blob_oid, c.caller_idx, c.qualifier, c.resolution,` + callee + `
  CASE WHEN c.resolution = 'same_file' THEN 'same_file' WHEN c.resolution = 'import' THEN 'import'
    WHEN d.container IS NULL AND c.qualifier IS NOT NULL THEN 'module path'
    WHEN d.container IS NULL THEN 'package' ELSE 'method' END AS how0,
  CASE WHEN c.resolution IN ('same_file', 'import') OR d.container IS NULL THEN 0
    WHEN ` + dirOf("cf.path") + ` = d.dir THEN 1
    WHEN di.blob_oid IS NOT NULL THEN 2
    ELSE 3 END AS near0
FROM d JOIN ` + calls + ` c ON ` + called + ` = ` + on + ` JOIN f cf ON cf.oid = c.blob_oid
LEFT JOIN (SELECT DISTINCT i.blob_oid, dd.dir FROM (SELECT DISTINCT dir FROM d WHERE dir <> '' AND container IS NOT NULL) dd
  JOIN ` + imports + ` i ON ` + importRow + ` AND ` + importOf("i.path", "dd.dir") + ` JOIN f fi ON fi.oid = i.blob_oid) di ON di.blob_oid = c.blob_oid AND di.dir = d.dir
WHERE d.kind <> 'field'` + filter + ` AND ` + where
	}
	named := nameIs(called, name) + h.in("c.blob_oid")
	calls, imports, with := "calls", "imports", ""
	if name != "" {
		// Each rule of a language is a branch of its own over the same calls, so they are read once,
		// and so are the imports of their files: a Swift name read both six and three times.
		calls, imports, named, with = "cn", "im", "", `WITH cn AS MATERIALIZED (SELECT `+siteCols+`, callee, caller_idx, receiver_type FROM calls c
  WHERE c.blob_oid IN (SELECT oid FROM f)`+named+`),
im AS MATERIALIZED (SELECT blob_oid, path, kind FROM imports WHERE blob_oid IN (SELECT blob_oid FROM cn))
`
	}
	byName := func(where string) string { return sel(calls, imports, "d.name", named, where) }
	base := `(` + useOf("c", "cf.path") + `
  OR (d.container IS NOT NULL AND c.qualifier IS NOT NULL AND c.resolution IN ('local', 'none')
    AND ` + extOf("cf.path") + ` = ` + extOf("d.path") + ` AND ` + goReach("cf.path") + `))`
	out := byName(base) + langBranches(byName, "c", "cf.path", base, l)
	if !l.sw {
		return with + out
	}
	// Type(...) calls an init of Type. The call names the type, not init, so this branch
	// reads every call of the tree: the head uses of the name do not hold it.
	if name == "" || name == "init" {
		out += "\nUNION ALL\n" + sel("calls", "imports", "d.container", "", swiftConstructs())
	}
	out += "\nUNION ALL\n" + byName(swiftBareCalls())
	return with + swiftCalls(out)
}

// goReach is the SQL that says a call in the file at path col can name the method d by the
// rule of the language (d.outside, which addSymbols works out once for each definition).
func goReach(col string) string {
	return `(d.outside OR ` + dirOf(col) + ` = d.dir)`
}

// swiftConstructs is the rule of Type(...): a call by the name of a type the tree declares
// (swt, of addSwiftCalls), with no receiver or a module's, is a call of that type's init.
// Its rows are told from the others by their callee, which swiftCalls reads in how0.
func swiftConstructs() string {
	exts := filerole.ExtsSQL(filerole.SwiftExts)
	return `d.name = 'init' AND d.kind = 'method' AND ` + extOf("d.path") + ` IN (` + exts + `) AND ` + extOf("cf.path") + ` IN (` + exts + `)
  AND c.resolution IN ('none', 'same_file') AND (c.qualifier IS NULL OR regexp_matches(c.qualifier, '(^|\.)\p{Lu}[^.]*$'))
  AND d.container IN (SELECT name FROM swt)`
}

// swiftBareCalls is the rule of a method called with no receiver from another file: the caller is
// a member of the method's type, an extension's too, or of a class that inherits from it (a
// helper in an extension of XCTestCase, called in a test case).
func swiftBareCalls() string {
	exts := filerole.ExtsSQL(filerole.SwiftExts)
	return `d.kind = 'method' AND d.name <> 'init' AND ` + extOf("d.path") + ` IN (` + exts + `) AND ` + extOf("cf.path") + ` IN (` + exts + `)
  AND c.resolution = 'none' AND c.qualifier IS NULL
  AND (c.blob_oid, c.caller_idx, d.container, d.name) IN (SELECT blob_oid, idx, name, method FROM swr WHERE bare)`
}

// swiftLevels is how many classes up swr follows an inheritance clause. The end also stops a
// cycle, which names alone can make.
const swiftLevels = "6"

// addSwiftCalls adds the tables swiftCalls reads: sws, the symbols of the Swift files of
// the tree, scanned once for all of them; swv, its capitalised value names; swt, the types
// it declares; swm, the members of types in the files that may call (h); swe, the names in
// the inheritance clause (the references before the first member) of every class; swa, the
// names each type of swm inherits from, by level, over swe: the class in the type's own file, or
// for an extension of a class of another file, the class of that name; swr, the types a member
// reaches a method of d through, its own (level 0) and its parents. A level above the first
// counts only when no nearer one declares the method: nearest from the own type (bare), and
// from the parent (sup), which can have the type's own name in another module.
func addSwiftCalls(p *parts, h headBlobs) {
	p.head(swiftTables)
	p.sql("swv", `SELECT DISTINCT name FROM sws WHERE kind IN ('variable', 'constant', 'field') AND regexp_matches(name, '^\p{Lu}')`)
	p.sql("swt", `SELECT DISTINCT name FROM sws WHERE kind IN ('type', 'struct')`)
	p.sql("swm", `SELECT blob_oid, idx, container, signature FROM sws WHERE container IS NOT NULL`+h.in("blob_oid"))
	p.sql("swa", `WITH RECURSIVE a(blob_oid, container, name, lvl) AS (
  SELECT DISTINCT m.blob_oid, m.container, e.parent, 1 FROM (SELECT DISTINCT m.blob_oid, m.container, k.name IS NOT NULL AS own FROM swm m
    LEFT JOIN sws k ON k.blob_oid = m.blob_oid AND k.name = m.container AND k.kind = 'type') m
  JOIN swe e ON e.child = m.container AND (e.blob_oid = m.blob_oid OR NOT m.own)
  UNION SELECT a.blob_oid, a.container, e.parent, a.lvl + 1 FROM a JOIN (SELECT DISTINCT child, parent FROM swe) e ON e.child = a.name WHERE a.lvl < `+swiftLevels+`)
SELECT blob_oid, container, name, min(lvl) AS lvl FROM a GROUP BY ALL`)
	p.sql("swr", `SELECT p.blob_oid, p.idx, p.name, s.name AS method, p.lvl,
  p.lvl <= 1 OR p.lvl = min(p.lvl) OVER w AS bare, p.up = 1 OR p.up = min(p.up) OVER w AS sup
FROM (SELECT blob_oid, idx, name, min(lvl) AS lvl, min(lvl) FILTER (WHERE lvl > 0) AS up FROM (
    SELECT blob_oid, idx, container AS name, 0 AS lvl FROM swm
    UNION ALL SELECT m.blob_oid, m.idx, a.name, a.lvl FROM swm m JOIN swa a ON a.blob_oid = m.blob_oid AND a.container = m.container)
  GROUP BY ALL) p
JOIN (SELECT DISTINCT container, name FROM sws WHERE container IS NOT NULL AND name IN (SELECT name FROM d)) s ON s.container = p.name
WINDOW w AS (PARTITION BY p.blob_oid, p.idx, s.name)`)
	addSwiftValues(p, h)
}

// swiftTables is what the Swift rules read of the files alone, whatever the question, so the tables
// of a head are kept (keepHead): sws, swe and swc. Reading them took most of the time of a Swift name (2026-12-29).
var swiftTables = []query.KeepTable{
	{Table: "sws", SQL: `SELECT blob_oid, idx, kind, name, container, start_byte, end_byte, name_start_byte, signature FROM symbols
WHERE blob_oid IN (SELECT oid FROM f WHERE ` + extOf("path") + ` IN (` + filerole.ExtsSQL(filerole.SwiftExts) + `))`},
	{Table: "swe", SQL: `SELECT DISTINCT k.blob_oid, k.name AS child, x.name AS parent FROM (
  SELECT blob_oid, idx, kind, name, least(end_byte, coalesce(first_value(start_byte) OVER (
    PARTITION BY blob_oid ORDER BY start_byte RANGE BETWEEN 1 FOLLOWING AND UNBOUNDED FOLLOWING), end_byte)) AS body FROM sws) k
  JOIN symbol_refs x ON x.blob_oid = k.blob_oid AND x.symbol_idx = k.idx AND x.start_byte < k.body WHERE k.kind = 'type'`},
	// The type written after a property, or of its initial value; n is how often its type declares the name.
	{Table: "swc", SQL: `WITH k AS MATERIALIZED (SELECT blob_oid, container, name, name_start_byte + strlen(name) AS at, end_byte,
    count(*) OVER (PARTITION BY container, name) AS n FROM sws
  WHERE kind IN ('field', 'constant') AND container IS NOT NULL)
SELECT k.container, k.name, k.n, x.name AS ty FROM k JOIN symbol_refs x ON x.blob_oid = k.blob_oid AND x.start_byte = k.at + 2
  WHERE x.kind = 'type' AND NOT EXISTS (FROM symbol_refs y WHERE y.blob_oid = x.blob_oid AND y.start_byte = x.end_byte + 1 AND y.qualifier IS NOT NULL)
UNION ALL SELECT k.container, k.name, k.n, c.callee FROM k JOIN calls c ON c.blob_oid = k.blob_oid AND c.start_byte = k.at + 3 AND c.end_byte = k.end_byte
  WHERE c.qualifier IS NULL`},
}

// importTable is the imports of the head's files, by file: who imports a directory is asked for every
// method, and a query found them by reading the imports of the whole repository's history.
var importTable = []query.KeepTable{{Table: "imports", Max: 1 << 18,
	SQL: "SELECT * FROM imports WHERE blob_oid IN (SELECT oid FROM f) ORDER BY blob_oid"}}

// keepHead keeps the tables of r's head that the rules of its languages read.
func keepHead(ctx context.Context, r *query.Repo) error {
	return r.KeepTables(ctx, query.KeepSet{Tables: importTable}, query.KeepSet{Exts: filerole.SwiftExts, Tables: swiftTables}, query.KeepSet{Exts: filerole.RustExts, Tables: rustTables})
}

// swiftParam matches one "name: Type" of a Swift signature, the name in group 1 and the type's in
// group 2, optional or not. A list, a closure, a generic or a nested type does not match.
const swiftParam = `(\w+): (?:inout )?(\p{Lu}\w*)[?!]?(?:[,)]| =)`

// addSwiftValues adds what the lake says of a value's type: swu, the type that declares a method
// of d for a value of type ty: ty, or the nearest one it inherits from; swp, the properties of
// those types, the type written right after the name (own: Lines) or as the initial value
// (own = Lines(...)), told by where that use starts; swl, the ones a member of a type can name,
// its own and inherited. A property that is declared twice counts only with one type for both,
// and one of a nested type (Lines.Mode, two references side by side) has no type here. swg, the
// type that make() returns, for the functions a local value of these calls is made by, one row
// for each type that declares one and one with no container for those outside any; it is empty when
// they do not all return one plain type. swf, the one a member of a type calls by that name: its
// own, or the nearest inherited.
func addSwiftValues(p *parts, h headBlobs) {
	p.sql("swu", `WITH RECURSIVE a(ty, name, lvl) AS (SELECT DISTINCT child, parent, 1 FROM swe
  UNION SELECT a.ty, e.parent, a.lvl + 1 FROM a JOIN (SELECT DISTINCT child, parent FROM swe) e ON e.child = a.name WHERE a.lvl < `+swiftLevels+`),
s AS (SELECT DISTINCT container, name FROM sws WHERE container IS NOT NULL AND name IN (SELECT name FROM d))
SELECT ty, name, method, min(lvl) AS lvl FROM (SELECT container AS ty, container AS name, name AS method, 0 AS lvl FROM s
  UNION ALL SELECT a.ty, a.name, s.name, a.lvl FROM a JOIN s ON s.container = a.name)
GROUP BY ty, name, method QUALIFY min(lvl) = min(min(lvl)) OVER (PARTITION BY ty, method)`)
	p.sql("swp", `SELECT container, name, any_value(ty) AS ty FROM swc WHERE ty IN (SELECT ty FROM swu)
GROUP BY container, name, n HAVING count(DISTINCT ty) = 1 AND count(*) = n`)
	p.sql("swl", `SELECT c.blob_oid, c.container, v.name, arg_min(v.ty, c.lvl) AS ty FROM (
  SELECT DISTINCT blob_oid, container, container AS name, 0 AS lvl FROM swm UNION ALL SELECT blob_oid, container, name, lvl FROM swa) c
JOIN swp v ON v.container = c.name GROUP BY c.blob_oid, c.container, v.name`)
	p.sql("swg", `SELECT container, name || '()' AS make, CASE WHEN count(DISTINCT ty) = 1 AND count(ty) = count(*) THEN any_value(ty) ELSE '' END AS ty
FROM (SELECT coalesce(container, '') AS container, name, nullif(regexp_extract(signature, '->\s*(\p{Lu}\w*)[?!]?$', 1), '') AS ty FROM sws
  WHERE kind IN ('function', 'method') AND name || '()' IN (SELECT c.receiver_type FROM calls c WHERE c.callee IN (SELECT name FROM d)`+h.in("c.blob_oid")+`))
GROUP BY container, name`)
	p.sql("swf", `SELECT c.blob_oid, c.container, g.make, arg_min(g.ty, c.lvl) AS ty FROM (
  SELECT DISTINCT blob_oid, container, container AS name, 0 AS lvl FROM swm UNION ALL SELECT blob_oid, container, name, lvl FROM swa) c
JOIN swg g ON g.container = c.name GROUP BY c.blob_oid, c.container, g.make`)
}

// swiftCalls reads a Swift receiver over the call rows sites, as far as the lake says its
// type (the tables of addSwiftCalls). A module can be one folder and a whole app, so the
// folder of a call says nothing. Of the calls of a Swift method by the method's name with
// a receiver:
//   - super is a parent class only: a type named in the calling class's inheritance
//     clause, or further up when no class between declares the method;
//   - a type's name (the last part capitalised, and no value of the tree has that name, as
//     the global AF does) is that type only;
//   - self and Self name the caller's type, or one it inherits from, but self.init only
//     the caller's type;
//   - no receiver is the caller's own type, or one it inherits from (swiftBareCalls);
//   - a parameter or a property whose type is written (addSwiftValues) is a value of that type:
//     a method of it, or of the nearest type it inherits from, is linked to it, and so is a local
//     value whose type the source says (calls.receiver_type). Another type's method stays
//     matched by name;
//   - any other receiver has no known type: the call is matched by name alone, and an init
//     is not linked, since a value rarely constructs.
//
// Every other row is left as it is, but that Type(...) says it is a method of its type.
func swiftCalls(sites string) string {
	last := `regexp_extract(r.qualifier, '[^.]*$')`
	// ranked is a call by the method's name with a receiver; construct is Type(...).
	swift := extOf("r.d_path") + ` IN (` + filerole.ExtsSQL(filerole.SwiftExts) + `)`
	construct := `(` + swift + ` AND suffix(r.d_name, '.init') AND (r.qualifier IS NULL OR r.resolution <> 'local')
    AND r.how0 = 'method' AND r.callee = r.d_container)`
	ranked := `(` + swift + ` AND r.d_container IS NOT NULL AND r.qualifier IS NOT NULL AND r.resolution IN ('local', 'none')
    AND NOT ` + construct + `)`
	bare := `(` + swift + ` AND r.d_container IS NOT NULL AND r.qualifier IS NULL AND r.resolution = 'none' AND r.how0 = 'method' AND NOT ` + construct + `)`
	typed := `(r.qualifier <> 'Self' AND regexp_matches(` + last + `, '^\p{Lu}') AND v.name IS NULL)`
	sure := `CASE WHEN r.qualifier = 'super' THEN true
    WHEN r.qualifier IN ('self', 'Self') THEN p.lvl = 0 OR p.bare AND NOT suffix(r.d_name, '.init') ELSE ` + typed + ` OR u.ty IS NOT NULL END`
	names := `regexp_extract_all(q.signature, '` + swiftParam + `', 1)`
	// A parameter hides the property of its name, also one whose type swiftParam does not read.
	// A local value hides both, also one of an unknown type.
	value := `CASE WHEN r.resolution = 'local' THEN coalesce(mf.ty, mg.ty, r.receiver_type) WHEN list_contains(` + names + `, r.qualifier) THEN regexp_extract_all(q.signature, '` + swiftParam + `', 2)[list_position(` + names + `, r.qualifier)]
    WHEN list_contains(regexp_extract_all(q.signature, '(\w+)\s*:', 1), r.qualifier) THEN NULL ELSE l.ty END`
	return `SELECT r.* EXCLUDE (callee, receiver_type) REPLACE (
  CASE WHEN ` + construct + ` OR ` + bare + ` AND p.lvl = 0 THEN 'method of its type'
    WHEN ` + bare + ` THEN 'method of the parent class'
    WHEN ` + ranked + ` AND (` + sure + `) THEN CASE WHEN r.qualifier = 'super' OR r.qualifier IN ('self', 'Self') AND p.lvl > 0 OR u.lvl > 0 THEN 'method of the parent class' ELSE 'method of its type' END
    ELSE r.how0 END AS how0,
  CASE WHEN ` + construct + ` OR ` + bare + ` THEN 0 WHEN ` + ranked + ` THEN CASE WHEN ` + sure + ` THEN 0 ELSE 3 END ELSE r.near0 END AS near0)
FROM (` + sites + `) r
LEFT JOIN swr p ON p.blob_oid = r.blob_oid AND p.idx = r.caller_idx AND p.name = r.d_container AND p.method = r.callee
LEFT JOIN swv v ON v.name = ` + last + `
LEFT JOIN swm q ON q.blob_oid = r.blob_oid AND q.idx = r.caller_idx
LEFT JOIN swl l ON l.blob_oid = q.blob_oid AND l.container = q.container AND l.name = regexp_extract(r.qualifier, '^(?:self\.)?(\w+)$', 1)
LEFT JOIN swf mf ON mf.blob_oid = q.blob_oid AND mf.container = q.container AND mf.make = r.receiver_type
LEFT JOIN swg mg ON mg.container = '' AND mg.make = r.receiver_type
LEFT JOIN swu u ON u.ty = ` + value + ` AND u.name = r.d_container AND u.method = r.callee
WHERE NOT ` + ranked + ` OR CASE WHEN r.qualifier = 'super' THEN coalesce(p.sup, false)
  WHEN r.qualifier IN ('self', 'Self') THEN NOT suffix(r.d_name, '.init') OR coalesce(p.lvl = 0, false)
  WHEN ` + typed + ` THEN ` + last + ` = r.d_container
  ELSE NOT suffix(r.d_name, '.init') END`
}

// langBranches is the extra rows the language rules add to the base rule of a site query:
// one branch per language of the tree (l), each read only over the files of that language,
// so the module-path joins never run over the pairs of other files, and each leaving out a
// row the base rule already has. A tree without Rust, JS, Swift or Dart adds nothing, so it reads the
// SQL it read before they existed. sel is the query of the site with its rule as the
// argument.
func langBranches(sel func(string) string, x, col, base string, l langs) string {
	var s string
	if l.js {
		s += "\nUNION ALL\n" + sel(`coalesce(`+base+`, false) = false AND `+relImportOf(x, col))
	}
	if l.rs {
		s += "\nUNION ALL\n" + sel(`coalesce(`+base+`, false) = false AND `+rustOf(x, col))
	}
	if l.sw {
		s += "\nUNION ALL\n" + sel(`coalesce(`+base+`, false) = false AND `+swiftOf(x, col))
	}
	if l.dt {
		s += "\nUNION ALL\n" + sel(`coalesce(`+base+`, false) = false AND `+dartOf(x, col))
	}
	return s
}

// goParam matches one "name Type" of a Go signature, the name in group 1 and the type's
// name (a pointer's star and a package qualifier kept, type arguments left out) in group
// 2. The names of a group (a, b T) but the last are not matched, so their type stays
// unknown.
const goParam = `[(,] ?([A-Za-z_][A-Za-z0-9_]*) (\*?[A-Za-z_][A-Za-z0-9_.]*)`

// refsSQL is the references in the tree f to a definition of d that is not a method, by
// the rules of callersSQL: one row per use, with the symbol it is in (user).
var refsSQL = `SELECT d_path, d_line, d_name, rc.path, rc.line,
  coalesce(us.container || '.', '') || coalesce(us.name, '') AS user, rc.kind, us.kind AS ukind, rc.start_byte
FROM rc LEFT JOIN us ON us.blob_oid = rc.blob_oid AND us.idx = rc.symbol_idx`

// refSitesSQL is rc, the uses refsSQL reads before it names the symbol each is in; name
// as in callSitesSQL.
func refSitesSQL(l langs, name string, h headBlobs) string {
	used := "x.name"
	if l.rs {
		used = query.DefinedName("x", "name")
	}
	refs, named, with := "symbol_refs", nameIs(used, name)+h.in("x.blob_oid"), ""
	if name != "" { // read once for all rules, as in callSitesSQL
		refs, named, with = "xn", "", `WITH xn AS MATERIALIZED (SELECT `+siteCols+`, name, kind, symbol_idx FROM symbol_refs x
  WHERE x.blob_oid IN (SELECT oid FROM f)`+named+`)
`
	}
	sel := func(where string) string {
		return `SELECT d.path AS d_path, d.line AS d_line, d.name AS d_name, rf.path, x.start_line::BIGINT AS line,
  x.kind, x.blob_oid, x.symbol_idx, x.start_byte
FROM d JOIN ` + refs + ` x ON ` + used + ` = d.name JOIN f rf ON rf.oid = x.blob_oid
WHERE d.container IS NULL AND d.kind <> 'field'` + named + ` AND ` + where
	}
	base := useOf("x", "rf.path")
	return with + sel(base) + langBranches(sel, "x", "rf.path", base, l)
}

// nameIs is " AND col = 'name'", or nothing for no name. Where d holds the definitions of
// one name, the constant lets DuckDB filter calls and symbol_refs by the name while it
// scans them; joined only on d.name, it reads every call of the lake into the join.
// symbolCond is the other form of the name filter: a WHERE condition on the symbols table
// itself, which reaches the scan as a bound parameter, so it needs no constant.
func nameIs(col, name string) string {
	if name == "" {
		return ""
	}
	return " AND " + col + " = " + duckdb.QuoteText(name)
}

// headBlobs is the head files that call (or refer to) one name, from the head uses index
// (query.Repo.HeadUses), or ok false when the index cannot answer and the site query scans
// calls or symbol_refs for the name. The site queries join their rows to f, the files of the tree
// at the commit, so at the head commit the list is the same files the join keeps: the
// filter changes no row, only how many rows the scan reads.
type headBlobs struct {
	oids []string
	ok   bool
}

// in is " AND col IN (...)", " AND false" for a name no head file uses, or nothing when the
// index cannot answer.
func (h headBlobs) in(col string) string {
	if !h.ok {
		return ""
	}
	if len(h.oids) == 0 {
		return " AND false"
	}
	return " AND " + col + " IN (" + textList(h.oids) + ")"
}

// textList is vs as SQL constants with commas between.
func textList(vs []string) string {
	q := make([]string, len(vs))
	for i, v := range vs {
		q[i] = duckdb.QuoteText(v)
	}
	return strings.Join(q, ", ")
}

// useFiles is the head files that may hold a use (use) of the definitions a question is about:
// the zero value when the index cannot say.
type useFiles func(use query.Use) headBlobs

// usesOfName is useFiles of the one name every definition has; the zero value without a name.
func usesOfName(r *query.Repo, c git.OID, name string) useFiles {
	return func(use query.Use) headBlobs {
		if name == "" {
			return headBlobs{}
		}
		oids, ok := r.HeadUses(c, use, name)
		return headBlobs{oids, ok}
	}
}

// usesOfFiles is useFiles of every definition in the files in reports true for (a change of
// whole files, or of lines in them).
func usesOfFiles(r *query.Repo, c git.OID, in func(path string) bool) useFiles {
	return func(use query.Use) headBlobs {
		oids, ok := r.HeadUsesOf(c, use, in)
		return headBlobs{oids, ok}
	}
}

// addUses adds callers and refs, the calls of and references to the definitions d, each
// only when asked, and, for a tree with Rust, rx, the Rust modules that name them. name is
// the one name of every row of d (the name param of explain_symbol), or "" when d holds
// several (the symbols a diff changes). of finds the head files that use them, so a read of
// the head scans only those: without it every call of every repository in the lake is read.
func addUses(p *parts, l langs, callers, refs bool, name string, of useFiles) {
	if !callers && !refs {
		return
	}
	// us is the symbols of the files the uses are in, read once for both: joining the
	// symbols table whole to the few uses hashed every symbol of the lake.
	if l.rs {
		p.head(rustTables)
		p.sql("mounts", query.RustMountSQL)
		p.sql("rx", rustExportsSQL)
	}
	if l.dt {
		p.sql("dx", dartReachSQL)
	}
	var files []string
	if callers {
		if l.sw {
			addSwiftCalls(p, of(query.UseCalls))
		}
		p.sql("cc", callSitesSQL(l, name, of(query.UseCalls)))
		files = append(files, "SELECT blob_oid FROM cc")
	}
	if refs {
		p.sql("rc", refSitesSQL(l, name, of(query.UseRefs)))
		files = append(files, "SELECT blob_oid FROM rc")
	}
	p.sql("us", `SELECT blob_oid, idx, kind, name, container, signature FROM symbols WHERE blob_oid IN (`+strings.Join(files, " UNION ")+`)`)
	if callers {
		p.sql("callers", callersSQL)
	}
	if refs {
		p.sql("refs", refsSQL)
	}
}

// isChange keeps the rows of x (addHistory) whose commit changed the symbol. A commit that only
// shifted it to another line, with an edit above it, is no change of it.
const isChange = `change IN ('added', 'removed', 'signature', 'body')`

// addHistory adds v, the versions of the symbols of the name and container params in the
// changes h (at most one per commit, path, kind and container), and x, every commit of
// the paths they are in with the change it made to each: added, removed, signature,
// body, moved (the same text on another line) or touched (the file changed, the symbol did
// not), or NULL when the symbol was in neither version.
func addHistory(p *parts, call function.BuiltinCall) {
	cond, args := symbolCond("s", "h.path", call)
	// The line is read as in addSymbols: the comments only for the versions without
	// name_line (an older parse), joined once, not looked up once a version.
	// nsym holds every version of the name only where addRule scanned the table for it.
	// At the head it holds the head files alone, so the versions read the changed blobs
	// of h from symbols, a few row groups of the table sorted by blob.
	from := `FROM h JOIN nsym s ON s.blob_oid = h.new_oid
WHERE `
	// Old versions are not blobs of the head tree, so they are read from the whole tables
	// (main.symbols, main.comments), not from the ones narrowed to it (parts.tables).
	if p.has("nsb") || len(p.tables) > 0 {
		from = `FROM h JOIN main.symbols s ON s.blob_oid = h.new_oid
WHERE s.blob_oid IN (SELECT new_oid FROM h) AND `
	}
	p.sql("v_s", `SELECT h.pos, h.path, s.blob_oid, s.idx, s.kind, s.container, s.signature, s.body_hash, s.start_line::BIGINT AS start_line, s.name_line, s.end_line::BIGINT AS end_line
`+from+cond+` AND s.kind <> 'field'
QUALIFY row_number() OVER (PARTITION BY h.pos, h.path, s.kind, s.container ORDER BY s.start_line, s.idx) = 1`, args...)
	p.sql("v_dc", query.DocEndFromSQL("main.comments", `SELECT blob_oid, idx FROM v_s WHERE name_line IS NULL`))
	p.sql("v", `SELECT vs.pos, vs.path, vs.kind, vs.container, vs.signature, vs.body_hash, vs.start_line, `+query.DeclLineFromSQL("vs", "dc.l")+` AS line, vs.end_line
FROM v_s vs LEFT JOIN v_dc dc ON dc.blob_oid = vs.blob_oid AND dc.symbol_idx = vs.idx`)
	p.sql("k", `SELECT DISTINCT path, kind, container FROM v`)
	p.sql("w", `SELECT h.commit_oid, h.pos, h.path, h.at_path, h.author_name, h.author_email, h.author_ts, h.subject, k.kind, k.container,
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
	addRule(p, r, c, call)
	addHistory(p, call)
	addBodies(p, "x", "change IS NOT NULL", query.BodyCap)
	// A name whose pkg prefix is neither a type nor a directory answers one not_found row
	// (change not_found, the hint in subject), as explain_symbol and similar_code do.
	return `SELECT commit_oid, time, author, subject, body, path, kind, container, change, signature, line, lines, matched FROM (
SELECT pos, commit_oid, author_ts::BIGINT AS time, ` + query.HideEmailsSQL("author_name") + ` AS author, left(` + query.HideEmailsSQL("subject") + `, 200) AS subject,
  coalesce(bd.body, '') AS body, path, kind, container, change, signature, line, (end_line - start_line + 1)::BIGINT AS lines, ` + matchedSQL + ` AS matched
FROM x LEFT JOIN bd USING (commit_oid) WHERE change IS NOT NULL AND (? = 'all' OR ` + isChange + `)
UNION ALL
SELECT -1, NULL::VARCHAR, NULL::BIGINT, NULL::VARCHAR, ?, NULL::VARCHAR, NULL::VARCHAR, NULL::VARCHAR, NULL::VARCHAR, 'not_found', NULL::VARCHAR, NULL::BIGINT, NULL::BIGINT, rule
FROM rule WHERE rule = 'none'
) ORDER BY pos, path, kind, container, line, signature, commit_oid LIMIT ` + limit(call), []any{call.Args["changes"], noMatchHint(call)}, nil
}

// explainSections are the sections of explain_symbol, in answer order (the o of u).
var explainSections = []string{"definition", "doc", "caller", "callee", "reference", "test", "history", "owner", "co_change", "security"}

// listItems splits a comma or space separated list param into its items.
func listItems(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ' ' || r == '\n' || r == '\t' })
}

// memberSection is the section of a type's members (its methods and fields). It is
// answered only when section names it; method, methods and members name it too.
// codeSection is the lines of the definitions, answered only when section names it.
const (
	memberSection = "member"
	codeSection   = "code"
	allSections   = "all"
)

// askedSections are the sections of explainSections that an empty section leaves out:
// they read the history, and are most of a long answer.
var askedSections = []string{"history", "owner", "co_change"}

// sectionsHint is the detail of the sections row of an answer that no section param asked.
var sectionsHint = "more: section=" + strings.Join(askedSections, ",") + "," + codeSection + "," + memberSection + " (" + allSections + " is every section but " + codeSection + " and " + memberSection + ")"

// The o of u's branches after explainSections'.
const (
	oCode     = 12
	oSections = 13
)

// maxExplainDefs is the most definitions of a name explain_symbol answers.
const maxExplainDefs = 10

// sectionsOf is the sections the section param asks for: all of explainSections but
// askedSections when it is empty, else the named ones (all names every one of
// explainSections), and an invalid argument that lists the names when one is not a
// section.
func sectionsOf(call function.BuiltinCall) (func(...string) bool, error) {
	asked := listItems(call.Args["section"])
	known := append(slices.Clone(explainSections), memberSection, codeSection, allSections)
	for i, n := range asked {
		switch strings.ToLower(n) {
		case "member", "members", "method", "methods":
			asked[i] = memberSection
			continue
		}
		if !slices.Contains(known, n) {
			return nil, status.Errorf(codes.InvalidArgument, "section is a comma-separated list of %s, not %q", strings.Join(known, ", "), n)
		}
	}
	all := slices.Contains(asked, allSections)
	return func(names ...string) bool {
		return slices.ContainsFunc(names, func(n string) bool {
			if slices.Contains(asked, n) {
				return true
			}
			if !slices.Contains(explainSections, n) {
				return false
			}
			return all || len(asked) == 0 && !slices.Contains(askedSections, n)
		})
	}, nil
}

// codeAsked is explain_symbol's function.Builtin.FileText: the code section is file lines.
func codeAsked(call function.BuiltinCall) string {
	if slices.Contains(listItems(call.Args["section"]), codeSection) {
		return "section=" + codeSection
	}
	return ""
}

// readsDefs says that the sections wanted are shaped by the definitions, so these are read first.
func readsDefs(want func(names ...string) bool) bool {
	return want("caller", "test", "reference", "history", "owner", "co_change", "security", codeSection)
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
	if err := files(ctx, r, c, p, false, ""); err != nil {
		return "", nil, err
	}
	before, beforeArgs := len(p.names), len(p.args)
	addRule(p, r, c, call)
	addDefinitions(p, call, maxExplainDefs)
	// The languages and the definitions' files only shape the uses and the history: a read of
	// the definition, doc, members or the like alone needs neither.
	callers, refs := want("caller", "test"), want("reference", "test")
	var (
		l     langs
		d     defFacts
		fixes []string // the commits the history is read for, all of it when there are none
	)
	if readsDefs(want) {
		if d, err = readDefs(ctx, r, p, before, beforeArgs); err != nil {
			return "", nil, err
		}
		if !want(codeSection) {
			p.decls = nil
		}
	}
	if callers || refs || hist {
		if l, err = commitLangs(ctx, r, c); err != nil {
			return "", nil, err
		}
		l = d.narrow(l)
		// Every section is read from the definitions, so a name with none answers its
		// not_found row alone: building the uses and the history of nothing took longer than
		// a whole answer.
		if len(d.paths) == 0 {
			want = func(...string) bool { return false }
			callers, refs, hist = false, false, false
		}
		// The security rows alone need the history only when a fix commit changed one of the files, and
		// then only those commits of it.
		if hist && !want("history", "owner", "co_change") {
			if commits, in, ok := fixesIn(ctx, r, c, d.paths); ok && len(commits) > 0 {
				fixes, d.paths = commits, in
			} else if ok {
				hist = false
				rest := want
				want = func(names ...string) bool {
					return rest(slices.DeleteFunc(slices.Clone(names), func(n string) bool { return n == "security" })...)
				}
			}
		}
	}
	if hist {
		// h is the history of the definitions' own files, their paths written into the
		// query as constants, so the scan of the changes reads only their row groups.
		h, err := r.ChangesOfFilesQuery(ctx, c, d.paths)
		if err != nil {
			return "", nil, err
		}
		if len(fixes) == 0 {
			p.add("h", h)
		} else {
			// Whether a commit changed the symbol is told from the file at the commit and at the one
			// before, so those two are read, not each version the file ever had.
			p.add("h_all", h)
			p.sql("h", "SELECT * FROM h_all QUALIFY commit_oid IN ("+textList(fixes)+") OR lag(commit_oid IN ("+textList(fixes)+"), 1, false) OVER (PARTITION BY path ORDER BY pos)")
		}
		addHistory(p, call)
		// sc is the commits that changed the symbol; ha is every path those commits
		// changed, so the co-changes are counted over the whole tree.
		p.sql("sc", `SELECT DISTINCT commit_oid FROM x WHERE `+isChange)
		p.sql("ha", r.ChangedPathsSQL("SELECT commit_oid FROM sc"))
		if want("history") {
			addBodies(p, "sc", "true", query.BodyCap)
		}
	}
	name, _, _, _ := symbolName(call)
	addUses(p, l, callers, refs, name, usesOfName(r, c, name))
	// Each section in one shape (section, path, line, name, detail), ranked within it.
	branches := map[string]string{
		"definition": `
  SELECT 1, 'definition', path, line, coalesce(container || '.', '') || name,
    kind || coalesce(' ' || signature, '') || ' (' || (end_line - start_line + 1) || ' lines)',
    row_number() OVER (ORDER BY kind = 'field', path, ` + symbolKeys("") + `) FROM d`,
		"doc": `
  SELECT 2, 'doc', path, start_line, coalesce(container || '.', '') || name, left(` + query.HideEmailsSQL("doc") + `, 500),
    row_number() OVER (ORDER BY path, ` + symbolKeys("") + `) FROM d WHERE doc IS NOT NULL`,
		"caller": `
  SELECT 3, 'caller', path, line, caller, how || ' call'` + ofTarget + `,
    row_number() OVER (ORDER BY near, ` + callerKeys + `) FROM callers WHERE NOT ` + isTest("path"),
		"callee": `
  SELECT 4, 'callee', d.path, min(c.start_line)::BIGINT, coalesce(c.qualifier || '.', '') || c.callee,
    c.resolution || coalesce(' ' || CASE WHEN c.resolution <> 'none' THEN c.import_path END, '') || ', ' || count(*) || ' call(s)',
    row_number() OVER (ORDER BY min(c.start_line), coalesce(c.qualifier || '.', '') || c.callee, d.path, c.resolution, c.import_path)
  FROM d JOIN calls c ON c.blob_oid = d.blob_oid AND c.caller_idx = d.idx
  WHERE c.callee <> '' AND c.blob_oid IN (SELECT blob_oid FROM d)
  GROUP BY d.path, c.qualifier, c.callee, c.resolution, c.import_path`,
		"reference": `
  SELECT 5, 'reference', path, line, "user", kind || ' use'` + ofTarget + `,
    row_number() OVER (ORDER BY path, line, "user", kind, d_path, d_line, d_name) FROM refs WHERE NOT ` + isTest("path"),
		// A test row counts the calls and the references in the test; when it has
		// references, the calls are said apart, so section=caller,test counts call sites. A use of
		// a name with two definitions is one row for each in callers and refs, and one use here.
		"test": `
  SELECT 6, 'test', path, min(line), test,
    count(*) || ' use(s)' || CASE WHEN count(*) FILTER (WHERE is_call) < count(*) THEN ' (' || count(*) FILTER (WHERE is_call) || ' call(s))' ELSE '' END ||
      CASE WHEN min(near) = ` + nearByName + ` THEN ', by name only' ELSE '' END,
    row_number() OVER (ORDER BY min(near), path, min(line), test)
  FROM (SELECT path, line, caller AS test, min(near) AS near, true AS is_call FROM callers GROUP BY path, line, caller, start_byte
    UNION ALL SELECT path, line, "user", 0, false FROM refs GROUP BY path, line, "user", start_byte)
  WHERE ` + isTest("path") + ` GROUP BY path, test`,
		"history": `
  SELECT 7, 'history', at_path, line, ` + query.HideEmailsSQL("author_name") + `,
    change || ' in ' || left(commit_oid, 12) || ' at ' || strftime(to_timestamp(author_ts), '%Y-%m-%d') || ': ' || ` + withBody("subject") + `,
    row_number() OVER (ORDER BY pos, path, kind, container, commit_oid) FROM x LEFT JOIN bd USING (commit_oid) WHERE ` + isChange,
		"owner": `
  SELECT 8, 'owner', NULL, NULL, ` + query.HideEmailsSQL("author_name") + `, count(DISTINCT commit_oid) || ' change(s), last ' || coalesce(strftime(to_timestamp(max(author_ts) FILTER (WHERE ` + query.PlausibleSQL("author_ts") + `)), '%Y-%m-%d'), 'unknown'),
    row_number() OVER (ORDER BY ` + ownerKeys + `)
  FROM x WHERE ` + isChange + ` GROUP BY author_name`,
		"co_change": `
  SELECT 9, 'co_change', path, NULL, NULL, n || ' of ' || (SELECT count(*) FROM sc) || ' commits that changed it',
    row_number() OVER (ORDER BY n DESC, path)
  FROM (` + query.CoChangeSQL("ha", "sc", "SELECT path FROM d") + `)`,
		"security": `
  SELECT 10, 'security', NULL, NULL, coalesce(cve, advisory_id),
    coalesce(severity, 'no advisory') || CASE WHEN kev THEN ', known exploited' ELSE '' END || ', fixed in ' || left(commit_oid, 12) || ': ' || left(` + query.HideEmailsSQL("subject") + `, 120),
    row_number() OVER (ORDER BY kev DESC, rank DESC, author_time DESC, commit_oid, advisory_id)
  FROM (` + fixesOf(ctx, r, c, "SELECT commit_oid FROM sc") + `)`,
	}
	u, args := nameRow(c, call, "", p.unread)
	for _, n := range explainSections {
		if want(n) {
			u += "\n  UNION ALL" + branches[n]
		}
	}
	if want(memberSection) {
		addMembers(p)
		u += "\n  UNION ALL" + memberBranch
	}
	extra := ", " + matchedSQL + " AS matched"
	if p.ordered {
		extra += ", o, rn"
	} else if len(listItems(call.Args["section"])) == 0 {
		u += "\n  UNION ALL SELECT " + strconv.Itoa(oSections) + ", 'sections', NULL, NULL, NULL, ?, 1 WHERE EXISTS (SELECT 1 FROM d)"
		args = append(args, sectionsHint)
	}
	p.sql("u", u, args...)
	return cut(call, extra), nil, nil
}

// addMembers adds mb, the members of the types d defines: the symbols whose container is
// the type, in the type's directory (Go methods are in the package; Rust inherent impls
// are most often in the type's module), and mbt, the text of their files' lines.
func addMembers(p *parts) {
	addSymbols(p, "mb", `FROM (SELECT DISTINCT dir, name FROM d WHERE kind NOT IN ('function', 'method', 'field')) t
  JOIN f ON `+dirOf("f.path")+` = t.dir
  JOIN symbols s ON s.blob_oid = f.oid AND ltrim(coalesce(s.container, ''), '*') = t.name`)
	p.sql("mbt", `SELECT blob_oid, string_split(text, chr(10)) AS ls FROM blob_contents WHERE blob_oid IN (SELECT blob_oid FROM mb)`)
}

// memberBranch is the member section over mb: one row per member, its detail the kind and
// the declaration line as written (the signature when the file text is not held), so a
// visibility like pub or pub(crate) shows. An exported Rust member with no pub before
// its own fn (or const, type, static) is in a trait impl (impl Default for T), and the
// detail says so.
const memberBranch = `
  SELECT 11, 'member', m.path, m.line, ltrim(m.container, '*') || '.' || m.name,
    m.kind || ': ' || coalesce(nullif(trim(t.ls[m.line]), ''), m.signature, '') ||
      CASE WHEN ends_with(m.path, '.rs') AND s.exported AND t.ls[m.line] IS NOT NULL
        AND NOT regexp_matches(t.ls[m.line], '\bpub(\([^)]*\))?\s+(\w+\s+|extern\s+"[^"]*"\s+)*(fn|const|type|static)\s+' || m.name || '\b')
        THEN ' (in a trait impl)' ELSE '' END,
    row_number() OVER (ORDER BY m.path, m.start_line, m.name)
  FROM mb m JOIN symbols s ON s.blob_oid = m.blob_oid AND s.idx = m.idx LEFT JOIN mbt t ON t.blob_oid = m.blob_oid`

// cut is the final query of a sectioned answer u (o, section, path, line, name, detail,
// rn), with the columns extra (an expression list led by a comma) after the five: the first limit rows of each section, and after a section cut short one more row,
// whose name is the section and whose detail says how many rows were left out. A row
// with rn 0 or less is always kept and not counted.
func cut(call function.BuiltinCall, extra string) string {
	return cutOver(call, extra, "", "")
}

// cutOver is cut with columns read from a table joined to the kept rows of u: join is the
// JOIN clause (it may name u), cols the columns it adds to a kept row (an expression list led
// by a comma, as extra is), and names those columns' names, NULL on a more row.
func cutOver(call function.BuiltinCall, extra, join, cols string, names ...string) string {
	n := limit(call)
	pad := ""
	for _, c := range names {
		pad += ", NULL AS " + c
	}
	return `SELECT section, path, line, name, detail` + extra + ` FROM (
  SELECT u.o, u.rn, u.section, u.path, u.line, u.name, u.detail` + cols + ` FROM u ` + join + ` WHERE u.rn <= ` + n + `
  UNION ALL
  SELECT o, ` + n + ` + 1, 'more', NULL, NULL, section, (count(*) - ` + n + `) || ' more of ' || count(*) || '; raise limit to see them'` + pad + `
  FROM u WHERE rn > 0 GROUP BY o, section HAVING count(*) > ` + n + `
) ORDER BY o, rn`
}

// similarCode is similar_code.
func similarCode(ctx context.Context, r *query.Repo, c git.OID, call function.BuiltinCall, p *parts) (string, []any, error) {
	if err := files(ctx, r, c, p, false, ""); err != nil {
		return "", nil, err
	}
	addRule(p, r, c, call)
	cond, args := nameMatch(call)
	// t is the one function or method compared, as explain_symbol orders definitions.
	addSymbols(p, "t", `FROM f JOIN nsym s ON s.blob_oid = f.oid WHERE s.kind IN ('function', 'method') AND `+cond+`
QUALIFY row_number() OVER (ORDER BY `+isTest("f.path")+`, f.path, `+symbolKeys("s.")+`) = 1`, args...)
	// tc is the names it calls; o the other functions and methods of its language.
	p.sql("tc", `SELECT DISTINCT coalesce(c.qualifier || '.', '') || c.callee AS k FROM t JOIN calls c ON c.blob_oid = t.blob_oid AND c.caller_idx = t.idx WHERE c.callee <> '' AND c.blob_oid IN (SELECT blob_oid FROM t)`)
	p.sql("o", `SELECT f.path, s.blob_oid, s.idx, s.name, s.container, s.start_line::BIGINT AS start_line, s.name_line, s.end_line::BIGINT AS end_line, s.body_hash, s.signature
FROM f JOIN symbols s ON s.blob_oid = f.oid, t
WHERE s.kind IN ('function', 'method') AND `+extOf("f.path")+` = `+extOf("t.path")+` AND NOT (s.blob_oid = t.blob_oid AND s.idx = t.idx)`)
	// shared is the candidates that call at least one of the names, with their own count.
	p.sql("shared", `SELECT o.blob_oid, o.idx, count(DISTINCT tc.k) AS shared FROM o
JOIN calls c ON c.blob_oid = o.blob_oid AND c.caller_idx = o.idx JOIN tc ON tc.k = coalesce(c.qualifier || '.', '') || c.callee
WHERE c.blob_oid IN (SELECT blob_oid FROM o)
GROUP BY o.blob_oid, o.idx`)
	p.sql("own", `SELECT c.blob_oid, c.caller_idx AS idx, count(DISTINCT coalesce(c.qualifier || '.', '') || c.callee) AS n
FROM calls c JOIN shared s ON s.blob_oid = c.blob_oid AND s.idx = c.caller_idx WHERE c.callee <> '' AND c.blob_oid IN (SELECT blob_oid FROM shared) GROUP BY 1, 2`)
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
ORDER BY score DESC, same_signature DESC, path, line, name, container LIMIT `+limit(call))
	// An answer with no match says why in one row: the definition compared (match none,
	// shared_calls the names it calls), or not_found.
	none := "not_found"
	if p.unread != "" {
		none = "not_read"
	}
	return `SELECT path, line, name, container, lines, match, score, same_signature, shared_calls, ` + matchedSQL + ` AS matched FROM (
  SELECT 0 AS o, * FROM res
  UNION ALL
  SELECT 1, t.path, t.line, t.name, t.container, (t.end_line - t.start_line + 1)::BIGINT, 'none', NULL, NULL, (SELECT count(*) FROM tc)
  FROM t WHERE NOT EXISTS (SELECT 1 FROM res)
  UNION ALL
  SELECT 2, NULL, NULL, CASE WHEN (SELECT rule FROM rule) = 'none' THEN ? ELSE ? END, NULL, NULL, '` + none + `', NULL, NULL, NULL WHERE NOT EXISTS (SELECT 1 FROM t)
) ORDER BY o, score DESC, same_signature DESC, path, line, name, container`, []any{noMatchHint(call), call.Args["name"]}, nil
}

// MaxImpactRanges is the most changed ranges impact reads: a diff past it is refused,
// since an answer to it would be most of the tree.
const MaxImpactRanges = 2000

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
		if len(out) > MaxImpactRanges {
			return nil, status.Errorf(codes.InvalidArgument, "diff: more than %d changed ranges; give fewer paths", MaxImpactRanges)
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
	if len(ranges) > MaxImpactRanges {
		return 0, status.Errorf(codes.InvalidArgument, "more than %d changed ranges; give fewer paths", MaxImpactRanges)
	}
	if err := files(ctx, r, c, p, true, ""); err != nil {
		return 0, err
	}
	var changed func(path string) bool // whether a file is one of chg
	switch target {
	case targetSymbol:
		addRule(p, r, c, call)
		addDefinitions(p, call, 10)
		p.sql("chg", `SELECT DISTINCT path, start_line AS lo, end_line AS hi FROM d`)
	default:
		if target == targetPath {
			path := strings.Trim(call.Args["path"], "/")
			changed = func(f string) bool { return f == path || strings.HasPrefix(f, path+"/") }
			p.sql("chg", `SELECT path, 0::BIGINT AS lo, ?::BIGINT AS hi FROM f WHERE path = ? OR starts_with(path, ? || '/')`, int64(maxLine), path, path)
		} else {
			changed = func(f string) bool { return slices.ContainsFunc(ranges, func(g lineRange) bool { return g.path == f }) }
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
	l, err := commitLangs(ctx, r, c)
	if err != nil {
		return 0, err
	}
	if l, err = defLangs(ctx, r, c, call, p, l); err != nil {
		return 0, err
	}
	name, of := "", usesOfFiles(r, c, changed)
	if target == targetSymbol {
		name, _, _, _ = symbolName(call)
		of = usesOfName(r, c, name)
	}
	addUses(p, l, true, true, name, of)
	p.sql("touched", `SELECT DISTINCT h.commit_oid FROM h WHERE h.path IN (SELECT path FROM chg)`)
	return target, nil
}

// notFound is the not_found section (o 0) of a change target, and its args: the name
// matches no definition, the path no file, or a path of the diff or paths is not in the
// tree.
//
// unless, when not empty, is an SQL condition that holds when something else found the name
// (relevant_tests reads C# and Kotlin declarations as text, see typeNames): no not_found then.
func notFound(c git.OID, call function.BuiltinCall, target int, unless, unread string) (string, []any) {
	switch target {
	case targetSymbol:
		return nameRow(c, call, unless, unread)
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
	nf, args := notFound(c, call, target, "", p.unread)
	// The tests of a changed directory that reach no changed symbol come after the ones that
	// do (a directory can hold 19 test files of which 2 reach the change), or not at all.
	sameDir := ""
	if call.Args["tests"] != "direct" {
		sameDir = `
    UNION ALL SELECT f.path, 'in a changed directory', 9 FROM f WHERE ` + dirOf("f.path") + ` IN (SELECT ` + dirOf("path") + ` FROM chg)`
	}
	callers := "callers WHERE path NOT IN (SELECT path FROM chg)"
	if target == targetSymbol {
		callers = "callers"
	}
	sql := nf + `
  UNION ALL
  SELECT 1, 'symbol', path, line, coalesce(container || '.', '') || name,
    kind || coalesce(' ' || signature, ''), row_number() OVER (ORDER BY path, ` + symbolKeys("") + `) FROM d
  UNION ALL
  SELECT 2, 'caller', path, line, caller, how || ' call'` + ofTarget + `,
    row_number() OVER (ORDER BY near, ` + isTest("path") + `, ` + callerKeys + `)
  FROM ` + callers + `
  UNION ALL
  SELECT 3, 'test', path, NULL, NULL, string_agg(DISTINCT why, ', ' ORDER BY why),
    row_number() OVER (ORDER BY min(near), path)
  FROM (SELECT path, ` + whyCalls("", "near") + ` AS why, near FROM callers UNION ALL SELECT path, 'uses ' || d_name, 0 FROM refs` + sameDir + `)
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
    row_number() OVER (ORDER BY pos, commit_oid) FROM h LEFT JOIN bd USING (commit_oid) WHERE path IN (SELECT path FROM chg) GROUP BY commit_oid, pos, author_name, author_ts, subject, bd.body
  UNION ALL
  SELECT 6, 'owner', NULL, NULL, ` + query.HideEmailsSQL("author_name") + `,
    count(DISTINCT commit_oid) || ' change(s), last ' || coalesce(strftime(to_timestamp(max(author_ts) FILTER (WHERE ` + query.PlausibleSQL("author_ts") + `)), '%Y-%m-%d'), 'unknown') ||
    CASE WHEN count(*) OVER () = 1 THEN ', the only author' ELSE '' END,
    row_number() OVER (ORDER BY ` + ownerKeys + `)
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
	if call.Args["signatures"] != "yes" {
		return cut(call, ", NULL::VARCHAR AS signature, NULL::BOOLEAN AS exported"), nil, nil
	}
	// sx is the extra columns of the symbol rows, ranked as the symbol section ranks them, for
	// the kept rows only (the first limit of the section), so the file text is read for their
	// files and not for every changed file.
	p.sql("sx", `SELECT x.rn, decl_signature(coalesce((SELECT string_split(b.text, chr(10))[x.line] FROM blob_contents b WHERE b.blob_oid = x.blob_oid), ''), x.name, coalesce(x.signature, '')) AS signature,
  x.exported
FROM (SELECT path, blob_oid, line, name, signature, exported, row_number() OVER (ORDER BY path, `+symbolKeys("")+`) AS rn FROM d QUALIFY rn <= `+limit(call)+`) x`)
	return cutOver(call, ", signature, exported", "LEFT JOIN sx ON u.section = 'symbol' AND sx.rn = u.rn",
		", sx.signature, sx.exported", "signature", "exported"), nil, nil
}

// explainChange is explain_change: explain_symbol for a name alone, else the impact of
// the change with the history and the owners of the files it changes.
func explainChange(ctx context.Context, r *query.Repo, c git.OID, call function.BuiltinCall, p *parts) (string, []any, error) {
	if call.Args["name"] != "" && call.Args["diff"] == "" && call.Args["paths"] == "" {
		// A change is told with its history and owners, so every section.
		return explainSymbol(ctx, r, c, withArg(call, "section", allSections), p)
	}
	target, err := addChange(ctx, r, c, call, p)
	if err != nil {
		return "", nil, err
	}
	changeSections(c, call, p, target, true)
	return cut(call, ", NULL::VARCHAR AS matched"), nil, nil
}

// safePath and safeName are the only paths and test names a command is built from: a
// name outside them gives no filter and a path outside them no command, so no fragment
// of an unsafe string reaches a shell.
const (
	safePath = `^[A-Za-z0-9_@+.][A-Za-z0-9_./@+-]*$`
	safeName = `^[A-Za-z_][A-Za-z0-9_]*$`
	// safeNode is a Python test id (a class and a test, dotted); safeStem a cargo test target.
	safeNode = `^[A-Za-z_][A-Za-z0-9_.]*$`
	safeStem = `^[A-Za-z0-9_][A-Za-z0-9_-]*$`
	// safeTitle is an it() or test() title that goes in -t '<title>': words, digits, spaces,
	// _ and -, so no quote, regex or shell character is in it.
	safeTitle = `^[A-Za-z0-9][A-Za-z0-9 _-]*$`
)

// jsTestFile is the pattern of a JavaScript or TypeScript test file name.
var jsTestFile = filerole.RunnerPattern(filerole.RunnerJS)

// manifestTest is the pattern of the test files whose command names a folder found from a
// manifest above them: JavaScript, TypeScript, Java, Kotlin, C#, C and C++ (a .rs file is
// tested apart, since a Rust test may be any .rs file).
var manifestTest = filerole.RunnerPatterns(filerole.RunnerJS, filerole.RunnerJava, filerole.RunnerKotlin,
	filerole.RunnerCSharp, filerole.RunnerC, filerole.RunnerCPP)

// manifests is the SQL of a CTE of the manifests that can matter: one row (oid, dir with a
// trailing slash and empty at the root, kind, tool) for each Cargo.toml (cargo), package.json
// (npm), pom.xml or build.gradle[.kts] (jvm, tool mvn or gradle), .csproj (dotnet) and
// CMakeLists.txt (cmake) that sits above a Rust, JavaScript, Java, Kotlin, C# or C or C++
// test row of the CTE rt. The query is empty when rt has no such row (a Go-only change), so
// the commands cost nothing there.
var manifests = `SELECT oid, dir, CASE WHEN name = 'Cargo.toml' THEN 'cargo' WHEN name = 'package.json' THEN 'npm'
    WHEN name = 'pom.xml' OR starts_with(name, 'build.gradle') THEN 'jvm' WHEN name = 'CMakeLists.txt' THEN 'cmake' ELSE 'dotnet' END AS kind,
  CASE WHEN name = 'pom.xml' THEN 'mvn' WHEN starts_with(name, 'build.gradle') THEN 'gradle' END AS tool FROM (
  SELECT oid, regexp_replace(path, '[^/]*$', '') AS dir, regexp_replace(path, '^.*/', '') AS name FROM f
  WHERE regexp_matches(path, '(^|/)(Cargo\.toml|package\.json|pom\.xml|build\.gradle(\.kts)?|CMakeLists\.txt|[^/]+\.csproj)$')) m
WHERE EXISTS (SELECT 1 FROM rt WHERE starts_with(rt.path, m.dir) AND ` + manifestTestRow("rt.path") + `)`

// manifestTestRow is the SQL that says a path column is a file whose command reads a manifest.
func manifestTestRow(col string) string {
	return `(` + filerole.EndsWith(col, append(slices.Clone(filerole.RustExts), filerole.SwiftExts...)) + ` OR regexp_matches(` + col + `, '` + manifestTest + `'))`
}

// nearManifests is the SQL of a CTE with one row per Rust or JavaScript test path of rt
// (path, cdir, pdir, runner, jdir, jtool, ddir, kdir): the folder of the nearest Cargo.toml
// above the path (cdir), the folder of the nearest package.json (pdir) and the runner the
// repository shows for that package, the folder of the nearest pom.xml or build.gradle
// (jdir) and which of the two it is (jtool, mvn or gradle), the folder of the nearest
// .csproj (ddir) and of the nearest CMakeLists.txt (kdir); each folder has a trailing
// slash and is empty at the root, and NULL when no manifest is above the path. The runner is vitest when the package folder holds a
// vitest config or its package.json test script names vitest, jest when it holds a jest
// config or its package.json has a jest key or a test script naming jest. It is NULL when
// nothing shows one, or when both are shown: the command is then empty rather than a
// guess (vite.config only, Playwright, mocha, node:test, bun). The package.json text
// comes from blob_contents, which may not hold it; then only the config files count.
// The folders above a path join manifests on equality: a correlated starts_with subquery
// costs a join of its own on every row, and a Go-only change paid +20% cold for it on the
// bench. The CTE is read once, so DuckDB does not materialize it.
var nearManifests = `SELECT path, max(dir) FILTER (WHERE kind = 'cargo') AS cdir, max(dir) FILTER (WHERE kind = 'npm') AS pdir,
  max(CASE WHEN v AND NOT j THEN 'vitest run' WHEN j AND NOT v THEN 'jest' END) FILTER (WHERE kind = 'npm') AS runner,
  max(dir) FILTER (WHERE kind = 'jvm') AS jdir, max(tool) FILTER (WHERE kind = 'jvm') AS jtool,
  max(dir) FILTER (WHERE kind = 'dotnet') AS ddir, max(dir) FILTER (WHERE kind = 'cmake') AS kdir FROM (
  SELECT path, kind, dir, tool,
    kind = 'npm' AND (EXISTS (SELECT 1 FROM f WHERE regexp_replace(f.path, '[^/]*$', '') = n.dir AND regexp_matches(f.path, '(^|/)vitest\.config` + filerole.JSConfigRegexp + `$'))
      OR coalesce(regexp_matches(c.text, '"test"\s*:\s*"[^"]*\bvitest\b'), false)) AS v,
    kind = 'npm' AND (EXISTS (SELECT 1 FROM f WHERE regexp_replace(f.path, '[^/]*$', '') = n.dir AND regexp_matches(f.path, '(^|/)jest\.config` + filerole.JSONConfigRegexp + `$'))
      OR coalesce(regexp_matches(c.text, '"jest"\s*:\s*\{') OR regexp_matches(c.text, '"test"\s*:\s*"[^"]*\bjest\b'), false)) AS j
  FROM (SELECT path, kind, dir, tool, oid FROM (
      SELECT a.path, m.kind, m.dir, m.tool, m.oid, row_number() OVER (PARTITION BY a.path, m.kind ORDER BY length(m.dir) DESC, m.tool) AS rn
      FROM (SELECT path, unnest(list_prepend('', [substr(path, 1, i) for i in range(1, length(path) + 1) if substr(path, i, 1) = '/'])) AS dir
        FROM (SELECT DISTINCT path FROM rt WHERE ` + manifestTestRow("path") + `)) a
      JOIN manifests m ON m.dir = a.dir) WHERE rn = 1) n
  LEFT JOIN blob_contents c ON c.blob_oid = n.oid AND n.kind = 'npm') GROUP BY path`

// nearJoin is the FROM of a query over rt that testCommand reads: the nearest Cargo.toml
// folder as nm.cdir, the nearest package.json folder and runner as nm.pdir and nm.runner, and the
// nearest Gradle or Maven, .csproj and CMake folders as nm.jdir (tool nm.jtool), nm.ddir and nm.kdir.
const nearJoin = `rt LEFT JOIN near_manifests nm ON nm.path = rt.path`

// langs says which languages the tree at a commit holds that the use rules read: rs, a .rs
// file (the Rust module path rule and its tables); js, a JS or TS file (the relative import
// rule); manifest, a file whose tests need more than its name (a .rs or .swift file, where a
// test may be in any file, or a test file of JS, TS, Java, Kotlin, C#, C or C++, whose command
// reads a manifest), so a Go or Python tree skips those stages;
// cs, a .cs file; sw, a .swift file (the module rule); dt, a .dart file (the import rule);
// jvm, a .java or .kt file (relevant_tests names C#, Java and Kotlin tests by
// namespace or package and type, see typeNames).
type langs struct{ rs, js, manifest, cs, jvm, uses, sw, dt bool }

// commitLangs probes the tree at c. A commit's tree never changes, so the answer is kept per
// lake position and commit (bounded), and only the first query at a commit pays the probe.
func commitLangs(ctx context.Context, r *query.Repo, c git.OID) (langs, error) {
	return probeOnce(langProbe, langKey{pos: r.Position(), c: c}, func() (langs, error) { return probeLangs(ctx, r, c) })
}

// langKey names a kept answer: the lake position it was read at (Repo.Position), a commit,
// and for defsOf the snapshot and the call whose definitions it read. The position tells two
// lakes holding the same commit apart, and one lake before and after a parse, which rewrites
// the rows without a new snapshot.
type langKey struct {
	pos  string
	c    git.OID
	snap string
	call string
}

// String is the key in the cache. A position, a commit id and a snapshot never hold a NUL byte.
func (k langKey) String() string {
	return k.pos + "\x00" + string(k.c) + "\x00" + k.snap + "\x00" + k.call
}

// probeOnce is the answer kept in c for key, or probe's, kept. A commit's tree never
// changes, nor what a call reads from it, so only the first query pays the probe. An error
// is not kept.
func probeOnce[T any](c *lrucache.Cache[T], key langKey, probe func() (T, error)) (T, error) {
	k := key.String()
	if v, ok := c.Get(k); ok {
		return v, nil
	}
	v, err := probe()
	if err != nil {
		var zero T
		return zero, err
	}
	c.Add(k, v)
	return v, nil
}

// defFacts is what the definitions d of a call hold: whether one that is not a member is in
// a Rust or a JS file, and the paths of all of them.
type defFacts struct {
	rs, js bool
	paths  []string
}

// defsOf reads d once, before the uses and the history are added. d is read from the rows
// of the snapshot at c and the call alone, so the answer is kept for the three: an agent asks
// about one name through explain, impact and tests.
func defsOf(ctx context.Context, r *query.Repo, c git.OID, call function.BuiltinCall, p *parts) (defFacts, error) {
	q := p.with(defsSelect)
	return probeOnce(defProbe, defKey(r, c, p, q), func() (defFacts, error) {
		rd, err := r.Arrow(ctx, query.Named{SQL: q, Args: p.args})
		if err != nil {
			return defFacts{}, err
		}
		defer rd.Release()
		var d defFacts
		for rd.Next() {
			if err := d.read(rd.RecordBatch(), 0); err != nil {
				return defFacts{}, err
			}
		}
		return d, rd.Err()
	})
}

// defsSelect is the facts of d, one row per path: the path and whether it holds a Rust and a
// JS definition that is not a member.
var defsSelect = `SELECT path,
  coalesce(bool_or(container IS NULL AND ` + filerole.EndsWith("path", filerole.RustExts) + `), false),
  coalesce(bool_or(container IS NULL AND ` + extOf("path") + ` IN (` + filerole.JSExtsSQL + `)), false)
FROM d GROUP BY path ORDER BY path`

// defKey is the key of the facts of q, the query defsSelect is in. The key is the query and its
// arguments: tools build d differently from the same args.
func defKey(r *query.Repo, c git.OID, p *parts, q string) langKey {
	h := sha256.Sum256(fmt.Appendf(nil, "%s\x00%v", q, p.args))
	return langKey{r.Position(), c, r.Version(), string(h[:])}
}

// read adds the rows of b to d: the path, rs and js at the columns from, from+1 and from+2.
// A row with no path (no definition) adds nothing.
func (d *defFacts) read(b arrow.RecordBatch, from int) error {
	path, ok := b.Column(from).(interface {
		Value(int) string
		IsNull(int) bool
	})
	rs, ok1 := b.Column(from + 1).(*array.Boolean)
	js, ok2 := b.Column(from + 2).(*array.Boolean)
	if !ok || !ok1 || !ok2 {
		return fmt.Errorf("explain: definitions read as %s", b.Schema())
	}
	for i := range int(b.NumRows()) {
		if path.IsNull(i) {
			continue
		}
		// Value shares the batch's memory, which the reader frees on Release.
		d.paths = append(d.paths, strings.Clone(path.Value(i)))
		d.rs, d.js = d.rs || rs.Value(i), d.js || js.Value(i)
	}
	return nil
}

// narrow is l, the languages of the tree, less those no definition of d is in, for the uses of d:
// the rules of Rust, the relative imports, Swift and Dart only match a definition in a file of
// their language, for the first two one that is not a member. So a Go target needs none of them in
// a tree that holds all four. Swift's read every call and symbol of the tree's Swift files.
func (d defFacts) narrow(l langs) langs {
	in := func(exts []string) bool {
		return slices.ContainsFunc(d.paths, func(p string) bool { return slices.Contains(exts, path.Ext(p)) })
	}
	l.rs, l.js = l.rs && d.rs, l.js && d.js
	l.sw, l.dt = l.sw && in(filerole.SwiftExts), l.dt && in(filerole.DartExts)
	return l
}

// defLangs narrows l to the languages of the definitions a call is about (narrow).
func defLangs(ctx context.Context, r *query.Repo, c git.OID, call function.BuiltinCall, p *parts, l langs) (langs, error) {
	if !l.rs && !l.js && !l.sw && !l.dt {
		return l, nil
	}
	d, err := defsOf(ctx, r, c, call, p)
	if err != nil {
		return l, err
	}
	return d.narrow(l), nil
}

// langProbe keeps the answers of commitLangs and rustMacros per commit, defProbe those of
// defsOf. A langs is a few bytes, so entries bound langProbe; a defFacts holds the paths of
// a name's definitions, so defProbe is also bound in bytes, and a name defined in very many
// files is not kept rather than flushing every other answer.
var (
	langProbe = lrucache.New[langs](1024)
	defProbe  = lrucache.NewWith(lrucache.Options[defFacts]{Entries: 1024, Bytes: 16 << 20, Size: defFactsSize})
)

// defFactsSize weighs d as its paths and their string headers.
func defFactsSize(d defFacts) int64 {
	n := int64(24 * cap(d.paths))
	for _, p := range d.paths {
		n += int64(len(p))
	}
	return n
}

// langsSelect is the languages of a table f of paths: one row, the seven columns of langs.
var langsSelect = `SELECT coalesce(bool_or(` + filerole.EndsWith("path", filerole.RustExts) + `), false),
  coalesce(bool_or(` + extOf("path") + ` IN (` + filerole.JSExtsSQL + `)), false),
  coalesce(bool_or(` + manifestTestRow("path") + `), false), coalesce(bool_or(` + extOf("path") + ` IN (` + filerole.ExtsSQL(filerole.CSharpExts) + `)), false),
  coalesce(bool_or(` + extOf("path") + ` IN (` + filerole.ExtsSQL(filerole.JVMExts) + `)), false),
  coalesce(bool_or(` + extOf("path") + ` IN (` + filerole.ExtsSQL(filerole.SwiftExts) + `)), false),
  coalesce(bool_or(` + extOf("path") + ` IN (` + filerole.ExtsSQL(filerole.DartExts) + `)), false)`

// langsOf is the langs of the first row of b, the columns of langsSelect.
func langsOf(b arrow.RecordBatch) langs {
	v := func(i int) bool { col, ok := b.Column(i).(*array.Boolean); return ok && col.Len() > 0 && col.Value(0) }
	return langs{rs: v(0), js: v(1), manifest: v(2), cs: v(3), jvm: v(4), sw: v(5), dt: v(6)}
}

func probeLangs(ctx context.Context, r *query.Repo, c git.OID) (langs, error) {
	f, err := r.FindQuery(ctx, c, "", "")
	if err != nil {
		return langs{}, err
	}
	defer f.Release()
	rd, err := r.Arrow(ctx, query.Named{SQL: langsSelect + ` FROM (` + f.SQL + `)`, Args: f.Args})
	if err != nil {
		return langs{}, err
	}
	defer rd.Release()
	var l langs
	for rd.Next() {
		if b := rd.RecordBatch(); b.NumRows() > 0 {
			l = langsOf(b)
		}
	}
	return l, rd.Err()
}

// rustMacros says whether a Rust file at c has a test written by a macro (a test_macro row). Only
// then does relevant_tests add the macro stages (rmu, mt). uses says whether a Rust file also has
// a test_macro_use row (an invocation of a macro of another file, issue 932): only then does the
// stage mx link anything, else it is left empty and costs nothing. Kept per commit, like commitLangs.
func rustMacros(ctx context.Context, r *query.Repo, c git.OID) (macros, uses bool, err error) {
	l, err := probeOnce(langProbe, langKey{pos: r.Position(), c: c, call: "rust-macros"}, func() (langs, error) {
		f, err := r.FindQuery(ctx, c, "", "")
		if err != nil {
			return langs{}, err
		}
		defer f.Release()
		narrowed := parts{tables: r.HeadTables(c)}
		rd, err := r.Arrow(ctx, query.Named{SQL: narrowed.with(`SELECT coalesce(bool_or(ti.kind = 'test_macro'), false), coalesce(bool_or(ti.kind = 'test_macro_use'), false) FROM (` + f.SQL + `) tf
JOIN imports ti ON ti.blob_oid = tf.oid AND ti.kind IN ('test_macro', 'test_macro_use') WHERE ` + filerole.EndsWith("tf.path", filerole.RustExts)), Args: f.Args})
		if err != nil {
			return langs{}, err
		}
		defer rd.Release()
		var l langs
		for rd.Next() {
			if b := rd.RecordBatch(); b.NumRows() > 0 {
				col, ok := b.Column(0).(*array.Boolean)
				l.rs = ok && col.Len() > 0 && col.Value(0)
				col, ok = b.Column(1).(*array.Boolean)
				l.uses = ok && col.Len() > 0 && col.Value(0)
			}
		}
		return l, rd.Err()
	})
	return l.rs, l.uses, err
}

// testCommand is the SQL of the command that runs test (a column, may be NULL or empty)
// in the test file path: go test for Go, pytest for Python, cargo test for Rust, npx
// vitest or jest for JavaScript and TypeScript, gradle or mvn for Java and Kotlin, dotnet
// test for C#, ctest for C and C++, NULL for the rest. The other languages' commands name
// their folder, found from the nearest manifest above the file (the join nearJoin over rt):
// cargo test --manifest-path <crate>/Cargo.toml, cd <package> && npx <runner> <file relative
// to it>, cd <project> && gradle test --tests '*.<Class>[.<method>]' (mvn test
// -Dtest=<Class>[#<method>]), cd <project> && dotnet test --filter
// FullyQualifiedName~<Class>[.<method>], cd <folder> && ctest -R <file stem>; at the
// repository root no cd or --manifest-path is added. title (a column) says test is the
// title of an it() or test() call, not a function name: a JavaScript command then adds -t
// '<title>', and without it the whole file runs. A test name or title outside safeName or
// safeTitle adds nothing, and a path outside safePath gives no command. It is NULL when no
// manifest is above the file, or no runner is shown (nearManifests).
func testCommand(path, test, title string, poly bool) string {
	ok := `regexp_matches(` + path + `, '` + safePath + `')`
	name := `regexp_matches(coalesce(` + test + `, ''), '` + safeName + `')`
	// A cargo test target is a top-level tests/<stem>.rs of the crate: relative to the
	// nearest Cargo.toml the file is tests/<stem>.rs. src/tests/x.rs is a module and
	// gets no --test.
	rel := `substr(` + path + `, length(nm.pdir) + 1)`
	stem := `regexp_replace(` + path + `, '^.*/|` + filerole.ExtRegexp(filerole.RustExts) + `$', '', 'g')`
	target := `regexp_matches(substr(` + path + `, length(nm.cdir) + 1), '^tests/[^/]+` + filerole.ExtRegexp(filerole.RustExts) + `$') AND regexp_matches(` + stem + `, '` + safeStem + `')`
	rust := `CASE WHEN nm.cdir IS NULL THEN NULL ELSE '` + testcmd.Cargo + `' || CASE WHEN nm.cdir <> '' THEN '` + testcmd.ManifestPath + `' || nm.cdir || '` + testcmd.CargoToml + `' ELSE '' END ||
      CASE WHEN ` + target + ` THEN '` + testcmd.CargoTarget + `' || ` + stem + ` ELSE '' END ||
      CASE WHEN ` + name + ` THEN ' ' || ` + test + ` ELSE '' END END`
	js := `CASE WHEN nm.runner IS NULL OR NOT regexp_matches(` + rel + `, '` + safePath + `') THEN NULL
      WHEN nm.pdir = '' THEN '` + testcmd.Npx + `' || nm.runner || ' ' || ` + path + `
      ELSE '` + testcmd.Cd + `' || rtrim(nm.pdir, '/') || '` + testcmd.And + testcmd.Npx + `' || nm.runner || ' ' || ` + rel + ` END ||
      CASE WHEN ` + title + ` AND regexp_matches(coalesce(` + test + `, ''), '` + safeTitle + `') THEN '` + testcmd.NpxTitle + `''' || ` + test + ` || '''' ELSE '' END`
	// The class of a Java, Kotlin or C# test is its file name (the convention the test file
	// pattern names), and its method the test name when that is a plain name.
	class := `regexp_replace(` + path + `, '^.*/|` + filerole.ExtRegexp(append(slices.Clone(filerole.JVMExts), filerole.CSharpExts...)) + `$', '', 'g')`
	cstem := `regexp_replace(` + path + `, '^.*/|\.(c|cc|cpp)$', '', 'g')`
	// Gradle's filter matches the qualified name: '*.<Class>' needs a package, so a class in
	// the default package (a file straight under src/<set>/java or kotlin) is named without it.
	pkgDot := `CASE WHEN regexp_matches(` + path + `, '(^|/)src/[^/]+/(java|kotlin)/[^/]+$') THEN '' ELSE '*.' END`
	method := `CASE WHEN ` + name + ` THEN '.' || ` + test + ` ELSE '' END`
	in := func(dir string) string { // the cd into a manifest folder, nothing at the repository root
		return `CASE WHEN ` + dir + ` = '' THEN '' ELSE '` + testcmd.Cd + `' || rtrim(` + dir + `, '/') || '` + testcmd.And + `' END`
	}
	jvm := `CASE WHEN nm.jdir IS NULL THEN NULL
      WHEN nm.jtool = 'mvn' THEN ` + in("nm.jdir") + ` || '` + testcmd.MvnTest + `' || CASE WHEN ` + name + ` THEN '''' || ` + class + ` || '#' || ` + test + ` || '''' ELSE ` + class + ` END
      ELSE ` + in("nm.jdir") + ` || '` + testcmd.GradleTest + `''' || ` + pkgDot + ` || ` + class + ` || ` + method + ` || '''' END`
	dotnet := `CASE WHEN nm.ddir IS NULL THEN NULL ELSE ` + in("nm.ddir") + ` || '` + testcmd.DotnetTest + `''FullyQualifiedName~' || ` + class + ` || ` + method + ` || '''' END`
	cmake := `CASE WHEN nm.kdir IS NULL THEN NULL ELSE ` + in("nm.kdir") + ` || '` + testcmd.Ctest + `' || ` + cstem + ` END`
	more := ""
	if poly { // a tree with none of these files has no row for these branches
		more = `
  WHEN ` + filerole.EndsWith(path, filerole.RustExts) + ` AND ` + ok + ` THEN ` + rust + `
  WHEN regexp_matches(` + path + `, '` + jsTestFile + `') AND ` + ok + ` THEN ` + js + `
  WHEN regexp_matches(` + path + `, '` + filerole.RunnerPatterns(filerole.RunnerJava, filerole.RunnerKotlin) + `') AND ` + ok + ` AND regexp_matches(` + class + `, '` + safeName + `') THEN ` + jvm + `
  WHEN regexp_matches(` + path + `, '` + filerole.RunnerPattern(filerole.RunnerCSharp) + `') AND ` + ok + ` AND regexp_matches(` + class + `, '` + safeName + `') THEN ` + dotnet + `
  WHEN regexp_matches(` + path + `, '` + filerole.RunnerPatterns(filerole.RunnerC, filerole.RunnerCPP) + `') AND ` + ok + ` AND regexp_matches(` + cstem + `, '` + safeStem + `') THEN ` + cmake
	}
	return `CASE WHEN regexp_matches(` + path + `, '` + filerole.RunnerPattern(filerole.RunnerGo) + `') AND ` + ok + ` THEN '` + testcmd.GoTest + `./' || ` + dirOf(path) + ` ||
    CASE WHEN regexp_matches(coalesce(` + test + `, ''), '^(Test|Fuzz|Example)[A-Za-z0-9_]*$') THEN '` + testcmd.GoRun + `''^' || ` + test + ` || '$''' ELSE '' END
  WHEN ` + filerole.EndsWith(path, filerole.PythonExts) + ` AND ` + ok + ` THEN '` + testcmd.Pytest + `' || ` + path + ` ||
    CASE WHEN regexp_matches(coalesce(` + test + `, ''), '` + safeNode + `') THEN '::' || replace(` + test + `, '.', '::') ELSE '' END` + more + `
  END`
}

// typeScope is how typeNames reads a language whose tests are in other folders than the code:
// the files of the language, a declaration of a type (group 1 its name, a capital first so a
// word after "class" in a comment is not one), the scope a file declares (group 1: a
// namespace or a package), the test files, and sees, the SQL condition that a test file text t
// sees the scope sc and the type ty.
type typeScope struct {
	ext, tests, decl, scope, noun string
	sees                          func(sc, ty string) string
	// byFolder links a file that declares no scope (a Java or Kotlin file with no package
	// line, the default package) to the test files of its folder, src/main and src/test alike.
	byFolder bool
}

var (
	csScope = typeScope{
		ext: filerole.ExtRegexp(filerole.CSharpExts) + `$`, tests: filerole.RunnerPattern(filerole.RunnerCSharp), noun: "namespace",
		decl:  `\b(?:record\s+(?:class|struct)|class|struct|interface|enum|record)\s+([A-Z][A-Za-z0-9_]*)`,
		scope: `(?m)^\s*namespace\s+([A-Za-z_][A-Za-z0-9_.]*)`,
		// A test names the namespace by `using <ns>;` or is in <ns> or one below it (a child
		// namespace sees its parents').
		sees: func(sc, _ string) string {
			return `regexp_matches(t.text, '(?m)^\s*(using\s+(static\s+)?|namespace\s+)' || replace(` + sc + `, '.', '\.') || '([\s;.{]|$)')`
		},
	}
	// A Java or Kotlin test is in the package of the class (src/test/java mirrors src/main/java)
	// or imports it, by name or by `<package>.*`; a package below does not see its parents'.
	jvmScope = typeScope{
		byFolder: true, ext: filerole.ExtRegexp(filerole.JVMExts) + `$`, tests: filerole.RunnerPatterns(filerole.RunnerJava, filerole.RunnerKotlin), noun: "package",
		decl:  `\b(?:class|interface|enum|object|record)\s+([A-Z][A-Za-z0-9_]*)`,
		scope: `(?m)^\s*package\s+([A-Za-z_][A-Za-z0-9_.]*)`,
		sees: func(sc, ty string) string {
			pkg := `replace(` + sc + `, '.', '\.')`
			return `(regexp_matches(t.text, '(?m)^\s*package\s+' || ` + pkg + ` || '[ \t]*;?[ \t]*$')
    OR regexp_matches(t.text, '(?m)^\s*import\s+(static\s+)?' || ` + pkg + ` || '\.(' || ` + ty + ` || '|\*)([\s;.]|$)'))`
		},
	}
)

// typeNames is csn: the tests in any folder that name a changed type of C#, Java or Kotlin.
// ahto parses no C# or Kotlin (and a Java test lives in src/test, not by the code), so there
// are no call rows, and a test's import names a package or a namespace, not a path. The rule
// reads the text (blob_contents, which may not hold a file: then no row). A changed file is
// the types it declares (and the type its file name gives, the convention), in the scope it
// declares, so a file of several types links by each; a test file names one when it mentions
// the type as a word and sees the scope (typeScope.sees). The types and the scope hold only
// word characters and dots, so neither is a regex.
//
// A name target (only: name) has no definition in a language ahto does not parse, so the
// files that declare the type are the change: name is that type (a plain name, or the last
// part of a dotted one), read only when no definition matched.
func typeNames(l langs, name string) string {
	var parts []string
	for _, sc := range []struct {
		on bool
		typeScope
	}{{l.cs, csScope}, {l.jvm, jvmScope}} {
		if sc.on {
			parts = append(parts, sc.query(name))
		}
	}
	return strings.Join(parts, "\nUNION ALL\n")
}

func (x typeScope) query(name string) string {
	changed, only := `SELECT DISTINCT path FROM chg`, ""
	if name != "" {
		only = ` AND ty = '` + name + `'`
		changed += `
    UNION SELECT f.path FROM f JOIN blob_contents bc ON bc.blob_oid = f.oid
    WHERE NOT EXISTS (SELECT 1 FROM d) AND regexp_matches(f.path, '` + x.ext + `') AND NOT regexp_matches(f.path, '` + x.tests + `')
      AND regexp_matches(bc.text, '` + x.decl[:len(x.decl)-len(`([A-Z][A-Za-z0-9_]*)`)] + name + `\b')`
	}
	// A scope-less file is in the scope of its folder: the tests of that folder name it.
	noScope, where, join := "", `' of `+x.noun+` ' || c.sc`, x.sees("c.sc", "c.ty")
	if x.byFolder {
		folder := func(p string) string {
			return `regexp_replace(` + dirOf(p) + `, '(^|/)src/(main|test)/', '\1src/_/')`
		}
		noScope = ` OR sc = ''`
		where = `' of ' || CASE WHEN c.sc = '' THEN 'folder ' || ` + dirOf("c.path") + ` ELSE '` + x.noun + ` ' || c.sc END`
		join = `(c.sc <> '' AND ` + join + `) OR (c.sc = '' AND ` + folder("t.path") + ` = ` + folder("c.path") + `
    AND NOT regexp_matches(t.text, '` + x.scope + `'))`
	}
	return `SELECT t.path, 'names ' || c.ty || ` + where + ` AS why, c.path AS d_path
FROM (SELECT * FROM (SELECT ch.path, regexp_extract(bc.text, '` + x.scope + `', 1) AS sc,
      unnest(list_distinct(list_append(regexp_extract_all(bc.text, '` + x.decl + `', 1), regexp_replace(ch.path, '^.*/|` + x.ext + `', '', 'g')))) AS ty
    FROM (` + changed + `) ch JOIN f ON f.path = ch.path JOIN blob_contents bc ON bc.blob_oid = f.oid
    WHERE regexp_matches(ch.path, '` + x.ext + `') AND NOT regexp_matches(ch.path, '` + x.tests + `'))
  WHERE (sc <> ''` + noScope + `) AND regexp_matches(ty, '` + safeName + `')` + only + `) c
JOIN (SELECT f.path, bc.text FROM f JOIN blob_contents bc ON bc.blob_oid = f.oid WHERE regexp_matches(f.path, '` + x.tests + `')) t
  ON regexp_matches(t.text, '\b' || c.ty || '\b') AND (` + join + `)`
}

// macroTests is mt: the Rust tests a macro writes, one row per test a call reaches (issue 924).
// A macro_rules macro that writes tests has a test_macro_def row, and each invocation of it a
// test_macro_call row (the invocation's bytes and line, the macro in path, the test it makes
// in name when the invocation says it, else empty). A call in the macro's body reaches every
// test the macro makes, and a call in an invocation's arguments the tests of that invocation,
// each at the invocation's line. A test of no known name is left to the whole-file rule.
var macroTests = `SELECT cc.path, mc.start_line::BIGINT AS line, mc.name AS test, 'function' AS tk, ` + whyCalls("cc.", "near0") + ` AS why, cc.near0 AS near, true AS forced, cc.d_path
FROM cc JOIN imports md ON md.blob_oid = cc.blob_oid AND md.kind = 'test_macro_def' AND cc.start_byte BETWEEN md.start_byte AND md.end_byte
JOIN imports mc ON mc.blob_oid = cc.blob_oid AND mc.kind = 'test_macro_call' AND mc.path = md.name AND mc.name <> ''
UNION ALL
SELECT cc.path, mc.start_line::BIGINT, mc.name, 'function', ` + whyCalls("cc.", "near0") + `, cc.near0, true, cc.d_path
FROM cc JOIN imports mc ON mc.blob_oid = cc.blob_oid AND mc.kind = 'test_macro_call' AND mc.name <> ''
  AND cc.start_byte BETWEEN mc.start_byte AND mc.end_byte
UNION ALL
SELECT x.cpath, x.line, x.cname, 'function', ` + whyCalls("cc.", "near0") + `, cc.near0, true, cc.d_path
FROM cc JOIN mx x ON x.d_blob = cc.blob_oid AND cc.start_byte BETWEEN x.ds AND x.de AND x.cname <> ''`

// macroFilled is the arguments of an invocation (args) and the template filled with them. A brace in an argument becomes a
// space, so an argument is never filled itself; with either the result is no identifier. A template over 256 bytes is not
// filled.
const macroFilled = `CASE WHEN mu.name = '' THEN NULL ELSE string_split(replace(mu.name, '{', ' '), chr(31)) END AS args,
    CASE WHEN length(tp.name) <= 256 THEN replace(replace(replace(replace(tp.name, '{0}', coalesce(args[1], '')), '{1}', coalesce(args[2], '')), '{2}', coalesce(args[3], '')), '{3}', coalesce(args[4], '')) ELSE '' END`

// macroLinks is mx: the invocations of a macro that sit in another Rust file than its
// definition (issue 932), one row per invocation and test fn of the macro, with the name the
// invocation gives (empty when it cannot be read). The invocation (a test_macro_use row) is
// linked by the macro's name, and only when one file of the commit defines that name: a name
// defined in two files (or a file that has its own definition, which the same-file rule in
// macroTests serves first) is not guessed at, and its macro keeps the whole-file fallback.
// The name is the macro's template ({0} to {3}, a test_macro_tpl row) filled with the
// invocation's arguments, and read only when the argument count is the macro's and the result
// is an identifier.
var macroLinks = `SELECT d_blob, ds, de, cpath, line,
  CASE WHEN tpl <> '' AND args IS NOT NULL AND len(args) = nargs AND regexp_matches(nm, '^[A-Za-z_][A-Za-z0-9_]*$') THEN nm ELSE '' END AS cname
FROM (SELECT md.blob_oid AS d_blob, md.start_byte AS ds, md.end_byte AS de, mf.path AS cpath, mu.start_line::BIGINT AS line,
    tp.name AS tpl, try_cast(tp.alias AS INTEGER) AS nargs, ` + macroFilled + ` AS nm
  FROM (SELECT md.* FROM (SELECT md.*, count(*) OVER (PARTITION BY md.name) AS n
      FROM f tf JOIN imports md ON md.blob_oid = tf.oid AND md.kind = 'test_macro_def' WHERE ` + filerole.EndsWith("tf.path", filerole.RustExts) + `) md WHERE n = 1) md
  JOIN imports tp ON tp.blob_oid = md.blob_oid AND tp.kind = 'test_macro_tpl' AND tp.path = md.name
  JOIN imports mu ON mu.kind = 'test_macro_use' AND mu.path = md.name AND mu.blob_oid <> md.blob_oid
  JOIN f mf ON mf.oid = mu.blob_oid AND ` + filerole.EndsWith("mf.path", filerole.RustExts) + `)`

// rustMacroRanges is rmu: the byte ranges of Rust files in which a call is a test because a
// test macro is not told by name (issue 927), one macro at a time. A macro that writes tests
// leaves its own definition (its body's calls) when no invocation of it is in the file or one
// of its invocations gives no name, and each invocation that gives no name leaves its own
// bytes (the calls in its arguments). A macro whose every invocation is named is not here:
// macroTests links its calls to those tests only (an invocation in another file counts too, mx). So a file with a named macro and another
// macro used only elsewhere keeps the fallback for the second.
var rustMacroRanges = `SELECT tf.path, md.start_byte AS s, md.end_byte AS e
FROM f tf JOIN imports md ON md.blob_oid = tf.oid AND md.kind = 'test_macro_def' WHERE ` + filerole.EndsWith("tf.path", filerole.RustExts) + `
  AND (NOT EXISTS (SELECT 1 FROM imports mc WHERE mc.blob_oid = tf.oid AND mc.kind = 'test_macro_call' AND mc.path = md.name)
      AND NOT EXISTS (SELECT 1 FROM mx WHERE mx.d_blob = md.blob_oid AND mx.ds = md.start_byte)
    OR EXISTS (SELECT 1 FROM imports mc WHERE mc.blob_oid = tf.oid AND mc.kind = 'test_macro_call' AND mc.path = md.name AND mc.name = '')
    OR EXISTS (SELECT 1 FROM mx WHERE mx.d_blob = md.blob_oid AND mx.ds = md.start_byte AND mx.cname = ''))
UNION ALL
SELECT tf.path, mc.start_byte, mc.end_byte
FROM f tf JOIN imports mc ON mc.blob_oid = tf.oid AND mc.kind = 'test_macro_call' AND mc.name = '' WHERE ` + filerole.EndsWith("tf.path", filerole.RustExts) + ``

// relevantTests is relevant_tests: the tests that call or use what a change reaches,
// nearest first, then the other test files in the changed directories.
func relevantTests(ctx context.Context, r *query.Repo, c git.OID, call function.BuiltinCall, p *parts) (string, []any, error) {
	target, err := addChange(ctx, r, c, call, p)
	if err != nil {
		return "", nil, err
	}
	l, err := commitLangs(ctx, r, c)
	if err != nil {
		return "", nil, err
	}
	// A name target is a type a language ahto does not parse declares, read as text.
	typeName, unless := "", ""
	if target == targetSymbol && (l.cs || l.jvm) {
		typeName = plainTypeName(call.Args["name"])
	}
	var names string
	if l.cs || l.jvm {
		if target == targetSymbol && typeName == "" {
			names = "" // a pattern or a qualified name is not a type
		} else {
			names = typeNames(l, typeName)
		}
	}
	if names != "" {
		p.sql("csn", names)
		if typeName != "" {
			unless = `EXISTS (SELECT 1 FROM csn)`
		}
	}
	nf, args := notFound(c, call, target, unless, p.unread)
	p.sql("nf", nf, args...)
	need := l.manifest
	// A Rust test in a src file (mod tests), or a Swift test in a file not named for one, is a
	// test file by its #[test] or @Test function: the call
	// is a test when its caller is one (an import row of kind test_fn names it). A macro that
	// writes tests makes the calls inside its own body tests, unless its invocations give the names
	// of the tests (macroTests): then only a macro with an invocation of no known name, or with
	// no invocation at all (the macro is used elsewhere), keeps that rule, per macro (rmu).
	inFile, mt := "", ""
	macros, uses := false, false
	if need && l.rs {
		if macros, uses, err = rustMacros(ctx, r, c); err != nil {
			return "", nil, err
		}
	}
	if need {
		inFile = ` OR (` + filerole.EndsWith("path", append(slices.Clone(filerole.RustExts), filerole.SwiftExts...)) + ` AND EXISTS (SELECT 1 FROM f tf JOIN imports ti ON ti.blob_oid = tf.oid AND ti.kind = 'test_fn'
    WHERE tf.path = u.path AND ti.name = u.test))
`
		if l.rs && macros {
			if uses {
				p.sql("mx", macroLinks)
			} else {
				p.sql("mx", `SELECT * FROM (`+macroLinks+`) WHERE false`)
			}
			p.sql("rmu", rustMacroRanges)
			inFile += ` OR EXISTS (SELECT 1 FROM rmu WHERE rmu.path = u.path AND u.start_byte BETWEEN rmu.s AND rmu.e)`
			p.sql("mt", macroTests)
			mt = `
  UNION ALL SELECT path, line, test, tk, why, near, forced, NULL::BIGINT, d_path FROM mt`
		}
	}
	cs := ""
	if names != "" {
		cs = `
  UNION ALL SELECT path, NULL::BIGINT, NULL::VARCHAR, 'file', why, 2, false, NULL::BIGINT, d_path FROM csn`
	}
	// reaches is which changed files a test reaches, asked for by `ahto check affected` so
	// it knows the files no test covers.
	reaches := "NULL::VARCHAR"
	if call.Args["reaches"] == "yes" {
		reaches = `string_agg(DISTINCT d_path, chr(10) ORDER BY d_path)`
	}
	p.sql("linked", `SELECT path, min(line)::BIGINT AS line, nullif(test, '') AS test, string_agg(DISTINCT why, ', ' ORDER BY why) AS why, min(near) AS near,
  bool_or(tk = 'test') AS title, `+reaches+` AS reaches
FROM (SELECT path, line, caller AS test, ckind AS tk, `+whyCalls("", "near")+` AS why, near, false AS forced, start_byte::BIGINT AS start_byte, d_path FROM callers
  UNION ALL SELECT path, line, "user", ukind, 'uses ' || d_name, 0, false, NULL::BIGINT, d_path FROM refs`+cs+mt+`) u
WHERE (forced OR `+isTestFile("path", need)+inFile+`) GROUP BY path, test`)
	rows := `SELECT 0 AS o, 0 AS near, path, NULL::BIGINT AS line, name AS test, section || ': ' || detail AS why, false AS title, NULL::VARCHAR AS reaches FROM nf
  UNION ALL
  SELECT 1, near, path, line, test, why, title, reaches FROM linked
  UNION ALL
  SELECT 2, 99, f.path, NULL, NULL, 'in the directory of the change', false, NULL::VARCHAR
  FROM f WHERE ` + isTestFile("f.path", need) + ` AND ` + dirOf("f.path") + ` IN (SELECT ` + dirOf("path") + ` FROM chg)
    AND f.path NOT IN (SELECT path FROM linked)`
	// cut is the rows, nearest first and cut to the limit; the commands are built after the
	// cut, so a regex runs on at most limit rows and not on every candidate row.
	cut := `SELECT o, near, path, line, test, why, title, reaches FROM (
  ` + rows + `
) ORDER BY o, near, path, line NULLS FIRST LIMIT ` + limit(call)
	if !need {
		// A Go or Python tree: no manifest stage and no join; a projection keeps the order of the cut.
		return `SELECT path, line, test, why, CASE WHEN o = 0 THEN NULL ELSE ` + testCommand("path", "test", "false", false) + ` END AS command, reaches FROM (` + cut + `)`, nil, nil
	}
	p.sql("rt", cut)
	p.sql("manifests", manifests)
	p.sql("near_manifests", nearManifests)
	return `SELECT rt.path, rt.line, rt.test, rt.why, CASE WHEN rt.o = 0 THEN NULL ELSE ` + testCommand("rt.path", "rt.test", "rt.title", true) + ` END AS command, rt.reaches
FROM ` + nearJoin + ` ORDER BY rt.o, rt.near, rt.path, rt.line NULLS FIRST`, nil, nil
}

// plainTypeName is the type a relevant_tests name target asks for, when it is a plain name or
// a dotted one (the last part is the type), and "" otherwise (a pattern is not a type).
func plainTypeName(name string) string {
	if i := strings.LastIndex(name, "."); i >= 0 {
		name = name[i+1:]
	}
	if safeNameRe.MatchString(name) {
		return name
	}
	return ""
}

var safeNameRe = regexp.MustCompile(safeName)
