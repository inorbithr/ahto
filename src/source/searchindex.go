package source

// The search index answers the file, symbol, commit and person kinds of Search from
// memory (query.SearchIndex), kept in the same byte-bounded cache as the code index
// (Server.codeIndexes, lake.limits.search_memory) and built through the same Server.do and
// Server.warm. A call that finds no index ready runs the SQL, as one without a code index
// runs git grep (ADR 0045).

import (
	"context"
	"fmt"
	"sync/atomic"
	"time"

	"github.com/inorbithr/ahto/src/git"
	"github.com/inorbithr/ahto/src/query"
)

// searchIndex is a query.SearchIndex in the cache.
type searchIndex struct{ *query.SearchIndex }

func (x searchIndex) cacheSize() int64 { return x.CacheSize() }

// searchIndexKey names the search index of repo at commit in Server.codeIndexes. Its rows are
// what the lake holds of that commit, its files and its history; stamp (see
// query.Repo.SearchIndexStamp) says how much of it there is. The lake-wide file hash (the old
// state.history) is not in it: another repository's sync changes that, and an unchanged sync too,
// and neither changes these rows (#482). Nor is the snapshot: a commit on any branch makes a new
// one, and each took the index of a head that had not moved, 1.4 to 1.7 s to build (2026-12-29).
func searchIndexKey(repo string, commit git.OID, stamp string) string {
	return "searchindex\x00" + repo + "\x00" + string(commit) + "\x00" + stamp
}

// searchStamp is r's query.Repo.SearchIndexStamp at commit, counted once per state.
func (st *state) searchStamp(ctx context.Context, r *query.Repo, commit git.OID) (string, error) {
	st.stampMu.Lock()
	defer st.stampMu.Unlock()
	k := r.Row.RepoID + "\x00" + string(commit)
	if v, ok := st.stamps[k]; ok {
		return v, nil
	}
	v, err := r.SearchIndexStamp(ctx, commit)
	if err != nil {
		return "", err
	}
	if st.stamps == nil {
		st.stamps = map[string]string{}
	}
	st.stamps[k] = v
	return v, nil
}

// searchIndex is the search index of r at commit when it is built, else nil (see index).
func (s *Server) searchIndex(ctx context.Context, st *state, r *query.Repo, commit git.OID, wait bool) (*query.SearchIndex, error) {
	if s.codeIndexes == nil {
		return nil, nil
	}
	stamp, err := st.searchStamp(ctx, r, commit)
	if err != nil {
		// The stamp is a query on the engine: it hits the spill cap as the build does, and
		// the search then falls back to SQL with no index (#1410), so it is a failed build too.
		if ctx.Err() == nil {
			s.builds.Record("search_index", r.Row.DisplayName, err)
		}
		return nil, err
	}
	var built atomic.Bool
	v, err := s.index(ctx, st, searchIndexKey(r.Row.RepoID, commit, stamp), "searchindex\x00"+r.Row.RepoID, "the search index of "+r.Row.DisplayName, wait, func(ctx context.Context, rebuild bool) (any, error) {
		built.Store(true)
		start := time.Now()
		x, err := r.BuildSearchIndex(ctx, commit, s.indexLimit(r.Row.RepoID, "searchindex"), s.indexReserver(r.Row.RepoID, "searchindex", rebuild))
		if ctx.Err() == nil {
			s.builds.Record("search_index", r.Row.DisplayName, err)
		}
		if err != nil {
			// A build the process stopped (a command that ends) is not a failure to report.
			if ctx.Err() == nil {
				s.logger.Warn().Err(err).Str("repo", r.Row.RepoID).Msg("source: search index build failed")
			}
			return nil, fmt.Errorf("search index of %s failed", r.Row.DisplayName)
		}
		s.logger.Info().Str("repo", r.Row.DisplayName).Int64("bytes", x.CacheSize()).Bool("too_big", x.TooBig).
			Dur("took", time.Since(start)).Msg("source: search index built")
		return searchIndex{x}, nil
	})
	if v == nil || err != nil {
		return nil, err
	}
	if !built.Load() {
		s.recordServed(ctx, st, r, commit, "search_index")
	}
	x := v.(searchIndex).SearchIndex
	if x.TooBig {
		return nil, nil
	}
	return x, nil
}

// recordServed notes an ok for kind when an index was served without a build of this call, but
// only when it is the head's index of the current state: the record is per repository, so a
// cache hit for an older commit or an older state must not clear a failure of the head build
// (a build that ran records itself).
func (s *Server) recordServed(ctx context.Context, st *state, r *query.Repo, commit git.OID, kind string) {
	s.mu.RLock()
	cur := s.cur
	s.mu.RUnlock()
	if cur != st {
		return
	}
	if head, err := r.Head(ctx, "commit"); err == nil && head == commit {
		s.builds.Record(kind, r.Row.DisplayName, nil)
	}
}
