package source

import (
	"time"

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
	if t.method == "GetFile" {
		ev = ev.Float64("blob_ms", ms(t.blob))
	}
	ev.Msg("slow source call")
}

func ms(d time.Duration) float64 { return float64(d.Microseconds()) / 1000 }
