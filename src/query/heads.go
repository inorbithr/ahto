package query

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"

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

// repoArgTable holds the names commits_of(repo) was called with that are not an id, and
// the id each names, so the one-argument form takes owner/name as the head form does.
const repoArgTable = "CREATE TABLE IF NOT EXISTS repo_arg (arg VARCHAR, repo_id VARCHAR)"

// commitsCall is a call of commits_of with a literal repository, and a literal mode when
// it has one. The closing quote must be followed by the end of the argument list, so
// 'a' || x and 'a' || 'b' are not the literal 'a'.
var commitsCall = regexp.MustCompile(`(?i)\bcommits_of\s*\(\s*'([^']*)'\s*(?:,\s*'([^']*)'\s*)?\)`)

// commitsCallAny is a call of commits_of with anything for an argument.
var commitsCallAny = regexp.MustCompile(`(?i)\bcommits_of\s*\(`)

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
		case s[2] == "" && !strings.Contains(s[0], ","):
			names = append(names, s[1])
		case s[2] == "head":
			heads = append(heads, s[1])
		default:
			revs = append(revs, revArg{repo: s[1], rev: s[2]})
		}
	}
	if len(commitsCallAny.FindAllString(q, -1)) > len(m) && strings.Contains(strings.ToLower(q), "'head'") {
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
		if _, ok := e.m.Repos[arg]; ok || e.argFilled[arg] {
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
// when ids is nil, once per engine and repository. An id the lake does not have adds no
// rows, so the head form of it is empty, as the one-argument form is.
func (e *Engine) headReach(ctx context.Context, ids []string) error {
	if ids == nil {
		for id := range e.m.Repos {
			ids = append(ids, id)
		}
		slices.Sort(ids)
	}
	for _, id := range ids {
		if err := e.headReachOne(ctx, id); err != nil {
			return err
		}
	}
	return nil
}

// headReachOne is headReach for one repository (arg is an id or a name). The walk runs
// outside e.headMu, so the repositories of a parallel warm-up (SetWarmParallel) walk at once;
// the rows are added under it, and a repository two callers walked is filled once.
func (e *Engine) headReachOne(ctx context.Context, arg string) error {
	e.headMu.Lock()
	filled := e.headFilled[arg]
	e.headMu.Unlock()
	if filled {
		return nil
	}
	start := time.Now()
	id, k, walked, err := e.headOidsKept(ctx, arg)
	if err != nil {
		return err
	}
	e.headMu.Lock()
	defer e.headMu.Unlock()
	if e.headFilled[arg] {
		return nil
	}
	if k.snap != "" {
		// Streamed: one row at a time, never a [][]any of every commit (about 150 MB for
		// the Linux history).
		rows := func(yield func([]any) bool) {
			for _, oid := range k.oids {
				if !yield([]any{arg, id, oid}) {
					return
				}
			}
		}
		if len(k.oids) > 0 {
			if _, err := e.db.Append(context.WithoutCancel(ctx), "", "head_reach", rows); err != nil {
				return fmt.Errorf("query: head_reach: %w", err)
			}
		}
		if e.headKept == nil {
			e.headKept = map[string]headKept{}
		}
		e.headKept[id] = k
		if walked {
			e.headWalks++
		}
	}
	if e.headFilled == nil {
		e.headFilled = map[string]bool{}
	}
	e.headFilled[arg] = true
	e.observe("head_reach", e.nameOf(id), start)
	return nil
}

// revReach fills head_reach under repo@rev for each call of the rev form, once per
// engine and call: the commits rev reaches, as git log <rev> lists them. A repository the
// lakes do not have adds no rows.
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

// headOidsKept is the commits the default branch of arg's repository reaches, with the id and
// the snapshot they are for: a repository whose snapshot e inherited rows for (InheritHeads)
// skips the walk, and walked says whether it ran. A zero headKept is a repository with no
// snapshot.
func (e *Engine) headOidsKept(ctx context.Context, arg string) (id string, k headKept, walked bool, err error) {
	id, err = e.headRepoID(arg)
	if err != nil {
		return "", headKept{}, false, err
	}
	snap := e.m.Repos[id].LastSnapshot
	if snap == "" {
		return id, headKept{}, false, nil
	}
	e.headMu.Lock()
	k, ok := e.headKept[id]
	if p, had := e.headPrev[id]; !ok && had && p.snap == snap {
		k, ok = p, true
	}
	e.headMu.Unlock()
	if !ok || k.snap != snap {
		oids, err := e.headOids(ctx, id)
		if err != nil {
			return id, headKept{}, false, err
		}
		return id, headKept{snap: snap, oids: oids}, true, nil
	}
	return id, k, false, nil
}

// headRepoID is the repository a commits_of argument names: its id, or a name as
// crawl.Catalog.Find takes one (owner/name, host/owner/name, a URL), since agents write
// owner/name as often as the id. "" when the lakes have neither; a name that is more than
// one repository's is an invalid argument, not an empty answer.
func (e *Engine) headRepoID(arg string) (string, error) {
	if _, ok := e.m.Repos[arg]; ok || e.l == nil {
		return arg, nil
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
	if errors.Is(err, crawl.ErrAmbiguousName) {
		return "", invalidWith{err}
	}
	if err != nil {
		return "", nil //nolint:nilerr // an unknown name has no rows
	}
	return r.RepoID, nil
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
	r, err := e.Repo(lake.RepositoryRow{RepoID: id, DisplayName: e.nameOf(id)})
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

// WarmHeads fills head_reach for every repository, at most SetWarmParallel of them at a time, so the first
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
	ids := make([]string, 0, len(e.m.Repos))
	for id := range e.m.Repos {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	err := warmEach(ctx, e, ids, func(id string) error { return e.headReachOne(ctx, id) })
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
