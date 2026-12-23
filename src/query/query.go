// Package query runs SQL over a lake (atlas/rfc/0004, Query engine). It opens DuckDB in
// memory through src/adapters/duckdb and creates one view per table over the files the
// current manifest names, never a glob, so a half-written run is never read.
package query

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	driver "github.com/duckdb/duckdb-go/v2"
	"golang.org/x/sync/errgroup"

	"github.com/inorbithr/ahto/src/adapters/duckdb"
	"github.com/inorbithr/ahto/src/adapters/parquet"
	"github.com/inorbithr/ahto/src/filerole"
	"github.com/inorbithr/ahto/src/git"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/perf"
	"github.com/inorbithr/ahto/src/runs"
)

// repoTables are the tables with a repo_id column; their views hide removed repositories.
var repoTables = []string{
	lake.TableRepositories, lake.TableRemotes, lake.TableCrawlRuns, lake.TableRefUpdates, lake.TableRepoCommits,
	lake.TableAuthorLogins,
}

// Engine is an in-memory DuckDB with a view per lake table.
// WarmObserver is told how long one step of the head load took for one repository: step is
// "chain", "head_reach" or "rust", name the repository's display name.
type WarmObserver func(step, name string, took time.Duration)

type Engine struct {
	// warmObs, if set, hears each per-repository step of the head load (SetWarmObserver).
	warmObs WarmObserver
	// names are the display names of the repositories Repo was called for, by id, for the
	// timing lines (the head load opens every repository before head_reach).
	names sync.Map
	db    *duckdb.DB
	m     lake.Manifest
	dir   string // the lake directory, absolute
	// snapshot is lake.Position of the lakes the engine reads; empty for the run views alone.
	snapshot string
	// spill is the temporary spill folder open made, removed on Close; empty when the
	// caller named one.
	spill string
	// memory is the engine's memory_limit and threads its thread count, as openViews set them.
	memory  string
	threads int
	// derived is whether path_changes matches changes, so browse.go reads it.
	derived bool

	// fp_chain, the first-parent chains of browse.go, made on first use.
	chainSeq  atomic.Int64
	chainOnce sync.Once
	chainErr  error

	// listed_files, the trees find.go lists with git, made on first use.
	listSeq  atomic.Int64
	listOnce sync.Once
	listErr  error

	// the macros, made before the first statement that names one.
	macroOnce sync.Once
	macroErr  error
	// headFilesOnce chooses the body of head_files (headFiles).
	headFilesOnce sync.Once
	headFilesErr  error

	// head_reach, the commits each repository's default branch reaches (heads.go), made
	// on first use; headFilled holds the repositories it has rows for.
	headMu     sync.Mutex
	headFilled map[string]bool
	headKept   map[string]headKept // by repository id: what was filled, from which snapshot
	headPrev   map[string]headKept // the rows the previous lake state's engine filled
	headWalks  int                 // repositories whose graph was walked, not reused
	argFilled  map[string]bool     // the names repo_arg has been asked for

	// keptTmpOnce removes the temporary files an earlier crash left in warm/, once
	// (keptfile.go). rustDerives counts the Rust row derivations (rustAll), rustFiles the kept
	// files read instead (WarmRust).
	keptTmpOnce sync.Once
	rustDerives atomic.Int64
	rustFiles   atomic.Int64

	// l is the lake, for the bare mirrors find.go lists old trees from. With several lakes
	// (OpenLakes) it is the first, and others are the rest, in the order they were given.
	l      *lake.Lake
	others []part
	// owner is, with several lakes, the index in [l, others...] of the lake whose rows
	// stand for each repository: the first where it is not removed.
	owner map[string]int
	// views are the select of each table's view, by name, each made on its first use.
	views map[string]*lazyView
	// shapes are the columns of each view the shadow put in place, by name (columns).
	shapes sync.Map
	// locked is whether LockDown ran: client SQL then calls only the table functions
	// readOnly allows.
	locked atomic.Bool
	// git runs git ls-tree on a mirror, made on first use.
	gitOnce sync.Once
	git     *git.Runner
	gitErr  error
}

// latest are the tables that keep the history of a row: their view has the latest row
// per key. repositories orders by row_seq; the others by the manifest order of their files
// (a data file name starts with the manifest seq) and the row's place in its file.
var latest = map[string]struct{ key, order string }{
	lake.TableRepositories: {"repo_id", "row_seq DESC"},
	lake.TableRepoCommits:  {"repo_id, commit_oid", ""},
	lake.TableSubmodules:   {"gitmodules_blob_oid, name", ""},
	lake.TableLanguages:    {"language", ""},
	lake.TableAuthorLogins: {"repo_id, author_email", ""},
}

// macros are the table macros over the views (atlas/rfc/0004, Views). Their columns,
// which the README lists too:
//
//   - files_at(root): path, mode, kind, oid. Every path under the root tree root that is
//     not a tree, as git ls-tree -r lists it: kind is file, exec, symlink, gitlink or
//     other, oid the blob or the commit of a gitlink. path is NULL when the path is not
//     valid UTF-8 (tree_files keeps the bytes in path_raw).
//   - commits_of(repo): the columns of commits, for each commit the repository reaches.
//     repo is an id, or a name as crawl.Catalog.Find takes one (owner/name, a URL) when it
//     is a literal (heads.go fills repo_arg first).
//   - commits_of(repo, 'head'): repo_id and the columns of commits, for each commit the
//     default branch of the repository's last snapshot reaches: the commits git log lists
//     at HEAD, where the one-argument form has every crawled branch's too (heads.go fills
//     head_reach first). repo is named as in the one-argument form; NULL is every
//     repository's, one row per repository and commit, so a query compares repositories
//     by grouping on repo_id.
//   - commits_of(repo, rev): the head form at rev in place of the default branch: a commit
//     id, a branch, a tag or HEAD, what git log <rev> lists (heads.go fills head_reach
//     under repo@rev first).
//   - head_tree(repo): a scalar, the root tree of the commit the default branch of the
//     repository's last snapshot points at, or the commit of a detached HEAD.
//   - head_files(repo): the columns of files_at, for head_tree(repo). It reads tree_files
//     alone once headFiles has seen that tree_files has the head of every repository.
var macros = []string{
	// files_at reads tree_files when it has the root, and walks tree_entries otherwise:
	// the walk starts from nothing when tree_files has the root. DuckDB still scans
	// tree_entries for the walk then (2 s on golang/go), so FindQuery reads tree_files
	// itself when it has the root.
	`CREATE MACRO files_at(root) AS TABLE
SELECT path, mode, kind, oid FROM tree_files WHERE tree_oid = root
UNION ALL (
WITH RECURSIVE walk(tree_oid, prefix) AS (
  SELECT root, '' WHERE NOT EXISTS (SELECT 1 FROM tree_files WHERE tree_oid = root)
  UNION ALL
  SELECT e.target_oid, w.prefix || e.name || '/'
  FROM walk w JOIN tree_entries e ON e.tree_oid = w.tree_oid
  WHERE e.kind = 'tree'
)
SELECT w.prefix || e.name AS path, e.mode, e.kind, e.target_oid AS oid
FROM walk w JOIN tree_entries e ON e.tree_oid = w.tree_oid
WHERE e.kind <> 'tree')`,
	// Two branches, not one OR: with an argument DuckDB cannot fold at bind time (a scalar
	// subquery, a column) the OR kept it from a hash join, and a query over the head form
	// of a subquery took 1.6 s where the same query over the literal took 40 ms. The
	// second branch of the one-argument form is a name (repo_arg), the first an id.
	`CREATE MACRO commits_of(repo) AS TABLE
SELECT c.* FROM commits c JOIN repo_commits rc ON rc.commit_oid = c.commit_oid
WHERE rc.repo_id = repo
UNION ALL
SELECT c.* FROM commits c JOIN repo_commits rc ON rc.commit_oid = c.commit_oid
JOIN repo_arg a ON a.repo_id = rc.repo_id WHERE a.arg = repo,
(repo, mode) AS TABLE
SELECT h.repo_id, c.* FROM commits c JOIN head_reach h ON h.commit_oid = c.commit_oid
WHERE mode = 'head' AND h.arg = repo
UNION ALL
SELECT h.repo_id, c.* FROM commits c JOIN head_reach h ON h.commit_oid = c.commit_oid
WHERE mode = 'head' AND repo IS NULL AND h.arg = h.repo_id
UNION ALL
SELECT h.repo_id, c.* FROM commits c JOIN head_reach h ON h.commit_oid = c.commit_oid
WHERE mode <> 'head' AND h.arg = repo || '@' || mode`,
	`CREATE MACRO head_tree(repo) AS (
  SELECT c.tree_oid
  FROM (SELECT snapshot_id FROM crawl_runs WHERE repo_id = repo ORDER BY run_id DESC LIMIT 1) r
  JOIN snapshots s ON s.snapshot_id = r.snapshot_id
  LEFT JOIN refs f ON f.snapshot_id = s.snapshot_id AND f.name = s.head_target AND s.head_state <> 'detached'
  JOIN commits c ON c.commit_oid = CASE WHEN s.head_state = 'detached' THEN s.head_target ELSE coalesce(f.peeled_oid, f.target_oid) END
)`,
	`CREATE MACRO head_files(repo) AS TABLE
SELECT * FROM files_at(head_tree(repo))`,
}

// headFilesFlat is head_files with no walk, for a lake whose tree_files has every head.
// files_at reads all of tree_entries even when its walk starts from nothing: on golang/go
// that spilled gigabytes and ran out of memory for a question with LIMIT 2.
const headFilesFlat = `CREATE OR REPLACE MACRO head_files(repo) AS TABLE
SELECT path, mode, kind, oid FROM tree_files WHERE tree_oid = head_tree(repo)`

// headsNotListed counts the heads tree_files does not have: a repository crawled a moment
// ago, before the derive stage. The empty tree (SHA-1 and SHA-256) has no files to list.
const headsNotListed = `SELECT count(*) FROM (SELECT DISTINCT head_tree(repo_id) AS oid FROM repositories) h
WHERE h.oid IS NOT NULL
  AND h.oid NOT IN ('4b825dc642cb6eb9a060e54bf8d69288fbee4904', '6ef19b41225c5369f1c104d45d8d85efa9b057b53b14b4b9b939dd74decc5321')
  AND NOT EXISTS (SELECT 1 FROM tree_files t WHERE t.tree_oid = h.oid)`

// macroNames are the names of macros, in lower case.
var macroNames = []string{"files_at", "commits_of", "head_tree", "head_files"}

// withMacros creates the macros once per engine when q may call one: q holds the name of
// a macro in any case (a name in a string or a comment creates them too, which is harmless).
// DuckDB binds the body of a macro when it is created, which reads the files of every
// table it names (tree_files, tree_entries, commits, refs and four more): about 14 ms of
// every command at open, for macros most commands never call (atlas/studies/0008).
// Statements run with no cancel, so a request that stops while they run does not leave
// the engine without its macros.
func (e *Engine) withMacros(ctx context.Context, q string) error {
	if e.dir == "" {
		return nil // an engine with no lake (OpenRuns): the macros read its tables
	}
	lower := strings.ToLower(q)
	if !slices.ContainsFunc(macroNames, func(n string) bool { return strings.Contains(lower, n) }) {
		return nil
	}
	if err := e.makeMacros(ctx); err != nil {
		return err
	}
	if strings.Contains(lower, "head_files") {
		if err := e.headFiles(ctx); err != nil {
			return err
		}
	}
	if !strings.Contains(lower, "commits_of") {
		return nil
	}
	return e.fillArgs(ctx, q)
}

// headFiles takes the walk out of head_files when no head needs it, once per engine: the
// engine reads one manifest, so the answer does not change.
func (e *Engine) headFiles(ctx context.Context) error {
	e.headFilesOnce.Do(func() {
		ctx := context.WithoutCancel(ctx)
		var missing int64
		if err := e.db.QueryRowContext(ctx, headsNotListed).Scan(&missing); err != nil {
			e.headFilesErr = fmt.Errorf("query: head_files: %w", err)
			return
		}
		if missing > 0 {
			return
		}
		if _, err := e.db.ExecContext(ctx, headFilesFlat); err != nil {
			e.headFilesErr = fmt.Errorf("query: head_files: %w", err)
		}
	})
	return e.headFilesErr
}

// makeMacros creates head_reach and the macros, once per engine.
func (e *Engine) makeMacros(ctx context.Context) error {
	e.macroOnce.Do(func() {
		ctx := context.WithoutCancel(ctx)
		// commits_of binds head_reach and repo_arg, so the tables are there before the macros.
		if _, err := e.db.ExecContext(ctx, headReachTable+";\n"+repoArgTable); err != nil {
			e.macroErr = fmt.Errorf("query: head_reach: %w", err)
			return
		}
		// One call runs them all: a call per statement cost about 1.5 ms each in cgo and
		// DuckDB's per-call setup. Only when it fails, one at a time names the statement
		// that did.
		if _, err := e.db.ExecContext(ctx, strings.Join(macros, ";\n")); err == nil {
			return
		}
		for _, stmt := range macros {
			if _, err := e.db.ExecContext(ctx, "CREATE OR REPLACE"+strings.TrimPrefix(stmt, "CREATE")); err != nil {
				e.macroErr = fmt.Errorf("query: %s: %w", strings.SplitN(stmt, " AS", 2)[0], err)
				return
			}
		}
	})
	return e.macroErr
}

// Open reads the lake's current manifest and opens an engine over it. A table with no
// files is an empty view with its columns.
func Open(ctx context.Context, l *lake.Lake) (*Engine, error) {
	return open(ctx, l, false, "", queryMemory(l))
}

// queryMemory is the memory_limit of the engine that answers queries.
func queryMemory(l *lake.Lake) string { return l.Settings().Limits.QueryLimit(lake.HostMemory()) }

// stageMemory is the memory_limit of an engine a stage opens next to it: the one place the
// stage share is chosen (lake.limits.stage_memory, else half of query_memory).
func stageMemory(l *lake.Lake) string { return l.Settings().Limits.StageLimit(lake.HostMemory()) }

// OpenStage is Open for a stage of a run (the parse stage's candidates and measure): an
// engine that opens next to the one that answers queries, so it gets the share of
// lake.limits.stage_memory that stageMemory gives, and a stage opens one at a
// time. Together with the gateway's engine the two stay within what Limits.GoMemoryLimit
// leaves for DuckDB.
func OpenStage(ctx context.Context, l *lake.Lake) (*Engine, error) {
	return open(ctx, l, false, "", stageMemory(l))
}

// functions are the Go functions every query may call.
var functions = []duckdb.Function{
	// file_role(path, language, generated) is the role src/filerole gives a file, the
	// same the crawl writes into file_versions.role; it fills that column for a lake
	// crawled before the column was. A NULL argument gives NULL.
	duckdb.Scalar3("file_role", func(_ context.Context, path, language string, generated bool) (string, error) {
		return filerole.Of(path, language, generated), nil
	}),
	// decl_signature(line, name, signature) is the declaration as written, up to its body: see DeclSignature.
	duckdb.Scalar3("decl_signature", func(_ context.Context, line, name, signature string) (string, error) {
		return DeclSignature(line, name, signature), nil
	}),
}

// DeclSignature is the signature of a declaration as written: the text of its own line
// before the name (func (s *Server) , export async function ), the name, and the parsed
// signature (type parameters, parameters and results, whitespace collapsed). The line is
// the declaration's name line; when the signature does not follow the name there (an arrow
// function, a type, a multi-line header) the line itself is answered, trimmed and without
// a trailing opening brace. An empty line (the file text is not held) gives the name and the
// parsed signature, as stored.
func DeclSignature(line, name, signature string) string {
	return capSignature(declSignature(line, name, signature))
}

// maxSignature is the most bytes of a signature answered: a minified file has one huge line.
const maxSignature = 300

func capSignature(s string) string {
	if len(s) <= maxSignature {
		return s
	}
	return strings.ToValidUTF8(s[:maxSignature], "") + "..."
}

func declSignature(line, name, signature string) string {
	line = strings.TrimSpace(line)
	if line == "" {
		return name + signature
	}
	if signature != "" {
		for i := strings.LastIndex(line, name); i >= 0; i = strings.LastIndex(line[:i], name) {
			rest := line[i+len(name):]
			if i > 0 && isIdentByte(line[i-1]) || strings.HasPrefix(rest, " ") || !strings.HasPrefix(rest, signature[:1]) {
				continue
			}
			return line[:i] + name + signature
		}
	}
	return strings.TrimSpace(strings.TrimSuffix(line, "{"))
}

func isIdentByte(b byte) bool {
	return b == '_' || b == '$' || b >= '0' && b <= '9' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= 0x80
}

// open is Open. With raw, each view has every row of its files: removed repositories are
// not hidden and the latest tables keep their history, as storage gc needs. spill, when
// set, is where DuckDB spills what does not fit in memory. When it is empty the engine
// spills into a folder of its own under the lake's tmp/, removed on Close, else under the
// system temporary folder (spillFolder): DuckDB's own default is .tmp in the working
// directory, which a service may not write (systemd ProtectSystem=strict runs ahto serve in
// a read-only /), and a system temporary folder on a tmpfs makes spill memory (#1209).
// memory is the engine's memory_limit.
func open(ctx context.Context, l *lake.Lake, raw bool, spill, memory string) (*Engine, error) {
	defer perf.Span(ctx, "engine.open")()
	dir, err := filepath.Abs(l.Dir())
	if err != nil {
		return nil, err
	}
	m := l.Current()
	views, err := lakeViews(dir, m, raw)
	if err != nil {
		return nil, err
	}
	e, err := openViews(ctx, views, l.Settings().Limits, memory, spill, l.TmpDir())
	if err != nil {
		return nil, err
	}
	e.m, e.dir, e.l = m, dir, l
	e.snapshot = lake.Position(l)
	e.derived = ReadModelsCurrent(e.m)
	return e, nil
}

// lakeViews are the views of one lake, as open has them.
func lakeViews(dir string, m lake.Manifest, raw bool) (map[string]*lazyView, error) {
	var removed []string
	for id, st := range m.Repos {
		if st.Removed && !raw {
			removed = append(removed, duckdb.QuoteText(id))
		}
	}
	slices.Sort(removed)
	// The lake's tables are views that are not in the catalog: a query that names one gets
	// its select from the replacement scan, as query('<select>'), which DuckDB plans as the
	// subquery itself. Creating them as views bound every one at open, reading the footer
	// of each of their files: about 40 ms of a 0.19 s `ahto files` for tables that command
	// never reads (atlas/studies/0008). A view is bound on every use anyway, so a query
	// costs the same either way. The catalog does not list them (SHOW TABLES); Tables does.
	// Each select is made on the view's first use, as making it reads its files' footers
	// (readParquetOf).
	views := make(map[string]*lazyView, len(lake.Tables)+1)
	for _, t := range lake.Tables {
		views[t] = lazy(func() (string, error) { return view(t, dir, m.Files(t), removed, raw) })
	}
	views["syntax_tree"] = lazy(func() (string, error) { return parseView(dir, m), nil })
	for _, t := range m.Derived() {
		views[t] = lazy(func() (string, error) { return "SELECT * FROM " + readParquet(dir, m.Files(t), false), nil })
	}
	return views, nil
}

// lazyView is the select of a view, made once, on its first use.
type lazyView struct {
	once sync.Once
	make func() (string, error)
	sel  string
	err  error
}

// lazy is the view whose select make makes.
func lazy(make func() (string, error)) *lazyView { return &lazyView{make: make} }

// get is the view's select, made on the first call.
func (v *lazyView) get() (string, error) {
	v.once.Do(func() { v.sel, v.err = v.make(); v.make = nil })
	return v.sel, v.err
}

// OpenRuns opens an engine with the run views only, for a gateway that has no lake yet: a
// gateway that only dispatches agents still answers SQL over its runs (atlas/rfc/0033).
// Every lake table is missing from it, and LockDown lets it read no file.
func OpenRuns(ctx context.Context, s lake.Settings) (*Engine, error) {
	return openViews(ctx, map[string]*lazyView{}, s.Limits, s.Limits.QueryLimit(lake.HostMemory()), "", lake.TmpDir(s.Dir))
}

// openViews opens DuckDB with views as the lake's tables, and the run views, limited to
// memory and to the threads lim.EngineThreads gives for it, and spilling into spill, or,
// when that is empty, into a folder under tmp (see open and spillFolder). Every engine is opened here. The caller sets the engine's lake, manifest, directory
// and derived.
func openViews(ctx context.Context, views map[string]*lazyView, lim lake.Limits, memory, spill, tmp string) (*Engine, error) {
	// The run views read the live run table through their table functions, and only in a
	// query the caller was admitted to (runs.go).
	for _, v := range runs.Views {
		sel := "SELECT * FROM " + v.Name + "()"
		views[v.Name] = lazy(func() (string, error) { return sel, nil })
	}
	own := ""
	var err error
	if spill == "" {
		if own, err = spillFolder(tmp); err != nil {
			return nil, fmt.Errorf("query: spill folder: %w", err)
		}
		spill = own
	}
	warnTmpfs(spill)
	var s duckdb.Settings
	s.SetDefaults()
	s.TempDirectory = spill
	s.MaxTempDirectorySize = spillCap(lim, spill)
	s.MemoryLimit = memory
	var rule string
	s.Threads, rule = lim.EngineThreads(runtime.GOMAXPROCS(0), memory, lake.HostMemory())
	logThreads(s.Threads, runtime.GOMAXPROCS(0), memory, rule)
	endDB := perf.Span(ctx, "engine.duckdb")
	db, err := duckdb.OpenWith(ctx, s, duckdb.Options{
		Functions: slices.Concat(functions, runFunctions()),
		ReplacementScan: func(name string) (string, []any, error) {
			if v, ok := views[strings.ToLower(name)]; ok {
				sel, err := v.get()
				if err != nil {
					return "", nil, err
				}
				return "query", []any{sel}, nil
			}
			return "", nil, nil
		},
	})
	endDB()
	if err != nil {
		if own != "" {
			_ = os.RemoveAll(own)
		}
		return nil, err
	}
	e := &Engine{db: db, spill: own, views: views, memory: memory, threads: s.Threads}
	observed(e, true)
	defer perf.Span(ctx, "engine.views")()
	// A lake file never changes once written, so DuckDB may keep each file's footer (its
	// row groups and their min and max) instead of reading it on every query. The setting
	// is global and set once: a per-connection init statement fails after LockDown.
	// A join whose small side has up to this many rows becomes a filter on the scan of the
	// big side, so a walk of a tree reads the row groups of its trees only (find.go dirsOf).
	// The macros that read tables come with the first statement that names one
	// (withMacros); hide_emails reads none, so it costs nothing to make here.
	if _, err := db.ExecContext(ctx, "SET GLOBAL parquet_metadata_cache = true;\nSET GLOBAL dynamic_or_filter_threshold = 10000;\n"+hideEmailsMacro); err != nil {
		_ = e.Close()
		return nil, fmt.Errorf("query: settings: %w", err)
	}
	return e, nil
}

// view is the select of the view of table t over files.
func view(t, dir string, files []string, removed []string, raw bool) (string, error) {
	if len(files) == 0 {
		src, err := relation(t, dir, nil, false)
		return "SELECT * FROM " + src, err
	}
	sel, place := "*", false
	lt, isLatest := latest[t]
	isLatest = isLatest && !raw
	if isLatest && lt.order == "" {
		sel, place, lt.order = "* EXCLUDE (filename, file_row_number)", true, "filename DESC, file_row_number DESC"
	}
	src, err := relation(t, dir, files, place)
	if err != nil {
		return "", err
	}
	stmt := fmt.Sprintf("SELECT %s FROM %s", sel, src)
	if len(removed) > 0 && slices.Contains(repoTables, t) {
		stmt += " WHERE repo_id NOT IN (" + strings.Join(removed, ", ") + ")"
	}
	if isLatest {
		stmt += fmt.Sprintf(" QUALIFY row_number() OVER (PARTITION BY %s ORDER BY %s) = 1", lt.key, lt.order)
	}
	return stmt, nil
}

// relation is the rows of table t in files (paths relative to the lake directory dir) as
// a parenthesised select, with place as readParquet has it. A column added to the schema
// after these files were written (file_versions.role) is in none of them; the empty typed
// select gives it, as NULL, so every column of the schema is always there. With no files
// it is that empty select alone.
func relation(t, dir string, files []string, place bool) (string, error) {
	return relationOf(t, absPaths(dir, files), place)
}

// relationOf is relation over absolute paths.
func relationOf(t string, paths []string, place bool) (string, error) {
	cols, err := lake.Columns(t)
	if err != nil {
		return "", err
	}
	typed := make([]string, len(cols))
	for i, c := range cols {
		typed[i] = fmt.Sprintf("CAST(NULL AS %s) AS %s", c.Type, duckdb.QuoteName(c.Name))
	}
	empty := "SELECT " + strings.Join(typed, ", ") + " WHERE false"
	if len(paths) == 0 {
		return "(" + empty + ")", nil
	}
	return fmt.Sprintf("(SELECT * FROM %s UNION ALL BY NAME %s)", readParquetOf(paths, place), empty), nil
}

// readParquet is the read_parquet call over files, paths relative to the lake directory
// dir. With place, each row also has its file's path (filename) and its place in that
// file (file_row_number).
func readParquet(dir string, files []string, place bool) string {
	return readParquetOf(absPaths(dir, files), place)
}

// absPaths are files, paths relative to the lake directory dir, as absolute paths.
func absPaths(dir string, files []string) []string {
	paths := make([]string, len(files))
	for i, f := range files {
		paths[i] = filepath.Join(dir, filepath.FromSlash(f))
	}
	return paths
}

// readParquetOf is readParquet over absolute paths: one read_parquet over each group of
// files with the same schema (parquet.Schema), the groups' rows put together by column
// name. union_by_name over every file did the same, but read every file's footer to bind
// each query that named it: 12 ms for tree_entries' 139 files and 50 ms for comments' 679
// on a lake of ten repositories, against 1 to 3 ms grouped (#644). The schemas come from
// the footers once per file and process (bySchema). If one cannot be read, it is
// union_by_name over every file, as before.
//
// explicit_cardinality tells DuckDB how many rows a group has. On its own it takes the rows of
// the first file times the number of files: with a small file first it took the 101 million
// calls of a lake for 0.2 million, and kept them in memory for a join, not the few thousand
// blobs on its other side (atlas/adr/0061).
func readParquetOf(abs []string, place bool) string {
	opts := ""
	if place {
		opts = ", filename = true, file_row_number = true"
	}
	list := func(abs []string) string {
		paths := make([]string, len(abs))
		for i, p := range abs {
			paths[i] = duckdb.QuoteText(p)
		}
		return "[" + strings.Join(paths, ", ") + "]"
	}
	if len(abs) <= 1 {
		return fmt.Sprintf("read_parquet(%s%s)", list(abs), opts)
	}
	groups, err := bySchema(abs)
	if err != nil {
		return fmt.Sprintf("read_parquet(%s, union_by_name = true%s)", list(abs), opts)
	}
	read := func(g schemaGroup) string {
		return fmt.Sprintf("read_parquet(%s, explicit_cardinality = %d%s)", list(g.paths), g.rows, opts)
	}
	if len(groups) == 1 {
		return read(groups[0])
	}
	sels := make([]string, len(groups))
	for i, g := range groups {
		sels[i] = "SELECT * FROM " + read(g)
	}
	return "(" + strings.Join(sels, " UNION ALL BY NAME ") + ")"
}

// schemas is the fileSchema of each file bySchema read, by absolute path. A lake file never
// changes once written (its name holds its manifest's sequence number and its run's id),
// so one read serves every engine of the process.
var schemas sync.Map

type fileSchema struct {
	schema string
	rows   int64
}

// schemaGroup is files of one schema, and the rows of all of them.
type schemaGroup struct {
	paths []string
	rows  int64
}

// bySchema groups paths by their files' schema, in the order each schema first appears,
// reading the footers not read before side by side.
func bySchema(paths []string) ([]schemaGroup, error) {
	var g errgroup.Group
	g.SetLimit(16)
	for _, p := range paths {
		if _, ok := schemas.Load(p); ok {
			continue
		}
		g.Go(func() error {
			s, n, err := parquet.FileSchema(p)
			if err != nil {
				return err
			}
			schemas.Store(p, fileSchema{s, n})
			return nil
		})
	}
	if err := g.Wait(); err != nil {
		return nil, err
	}
	var out []schemaGroup
	at := map[string]int{}
	for _, p := range paths {
		v, _ := schemas.Load(p)
		s := v.(fileSchema)
		i, ok := at[s.schema]
		if !ok {
			i = len(out)
			at[s.schema] = i
			out = append(out, schemaGroup{})
		}
		out[i].paths = append(out[i].paths, p)
		out[i].rows += s.rows
	}
	return out, nil
}

// Close closes the database.
func (e *Engine) Close() error {
	err := e.db.Close()
	observed(e, false)
	if e.spill != "" {
		err = errors.Join(err, os.RemoveAll(e.spill))
	}
	return err
}

// Result is the columns and rows of a query. Each cell is a value as database/sql scans
// it into any.
type Result struct {
	Columns []string
	// Types is the DuckDB type name of each column (BIGINT, DOUBLE, VARCHAR).
	Types []string
	Rows  [][]any
}

// SQL runs q with its ? parameters bound to args and returns every row. q may hold several
// statements separated by semicolons: DuckDB runs them in order on one connection, and
// the result is the last one's.
func (e *Engine) SQL(ctx context.Context, q string, args ...any) (Result, error) {
	if err := e.withMacros(ctx, q); err != nil {
		return Result{}, err
	}
	rows, err := e.db.QueryContext(ctx, q, args...)
	if err != nil {
		return Result{}, dbError(err)
	}
	defer func() { _ = rows.Close() }()
	res, err := collect(rows)
	return res, dbError(err)
}

// Each runs q like SQL but hands fn one row at a time, in order, and keeps none of them,
// so a stream can send the first rows before DuckDB has read the last. An error from fn
// stops the query and is returned.
func (e *Engine) Each(ctx context.Context, q string, args []any, fn func(row []any) error) error {
	if err := e.withMacros(ctx, q); err != nil {
		return err
	}
	rows, err := e.db.QueryContext(ctx, q, args...)
	if err != nil {
		return dbError(err)
	}
	defer func() { _ = rows.Close() }()
	_, _, err = scan(rows, nil, fn)
	return dbError(err)
}

// dbError is a DuckDB error as a *duckdb.SQLError, which reads as DuckDB's own text when
// the engine gives its errors as JSON (LockDown); any other error as it is.
func dbError(err error) error {
	if se, ok := duckdb.AsSQLError(err); ok {
		return se
	}
	return err
}

// Operator is one node of a query profile, depth first from the root.
type Operator struct {
	Depth int    `json:"depth"`
	Name  string `json:"name"`
	// Rows is the rows the operator produced, -1 when DuckDB does not say.
	Rows int64 `json:"rows"`
	// Seconds is the time spent in the operator.
	Seconds float64 `json:"seconds"`
	// Metrics are every metric DuckDB reported for the node.
	Metrics map[string]string `json:"metrics"`
}

// Explain runs q to the end, as EXPLAIN ANALYZE does, and returns DuckDB's profile of it:
// the root, which holds the query's totals, then each operator, depth first. DuckDB keeps
// no profile of a query it answers from Parquet metadata alone, such as a bare count(*).
func (e *Engine) Explain(ctx context.Context, q string, args ...any) ([]Operator, error) {
	if err := e.withMacros(ctx, q); err != nil {
		return nil, err
	}
	info, err := e.db.Profile(ctx, q, args...)
	if err != nil {
		if strings.Contains(err.Error(), "no profiling information") {
			return nil, fmt.Errorf("query: DuckDB kept no profile of this query; it may be answered from file metadata alone: %w", err)
		}
		return nil, err
	}
	// The root's children are the operator tree and groups of query metrics (time, memory,
	// IO, planner); an operator has a type.
	root := Operator{Name: "QUERY", Rows: -1, Metrics: map[string]string{}}
	var ops []driver.ProfilingInfo
	for _, c := range info.Children {
		if _, ok := c.Metrics["type"]; ok {
			ops = append(ops, c)
			continue
		}
		maps.Copy(root.Metrics, c.Metrics)
	}
	maps.Copy(root.Metrics, info.Metrics)
	root.Seconds = metricFloat(root.Metrics, "total_time", "latency")
	if r, err := strconv.ParseInt(root.Metrics["rows_returned"], 10, 64); err == nil {
		root.Rows = r
	}
	out := []Operator{root}
	var walk func(n driver.ProfilingInfo, depth int)
	walk = func(n driver.ProfilingInfo, depth int) {
		op := Operator{Depth: depth, Name: n.Metrics["type"], Rows: -1, Metrics: n.Metrics}
		if name := n.Metrics["name"]; name != "" {
			op.Name = name
		}
		if r, err := strconv.ParseInt(n.Metrics["intermediate_rows"], 10, 64); err == nil {
			op.Rows = r
		}
		op.Seconds = metricFloat(n.Metrics, "timing", "operator_timing")
		out = append(out, op)
		for _, c := range n.Children {
			walk(c, depth+1)
		}
	}
	for _, o := range ops {
		walk(o, 1)
	}
	return out, nil
}

// metricFloat is the first of keys in m that is a number, 0 when none is.
func metricFloat(m map[string]string, keys ...string) float64 {
	for _, k := range keys {
		if f, err := strconv.ParseFloat(m[k], 64); err == nil {
			return f
		}
	}
	return 0
}

// Export writes the result of q to path in one of ExportFormats and returns the number of
// rows: an Arrow IPC stream for FormatArrow, else through DuckDB's COPY. compression is
// one of adapters.ParquetCodecs, for parquet only.
func (e *Engine) Export(ctx context.Context, q, path, format, compression string) (int64, error) {
	if err := e.withMacros(ctx, q); err != nil {
		return 0, err
	}
	if !slices.Contains(ExportFormats, format) {
		return 0, fmt.Errorf("format %q is not one of %s", format, strings.Join(ExportFormats, ", "))
	}
	if format == FormatArrow {
		if compression != "" {
			return 0, fmt.Errorf("compression is for parquet, not %s", format)
		}
		return e.exportArrow(ctx, q, path)
	}
	return e.db.Export(ctx, q, path, format, duckdb.ParquetOptions{Compression: compression})
}

func collect(rows *sql.Rows) (Result, error) {
	var res Result
	cols, types, err := scan(rows, nil, func(row []any) error {
		res.Rows = append(res.Rows, row)
		return nil
	})
	if err != nil {
		return Result{}, err
	}
	res.Columns, res.Types = cols, types
	return res, nil
}

// scan hands head the column names and their DuckDB type names, when head is not nil,
// then fn each row of rows, each cell as database/sql scans it into any, and returns the
// names and types.
func scan(rows *sql.Rows, head func(cols, types []string) error, fn func(row []any) error) ([]string, []string, error) {
	cols, err := rows.Columns()
	if err != nil {
		return nil, nil, err
	}
	types := typeNames(rows, len(cols))
	if head != nil {
		if err := head(cols, types); err != nil {
			return nil, nil, err
		}
	}
	civil := civilColumns(rows)
	for rows.Next() {
		cells := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range cells {
			ptrs[i] = &cells[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return nil, nil, err
		}
		for i, layout := range civil {
			if t, ok := cells[i].(time.Time); ok {
				cells[i] = t.Format(layout)
			}
		}
		if err := fn(cells); err != nil {
			return nil, nil, err
		}
	}
	return cols, types, rows.Err()
}

// typeNames is the DuckDB type name of each of the n columns of rows.
func typeNames(rows *sql.Rows, n int) []string {
	cts, err := rows.ColumnTypes()
	if err != nil || len(cts) != n {
		return nil
	}
	out := make([]string, n)
	for i, t := range cts {
		out[i] = t.DatabaseTypeName()
	}
	return out
}

// civilColumns is the layout of each DATE and TIME column of rows, by index. The driver
// scans both as a time.Time, which a client would read as a midnight UTC timestamp
// ("2026-11-26T00:00:00Z") or a time on 1 January of year 1; a date is "2026-11-26" and
// a time "15:04:05.999999" (an MCP play, 2026-11-27).
func civilColumns(rows *sql.Rows) map[int]string {
	types, err := rows.ColumnTypes()
	if err != nil {
		return nil
	}
	var out map[int]string
	for i, t := range types {
		layout := map[string]string{"DATE": time.DateOnly, "TIME": "15:04:05.999999"}[t.DatabaseTypeName()]
		if layout == "" {
			continue
		}
		if out == nil {
			out = map[int]string{}
		}
		out[i] = layout
	}
	return out
}

// Table is a lake table as query tables prints it, counted from the manifest.
type Table struct {
	Name  string `json:"name"`
	Files int    `json:"files"`
	Rows  int64  `json:"rows"`
	Bytes int64  `json:"bytes"`
}

// Tables returns every table of the schema, then every derived table a function wrote
// (lake.TableNames, the order every table listing uses), each with the files, rows and
// bytes the lakes of ms store, summed (rows two lakes both hold count twice).
func Tables(ms ...lake.Manifest) []Table {
	names := lake.TableNames(lake.DerivedOf(ms...))
	out := make([]Table, 0, len(names))
	for _, name := range names {
		t := Table{Name: name}
		for _, m := range ms {
			t.Files += len(m.Tables[name])
			t.Rows += m.Rows(name)
			for _, f := range m.Tables[name] {
				t.Bytes += f.Bytes
			}
		}
		out = append(out, t)
	}
	return out
}

// SetWarmObserver sets the observer of the head-load steps; call it before the warm-up starts.
func (e *Engine) SetWarmObserver(f WarmObserver) { e.warmObs = f }

// observe reports one finished step of one repository, if there is an observer.
func (e *Engine) observe(step, name string, start time.Time) {
	if e.warmObs != nil {
		e.warmObs(step, name, time.Since(start))
	}
}

// observeDur is observe for a step whose time is already measured.
func (e *Engine) observeDur(step, name string, d time.Duration) {
	if e.warmObs != nil {
		e.warmObs(step, name, d)
	}
}

// unnamedRepo labels a repository no Repo call has named yet; never its internal id.
const unnamedRepo = "(unnamed repository)"

// nameOf is the display name Repo was given for id, or unnamedRepo.
func (e *Engine) nameOf(id string) string {
	if n, ok := e.names.Load(id); ok {
		return n.(string)
	}
	return unnamedRepo
}
