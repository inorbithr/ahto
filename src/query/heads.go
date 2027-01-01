package query

import (
	"context"
	"database/sql"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/inorbithr/ahto/src/adapters/duckdb"
	"github.com/inorbithr/ahto/src/crawl"
	"github.com/inorbithr/ahto/src/lake"
)

// headReachTable holds, for each argument commits_of(repo, 'head') was called with, the
// repository it resolves to and the commits that repository's default branch reaches: arg
// is the id or name as the call gave it, repo_id the id it names. Go walks the graph
// (graph.go) and appends the rows before the statement runs, so no table function reads
// DuckDB back from inside a running query: the pool's few connections would deadlock
// under load.
const headReachTable = "CREATE TABLE IF NOT EXISTS head_reach (arg VARCHAR, repo_id VARCHAR, commit_oid VARCHAR)"

// repoArgTable holds the names commits_of, head_files and head_tree were called with that
// are not an id, and the id each names, so they take owner/name as an id.
const repoArgTable = "CREATE TABLE IF NOT EXISTS repo_arg (arg VARCHAR, repo_id VARCHAR)"

// headWalkTable holds the files of the heads tree_files does not have: a repository crawled
// a moment ago, before the derive stage. head_files reads it beside tree_files, so a
// statement about another repository never walks: files_at reads all of tree_entries even
// when its walk starts from nothing, which on a large repository wrote gigabytes of
// temporary files for a question with LIMIT 2 (atlas/studies/0154).
const headWalkTable = "CREATE TABLE IF NOT EXISTS " + headWalkName + " (tree_oid VARCHAR, path VARCHAR, mode VARCHAR, kind VARCHAR, oid VARCHAR)"

const headWalkName = "head_walk"

// headWalkColumns are the columns of head_walk for the shadow of client SQL, which masks
// its paths as those of tree_files.
var headWalkColumns = []column{{"tree_oid", "VARCHAR"}, {"path", "VARCHAR"}, {"mode", "VARCHAR"}, {"kind", "VARCHAR"}, {"oid", "VARCHAR"}}

// treeCall is a call of head_files or head_tree with a literal repository (commitsCall says
// why the bracket follows the quote); the first group says which of the two.
var treeCall = regexp.MustCompile(`(?i)\bhead_(files|tree)"?` + gap + `\(` + gap + literal + gap + `\)`)

// gap is what SQL lets stand between two words of a call: blanks and comments.
const gap = `(?:\s|/\*(?s:.*?)\*/|--[^\n]*\n)*`

// literal is a string of SQL; the group is its text, with a quote in it still doubled (plain).
const literal = `'((?:[^']|'')*)'`

// plain is the text of a literal.
func plain(s string) string { return strings.ReplaceAll(s, "''", "'") }

// otherCalls is whether q holds the macro name more often than the literal calls found in
// it: a call with something else for an argument, or one written in a way the pattern does
// not know. It then needs every repository, as a call that is missed answers no rows and no
// error. A name in a comment counts too, which only costs time; q has none in a string (unquoted).
func otherCalls(q, name string, literal int) bool {
	return strings.Count(strings.ToLower(q), name) > literal
}

// headsNotListed are the heads of the repositories ids that tree_files does not have. It
// asks tree_files for the heads by value, so the files' minimum and maximum leave out the
// rest; one statement with NOT EXISTS built a table of every row's tree id, 250 MB for each
// question on a lake of 2.8 million rows (atlas/studies/0154). The empty tree (SHA-1 and
// SHA-256) has no files to list.
func (e *Engine) headsNotListed(ctx context.Context, ids []string) ([]string, error) {
	heads, err := e.texts(ctx, "SELECT DISTINCT head_tree(repo_id) FROM repositories WHERE repo_id IN ("+quotedList(ids)+")")
	if err != nil {
		return nil, err
	}
	heads = slices.DeleteFunc(heads, func(oid string) bool {
		return oid == "4b825dc642cb6eb9a060e54bf8d69288fbee4904" || oid == "6ef19b41225c5369f1c104d45d8d85efa9b057b53b14b4b9b939dd74decc5321"
	})
	if len(heads) == 0 {
		return nil, nil
	}
	listed, err := e.texts(ctx, "SELECT DISTINCT tree_oid FROM tree_files WHERE tree_oid IN ("+quotedList(heads)+")")
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(heads, func(oid string) bool { return slices.Contains(listed, oid) }), nil
}

// quotedList is vs as the SQL literals of an IN list.
func quotedList(vs []string) string {
	q := make([]string, len(vs))
	for i, v := range vs {
		q[i] = duckdb.QuoteText(v)
	}
	return strings.Join(q, ", ")
}

// texts are the values of the one text column q answers, without its NULLs.
func (e *Engine) texts(ctx context.Context, q string) ([]string, error) {
	rows, err := e.db.QueryContext(ctx, q)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var v sql.NullString
		if err := rows.Scan(&v); err != nil {
			return nil, err
		}
		if v.Valid {
			out = append(out, v.String)
		}
	}
	return out, rows.Err()
}

// headWalk resolves the names the head_files and head_tree calls of q pass (repo_arg) and
// fills head_walk for the repositories the head_files calls name, every repository when a
// call passes something else than a literal, once per engine and repository. Nothing is
// walked for a head tree_files has.
func (e *Engine) headWalk(ctx context.Context, q string) error {
	var args, files []string
	for _, s := range treeCall.FindAllStringSubmatch(q, -1) {
		args = append(args, plain(s[2]))
		if strings.EqualFold(s[1], "files") {
			files = append(files, plain(s[2]))
		}
	}
	if err := e.repoArgs(ctx, args...); err != nil {
		return err
	}
	every := otherCalls(q, "head_files", len(files))
	e.headMu.Lock()
	defer e.headMu.Unlock()
	var ids, names []string
	add := func(id string) {
		if !e.headWalked[id] && !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	if every {
		for _, id := range e.repoIDs() {
			add(id)
		}
	}
	for _, arg := range files {
		if _, ok := e.m.Repos[arg]; ok {
			add(arg)
		} else {
			names = append(names, arg)
		}
	}
	if len(names) > 0 && !every {
		named, err := e.texts(ctx, "SELECT repo_id FROM repo_arg WHERE arg IN ("+quotedList(names)+")")
		if err != nil {
			return fmt.Errorf("query: head_walk: %w", err)
		}
		for _, id := range named {
			add(id)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	oids, err := e.headsNotListed(ctx, ids)
	if err != nil {
		return fmt.Errorf("query: head_walk: %w", err)
	}
	for _, oid := range oids {
		if e.treeWalked[oid] {
			continue // two repositories can have one head tree
		}
		o := duckdb.QuoteText(oid)
		if _, err := e.db.ExecContext(ctx, "INSERT INTO head_walk SELECT "+o+", path, mode, kind, oid FROM files_at("+o+")"); err != nil {
			return fmt.Errorf("query: head_walk: %w", err)
		}
		if e.treeWalked == nil {
			e.treeWalked = map[string]bool{}
		}
		e.treeWalked[oid] = true
	}
	if e.headWalked == nil {
		e.headWalked = map[string]bool{}
	}
	for _, id := range ids {
		e.headWalked[id] = true
	}
	return nil
}

// commitsCall is a call of commits_of with a literal repository, and a literal mode when
// it has one. The closing quote must be followed by the end of the argument list, so
// 'a' || x and 'a' || 'b' are not the literal 'a'.
var commitsCall = regexp.MustCompile(`(?i)\bcommits_of"?` + gap + `\(` + gap + literal + gap + `(,` + gap + literal + gap + `)?\)`)

// revArg is a commits_of(repo, rev) call whose rev is not 'head': a commit id, a branch,
// a tag or HEAD, as Repo.At takes one.
type revArg struct{ repo, rev string }

// key is the arg column head_reach keeps the call's rows under: repo@rev, as the macro
// joins it.
func (a revArg) key() string { return a.repo + "@" + a.rev }

// repoArgs are the literal repositories q passes commits_of: heads for the 'head' form,
// names for the one-argument form, revs for a commit id, branch, tag or HEAD in place of
// 'head'. every is true when a call of the head form passes something else (NULL for
// every repository, a column, a subquery, an expression), which then needs every
// repository; q has the form when it holds 'head' after a call.
func repoArgs(q string) (heads, names []string, revs []revArg, every bool) {
	m := commitsCall.FindAllStringSubmatch(q, -1)
	for _, s := range m {
		switch {
		case s[2] == "":
			names = append(names, plain(s[1]))
		case s[3] == "head":
			heads = append(heads, plain(s[1]))
		default:
			revs = append(revs, revArg{repo: plain(s[1]), rev: plain(s[3])})
		}
	}
	if otherCalls(q, "commits_of", len(m)) && strings.Contains(strings.ToLower(q), "'head'") {
		every = true
	}
	return heads, names, revs, every
}

// fillArgs fills head_reach and repo_arg for the repositories the commits_of calls of q
// name.
func (e *Engine) fillArgs(ctx context.Context, q string) error {
	heads, names, revs, every := repoArgs(q)
	if err := e.repoArgs(ctx, names...); err != nil {
		return err
	}
	if err := e.revReach(ctx, revs); err != nil {
		return err
	}
	if every {
		return e.headReach(ctx, nil)
	}
	if len(heads) == 0 {
		return nil // nil would mean every repository
	}
	return e.headReach(ctx, heads)
}

// repoArgs resolves the names that are not an id once per engine (headRepoID) and appends
// them to repo_arg.
func (e *Engine) repoArgs(ctx context.Context, args ...string) error {
	e.headMu.Lock()
	defer e.headMu.Unlock()
	var rows [][]any
	var asked []string
	for _, arg := range args {
		if st, ok := e.m.Repos[arg]; ok && !st.Removed || e.argFilled[arg] {
			continue
		}
		id, err := e.headRepoID(arg)
		if err != nil {
			return err
		}
		asked = append(asked, arg)
		if id != "" {
			rows = append(rows, []any{arg, id})
		}
	}
	if len(rows) > 0 {
		if _, err := e.db.AppendRows(context.WithoutCancel(ctx), "", "repo_arg", rows); err != nil {
			return fmt.Errorf("query: repo_arg: %w", err)
		}
	}
	if e.argFilled == nil {
		e.argFilled = map[string]bool{}
	}
	for _, arg := range asked {
		e.argFilled[arg] = true
	}
	return nil
}

// headReach fills head_reach for the repositories ids, every repository with a snapshot
// when ids is nil, once per engine and repository.
func (e *Engine) headReach(ctx context.Context, ids []string) error {
	if ids == nil {
		ids = e.repoIDs()
	}
	e.headMu.Lock()
	defer e.headMu.Unlock()
	for _, id := range ids {
		if e.headFilled[id] {
			continue
		}
		rows, err := e.headRowsKept(ctx, id)
		if err != nil {
			return err
		}
		if len(rows) > 0 {
			if _, err := e.db.AppendRows(context.WithoutCancel(ctx), "", "head_reach", rows); err != nil {
				return fmt.Errorf("query: head_reach: %w", err)
			}
		}
		if e.headFilled == nil {
			e.headFilled = map[string]bool{}
		}
		e.headFilled[id] = true
	}
	return nil
}

// revReach fills head_reach under repo@rev for each call of the rev form, once per
// engine and call: the commits rev reaches, as git log <rev> lists them.
func (e *Engine) revReach(ctx context.Context, revs []revArg) error {
	if len(revs) == 0 {
		return nil
	}
	e.headMu.Lock()
	defer e.headMu.Unlock()
	for _, a := range revs {
		if e.argFilled[a.key()] {
			continue
		}
		id, err := e.headRepoID(a.repo)
		if err != nil {
			return err
		}
		if _, ok := e.m.Repos[id]; ok && e.m.Repos[id].LastSnapshot != "" {
			oids, err := e.revOids(ctx, id, a.rev)
			if err != nil {
				return err
			}
			rows := make([][]any, 0, len(oids))
			for _, oid := range oids {
				rows = append(rows, []any{a.key(), id, oid})
			}
			if len(rows) > 0 {
				if _, err := e.db.AppendRows(context.WithoutCancel(ctx), "", "head_reach", rows); err != nil {
					return fmt.Errorf("query: head_reach: %w", err)
				}
			}
		}
		if e.argFilled == nil {
			e.argFilled = map[string]bool{}
		}
		e.argFilled[a.key()] = true
	}
	return nil
}

// headKept is the commits a repository's default branch reached when head_reach was
// filled for it, with the snapshot it was filled from. A snapshot id names the
// repository's refs and commits: a crawl that finds no change keeps the last snapshot
// (crawl.go), so the same id on a later lake state means the same rows.
type headKept struct {
	snap string
	oids []string
}

// InheritHeads lets e reuse the head_reach rows old filled for the repositories whose
// snapshot is the same in e's lake state, so WarmHeads walks only the repositories whose
// refs changed. Call it before the first fill of e; a repository old no longer has is
// not carried, since e only keeps what it fills. It is safe while old is still filling.
func (e *Engine) InheritHeads(old *Engine) {
	if old == nil || old == e {
		return
	}
	old.headMu.Lock()
	prev := maps.Clone(old.headKept)
	old.headMu.Unlock()
	e.headMu.Lock()
	e.headPrev = prev
	e.headMu.Unlock()
}

// headRowsKept is headRows, but a repository whose snapshot e inherited rows for
// (InheritHeads) skips the walk. e.headMu is held.
func (e *Engine) headRowsKept(ctx context.Context, arg string) ([][]any, error) {
	id, err := e.headRepoID(arg)
	if err != nil {
		return nil, err
	}
	snap := e.m.Repos[id].LastSnapshot
	if snap == "" {
		return nil, nil
	}
	snap += e.history(id)
	k, ok := e.headKept[id]
	if p, had := e.headPrev[id]; !ok && had && p.snap == snap {
		k, ok = p, true
	}
	if !ok || k.snap != snap {
		oids, err := e.headOids(ctx, id)
		if err != nil {
			return nil, err
		}
		k = headKept{snap: snap, oids: oids}
		e.headWalks++
	}
	if e.headKept == nil {
		e.headKept = map[string]headKept{}
	}
	e.headKept[id] = k
	rows := make([][]any, 0, len(k.oids))
	for _, oid := range k.oids {
		rows = append(rows, []any{arg, id, oid})
	}
	return rows, nil
}

// headRepoID is the repository a commits_of argument names: its id, or a name as
// crawl.Catalog.Find takes one (owner/name, host/owner/name, a URL), since agents write
// owner/name as often as the id. What names no repository, a removed one, or more than one is
// an invalid argument, not an empty answer.
func (e *Engine) headRepoID(arg string) (string, error) {
	st, ok := e.m.Repos[arg]
	if ok && !st.Removed || e.l == nil {
		return arg, nil
	}
	if ok {
		return "", invalidWith{crawl.UnknownRepo(arg)}
	}
	ls := []*lake.Lake{e.l}
	for _, p := range e.others {
		ls = append(ls, p.l)
	}
	c, err := crawl.LoadCatalog(ls...)
	if err != nil {
		return "", nil //nolint:nilerr // an unreadable catalog names no repository
	}
	r, err := c.Find(arg)
	if err != nil {
		return "", invalidWith{err}
	}
	if st, ok := e.m.Repos[r.RepoID]; !ok || st.Removed {
		return "", invalidWith{crawl.UnknownRepo(arg)}
	}
	return r.RepoID, nil
}

// repoIDs is the ids of the repositories that are not removed, sorted.
func (e *Engine) repoIDs() []string {
	ids := make([]string, 0, len(e.m.Repos))
	for id, st := range e.m.Repos {
		if !st.Removed {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	return ids
}

// invalidWith is an invalid argument that keeps its own typed error, so the caller can still
// match it (crawl.AmbiguousError carries the candidates StatusOf reports).
type invalidWith struct{ err error }

func (e invalidWith) Error() string   { return e.err.Error() }
func (e invalidWith) Unwrap() []error { return []error{ErrInvalid, e.err} }

// headOids are the commits the default branch of repository id reaches: none when the
// lake has no snapshot of it.
func (e *Engine) headOids(ctx context.Context, id string) ([]string, error) {
	return e.revOids(ctx, id, "")
}

// revOids are the commits rev (Repo.At: empty and HEAD are the default branch, else a
// ref of the last snapshot or a full commit id) reaches in repository id: none when the
// lake has no snapshot of it.
func (e *Engine) revOids(ctx context.Context, id, rev string) ([]string, error) {
	r, err := e.Repo(lake.RepositoryRow{RepoID: id, DisplayName: id})
	if err != nil {
		return nil, err
	}
	head, err := r.At(ctx, rev, "commit")
	if err != nil {
		if rev == "" {
			rev = "head"
		}
		return nil, fmt.Errorf("query: commits_of(%q, %q): %w", id, rev, err)
	}
	g, s, err := r.reach(ctx, head)
	if err != nil || s == nil {
		return nil, err
	}
	var oids []string
	for i, oid := range g.oids {
		if s.has(int32(i)) {
			oids = append(oids, oid)
		}
	}
	return oids, nil
}

// WarmHeads fills head_reach for every repository, one at a time, so the first
// head-form query on a new lake version does not pay for the walk. A query that names
// one repository waits for at most one other repository's fill. It stops when ctx ends.
// A repository that fails does not stop the others: the errors are returned together.
func (e *Engine) WarmHeads(ctx context.Context) error {
	if e.dir == "" {
		return nil
	}
	if err := e.makeMacros(ctx); err != nil {
		return err
	}
	err := WarmEach(ctx, e.repoIDs(), func(id string) error {
		defer e.observe("head_reach", e.nameOf(id), time.Now())
		return e.headReach(ctx, []string{id})
	})
	if ctx.Err() != nil {
		return ctx.Err()
	}
	// The inherited rows are copied into headKept by now: let the previous state's
	// oid slices go.
	e.headMu.Lock()
	e.headPrev = nil
	e.headMu.Unlock()
	return err
}
