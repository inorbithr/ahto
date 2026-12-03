package source

import (
	"time"

	sourcev1 "github.com/inorbithr/ahto/sdk/go/ahto/source/v1"
	"github.com/inorbithr/ahto/src/query"
)

// callTrace is the timing of one source call, kept to explain a slow one (#348). It holds
// the repository id, the snapshot and the time of each phase, never the path, the query or
// any content: those can be a customer's.
type callTrace struct {
	method  string
	repo    string // the RepoID, empty when the call failed before it was known
	seq     int64  // the manifest seq of the snapshot that answered
	hit     bool   // the answer came from the snapshot's cache
	start   time.Time
	acquire time.Duration
	blob    time.Duration
	file    *query.FileTimings // GetFile only: the phases of query.Repo.File
	search  *searchTimings     // Search only: the phases of the search
}

// searchTimings is the time of a Search by phase: Head is reading every repository's head, then
// one phase per kind. The kinds run at once, one part per kind and repository, so a kind's time is
// the longest part of that kind (all of them, in a search of one repository), and the phases do not
// add up to the total. Partial says a git grep ran out of its budget; Repos is how many were searched.
type searchTimings struct {
	Head    time.Duration
	Kind    map[sourcev1.SearchKind]time.Duration
	Repos   int
	Partial bool
}

// searchFields are the log field of each kind's time.
var searchFields = map[sourcev1.SearchKind]string{
	sourcev1.SearchKind_SEARCH_KIND_FILE: "file_ms", sourcev1.SearchKind_SEARCH_KIND_SYMBOL: "symbol_ms",
	sourcev1.SearchKind_SEARCH_KIND_COMMIT: "commit_ms", sourcev1.SearchKind_SEARCH_KIND_PERSON: "person_ms",
	sourcev1.SearchKind_SEARCH_KIND_CODE: "code_ms",
}

// fileTimings is where Repo.FileTimed adds its phases; nil when the call keeps none.
func (t *callTrace) fileTimings() *query.FileTimings {
	if t == nil {
		return nil
	}
	return t.file
}

// log writes one "slow source call" line when the call took lake.limits.slow_call or
// longer. A fast call costs the comparison.
func (t *callTrace) log(s *Server) {
	took := time.Since(t.start)
	limit := s.settings.Limits.SlowCall
	if limit < 0 || took < limit {
		return
	}
	ev := s.logger.Info().Str("method", t.method).Str("repo", t.repo).Int64("manifest_seq", t.seq).
		Bool("cache_hit", t.hit).Float64("total_ms", ms(took)).Float64("acquire_ms", ms(t.acquire))
	if t.file != nil && !t.hit {
		ev = ev.Float64("lookup_ms", ms(t.file.Lookup)).Float64("entries_ms", ms(t.file.Entries)).
			Float64("owners_ms", ms(t.file.Owners)).Float64("cochanges_ms", ms(t.file.CoChanges))
	}
	if t.search != nil && !t.hit {
		ev = ev.Int("repos", t.search.Repos).Bool("partial", t.search.Partial).Float64("head_ms", ms(t.search.Head))
		for k, d := range t.search.Kind {
			ev = ev.Float64(searchFields[k], ms(d))
		}
	}
	if t.method == "GetFile" {
		ev = ev.Float64("blob_ms", ms(t.blob))
	}
	ev.Msg("slow source call")
}

func ms(d time.Duration) float64 { return float64(d.Microseconds()) / 1000 }
