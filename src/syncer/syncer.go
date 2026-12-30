// Package syncer keeps the repositories of the lake in sync: the steps after a crawl that
// `ahto crawl` and `ahto serve` share (Refresh), crawling a repository again as its last
// run did (Again), and, for `ahto serve`, a queue of add, sync and remove jobs with a
// per-repository schedule (Syncer, atlas/rfc/0005, Keeping repositories in sync).
//
// It is its own package because the steps after a crawl need src/query and src/parse,
// and the tests of src/query import src/crawl.
package syncer

import (
	"context"
	"errors"
	"fmt"
	"runtime/debug"
	"slices"
	"sync"
	"time"

	"github.com/rs/zerolog"

	"github.com/inorbithr/ahto/src/crawl"
	"github.com/inorbithr/ahto/src/forge"
	"github.com/inorbithr/ahto/src/function/derive"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/parse"
	"github.com/inorbithr/ahto/src/query"
)

// RefreshOptions say which steps after a crawl run.
type RefreshOptions struct {
	// NoParse skips the parse stage even when lake.parse.enabled is on (--no-parse).
	NoParse bool
	// NoSyntaxNodes leaves syntax_nodes out of this parse run (--no-syntax-nodes).
	NoSyntaxNodes bool
	// Repos are the repository ids the parse stage is limited to: the blobs of the
	// repositories a crawl wrote, not the backlog of the lake (parse.RunOptions.Repos).
	// Empty means every repository, as `ahto parse` does.
	Repos []string
	// Slice is the parse run's slice (parse.RunOptions.Slice); 0 means parse.DefaultSlice.
	Slice int
	// Yield, when set, is asked after each published parse slice while blobs remain; true
	// stops the parse there (Refresh returns true, Run returns ErrYielded) so the caller
	// can give the lake's write lock back and continue later. The slices published stay.
	Yield func() bool
	// ParseOnly continues a parse a Yield cut short: the read models and the functions
	// are not run again.
	ParseOnly bool
	// ParseBase is added to the parse step's done and total, so a continuation reports the
	// blobs of the whole job, not only those left.
	ParseBase int64
	// Marks, when set, remembers the repositories whose parse finished for a snapshot, so
	// Run skips the parse of an unchanged sync without listing the repository's blobs.
	Marks *ParseMarks
	// beforeRefresh is set by tests only: called each time a run goes on to the parse
	// stage instead of skipping it by a mark.
	beforeRefresh func()
	// Progress, when set, gets the crawl's progress (crawl.Options.Progress, when that is
	// not set) and the steps after it: crawl.StageDerive (the read models, the logins, then
	// the functions with the blobs run of those to run), then crawl.StageParse with the
	// number of Go blobs parsed of those to parse.
	Progress func(crawl.Progress)
}

// Refresh brings the read models, and the parse tables when parsing is on, up to the last
// published crawl. A failure is logged, not returned: the crawl is published, the views
// fall back to the base tables until `ahto storage derive` runs, and `ahto parse` catches
// up the parse tables. A gateway that is stopping cancels ctx: then the step it was in
// logs one info line and the steps after it do not start. It returns true when o.Yield
// stopped the parse with blobs left. A parse that fails (a full disk, a read error) is
// returned as err after it is logged: the crawl is published and the slices parsed before
// the failure stay, but the caller must not report the sync as done.
func Refresh(ctx context.Context, l *lake.Lake, o RefreshOptions, logger zerolog.Logger) (yielded bool, err error) {
	report := func(p crawl.Progress) {
		if o.Progress != nil {
			o.Progress(p)
		}
	}
	// stopped says whether ctx ended, so a step that failed for it is not a warning.
	stopped := func(step, after string) bool {
		if ctx.Err() == nil {
			return false
		}
		logger.Info().Str("step", step).Msg("crawl: stopped while " + step + "; " + after)
		return true
	}
	if !o.ParseOnly && !refreshDerived(ctx, l, report, stopped, logger) {
		return false, nil
	}
	if !l.Settings().Parse.Enabled || o.NoParse {
		return false, nil
	}
	if !o.ParseOnly || o.ParseBase > 0 {
		// A parse-only pass of an unchanged sync may find nothing to do: it shows the step
		// when the parse reports its first count.
		report(crawl.Progress{Stage: crawl.StageParse, Done: o.ParseBase, Total: o.ParseBase, Detail: "new source files"})
	}
	ro := parse.RunOptions{NoSyntaxNodes: o.NoSyntaxNodes, Repos: o.Repos, Slice: o.Slice}
	if o.Progress != nil {
		ro.Progress = func(done, total int64) {
			report(crawl.Progress{Stage: crawl.StageParse, Done: o.ParseBase + done, Total: o.ParseBase + total, Detail: "source files"})
		}
	}
	if o.Yield != nil {
		ro.Between = func(context.Context) (*lake.Lake, error) {
			if o.Yield() {
				return nil, parse.ErrYield
			}
			return l, nil
		}
	}
	st, err := parse.Run(ctx, l, ro)
	if errors.Is(err, parse.ErrYield) {
		logger.Info().Int64("parsed", st.Parsed).Dur("took", st.Duration).Msg("crawl: gave the lake back between parse slices; the rest of the source files continue after the queued jobs")
		return true, nil
	}
	if err != nil {
		if !errors.Is(err, parse.ErrNoSpace) && stopped("parsing the source files", "run ahto parse, or the next sync with new commits does") {
			// The cancel reaches the parse as whatever its git processes report ("exec:
			// canceling Cmd"), so the error says it: the caller tells a shutdown from a failure.
			// An error that came just before the cancel would be lost, so it is logged.
			logger.Warn().Err(err).Int64("parsed", st.Parsed).Msg("crawl: parse stopped by shutdown; last error")
			return false, fmt.Errorf("crawl published; parsing the source files was stopped: %w: %w", context.Canceled, err)
		}
		logger.Warn().Err(err).Int64("parsed", st.Parsed).Msg("crawl: parsing the source files failed; the slices published before stay; run ahto parse")
		return false, fmt.Errorf("crawl published; parsing the source files failed: %w", err)
	}
	if st.Parsed > 0 || st.Skipped > 0 {
		logger.Info().Int64("parsed", st.Parsed).Int64("syntax_errors", st.SyntaxErrors).Int64("skipped", st.Skipped).
			Int64("bytes", st.Bytes).Dur("took", st.Duration).Msg("crawl: parsed the new source files")
	}
	return false, nil
}

// refreshDerived runs the steps of Refresh before the parse; false when ctx ended in one.
func refreshDerived(ctx context.Context, l *lake.Lake, report func(crawl.Progress), stopped func(step, after string) bool, logger zerolog.Logger) bool {
	// The crawl's object maps are garbage now; hand their memory back to the OS before
	// DuckDB takes its share (lake.limits.query_memory) for the read models.
	debug.FreeOSMemory()
	report(crawl.Progress{Stage: crawl.StageDerive, Detail: "read models"})
	if _, err := query.Derive(ctx, l); err != nil {
		if stopped("deriving the read models", "the next sync derives them") {
			return false
		}
		logger.Warn().Err(err).Msg("crawl: deriving the read models failed; run ahto storage derive")
	}
	if f := (&forge.Client{}); f.HasToken() {
		report(crawl.Progress{Stage: crawl.StageDerive, Detail: "GitHub logins"})
		res, err := query.ResolveLogins(ctx, l, f.CommitLogins)
		if err != nil {
			if stopped("asking GitHub for the authors' logins", "run ahto storage logins") {
				return false
			}
			logger.Warn().Err(err).Msg("crawl: asking GitHub for the authors' logins failed; run ahto storage logins")
		}
		for _, r := range res {
			logger.Info().Str("repo", r.Repo).Int("asked", r.Asked).Int("linked", r.Linked).Int("unlinked", r.Unlinked).Msg("crawl: resolved the authors' GitHub logins")
		}
	}
	// The on_blob functions of the lake's functions folder, over the blobs they have not
	// run over (atlas/rfc/0007, F-b).
	report(crawl.Progress{Stage: crawl.StageDerive, Detail: "functions"})
	fst, err := derive.Run(ctx, l, logger, func(done, total int64) {
		report(crawl.Progress{Stage: crawl.StageDerive, Done: done, Total: total, Detail: "functions"})
	})
	if err != nil {
		if stopped("running the functions", "the next sync runs them") {
			return false
		}
		logger.Warn().Err(err).Msg("crawl: running the functions failed; the next sync runs them again")
	}
	for table, n := range fst.Ran {
		logger.Info().Str("table", table).Int64("blobs", n).Int64("rows", fst.Rows[table]).Int64("failed", fst.Failed[table]).
			Dur("took", fst.Duration).Msg("crawl: ran a function over the new blobs")
	}
	return true
}

// LastRuns is the latest crawl run of every repository, by repository id.
func LastRuns(l *lake.Lake) (map[string]lake.CrawlRunRow, error) {
	runs, err := lake.ReadTable[lake.CrawlRunRow](l, lake.TableCrawlRuns)
	if err != nil {
		return nil, err
	}
	out := map[string]lake.CrawlRunRow{}
	for _, r := range runs {
		if old, ok := out[r.RepoID]; !ok || r.ManifestSeq > old.ManifestSeq {
			out[r.RepoID] = r
		}
	}
	return out, nil
}

// Again is how a repository is crawled again: from the remote of its last run, with that
// run's selection and depth, into the same repository.
func Again(l *lake.Lake, name, version string) (lake.RepositoryRow, crawl.Input, crawl.Options, error) {
	var in crawl.Input
	var o crawl.Options
	c, err := crawl.LoadCatalog(l)
	if err != nil {
		return lake.RepositoryRow{}, in, o, err
	}
	repo, err := c.Find(name)
	if err != nil {
		return repo, in, o, err
	}
	if repo.RemovedRun != nil {
		return repo, in, o, fmt.Errorf("repository %s was removed; add it again", repo.RepoID)
	}
	remotes := c.Remotes(repo.RepoID)
	if len(remotes) == 0 {
		return repo, in, o, fmt.Errorf("repository %s has no remote to fetch from", repo.RepoID)
	}
	last, err := LastRuns(l)
	if err != nil {
		return repo, in, o, err
	}
	remote := remotes[0]
	run, ran := last[repo.RepoID]
	if ran {
		if i := slices.IndexFunc(remotes, func(r lake.RemoteRow) bool { return r.RemoteID == run.RemoteID }); i >= 0 {
			remote = remotes[i]
		}
		if o.Selection, err = crawl.ParseSelection(run.Selection); err != nil {
			return repo, in, o, err
		}
		o.Depth = int(run.Depth)
	}
	o.As, o.AhtoVersion = repo.RepoID, version
	in, err = crawl.ResolveInput(l.Settings(), remote.URL)
	return repo, in, o, err
}

// ErrYielded is what Run returns, with the crawl's result, when RefreshOptions.Yield
// stopped the parse after a slice: the crawl is published, the rest of the parse is left.
var ErrYielded = errors.New("syncer: the parse yielded the lake between slices")

// Run is one crawl of a lake opened for writing and the steps after it: Again for a
// repository of the lake, or a new input.
func Run(ctx context.Context, l *lake.Lake, in crawl.Input, o crawl.Options, ro RefreshOptions, logger zerolog.Logger) (crawl.Result, error) {
	if o.Progress == nil {
		o.Progress = ro.Progress
	}
	res, err := crawl.Crawl(ctx, l, in, o)
	if err != nil {
		return res, err
	}
	if res.Warning != "" {
		logger.Warn().Str("repository", res.Repository).Msg(res.Warning)
	}
	CompactSmall(ctx, l, logger)
	// A crawl with no repository id leaves Repos empty, and the parse stage then reads the
	// whole lake, as ahto parse does.
	if len(ro.Repos) == 0 && res.RepoID != "" {
		ro.Repos = []string{res.RepoID}
	}
	if Fresh(l, res) {
		// Nothing new to derive or link: a scheduled sync of golang/go re-ran all of it
		// every 300 s for nothing (an MCP play, 2026-11-27). The parse still looks for
		// blobs of the repository it has not parsed: a parse that a restart, a failure or a
		// full disk cut short is finished by the next sync, new commits or not. When this
		// process finished the parse of this very snapshot (ro.Marks) the listing is
		// skipped: it reads the lake's tables under the write lock, which a lake of
		// millions of blobs makes slow.
		if ro.Marks.Done(res) {
			return res, nil
		}
		ro.ParseOnly = true
	}
	yielded, err := refreshMarked(ctx, l, ro, res, logger)
	if err != nil {
		return res, err
	}
	if yielded {
		return res, ErrYielded
	}
	return res, nil
}

// RunRow is Run that also answers the repository's row, as the catalog holds it after the
// crawl: the tail the bench's sync and its cut lake share.
func RunRow(ctx context.Context, l *lake.Lake, in crawl.Input, o crawl.Options, ro RefreshOptions, logger zerolog.Logger) (crawl.Result, lake.RepositoryRow, error) {
	res, err := Run(ctx, l, in, o, ro, logger)
	if err != nil {
		return res, lake.RepositoryRow{}, err
	}
	c, err := crawl.LoadCatalog(l)
	if err != nil {
		return res, lake.RepositoryRow{}, err
	}
	row, err := c.Find(res.RepoID)
	return res, row, err
}

// refreshMarked is Refresh for the crawl res, and marks the snapshot as parsed when the
// parse ran to its end: not yielded, not failed, not cut short by ctx, parsing on.
func refreshMarked(ctx context.Context, l *lake.Lake, ro RefreshOptions, res crawl.Result, logger zerolog.Logger) (bool, error) {
	if ro.beforeRefresh != nil {
		ro.beforeRefresh()
	}
	yielded, err := Refresh(ctx, l, ro, logger)
	if err == nil && !yielded && ctx.Err() == nil && !ro.NoParse && l.Settings().Parse.Enabled {
		ro.Marks.Set(res)
	}
	return yielded, err
}

// ParseMarks remembers, in memory, the snapshot of each repository whose parse finished.
// A restart forgets them, and the next unchanged sync of each repository lists its
// unparsed blobs once, which is what finishes a parse the restart cut short. The extraction
// version cannot move while the process runs, so the snapshot is the whole key. A nil
// *ParseMarks marks nothing.
//
// Blobs that no mirror has are listed again by every parse run, but a run that ended
// without error counts them as done: they cost nothing more until the snapshot changes.
type ParseMarks struct {
	mu sync.Mutex
	by map[string]string
}

// Done is whether the parse of the snapshot of res finished.
func (m *ParseMarks) Done(res crawl.Result) bool {
	if m == nil || res.RepoID == "" || res.SnapshotID == "" {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.by[res.RepoID] == res.SnapshotID
}

// Forget drops the mark of a repository: a removed repository added again has the same
// snapshot id with none of its blobs parsed.
func (m *ParseMarks) Forget(repoID string) {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.by, repoID)
}

// Set marks the snapshot of res as parsed.
func (m *ParseMarks) Set(res crawl.Result) {
	if m == nil || res.RepoID == "" || res.SnapshotID == "" {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.by == nil {
		m.by = map[string]string{}
	}
	m.by[res.RepoID] = res.SnapshotID
}

// Fresh is whether the steps after crawl res before the parse have nothing to do: the
// crawl found nothing new and the read models match the lake. The parse is not one of
// them: Run lists the repository's unparsed blobs even then.
func Fresh(l *lake.Lake, res crawl.Result) bool {
	return res.Status == crawl.StatusUnchanged && query.ReadModelsCurrent(l.Current())
}

// smallFile is the size under which a file is small: a table with many small files has them put
// together after a crawl (query.CompactSmall). Every crawl adds a crawl_runs
// file of one row, an unchanged one too: with scheduled syncs a lake had 16,320 crawl_runs
// files of 5.5 KB on 2026-11-28, and every new manifest made the gateway open them all, at
// 450 to 690% CPU, while point lookups on symbols timed out. The small files are cheap to
// rewrite; the big ones are left to `ahto storage compact`. Until 2026-12-29 the average of
// all files counted, and a table with some big files kept its small ones for good: calls had
// 23 files over 8 MB and 635 under 1 MB, one for each parse, and every question opened them all.
const smallFile = 1 << 20

// CompactSmall puts the small files of the tables together when they are many
// (query.CompactSmall); Run and ahto crawl call it after a crawl. A failure is
// only logged: the rows are unchanged and the next crawl tries again.
//
// A failed compaction is not tried again for compactBackoff, which doubles with each failure
// up to maxCompactBackoff, so a table that cannot be compacted costs one log line per try,
// not one rewrite per crawl (#1330). A panic in it is logged, never raised: the compaction
// cannot end the gateway.
func CompactSmall(ctx context.Context, l *lake.Lake, logger zerolog.Logger) {
	if !compactBackoffs.ready(l.Dir()) {
		return
	}
	defer func() {
		if p := recover(); p != nil {
			compactBackoffs.failed(l.Dir())
			logger.Error().Interface("panic", p).Bytes("stack", debug.Stack()).Msg("crawl: the compaction of the small files panicked")
		}
	}()
	start := time.Now()
	ws, err := query.CompactSmall(ctx, l, smallFile)
	if err != nil {
		ev := logger.Warn()
		if ctx.Err() != nil {
			ev = logger.Debug()
		}
		ev.Err(err).Msg("crawl: could not compact the small files")
		if ctx.Err() == nil {
			compactBackoffs.failed(l.Dir())
		}
		return
	}
	compactBackoffs.succeeded(l.Dir())
	for _, w := range ws {
		logger.Info().Str("table", w.Table).Int("files_before", w.FilesBefore).Int("files_after", w.FilesAfter).
			Dur("took", w.Took).Msg("crawl: compacted the small files")
	}
	if len(ws) > 0 {
		logger.Info().Int("tables", len(ws)).Dur("took", time.Since(start)).Msg("crawl: the compaction of the small files is done")
	}
}

// Backoff of a failed CompactSmall.
var (
	compactBackoff    = time.Minute
	maxCompactBackoff = time.Hour
)

// compactBackoffs are the failures of CompactSmall, by lake directory.
var compactBackoffs = &backoffs{}

// backoffs keeps, per key, when to try again after a failure.
type backoffs struct {
	mu sync.Mutex
	by map[string]struct {
		next  time.Time
		delay time.Duration
	}
}

// ready is whether key may be tried now.
func (b *backoffs) ready(key string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return !time.Now().Before(b.by[key].next)
}

// failed delays the next try of key: compactBackoff after the first failure, twice as long
// after each next, up to maxCompactBackoff.
func (b *backoffs) failed(key string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.by == nil {
		b.by = map[string]struct {
			next  time.Time
			delay time.Duration
		}{}
	}
	d := min(max(b.by[key].delay*2, compactBackoff), maxCompactBackoff)
	b.by[key] = struct {
		next  time.Time
		delay time.Duration
	}{time.Now().Add(d), d}
}

// succeeded forgets the failures of key.
func (b *backoffs) succeeded(key string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.by, key)
}

// micros is a crawl_runs time as a time.Time; zero stays zero.
func micros(us int64) time.Time {
	if us == 0 {
		return time.Time{}
	}
	return time.UnixMicro(us).UTC()
}

// ErrStopped is the error of a job that the gateway's shutdown cut short.
var ErrStopped = errors.New("stopped: the gateway shut down")

// errBusy is a job that could not take the lake's write lock.
var errBusy = errors.New("another ahto is writing the lake (a crawl, a parse or storage gc); sync again when it finishes")
