package source

// The search index answers the file, symbol, commit and person kinds of Search from
// memory (query.SearchIndex), kept in the same byte-bounded cache as the code index
// (Server.codeIndexes, lake.limits.search_memory) and built through the same Server.do and
// Server.warm. A call that finds no index ready runs the SQL, as one without a code index
// runs git grep (ADR 0045).

import (
	"context"
	"fmt"
	"time"

	"github.com/inorbithr/ahto/src/git"
	"github.com/inorbithr/ahto/src/query"
)

// searchIndex is a query.SearchIndex in the cache.
type searchIndex struct{ *query.SearchIndex }

func (x searchIndex) cacheSize() int64 { return x.CacheSize() }

// searchIndexKey names the search index of repo at commit in Server.codeIndexes. history
// names the lake files its rows come from (state.history): symbols and history arrive
// after a head is first searched, so a new file makes a new index.
func searchIndexKey(repo string, commit git.OID, history string) string {
	return "searchindex\x00" + repo + "\x00" + string(commit) + "\x00" + history
}

// searchIndex is the search index of r at commit when it is built, else nil (see index).
func (s *Server) searchIndex(ctx context.Context, st *state, r *query.Repo, commit git.OID, wait bool) (*query.SearchIndex, error) {
	v, err := s.index(ctx, st, searchIndexKey(r.Row.RepoID, commit, st.history), "the search index of "+r.Row.DisplayName, wait, func(ctx context.Context) (any, error) {
		start := time.Now()
		x, err := r.BuildSearchIndex(ctx, commit, s.codeIndexLimit)
		if err != nil {
			s.logger.Warn().Err(err).Str("repo", r.Row.RepoID).Msg("source: search index build failed")
			return nil, fmt.Errorf("search index of %s failed", r.Row.DisplayName)
		}
		s.logger.Info().Str("repo", r.Row.DisplayName).Int64("bytes", x.CacheSize()).Bool("too_big", x.TooBig).
			Dur("took", time.Since(start)).Msg("source: search index built")
		return searchIndex{x}, nil
	})
	if v == nil || err != nil {
		return nil, err
	}
	x := v.(searchIndex).SearchIndex
	if x.TooBig {
		return nil, nil
	}
	return x, nil
}
