package query

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/inorbithr/ahto/src/adapters/duckdb"
	"github.com/inorbithr/ahto/src/filelist"
	"github.com/inorbithr/ahto/src/filerole"
	"github.com/inorbithr/ahto/src/git"
	lrucache "github.com/inorbithr/ahto/src/internal/lru"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/perf"
)

// The questions a code browser asks of one repository (atlas/rfc/0005): resolve a ref,
// list the files or one directory of a tree, the first-parent history of a path, a file
// and a commit. `ahto files`, `ahto history` and the SourceService of `ahto serve` all
// read through here.

// ErrNotInLake is the error of an object, path or page token the lake does not have.
var ErrNotInLake = errors.New("is not in the lake")

// ErrInvalid is the error of a question that is wrong in itself, whatever the lake holds.
var ErrInvalid = errors.New("invalid argument")

// kindError is an error with its own text that is one of ErrNotInLake or ErrInvalid.
type kindError struct {
	msg  string
	kind error
}

func (e kindError) Error() string { return e.msg }
func (e kindError) Unwrap() error { return e.kind }

func notFound(format string, args ...any) error {
	return kindError{fmt.Sprintf(format, args...), ErrNotInLake}
}

// PathError is the error of a path that is not in a snapshot: it names the whole path
// asked for, not its first missing segment. It is one of ErrNotInLake; the gateway
// answers it with the reason PathNotFound.
type PathError struct {
	Path   string
	Commit git.OID
}

func (e PathError) Error() string {
	return fmt.Sprintf("path %q is not in the tree of %s", e.Path, e.Commit)
}
func (e PathError) Unwrap() error { return ErrNotInLake }

// PathNotFound is the reason the gateway gives a PathError (an ErrorInfo of the error's
// details); RepositoryNotFound is the reason of a repository that is not in the lake.
const (
	PathNotFound       = "path_not_found"
	RepositoryNotFound = "repository_not_found"
)

// Ambiguous is the reason the gateway gives an AmbiguousError.
const Ambiguous = "ambiguous"

// AmbiguousError is the error of a revision (a short commit id) that more than one commit
// of a repository starts with. It is one of ErrInvalid: the request is what is wrong, not
// the lake. Candidates are the full ids it matches (at most two are read).
type AmbiguousError struct {
	Name       string
	Repo       string
	Candidates []string
}

func (e AmbiguousError) Error() string {
	return fmt.Sprintf("%s names more than one commit of %s; give more digits", e.Name, e.Repo)
}
func (e AmbiguousError) Unwrap() error { return ErrInvalid }

func invalid(format string, args ...any) error {
	return kindError{fmt.Sprintf(format, args...), ErrInvalid}
}

// maxChains is how many first-parent chains a repository keeps in the engine. A chain of
// golang/go is 69,002 rows; a head on a kept chain reuses it from its place.
const maxChains = 8

// Repo is one repository of the engine's manifest and its last snapshot. It is safe for
// concurrent use and lives as long as its engine.
type Repo struct {
	e *Engine
	// Row is the repository's row of repositories.
	Row lake.RepositoryRow
	// Snapshot is the id of the repository's last snapshot.
	Snapshot string

	mu      sync.Mutex
	g       *graph // the commit graph, loaded on the first walk (graph.go)
	reached []*reached
	p       *people // the authors of g's commits, loaded on the first count (graph.go)
	pg      *graph  // the graph p was loaded for
	chains  []*chain
	listed  []listed // the last trees find.go listed with git into listed_files, newest last
	// listMu lets one request at a time list a tree, so two never list the same one.
	listMu sync.Mutex

	// own is the relation of the repository's own rows of changes, found on first use
	// (scope.go).
	ownMu sync.Mutex
	own   map[string]string

	// branch is the snapshot's default branch once read: a snapshot never changes, and every
	// repository listing asks for it per repository.
	branchMu sync.Mutex
	branch   *string

	// mm is the .mailmap at the snapshot's HEAD, read once when mmRead (people.go).
	mmMu   sync.Mutex
	mm     *git.Mailmap
	mmRead bool
	// ak is the SQL relation of the authors the .mailmap joins, read once when akRead (people.go).
	ak     string
	akRead bool

	// lg is the repository's author_logins, read once when lgRead (logins.go).
	lgMu   sync.Mutex
	lg     Logins
	lgRead bool

	// Lookups that never change for a snapshot, each a DuckDB round trip of 1 to 3 ms that
	// ran before every agent tool's query (atlas/rfc/0042): Head by kind, the tree of a
	// commit, and whether tree_files has a root tree. Errors are not kept.
	heads    *lrucache.Cache[git.OID]
	trees    *lrucache.Cache[string]
	hasFiles *lrucache.Cache[bool]
	rustTree *lrucache.Cache[*rustSets]   // the derived Rust rows of a tree and a path prefix, nil when none (rustmod.go)
	rustFull *lrucache.Cache[[][2]string] // the derived Rust rows of a whole tree
	rustMu   *sync.Mutex                  // one derive at a time (rustAll); shared with the Repo KeepFrom copies

	// hf is the files of the default branch head's root tree, once IndexHeads read them.
	hf atomic.Pointer[headFiles]
	// hu is the files of the default branch head that call or name each symbol, once
	// IndexHeadUses read them.
	hu atomic.Pointer[headUses]
}

// headFiles is every path under one root tree that is not a tree, from tree_files, and
// every directory that holds one. It never changes once built.
type headFiles struct {
	tree  string
	files map[string]Entry
	dirs  map[string]struct{}
}

// hasExt reports whether the tree holds a file whose name ends in one of exts.
func (h *headFiles) hasExt(exts []string) bool {
	for p := range h.files {
		for _, ext := range exts {
			if strings.HasSuffix(p, ext) {
				return true
			}
		}
	}
	return false
}

// has reports whether path is a file or a directory of the tree.
func (h *headFiles) has(path string) bool {
	if _, ok := h.files[path]; ok {
		return true
	}
	_, ok := h.dirs[path]
	return ok
}

// chain is a first-parent chain held in the engine's fp_chain table: oids[0] is its head
// and pos its place along the chain.
type chain struct {
	id   int64
	oids []string
	pos  map[string]int
	refs int
}

// lookEntries is how many commit trees and tree_files answers a Repo keeps.
const lookEntries = 4096

// rustTreeEntries is how many (tree, path prefix) Rust row sets a Repo keeps: each is a string of
// constants as large as the tree's derived rows, so it is held to a small count.
const rustTreeEntries = 64

// Repo opens row for reading. It fails for a repository with no snapshot yet.
func (e *Engine) Repo(row lake.RepositoryRow) (*Repo, error) {
	snap := e.m.Repos[row.RepoID].LastSnapshot
	if snap == "" {
		return nil, notFound("%s has no snapshot yet; crawl it first", row.DisplayName)
	}
	// A call that only has the id (revOids passes it as the name) must not replace a real name.
	if row.DisplayName != row.RepoID {
		e.names.Store(row.RepoID, row.DisplayName)
	}
	return &Repo{e: e, Row: row, Snapshot: snap,
		heads: lrucache.New[git.OID](2), trees: lrucache.New[string](lookEntries), hasFiles: lrucache.New[bool](lookEntries), rustTree: lrucache.New[*rustSets](rustTreeEntries), rustFull: lrucache.New[[][2]string](4), rustMu: new(sync.Mutex)}, nil
}

// Ref returns the object id a ref of the last snapshot points at, peeled when peeled is
// true: name is a full ref name or a branch or tag name.
func (r *Repo) Ref(ctx context.Context, name string, peeled bool) (git.OID, bool, error) {
	col := "target_oid"
	if peeled {
		col = "coalesce(peeled_oid, target_oid)"
	}
	for _, full := range []string{name, "refs/heads/" + name, "refs/tags/" + name} {
		end := perf.Span(ctx, "head.ref")
		res, err := r.e.SQL(ctx, "SELECT "+col+" FROM refs WHERE snapshot_id = ? AND name = ?", r.Snapshot, full)
		end()
		if err != nil {
			return "", false, err
		}
		if len(res.Rows) > 0 {
			return git.OID(res.Rows[0][0].(string)), true, nil
		}
	}
	return "", false, nil
}

// RefInfo is a branch or a tag of the last snapshot.
type RefInfo struct {
	// Name is the full ref name; Kind is "branch" or "tag".
	Name, Kind string
	// Target is the object the ref points at; Commit is what it leads to after peeling.
	Target, Commit string
	// Selected is whether the crawl selected the ref.
	Selected bool
}

// Refs lists the branches and tags of the last snapshot in name order. kind is "branch",
// "tag" or empty for both; any other kind is invalid. A ref whose name is not valid UTF-8
// has no name and is left out.
func (r *Repo) Refs(ctx context.Context, kind string) ([]RefInfo, error) {
	var where string
	switch kind {
	case "":
		where = "(name LIKE 'refs/heads/%' OR name LIKE 'refs/tags/%')"
	case "branch":
		where = "name LIKE 'refs/heads/%'"
	case "tag":
		where = "name LIKE 'refs/tags/%'"
	default:
		return nil, invalid("kind %q is not branch or tag", kind)
	}
	res, err := r.e.SQL(ctx, "SELECT name, target_oid, coalesce(peeled_oid, target_oid), selected FROM refs WHERE snapshot_id = ? AND name IS NOT NULL AND "+where+" ORDER BY name", r.Snapshot)
	if err != nil {
		return nil, err
	}
	out := make([]RefInfo, 0, len(res.Rows))
	for _, row := range res.Rows {
		ri := RefInfo{Name: row[0].(string), Kind: "branch", Target: row[1].(string), Commit: row[2].(string)}
		if strings.HasPrefix(ri.Name, "refs/tags/") {
			ri.Kind = "tag"
		}
		ri.Selected, _ = row[3].(bool)
		out = append(out, ri)
	}
	return out, nil
}

// Peel follows a tag to what it points at and a commit to its tree until it reaches an
// object of kind to, "commit" or "tree".
func (r *Repo) Peel(ctx context.Context, o git.OID, to string) (git.OID, error) {
	for range 16 {
		end := perf.Span(ctx, "head.peel")
		res, err := r.e.SQL(ctx, `SELECT 'commit', tree_oid FROM commits WHERE commit_oid = $1
UNION ALL SELECT 'tag', target_oid FROM tags WHERE tag_oid = $1
UNION ALL SELECT 'tree', tree_oid FROM trees WHERE tree_oid = $1 LIMIT 1`, string(o))
		end()
		if err != nil {
			return "", err
		}
		if len(res.Rows) == 0 {
			return "", fmt.Errorf("object %s %w", o, ErrNotInLake)
		}
		switch kind := res.Rows[0][0].(string); kind {
		case to:
			return o, nil
		case "tree":
			return "", invalid("object %s is a tree, not a %s", o, to)
		}
		o = git.OID(res.Rows[0][1].(string))
	}
	return "", invalid("object %s: more than 16 tags to peel", o)
}

// At resolves rev to an object of kind to ("commit" or "tree"): empty and HEAD are the
// snapshot's default branch, else a ref of the last snapshot, else a full object id. A
// ref the snapshot records but the crawl did not select is refused with what to do.
func (r *Repo) At(ctx context.Context, rev, to string) (git.OID, error) {
	if rev == "" || rev == "HEAD" {
		return r.Head(ctx, to)
	}
	o, ok, err := r.Ref(ctx, rev, true)
	if err != nil {
		return "", err
	}
	if !ok {
		if _, _, perr := git.ParseOID(rev); perr == nil {
			o, err := r.Peel(ctx, git.OID(strings.ToLower(rev)), to)
			if err != nil || to != "commit" {
				return o, err
			}
			// The commits table is the whole lake's: a full id of another repository's
			// commit peels too, so check that it is one of r's (an MCP retest, 2026-11-27).
			_, err = r.commitTree(ctx, o)
			return o, err
		}
		if !isHexPrefix(rev) {
			return "", notFound("%q is not a ref of the last snapshot of %s nor a commit id", rev, r.Row.DisplayName)
		}
		c, err := r.Expand(ctx, rev)
		if err != nil {
			return "", err
		}
		return r.Peel(ctx, c, to)
	}
	p, err := r.Peel(ctx, o, to)
	if errors.Is(err, ErrNotInLake) {
		return "", notFound("%s of %s points at %s, which was not crawled; crawl it (--branch, --tag, --all-branches) or name a crawled ref or commit id", rev, r.Row.DisplayName, o)
	}
	return p, err
}

// MinPrefix is the fewest hex digits Expand takes, as git's core.abbrev minimum.
const MinPrefix = 4

func isHexPrefix(s string) bool {
	return len(s) >= MinPrefix && len(s) < 64 && strings.Trim(strings.ToLower(s), "0123456789abcdef") == ""
}

// Expand turns a commit id into a full one: a full id as it is, a prefix of at least
// MinPrefix hex digits into the one commit of the repository that starts with it, as git
// takes a short id. A prefix of two commits or of none is refused with what to do.
func (r *Repo) Expand(ctx context.Context, id string) (git.OID, error) {
	if id == "" {
		return "", invalid("a commit id is needed; Resolve turns a branch, tag or HEAD into one")
	}
	if o, _, err := git.ParseOID(id); err == nil {
		return o, nil
	}
	if !isHexPrefix(id) {
		return "", invalid("commit %q is not a commit id (at least %d hex digits); Resolve turns a branch, tag or HEAD into one", id, MinPrefix)
	}
	p := strings.ToLower(id)
	res, err := r.e.SQL(ctx, "SELECT commit_oid FROM repo_commits WHERE repo_id = ? AND starts_with(commit_oid, ?) ORDER BY commit_oid LIMIT 2", r.Row.RepoID, p)
	if err != nil {
		return "", err
	}
	switch len(res.Rows) {
	case 0:
		return "", notFound("no commit of %s starts with %s", r.Row.DisplayName, p)
	case 1:
		return git.OID(res.Rows[0][0].(string)), nil
	}
	ids := make([]string, len(res.Rows))
	for i, row := range res.Rows {
		ids[i], _ = row[0].(string)
	}
	return "", AmbiguousError{Name: p, Repo: r.Row.DisplayName, Candidates: ids}
}

// HoldersOf is the ids of the repositories with a commit whose id is or starts with id (at
// least MinPrefix hex digits), at most two: a call that names a commit but no repository
// reads the one repository that holds it. An id that is not hex has none.
func (e *Engine) HoldersOf(ctx context.Context, id string) ([]string, error) {
	if _, _, err := git.ParseOID(id); err != nil && !isHexPrefix(id) {
		return nil, nil
	}
	res, err := e.SQL(ctx, "SELECT DISTINCT repo_id FROM repo_commits WHERE starts_with(commit_oid, ?) ORDER BY repo_id LIMIT 2", strings.ToLower(id))
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(res.Rows))
	for _, row := range res.Rows {
		out = append(out, row[0].(string))
	}
	return out, nil
}

// HoldersOfCommits is the ids of all repositories with each of the commits, sorted, by the commit as
// it was asked for: whole, or its first 12 hex digits or more. One that no repository has is left
// out. It is one read of the commits however many are asked for.
func (e *Engine) HoldersOfCommits(ctx context.Context, commits []string) (map[string][]string, error) {
	out := make(map[string][]string, len(commits))
	res, err := e.SQL(ctx, `SELECT DISTINCT q.id, c.repo_id FROM repo_commits c
JOIN (SELECT unnest(?::VARCHAR[]) AS id) q ON left(c.commit_oid, 12) = left(q.id, 12) AND starts_with(c.commit_oid, q.id)
WHERE length(q.id) >= 12 ORDER BY ALL`, commits)
	if err != nil {
		return nil, err
	}
	for _, row := range res.Rows {
		id := row[0].(string)
		out[id] = append(out[id], row[1].(string))
	}
	return out, nil
}

// HoldersOfPath is the ids of the repositories whose default branch head has a file or a
// directory at path, sorted: a read that names a path but no repository reads the one
// repository that has it. It walks every head's tree at once, one query per part of the
// path, like dirsOf: 116 ms for a three-part path over the ten repositories of a local
// lake, against 221 ms for a Lookup per repository run side by side (2026-12-03). A
// repository without a head is left out.
func (e *Engine) HoldersOfPath(ctx context.Context, repos []*Repo, path string) ([]string, error) {
	path, err := cleanPath(path)
	if err != nil || path == "" {
		return nil, err
	}
	// at is each tree reached so far and the repositories that reach it; indexed is the
	// repositories IndexHeads answers for, with no query.
	at := map[string][]string{}
	var indexed []string
	endHeads := perf.Span(ctx, "holders.heads")
	if err := e.ResolveHeads(ctx, repos); err != nil {
		return nil, err
	}
	for _, r := range repos {
		head, err := r.Head(ctx, "commit")
		if err != nil {
			continue
		}
		tree, err := r.commitTree(ctx, head)
		if err != nil {
			continue
		}
		if hf := r.hf.Load(); hf != nil && hf.tree == tree {
			if hf.has(path) {
				indexed = append(indexed, r.Row.RepoID)
			}
			continue
		}
		at[tree] = append(at[tree], r.Row.RepoID)
	}
	endHeads()
	for part := range strings.SplitSeq(path, "/") {
		if len(at) == 0 {
			break
		}
		trees := make([]string, 0, len(at))
		for t := range at {
			trees = append(trees, t)
		}
		endPart := perf.Span(ctx, "holders.part")
		res, err := e.SQL(ctx, `SELECT e.tree_oid, e.kind, e.target_oid
FROM (SELECT unnest(?::VARCHAR[]) AS tree_oid) d
JOIN tree_entries e ON e.tree_oid = d.tree_oid
WHERE e.name = ?`, trees, part)
		endPart()
		if err != nil {
			return nil, err
		}
		next := map[string][]string{}
		for _, row := range res.Rows {
			// A file is keyed by its kind too, so it never matches a tree at the next part.
			to := row[2].(string)
			if k := row[1].(string); k != "tree" {
				to = k + ":" + to
			}
			next[to] = append(next[to], at[row[0].(string)]...)
		}
		at = next
	}
	out := indexed
	for _, ids := range at {
		out = append(out, ids...)
	}
	slices.Sort(out)
	return slices.Compact(out), ctx.Err()
}

// IndexHeads reads, in one query, the files of the default branch head's root tree of
// every repository in repos that ResolveHeads resolved, from tree_files, and keeps them on
// each: HoldersOfPath then answers those repositories with no query, and FileTimed takes
// the entry of a file at the head from them instead of walking the tree, one query per part
// of the path. A first read with a path and no repository on a local lake spent 61 to
// 92 ms in the walk and about 45 ms more in the walk again and the entry (#644,
// 2026-12-03). A root tree_files does not have is left to the walk.
func (e *Engine) IndexHeads(ctx context.Context, repos []*Repo) error {
	defer perf.Span(ctx, "heads.index")()
	byTree := map[string][]*Repo{}
	var trees []string
	for _, r := range repos {
		// The tree of the head commit, as HoldersOfPath finds it: Head may have kept only
		// the commit; after ResolveHeads the tree is kept too and costs no query.
		c, ok := r.heads.Get("commit")
		if !ok || r.hf.Load() != nil {
			continue
		}
		t, err := r.commitTree(ctx, c)
		if err != nil {
			continue // a read of the head says why
		}
		if _, ok := byTree[t]; !ok {
			trees = append(trees, t)
		}
		byTree[t] = append(byTree[t], r)
	}
	if len(trees) == 0 {
		return nil
	}
	res, err := e.SQL(ctx, `SELECT tree_oid, path, kind, mode, oid FROM tree_files
WHERE tree_oid IN (SELECT unnest($1::VARCHAR[])) AND path IS NOT NULL`, trees)
	if err != nil {
		return err
	}
	idx := map[string]*headFiles{}
	for _, row := range res.Rows {
		t, path := row[0].(string), row[1].(string)
		h := idx[t]
		if h == nil {
			h = &headFiles{tree: t, files: map[string]Entry{}, dirs: map[string]struct{}{}}
			idx[t] = h
		}
		name := path
		if i := strings.LastIndexByte(path, '/'); i >= 0 {
			name = path[i+1:]
		}
		h.files[path] = Entry{Name: name, Path: path, Kind: row[2].(string), Mode: row[3].(string), OID: row[4].(string)}
		for d := path; ; {
			i := strings.LastIndexByte(d, '/')
			if i < 0 {
				break
			}
			d = d[:i]
			if _, ok := h.dirs[d]; ok {
				break
			}
			h.dirs[d] = struct{}{}
		}
	}
	for t, h := range idx {
		for _, r := range byTree[t] {
			r.hf.Store(h)
		}
	}
	return ctx.Err()
}

// headEntry is the entry of the file at path when commit is the default branch head and
// IndexHeads has its files.
func (r *Repo) headEntry(commit git.OID, path string) (Entry, bool) {
	hf := r.hf.Load()
	if hf == nil {
		return Entry{}, false
	}
	if head, ok := r.heads.Get("commit"); !ok || head != commit {
		return Entry{}, false
	}
	e, ok := hf.files[path]
	return e, ok
}

// Use is what HeadUses lists for a name: the files that call it (calls.callee), name it
// (symbol_refs.name) or declare it (symbols.name).
type Use uint8

const (
	UseCalls Use = iota
	UseRefs
	UseSymbols
	nUses
)

// headUses is, for one root tree, the files of each Use of each name, as indexes into
// blobs. It never changes once built.
type headUses struct {
	tree  string
	blobs []string
	by    [nUses]map[string][]int32
	// files are, for each of headTables, the lake files that hold the tree's rows of it
	// (empty when no file does). A table with no entry is read whole: an engine over
	// several lakes, or a lake without a file of it.
	files map[string][]string
}

// headTables are the tables a question about one tree reads by the blobs of that tree, so
// their rows are in the lake files that hold those blobs and no other file need be opened.
var headTables = []string{lake.TableCalls, lake.TableSymbolRefs, lake.TableSymbols, lake.TableImports, lake.TableBlobContents, lake.TableComments}

func newHeadUses(tree string) *headUses {
	h := &headUses{tree: tree, files: map[string][]string{}}
	for u := range h.by {
		h.by[u] = map[string][]int32{}
	}
	return h
}

// HeadUsesCap is the most files HeadUses gives for one name. A name used in more files
// reads the calls or refs whole, as before the index: a longer list costs DuckDB more to
// match than the scan it saves.
const HeadUsesCap = 2048

// IndexHeadUses reads, for the head tree of each of repos that IndexHeads indexed, which
// of its files call each name, name it and declare it, so an answer about one symbol at the
// head reads the calls, symbol_refs and symbols of those files only. A full scan of calls for one name in
// golang/go took 338 to 375 ms and of symbol_refs 252 to 310 ms; the same scans limited to
// the head's files that use the name took 65 to 80 ms (2026-12-06). Building it for
// golang/go and tokio read 175,582 call pairs and 154,287 ref pairs in about 4.5 s. The
// symbols of one name in golang/go took 119 to 144 ms, since the table is sorted by blob
// and not by name; read from a list of 16 to 1,024 blobs they took 31 to 83 ms.
func (e *Engine) IndexHeadUses(ctx context.Context, repos []*Repo) error {
	defer perf.Span(ctx, "heads.uses")()
	byTree := map[string][]*Repo{}
	var trees []string
	for _, r := range repos {
		hf := r.hf.Load()
		if hf == nil || r.hu.Load() != nil {
			continue
		}
		if _, ok := byTree[hf.tree]; !ok {
			trees = append(trees, hf.tree)
		}
		byTree[hf.tree] = append(byTree[hf.tree], r)
	}
	if len(trees) == 0 {
		return nil
	}
	// A head tree with no calls, refs or symbols still has an index: every name has no uses.
	idx := map[string]*headUses{}
	for _, t := range trees {
		idx[t] = newHeadUses(t)
	}
	oids := map[string]int32{}
	var blobs []string
	for _, q := range []struct {
		col, table string
		use        Use
	}{
		{"callee", "calls", UseCalls},
		{"name", "symbol_refs", UseRefs},
		{"name", "symbols", UseSymbols},
	} {
		err := e.Each(ctx, `SELECT DISTINCT tf.tree_oid, x.`+q.col+`, x.blob_oid
FROM (SELECT DISTINCT tree_oid, oid FROM tree_files WHERE tree_oid IN (SELECT unnest($1::VARCHAR[])) AND path IS NOT NULL) tf
JOIN `+q.table+` x ON x.blob_oid = tf.oid WHERE x.`+q.col+` IS NOT NULL`, []any{trees}, func(row []any) error {
			t, name, oid := row[0].(string), row[1].(string), row[2].(string)
			i, ok := oids[oid]
			if !ok {
				i = int32(len(blobs))
				oids[oid] = i
				blobs = append(blobs, oid)
			}
			m := idx[t].by[q.use]
			m[name] = append(m[name], i)
			return nil
		})
		if err != nil {
			return err
		}
	}
	for _, table := range headTables {
		fs := e.m.Files(table)
		if len(e.others) > 0 || len(fs) == 0 {
			continue
		}
		for _, h := range idx {
			h.files[table] = []string{}
		}
		// One column of the table says which of its files hold rows of the tree.
		if err := e.Each(ctx, `SELECT DISTINCT tf.tree_oid, x.filename
FROM (SELECT DISTINCT tree_oid, oid FROM tree_files WHERE tree_oid IN (SELECT unnest($1::VARCHAR[])) AND path IS NOT NULL) tf
JOIN `+readParquet(e.dir, fs, true)+` x ON x.blob_oid = tf.oid ORDER BY ALL`, []any{trees}, func(row []any) error {
			h := idx[row[0].(string)]
			h.files[table] = append(h.files[table], row[1].(string))
			return nil
		}); err != nil {
			return err
		}
	}
	for t, h := range idx {
		h.blobs = blobs
		for _, r := range byTree[t] {
			r.hu.Store(h)
		}
	}
	return ctx.Err()
}

// HeadUses is the files of the tree at commit that call, name or declare name (use), when
// commit is the default branch head and IndexHeadUses has its tree. An empty list means no
// file of the tree uses the name so. ok is false when the index cannot say, or the name is
// used so in more than HeadUsesCap files.
func (r *Repo) HeadUses(commit git.OID, use Use, name string) (oids []string, ok bool) {
	hu, hf := r.hu.Load(), r.hf.Load()
	if hu == nil || hf == nil || hu.tree != hf.tree {
		return nil, false
	}
	if head, ok := r.heads.Get("commit"); !ok || head != commit {
		return nil, false
	}
	is := hu.by[use][name]
	if len(is) > HeadUsesCap {
		return nil, false
	}
	oids = make([]string, len(is))
	for k, i := range is {
		oids[k] = hu.blobs[i]
	}
	return oids, true
}

// HeadTable is one table of headTables narrowed to the lake files of a head tree: From is
// the FROM item that reads them.
type HeadTable struct{ Table, From string }

// HeadTables is the tables narrowed to the lake files that hold the rows of the tree at
// commit, with rows of other files beside them, so a caller still joins on the blobs it
// means. A lake of many repositories keeps each one's rows in the files its own crawls
// wrote. What reads other blobs than the tree's (old versions of files) reads the table as
// main.<table>. It is nil when commit is not the default branch head or IndexHeadUses has
// not built its tree: read the tables then.
func (r *Repo) HeadTables(commit git.OID) []HeadTable {
	hu, hf := r.hu.Load(), r.hf.Load()
	if hu == nil || hf == nil || hu.tree != hf.tree {
		return nil
	}
	if head, ok := r.heads.Get("commit"); !ok || head != commit {
		return nil
	}
	var out []HeadTable
	for _, t := range headTables {
		files, ok := hu.files[t]
		if !ok {
			continue
		}
		if from, err := relationOf(t, files, false); err == nil {
			out = append(out, HeadTable{t, from})
		}
	}
	return out
}

// HeadUsesOf is HeadUses for every name a file of the tree declares, for the files in reports
// true for: the files that use any of those names so. A question about a whole file, a
// directory or a diff reads the uses of all their symbols at once. ok is false as HeadUses says
// it, the cap counting the files of all the names together.
func (r *Repo) HeadUsesOf(commit git.OID, use Use, in func(path string) bool) (oids []string, ok bool) {
	hu, hf := r.hu.Load(), r.hf.Load()
	if hu == nil || hf == nil || hu.tree != hf.tree {
		return nil, false
	}
	if head, ok := r.heads.Get("commit"); !ok || head != commit {
		return nil, false
	}
	of := map[string]struct{}{}
	for path, e := range hf.files {
		if in(path) {
			of[e.OID] = struct{}{}
		}
	}
	seen := map[int32]struct{}{}
	for name, decl := range hu.by[UseSymbols] {
		uses := hu.by[use][name]
		if len(uses) == 0 || !slices.ContainsFunc(decl, func(i int32) bool { _, ok := of[hu.blobs[i]]; return ok }) {
			continue
		}
		for _, i := range uses {
			seen[i] = struct{}{}
		}
		if len(seen) > HeadUsesCap {
			return nil, false
		}
	}
	oids = make([]string, 0, len(seen))
	for i := range seen {
		oids = append(oids, hu.blobs[i])
	}
	slices.Sort(oids) // the same question writes the same query
	return oids, true
}

// KeepUses takes old's head uses index, for a repository whose rows did not change since old
// (Engine.SameSince): the index names blobs and lake files, and both are still there.
func (r *Repo) KeepUses(old *Repo) {
	if old != nil && old != r && old.Row.RepoID == r.Row.RepoID && old.Snapshot == r.Snapshot {
		r.hu.Store(old.hu.Load())
	}
}

// KeepFrom takes old's default branch, heads, commit trees, head files and .mailmap when
// old is the same repository at the same snapshot, as on a new manifest of a sync that
// found nothing new: all are fixed by the snapshot, and reading them again on a fresh engine costs
// about five queries of 10 to 25 ms each (#644). hasFiles is not taken: tree_files can
// gain a root tree after the snapshot. The uses index (hu) is not taken either: a parse
// rewrites calls, symbol_refs and symbols without a new snapshot, so the warm-up builds it
// again for the new state, and a read until then scans as without it.
func (r *Repo) KeepFrom(old *Repo) {
	if old == nil || old == r || old.Row.RepoID != r.Row.RepoID || old.Snapshot != r.Snapshot {
		return
	}
	r.heads, r.trees = old.heads, old.trees
	r.hf.Store(old.hf.Load())
	r.rustTree, r.rustFull, r.rustMu = old.rustTree, old.rustFull, old.rustMu // fixed by the tree, kept only when ready
	old.mmMu.Lock()
	mm, mmRead, ak, akRead := old.mm, old.mmRead, old.ak, old.akRead
	old.mmMu.Unlock()
	r.mmMu.Lock()
	if !r.mmRead {
		r.mm, r.mmRead, r.ak, r.akRead = mm, mmRead, ak, akRead
	}
	r.mmMu.Unlock()
	old.branchMu.Lock()
	b := old.branch
	old.branchMu.Unlock()
	r.branchMu.Lock()
	if r.branch == nil {
		r.branch = b
	}
	r.branchMu.Unlock()
}

// ResolveHeads reads the default branch head of every repository in repos and its tree in
// two queries for all of them, and keeps them as Head and commitTree would. One at a time,
// Head and commitTree are about five queries of 10 to 25 ms each a repository on a fresh
// engine: 612 to 807 ms for the ten repositories of a local lake before a read with no
// repository could start (#644, 2026-12-03). A repository already resolved is skipped; one
// the two queries cannot resolve (a detached HEAD, a default branch that is not a full ref
// name or that leads to a commit the lake lacks) is left to Head, which answers it or says
// why not.
func (e *Engine) ResolveHeads(ctx context.Context, repos []*Repo) error {
	defer perf.Span(ctx, "heads.resolve")()
	bySnap := map[string][]*Repo{}
	var snaps []string
	for _, r := range repos {
		if _, ok := r.heads.Get("commit"); ok {
			continue
		}
		if _, ok := bySnap[r.Snapshot]; !ok {
			snaps = append(snaps, r.Snapshot)
		}
		bySnap[r.Snapshot] = append(bySnap[r.Snapshot], r)
	}
	if len(snaps) < 2 {
		return nil // one repository is as fast through Head
	}
	res, err := e.SQL(ctx, `SELECT s.snapshot_id, s.head_target, coalesce(f.peeled_oid, f.target_oid)
FROM (SELECT snapshot_id, CASE WHEN head_state = 'detached' THEN NULL ELSE head_target END AS head_target FROM snapshots WHERE snapshot_id IN (SELECT unnest($1::VARCHAR[]))) s
LEFT JOIN (SELECT snapshot_id, name, peeled_oid, target_oid FROM refs WHERE snapshot_id IN (SELECT unnest($1::VARCHAR[]))) f
ON f.snapshot_id = s.snapshot_id AND f.name = s.head_target`, snaps)
	if err != nil {
		return err
	}
	// want is each repository whose branch leads to a commit, by that commit.
	want := map[string][]*Repo{}
	var oids, ids []string
	for _, row := range res.Rows {
		var branch string
		if row[1] != nil {
			branch = row[1].(string)
		}
		for _, r := range bySnap[row[0].(string)] {
			r.branchMu.Lock()
			if r.branch == nil {
				r.branch = &branch
			}
			r.branchMu.Unlock()
			if row[2] == nil {
				continue
			}
			o := row[2].(string)
			if _, ok := want[o]; !ok {
				oids = append(oids, o)
			}
			want[o] = append(want[o], r)
			ids = append(ids, r.Row.RepoID)
		}
	}
	if len(oids) == 0 {
		return nil
	}
	// The filter is on both tables, as in commitOfRepo, so DuckDB never joins all of them.
	res, err = e.SQL(ctx, `SELECT rc.repo_id, c.commit_oid, c.tree_oid
FROM (SELECT commit_oid, tree_oid FROM commits WHERE commit_oid IN (SELECT unnest($1::VARCHAR[]))) c
JOIN (SELECT repo_id, commit_oid FROM repo_commits WHERE commit_oid IN (SELECT unnest($1::VARCHAR[])) AND repo_id IN (SELECT unnest($2::VARCHAR[]))) rc
ON rc.commit_oid = c.commit_oid`, oids, ids)
	if err != nil {
		return err
	}
	for _, row := range res.Rows {
		id, o, tree := row[0].(string), row[1].(string), row[2].(string)
		for _, r := range want[o] {
			if r.Row.RepoID != id {
				continue
			}
			r.heads.Add("commit", git.OID(o))
			r.heads.Add("tree", git.OID(tree))
			r.trees.Add(o, tree)
		}
	}
	return ctx.Err()
}

// Head is the snapshot's default branch (or the commit of a detached HEAD) peeled to to. The snapshot records every ref the
// remote advertised, crawled or not (atlas/rfc/0004, Phase 2, slice B): when the default
// branch was not crawled, as after crawl --commit <id> --baseline none, Head is the one
// tip the lake crawled for the repository, and it fails when there are none or several.
func (r *Repo) Head(ctx context.Context, to string) (git.OID, error) {
	if o, ok := r.heads.Get(to); ok {
		return o, nil
	}
	o, err := r.head(ctx, to)
	if err == nil {
		r.heads.Add(to, o)
	}
	return o, err
}

func (r *Repo) head(ctx context.Context, to string) (git.OID, error) {
	branch, err := r.DefaultBranch(ctx)
	if err != nil {
		return "", err
	}
	if branch == "" {
		branch = "(none)"
	} else {
		o, ok, err := r.Ref(ctx, branch, true)
		if err != nil {
			return "", err
		}
		if ok {
			p, err := r.Peel(ctx, o, to)
			if !errors.Is(err, ErrNotInLake) {
				return p, err
			}
		}
	}
	d, err := r.DetachedHead(ctx)
	if err != nil {
		return "", err
	}
	if d != "" {
		p, err := r.Peel(ctx, d, to)
		if !errors.Is(err, ErrNotInLake) {
			return p, err
		}
	}
	tips, err := r.CrawledTips(ctx)
	if err != nil {
		return "", err
	}
	if len(tips) == 1 {
		return r.Peel(ctx, tips[0], to)
	}
	return "", notFound("the default branch %s of %s was not crawled and the lake has %d crawled tips for it; name a crawled ref or commit id%s", branch, r.Row.DisplayName, len(tips), r.noDetachedTargetHint(ctx))
}

// noDetachedTargetHint is the sentence added to a failed head when the snapshot's HEAD is
// detached and its head_target is NULL: a snapshot written before issue 731 is repaired
// only when the repository is crawled again (issue 758), so until then the head cannot be
// told from the other tips (issue 801). Empty for any other snapshot.
func (r *Repo) noDetachedTargetHint(ctx context.Context) string {
	res, err := r.e.SQL(ctx, "SELECT 1 FROM snapshots WHERE snapshot_id = ? AND head_state = 'detached' AND head_target IS NULL", r.Snapshot)
	if err != nil || len(res.Rows) == 0 {
		return ""
	}
	return fmt.Sprintf("; the snapshot's detached HEAD has no recorded commit (it was written before that was kept), so crawl %s again", r.Row.DisplayName)
}

// DefaultBranch is the ref the remote's HEAD pointed at in the last snapshot, such as
// "refs/heads/main"; empty when the remote had no HEAD.
func (r *Repo) DefaultBranch(ctx context.Context) (string, error) {
	r.branchMu.Lock()
	defer r.branchMu.Unlock()
	if r.branch != nil {
		return *r.branch, nil
	}
	end := perf.Span(ctx, "head.branch")
	// A detached HEAD has no branch: its head_target is a commit, read by DetachedHead.
	res, err := r.e.SQL(ctx, "SELECT CASE WHEN head_state = 'detached' THEN NULL ELSE head_target END FROM snapshots WHERE snapshot_id = ?", r.Snapshot)
	end()
	if err != nil {
		return "", err
	}
	var b string
	if len(res.Rows) > 0 && res.Rows[0][0] != nil {
		b = res.Rows[0][0].(string)
	}
	r.branch = &b
	return b, nil
}

// DetachedHead is the commit the snapshot's HEAD was detached at (head_target of a
// detached snapshot), or "" when HEAD named a branch, or the snapshot is older than the
// crawl that began to record it (issue 731).
func (r *Repo) DetachedHead(ctx context.Context) (git.OID, error) {
	res, err := r.e.SQL(ctx, "SELECT head_target FROM snapshots WHERE snapshot_id = ? AND head_state = 'detached'", r.Snapshot)
	if err != nil || len(res.Rows) == 0 || res.Rows[0][0] == nil {
		return "", err
	}
	return git.OID(res.Rows[0][0].(string)), nil
}

// CrawledTips are the tips the lake has for the repository: the refs the last snapshot
// selected and the tips whose whole history was crawled, that the lake has commits for.
func (r *Repo) CrawledTips(ctx context.Context) ([]git.OID, error) {
	tips := slices.Clone(r.e.m.Repos[r.Row.RepoID].CompleteTips)
	res, err := r.e.SQL(ctx, "SELECT fetched_oid FROM refs WHERE snapshot_id = ? AND selected AND fetched_oid IS NOT NULL", r.Snapshot)
	if err != nil {
		return nil, err
	}
	for _, row := range res.Rows {
		tips = append(tips, row[0].(string))
	}
	slices.Sort(tips)
	var out []git.OID
	for _, t := range slices.Compact(tips) {
		c, err := r.Peel(ctx, git.OID(t), "commit")
		if errors.Is(err, ErrNotInLake) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if !slices.Contains(out, c) {
			out = append(out, c)
		}
	}
	return out, nil
}

// isRoot is whether path names the root of the repository: "", "/", "." or "./".
func isRoot(path string) bool {
	path = strings.Trim(path, "/")
	return path == "" || path == "."
}

// pathFilter is the SQL condition that col is path or under it, with its two arguments.
func pathFilter(col, path string) (string, []any) {
	path = strings.TrimSuffix(path, "/")
	if isRoot(path) {
		return "true", nil
	}
	return fmt.Sprintf("(%s = ? OR starts_with(%s, ?))", col, col), []any{path, path + "/"}
}

// File is a file of a tree as Files lists it.
type File = filelist.File

// Files lists every file under prefix (all when empty) of tree, by path, as
// `git ls-tree -r` does.
func (r *Repo) Files(ctx context.Context, tree git.OID, prefix string) ([]File, error) {
	cond, args := pathFilter("f.path", prefix)
	from, files, err := r.filesIn(ctx, string(tree))
	if err != nil {
		return nil, err
	}
	q := `SELECT f.path, f.mode, f.kind, f.oid, v.language
FROM (SELECT path, mode, kind, oid FROM ` + from + `) f LEFT JOIN file_versions v ON v.path = f.path AND v.blob_oid = f.oid AND v.mode = f.mode
WHERE ` + cond + ` ORDER BY f.path`
	defer perf.Span(ctx, "files.sql")()
	if duckdb.ArrowBuilt {
		return r.filesArrow(ctx, q, append(files, args...))
	}
	res, err := r.e.SQL(ctx, q, append(files, args...)...)
	if err != nil {
		return nil, err
	}
	out := make([]File, 0, len(res.Rows))
	for _, row := range res.Rows {
		out = append(out, File{Path: text(row[0]), Mode: row[1].(string), Kind: row[2].(string), OID: row[3].(string), Language: text(row[4])})
	}
	return out, nil
}

// filesArrow runs Files' query q and reads its rows as Arrow batches, each text column
// copied out in one piece (columnText): on golang/go's 16,514 files at one commit this
// is a few hundred allocations, where the rows through database/sql were 163,000
// (2026-11-25).
func (r *Repo) filesArrow(ctx context.Context, q string, args []any) ([]File, error) {
	rr, err := r.e.QueryArrow(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rr.Release()
	var out []File
	var cols [5][]string
	for rr.Next() {
		rec := rr.RecordBatch()
		for c := range cols {
			if cols[c], err = columnText(rec.Column(c)); err != nil {
				return nil, err
			}
		}
		paths, langs := rec.Column(0), rec.Column(4)
		out = slices.Grow(out, len(cols[0]))
		for i := range cols[0] {
			f := File{Mode: cols[1][i], Kind: cols[2][i], OID: cols[3][i]}
			if paths.IsValid(i) {
				f.Path = &cols[0][i]
			}
			if langs.IsValid(i) {
				f.Language = &cols[4][i]
			}
			out = append(out, f)
		}
	}
	return out, rr.Err()
}

// CommitSummary is a commit as a history or a last change shows it.
type CommitSummary struct {
	Commit string
	// AuthorTS is the author time in Unix seconds.
	AuthorTS *int64
	// CommitTS is the committer time in Unix seconds, set by History only.
	CommitTS *int64
	Author   *string
	Subject  *string
	// AuthorEmail is set by History only, for the forge profile; the gateway never sends it.
	AuthorEmail *string
}

// History is the commits of the first-parent chain from head that change path (a file
// or a directory), newest first, as `git log --no-renames --first-parent head -- path`.
// The root ("", "/", "." or "./") is every commit of the chain, as `git log --first-parent head`.
// after, when set, is the last commit of the previous page; limit 0 is every commit.
// next is the last commit of this page when more follow. Only commits whose author time is
// in rg are listed. oldest lists them oldest first instead, so the first row of a file's
// history is the commit that added it; after then pages towards the head.
func (r *Repo) History(ctx context.Context, head git.OID, path, after string, limit int, rg Range, oldest bool) (commits []CommitSummary, next string, err error) {
	if err := rg.check(); err != nil {
		return nil, "", err
	}
	ch, start, release, err := r.chain(ctx, head)
	if err != nil {
		return nil, "", err
	}
	defer release()
	from, until := start-1, -1
	if after != "" {
		p, ok := ch.pos[after]
		if !ok || p < start {
			return nil, "", notFound("page token %s is not on the first-parent history of %s", after, head)
		}
		if oldest {
			until = p
		} else {
			from = p
		}
	}
	q, args := r.touchingIn(ch, from, path, rg)
	order := "h.pos"
	if oldest {
		// The chain's positions grow towards the root, so the oldest commit has the largest.
		order = "h.pos DESC"
		q = `SELECT * FROM (` + q + `) o`
		if until >= 0 {
			q += ` WHERE o.pos < ?`
			args = append(args, until)
		}
		q += ` ORDER BY o.pos DESC`
	}
	if limit > 0 {
		q += " LIMIT ?"
		args = append(args, limit+1)
	}
	// The committer time of each listed commit, from commits: path_changes copies only the
	// author, and the page is at most limit+1 rows.
	q = `SELECT h.*, (SELECT max(c.committer_ts) FROM commits c WHERE c.commit_oid = h.commit_oid) FROM (` + q + `) h ORDER BY ` + order
	res, err := r.e.SQL(ctx, q, args...)
	if err != nil {
		return nil, "", err
	}
	last := int32(-1)
	for _, row := range res.Rows {
		if p := row[4].(int32); p == last {
			continue // a commit the lake holds twice
		} else {
			last = p
		}
		if limit > 0 && len(commits) == limit {
			next = commits[len(commits)-1].Commit
			break
		}
		c := summary(row[0], row[1], row[2], row[3])
		c.AuthorEmail = text(row[5])
		c.CommitTS = integer(row[6])
		commits = append(commits, c)
	}
	if len(commits) == 0 && after == "" {
		// The first page is empty: a path no commit ever changed is refused, as Stats refuses
		// one that is not in the snapshot; a deleted path or a window with no commit is a real
		// empty answer.
		err = r.requireHistory(ctx, head, path)
	}
	return commits, next, err
}

// ChangeCount is how many files a commit changed against its first parent, as Commit
// lists them, and how many of those it added and deleted.
type ChangeCount struct {
	Changed, Added, Deleted int64
	// Paths are the changed paths under the path ChangeCounts was given, sorted, at
	// most ChangePaths when it was asked for them; Cut says there were more.
	Paths []string
	Cut   bool
}

// ChangePaths is the most paths a ChangeCount carries. A variable for the tests.
var ChangePaths = 1000

// ChangeCounts is the ChangeCount of each of commits that the lake holds changes for.
// changes is sorted by commit, so this reads only the row groups of those commits. With
// paths, each count also has the paths it changed under under (a file or a directory, the
// root when empty).
func (r *Repo) ChangeCounts(ctx context.Context, commits []string, paths bool, under string) (map[string]ChangeCount, error) {
	out := make(map[string]ChangeCount, len(commits))
	if len(commits) == 0 {
		return out, nil
	}
	args := make([]any, len(commits))
	for i, c := range commits {
		args[i] = c
	}
	list := ", NULL, 0"
	if paths {
		cond, condArgs := pathFilter("path", under)
		list = ", list_slice(list(DISTINCT path ORDER BY path) FILTER (WHERE path IS NOT NULL AND " + cond + "), 1, ?)" +
			", count(DISTINCT path) FILTER (WHERE path IS NOT NULL AND " + cond + ")"
		args = append(append(append(condArgs, ChangePaths), condArgs...), args...)
	}
	q := `SELECT commit_oid, count(*), count(*) FILTER (WHERE status = 'A'), count(*) FILTER (WHERE status = 'D')` + list + `
FROM (SELECT DISTINCT commit_oid, status, path, path_raw FROM changes WHERE commit_oid IN (?` + strings.Repeat(", ?", len(commits)-1) + `))
GROUP BY commit_oid`
	err := r.e.Each(ctx, q, args, func(row []any) error {
		n := ChangeCount{Changed: row[1].(int64), Added: row[2].(int64), Deleted: row[3].(int64)}
		if l, ok := row[4].([]any); ok {
			n.Paths = make([]string, 0, len(l))
			for _, p := range l {
				n.Paths = append(n.Paths, p.(string))
			}
			n.Cut = row[5].(int64) > int64(len(l))
		}
		out[row[0].(string)] = n
		return nil
	})
	return out, err
}

// touching is the query of the commits of chain ch after position from that change path,
// a file or a directory, or of every commit of the chain when path is empty: one row per
// position, ordered by it, with the columns commit_oid, author_ts, author_name, subject,
// pos and author_email. History pages it, Activity counts it.
func (r *Repo) touching(ch *chain, from int, path string) (string, []any) {
	return r.touchingIn(ch, from, path, Range{})
}

// touchingIn is touching with only the commits whose author time is in rg.
func (r *Repo) touchingIn(ch *chain, from int, path string, rg Range) (string, []any) {
	if isRoot(path) {
		in, inArgs := rg.cond("c.author_ts")
		return `SELECT DISTINCT ON (ch.pos) c.commit_oid, c.author_ts, c.author_name, split_part(c.message, chr(10), 1), ch.pos, c.author_email
FROM fp_chain ch JOIN commits c ON c.commit_oid = ch.commit_oid
WHERE ch.chain = ? AND ch.pos > ?` + in + `
ORDER BY ch.pos`, append([]any{ch.id, from}, inArgs...)
	}
	if r.e.derived {
		// path_changes is sorted by path and holds the commit's author and subject.
		cond, args := pathFilter("p.path", path)
		in, inArgs := rg.cond("p.author_ts")
		return `SELECT DISTINCT ON (ch.pos) p.commit_oid, p.author_ts, p.author_name, p.subject, ch.pos, p.author_email
FROM path_changes p JOIN fp_chain ch ON ch.commit_oid = p.commit_oid
WHERE ch.chain = ? AND ch.pos > ? AND ` + cond + in + `
ORDER BY ch.pos`, append(append([]any{ch.id, from}, args...), inArgs...)
	}
	cond, args := pathFilter("path", path)
	in, inArgs := rg.cond("c.author_ts")
	return `SELECT DISTINCT ON (ch.pos) c.commit_oid, c.author_ts, c.author_name, split_part(c.message, chr(10), 1), ch.pos, c.author_email
FROM fp_chain ch JOIN commits c ON c.commit_oid = ch.commit_oid
WHERE ch.chain = ? AND ch.pos > ? AND ch.commit_oid IN (SELECT commit_oid FROM changes WHERE ` + cond + `)` + in + `
ORDER BY ch.pos`, append(append([]any{ch.id, from}, args...), inArgs...)
}

// Range is a half-open window of author time, [Since, Until). A zero end is open.
type Range struct {
	Since, Until time.Time
}

// check refuses a window that ends before it starts.
func (rg Range) check() error {
	if !rg.Since.IsZero() && !rg.Until.IsZero() && !rg.Until.After(rg.Since) {
		return invalid("until %s is not after since %s", rg.Until.UTC().Format(time.RFC3339), rg.Since.UTC().Format(time.RFC3339))
	}
	return nil
}

// cond is the SQL that keeps col (Unix seconds) in the window, with its arguments.
func (rg Range) cond(col string) (string, []any) {
	var s string
	var args []any
	if !rg.Since.IsZero() {
		s += " AND " + col + " >= ?"
		args = append(args, ceilUnix(rg.Since))
	}
	if !rg.Until.IsZero() {
		s += " AND " + col + " < ?"
		args = append(args, ceilUnix(rg.Until))
	}
	return s, args
}

// ceilUnix is t in whole Unix seconds, rounded up: author times are whole seconds, so
// ts >= t holds exactly when ts >= ceilUnix(t), and the same for <.
func ceilUnix(t time.Time) int64 {
	if t.Nanosecond() > 0 {
		return t.Unix() + 1
	}
	return t.Unix()
}

// chain returns the first-parent chain that holds head, with head's place on it, building
// it into fp_chain when no kept chain holds head. release gives it back.
func (r *Repo) chain(ctx context.Context, head git.OID) (*chain, int, func(), error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, c := range r.chains {
		if p, ok := c.pos[string(head)]; ok {
			c.refs++
			return c, p, r.releaser(c), nil
		}
	}
	g, err := r.graphLocked(ctx)
	if err != nil {
		return nil, 0, nil, err
	}
	// The first-parent chain from the head, as far as the lake has parents.
	c := &chain{id: r.e.chainSeq.Add(1), pos: map[string]int{string(head): 0}, oids: []string{string(head)}, refs: 1}
	if id, ok := g.ids[string(head)]; ok {
		for id = g.first[id]; id >= 0; id = g.first[id] {
			o := g.oids[id]
			if _, seen := c.pos[o]; seen {
				break
			}
			c.pos[o] = len(c.oids)
			c.oids = append(c.oids, o)
		}
	}
	if err := r.e.fpChain(ctx); err != nil {
		return nil, 0, nil, err
	}
	rows := make([][]any, len(c.oids))
	for i, o := range c.oids {
		rows[i] = []any{c.id, int32(i), o}
	}
	if _, err := r.e.db.AppendRows(ctx, "", "fp_chain", rows); err != nil {
		_, _ = r.e.db.ExecContext(context.WithoutCancel(ctx), "DELETE FROM fp_chain WHERE chain = ?", c.id)
		return nil, 0, nil, err
	}
	r.chains = append(r.chains, c)
	// Drop the oldest chains no query holds, down to maxChains.
	for i := 0; len(r.chains) > maxChains && i < len(r.chains); {
		if old := r.chains[i]; old.refs == 0 {
			if _, err := r.e.db.ExecContext(ctx, "DELETE FROM fp_chain WHERE chain = ?", old.id); err != nil {
				break
			}
			r.chains = slices.Delete(r.chains, i, i+1)
			continue
		}
		i++
	}
	return c, 0, r.releaser(c), nil
}

// WarmChain builds the commit graph and the first-parent chain of the default branch head
// and keeps them, so the first read of a file's last change on a new state does not pay
// for them: 41 to 77 ms of a 300 ms first read with a path and no repository on a local
// lake (#644, 2026-12-03). A repository with no head is left alone.
func (r *Repo) WarmChain(ctx context.Context) error {
	head, err := r.Head(ctx, "commit")
	if err != nil {
		return nil //nolint:nilerr // no head: nothing to warm, and a read says why
	}
	_, _, release, err := r.chain(ctx, head)
	if err != nil {
		return err
	}
	release()
	return nil
}

// WarmAuthors reads the .mailmap and the authors it maps, which the counts of a file's
// entry read first: about 20 ms of a first read (#644). It is apart from WarmChain because
// reading it inside the serial chain warm-up cost the warm-up wait about 190 ms (2026-12-03).
func (r *Repo) WarmAuthors(ctx context.Context) error {
	_, err := r.authorKey(ctx, "")
	return err
}

func (r *Repo) releaser(c *chain) func() {
	var once sync.Once
	return func() {
		once.Do(func() {
			r.mu.Lock()
			c.refs--
			r.mu.Unlock()
		})
	}
}

// fpChain creates the fp_chain table once per engine.
func (e *Engine) fpChain(ctx context.Context) error {
	e.chainOnce.Do(func() {
		_, e.chainErr = e.db.ExecContext(ctx, "CREATE TABLE IF NOT EXISTS fp_chain (chain BIGINT, pos INTEGER, commit_oid VARCHAR)")
	})
	return e.chainErr
}

// Object is what a path at a commit names.
type Object struct {
	Commit git.OID
	// OID is the tree, blob or commit (of a gitlink) the path names; the commit's tree for
	// the empty path.
	OID  string
	Kind string
	Mode string
	Path string
}

// commitOfRepo is the WHERE clause of a read of commits c for one commit ($2) of one
// repository ($1). commits_of($1) joins all of commits to all of repo_commits before the
// filter on the commit applies: 2.7 s on the first call of a process for golang/go, where
// this, with the commit filter on both tables, takes 31 ms (the cold get_file of an MCP
// play, 2026-11-27).
const commitOfRepo = "c.commit_oid = $2 AND EXISTS (SELECT 1 FROM repo_commits rc WHERE rc.repo_id = $1 AND rc.commit_oid = $2)"

// commitTree is the tree of a commit of the repository.
func (r *Repo) commitTree(ctx context.Context, commit git.OID) (string, error) {
	if t, ok := r.trees.Get(string(commit)); ok {
		return t, nil
	}
	end := perf.Span(ctx, "head.tree")
	res, err := r.e.SQL(ctx, "SELECT c.tree_oid FROM commits c WHERE "+commitOfRepo, r.Row.RepoID, string(commit))
	end()
	if err != nil {
		return "", err
	}
	if len(res.Rows) == 0 {
		return "", notFound("commit %s of %s %s", commit, r.Row.DisplayName, ErrNotInLake)
	}
	t := res.Rows[0][0].(string)
	r.trees.Add(string(commit), t)
	return t, nil
}

// cleanPath is path without leading and trailing slashes; "." and ".." are refused.
func cleanPath(path string) (string, error) {
	path = strings.Trim(path, "/")
	if path == "" {
		return "", nil
	}
	for p := range strings.SplitSeq(path, "/") {
		if p == "" || p == "." || p == ".." {
			return "", invalid("path %q has an empty, . or .. part", path)
		}
	}
	return path, nil
}

// Lookup resolves path at commit, a commit of the repository, by walking its trees.
func (r *Repo) Lookup(ctx context.Context, commit git.OID, path string) (Object, error) {
	path, err := cleanPath(path)
	if err != nil {
		return Object{}, err
	}
	tree, err := r.commitTree(ctx, commit)
	if err != nil {
		return Object{}, err
	}
	o := Object{Commit: commit, OID: tree, Kind: "tree", Mode: "040000", Path: path}
	if path == "" {
		return o, nil
	}
	parts := strings.Split(path, "/")
	for _, name := range parts {
		if o.Kind != "tree" {
			return Object{}, PathError{Path: path, Commit: commit}
		}
		res, err := r.e.SQL(ctx, "SELECT kind, target_oid, mode FROM tree_entries WHERE tree_oid = ? AND name = ? LIMIT 1", o.OID, name)
		if err != nil {
			return Object{}, err
		}
		if len(res.Rows) == 0 {
			return Object{}, PathError{Path: path, Commit: commit}
		}
		o.Kind, o.OID, o.Mode = res.Rows[0][0].(string), res.Rows[0][1].(string), res.Rows[0][2].(string)
	}
	return o, nil
}

// RequirePath is nil when path (the root when empty) is in the snapshot of commit, else
// the PathError Lookup answers. Every query of one snapshot (StatsQuery, Tree, File) refuses
// a path through it.
func (r *Repo) RequirePath(ctx context.Context, commit git.OID, path string) error {
	_, err := r.Lookup(ctx, commit, path)
	return err
}

// requireIfEmpty is the Named.Empty of a query of the snapshot of commit under path: the
// PathError when path is not in it. The root is always in it.
func (r *Repo) requireIfEmpty(commit git.OID, path string) func(context.Context) error {
	if path == "" {
		return func(context.Context) error { return nil }
	}
	return func(ctx context.Context) error { return r.RequirePath(ctx, commit, path) }
}

// requireHistory is the PathError for path when an empty answer of a history read (History,
// Activity, Authors) has no history to show for it: path is not in the snapshot of commit
// and no commit of the first-parent chain from it ever changed it. A deleted path has
// history, so it is not refused; a path whose rows were all cut by a window is not either.
func (r *Repo) requireHistory(ctx context.Context, commit git.OID, path string) error {
	cp, err := cleanPath(path)
	if err != nil || cp == "" {
		return nil //nolint:nilerr // an invalid path was refused where it was read; the root is always there
	}
	err = r.RequirePath(ctx, commit, path)
	var pe PathError
	if !errors.As(err, &pe) {
		return err
	}
	if ok, err := r.touched(ctx, commit, cp); err != nil || ok {
		return err
	}
	return pe
}

// touched is whether any commit of the repository changed path (a file or a directory),
// whatever its time or branch: the exact "was this path ever there" History and Activity
// share. It is repository wide, not the chain of head, so a path that is older than the
// commit, or added later, still answers with its (maybe empty) rows.
func (r *Repo) touched(ctx context.Context, _ git.OID, path string) (bool, error) {
	cond, args := pathFilter("x.path", path)
	q := "SELECT EXISTS (SELECT 1 FROM " + r.changesTable() + " x WHERE x.path IS NOT NULL AND " + cond +
		" AND x.commit_oid IN (SELECT commit_oid FROM repo_commits WHERE repo_id = ?))"
	res, err := r.e.SQL(ctx, q, append(args, r.Row.RepoID)...)
	if err != nil {
		return false, err
	}
	ok, _ := res.Rows[0][0].(bool)
	return ok, nil
}

// Resolve is rev (a ref of the last snapshot, HEAD or a full object id) peeled to a
// commit, and what path names in it.
func (r *Repo) Resolve(ctx context.Context, rev, path string) (Object, error) {
	c, err := r.At(ctx, rev, "commit")
	if err != nil {
		return Object{}, err
	}
	return r.Lookup(ctx, c, path)
}

// Entry is an entry of a directory with what the lake knows of it: its blob, the flags
// of its path, and its first-parent history up to the commit.
type Entry struct {
	Name, Path, Kind, Mode, OID string
	// Size and Lines are of a blob; Lines only of a scanned text blob.
	Size, Lines   *int64
	Binary, UTF8  *bool
	Language      *string
	Vendored      bool
	Generated     bool
	Test          bool
	Documentation bool
	SymlinkTarget *string
	// Commits and Authors count the first-parent commits up to the commit that change the
	// entry, and their distinct authors; Last is the newest of them.
	Commits, Authors int64
	Last             *CommitSummary
}

// Tree lists the directory at path (the root when empty) of commit, a commit of the
// repository, in Git's order, each entry with its history counts and last change, and
// the directory itself.
func (r *Repo) Tree(ctx context.Context, commit git.OID, path string) (Object, []Entry, error) {
	o, err := r.Lookup(ctx, commit, path)
	if err != nil {
		return Object{}, nil, err
	}
	if o.Kind != "tree" {
		return Object{}, nil, invalid("%s at %s is a %s, not a directory; GetFile reads it", o.Path, commit, o.Kind)
	}
	es, err := r.entries(ctx, commit, o, "")
	return o, es, err
}

// FileInfo is a file with the authors who changed it most and the files changed with it
// most often, along the first-parent history up to the commit.
type FileInfo struct {
	Entry     Entry
	Owners    []Owner
	CoChanges []CoChange
}

// Owner is an author and the number of commits that changed a path, with the author
// times of the first and the last of them in Unix seconds.
type Owner struct {
	Name, Email *string
	Commits     int64
	First, Last *int64
	// NameFrom is where Name came from when it is not the name the commits carry: one of
	// NameMailmap, NameSignedOffBy, NameEmail, NameCommitter and NameUnknown (people.go).
	// Empty is the committed name.
	NameFrom string
	// Account is the GitHub account of the commits' emails (author_logins), the zero
	// Account when none was asked.
	Account Account
}

// CoChange is a path and the number of commits that changed it with another path.
type CoChange struct {
	Path    string
	Commits int64
}

// CoChangeSQL is the SQL of the files that change together with others: each path of
// changes (a table or query with commit_oid and path) that a commit of touched (one row
// per commit_oid) changed, other than the paths of exclude (a list or a query of them),
// with n, how many of those commits changed it, in no order. File, impact and
// explain_symbol count co-changes with it over the first-parent history; CoChangesQuery
// counts them the way git log --no-merges --full-diff does, which is a different
// question (RFC 0042).
func CoChangeSQL(changes, touched, exclude string) string {
	return `SELECT y.path, count(DISTINCT y.commit_oid) AS n
FROM ` + changes + ` y JOIN ` + touched + ` t ON t.commit_oid = y.commit_oid
WHERE y.path IS NOT NULL AND y.path NOT IN (` + exclude + `)
GROUP BY y.path`
}

// topN is how many owners and co-changed files File returns.
const topN = 10

// File is the entry at path of commit, a commit of the repository, with its owners and
// co-changed files. path names a blob, a symlink or a gitlink, not a directory.
func (r *Repo) File(ctx context.Context, commit git.OID, path string) (FileInfo, error) {
	return r.FileTimed(ctx, commit, path, nil, nil, false)
}

// FileTimings is the time File spent in each of its phases. A nil *FileTimings asks for
// none and File reads no clock.
type FileTimings struct {
	Lookup, Entries, Owners, CoChanges time.Duration
}

// lap adds the time since *t to *d and moves *t to now; it does nothing when ft is nil.
func (ft *FileTimings) lap(t *time.Time, d func(*FileTimings) *time.Duration) {
	if ft == nil {
		return
	}
	now := time.Now()
	*d(ft) += now.Sub(*t)
	*t = now
}

// FileTimed is File that adds the time of each phase to ft when it is not nil. The chain
// of the first-parent history is counted with the owners, which follow it. When gate is
// not nil it is called with the entry as soon as the entry is known, before the owners and
// the co-changes are read, and an error it returns ends the call: a caller that can refuse
// a request from the entry (a line past the end of the file) does not pay for them. The
// owners and the co-changes are read together, as they share only the chain. With entryOnly
// the answer is the entry alone: a read of some lines of a file does not pay for the
// owners and the co-changes it does not show.
func (r *Repo) FileTimed(ctx context.Context, commit git.OID, path string, ft *FileTimings, gate func(Entry) error, entryOnly bool) (FileInfo, error) {
	var t time.Time
	if ft != nil {
		t = time.Now()
	}
	path, err := cleanPath(path)
	if err != nil {
		return FileInfo{}, err
	}
	if path == "" {
		return FileInfo{}, invalid("File takes the path of a file")
	}
	dir, name := "", path
	if i := strings.LastIndexByte(path, '/'); i >= 0 {
		dir, name = path[:i], path[i+1:]
	}
	es, err := r.indexedEntry(ctx, commit, dir, path)
	if err != nil {
		return FileInfo{}, err
	}
	if es == nil {
		endLookup := perf.Span(ctx, "file.lookup")
		o, err := r.Lookup(ctx, commit, dir)
		endLookup()
		ft.lap(&t, func(f *FileTimings) *time.Duration { return &f.Lookup })
		var pe PathError
		if errors.As(err, &pe) {
			return FileInfo{}, PathError{Path: path, Commit: commit} // the whole path, not its directory
		}
		if err != nil {
			return FileInfo{}, err
		}
		if o.Kind != "tree" {
			return FileInfo{}, PathError{Path: path, Commit: commit}
		}
		if es, err = r.entries(ctx, commit, o, name); err != nil {
			return FileInfo{}, err
		}
	}
	ft.lap(&t, func(f *FileTimings) *time.Duration { return &f.Entries })
	if len(es) == 0 {
		return FileInfo{}, PathError{Path: path, Commit: commit}
	}
	if es[0].Kind == "tree" {
		return FileInfo{}, invalid("%s at %s is a directory; GetTree lists it", path, commit)
	}
	info := FileInfo{Entry: es[0], Owners: []Owner{}, CoChanges: []CoChange{}}
	if gate != nil {
		if err := gate(es[0]); err != nil {
			return FileInfo{}, err
		}
	}
	if entryOnly {
		return info, nil
	}
	ch, start, release, err := r.chain(ctx, commit)
	if err != nil {
		return FileInfo{}, err
	}
	defer release()
	changes := r.changesTable()
	touched := `SELECT DISTINCT x.commit_oid FROM ` + changes + ` x JOIN fp_chain ch ON ch.commit_oid = x.commit_oid
WHERE ch.chain = $1 AND ch.pos >= $2 AND x.path = $3`
	// The owners read the commit graph and the co-changes read fp_chain, so they run together.
	var (
		wg      sync.WaitGroup
		ownErr  error
		ownEnd  time.Time
		coStart = time.Now()
	)
	wg.Go(func() {
		info.Owners, ownErr = r.owners(ctx, commit, path, topN, Range{})
		ownEnd = time.Now()
	})
	res, err := r.e.SQL(ctx, `WITH t AS (`+touched+`)
`+CoChangeSQL(changes, "t", "$3")+` ORDER BY n DESC, path LIMIT `+fmt.Sprint(topN), ch.id, start, path)
	coEnd := time.Now()
	wg.Wait()
	if ft != nil {
		ft.Owners += ownEnd.Sub(coStart)
		ft.CoChanges += coEnd.Sub(coStart)
	}
	if ownErr != nil {
		return FileInfo{}, ownErr
	}
	if err != nil {
		return FileInfo{}, err
	}
	for _, row := range res.Rows {
		info.CoChanges = append(info.CoChanges, CoChange{Path: row[0].(string), Commits: row[1].(int64)})
	}
	return info, nil
}

// indexedEntry is the entry at path, in directory dir, of commit, as entries answers it,
// when commit is the default branch head and IndexHeads has the path: the entry is taken
// from the head's files and only the counts are read. It is nil otherwise, and for a blob
// path_changes has no facts for, which entries reads from the tree.
func (r *Repo) indexedEntry(ctx context.Context, commit git.OID, dir, path string) ([]Entry, error) {
	if !r.e.derived {
		return nil, nil
	}
	e, ok := r.headEntry(commit, path)
	if !ok {
		return nil, nil
	}
	prefix := ""
	if dir != "" {
		prefix = dir + "/"
	}
	out := []Entry{e}
	endStats := perf.Span(ctx, "entries.stats")
	err := r.stats(ctx, commit, prefix, e.Name, out)
	endStats()
	if err != nil {
		return nil, err
	}
	if blobKind(out[0].Kind) && out[0].Size == nil {
		return nil, nil
	}
	return out, nil
}

// entries lists the tree dir (o, at path o.Path) of commit, or only its entry only when
// set, with blob facts, path flags and first-parent history.
func (r *Repo) entries(ctx context.Context, commit git.OID, o Object, only string) ([]Entry, error) {
	prefix := ""
	if o.Path != "" {
		prefix = o.Path + "/"
	}
	var out []Entry
	if r.e.derived {
		// stats takes the facts of most entries from path_changes; facts fills the rest.
		q := "SELECT name, kind, mode, target_oid FROM tree_entries WHERE tree_oid = $1 AND name IS NOT NULL"
		args := []any{o.OID}
		if only != "" {
			q += " AND name = $2"
			args = append(args, only)
		}
		endTree := perf.Span(ctx, "entries.tree")
		res, err := r.e.SQL(ctx, q, args...)
		endTree()
		if err != nil {
			return nil, err
		}
		seen := map[string]bool{}
		for _, row := range res.Rows {
			if name := row[0].(string); !seen[name] {
				seen[name] = true
				out = append(out, Entry{Name: name, Path: prefix + name, Kind: row[1].(string), Mode: row[2].(string), OID: row[3].(string)})
			}
		}
	} else {
		var err error
		if out, err = r.facts(ctx, o.OID, prefix, only, nil); err != nil {
			return nil, err
		}
	}
	// Git orders a tree by name, a subtree's name as if it ended in "/".
	key := func(e Entry) string {
		if e.Kind == "tree" {
			return e.Name + "/"
		}
		return e.Name
	}
	slices.SortFunc(out, func(a, b Entry) int { return strings.Compare(key(a), key(b)) })
	if len(out) == 0 {
		return out, nil
	}
	endStats := perf.Span(ctx, "entries.stats")
	err := r.stats(ctx, commit, prefix, only, out)
	endStats()
	if err != nil || !r.e.derived {
		return out, err
	}
	// The blob entries path_changes has no facts for: their last change is out of the lake.
	var rest []string
	byName := make(map[string]int, len(out))
	for i, e := range out {
		byName[e.Name] = i
		if blobKind(e.Kind) && e.Size == nil {
			rest = append(rest, e.Name)
		}
	}
	if len(rest) == 0 {
		return out, nil
	}
	endFacts := perf.Span(ctx, "entries.facts")
	fs, err := r.facts(ctx, o.OID, prefix, only, rest)
	endFacts()
	for _, f := range fs {
		if i, ok := byName[f.Name]; ok {
			f.Commits, f.Authors, f.Last = out[i].Commits, out[i].Authors, out[i].Last
			out[i] = f
		}
	}
	return out, err
}

// blobKind is whether an entry of that kind names a blob.
func blobKind(kind string) bool { return kind == "file" || kind == "exec" || kind == "symlink" }

// Role is the part the entry plays in its repository (src/filerole), the same rule the
// crawl writes into file_versions.role; empty for a tree or a gitlink.
func (e Entry) Role() string {
	if !blobKind(e.Kind) {
		return ""
	}
	lang := ""
	if e.Language != nil {
		lang = *e.Language
	}
	return filerole.Of(e.Path, lang, e.Generated)
}

// facts lists the entries of the tree at prefix with their blob facts and path flags from
// blobs and file_versions: all of them, only the one named only, or those named in names.
func (r *Repo) facts(ctx context.Context, tree, prefix, only string, names []string) ([]Entry, error) {
	q := `SELECT e.name, e.kind, e.mode, e.target_oid, b.size, b.line_count, b.is_binary, b.utf8_valid,
  v.language, v.is_vendor, v.is_generated, v.is_test, v.is_documentation, v.symlink_target
FROM tree_entries e
LEFT JOIN blobs b ON e.kind IN ('file', 'exec', 'symlink') AND b.blob_oid = e.target_oid
LEFT JOIN file_versions v ON v.path = $2 || e.name AND v.blob_oid = e.target_oid AND v.mode = e.mode
WHERE e.tree_oid = $1 AND e.name IS NOT NULL`
	args := []any{tree, prefix}
	switch {
	case only != "":
		q += " AND e.name = $3"
		args = append(args, only)
	case names != nil:
		q += " AND e.name IN (SELECT unnest(string_split($3, chr(0))))"
		args = append(args, strings.Join(names, "\x00"))
	}
	res, err := r.e.SQL(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	var out []Entry
	seen := map[string]bool{}
	for _, row := range res.Rows {
		name := row[0].(string)
		if seen[name] {
			continue // a blob or path version the lake holds twice
		}
		seen[name] = true
		out = append(out, Entry{
			Name: name, Path: prefix + name, Kind: row[1].(string), Mode: row[2].(string), OID: row[3].(string),
			Size: integer(row[4]), Lines: integer(row[5]), Binary: boolean(row[6]), UTF8: boolean(row[7]),
			Language: text(row[8]), Vendored: row[9] == true, Generated: row[10] == true, Test: row[11] == true,
			Documentation: row[12] == true, SymlinkTarget: text(row[13]),
		})
	}
	return out, nil
}

// stats fills the history counts and last change of the entries of the directory prefix
// along the first-parent chain up to commit. From path_changes it fills the facts of a
// blob entry too, from the entry's last change when that change wrote the entry's blob.
func (r *Repo) stats(ctx context.Context, commit git.OID, prefix, only string, out []Entry) error {
	endChain := perf.Span(ctx, "stats.chain")
	ch, start, release, err := r.chain(ctx, commit)
	endChain()
	if err != nil {
		return err
	}
	defer release()
	key, err := r.authorKey(ctx, "c")
	if err != nil {
		return err
	}
	cond, args := "starts_with(x.path, $3)", []any{ch.id, start, prefix}
	if only != "" {
		cond, args = "(x.path = $3 OR starts_with(x.path, $4))", []any{ch.id, start, prefix + only, prefix + only + "/"}
	}
	q := `WITH x AS (
  SELECT DISTINCT split_part(substr(x.path, length($3) + 1), '/', 1) AS name, ch.pos, x.commit_oid
  FROM changes x JOIN fp_chain ch ON ch.commit_oid = x.commit_oid
  WHERE ch.chain = $1 AND ch.pos >= $2 AND ` + cond + `
), g AS (
  SELECT x.name, count(*) AS n, count(DISTINCT ` + key + `) AS a, min(x.pos) AS p
  FROM x JOIN commits c ON c.commit_oid = x.commit_oid GROUP BY x.name
)
SELECT g.name, g.n, g.a, c.commit_oid, c.author_ts, c.author_name, split_part(c.message, chr(10), 1), NULL
FROM g JOIN fp_chain ch ON ch.chain = $1 AND ch.pos = g.p JOIN commits c ON c.commit_oid = ch.commit_oid`
	if r.e.derived {
		if key, err = r.authorKey(ctx, ""); err != nil {
			return err
		}
		// One pass over the rows of path_changes under prefix, which it holds together.
		q = `WITH x AS (
  SELECT x.*, ch.pos, substr(x.path, length($3) + 1) AS rest
  FROM path_changes x JOIN fp_chain ch ON ch.commit_oid = x.commit_oid
  WHERE ch.chain = $1 AND ch.pos >= $2 AND ` + cond + `
)
SELECT split_part(rest, '/', 1) AS name, count(DISTINCT pos), count(DISTINCT ` + key + `),
  arg_min(struct_pack(commit_oid, author_ts, author_name, subject), pos) AS last,
  arg_min(struct_pack(new_oid, new_mode, size, line_count, is_binary, utf8_valid, language, is_vendor,
    is_generated, is_test, is_documentation, symlink_target), pos) FILTER (WHERE NOT contains(rest, '/')) AS f
FROM x GROUP BY 1`
	}
	endSQL := perf.Span(ctx, "stats.sql")
	res, err := r.e.SQL(ctx, q, args...)
	endSQL()
	if err != nil {
		return err
	}
	byName := make(map[string]int, len(out))
	for i, e := range out {
		byName[e.Name] = i
	}
	for _, row := range res.Rows {
		name, _ := row[0].(string)
		if only != "" {
			name = only
		}
		i, ok := byName[name]
		if !ok || out[i].Last != nil {
			continue
		}
		var s CommitSummary
		if last, ok := row[3].(map[string]any); ok {
			s = summary(last["commit_oid"], last["author_ts"], last["author_name"], last["subject"])
		} else {
			s = summary(row[3], row[4], row[5], row[6])
		}
		out[i].Commits, out[i].Authors, out[i].Last = row[1].(int64), row[2].(int64), &s
		if f, ok := row[len(row)-1].(map[string]any); ok && blobKind(out[i].Kind) && f["new_oid"] == out[i].OID && f["new_mode"] == out[i].Mode {
			e := &out[i]
			e.Size, e.Lines, e.Binary, e.UTF8 = integer(f["size"]), integer(f["line_count"]), boolean(f["is_binary"]), boolean(f["utf8_valid"])
			e.Language, e.SymlinkTarget = text(f["language"]), text(f["symlink_target"])
			e.Vendored, e.Generated, e.Test, e.Documentation = f["is_vendor"] == true, f["is_generated"] == true, f["is_test"] == true, f["is_documentation"] == true
		}
	}
	return nil
}

// Signature is the author or committer of a commit.
type Signature struct {
	Name, Email *string
	// TS is Unix seconds; TZ the offset in minutes.
	TS *int64
	TZ *int16
}

// Change is a file a commit changed against its first parent.
type Change struct {
	Status                           string
	Path                             *string
	OldMode, NewMode, OldOID, NewOID *string
}

// Commit is a commit with its parents and changes.
type Commit struct {
	Commit, Tree      string
	Parents           []string
	Author, Committer Signature
	Message           *string
	Changes           []Change
}

// Commit reads commit, a commit of the repository.
func (r *Repo) Commit(ctx context.Context, commit git.OID) (Commit, error) {
	res, err := r.e.SQL(ctx, `SELECT c.tree_oid, c.author_name, c.author_email, c.author_ts, c.author_tz,
  c.committer_name, c.committer_email, c.committer_ts, c.committer_tz, c.message
FROM commits c WHERE `+commitOfRepo+` LIMIT 1`, r.Row.RepoID, string(commit))
	if err != nil {
		return Commit{}, err
	}
	if len(res.Rows) == 0 {
		return Commit{}, notFound("commit %s of %s %s", commit, r.Row.DisplayName, ErrNotInLake)
	}
	row := res.Rows[0]
	c := Commit{Commit: string(commit), Tree: row[0].(string), Parents: []string{}, Changes: []Change{},
		Author:    Signature{Name: text(row[1]), Email: text(row[2]), TS: integer(row[3]), TZ: small(row[4])},
		Committer: Signature{Name: text(row[5]), Email: text(row[6]), TS: integer(row[7]), TZ: small(row[8])},
		Message:   text(row[9]),
	}
	if res, err = r.e.SQL(ctx, "SELECT DISTINCT idx, parent_oid FROM commit_parents WHERE commit_oid = ? ORDER BY idx", string(commit)); err != nil {
		return Commit{}, err
	}
	for _, row := range res.Rows {
		c.Parents = append(c.Parents, row[1].(string))
	}
	if res, err = r.e.SQL(ctx, `SELECT DISTINCT status, path, old_mode, new_mode, old_oid, new_oid FROM changes
WHERE commit_oid = ? ORDER BY path, status`, string(commit)); err != nil {
		return Commit{}, err
	}
	for _, row := range res.Rows {
		c.Changes = append(c.Changes, Change{Status: row[0].(string), Path: text(row[1]),
			OldMode: text(row[2]), NewMode: text(row[3]), OldOID: text(row[4]), NewOID: text(row[5])})
	}
	return c, nil
}

// LockDown turns off what the API engine does not need (atlas/rfc/0004, Safety): access
// to files outside the lake directory and to the network, and any later change of the
// configuration. The order matters: with external access off, DuckDB reads only the
// allowed directories, so they are set first.
func (e *Engine) LockDown(ctx context.Context) error {
	dirs := e.dirs()
	for i, d := range dirs {
		dirs[i] = duckdb.QuoteText(d + "/")
	}
	for _, stmt := range []string{
		"SET GLOBAL allowed_directories = [" + strings.Join(dirs, ", ") + "]",
		"SET GLOBAL enable_external_access = false",
		duckdb.ErrorsAsJSON, // where an error of client SQL points (QueryError)
		"SET GLOBAL lock_configuration = true",
	} {
		if _, err := e.db.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("query: %s: %w", stmt, err)
		}
	}
	e.locked.Store(true)
	return nil
}

// Manifest is the manifest the engine reads.
func (e *Engine) Manifest() lake.Manifest { return e.m }

// summary is a CommitSummary from the cells commit, author_ts, author_name and subject.
func summary(commit, ts, author, subject any) CommitSummary {
	return CommitSummary{Commit: commit.(string), AuthorTS: integer(ts), Author: text(author), Subject: text(subject)}
}

// text is a nullable VARCHAR cell as a pointer.
func text(v any) *string {
	if s, ok := v.(string); ok {
		return &s
	}
	return nil
}

// integer is a nullable integer cell as a pointer.
func integer(v any) *int64 {
	switch n := v.(type) {
	case int64:
		return &n
	case int32:
		i := int64(n)
		return &i
	case int16:
		i := int64(n)
		return &i
	}
	return nil
}

func small(v any) *int16 {
	if n, ok := v.(int16); ok {
		return &n
	}
	return nil
}

func boolean(v any) *bool {
	if b, ok := v.(bool); ok {
		return &b
	}
	return nil
}
