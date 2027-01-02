// Package source is the SourceService of atlas/rfc/0005: the crawled repositories of the
// lake as a code browser reads them. `ahto serve` registers it with the gateway as a
// protocol.Local, with the /raw surface for file bytes and cache headers on the REST
// answers that never change.
//
// The server holds one query engine over the lake, locked down (atlas/rfc/0004, Safety).
// It looks at the lake's manifest every PollInterval; when a crawl or storage gc published
// a new one, it opens a second engine and swaps it in. Calls in flight finish on the old
// engine, which then closes.
package source

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"path"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	"golang.org/x/sync/semaphore"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/inorbithr/ahto/sdk/go"
	sourcev1 "github.com/inorbithr/ahto/sdk/go/ahto/source/v1"
	"github.com/inorbithr/ahto/src/adapters/duckdb"
	"github.com/inorbithr/ahto/src/buildhealth"
	"github.com/inorbithr/ahto/src/crawl"
	"github.com/inorbithr/ahto/src/forge"
	"github.com/inorbithr/ahto/src/git"
	"github.com/inorbithr/ahto/src/internal/selectlimits"
	"github.com/inorbithr/ahto/src/internal/tick"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/parse"
	"github.com/inorbithr/ahto/src/protocol"
	"github.com/inorbithr/ahto/src/query"
	"github.com/inorbithr/ahto/src/syncer"
	"golang.org/x/sync/errgroup"
)

// PollInterval is how often the server looks for a new manifest.
const PollInterval = time.Second

// Name is the backend name: the rpcs are source_get_tree and so on.
const Name = "source"

// Server is the SourceService over the lake of its settings.
type Server struct {
	sourcev1.UnimplementedSourceServiceServer

	settings lake.Settings
	version  string
	logger   zerolog.Logger
	runner   *git.Runner
	// forge asks GitHub and Gerrit for the review of a commit (GetReview).
	forge *forge.Client
	// pulls reads pull requests for GetPulls and WatchPulls (SetPulls).
	pulls pullHub

	ctx    context.Context // lives until Close; the held cat-file streams run under it
	cancel context.CancelFunc
	poll   sync.WaitGroup

	load    sync.Mutex // one refresh at a time
	lastErr string     // the last refresh error logged, so a missing lake logs once

	mu  sync.RWMutex
	cur *state

	blobs blobs

	// columnDocs gives the column descriptions of the functions that write tables, by
	// table then column (SetColumnDocs); nil before the function service is wired.
	columnDocs func() map[string]map[string]string

	// sync runs the add, sync and remove jobs and the sync schedule (src/syncer).
	sync *syncer.Syncer
	// hookSecret is lake.webhook's secret; nil leaves the webhook route out (hook.go).
	hookSecret []byte

	// public is public mode (SetPublic): a failed query says only its kind, and a client's
	// SQL is bounded in time and in how many run at once (queries, admitQuery).
	public atomic.Bool
	// queries holds one token for each client SQL query running in public mode.
	queries chan struct{}
	// turns bounds how many built-ins compute at once.
	turns *turns
	// holdLimit is the longest a head is held (holdHeads); a test sets a shorter one.
	holdLimit time.Duration
	// usesFirst is how long after the heads are ready the security work waits for the uses index (waitSymbols);
	// a test sets a shorter one.
	usesFirst time.Duration
	// workers runs the queries that need caps (isolate.go); it shares public.
	workers *Workers
	// runs is the agent run table a network admin's SQL and the run built-ins read
	// (SetRuns, runs.go); nil on a gateway that keeps none.
	runs atomic.Pointer[runTable]
	// runsOnly is the engine with the run views only that queryEngine opens while there is
	// no lake yet (runs.go); nil until then.
	runsMu   sync.Mutex
	runsOnly *state

	// flights are the shared analyses and code scans (flight.go); kept keeps the answers
	// that depend on a commit or a snapshot only (code scans, security analyses,
	// repository stats) across manifests, since neither ever changes; and the answers of
	// GetFile, by the snapshot and the logins files they were read from (Server.file).
	flights flights
	kept    *lru
	bigScan *lru // the last code scan too heavy for kept: scanned whole, linux takes 12 s
	// clock is the time the upkeep of a posture is measured at; nil is time.Now (tests set it).
	clock func() time.Time
	// codeIndexes are the code indexes of Search (codeindex.go), by repository and commit,
	// bounded by lake.limits.search_memory; nil when that is 0. codeIndexLimit is the
	// most text one index takes.
	codeIndexes    *lru
	builds         buildhealth.Log // failed builds and warm-ups, public-safe (#1418)
	slotMu         sync.Mutex
	slots          map[string]string // the key each slot of codeIndexes holds (index)
	codeIndexLimit int64
	codeIndexBytes int64 // search_memory itself, the bound codeIndexLimit leaves room in (indexLimit)
	// heavy lets one memory-heavy startup step run at a time: an index build or a
	// repository's security warm. Without it a new manifest's warm, a search that starts a
	// build and the warm already running each hold their working set at once.
	heavy chan struct{}
	// manifests and codeScans are the places for the two reads of a commit that callers ask for and that hold many
	// files in memory: its manifests, and its code scan, which uses every processor but one by itself. placeWait is how
	// long one waits for a place (Server.place).
	//
	// syntax is the place for a file's syntax tree that GetSyntax has to read or parse: a tree takes many times the size
	// of its file, so an answer has at most syntaxNodes nodes.
	// pasts is the places for introduced_by, which reads the versions of files through the history, blames those for
	// GetBlame. A search through a long history takes many times as long as a blame, which must not wait behind it.
	// greps is those for searches that run git grep: over code with no index yet, or none that answers.
	manifests, codeScans, syntax, pasts, blames, greps chan struct{}
	placeWait                                          time.Duration
	syntaxNodes                                        int64
	// reads and sends are the budgets of bytes for large files that callers read whole (wholeFile). sendTime is how long a
	// client of /raw may take for one.
	reads, sends *semaphore.Weighted
	sendTime     func(n int) time.Duration
	// mostWhole is the largest of them, in bytes. Tests set a lower one.
	mostWhole int64
	// warming is on under `ahto serve` (Start): each new manifest gets the security
	// analysis and code scan of every repository's head before a visitor asks.
	warming atomic.Bool
	// restarts counts the manifests that replaced a state whose heads were still loading.
	restarts atomic.Int64
	// warmed closes once the heads of the first manifest are loaded (warmHeads), or at once
	// when Start finds no lake: `ahto serve` opens its port after it, so the first calls
	// find every default branch head ready (Warmed).
	warmed     chan struct{}
	warmedOnce sync.Once
	// warmedAt is when warmed closed. Read it only after that.
	warmedAt time.Time
	started  time.Time
}

// state is one manifest version of the lake and the engine over it.
type state struct {
	// seq is the manifest seq, the sum of every lake's when the settings name locations:
	// it grows with each write to any of them.
	seq int64
	// lakeID is the lake's id, the ids of every lake joined with "+" over several.
	lakeID string
	// at is every lake's id and manifest seq: the server reloads when it changes.
	at     string
	since  map[string]repoVersion // by repository id: where its answers last changed
	lakes  []*lake.Lake
	engine *query.Engine
	// retired closes when retire has closed the engine and the lakes; nil where nothing waits for it.
	retired chan struct{}
	catalog *crawl.Catalog
	// repos are the repositories that are not removed and have a snapshot, by id.
	repos map[string]*query.Repo
	// live are the repositories that are not removed, by name.
	live []lake.RepositoryRow
	// last is the latest crawl run of each repository, by id.
	last map[string]lake.CrawlRunRow
	// feeds names the advisory, KEV and EPSS files of the manifest (feedsOf): a security
	// analysis depends on them and on the commit only.
	feeds string
	// logins names the author_logins files of the manifest (loginsOf): a file answer kept
	// across manifests (Server.file) is read again when they change.
	logins string
	// stamps are the search index stamps counted in this state (searchStamp).
	stampMu sync.Mutex
	stamps  map[string]string
	// snaps is every live repository's id and Version, sorted: holdersOfPath's answers
	// are kept in Server.kept under it, so a new manifest that moved no head keeps them.
	snaps string
	// err is why there is no engine, such as lake.ErrNoLake.
	err error
	// cold is on while this state is the first one of a start and its heads are loading:
	// a call that names a repository not yet in loaded answers Unavailable (repo) rather
	// than reading it cold beside the warm-up. loaded holds the ids of the repositories
	// whose head and default branch chain are in; headsLoaded counts them.
	cold        atomic.Bool
	loaded      sync.Map
	headsLoaded atomic.Int32
	// indexed is closed when the background build of the head files and authors is done.
	indexed     chan struct{}
	indexedOnce sync.Once
	// uses is closed when the background build of who uses which name is over (waitUses).
	uses     chan struct{}
	usesOnce sync.Once
	// symbols is closed when what every question about a symbol reads is there or given up: the uses index and
	// the fix commits of each head. The security work waits for it in the first seconds (waitSymbols).
	symbols     chan struct{}
	symbolsOnce sync.Once
	// headIdx is the one build of the head files (Server.buildHeadIndex): a slot of one that
	// the builder holds, and headIdxDone once a build finished.
	headIdx     chan struct{}
	headIdxDone atomic.Bool
	// gone is closed when a newer state replaces this one.
	gone  chan struct{}
	users sync.WaitGroup
	// cache keeps the answers of cached and the parts of others. It and arrows go on from state to
	// state: a key names the version of the repository it is about (state.version), so a new
	// snapshot of one repository leaves the answers about the others.
	cache *lru
	// lapses keeps whole time-lapses, the messages StreamTimeLapse sent (streams.go).
	lapses *lru
	// arrows keeps the Arrow IPC bytes of the named routes of the Arrow surface (arrow.go).
	arrows *lru
}

// SetColumnDocs lets GetSchema describe the columns of the fn_ tables from the loaded
// functions' manifests (function.Server.ColumnDocs). Call it before serving.
func (s *Server) SetColumnDocs(f func() map[string]map[string]string) { s.columnDocs = f }

// New returns a server over the lake of s. It opens nothing until Start or the first
// call; version goes into the ETags of the REST answers.
func New(s lake.Settings, version string, logger zerolog.Logger) (*Server, error) {
	runner, err := git.NewRunner(s.Git, git.Target{})
	if err != nil {
		return nil, err
	}
	secret, err := readHookSecret(s.Webhook.SecretFile)
	if err != nil {
		return nil, err
	}
	var srv *Server
	y, err := syncer.New(s, syncer.Options{Version: version, Logger: logger, Published: func(ctx context.Context) { _ = srv.refresh(ctx) }})
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	srv = &Server{settings: s, version: version, logger: logger, runner: runner, forge: &forge.Client{}, ctx: ctx, cancel: cancel,
		blobs: blobs{held: map[string]*heldStream{}}, heavy: make(chan struct{}, 1), sync: y, hookSecret: secret, bigScan: newWholeLRU(1, bigScanBytes), kept: newLRU(keptEntries, s.Limits.Answers().Kept), warmed: make(chan struct{}),
		queries:   make(chan struct{}, cmp.Or(s.Limits.QueryRunning, lake.DefaultQueryRunning)),
		manifests: make(chan struct{}, 2), codeScans: make(chan struct{}, 1), syntax: make(chan struct{}, 1), pasts: make(chan struct{}, 2), blames: make(chan struct{}, 2), greps: make(chan struct{}, 2), placeWait: 30 * time.Second, syntaxNodes: maxSyntaxNodes,
		reads: semaphore.NewWeighted(wholeBytes), sends: semaphore.NewWeighted(wholeBytes), sendTime: sendTime, mostWhole: mostWhole,
		turns: newTurns(s.Limits.QueryBytes(lake.HostMemory())), holdLimit: holdLimit, usesFirst: usesFirst}
	srv.pulls.start(ctx)
	srv.workers = NewWorkers(s, &srv.public, logger)
	if n := s.Limits.SearchBytes(); n > 0 {
		srv.codeIndexes, srv.codeIndexLimit, srv.codeIndexBytes = newWholeLRU(codeIndexEntries, n), n-n/4, n // room for the paths and filters
	}
	return srv, nil
}

// recordWarm notes the end of one warm-up of kind in the build record and says whether it
// failed for a reason to log: a warm-up that ended because the state went away (ctx) is
// neither recorded nor logged. name is the repository (its display name) of a step that
// runs once per repository, "" for a step that is global: repositories must not share an
// entry, or one that works would reset the consecutive failures of one that always fails.
func (s *Server) recordWarm(ctx context.Context, kind, name string, err error) bool {
	if ctx.Err() != nil {
		return false
	}
	s.builds.Record(kind, name, err)
	return err != nil
}

// BuildLog is the record of this server's index builds and warm-ups (buildhealth), which
// GetInfo and /healthz?verbose report.
func (s *Server) BuildLog() *buildhealth.Log { return &s.builds }

// AllowLocalFolders lets AddRepository crawl a folder on this machine. Off by default;
// `ahto serve` turns it on unless the gateway accepts remote clients.
func (s *Server) AllowLocalFolders(on bool) { s.sync.AllowLocal(on) }

// SetLocalRoots bounds which folders AddRepository and ListFolders may reach
// (protocol.local_roots). Empty (the default) allows any absolute path.
func (s *Server) SetLocalRoots(roots []string) { s.sync.SetLocalRoots(roots) }

// SetPublic turns public mode on or off: in public mode no email address leaves the
// server (an email field is empty, a text has each address masked), and a query DuckDB
// refuses is answered with its kind only, not DuckDB's message and where it points.
func (s *Server) SetPublic(on bool) { s.public.Store(on) }

// Local is the server as a backend of the gateway.
func (s *Server) Local() (protocol.Local, error) {
	files, err := pb.Files()
	if err != nil {
		return protocol.Local{}, err
	}
	return protocol.Local{Name: Name, Desc: &sourcev1.SourceService_ServiceDesc, Impl: s, Files: files, Times: selectlimits.CallTimes()}, nil
}

// Surfaces are /raw/v1/ and the REST surface with the immutable cache headers.
func (s *Server) Surfaces() []protocol.Surface {
	out := []protocol.Surface{s.rawSurface(), s.arrowSurface(), s.restSurface()}
	if s.hookSecret != nil {
		out = append(out, s.hookSurface())
	}
	return out
}

// Start opens the engine and looks for a new manifest every PollInterval until Close.
// A lake that is missing or fails to open is logged; the calls answer Unavailable until
// a crawl makes it.
func (s *Server) Start() {
	s.StartReader()
	s.sync.Start()
}

// StartReader is Start without the syncer: it opens the engine, warms the heads and looks
// for a new manifest every PollInterval, and never crawls. The query service uses it to
// answer typed read-only calls (ahto-light, #830).
func (s *Server) StartReader() {
	s.started = time.Now()
	s.warmOpened()
	_ = s.refresh(s.ctx)
	if cur := s.peek(); cur == nil || cur.engine == nil {
		s.warmDone(nil) // no lake yet: nothing to warm, nothing to wait for
	}
	s.poll.Add(1)
	go func() {
		defer s.poll.Done()
		tick.Every(s.ctx, PollInterval, func(ctx context.Context) { _ = s.refresh(ctx) })
	}()
}

// warmOpened turns warming on, and warms the state that serves already. A question before Start opens
// one (the never_share list asks for the repositories), and refresh opens no second state of the same
// manifest: it was served cold until the next one came.
func (s *Server) warmOpened() {
	s.load.Lock()
	defer s.load.Unlock()
	s.mu.Lock()
	st := s.cur
	open := st != nil && st.engine != nil
	if open {
		s.beginWarm(st)
	}
	s.warming.Store(true) // after cold, so Loading never calls a state ready that is about to load
	s.mu.Unlock()
	if open {
		go s.warmHeads(st)
		go s.warm(st)
	}
}

// beginWarm counts the warm-up of st, which serves or is about to; s.mu is held, warmHeads follows.
func (s *Server) beginWarm(st *state) {
	select {
	case <-s.warmed:
	default:
		st.cold.Store(true) // the first heads of this start are still loading
	}
	st.users.Add(1) // retire waits for the warm-up as for a call
}

// Warmed closes once the heads of the first manifest Start found are loaded (warmHeads:
// each repository's head, its default branch chain, head_reach and the Rust rows), when
// Start found no lake, or on Close. The rest of the warm-up (stats, security, code and
// search indexes) and every later manifest warm beside the calls.
func (s *Server) Warmed() <-chan struct{} { return s.warmed }

// warmDone closes warmed the first time; st is the state that finished warming, nil when
// there was none.
func (s *Server) warmDone(st *state) {
	s.warmedOnce.Do(func() {
		if st != nil {
			s.logger.Info().Int64("manifest_seq", st.seq).Int("repositories", len(st.live)).
				Dur("took", time.Since(s.started)).Msg("source: heads ready")
		}
		s.warmedAt = time.Now()
		close(s.warmed)
	})
}

// Loading says why the server cannot yet answer every call: "" once the heads of the first
// manifest are loaded (Warmed), else how far the load is. A repository whose head is in
// answers meanwhile; one that is not answers Unavailable (state.repo). /readyz reports it
// (protocol.Options.NotReady), so `ahto serve` can open its port at once and a proxy or a
// health check still waits for the heads.
func (s *Server) Loading() string {
	if !s.warming.Load() {
		return "" // not started, or a one-shot command that never warms
	}
	st := s.peek()
	if st != nil && st.engine != nil && st.cold.Load() {
		// The serving state gates calls while it is cold, so readiness follows it: a second
		// manifest that arrives during the first load is cold too, and /readyz stays 503.
		return fmt.Sprintf("loading: reading the heads of the repositories (%d of %d)", st.headsLoaded.Load(), len(st.repos))
	}
	select {
	case <-s.warmed:
		return ""
	default:
	}
	if st == nil || st.engine == nil {
		return "loading: the lake is opening"
	}
	return "" // the state is warm; Warmed closes as its warm-up ends
}

// Close stops the polling, waits for the calls in flight and closes the engine and the
// held streams.
func (s *Server) Close() error {
	s.sync.Close()
	s.pulls.close(s.cancel)
	s.workers.Close()
	s.warmDone(nil)
	s.poll.Wait()
	s.mu.Lock()
	old := s.cur
	s.cur = &state{err: errors.New("the server is closed"), gone: make(chan struct{})}
	s.mu.Unlock()
	if old != nil {
		close(old.gone)
		old.retire()
	}
	s.runsMu.Lock()
	if s.runsOnly != nil {
		s.runsOnly.retire()
		s.runsOnly = nil
	}
	s.runsMu.Unlock()
	s.blobs.reset()
	return nil
}

// refresh opens the lake and swaps in a new state when its manifest changed.
func (s *Server) refresh(ctx context.Context) error {
	s.load.Lock()
	defer s.load.Unlock()
	st, err := s.open(ctx)
	if err != nil {
		if msg := err.Error(); msg != s.lastErr {
			s.lastErr = msg
			s.logger.Warn().Err(err).Str("lake", s.settings.Dir).Msg("source: the lake is not readable")
		}
		if cur := s.peek(); cur == nil || cur.engine == nil {
			s.swap(&state{err: err, gone: make(chan struct{})})
		}
		return err
	}
	s.lastErr = ""
	if st != nil {
		s.swap(st)
		s.logger.Info().Int64("manifest_seq", st.seq).Int("repositories", len(st.repos)).Msg("source: serving a new manifest")
		if s.warming.Load() {
			go s.warm(st)
		}
	}
	return nil
}

// open returns the state of the lake's current manifest, or nil when it is the one the
// server holds.
func (s *Server) open(ctx context.Context) (*state, error) {
	held := ""
	if cur := s.peek(); cur != nil && cur.engine != nil {
		held = cur.at
	}
	ls, ms, at, err := lake.OpenChanged(ctx, s.settings, held)
	if err != nil || ls == nil {
		return nil, err
	}
	var seq int64
	var ids []string
	for _, m := range ms {
		seq += m.Seq
		ids = append(ids, m.LakeID)
	}
	closeLakes := func() {
		for _, l := range ls {
			_ = l.Close()
		}
	}
	ans := s.settings.Limits.Answers()
	st := &state{seq: seq, lakeID: strings.Join(ids, "+"), at: at, lakes: ls, repos: map[string]*query.Repo{}, gone: make(chan struct{}), retired: make(chan struct{}), indexed: make(chan struct{}), uses: make(chan struct{}), symbols: make(chan struct{}), headIdx: make(chan struct{}, 1), cache: newLRU(cacheEntries, ans.State), lapses: newLRU(lapseEntries, ans.Lapses), arrows: newLRU(arrowEntries, ans.Arrows), feeds: feedsOf(ms...), logins: loginsOf(ms...)}
	fail := func(err error) (*state, error) {
		if st.engine != nil {
			_ = st.engine.Close()
		}
		closeLakes()
		return nil, err
	}
	if st.catalog, err = crawl.LoadCatalog(ls...); err != nil {
		return fail(err)
	}
	st.last = map[string]lake.CrawlRunRow{}
	for i, l := range ls {
		runs, err := syncer.LastRuns(l)
		if err != nil {
			return fail(err)
		}
		for id, r := range runs {
			if st.catalog.Lake(id) == i {
				st.last[id] = r
			}
		}
	}
	if st.engine, err = openLocked(ctx, func() (*query.Engine, error) { return query.OpenLakes(ctx, ls) }); err != nil {
		return fail(err)
	}
	prev := s.peek()
	var last *query.Engine
	if prev != nil {
		last = prev.engine
	}
	if err := st.engine.LoadHistories(ctx, last); err != nil {
		if ctx.Err() != nil {
			return fail(err)
		}
		// It serves only what is kept, so this state answers without that.
		s.logger.Warn().Err(err).Int64("manifest_seq", st.seq).Msg("source: nothing kept is used for this state")
	}
	for _, row := range st.catalog.Repos() {
		if row.RemovedRun != nil {
			continue
		}
		st.live = append(st.live, row)
		if r, err := st.engine.Repo(row); err == nil {
			st.repos[row.RepoID] = r
		}
	}
	// A repository at the Version the last state read keeps its heads (#644).
	snaps := make([]string, 0, len(st.repos))
	for id, r := range st.repos {
		if prev != nil {
			r.KeepFrom(prev.repos[id])
		}
		snaps = append(snaps, id+":"+r.Version())
	}
	slices.Sort(snaps)
	st.snaps = strings.Join(snaps, " ")
	s.keepVersions(ctx, st, prev, ms)
	if prev != nil && prev.engine != nil { // a state without a lake has no caches
		st.cache, st.arrows = prev.cache, prev.arrows
	}
	for id, r := range st.repos {
		r.Coming = func() git.OID { return s.sync.Coming(id) }
	}
	s.holdHeads(ctx, st, prev)
	s.carryUses(ctx, st, prev)
	return st, nil
}

// parsedSources is what the parser reads.
func parsedSources() query.Sources {
	return query.Sources{Extensions: parse.Extensions(), Languages: parse.Languages()}
}

// holdLimit is the longest a repository answers from the head before its newest one. A file no run
// can read (its mirror is gone, or a run was told to leave files out) must not hold it for good.
const holdLimit = 5 * time.Minute

// holdHeads makes the repositories whose newest head is not parsed yet answer from the one before.
func (s *Server) holdHeads(ctx context.Context, st, prev *state) {
	if prev == nil || prev.engine == nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, carryLimit)
	defer cancel()
	for id, r := range st.repos {
		if err := r.HoldHead(ctx, prev.repos[id], parsedSources(), s.holdLimit); err != nil {
			s.logger.Debug().Err(err).Str("repository", id).Msg("source: the newest head answers at once")
		}
	}
}

// carryLimit is how long carryUses may hold a new state back.
const carryLimit = 2 * time.Second

// carryUses brings what prev knew of who uses which name up to date for st, where little changed
// (query.KeepUses), while prev still answers. Most new states move no head, and then it is a few
// milliseconds. Without it every question about a symbol read whole tables from the moment st was
// served until indexHeads was done with it, 8.5 s in the middle on a lake that got a new manifest
// every 51 s. What it does not finish, indexHeads builds.
func (s *Server) carryUses(ctx context.Context, st, prev *state) {
	if prev == nil || prev.engine == nil {
		return
	}
	start := time.Now()
	ctx, cancel := context.WithTimeout(ctx, carryLimit)
	defer cancel()
	repos := st.reposOf()
	err := st.engine.ResolveHeads(ctx, repos)
	left := len(repos)
	if err == nil {
		left, err = st.engine.CarryHeadUses(ctx, repos)
	}
	// A repository that answers from the head before its newest one has that head's index.
	for _, r := range repos {
		if h, ok := r.Held(); ok && err == nil {
			err = r.IndexNear(ctx, h.Commit)
		}
	}
	s.logger.Debug().Err(err).Dur("took", time.Since(start)).Int("left", left).Msg("source: head uses carried over")
}

// peek is the current state, nil before the first refresh.
func (s *Server) peek() *state {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cur
}

// feedsVersion names the advisory files in force, so an answer that reads them is
// cached per advisory sync as well as per commit.
func (s *Server) feedsVersion(string) string {
	if st := s.peek(); st != nil {
		return st.feeds
	}
	return ""
}

// swapHook, when set by a test, runs in swap before the new state is published.
var swapHook func()

// swap makes st current and retires the state it replaces once its calls are done.
func (s *Server) swap(st *state) {
	if st.engine != nil {
		// Repositories whose refs did not change keep the head_reach rows the state
		// being replaced filled: the warm-up walks only the rest.
		if old := s.peek(); old != nil {
			st.engine.InheritHeads(old.engine)
		}
	}
	// cold, the publish and warmHeads' "is this the serving state" check are one step under
	// s.mu: a warm-up of the state being replaced that ends between the two would close Warmed
	// while the new, cold state is published (#1424). swapHook is a test seam for that window.
	if swapHook != nil {
		swapHook()
	}
	// A one-shot command (ahto function call, query sql) opens the lake on its first call
	// and never Starts: it reads one repository and exits, so walking the heads of every
	// repository beside its query only slows it (a CPU profile of explain_symbol
	// section=definition, 2026-12-07, Study 0058). Only Start warms.
	warm := st.engine != nil && s.warming.Load()
	restarted := false
	s.mu.Lock()
	old := s.cur
	if warm {
		s.beginWarm(st)
		restarted = st.cold.Load() && old != nil && old.cold.Load()
	}
	s.cur = st
	s.mu.Unlock()
	if restarted {
		// No cap: a sync loop that keeps postponing readiness shows in this line (#1424).
		s.logger.Info().Int64("restarts", s.restarts.Add(1)).Int64("manifest_seq", st.seq).
			Msg("source: head load restarted by a new manifest")
	}
	if warm {
		go func() {
			// The warm-up is what fills the new engine's memory: it starts once the
			// engine it replaces is closed, so the two do not both count against
			// query_memory (#1089).
			if old != nil && old.retired != nil {
				select {
				case <-old.retired:
				case <-st.gone:
				}
			}
			s.warmHeads(st)
		}()
	}
	if st.engine == nil && s.warming.Load() {
		s.warmDone(nil) // no engine to warm: nothing left for Warmed to wait for
	}
	if old != nil {
		close(old.gone)
		go old.retire()
	}
	// A held cat-file process finds objects added after it started, but a new manifest
	// may follow a gc that repacked the mirror: start over.
	s.blobs.reset()
}

// warmHeads fills the new state's head_reach in the background (query.WarmHeads), and
// stops when the state is replaced.
func (s *Server) warmHeads(st *state) {
	defer st.users.Done()
	indexing := false
	defer func() {
		if !indexing {
			st.closeSymbols() // indexHeads, which closes it, does not run for this state
		}
	}()
	defer func() {
		st.cold.Store(false) // done, failed or replaced: no repository waits any longer
		// Under Start: the first heads loaded open `ahto serve`'s port. Only the state that is
		// serving may close warmed: a warm-up that was replaced by a second manifest (cold
		// itself) must not release the callers that wait for Warmed (queryservice.Serve,
		// serve --stdio, the bench) while the serving state is still reading its heads.
		// The check and the close are one step under s.mu, as swap's publish is (#1424).
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.warming.Load() && s.cur == st {
			s.warmDone(st)
		}
	}()
	ctx, cancel := st.untilGone()
	defer cancel()
	// The heads, the files of each head, commit graphs and default branch chains first: a
	// read with no repository needs them all (#644), and together they cost less than
	// head_reach.
	start := time.Now()
	loadStart := start // the summary's total runs from here; start is reused per phase below
	repos := st.reposOf()
	// One info line per repository and step, then one summary line (name and time only), so
	// a restart shows which step of which repository costs the most (#1427, #1422). Nothing
	// here changes the order or the work of the load.
	sums := map[string]time.Duration{}
	var sumMu sync.Mutex
	step := func(step, name string, took time.Duration) {
		sumMu.Lock()
		sums[step] += took
		sumMu.Unlock()
		s.logger.Info().Str("step", step).Str("repository", name).Dur("took", took).Msg("source: head load step")
	}
	st.engine.SetWarmObserver(step)
	defer func() {
		sumMu.Lock()
		defer sumMu.Unlock()
		s.logger.Info().Int("repositories", len(repos)).Dur("took", time.Since(loadStart)).
			Dur("resolve_heads", sums["resolve_heads"]).Dur("chain", sums["chain"]).
			Dur("head_reach", sums["head_reach"]).Dur("rust", sums["rust"]).
			Dur("rust_lock_wait", sums["rust_lock_wait"]).Dur("rust_count", sums["rust_count"]).Dur("rust_derive", sums["rust_derive"]).
			Msg("source: head load steps")
	}()
	err := st.engine.ResolveHeads(ctx, repos)
	step("resolve_heads", "", time.Since(start))
	if s.recordWarm(ctx, "warm_heads", "", err) {
		s.logger.Warn().Err(err).Msg("source: heads warm-up")
	}
	if query.WarmEach(ctx, repos, func(r *query.Repo) error {
		t0 := time.Now()
		defer func() { step("chain", r.Row.DisplayName, time.Since(t0)) }()
		if err := r.WarmChain(ctx); s.recordWarm(ctx, "warm_chain", r.Row.DisplayName, err) {
			s.logger.Warn().Err(err).Str("repo", r.Row.RepoID).Msg("source: chain warm-up")
		}
		if _, dup := st.loaded.LoadOrStore(r.Row.RepoID, struct{}{}); !dup {
			st.headsLoaded.Add(1)
		}
		return nil
	}) != nil {
		return // ctx ended
	}
	// The head files are built once the rest of the warm-up is done, off the path the
	// warm-up wait measures: a read never waits for them (it takes ResolveHeads and the
	// batched walk until they are there), and building them inside the warm-up cost 189 ms
	// more than before #652 (2026-12-03).
	defer func() {
		if ctx.Err() == nil {
			st.users.Add(1)
			indexing = true
			go s.indexHeads(st, repos)
		}
	}()
	s.logger.Debug().Dur("took", time.Since(start)).Msg("source: chain warm-up")
	start = time.Now()
	// A repository whose walk fails leaves only its own rows to the first query; the
	// others and the Rust rows are still warmed.
	if err := st.engine.WarmHeads(ctx); s.recordWarm(ctx, "warm_head_reach", "", err) {
		s.logger.Warn().Err(err).Msg("source: head_reach warm-up")
	}
	if ctx.Err() != nil {
		return
	}
	s.logger.Debug().Dur("took", time.Since(start)).Msg("source: head_reach warm-up")
	// The Rust rows of each head tree last, so head_reach is not delayed: a query that comes
	// first derives the same rows itself and this finds them (query.WarmRust).
	start = time.Now()
	// Once every repository has had its chance to write its kept Rust rows, the files of a
	// repository the lake no longer holds go (#1430).
	defer func() {
		if ctx.Err() == nil {
			ids := make([]string, 0, len(repos))
			for _, r := range repos {
				ids = append(ids, r.Row.RepoID)
			}
			if n := st.engine.PruneKept(ids); n > 0 {
				s.logger.Info().Int("files", n).Msg("source: removed kept head files of removed repositories")
			}
		}
	}()
	if err := st.engine.WarmRust(ctx, repos); s.recordWarm(ctx, "warm_rust", "", err) {
		s.logger.Warn().Err(err).Msg("source: rust warm-up")
		return
	}
	s.logger.Debug().Dur("took", time.Since(start)).Msg("source: rust warm-up")
}

// indexHeads builds the head file index of the state's repositories (query.IndexHeads) and
// stops when the state is replaced. It holds a user of the state, as warmHeads does.
func (s *Server) indexHeads(st *state, repos []*query.Repo) {
	defer st.users.Done()
	defer st.closeIndexed()
	defer st.closeUses()
	defer st.closeSymbols()
	ctx, cancel := st.untilGone()
	defer cancel()
	start := time.Now()
	if err := s.buildHeadIndex(ctx, st, repos); s.recordWarm(ctx, "warm_head_files", "", err) {
		s.logger.Warn().Err(err).Msg("source: head files warm-up")
	}
	s.logger.Debug().Dur("took", time.Since(start)).Msg("source: head files built")
	// The head files are ready: a read waiting on them goes on now, not after the author
	// warm-up, which may wait a long while for the heavy slot. The uses index (which head
	// blobs call or refer to a name) is built after them, off that wait, since it only
	// narrows explain_symbol and impact and a read without it scans as before.
	st.closeIndexed()
	s.logger.Debug().Dur("took", time.Since(start)).Msg("source: head files warm-up")
	// The uses index before the author warm-ups: it takes seconds, and until it is there
	// explain_symbol, impact and relevant_tests read every head file. Behind the authors it
	// waited for every repository's walk, each in the heavy slot (ADR 0061).
	if st.engine != nil && st.headIdxDone.Load() {
		// It joins the heavy slot too: it holds a join over every repository's symbols, calls
		// and references (#1174).
		queued := time.Now()
		_ = s.withHeavy(ctx, func() error {
			start := time.Now()
			s.logger.Debug().Dur("waited", start.Sub(queued)).Msg("source: uses slot")
			if err := st.engine.IndexHeadUses(ctx, repos); s.recordWarm(ctx, "warm_head_uses", "", err) {
				s.logger.Warn().Err(err).Msg("source: head uses warm-up")
			}
			s.logger.Debug().Dur("took", time.Since(start)).Msg("source: head uses warm-up")
			return nil
		})
	}
	st.closeUses()
	// The fix commits of each head, which the security rows of explain_symbol look up.
	for _, r := range repos {
		if err := s.withHeavy(ctx, func() error { return keepFixes(ctx, r) }); err != nil && ctx.Err() == nil {
			s.logger.Debug().Err(err).Str("repo", r.Row.RepoID).Msg("source: fix commits not kept")
		}
	}
	st.closeSymbols()
	for _, r := range repos {
		if err := s.withHeavy(ctx, func() error { return keepHead(ctx, r) }); err != nil && ctx.Err() == nil {
			s.logger.Debug().Err(err).Str("repo", r.Row.RepoID).Msg("source: tables of the head not kept")
		}
	}
	// At most one warm-up per core runs at once, not one per repository (#1090), and each
	// holds the heavy slot: a walk of a large history beside the security warm and the index
	// loop took the public demo past its memory limit (#1174).
	s.warmAuthors(ctx, repos, authorWarmers(), s.heavily((*query.Repo).WarmAuthors))
	s.logger.Debug().Dur("took", time.Since(start)).Msg("source: author warm-up")
}

// buildHeadIndex resolves the heads and builds the head file index of repos (query.IndexHeads)
// once for the state: the background step and a read that comes before it share the one
// build, and a read waits for a build in flight rather than walk the tree itself, as it found
// the index ready right after ResolveHeads before the build moved off the warm-up wait
// (#654, #655). It returns when ctx ends too.
func (s *Server) buildHeadIndex(ctx context.Context, st *state, repos []*query.Repo) error {
	if st.headIdxDone.Load() || st.engine == nil || st.headIdx == nil {
		return nil
	}
	select {
	case st.headIdx <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	defer func() { <-st.headIdx }()
	if st.headIdxDone.Load() {
		return nil
	}
	if err := st.engine.ResolveHeads(ctx, repos); err != nil {
		return err
	}
	if err := st.engine.IndexHeads(ctx, repos); err != nil {
		return err
	}
	st.headIdxDone.Store(true)
	return nil
}

// reposOf is the repositories of the state, in no order.
func (st *state) reposOf() []*query.Repo {
	repos := make([]*query.Repo, 0, len(st.repos))
	for _, r := range st.repos {
		repos = append(repos, r)
	}
	return repos
}

// liveRepos is the repositories with a snapshot that a read of every repository may use, by
// name, and whether some are still cold: while the first heads of a start load, only the
// repositories whose head is in are returned, and cold is true. A caller that answers for
// every repository (a search, a holder lookup) answers stillReading while cold rather than
// give a complete-looking answer from some, and never keeps a result computed then; the
// board lists the others without reading them. cold is false once the heads are loaded,
// and then every repository with a snapshot is returned.
func (st *state) liveRepos() (repos []*query.Repo, cold bool) {
	isCold := st.cold.Load()
	for _, row := range st.live {
		r, ok := st.repos[row.RepoID]
		if !ok {
			continue
		}
		if isCold {
			if _, ok := st.loaded.Load(row.RepoID); !ok {
				cold = true
				continue
			}
		}
		repos = append(repos, r)
	}
	return repos, cold
}

// untilGone returns a context that ends when the state is replaced or cancel is called.
func (st *state) untilGone() (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		select {
		case <-st.gone:
			cancel()
		case <-ctx.Done():
		}
	}()
	return ctx, cancel
}

// closeIndexed marks the background build of the head files as over (done, cut short or
// never started), so a waiter on indexed never hangs.
func (st *state) closeIndexed() {
	if st.indexed != nil {
		st.indexedOnce.Do(func() { close(st.indexed) })
	}
}

// closeUses marks the background build of who uses which name as over, done or not.
func (st *state) closeUses() {
	if st.uses != nil {
		st.usesOnce.Do(func() { close(st.uses) })
	}
}

// closeSymbols marks what the questions about a symbol read as over, done or not.
func (st *state) closeSymbols() {
	if st.symbols != nil {
		st.symbolsOnce.Do(func() { close(st.symbols) })
	}
}

// usesFirst is how long after the heads are ready (Warmed) the security work waits for the uses index, which can only
// be built then. A lake of 11 repositories had the index 12 s after a start, 3 s of them behind the security work
// (2026-12-30).
const usesFirst = 15 * time.Second

// waitSymbols waits until the questions about a symbol have what they read. It is false when st was replaced or
// the server ends first. A state that took the uses index over from the one before does not wait: its
// questions are quick already. Nor does any state wait once usesFirst is over: manifests that come faster than
// the index is built, or a long call on the state before, would keep the security work away for good. A server that
// found no lake at its start counts from then, so its first lake mostly does not wait.
func (s *Server) waitSymbols(st *state) bool {
	select {
	case <-s.warmed:
	default:
		return true // the heads were never ready
	}
	left := s.usesFirst - time.Since(s.warmedAt)
	if left <= 0 || !slices.ContainsFunc(st.reposOf(), func(r *query.Repo) bool { return !r.UsesReady() }) {
		return true
	}
	start := time.Now()
	limit := time.NewTimer(left)
	defer limit.Stop()
	select {
	case <-limit.C:
		s.logger.Debug().Int64("manifest_seq", st.seq).Dur("waited", time.Since(start)).Msg("source: security before the head uses")
		return true
	case <-st.symbols:
		s.logger.Debug().Int64("manifest_seq", st.seq).Dur("waited", time.Since(start)).Msg("source: security after the head uses")
		return true
	case <-st.gone:
	case <-s.ctx.Done():
	}
	return false
}

// usesWait is the longest a question that lacked memory waits for the index of who uses which name.
const usesWait = 10 * time.Second

// waitUses is for a question about r that lacked memory: before the index of who uses which name is
// there it reads whole tables. It says whether to ask again, after the build has ended; else err is
// what to answer, stillReading when the build goes on after limit or a newer state took its place.
func (s *Server) waitUses(ctx context.Context, st *state, r *query.Repo, limit time.Duration, lack error) (again bool, err error) {
	if !s.warming.Load() || st.uses == nil || r.UsesReady() {
		return false, lack
	}
	t := time.NewTimer(limit)
	defer t.Stop()
	select {
	case <-st.uses:
		if r.UsesReady() {
			return true, nil
		}
		return false, lack // the build failed: a wait changes nothing
	case <-st.gone:
	case <-t.C:
	case <-ctx.Done():
		return false, ctx.Err()
	}
	return false, stillReading("who uses which name in " + r.Row.DisplayName)
}

// retire waits for the calls on the state, then closes its engine and lake.
func (st *state) retire() {
	if st.retired != nil {
		defer close(st.retired)
	}
	st.users.Wait()
	st.closeIndexed()
	if st.engine != nil {
		_ = st.engine.Close()
	}
	for _, l := range st.lakes {
		_ = l.Close()
	}
}

// hold takes a user on st while st is still the current state, so swap cannot retire it
// until the user is done; false once a newer manifest replaced it.
func (s *Server) hold(st *state) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.cur != st {
		return false
	}
	st.users.Add(1)
	return true
}

// acquire returns the current state for one call; release gives it back. It fails with
// Unavailable while there is no lake to read.
func (s *Server) acquire(ctx context.Context) (*state, func(), error) {
	get := func() *state {
		s.mu.RLock()
		defer s.mu.RUnlock()
		if s.cur != nil {
			s.cur.users.Add(1)
		}
		return s.cur
	}
	st := get()
	if st == nil {
		_ = s.refresh(ctx)
		if st = get(); st == nil {
			return nil, nil, status.Error(codes.Unavailable, "the lake is not open")
		}
	}
	if st.engine == nil {
		st.users.Done()
		msg := "the lake is not readable"
		if st.err != nil {
			msg = st.err.Error()
		}
		return nil, nil, status.Error(codes.Unavailable, msg)
	}
	return st, st.users.Done, nil
}

// Engine is the SQL engine of the manifest the server holds, for a caller outside the
// package that runs SQL in Workers (the query service); release gives it back. It is the
// engine every call of this server reads, so one program keeps one lake position. It fails
// with Unavailable while there is no lake to read.
func (s *Server) Engine(ctx context.Context) (*query.Engine, func(), error) {
	st, release, err := s.acquire(ctx)
	if err != nil {
		return nil, nil, err
	}
	return st.engine, release, nil
}

// Workers is the pool that runs this server's queries in worker processes.
func (s *Server) Workers() *Workers { return s.workers }

// LastError is why the lake is not readable, "" when it is.
func (s *Server) LastError() string {
	s.load.Lock()
	defer s.load.Unlock()
	return s.lastErr
}

// ResolveRepo is the id and identity key of the one repository that is not removed which name
// names, found the way every call of this service finds its repo field (Catalog.Find); false
// when no repository, or more than one, has it, or the lake is not open. The gateway's
// authorization matches a scoped role's glob on this key.
func (s *Server) ResolveRepo(name string) (id, key string, ok bool) {
	if name == "" {
		return "", "", false
	}
	st, done, err := s.acquire(context.Background())
	if err != nil {
		return "", "", false
	}
	defer done()
	row, err := st.catalog.Find(name)
	if err != nil || row.RemovedRun != nil {
		return "", "", false
	}
	return row.RepoID, row.IdentityKey, true
}

// AnyRepoKey says whether a repository that name may mean has an identity key that match accepts:
// removed ones, before and after a gc, and several of one name included. An empty name means every
// repository whose rows the lake still holds.
func (s *Server) AnyRepoKey(name string, match func(key string) bool) bool {
	st, done, err := s.acquire(context.Background())
	if err != nil {
		return true // closed: the lake cannot be read, so it may hold one
	}
	defer done()
	return st.catalog.AnyKey(name, match)
}

// repo is the repository a request names, or the only one when name is empty.
func (st *state) repo(name string) (*query.Repo, error) {
	row, err := st.catalog.Select(name, "repo")
	if err != nil {
		return nil, repoStatus(err, name)
	}
	r, ok := st.repos[row.RepoID]
	if !ok {
		if row.RemovedRun != nil {
			return nil, removedStatus(row, name)
		}
		return nil, notFoundStatus(query.RepositoryNotFound, fmt.Sprintf("repository %s has no snapshot yet; crawl it first", row.DisplayName), map[string]string{"repo": name})
	}
	if err := st.warmOf(row.RepoID, row.DisplayName); err != nil {
		return nil, err
	}
	return r, nil
}

// warmOf is stillReading while the state is cold and the head of repository id is not in.
func (st *state) warmOf(id, name string) error {
	if st.cold.Load() {
		if _, ok := st.loaded.Load(id); !ok {
			return stillReading("the head of " + name)
		}
	}
	return nil
}

// repoAt is repo, except that a request that names no repository but a commit id while
// the lake has several reads the one repository holding that commit: an agent that read
// the id from one answer often leaves the repository out of the next call. A commit of
// none or of several repositories keeps repo's error.
func (st *state) repoAt(ctx context.Context, name, commit string) (*query.Repo, error) {
	r, err := st.repo(name)
	if err == nil || name != "" || commit == "" || commit == "HEAD" {
		return r, err
	}
	ids, herr := st.engine.HoldersOf(ctx, commit)
	if herr != nil || len(ids) == 0 {
		return nil, err
	}
	if len(ids) > 1 {
		return nil, ambiguousStatus(fmt.Sprintf("commit %s is in more than one repository; name one with repo", commit), map[string]string{"rev": commit}, ids)
	}
	if h, ok := st.repos[ids[0]]; ok {
		if err := st.warmOf(ids[0], h.Row.DisplayName); err != nil {
			return nil, err
		}
		return h, nil
	}
	return nil, err
}

// CommitHolders is the ids of all repositories with each of the commits, sorted, by the commit as it
// was asked for (12 hex digits or more of it). One that no repository has has no ids. An answer is
// kept as holdersOfPath's is, and what is not kept is asked in one query.
func (s *Server) CommitHolders(ctx context.Context, commits []string) (map[string][]string, error) {
	st, release, err := s.acquire(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	key := func(c string) string { return "commit\x00" + st.snaps + "\x00" + c }
	out := make(map[string][]string, len(commits))
	var ask []string
	for _, c := range commits {
		if ids, ok := s.kept.get(key(c)); ok {
			out[c] = ids.([]string)
		} else {
			ask = append(ask, c)
		}
	}
	if len(ask) == 0 {
		return out, nil
	}
	held, err := st.engine.HoldersOfCommits(ctx, ask)
	if err != nil {
		return nil, err
	}
	for _, c := range ask {
		out[c] = held[c]
		s.kept.add(key(c), held[c])
	}
	return out, nil
}

// holdersOfPath is the ids of the repositories whose default branch head has path, sorted.
// The answer is kept in s.kept by every repository's Version (st.snaps): a write to the
// lake that moves a head asks again, a manifest that moves none does not.
func (s *Server) holdersOfPath(ctx context.Context, st *state, path string) ([]string, error) {
	key := "holders\x00" + st.snaps + "\x00" + path
	if ids, ok := s.kept.get(key); ok {
		return ids.([]string), nil
	}
	repos, cold := st.liveRepos()
	if cold {
		return nil, stillReading("the repositories") // not read, not kept
	}
	if err := s.buildHeadIndex(ctx, st, repos); err != nil && ctx.Err() != nil {
		return nil, err
	}
	ids, err := st.engine.HoldersOfPath(ctx, repos, path)
	if err == nil {
		s.kept.add(key, ids)
	}
	return ids, err
}

// holdersOfName is the ids of the repositories whose default branch head defines the
// symbol name, sorted: of container when it is set (a Type, or the pkg of pkg.Func, which
// also names a plain function in a directory named pkg when inDir), any container when not.
// It reads the lake-wide symbol search, so it is as fast as source_search, and it is kept
// as holdersOfPath is, for the repositories' snapshots, unless a repository could not be read. Then the
// caller is told to ask again, with the name of the one repository found, if it is one: nobody is given it as the
// only one. Several found are named as always.
func (s *Server) holdersOfName(ctx context.Context, st *state, name, container string, inDir bool) ([]string, error) {
	key := "names\x00" + st.snaps + "\x00" + container + "\x00" + strconv.FormatBool(inDir) + "\x00" + name
	if ids, ok := s.kept.get(key); ok {
		return ids.([]string), nil
	}
	repos, cold := st.liveRepos()
	if cold {
		return nil, stillReading("the repositories") // not read, not kept
	}
	tm := &searchTimings{Kind: map[sourcev1.SearchKind]time.Duration{}}
	// The search matches container.name, so a container is searched with it: the plain
	// name of a method (Close) has more definitions in a repository than the limit keeps.
	// A pkg.Func also reads the plain name, for a function in a directory named pkg.
	var words [][]string
	if container != "" {
		words = append(words, query.Words(container+"."+name))
	}
	if container == "" || inDir {
		words = append(words, query.Words(name))
	}
	var ps []part
	for _, w := range words {
		got, err := s.searchParts(ctx, st, repos, "", w, "",
			[]sourcev1.SearchKind{sourcev1.SearchKind_SEARCH_KIND_SYMBOL}, 50, grepBudget, nil, tm)
		if err != nil {
			return nil, err
		}
		ps = append(ps, got...)
	}
	var ids []string
	short := false // a repository could not be read, so it may define the name too
	for _, p := range ps {
		short = short || p.short
		for _, f := range p.hits {
			h := f.hit.GetSymbol()
			if h == nil || h.GetName() != name {
				continue
			}
			c := strings.TrimLeft(h.GetContainer(), "*")
			dir := path.Dir(h.GetPath())
			if container == "" || c == container ||
				(inDir && c == "" && (dir == container || strings.HasSuffix(dir, "/"+container))) {
				ids = append(ids, repos[p.repo].Row.RepoID)
			}
		}
	}
	slices.Sort(ids)
	ids = slices.Compact(ids)
	switch {
	case !short:
		s.kept.add(key, ids)
	case len(ids) == 0:
		return nil, askAgain("not every repository could be read, and none of the others defines this name; ask again, or name the repository")
	case len(ids) == 1: // it may be the wrong one: the repository not read can define the name too
		return nil, askAgain("not every repository could be read; of the others only " + st.repos[ids[0]].Row.DisplayName + " defines this name: name it as the repository to read it there, or ask again")
	}
	return ids, nil
}

// StatusOf is err as a gRPC status: what is not in the lake is NotFound, a bad
// argument InvalidArgument, anything else Internal with the error's text. It is the one
// status every call of the gateway answers with; src/queryservice answers with the same
// codes (PublicStatusOf).
func StatusOf(err error) error {
	st := statusOf(err)
	if errors.Is(st, errLackMemory) && !isStatus(err) {
		log.Warn().Err(err).Msg("source: the engine had no memory left")
	}
	return st
}

// errLackMemory is the engine's lack of memory for a caller: its own words name limits and settings no caller can
// change, so they go to the log. It stays Internal, as a write may have taken effect before the read that failed;
// ResourceExhausted would say that nothing was changed (RFC 0049, A2). A call that only reads answers errQueryMemory.
var errLackMemory = status.Error(codes.Internal, "the gateway ran out of memory before it could answer")

// statusOf is StatusOf for a caller that logs the cause itself.
func statusOf(err error) error {
	if err == nil {
		return nil
	}
	if _, ok := status.FromError(err); ok {
		return err
	}
	var pe query.PathError
	var qa query.AmbiguousError
	var ca crawl.AmbiguousError
	switch {
	case errors.As(err, &pe):
		return notFoundStatus(query.PathNotFound, err.Error(), map[string]string{"path": pe.Path, "commit": string(pe.Commit)})
	case errors.As(err, &qa):
		return ambiguousStatus(err.Error(), map[string]string{"rev": qa.Name, "repo": qa.Repo}, qa.Candidates)
	case errors.As(err, &ca):
		return ambiguousStatus(err.Error(), map[string]string{"repo": ca.Name}, ca.Candidates)
	case errors.Is(err, query.ErrNotInLake):
		return status.Error(codes.NotFound, err.Error())
	case errors.Is(err, query.ErrInvalid):
		return status.Error(codes.InvalidArgument, err.Error())
	case errors.Is(err, query.ErrDenied):
		return status.Error(codes.PermissionDenied, err.Error())
	case errors.Is(err, duckdb.ErrArrowNotBuilt):
		return status.Error(codes.Unimplemented, err.Error())
	case errors.Is(err, syncer.ErrInvalid):
		return status.Error(codes.InvalidArgument, err.Error())
	case errors.Is(err, syncer.ErrNotFound):
		return status.Error(codes.NotFound, err.Error())
	case errors.Is(err, syncer.ErrLocalRefused):
		return reasonStatus(codes.PermissionDenied, protocol.ReasonFolderOnRemote, err.Error(), nil)
	case errors.Is(err, syncer.ErrQueueFull):
		return status.Error(codes.ResourceExhausted, err.Error())
	case errors.Is(err, syncer.ErrBusy):
		return status.Error(codes.Unavailable, err.Error())
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return status.FromContextError(err).Err()
	case lacksMemory(err):
		return errLackMemory
	}
	return status.Error(codes.Internal, err.Error())
}

// notFoundStatus is a NotFound status that says which part was not found: its details hold
// an ErrorInfo whose reason is query.PathNotFound or query.RepositoryNotFound and whose
// metadata names the path or repository asked for. The gateway sends it as details[0] of the
// error body, so a program tests the reason, not the message.
func notFoundStatus(reason, msg string, md map[string]string) error {
	return reasonStatus(codes.NotFound, reason, msg, md)
}

// reasonStatus is a status of code with an ErrorInfo detail: the reason and the metadata a
// program tests instead of the message.
func reasonStatus(code codes.Code, reason, msg string, md map[string]string) error {
	return protocol.ReasonStatus(code, reason, msg, md)
}

// ambiguousStatus is the InvalidArgument answer for a name that matches more than one
// repository or revision: reason query.Ambiguous, the metadata naming what was asked for
// and the candidates (comma separated, in order) so the caller can pick one.
func ambiguousStatus(msg string, md map[string]string, candidates []string) error {
	m := map[string]string{"candidates": strings.Join(candidates, ",")}
	for k, v := range md {
		m[k] = v
	}
	return reasonStatus(codes.InvalidArgument, query.Ambiguous, msg, m)
}

// repoStatus is the status of a failed repository lookup by name: an ambiguous name is an
// invalid argument with its candidates, anything else is not_found (repository_not_found),
// with the ids of the repositories its text names when it names any.
func repoStatus(err error, name string) error {
	var ue crawl.UnnamedError
	if errors.As(err, &ue) && len(ue.Candidates) > 0 {
		return notFoundStatus(query.RepositoryNotFound, err.Error(), map[string]string{"repo": name, "candidates": strings.Join(ue.Candidates, ",")})
	}
	var ae crawl.AmbiguousError
	if errors.As(err, &ae) {
		return ambiguousStatus(err.Error(), map[string]string{"repo": name}, ae.Candidates)
	}
	return notFoundStatus(query.RepositoryNotFound, err.Error(), map[string]string{"repo": name})
}

// removedStatus is the not_found answer for a repository the lake no longer holds.
func removedStatus(row lake.RepositoryRow, name string) error {
	return notFoundStatus(query.RepositoryNotFound, fmt.Sprintf("repository %s was removed from the lake", row.DisplayName), map[string]string{"repo": name})
}

// commitArg is the commit an rpc names, as Resolve takes a rev (query.Repo.At): a full
// commit id as it is, else a branch or tag of the last snapshot, a prefix of one commit of
// r as git takes a short id, or empty and HEAD for the default branch head. Only an answer
// for a full id is cached as immutable over HTTP (fixedCommit).
func commitArg(ctx context.Context, r *query.Repo, commit string) (git.OID, error) {
	if o, _, err := git.ParseOID(commit); err == nil {
		return o, nil
	}
	o, err := r.At(ctx, commit, "commit")
	if err != nil {
		return "", StatusOf(err)
	}
	return o, nil
}

// PublicStatusOf is StatusOf for a service that answers to clients it does not trust with
// the engine's text: a status that is Internal, which is every unexpected engine or lake
// error and can name a lake path, gets a fixed message. The other codes keep their text,
// which is the engine's own account of a refused query. The caller logs the cause.
func PublicStatusOf(err error) error {
	st := statusOf(err)
	if status.Code(st) == codes.Internal {
		return status.Error(codes.Internal, "the query failed inside the service")
	}
	return st
}

// authorWarmers is how many repositories warm their authors at once: one per CPU, at most
// four, so a host with many repositories does not start them all together (#1090).
func authorWarmers() int { return max(1, min(runtime.GOMAXPROCS(0), 4)) }

// warmAuthors runs warm on every repository, at most limit at a time (errgroup.SetLimit, as
// depwatch does), and logs a failure that is not the state going away.
func (s *Server) warmAuthors(ctx context.Context, repos []*query.Repo, limit int, warm func(*query.Repo, context.Context) error) {
	var g errgroup.Group
	g.SetLimit(limit)
	for _, r := range repos {
		g.Go(func() error {
			if err := warm(r, ctx); s.recordWarm(ctx, "warm_authors", r.Row.DisplayName, err) {
				s.logger.Warn().Err(err).Str("repo", r.Row.RepoID).Msg("source: authors warm-up")
			}
			return nil
		})
	}
	_ = g.Wait()
}

// heavily runs warm holding the heavy slot (withHeavy), so it never runs beside a security
// warm or an index build, and returns the error of waiting for the slot when ctx ends first.
func (s *Server) heavily(warm func(*query.Repo, context.Context) error) func(*query.Repo, context.Context) error {
	return func(r *query.Repo, ctx context.Context) error {
		return s.withHeavy(ctx, func() error { return warm(r, ctx) })
	}
}

// openLocked opens an engine with open and locks it down (Engine.LockDown), closing it when
// the lock fails; every engine a call reads is opened this way.
func openLocked(ctx context.Context, open func() (*query.Engine, error)) (*query.Engine, error) {
	e, err := open()
	if err != nil {
		return nil, err
	}
	if err := e.LockDown(ctx); err != nil {
		_ = e.Close()
		return nil, err
	}
	return e, nil
}

// now is the current time, from clock when a test set one.
func (s *Server) now() time.Time {
	if s.clock != nil {
		return s.clock()
	}
	return time.Now()
}
