package query

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/inorbithr/ahto/src/crawl"
	"github.com/inorbithr/ahto/src/lake"
)

// headReachTable holds, for each argument head_commits was called with, the repository it
// resolves to and the commits that repository's default branch reaches: arg is the id or
// name as the call gave it, repo_id the id it names. Go walks the graph (graph.go) and appends the rows before the statement
// runs, so no table function reads DuckDB back from inside a running query: the pool's
// few connections would deadlock under load.
const headReachTable = "CREATE TABLE IF NOT EXISTS head_reach (arg VARCHAR, repo_id VARCHAR, commit_oid VARCHAR)"

// headCall is a call of head_commits with a literal repository id or name.
var headCall = regexp.MustCompile(`(?i)head_commits\s*\(\s*'([^']*)'`)

// headCommitsArgs are the repository ids q passes head_commits as literals; nil when one
// call passes something else (NULL for every repository, a column, a subquery), which then
// needs every repository.
func headCommitsArgs(q string) []string {
	m := headCall.FindAllStringSubmatch(q, -1)
	if len(m) < strings.Count(strings.ToLower(q), "head_commits") {
		return nil
	}
	ids := make([]string, 0, len(m))
	for _, s := range m {
		ids = append(ids, s[1])
	}
	return ids
}

// headReach fills head_reach for the repositories ids, every repository with a snapshot
// when ids is nil, once per engine and repository. An id the lake does not have adds no
// rows, so head_commits of it is empty, as commits_of is.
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

// headRepoID is the repository a head_commits argument names: its id, or a name as
// crawl.Catalog.Find takes one (owner/name, host/owner/name, a URL), since agents write
// head_commits('owner/name') as often as the id. "" when the lakes have neither, or the
// name is more than one repository's.
func (e *Engine) headRepoID(arg string) string {
	if _, ok := e.m.Repos[arg]; ok || e.l == nil {
		return arg
	}
	ls := []*lake.Lake{e.l}
	for _, p := range e.others {
		ls = append(ls, p.l)
	}
	c, err := crawl.LoadCatalog(ls...)
	if err != nil {
		return ""
	}
	r, err := c.Find(arg)
	if err != nil {
		return ""
	}
	return r.RepoID
}

// headRows are the rows of head_reach for the repository arg names (headRepoID): arg as
// the call gave it, so the macro's arg = repo matches, and the id it resolves to, so a
// query groups or joins on repo_id: none when the lake has no snapshot of it.
func (e *Engine) headRows(ctx context.Context, arg string) ([][]any, error) {
	id := e.headRepoID(arg)
	if e.m.Repos[id].LastSnapshot == "" {
		return nil, nil
	}
	r, err := e.Repo(lake.RepositoryRow{RepoID: id, DisplayName: id})
	if err != nil {
		return nil, err
	}
	head, err := r.Head(ctx, "commit")
	if err != nil {
		return nil, fmt.Errorf("query: head_commits(%q): %w", id, err)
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
// head_commits query on a new lake version does not pay for the walk. A query that names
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
