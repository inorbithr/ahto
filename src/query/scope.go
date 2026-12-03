package query

import (
	"context"
	"errors"
	"path/filepath"
)

// ownRows returns the rows of table t (one keyed by commit_oid, such as changes) as a
// parenthesised select over only the lake files that hold a commit of the repository,
// finding them on the first call. The views span every repository's files and changes is
// sorted by commit_oid, a hash, so no file is ever skipped by its min and max: a
// time-lapse window of golang/go read 1.4 GB of other repositories' changes for 2,000
// rows (measured 2026-11-24). An engine's manifest never changes, so neither does the
// answer. A failed search is not kept.
//
// Only changes is narrowed. A blob is written by the crawl that first sees it, so
// golang/go's blobs were in 12 of 17 files and its file_versions in 13; narrowing
// commits left a 16-frame window at 319 ms against 310 ms (all 2026-11-25).
func (r *Repo) ownRows(ctx context.Context, t string) (string, error) {
	r.ownMu.Lock()
	defer r.ownMu.Unlock()
	if rel, ok := r.own[t]; ok {
		return rel, nil
	}
	rel, err := r.e.filesWith(ctx, t, "commit_oid IN (SELECT commit_oid FROM repo_commits WHERE repo_id = ?)", r.Row.RepoID)
	if err != nil {
		return "", err
	}
	if r.own == nil {
		r.own = map[string]string{}
	}
	r.own[t] = rel
	return rel, nil
}

// filesWith is the relation of table t over the lake files that hold a row where cond
// holds. If DuckDB names a file the manifest does not, it is the whole table.
func (e *Engine) filesWith(ctx context.Context, t, cond string, args ...any) (string, error) {
	if len(e.others) > 0 {
		// Over several lakes the view already picks each row's lake (OpenLakes).
		sel, err := e.views[t].get()
		return "(" + sel + ")", err
	}
	files := e.m.Files(t)
	if len(files) == 0 {
		return relation(t, e.dir, nil, false)
	}
	abs := make(map[string]string, len(files))
	for _, f := range files {
		abs[filepath.Join(e.dir, filepath.FromSlash(f))] = f
	}
	found := map[string]bool{}
	err := e.Each(ctx, "SELECT DISTINCT filename FROM "+readParquet(e.dir, files, true)+" WHERE "+cond, args,
		func(row []any) error {
			name, _ := row[0].(string)
			if _, ok := abs[name]; !ok {
				return errUnknownFile
			}
			found[abs[name]] = true
			return nil
		})
	if errors.Is(err, errUnknownFile) {
		return relation(t, e.dir, files, false)
	}
	if err != nil {
		return "", err
	}
	var keep []string
	for _, f := range files {
		if found[f] {
			keep = append(keep, f)
		}
	}
	return relation(t, e.dir, keep, false)
}

// errUnknownFile stops filesWith at a file name the manifest does not hold.
var errUnknownFile = errors.New("query: a file outside the manifest")
