package query

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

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

// repoArgs are the literal repositories q passes commits_of: heads for the 'head' form,
// names for the one-argument form. every is true when a call of the head form passes
// something else (NULL for every repository, a column, a subquery, an expression), which
// then needs every repository; q has the form when it holds 'head' after a call. A mode
// other than 'head' is an invalid argument.
func repoArgs(q string) (heads, names []string, every bool, err error) {
	m := commitsCall.FindAllStringSubmatch(q, -1)
	for _, s := range m {
		switch {
		case s[2] == "" && !strings.Contains(s[0], ","):
			names = append(names, s[1])
		case strings.EqualFold(s[2], "head"):
			heads = append(heads, s[1])
		default:
			return nil, nil, false, invalid("commits_of(repo, %q): the only mode is 'head'", s[2])
		}
	}
	if len(commitsCallAny.FindAllString(q, -1)) > len(m) && strings.Contains(strings.ToLower(q), "'head'") {
		every = true
	}
	return heads, names, every, nil
}

// fillArgs fills head_reach and repo_arg for the repositories the commits_of calls of q
// name.
func (e *Engine) fillArgs(ctx context.Context, q string) error {
	heads, names, every, err := repoArgs(q)
	if err != nil {
		return err
	}
	if err := e.repoArgs(ctx, names...); err != nil {
		return err
	}
	if every {
		return e.headReach(ctx, nil)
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
	e.headMu.Lock()
	defer e.headMu.Unlock()
	for _, id := range ids {
		if e.headFilled[id] {
			continue
		}
		rows, err := e.headRows(ctx, id)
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
		return "", invalid("%v", err)
	}
	if err != nil {
		return "", nil //nolint:nilerr // an unknown name has no rows
	}
	return r.RepoID, nil
}

// headRows are the rows of head_reach for the repository arg names (headRepoID): arg as
// the call gave it, so the macro's arg = repo matches, and the id it resolves to, so a
// query groups or joins on repo_id: none when the lake has no snapshot of it.
func (e *Engine) headRows(ctx context.Context, arg string) ([][]any, error) {
	id, err := e.headRepoID(arg)
	if err != nil {
		return nil, err
	}
	if e.m.Repos[id].LastSnapshot == "" {
		return nil, nil
	}
	r, err := e.Repo(lake.RepositoryRow{RepoID: id, DisplayName: id})
	if err != nil {
		return nil, err
	}
	head, err := r.Head(ctx, "commit")
	if err != nil {
		return nil, fmt.Errorf("query: commits_of(%q, 'head'): %w", id, err)
	}
	g, s, err := r.reach(ctx, head)
	if err != nil || s == nil {
		return nil, err
	}
	var rows [][]any
	for i, oid := range g.oids {
		if s.has(int32(i)) {
			rows = append(rows, []any{arg, id, oid})
		}
	}
	return rows, nil
}

// WarmHeads fills head_reach for every repository, one at a time, so the first
// head-form query on a new lake version does not pay for the walk. A query that names
// one repository waits for at most one other repository's fill. It stops when ctx ends.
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
	for _, id := range ids {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := e.headReach(ctx, []string{id}); err != nil {
			return err
		}
	}
	return nil
}
