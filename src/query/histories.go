package query

import (
	"context"
	"fmt"
	"maps"
	"slices"

	"github.com/inorbithr/ahto/src/lake"
)

// LoadHistories reads how many rows repo_commits holds of each repository that a crawl with a depth cut, for
// Repo.Version. The snapshot does not say that the history grew: it is a hash of the refs, and a crawl with a greater
// depth brings older commits with the same refs. The rows are counted, not the commits: a commit that was cut and now has
// its parent brings no commit, but a row with the other mark. The number only grows: a crawl adds a row for each new
// commit and each changed mark, files put together keep every row, and only a removed repository loses its rows.
//
// It takes old's answer when no file of repo_commits changed. When the read fails every repository gets the position of
// this state of the lake, which no other state has, so nothing kept is used and nothing is kept for later. Call it before
// Repo. An engine it was not called for has no counts, which is right for one that keeps nothing past its own state.
func (e *Engine) LoadHistories(ctx context.Context, old *Engine) error {
	e.histories, e.unread = nil, ""
	files := absPaths(e.dir, e.m.Files(lake.TableRepoCommits))
	for _, p := range e.others { // every lake's own files: their view has only the latest row of a commit
		files = append(files, absPaths(p.dir, p.m.Files(lake.TableRepoCommits))...)
	}
	e.historyFiles = files
	if len(files) == 0 {
		return nil
	}
	if old != nil && old.unread == "" && slices.Equal(old.historyFiles, files) {
		e.histories = maps.Clone(old.histories)
		return nil
	}
	from := readParquetOf(files, false)
	out := map[string]string{}
	err := e.Each(ctx, `SELECT repo_id, count(*) FROM `+from+`
WHERE repo_id IN (SELECT repo_id FROM `+from+` WHERE shallow) GROUP BY repo_id`, nil, func(row []any) error {
		if id, ok := row[0].(string); ok {
			out[id] = fmt.Sprintf("+%v", row[1])
		}
		return nil
	})
	if err != nil {
		e.unread = "+" + e.snapshot
		return fmt.Errorf("query: how far the histories go: %w", err)
	}
	e.histories = out
	return nil
}

// history is what Version adds to the snapshot of the repository with this id: nothing when its history was never cut.
func (e *Engine) history(id string) string {
	if e.unread != "" {
		return e.unread
	}
	return e.histories[id]
}

// Version names what a crawl last brought of the repository: its snapshot, and for a repository with a cut history also
// how far that goes (LoadHistories). What is kept past one state of the lake is kept under it, not under Snapshot.
func (r *Repo) Version() string { return r.Snapshot + r.history }

// MayGrow is whether the history of a commit may get longer with a later crawl: it is cut or was, or that is not known.
func (r *Repo) MayGrow() bool { return r.history != "" }
