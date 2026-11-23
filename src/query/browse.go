package query

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/0x19/ahto/src/adapters/duckdb"
	"github.com/0x19/ahto/src/git"
	"github.com/0x19/ahto/src/lake"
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

	mu     sync.Mutex
	first  map[string]string // commit to first parent, loaded on the first walk
	chains []*chain
}

// chain is a first-parent chain held in the engine's fp_chain table: oids[0] is its head
// and pos its place along the chain.
type chain struct {
	id   int64
	oids []string
	pos  map[string]int
	refs int
}

// Repo opens row for reading. It fails for a repository with no snapshot yet.
func (e *Engine) Repo(row lake.RepositoryRow) (*Repo, error) {
	snap := e.m.Repos[row.RepoID].LastSnapshot
	if snap == "" {
		return nil, notFound("%s has no snapshot yet; crawl it first", row.DisplayName)
	}
	return &Repo{e: e, Row: row, Snapshot: snap}, nil
}

// Ref returns the object id a ref of the last snapshot points at, peeled when peeled is
// true: name is a full ref name or a branch or tag name.
func (r *Repo) Ref(ctx context.Context, name string, peeled bool) (git.OID, bool, error) {
	col := "target_oid"
	if peeled {
		col = "coalesce(peeled_oid, target_oid)"
	}
	for _, full := range []string{name, "refs/heads/" + name, "refs/tags/" + name} {
		res, err := r.e.SQL(ctx, "SELECT "+col+" FROM refs WHERE snapshot_id = ? AND name = ?", r.Snapshot, full)
		if err != nil {
			return "", false, err
		}
		if len(res.Rows) > 0 {
			return git.OID(res.Rows[0][0].(string)), true, nil
		}
	}
	return "", false, nil
}

// Peel follows a tag to what it points at and a commit to its tree until it reaches an
// object of kind to, "commit" or "tree".
func (r *Repo) Peel(ctx context.Context, o git.OID, to string) (git.OID, error) {
	for range 16 {
		res, err := r.e.SQL(ctx, `SELECT 'commit', tree_oid FROM commits WHERE commit_oid = $1
UNION ALL SELECT 'tag', target_oid FROM tags WHERE tag_oid = $1
UNION ALL SELECT 'tree', tree_oid FROM trees WHERE tree_oid = $1 LIMIT 1`, string(o))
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
		if _, _, perr := git.ParseOID(rev); perr != nil {
			return "", notFound("%q is not a ref of the last snapshot of %s nor a full object id", rev, r.Row.DisplayName)
		}
		return r.Peel(ctx, git.OID(strings.ToLower(rev)), to)
	}
	p, err := r.Peel(ctx, o, to)
	if errors.Is(err, ErrNotInLake) {
		return "", notFound("%s of %s points at %s, which was not crawled; crawl it (--branch, --tag, --all-branches) or name a crawled ref or commit id", rev, r.Row.DisplayName, o)
	}
	return p, err
}

// Head is the snapshot's default branch peeled to to. The snapshot records every ref the
// remote advertised, crawled or not (atlas/rfc/0004, Phase 2, slice B): when the default
// branch was not crawled, as after crawl --commit <id> --baseline none, Head is the one
// tip the lake crawled for the repository, and it fails when there are none or several.
func (r *Repo) Head(ctx context.Context, to string) (git.OID, error) {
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
	tips, err := r.CrawledTips(ctx)
	if err != nil {
		return "", err
	}
	if len(tips) == 1 {
		return r.Peel(ctx, tips[0], to)
	}
	return "", notFound("the default branch %s of %s was not crawled and the lake has %d crawled tips for it; name a crawled ref or commit id", branch, r.Row.DisplayName, len(tips))
}

// DefaultBranch is the ref the remote's HEAD pointed at in the last snapshot, such as
// "refs/heads/main"; empty when the remote had no HEAD.
func (r *Repo) DefaultBranch(ctx context.Context) (string, error) {
	res, err := r.e.SQL(ctx, "SELECT head_target FROM snapshots WHERE snapshot_id = ?", r.Snapshot)
	if err != nil || len(res.Rows) == 0 || res.Rows[0][0] == nil {
		return "", err
	}
	return res.Rows[0][0].(string), nil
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

// pathFilter is the SQL condition that col is path or under it, with its two arguments.
func pathFilter(col, path string) (string, []any) {
	path = strings.TrimSuffix(path, "/")
	if path == "" {
		return "true", nil
	}
	return fmt.Sprintf("(%s = ? OR starts_with(%s, ?))", col, col), []any{path, path + "/"}
}

// File is a file of a tree as Files lists it.
type File struct {
	Path     *string
	Mode     string
	Kind     string
	OID      string
	Language *string
}

// Files lists every file under prefix (all when empty) of tree, by path, as
// `git ls-tree -r` does.
func (r *Repo) Files(ctx context.Context, tree git.OID, prefix string) ([]File, error) {
	cond, args := pathFilter("f.path", prefix)
	res, err := r.e.SQL(ctx, `SELECT f.path, f.mode, f.kind, f.oid, v.language
FROM files_at(?) f LEFT JOIN file_versions v ON v.path = f.path AND v.blob_oid = f.oid AND v.mode = f.mode
WHERE `+cond+` ORDER BY f.path`, append([]any{string(tree)}, args...)...)
	if err != nil {
		return nil, err
	}
	out := make([]File, 0, len(res.Rows))
	for _, row := range res.Rows {
		out = append(out, File{Path: text(row[0]), Mode: row[1].(string), Kind: row[2].(string), OID: row[3].(string), Language: text(row[4])})
	}
	return out, nil
}

// CommitSummary is a commit as a history or a last change shows it.
type CommitSummary struct {
	Commit string
	// AuthorTS is the author time in Unix seconds.
	AuthorTS *int64
	Author   *string
	Subject  *string
}

// History is the commits of the first-parent chain from head that change path (a file
// or a directory), newest first, as `git log --no-renames --first-parent head -- path`.
// after, when set, is the last commit of the previous page; limit 0 is every commit.
// next is the last commit of this page when more follow.
func (r *Repo) History(ctx context.Context, head git.OID, path, after string, limit int) (commits []CommitSummary, next string, err error) {
	if strings.Trim(path, "/") == "" {
		return nil, "", invalid("history takes one path: a file or a directory")
	}
	ch, start, release, err := r.chain(ctx, head)
	if err != nil {
		return nil, "", err
	}
	defer release()
	from := start - 1
	if after != "" {
		p, ok := ch.pos[after]
		if !ok || p < start {
			return nil, "", notFound("page token %s is not on the first-parent history of %s", after, head)
		}
		from = p
	}
	cond, args := pathFilter("path", path)
	q := `SELECT DISTINCT ON (ch.pos) c.commit_oid, c.author_ts, c.author_name, split_part(c.message, chr(10), 1), ch.pos
FROM fp_chain ch JOIN commits c ON c.commit_oid = ch.commit_oid
WHERE ch.chain = ? AND ch.pos > ? AND ch.commit_oid IN (SELECT commit_oid FROM changes WHERE ` + cond + `)
ORDER BY ch.pos`
	args = append([]any{ch.id, from}, args...)
	if limit > 0 {
		q += " LIMIT ?"
		args = append(args, limit+1)
	}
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
		commits = append(commits, summary(row[0], row[1], row[2], row[3]))
	}
	return commits, next, nil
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
	if r.first == nil {
		res, err := r.e.SQL(ctx, `SELECT p.commit_oid, p.parent_oid FROM commit_parents p
JOIN repo_commits rc ON rc.commit_oid = p.commit_oid WHERE rc.repo_id = ? AND p.idx = 0`, r.Row.RepoID)
		if err != nil {
			return nil, 0, nil, err
		}
		first := make(map[string]string, len(res.Rows))
		for _, row := range res.Rows {
			first[row[0].(string)] = row[1].(string)
		}
		r.first = first
	}
	// The first-parent chain from the head, as far as the lake has parents.
	c := &chain{id: r.e.chainSeq.Add(1), pos: map[string]int{}, refs: 1}
	for o, ok := string(head), true; ok && len(c.oids) <= len(r.first); o, ok = r.first[o] {
		if _, seen := c.pos[o]; seen {
			break
		}
		c.pos[o] = len(c.oids)
		c.oids = append(c.oids, o)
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

// commitTree is the tree of a commit of the repository.
func (r *Repo) commitTree(ctx context.Context, commit git.OID) (string, error) {
	res, err := r.e.SQL(ctx, "SELECT c.tree_oid FROM commits_of(?) c WHERE c.commit_oid = ?", r.Row.RepoID, string(commit))
	if err != nil {
		return "", err
	}
	if len(res.Rows) == 0 {
		return "", notFound("commit %s of %s %s", commit, r.Row.DisplayName, ErrNotInLake)
	}
	return res.Rows[0][0].(string), nil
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
	for i, name := range parts {
		if o.Kind != "tree" {
			return Object{}, notFound("%s at %s is a %s, not a directory", strings.Join(parts[:i], "/"), commit, o.Kind)
		}
		res, err := r.e.SQL(ctx, "SELECT kind, target_oid, mode FROM tree_entries WHERE tree_oid = ? AND name = ? LIMIT 1", o.OID, name)
		if err != nil {
			return Object{}, err
		}
		if len(res.Rows) == 0 {
			return Object{}, notFound("%s is not in the tree of %s", strings.Join(parts[:i+1], "/"), commit)
		}
		o.Kind, o.OID, o.Mode = res.Rows[0][0].(string), res.Rows[0][1].(string), res.Rows[0][2].(string)
	}
	return o, nil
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

// Owner is an author and the number of commits that changed a path.
type Owner struct {
	Name, Email *string
	Commits     int64
}

// CoChange is a path and the number of commits that changed it with another path.
type CoChange struct {
	Path    string
	Commits int64
}

// topN is how many owners and co-changed files File returns.
const topN = 10

// File is the entry at path of commit, a commit of the repository, with its owners and
// co-changed files. path names a blob, a symlink or a gitlink, not a directory.
func (r *Repo) File(ctx context.Context, commit git.OID, path string) (FileInfo, error) {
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
	o, err := r.Lookup(ctx, commit, dir)
	if err != nil {
		return FileInfo{}, err
	}
	if o.Kind != "tree" {
		return FileInfo{}, notFound("%s at %s is a %s, not a directory", dir, commit, o.Kind)
	}
	es, err := r.entries(ctx, commit, o, name)
	if err != nil {
		return FileInfo{}, err
	}
	if len(es) == 0 {
		return FileInfo{}, notFound("%s is not in the tree of %s", path, commit)
	}
	if es[0].Kind == "tree" {
		return FileInfo{}, invalid("%s at %s is a directory; GetTree lists it", path, commit)
	}
	info := FileInfo{Entry: es[0], Owners: []Owner{}, CoChanges: []CoChange{}}
	ch, start, release, err := r.chain(ctx, commit)
	if err != nil {
		return FileInfo{}, err
	}
	defer release()
	touched := `SELECT DISTINCT x.commit_oid FROM changes x JOIN fp_chain ch ON ch.commit_oid = x.commit_oid
WHERE ch.chain = $1 AND ch.pos >= $2 AND x.path = $3`
	res, err := r.e.SQL(ctx, `WITH t AS (`+touched+`)
SELECT min(c.author_name), min(c.author_email), count(*) AS n
FROM t JOIN commits c ON c.commit_oid = t.commit_oid
GROUP BY coalesce(c.author_email, c.author_name)
ORDER BY n DESC, 1, 2 LIMIT `+fmt.Sprint(topN), ch.id, start, path)
	if err != nil {
		return FileInfo{}, err
	}
	for _, row := range res.Rows {
		info.Owners = append(info.Owners, Owner{Name: text(row[0]), Email: text(row[1]), Commits: row[2].(int64)})
	}
	res, err = r.e.SQL(ctx, `WITH t AS (`+touched+`)
SELECT y.path, count(DISTINCT y.commit_oid) AS n
FROM changes y JOIN t ON t.commit_oid = y.commit_oid
WHERE y.path IS NOT NULL AND y.path <> $3
GROUP BY y.path ORDER BY n DESC, y.path LIMIT `+fmt.Sprint(topN), ch.id, start, path)
	if err != nil {
		return FileInfo{}, err
	}
	for _, row := range res.Rows {
		info.CoChanges = append(info.CoChanges, CoChange{Path: row[0].(string), Commits: row[1].(int64)})
	}
	return info, nil
}

// entries lists the tree dir (o, at path o.Path) of commit, or only its entry only when
// set, with blob facts, path flags and first-parent history.
func (r *Repo) entries(ctx context.Context, commit git.OID, o Object, only string) ([]Entry, error) {
	prefix := ""
	if o.Path != "" {
		prefix = o.Path + "/"
	}
	q := `SELECT e.name, e.kind, e.mode, e.target_oid, b.size, b.line_count, b.is_binary, b.utf8_valid,
  v.language, v.is_vendor, v.is_generated, v.is_test, v.is_documentation, v.symlink_target
FROM tree_entries e
LEFT JOIN blobs b ON e.kind IN ('file', 'exec', 'symlink') AND b.blob_oid = e.target_oid
LEFT JOIN file_versions v ON v.path = $2 || e.name AND v.blob_oid = e.target_oid AND v.mode = e.mode
WHERE e.tree_oid = $1 AND e.name IS NOT NULL`
	args := []any{o.OID, prefix}
	if only != "" {
		q += " AND e.name = $3"
		args = append(args, only)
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
	return out, r.stats(ctx, commit, prefix, only, out)
}

// stats fills the history counts and last change of the entries of the directory prefix
// along the first-parent chain up to commit.
func (r *Repo) stats(ctx context.Context, commit git.OID, prefix, only string, out []Entry) error {
	ch, start, release, err := r.chain(ctx, commit)
	if err != nil {
		return err
	}
	defer release()
	cond, args := "starts_with(x.path, $3)", []any{ch.id, start, prefix}
	if only != "" {
		cond, args = "(x.path = $3 OR starts_with(x.path, $4))", []any{ch.id, start, prefix + only, prefix + only + "/"}
	}
	res, err := r.e.SQL(ctx, `WITH x AS (
  SELECT DISTINCT split_part(substr(x.path, length($3) + 1), '/', 1) AS name, ch.pos, x.commit_oid
  FROM changes x JOIN fp_chain ch ON ch.commit_oid = x.commit_oid
  WHERE ch.chain = $1 AND ch.pos >= $2 AND `+cond+`
), g AS (
  SELECT x.name, count(*) AS n, count(DISTINCT coalesce(c.author_email, c.author_name)) AS a, min(x.pos) AS p
  FROM x JOIN commits c ON c.commit_oid = x.commit_oid GROUP BY x.name
)
SELECT g.name, g.n, g.a, c.commit_oid, c.author_ts, c.author_name, split_part(c.message, chr(10), 1)
FROM g JOIN fp_chain ch ON ch.chain = $1 AND ch.pos = g.p JOIN commits c ON c.commit_oid = ch.commit_oid`, args...)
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
		s := summary(row[3], row[4], row[5], row[6])
		out[i].Commits, out[i].Authors, out[i].Last = row[1].(int64), row[2].(int64), &s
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
FROM commits_of(?) c WHERE c.commit_oid = ? LIMIT 1`, r.Row.RepoID, string(commit))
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
	for _, stmt := range []string{
		"SET GLOBAL allowed_directories = [" + duckdb.QuoteText(e.dir+"/") + "]",
		"SET GLOBAL enable_external_access = false",
		"SET GLOBAL lock_configuration = true",
	} {
		if _, err := e.db.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("query: %s: %w", stmt, err)
		}
	}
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
