package parse

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"iter"
	"maps"
	"math"
	"math/big"
	"runtime"
	rtdebug "runtime/debug"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/rs/zerolog/log"
	"golang.org/x/sync/semaphore"

	"github.com/inorbithr/ahto/src/adapters/duckdb"
	"github.com/inorbithr/ahto/src/git"
	"github.com/inorbithr/ahto/src/internal/diskfree"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/query"
)

// RunOptions says what one parse run does.
type RunOptions struct {
	// Repos limits the run to the blobs of these repositories; empty means every
	// repository of the lake.
	Repos []string
	// Slice is how many blobs one lake run parses and publishes before the next starts: a
	// long run commits as it goes, so an interrupted one resumes with the blobs that were
	// published already parsed, and Between has a place to give the write lock back. 0
	// means DefaultSlice.
	Slice int
	// Between, when set, is called after each published slice while blobs remain. It may
	// close l, wait a moment, and open the lake again (ahto parse does, so a writer that
	// polls for the lock gets it in the gap and the run waits its turn); it returns the
	// lake the next slice writes to. An error ends the run; the slices published stay.
	// It may return ErrYield to stop after the slice.
	Between func(ctx context.Context) (*lake.Lake, error)
	// Free reports the bytes free on the disk that holds dir; nil asks the system
	// (diskfree.Free). A test hands in a fake.
	Free func(dir string) (free uint64, ok bool)
	// History reports what the lake's published parse runs wrote, for the free-space
	// estimate; nil measures the lake. A test hands in a fake.
	History func(ctx context.Context) (History, error)
	// NoSyntaxNodes leaves syntax_nodes out for this run, whatever lake.parse.syntax_nodes
	// says. The blobs still count as parsed: a later run does not add their nodes.
	NoSyntaxNodes bool
	// Workers is how many blobs are parsed at once. Default: lake.parse.workers, else
	// GOMAXPROCS or fewer when the memory settings hold fewer (Settings.ParseWorkers).
	Workers int
	// Rebuild parses every Go blob again, whatever version parsed it (ahto parse
	// --rebuild): after a crash, on a lake that looks wrong, or to write the tables anew.
	Rebuild bool
	// Progress, when set, is told how many of the run's blobs went to the parsers so far, of
	// them all (the tip pass and the history pass together), at most every 100 ms and once at
	// the end of each pass. It is called from one goroutine.
	Progress func(done, total int64)
}

// ErrYield is what a Between returns to end the run cleanly after a published slice: the
// blobs left are not parsed, and the next Run over the same lake picks them up from the
// seen index. Run returns it with the stats so far.
var ErrYield = errors.New("parse: yielded after a slice; the next run continues")

// DefaultSlice is the blobs one lake run parses before it publishes, when RunOptions.Slice
// is 0: some two minutes of work at the 265 blobs a second the demo server parsed on
// 2026-11-29, and a manifest a slice.
const DefaultSlice = 50_000

// Stats is what a parse run did.
type Stats struct {
	Blobs        int64            `json:"blobs"`         // blobs looked at
	Parsed       int64            `json:"parsed"`        // parsed, ok or with syntax errors
	SyntaxErrors int64            `json:"syntax_errors"` // parsed with syntax errors
	Skipped      int64            `json:"skipped"`       // too big or generated
	Reparsed     int64            `json:"reparsed"`      // parsed before; the old rows were dropped
	Bytes        int64            `json:"bytes"`         // bytes parsed
	Rows         map[string]int64 `json:"rows"`          // rows written, by table
	Duration     time.Duration    `json:"duration_ns"`
	SyntaxNodes  bool             `json:"syntax_nodes"` // whether syntax_nodes was written
}

// candidatesQuery is the blobs of the lake in a language this build parses: a blob any
// file version names as one of Languages() (by its extension when go-enry gave it no
// language, as for FunC), with mode a regular file, and a blob a
// tree_files row names with a path of one of Extensions() that no file
// version has: a shallow crawl (--depth) writes no file_versions, so its snapshot is
// read from the trees of the crawled refs. A blob is generated when every path that holds
// it is (a tree_files blob has no scan, so never): golang/go vendors golang.org/x/net's
// httpcommon/request.go under src/vendor and holds the same blob at
// src/net/http/internal/httpcommon, where it is the package's own code. version is the
// highest extraction version parse_status holds for the blob (the " v<n>" that ends
// parse_status.parser, 0 when it has none), NULL when it has no row. skipped_generated is
// true when its row says it was skipped as generated: a path added later that is not
// generated makes it stale. tip is true for a blob at a ref tip or a
// head a crawl selected (any tree_files row names it).
//
// repos, when not empty, limits the blobs to those of these repositories: a blob a change
// of one of their commits adds, or one a tree_files row of the root tree of one of their
// commits names. A sync of one repository parses its own blobs, not the backlog of the
// lake (2026-12-07: 4.4 million files for a repository of 2,000).
//
// bucket limits every table the query reads to one range of blob ids, so candidates can
// read the lake a range at a time. Unless rebuild is set only the blobs that may need
// parsing are returned: those with no parse_status row, a row older than the extraction
// version of their language, or one skipped as generated while a path is not (CTE n, read
// a row at a time, so a superset of the exact test in HAVING). With rebuild every blob of
// the range is returned.
func candidatesQuery(bucket query.BlobRange, repos []string, rebuild bool) string {
	var langs []string
	for _, l := range Languages() {
		langs = append(langs, duckdb.QuoteText(l))
	}
	// ext is the extension of a path; byExt the language of an extension (CASE on e).
	const ext = `lower(regexp_extract(path, '\.[^./]+$'))`
	var exts []string
	byExt := func(e string) string {
		s := "CASE"
		for _, x := range Extensions() {
			s += " WHEN " + e + " = " + duckdb.QuoteText(x) + " THEN " + duckdb.QuoteText(extensions[x])
		}
		return s + " END"
	}
	for _, x := range Extensions() {
		exts = append(exts, duckdb.QuoteText(x))
	}
	// need is the extraction version that parses a language today (versionOf in SQL).
	need := func(col string) string {
		s := "CASE " + col
		for _, l := range Languages() {
			s += " WHEN " + duckdb.QuoteText(l) + " THEN " + strconv.Itoa(versionOf(l))
		}
		return s + " ELSE " + strconv.Itoa(TreeSitterVersion) + " END"
	}
	in := bucket.SQL
	// Only the blobs that may need parsing leave the query: n names the blobs with no
	// parse_status row, or one older than need(), or skipped as generated while a path
	// is not. It reads each row alone, so it is a superset of the exact test in HAVING
	// (the group's language is one of its rows' languages). Without it the query would
	// group and sort every blob of the lake, which ran a 2.5 GB limit out on a lake of
	// eight repositories (2026-12-07). A rebuild parses every blob and skips n.
	semi, having, tipOf := "", "", "(SELECT DISTINCT oid FROM tree_files WHERE "+in("oid")+")"
	if !rebuild {
		semi = " AND v.blob_oid IN (SELECT blob_oid FROM n)"
		having = ` HAVING any_value(p.version) IS NULL OR any_value(p.version) < (` + need("min(v.language)") + `)
  OR (bool_or(p.skipped_generated) AND NOT bool_and(v.is_generated))`
		tipOf = "(SELECT DISTINCT oid FROM tree_files WHERE " + in("oid") + " AND oid IN (SELECT blob_oid FROM n))"
	}
	nCTE := ""
	if !rebuild {
		nCTE = `,
n AS (
  SELECT DISTINCT f.blob_oid FROM f LEFT JOIN p ON p.blob_oid = f.blob_oid
  WHERE p.blob_oid IS NULL OR p.version < (` + need("f.language") + `)
    OR (p.skipped_generated AND NOT f.is_generated))`
	}
	// own names the blobs of repos; the CTEs read only those, so a lake-wide backlog costs
	// a run over one repository nothing.
	ownCTE, ownP, ownV, ownT, ownB := "", "", "", "", ""
	if len(repos) > 0 {
		var ids []string
		for _, r := range repos {
			ids = append(ids, duckdb.QuoteText(r))
		}
		rc := "(SELECT commit_oid FROM repo_commits WHERE repo_id IN (" + strings.Join(ids, ", ") + "))"
		ownCTE = `own AS (
  SELECT DISTINCT new_oid AS oid FROM changes WHERE new_oid IS NOT NULL AND ` + in("new_oid") + ` AND commit_oid IN ` + rc + `
  UNION
  SELECT DISTINCT oid FROM tree_files WHERE ` + in("oid") + ` AND tree_oid IN (SELECT tree_oid FROM commits WHERE commit_oid IN ` + rc + `)),
`
		ownP, ownV, ownT, ownB = " AND blob_oid IN (SELECT oid FROM own)", "blob_oid IN (SELECT oid FROM own) AND ",
			"oid IN (SELECT oid FROM own) AND ", " AND b.blob_oid IN (SELECT oid FROM own)"
	}
	// Each half of the shared listing keeps only the files this stage parses, before its
	// anti-join: file_versions by language (its own, else the extension's), tree_files by
	// extension.
	files := query.FileBlobsSQL(bucket,
		ownV+"coalesce(language, "+byExt(ext)+") IN ("+strings.Join(langs, ", ")+")",
		ownT+ext+" IN ("+strings.Join(exts, ", ")+")")
	return `WITH ` + ownCTE + `p AS (
  SELECT blob_oid, max(coalesce(TRY_CAST(regexp_extract(parser, ' v([0-9]+)$', 1) AS BIGINT), 0)) AS version,
    bool_and(status = '` + lake.ParseSkippedGenerated + `') AS skipped_generated
  FROM parse_status WHERE ` + in("blob_oid") + ownP + ` GROUP BY blob_oid),
f AS (
  SELECT blob_oid, is_generated, coalesce(language, ` + byExt("e") + `) AS language
  FROM (SELECT blob_oid, is_generated, language, ` + ext + ` AS e FROM (` + files + `)))` + nCTE + `
SELECT v.blob_oid, any_value(b.size) AS size, bool_and(v.is_generated) AS generated, any_value(p.version) AS version,
  min(v.language) AS language, bool_or(t.oid IS NOT NULL) AS tip,
  bool_or(p.skipped_generated) AS skipped_generated
FROM f v JOIN blobs b ON b.blob_oid = v.blob_oid AND ` + in("b.blob_oid") + ownB + ` LEFT JOIN p ON p.blob_oid = v.blob_oid
LEFT JOIN ` + tipOf + ` t ON t.oid = v.blob_oid
WHERE true` + semi + `
GROUP BY v.blob_oid` + having + `
ORDER BY v.blob_oid`
}

type candidate struct {
	oid       git.OID
	size      int64
	generated bool
	stale     bool   // parsed by an older version than versionOf(lang)
	lang      string // the go-enry language it is parsed as
	tip       bool   // at a crawled ref tip or head: parsed and published first
}

// job is one blob for a worker: its contents, or the status it is skipped with.
type job struct {
	oid    git.OID
	lang   string
	size   int64
	src    []byte
	status string // "" to parse
	weight int64  // the bytes of the budget it holds till it is written
}

// budget bounds the source bytes read and not yet written, so large files are parsed
// nearly alone while small ones keep every worker busy. A file's syntax tree takes some 50
// times its size while it is parsed: 14 workers on 4 MB C files at once would need
// several GB (2026-11-29). A file weighs its size, up to the whole budget.
type budget struct {
	sem *semaphore.Weighted
	max int64
}

func newBudget(maxBytes int64) *budget {
	n := max(maxBytes, 1<<20)
	return &budget{sem: semaphore.NewWeighted(n), max: n}
}

// take waits till size bytes are free and gives the weight to release.
func (b *budget) take(ctx context.Context, size int64) (int64, error) {
	w := min(max(size, 1), b.max)
	return w, b.sem.Acquire(ctx, w)
}

func (b *budget) release(w int64) {
	if w > 0 {
		b.sem.Release(w)
	}
}

// steps is how long each part of a run took, for one debug line at its end: a parse of 2 files
// took 18 s on a gateway (2026-12-30), and no line said where. The lake's write lock is held before Run
// starts, so a wait for it is in none of them but between, where RunOptions.Between may give it back.
type steps struct {
	last                                 time.Time
	engine, count, oneRange, list        time.Duration
	seen, locate, space, slices, between time.Duration
	ranges, candidates                   int
	oneRangeFailed                       error // why the ranges followed the try of one
}

// done adds the time since the last part ended to d.
func (s *steps) done(d *time.Duration) {
	now := time.Now()
	*d += now.Sub(s.last)
	s.last = now
}

func (s *steps) log(took time.Duration) {
	log.Debug().Dur("open_engine", s.engine).Dur("count_rows", s.count).Dur("list_one_range", s.oneRange).
		AnErr("one_range_failed", s.oneRangeFailed).Dur("list_ranges", s.list).Int("ranges", s.ranges).
		Int("candidates", s.candidates).Dur("seen", s.seen).Dur("locate_blobs", s.locate).Dur("check_space", s.space).
		Dur("slices", s.slices).Dur("between_slices", s.between).Dur("took", took).Msg("parse: the parts of the run")
}

// Run parses the blobs of the lake that the seen index "parsed" does not hold, and those
// an older Version parsed (every blob with o.Rebuild). It parses them in two lake runs: first
// the blobs at a crawled ref tip or head (tree_files), then the rest of the history. Each
// run publishes its parsing tables and the seen index together, so a crash leaves the lake
// as the last published run left it, and the files at HEAD are queryable before the
// history is done: rust-lang/rust has 4.7 million blobs, some five hours at the
// 265 a second the demo server parsed on 2026-11-29. A blob parsed again loses its old rows
// in the same run (query.Supersede), so each blob keeps its latest parse alone. The lake must be
// open for writing. A crawl runs it after the derive stage; ahto parse runs it alone.
func Run(ctx context.Context, l *lake.Lake, o RunOptions) (Stats, error) {
	t0 := time.Now()
	set := l.Settings().Parse
	st := Stats{Rows: map[string]int64{}, SyntaxNodes: set.SyntaxNodes && !o.NoSyntaxNodes}
	m := l.Current()

	repos, err := repoList(m, o.Repos)
	if err != nil || len(repos) == 0 {
		return st, err
	}
	at := steps{last: t0}
	defer func() { at.log(time.Since(t0)) }()
	cands, err := candidates(ctx, l, o.Repos, o.Rebuild, &at)
	if err != nil || len(cands) == 0 {
		st.Duration = time.Since(t0)
		return st, err
	}
	old := map[string]*lake.Seen{} // by hash format, as the run began
	defer func() {
		for _, s := range old {
			_ = s.Close()
		}
	}()
	var tips, rest []candidate
	for _, c := range cands {
		format := c.oid.Format().String()
		s, ok := old[format]
		if !ok {
			if s, err = openSeen(l, m, format); err != nil {
				return st, err
			}
			old[format] = s
		}
		if !o.Rebuild && !c.stale && s != nil && s.Has(c.oid.Bytes()) {
			continue
		}
		if c.tip {
			tips = append(tips, c)
		} else {
			rest = append(rest, c)
		}
	}
	at.done(&at.seen)
	runner, err := git.NewRunner(l.Settings().Git, git.Target{})
	if err != nil {
		return st, err
	}
	// The mirrors' objects are listed once for the whole run, not for each slice.
	homes, err := func() (*lake.BlobHomes, error) {
		want := make([]git.OID, 0, len(tips)+len(rest))
		for _, c := range tips {
			want = append(want, c.oid)
		}
		for _, c := range rest {
			want = append(want, c.oid)
		}
		return l.LocateBlobs(ctx, runner, repos, want)
	}()
	if err != nil {
		return st, fmt.Errorf("parse: %w", err)
	}
	at.done(&at.locate)
	total, done := int64(len(tips)+len(rest)), int64(0)
	slice := o.Slice
	if slice <= 0 {
		slice = DefaultSlice
	}
	var space spaceCheck
	for _, todo := range [][]candidate{tips, rest} {
		for len(todo) > 0 {
			n := min(slice, len(todo))
			progress := o.Progress
			if progress != nil {
				progress = func(d, _ int64) { o.Progress(done+d, total) }
			}
			if err := checkSpace(ctx, l, o, &space, todo[:n], st.SyntaxNodes); err != nil {
				st.Duration = time.Since(t0)
				return st, err
			}
			at.done(&at.space)
			if err := runOnce(ctx, l, o, &st, runner, homes, todo[:n], old, progress); err != nil {
				return st, err
			}
			at.done(&at.slices)
			done += int64(n)
			todo = todo[n:]
			if done < total && o.Between != nil {
				if l, err = o.Between(ctx); err != nil {
					st.Duration = time.Since(t0)
					return st, err
				}
				at.done(&at.between)
			}
		}
	}
	st.Duration = time.Since(t0)
	return st, nil
}

// ErrNoSpace is what a parse run returns when the data folder's disk has too little room
// for the next slice. The slices published before it stay.
var ErrNoSpace = errors.New("parse: not enough free disk space")

// Without history a slice is estimated at defaultNodeRatio (with syntax_nodes) or
// defaultRowRatio (without) bytes written per byte of source. Measured on 2026-12-07 on a
// lake of 6,373 source files (113.6 MB): 0.93 with syntax_nodes and 0.23 without. The merge
// gate measured 0.85 with syntax_nodes and 0.25 without on a 75,000-blob lake. The defaults
// sit above those with room to spare, and a lake with history uses its own ratio times
// spaceHeadroom instead.
const (
	defaultNodeRatio = 1.0
	defaultRowRatio  = 0.5
	spaceHeadroom    = 1.25
	minRatio         = 0.05 // a lake of huge source and few table bytes cannot make the estimate near zero
)

// History is what the lake's published parse runs wrote: the bytes of the parsing tables
// (Tables, syntax_nodes apart), the bytes of syntax_nodes, and the source bytes they were
// parsed from.
type History struct {
	Tables, Nodes, Source int64
	// Mixed is true when some parsed blobs have no syntax_nodes rows (a run without them),
	// so the measured ratio is lower than a run with them will write.
	Mixed bool
}

// Ratio is the bytes written per source byte that h measured for a run with or without
// syntax_nodes, and false when h cannot tell (no parsed source yet, or no syntax_nodes
// written when the run wants them).
func (h History) Ratio(nodes bool) (float64, bool) {
	out := h.Tables
	if nodes {
		out += h.Nodes
	}
	if h.Source <= 0 || out <= 0 || nodes && h.Nodes <= 0 {
		return 0, false
	}
	return float64(out) / float64(h.Source), true
}

// measure reads History from the lake: the file sizes of the manifest, and the source bytes
// of the blobs parse_status says were parsed.
func measure(ctx context.Context, l *lake.Lake) (History, error) {
	var h History
	var nodeRows int64
	for table, files := range l.Current().Tables {
		if !slices.Contains(lake.ParseTables, table) {
			continue
		}
		for _, f := range files {
			if table == lake.TableSyntaxNodes {
				h.Nodes += f.Bytes
				nodeRows += f.Rows
			} else {
				h.Tables += f.Bytes
			}
		}
	}
	if h.Tables == 0 {
		return h, nil
	}
	e, err := query.OpenStage(ctx, l)
	if err != nil {
		return h, err
	}
	defer func() { _ = e.Close() }()
	res, err := e.SQL(ctx, "SELECT coalesce(sum(bytes), 0)::BIGINT, coalesce(sum(nodes), 0)::BIGINT FROM parse_status WHERE status IN ('"+lake.ParseOK+"', '"+lake.ParseSyntaxError+"')")
	if err != nil {
		return h, err
	}
	if len(res.Rows) == 1 {
		src, ok := asInt64(res.Rows[0][0])
		nodes, ok2 := asInt64(res.Rows[0][1])
		if !ok || !ok2 {
			return h, fmt.Errorf("parse: history query returned %T and %T, not integers", res.Rows[0][0], res.Rows[0][1])
		}
		h.Source = src
		// parse_status.nodes counts the tree's nodes whether or not syntax_nodes kept them.
		h.Mixed = nodeRows < nodes
	}
	return h, nil
}

// asInt64 reads any integer type DuckDB can return for a sum, or reports false.
func asInt64(v any) (int64, bool) {
	switch n := v.(type) {
	case int64:
		return n, true
	case int32:
		return int64(n), true
	case int16:
		return int64(n), true
	case int8:
		return int64(n), true
	case int:
		return int64(n), true
	case uint8:
		return int64(n), true
	case uint16:
		return int64(n), true
	case uint32:
		return int64(n), true
	case uint64:
		if n <= math.MaxInt64 {
			return int64(n), true
		}
	case *big.Int:
		if n != nil && n.IsInt64() {
			return n.Int64(), true
		}
	}
	return 0, false
}

// spaceCheck estimates what the slices of one run write. It measures the lake's history
// once, when the first slice needs it.
type spaceCheck struct {
	ratio float64
	known bool
}

// factor is the bytes a slice writes per source byte: the lake's measured ratio with
// headroom, else the default for the run's syntax_nodes setting. A lake that cannot be
// measured gets the default: the check is a guard, not a reason to stop.
func (c *spaceCheck) factor(ctx context.Context, l *lake.Lake, o RunOptions, nodes bool) float64 {
	if !c.known {
		c.known = true
		get := o.History
		if get == nil {
			get = func(ctx context.Context) (History, error) { return measure(ctx, l) }
		}
		c.ratio = defaultRowRatio
		if nodes {
			c.ratio = defaultNodeRatio
		}
		h, err := get(ctx)
		if err != nil {
			log.Warn().Err(err).Msg("parse: the lake's history could not be read; the free-space estimate uses the default ratio")
		} else {
			if r, ok := h.Ratio(nodes); ok {
				c.ratio = max(r*spaceHeadroom, minRatio)
				if nodes && h.Mixed {
					c.ratio = max(c.ratio, defaultNodeRatio)
				}
			}
		}
	}
	return c.ratio
}

// checkSpace stops a run before a slice that the disk of the data folder cannot take:
// the slice's source bytes times the written-per-source ratio (measured from the lake's own
// published runs, else a default), plus lake.parse.min_free_bytes, against the bytes free.
// A negative lake.parse.min_free_bytes turns the check off; 0 keeps no reserve and refuses a
// slice only when the estimate itself does not fit. A full disk used to show only two hours
// in, as ENOSPC while writing the run files (the public demo, 2026-12-07). When the system
// does not say how much is free the run goes on.
func checkSpace(ctx context.Context, l *lake.Lake, o RunOptions, c *spaceCheck, todo []candidate, nodes bool) error {
	if l.Settings().Parse.MinFree < 0 {
		return nil
	}
	dir := l.Store().Root().Name()
	free := o.Free
	if free == nil {
		free = diskfree.Free
	}
	avail, ok := free(dir)
	if !ok {
		return nil
	}
	var src int64
	for _, cand := range todo {
		src += cand.size
	}
	tables := int64(math.Ceil(float64(src) * c.factor(ctx, l, o, nodes)))
	reserve := l.Settings().Parse.MinFree
	need := uint64(tables) + uint64(reserve) //nolint:gosec // sizes are not negative
	if avail < need {
		return fmt.Errorf("%w: the next slice of %d source files (%d bytes) needs about %d bytes in %s (%d for its tables, %d kept free), and %d are free; free space or set lake.parse.min_free_bytes lower, then run ahto parse again: the slices already published are kept",
			ErrNoSpace, len(todo), src, need, dir, tables, reserve, avail)
	}
	return nil
}

// openSeen opens the seen index "parsed" of one hash format that manifest m names, nil
// when it names none.
func openSeen(l *lake.Lake, m lake.Manifest, format string) (*lake.Seen, error) {
	name, ok := m.Seen[lake.SeenKey("parsed", format)]
	if !ok {
		return nil, nil
	}
	s, err := lake.OpenSeen(l.Store().Root(), name)
	if err != nil {
		return nil, fmt.Errorf("parse: seen index %s: %w", name, err)
	}
	return s, nil
}

// runOnce parses todo in one lake run and publishes it. old is the seen indexes as Run
// began, which say what was parsed before; the indexes it merges into are the current ones,
// which also hold what an earlier runOnce of the same Run published.
func runOnce(ctx context.Context, l *lake.Lake, o RunOptions, st *Stats, runner *git.Runner, homes *lake.BlobHomes, todo []candidate, old map[string]*lake.Seen, progress func(done, total int64)) error {
	set := l.Settings().Parse
	r, err := l.Begin(ctx)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	workers, rule := o.Workers, "option"
	if workers <= 0 {
		// The Go limit in force: a GOMEMLIMIT the operator set, or what the CLI set from the
		// host's memory; math.MaxInt64 when none, which ParseWorkers derives itself.
		goLimit := rtdebug.SetMemoryLimit(-1)
		if goLimit == math.MaxInt64 {
			goLimit = 0
		}
		workers, rule = l.Settings().ParseWorkers(runtime.GOMAXPROCS(0), lake.HostMemory(), goLimit)
	}
	if small := max(1, len(todo)/64); workers > small { // a small run writes few files
		workers, rule = small, "small run"
	}
	log.Info().Int("workers", workers).Int("procs", runtime.GOMAXPROCS(0)).Uint64("host_memory", lake.HostMemory()).
		Int64("go_memory_limit", rtdebug.SetMemoryLimit(-1)).Bool("gives_trees_back", GivesBack()).Str("chosen_by", rule).Int("source_files", len(todo)).
		Msg("parse: workers")
	jobs := make(chan job, 4*workers)
	inFlight := newBudget(set.MaxBytes)
	out := newTables(l, r, workers)
	ws := make([]*worker, workers)
	var wg sync.WaitGroup
	for i := range ws {
		ws[i] = newWorker(out, r.ID(), st.SyntaxNodes)
		wg.Go(func() { ws[i].run(ctx, jobs, cancel, inFlight) })
	}

	readErr := feed(ctx, l, runner, homes, todo, set, inFlight, jobs, progress)
	close(jobs)
	wg.Wait()

	errs := []error{readErr}
	for _, w := range ws {
		errs = append(errs, w.err)
	}
	errs = append(errs, out.close())
	if err := errors.Join(errs...); err != nil {
		_ = r.Abort()
		return err
	}
	added := map[string][][]byte{}
	var reparsed []string // written now, parsed before: their old rows go
	for _, w := range ws {
		st.add(w.stats)
		for f, ids := range w.seen {
			added[f] = append(added[f], ids...)
			for _, id := range ids {
				if old[f] != nil && old[f].Has(id) {
					reparsed = append(reparsed, hex.EncodeToString(id))
				}
			}
		}
	}
	st.Reparsed += int64(len(reparsed))
	change := lake.ManifestChange{Seen: map[string]string{}}
	if change.Drop, err = query.Supersede(ctx, l, r, reparsed); err != nil {
		_ = r.Abort()
		return fmt.Errorf("parse: drop the old rows: %w", err)
	}
	m := l.Current()
	for f, ids := range added {
		slices.SortFunc(ids, bytes.Compare)
		key := lake.SeenKey("parsed", f)
		base, err := openSeen(l, m, f)
		if err != nil {
			_ = r.Abort()
			return err
		}
		out, err := r.Seen(key)
		if err == nil {
			err = lake.MergeSeen(l.Store().Root(), base, lake.SeenParsed, len(ids[0]), ids, out)
		}
		_ = base.Close()
		if err != nil {
			_ = r.Abort()
			return fmt.Errorf("parse: seen index %s: %w", key, err)
		}
		change.Seen[key] = out
	}
	return r.Publish(ctx, change)
}

// repoList is the repositories to read, sorted: every live one, or those named.
func repoList(m lake.Manifest, want []string) ([]string, error) {
	out := m.LiveRepos()
	if len(want) == 0 {
		return out, nil
	}
	for _, id := range want {
		if !slices.Contains(out, id) {
			return nil, fmt.Errorf("parse: repository %s is not in the lake", id)
		}
	}
	return want, nil
}

// candidates lists the blobs a run may have to parse, in blob order: those the lake has
// no parse_status row for, or an old one (every blob with rebuild). It reads the lake in
// ranges of blob ids, as many as query.BucketCount says for the lake's size and the engine's memory limit (one
// when the lake fits), and keeps one row per blob that may need parsing, so its memory does not grow
// with the lake: a blob parsed already is never listed. With repos only the blobs of those
// repositories are listed.
//
// BucketCount goes by the rows of the whole lake, and each range reads the tables again. The blobs of some
// of the repositories mostly fit in one range, so that is tried first (2026-12-30: 12.5 s in 16 ranges, 1.2 s
// in one, on a lake of 14 million tree_files rows).
func candidates(ctx context.Context, l *lake.Lake, repos []string, rebuild bool, at *steps) ([]candidate, error) {
	e, err := query.OpenStage(ctx, l)
	if err != nil {
		return nil, err
	}
	defer func() { _ = e.Close() }()
	at.done(&at.engine)
	ranges, err := e.BlobRanges(ctx)
	if err != nil {
		return nil, fmt.Errorf("parse: list the blobs to parse: %w", err)
	}
	at.done(&at.count)
	some := len(repos) > 0 && len(repos) < len(l.Current().LiveRepos())
	out, err := oneRangeFirst(ctx, ranges, some, at, func(ranges []query.BlobRange) ([]candidate, error) {
		return listCandidates(ctx, e, ranges, repos, rebuild)
	})
	if err != nil {
		return nil, fmt.Errorf("parse: list the blobs to parse: %w", err)
	}
	at.candidates = len(out)
	return out, nil
}

// oneRangeFirst is list over ranges. With try it lists every blob in one range first and, when that fails, goes on
// to ranges with nothing of the first try: they need less memory and no room to spill, and a real fault comes back
// from them.
func oneRangeFirst(ctx context.Context, ranges []query.BlobRange, try bool, at *steps, list func([]query.BlobRange) ([]candidate, error)) ([]candidate, error) {
	if try && len(ranges) > 1 {
		out, err := list(query.BlobBuckets(1))
		at.done(&at.oneRange)
		if err == nil {
			at.ranges = 1
			return out, nil
		}
		if ctx.Err() != nil {
			return nil, err
		}
		at.oneRangeFailed = err
	}
	at.ranges = len(ranges)
	out, err := list(ranges)
	at.done(&at.list)
	return out, err
}

// listCandidates reads the candidates of each of the ranges, in order.
func listCandidates(ctx context.Context, e *query.Engine, ranges []query.BlobRange, repos []string, rebuild bool) ([]candidate, error) {
	var out []candidate
	each := func(row []any) error {
		c := candidate{oid: git.OID(row[0].(string))}
		if v, ok := row[1].(int64); ok {
			c.size = v
		}
		c.generated, _ = row[2].(bool)
		c.lang, _ = row[4].(string)
		if v, ok := row[3].(int64); ok {
			c.stale = v < int64(versionOf(c.lang))
		}
		c.tip, _ = row[5].(bool)
		// Skipped as generated while every path that held it was; a path since is not.
		if skipped, _ := row[6].(bool); skipped && !c.generated {
			c.stale = true
		}
		out = append(out, c)
		return nil
	}
	if err := e.EachInRanges(ctx, ranges, func(b query.BlobRange) string { return candidatesQuery(b, repos, rebuild) }, each); err != nil {
		return nil, err
	}
	return out, nil
}

// feed reads the blobs of todo from the mirrors, one repository after another, and sends
// them to the workers. A blob is read from the first repository that has it.
func feed(ctx context.Context, l *lake.Lake, runner *git.Runner, homes *lake.BlobHomes, todo []candidate, set lake.Parse, inFlight *budget, jobs chan<- job, progress func(done, total int64)) error {
	left := make(map[git.OID]candidate, len(todo))
	for _, c := range todo {
		left[c.oid] = c
	}
	var sent int64
	var last time.Time
	total := int64(len(todo))
	if progress != nil {
		defer func() { progress(sent, total) }()
	}
	send := func(j job) error {
		select {
		case jobs <- j:
			sent++
			if progress != nil && time.Since(last) >= 100*time.Millisecond {
				last = time.Now()
				progress(sent, total)
			}
			return nil
		case <-ctx.Done():
			inFlight.release(j.weight)
			return ctx.Err()
		}
	}
	pick := func(id git.OID) (bool, error) {
		switch c := left[id]; {
		case c.size > set.MaxBytes:
			return false, send(job{oid: id, lang: c.lang, size: c.size, status: lake.ParseSkippedSize})
		case c.generated && set.SkipGenerated:
			return false, send(job{oid: id, lang: c.lang, size: c.size, status: lake.ParseSkippedGenerated})
		}
		return true, nil
	}
	err := l.ReadBlobs(ctx, runner, homes, slices.Collect(maps.Keys(left)), pick, func(oi git.ObjectInfo, b []byte) error {
		w, err := inFlight.take(ctx, int64(len(b)))
		if err != nil {
			return err
		}
		return send(job{oid: oi.OID, lang: left[oi.OID].lang, size: oi.Size, src: bytes.Clone(b), weight: w})
	})
	if err != nil {
		return fmt.Errorf("parse: %w", err)
	}
	// A blob no mirror has (a repository was removed) stays unparsed and is listed again
	// by the next run.
	return nil
}

func (st *Stats) add(o Stats) {
	st.Blobs += o.Blobs
	st.Parsed += o.Parsed
	st.SyntaxErrors += o.SyntaxErrors
	st.Skipped += o.Skipped
	st.Bytes += o.Bytes
	for t, n := range o.Rows {
		st.Rows[t] += n
	}
}

// tables are the run's writers of the parsing tables, one per table, which every worker
// shares. A parquet writer holds a page buffer and a dictionary per column; one writer per
// table and worker held 300 MB of them at 14 workers on a 40 MB repository (2026-11-29).
// A worker parses on its own and holds a table's lock only to hand over one blob's rows,
// which stay together in their order.
type tables struct {
	status   locked[lake.ParseStatusRow]
	symbols  locked[lake.SymbolRow]
	imports  locked[lake.ImportRow]
	refs     locked[lake.SymbolRefRow]
	calls    locked[lake.CallRow]
	comments locked[lake.CommentRow]
	syntax   locked[lake.SyntaxNodeRow]
	all      []tableShard // of all of them
}

// tableShard is a shard of any table.
type tableShard interface {
	text() int64
	end(least int64) error
	close() error
}

func newTables(l *lake.Lake, r *lake.Run, workers int) *tables {
	// syntax_nodes carries most of the rows, so it gets a shard per two workers; the other
	// tables one per four.
	nodes, small := max(1, (workers+1)/2), max(1, (workers+3)/4)
	t := &tables{}
	t.all = append(t.all, t.status.open(l, r, lake.TableParseStatus, small)...)
	t.all = append(t.all, t.symbols.open(l, r, lake.TableSymbols, small)...)
	t.all = append(t.all, t.imports.open(l, r, lake.TableImports, small)...)
	t.all = append(t.all, t.refs.open(l, r, lake.TableSymbolRefs, small)...)
	t.all = append(t.all, t.calls.open(l, r, lake.TableCalls, small)...)
	t.all = append(t.all, t.comments.open(l, r, lake.TableComments, small)...)
	t.all = append(t.all, t.syntax.open(l, r, lake.TableSyntaxNodes, nodes)...)
	return t
}

// close finishes every shard's file at once. Each close encodes, compresses and syncs
// what its writer still buffers; one after another they left the other cores idle for
// 0.25 to 0.35 s at the end of each runOnce on tokio (8 cores, 2026-11-30).
func (t *tables) close() error {
	errs := make([]error, len(t.all))
	var wg sync.WaitGroup
	for i, s := range t.all {
		wg.Go(func() { errs[i] = s.close() })
	}
	wg.Wait()
	return errors.Join(errs...)
}

// mostRunText is how much text the open files of all tables of a run hold together before those with leastText or more of it
// are ended. With six workers kubernetes had 31 MB at most, linux 29 and node 24. Elasticsearch had 52: it gets 36 files
// instead of 22, in the same time (2026-12-31).
var mostRunText int64 = 48 << 20

const leastText = 1 << 20

// trim ends the files that hold much text once all hold mostRunText. It waits for none: the worker that writes to one
// trims after it.
func (t *tables) trim() error {
	all := int64(0)
	for _, s := range t.all {
		all += s.text()
	}
	if all < mostRunText {
		return nil
	}
	for _, s := range t.all {
		if err := s.end(leastText); err != nil {
			return err
		}
	}
	return nil
}

// locked is one table's writers, which every worker shares. Each shard is its own
// parquet writer and file, with its own lock, so several workers encode and compress
// the same table at once.
type locked[T any] struct {
	next   atomic.Uint32
	shards []*shard[T]
}

type shard[T any] struct {
	mu sync.Mutex
	w  *lake.TableWriter[T]
}

func (l *locked[T]) open(lk *lake.Lake, r *lake.Run, table string, n int) (all []tableShard) {
	l.shards = make([]*shard[T], n)
	for i := range l.shards {
		l.shards[i] = &shard[T]{w: lake.NewTableWriter[T](lk, r, table)}
		all = append(all, l.shards[i])
	}
	return all
}

func (s *shard[T]) text() int64  { return s.w.Text() }
func (s *shard[T]) close() error { return s.w.Close() }

// end ends the shard's file when it holds least bytes of text and no worker writes to it.
func (s *shard[T]) end(least int64) error {
	if s.w.Text() < least || !s.mu.TryLock() {
		return nil
	}
	defer s.mu.Unlock()
	return s.w.End()
}

// write appends one blob's rows as a group: in one file and in their order. It takes the
// first free shard, starting at a rotating one, and waits on that one when all are busy.
func (l *locked[T]) write(rows []T) (int, error) {
	if len(rows) == 0 {
		return 0, nil
	}
	s := l.take()
	defer s.mu.Unlock()
	if err := s.w.WriteGroup(rows...); err != nil {
		return 0, err
	}
	return len(rows), nil
}

// writeSeq is write for one blob's rows given in chunks, all to the same shard.
func (l *locked[T]) writeSeq(chunks iter.Seq[[]T]) error {
	s := l.take()
	defer s.mu.Unlock()
	return s.w.WriteGroupSeq(chunks)
}

// take locks and returns a shard: the first free one, starting at a rotating one, or that
// one once it is free when all are busy.
func (l *locked[T]) take() *shard[T] {
	n := uint32(len(l.shards))
	start := l.next.Add(1) % n
	var s *shard[T]
	for i := range n {
		if c := l.shards[(start+i)%n]; c.mu.TryLock() {
			s = c
			break
		}
	}
	if s == nil {
		s = l.shards[start]
		s.mu.Lock()
	}
	return s
}

// worker parses blobs and writes their rows to the shared tables.
type worker struct {
	nodes bool
	out   *tables
	runID string
	stats Stats
	seen  map[string][][]byte
	rows  []lake.SyntaxNodeRow // reused for each blob's syntax_nodes
	err   error
}

func newWorker(out *tables, runID string, nodes bool) *worker {
	return &worker{nodes: nodes, out: out, runID: runID, stats: Stats{Rows: map[string]int64{}}, seen: map[string][][]byte{}}
}

func (w *worker) run(ctx context.Context, jobs <-chan job, cancel context.CancelFunc, inFlight *budget) {
	for j := range jobs {
		if w.err == nil && ctx.Err() == nil { // else drain, so the feeder does not block
			if w.err = w.one(j); w.err != nil {
				cancel()
			}
		}
		inFlight.release(j.weight)
	}
}

func (w *worker) one(j job) error {
	blob := string(j.oid)
	row := lake.ParseStatusRow{BlobOID: blob, Language: j.lang, Parser: ParserOf(j.lang), Status: j.status, Bytes: j.size, RunID: w.runID}
	w.stats.Blobs++
	if j.status == "" {
		res := Parse(j.lang, j.src, Options{Nodes: true, Tables: true})
		row.Status, row.Errors, row.Nodes = res.Status, i32(res.Errors), int64(len(res.Nodes))
		row.DurationUS = res.Duration.Microseconds()
		if res.Error != "" {
			row.Error = lake.Ptr(res.Error)
		}
		w.stats.Parsed++
		w.stats.Bytes += int64(len(j.src))
		if res.Status == lake.ParseSyntaxError {
			w.stats.SyntaxErrors++
		}
		if err := w.write(blob, res); err != nil {
			return err
		}
	} else {
		w.stats.Skipped++
	}
	if _, err := w.out.status.write([]lake.ParseStatusRow{row}); err != nil {
		return err
	}
	w.stats.Rows[lake.TableParseStatus]++
	f := j.oid.Format().String()
	w.seen[f] = append(w.seen[f], j.oid.Bytes())
	return nil
}

func (w *worker) write(blob string, res *Result) error {
	for i := range res.Symbols {
		res.Symbols[i].BlobOID = blob
	}
	for i := range res.Imports {
		res.Imports[i].BlobOID = blob
	}
	for i := range res.Refs {
		res.Refs[i].BlobOID = blob
	}
	for i := range res.Calls {
		res.Calls[i].BlobOID = blob
	}
	for i := range res.Comments {
		res.Comments[i].BlobOID = blob
	}
	for _, t := range []struct {
		table string
		write func() (int, error)
	}{
		{lake.TableSymbols, func() (int, error) { return w.out.symbols.write(res.Symbols) }},
		{lake.TableImports, func() (int, error) { return w.out.imports.write(res.Imports) }},
		{lake.TableSymbolRefs, func() (int, error) { return w.out.refs.write(res.Refs) }},
		{lake.TableCalls, func() (int, error) { return w.out.calls.write(res.Calls) }},
		{lake.TableComments, func() (int, error) { return w.out.comments.write(res.Comments) }},
	} {
		n, err := t.write()
		w.stats.Rows[t.table] += int64(n)
		if err != nil {
			return err
		}
	}
	if w.nodes && len(res.Nodes) > 0 {
		if err := w.out.syntax.writeSeq(w.nodeRows(blob, res.Nodes)); err != nil {
			return err
		}
		w.stats.Rows[lake.TableSyntaxNodes] += int64(len(res.Nodes))
	}
	return w.out.trim()
}

// nodeChunk is the rows of syntax_nodes a worker makes at a time.
const nodeChunk = 4096

// nodeRows yields the syntax_nodes rows of nodes in chunks made in one buffer per worker:
// the writer copies each chunk, and made anew per blob the rows were 1.8 GB for tokio, kept
// whole per worker they were 20 MB more live heap (2026-11-30).
func (w *worker) nodeRows(blob string, nodes []Node) iter.Seq[[]lake.SyntaxNodeRow] {
	return func(yield func([]lake.SyntaxNodeRow) bool) {
		for i := 0; i < len(nodes); i += nodeChunk {
			w.rows = appendNodeRows(w.rows[:0], blob, nodes, i, min(i+nodeChunk, len(nodes)))
			ok := yield(w.rows)
			clear(w.rows) // so the buffer holds no names
			if !ok {
				return
			}
		}
	}
}
