package parse

import (
	"context"
	"errors"
	"math"
	"math/big"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/inorbithr/ahto/src/buildhealth"
	"github.com/inorbithr/ahto/src/crawl"
	"github.com/inorbithr/ahto/src/git"
	"github.com/inorbithr/ahto/src/git/gittest"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/lake/laketest"
	"github.com/inorbithr/ahto/src/query"
)

// The listing of the blobs to parse names the blobs of the repository crawled since the
// last run, none of those a run parsed already (2026-12-07: it listed every blob of the
// lake and ran out of memory on a lake of eight repositories).
func TestCandidatesOnlyNewBlobs(t *testing.T) {
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	l := laketest.OpenWrite(t, s)
	crawlRepo := func(files map[string]string) {
		t.Helper()
		src := gittest.Init(t)
		for _, name := range []string{"a.go", "b.go", "c.go", "d.go", "e.go"} {
			if c, ok := files[name]; ok {
				gittest.Commit(t, src, name, c, name)
			}
		}
		in, err := crawl.ResolveInputs(s, []string{src})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := crawl.Crawl(t.Context(), l, in[0], crawl.Options{}); err != nil {
			t.Fatal(err)
		}
	}
	crawlRepo(map[string]string{"a.go": "package a\n\nfunc A() {}\n", "b.go": "package a\n\nfunc B() {}\n"})

	cands, err := candidates(t.Context(), l, nil, false, new(steps))
	if err != nil || len(cands) != 2 {
		t.Fatalf("before any parse: %d candidates, %v; want the 2 blobs of repository A", len(cands), err)
	}
	if _, err := Run(t.Context(), l, RunOptions{}); err != nil {
		t.Fatal(err)
	}
	crawlRepo(map[string]string{"c.go": "package c\n\nfunc C() {}\n", "d.go": "package c\n\nfunc D() {}\n", "e.go": "package a\n\nfunc A() {}\n"})

	cands, err = candidates(t.Context(), l, nil, false, new(steps))
	if err != nil {
		t.Fatal(err)
	}
	if len(cands) != 2 { // e.go is A's blob again: the same id, parsed already
		t.Fatalf("after crawling repository B: %d candidates %v; want only B's 2 new blobs", len(cands), cands)
	}
	all, err := candidates(t.Context(), l, nil, true, new(steps))
	if err != nil || len(all) != 4 {
		t.Fatalf("rebuild: %d candidates, %v; want all 4 blobs", len(all), err)
	}
	for i := 1; i < len(all); i++ {
		if all[i-1].oid >= all[i].oid {
			t.Fatalf("candidates not in blob order at %d", i)
		}
	}

	// Read in 16 ranges, the same blobs come back in the same order as in one.
	e, err := query.Open(t.Context(), l)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = e.Close() }()
	var ids []string
	for _, b := range query.BlobBuckets(16) {
		if err := e.Each(t.Context(), candidatesQuery(b, nil, true), nil, func(row []any) error {
			ids = append(ids, row[0].(string))
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	var want []string
	for _, c := range all {
		want = append(want, string(c.oid))
	}
	if !slices.Equal(ids, want) {
		t.Errorf("16 ranges %v, one range %v", ids, want)
	}
}

// crawlOwn crawls a repository of the given files into l and returns its repository id.
func crawlOwn(t *testing.T, l *lake.Lake, s lake.Settings, files ...string) string {
	t.Helper()
	src := gittest.Init(t)
	for _, name := range files {
		gittest.Commit(t, src, name, "package p\n\nfunc F_"+name[:1]+"() {}\n", name)
	}
	in, err := crawl.ResolveInputs(s, []string{src})
	if err != nil {
		t.Fatal(err)
	}
	res, err := crawl.Crawl(t.Context(), l, in[0], crawl.Options{})
	if err != nil {
		t.Fatal(err)
	}
	return res.RepoID
}

func parsedBlobs(t *testing.T, l *lake.Lake) int64 {
	t.Helper()
	e, err := query.Open(t.Context(), l)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = e.Close() }()
	res, err := e.SQL(t.Context(), "SELECT count(DISTINCT blob_oid) FROM parse_status")
	if err != nil {
		t.Fatal(err)
	}
	return res.Rows[0][0].(int64)
}

// A run limited to one repository lists and parses the blobs of that repository, not the
// unparsed backlog of the other ones (2026-12-07: a sync of a repository of 2,000 files
// entered parse with the 4.4 million files of the lake).
func TestRunReposParsesOwnBlobsOnly(t *testing.T) {
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	l := laketest.OpenWrite(t, s)
	backlog := crawlOwn(t, l, s, "a.go", "b.go", "c.go")
	small := crawlOwn(t, l, s, "x.go")

	cands, err := candidates(t.Context(), l, []string{small}, false, new(steps))
	if err != nil || len(cands) != 1 {
		t.Fatalf("candidates of the small repository: %d, %v; want 1", len(cands), err)
	}
	var total int64
	st, err := Run(t.Context(), l, RunOptions{Repos: []string{small}, Progress: func(_, n int64) { total = n }})
	if err != nil || st.Parsed != 1 || total != 1 {
		t.Fatalf("sync of the small repository: %+v, progress total %d, %v; want 1 parsed of 1", st, total, err)
	}
	if n := parsedBlobs(t, l); n != 1 {
		t.Fatalf("%d blobs parsed, want only the small repository's", n)
	}
	// A run with no repositories is lake-wide: the backlog is parsed.
	if st, err = Run(t.Context(), l, RunOptions{}); err != nil || st.Parsed != 3 {
		t.Fatalf("lake-wide run: %+v, %v; want the 3 blobs of %s", st, err, backlog)
	}
}

// A long run publishes slice by slice and gives the write lock back between them, so a
// second writer gets it within one slice; the slices that were published stay when the run
// stops, and a run again parses only the rest.
func TestRunSlicesReleaseTheLock(t *testing.T) {
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	s.LockTimeout = 0
	l := laketest.OpenWrite(t, s)
	crawlOwn(t, l, s, "a.go", "b.go", "c.go", "d.go", "e.go")

	var between int
	var published []int64
	cur := l
	o := RunOptions{Slice: 2, Between: func(ctx context.Context) (*lake.Lake, error) {
		between++
		published = append(published, parsedBlobs(t, cur))
		if err := cur.Close(); err != nil {
			return nil, err
		}
		other, err := lake.Open(ctx, s, lake.Write) // a queued writer: the lock is free now
		if err != nil {
			return nil, err
		}
		if err := other.Close(); err != nil {
			return nil, err
		}
		if between == 2 {
			return nil, errors.New("stop here")
		}
		if cur, err = lake.Open(ctx, s, lake.Write); err != nil {
			return nil, err
		}
		t.Cleanup(func() { _ = cur.Close() })
		return cur, nil
	}}
	if _, err := Run(t.Context(), l, o); err == nil || err.Error() != "stop here" {
		t.Fatalf("run: %v, want the stop of the second gap", err)
	}
	if !slices.Equal(published, []int64{2, 4}) {
		t.Fatalf("blobs published at the gaps %v, want [2 4]", published)
	}
	l2, err := lake.Open(t.Context(), s, lake.Write)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l2.Close() })
	st, err := Run(t.Context(), l2, RunOptions{})
	if err != nil || st.Parsed != 1 {
		t.Fatalf("resumed run: %+v, %v; want the 1 blob left", st, err)
	}
}

// A run checks the free space before each slice and stops with an error that names the
// data folder and the bytes, instead of failing with ENOSPC hours in (the public demo,
// 2026-12-07: 4.4 million files, then "no space left on device"). The slice published
// before the disk filled stays, and a run again parses only the rest.
func TestRunStopsEarlyWhenTheDiskIsFull(t *testing.T) {
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	l := laketest.OpenWrite(t, s)
	crawlOwn(t, l, s, "a.go", "b.go", "c.go", "d.go", "e.go")

	// No room at all: nothing is written.
	seq := l.Current().Seq
	none := func(string) (uint64, bool) { return 0, true }
	st, err := Run(t.Context(), l, RunOptions{Slice: 2, Free: none})
	if !errors.Is(err, ErrNoSpace) || st.Parsed != 0 || l.Current().Seq != seq {
		t.Fatalf("no room: %+v, %v, manifest %d -> %d; want ErrNoSpace and nothing written", st, err, seq, l.Current().Seq)
	}
	for _, want := range []string{l.Store().Root().Name(), "free", "needs about"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not say %q", err, want)
		}
	}

	// Room for the first slice only: it is published, the second is refused.
	calls := 0
	filling := func(string) (uint64, bool) {
		calls++
		if calls == 1 {
			return 1 << 40, true
		}
		return 0, true
	}
	st, err = Run(t.Context(), l, RunOptions{Slice: 2, Free: filling})
	if !errors.Is(err, ErrNoSpace) || st.Parsed != 2 {
		t.Fatalf("disk filling: %+v, %v; want 2 parsed, then ErrNoSpace", st, err)
	}
	if n := parsedBlobs(t, l); n != 2 {
		t.Fatalf("%d blobs kept, want the first slice's 2", n)
	}
	// A system that does not say what is free does not stop the run; it continues with the
	// 3 blobs that are left.
	st, err = Run(t.Context(), l, RunOptions{Slice: 2, Free: func(string) (uint64, bool) { return 0, false }})
	if err != nil || st.Parsed != 3 {
		t.Fatalf("resumed run: %+v, %v; want the 3 blobs left", st, err)
	}
}

// The free-space estimate follows what the lake's own parse runs wrote, not a fixed factor
// (2026-12-07: a 48,000 blob lake wrote about 0.3 of its source bytes with syntax_nodes, and
// the factor 4 refused slices the disk could take), and lake.parse.min_free_bytes loosens it.
func TestCheckSpaceEstimate(t *testing.T) {
	open := func(minFree int64) *lake.Lake {
		var s lake.Settings
		s.SetDefaults()
		s.Parse.MinFree = minFree
		s.Dir = filepath.Join(t.TempDir(), "lake")
		return laketest.OpenWrite(t, s)
	}
	todo := []candidate{{size: 600}, {size: 400}} // 1000 source bytes
	run := func(minFree int64, free uint64, h History, nodes bool) error {
		t.Helper()
		o := RunOptions{
			Free:    func(string) (uint64, bool) { return free, true },
			History: func(context.Context) (History, error) { return h, nil },
		}
		return checkSpace(t.Context(), open(minFree), o, &spaceCheck{}, todo, nodes)
	}
	// History says 0.3 written per source byte: 1000 bytes need 375 with the headroom, where
	// the old factor 4 needed 4000.
	measured := History{Tables: 100, Nodes: 200, Source: 1000}
	if err := run(0, 400, measured, true); err != nil {
		t.Errorf("a slice that fits the measured estimate was refused: %v", err)
	}
	if err := run(0, 370, measured, true); !errors.Is(err, ErrNoSpace) {
		t.Errorf("a slice over the measured estimate was allowed: %v", err)
	}
	// The reserve is added to the estimate.
	if err := run(100, 400, measured, true); !errors.Is(err, ErrNoSpace) {
		t.Errorf("375 + 100 kept free does not fit 400, got %v", err)
	}
	// No history: the defaults, 1 with syntax_nodes and 0.5 without.
	if err := run(0, 1000, History{}, true); err != nil {
		t.Errorf("default with syntax_nodes: %v", err)
	}
	if err := run(0, 999, History{}, true); !errors.Is(err, ErrNoSpace) {
		t.Errorf("default with syntax_nodes: 999 free for 1000 needed, got %v", err)
	}
	if err := run(0, 500, History{}, false); err != nil {
		t.Errorf("default without syntax_nodes: %v", err)
	}
	if err := run(0, 499, History{}, false); !errors.Is(err, ErrNoSpace) {
		t.Errorf("default without syntax_nodes: 499 free for 500 needed, got %v", err)
	}
	// History written without syntax_nodes says nothing about a run with them.
	if err := run(0, 999, History{Tables: 100, Source: 1000}, true); !errors.Is(err, ErrNoSpace) {
		t.Errorf("tables-only history was used for a syntax_nodes run: %v", err)
	}
	// Mixed history (some blobs parsed without syntax_nodes) blends to 0.58, which with the
	// headroom is 0.73; a run with syntax_nodes needs about 0.93, so it gets at least 1.
	mixed := History{Tables: 100, Nodes: 480, Source: 1000, Mixed: true}
	if err := run(0, 999, mixed, true); !errors.Is(err, ErrNoSpace) {
		t.Errorf("mixed history under-estimated a syntax_nodes run: %v", err)
	}
	if err := run(0, 1000, mixed, true); err != nil {
		t.Errorf("mixed history, 1000 needed: %v", err)
	}
	if err := run(0, 100, History{Tables: 10, Source: 1000}, false); err != nil {
		t.Errorf("the floor of 0.05 needs 50: %v", err)
	}
	if err := run(0, 49, History{Tables: 10, Source: 1000}, false); !errors.Is(err, ErrNoSpace) {
		t.Errorf("a tiny ratio was not floored: %v", err)
	}
	// A negative min_free_bytes turns the check off, whatever is free.
	if err := run(-1, 0, measured, true); err != nil {
		t.Errorf("the off switch did not skip the check: %v", err)
	}
}

// measure reads the ratio from a lake's published files: its manifest and parse_status.
func TestMeasureHistory(t *testing.T) {
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	l := laketest.OpenWrite(t, s)
	crawlOwn(t, l, s, "a.go", "b.go")
	h, err := measure(t.Context(), l)
	if err != nil || h.Tables != 0 || h.Source != 0 {
		t.Fatalf("before a parse: %+v, %v; want no history", h, err)
	}
	if _, err := Run(t.Context(), l, RunOptions{}); err != nil {
		t.Fatal(err)
	}
	h, err = measure(t.Context(), l)
	if err != nil || h.Tables <= 0 || h.Nodes <= 0 || h.Source <= 0 {
		t.Fatalf("after a parse: %+v, %v; want tables, nodes and source bytes", h, err)
	}
	if _, ok := h.Ratio(true); !ok || h.Mixed {
		t.Errorf("a syntax_nodes-only history: %+v", h)
	}
	// A run without syntax_nodes over new blobs makes the history mixed.
	crawlOwn(t, l, s, "c.go")
	if _, err := Run(t.Context(), l, RunOptions{NoSyntaxNodes: true}); err != nil {
		t.Fatal(err)
	}
	if h, err = measure(t.Context(), l); err != nil || !h.Mixed {
		t.Errorf("after a run without syntax_nodes: %+v, %v; want Mixed", h, err)
	}
}

// TestAsInt64: the history query's sums are read whatever integer type the driver returns,
// and anything else is reported, not read as zero.
func TestAsInt64(t *testing.T) {
	for _, v := range []any{int64(7), int32(7), int16(7), int8(7), 7, uint8(7), uint16(7), uint32(7), uint64(7), big.NewInt(7)} {
		if n, ok := asInt64(v); !ok || n != 7 {
			t.Errorf("asInt64(%T) = %d, %v; want 7, true", v, n, ok)
		}
	}
	for _, v := range []any{nil, "7", 7.0, uint64(math.MaxUint64), new(big.Int).Lsh(big.NewInt(1), 70)} {
		if _, ok := asInt64(v); ok {
			t.Errorf("asInt64(%T %v) read an integer, want false", v, v)
		}
	}
}

// addBlobs gives the repository n more .go files that no run has parsed.
func addBlobs(t *testing.T, l *lake.Lake, repo string, n int) {
	t.Helper()
	e, err := query.Open(t.Context(), l)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = e.Close() }()
	r, err := l.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for table, q := range map[string]string{
		lake.TableChanges: `SELECT c.* REPLACE ('gen/' || i || '.go' AS path, sha1(i::VARCHAR) AS new_oid)
  FROM (SELECT * FROM changes WHERE commit_oid IN (SELECT commit_oid FROM repo_commits WHERE repo_id = '` + repo + `') LIMIT 1) c, range(` + strconv.Itoa(n) + `) x(i)`,
		lake.TableFileVersions: `SELECT v.* REPLACE ('gen/' || i || '.go' AS path, sha1(i::VARCHAR) AS blob_oid) FROM (SELECT * FROM file_versions LIMIT 1) v, range(` + strconv.Itoa(n) + `) x(i)`,
		lake.TableBlobs:        `SELECT b.* REPLACE (sha1(i::VARCHAR) AS blob_oid) FROM (SELECT * FROM blobs LIMIT 1) b, range(` + strconv.Itoa(n) + `) x(i)`,
	} {
		name := r.Dir() + "/more-" + table + ".parquet"
		if _, err := e.SQL(t.Context(), "COPY ("+q+") TO '"+filepath.Join(l.Dir(), filepath.FromSlash(name))+"' (FORMAT parquet)"); err != nil {
			t.Fatal(err)
		}
		if err := r.AddFile(table, name); err != nil {
			t.Fatal(err)
		}
	}
	if err := r.Publish(t.Context(), lake.ManifestChange{}); err != nil {
		t.Fatal(err)
	}
}

// A run over some of the repositories lists their blobs in one range, however large the lake is; when the
// engine has not the memory for that, in the ranges of the lake, with the same blobs in the same order. The
// engine answers after such a failure, and the engine of the queries during it.
func TestCandidatesOneRangeFirst(t *testing.T) {
	const files = 300_000
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	l := laketest.OpenWrite(t, s)
	large, other := crawlOwn(t, l, s, "a.go"), crawlOwn(t, l, s, "b.go")
	addBlobs(t, l, large, files)
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	// What the engine cannot hold it spills, so one range fails only when it may not spill much either:
	// from 50 to 130 MB here (2026-12-30, 8 and 14 processors), when 16 ranges pass.
	little := func() { s.Limits.StageMemory, s.Limits.SpillMax = "80MB", "1MB" }
	list := func(stage string, repos ...string) ([]candidate, *steps) {
		t.Helper()
		s.Limits.StageMemory = stage
		l, err := lake.Open(t.Context(), s, lake.Read)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = l.Close() }()
		at := &steps{last: time.Now()}
		out, err := candidates(t.Context(), l, repos, false, at)
		if err != nil {
			t.Fatalf("stage memory %s: %v", stage, err)
		}
		return out, at
	}

	want, at := list("4GB", large)
	if len(want) != files+1 || at.ranges != 1 || at.oneRange != 0 {
		t.Fatalf("a lake that fits: %d candidates, %+v", len(want), at)
	}
	got, at := list("600MB", large)
	if !slices.Equal(got, want) || at.ranges != 1 || at.oneRange == 0 || at.oneRangeFailed != nil {
		t.Errorf("one of two repositories: %d candidates, %+v; want the %d of one range", len(got), at, len(want))
	}
	little()
	got, at = list("80MB", large)
	if !slices.Equal(got, want) || !buildhealth.IsOutOfMemory(at.oneRangeFailed) || at.ranges < 2 {
		t.Errorf("not enough memory for one range: %d candidates, %+v; want the same %d from the ranges", len(got), at, len(want))
	}
	s.Limits.SpillMax = ""
	// Every repository named, or none: there is no part of the lake to try first.
	for _, repos := range [][]string{{large, other}, nil} {
		if got, at = list("600MB", repos...); len(got) != len(want)+1 || at.oneRange != 0 || at.ranges < 2 {
			t.Errorf("the whole lake, %d repositories named: %d candidates, %+v", len(repos), len(got), at)
		}
	}

	little()
	l, err := lake.Open(t.Context(), s, lake.Read)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	stage, err := query.OpenStage(t.Context(), l)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = stage.Close() }()
	e, err := query.Open(t.Context(), l)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = e.Close() }()
	failed := make(chan error, 1)
	go func() {
		_, err := listCandidates(t.Context(), stage, query.BlobBuckets(1), []string{large}, false)
		failed <- err
	}()
	const count = "SELECT count(*) FROM blobs WHERE blob_oid > ''"
	for answers := 0; ; answers++ {
		select {
		case err := <-failed:
			if !buildhealth.IsOutOfMemory(err) || answers == 0 {
				t.Errorf("one range with little memory: %v, with %d answers beside it; want out of memory and some", err, answers)
			}
			if _, err := stage.SQL(t.Context(), count); err != nil {
				t.Errorf("the engine after it had no memory left: %v", err)
			}
			return
		default:
			if _, err := e.SQL(t.Context(), count); err != nil {
				t.Fatalf("the engine of the queries, beside one with no memory left: %v", err)
			}
		}
	}
}

// Nothing of a failed try stays, the ranges follow it unless the run was cancelled, and a fault that stays is
// the ranges' own.
func TestOneRangeFirstFailure(t *testing.T) {
	lack, other := errors.New("Out of Memory Error: failed to allocate"), errors.New("IO Error: no such file")
	stopped, stop := context.WithCancel(t.Context())
	stop()
	row := func(id string) []candidate { return []candidate{{oid: git.OID(id)}} }
	for _, c := range []struct {
		name  string
		ctx   context.Context
		err   error // of the one range
		all   error // of the ranges
		calls int
		want  error
	}{
		{"no memory left", t.Context(), lack, nil, 2, nil},
		{"no room to spill", t.Context(), other, nil, 2, nil},
		{"a fault that stays", t.Context(), lack, other, 2, other},
		{"cancelled", stopped, lack, nil, 1, lack},
	} {
		calls := 0
		out, err := oneRangeFirst(c.ctx, query.BlobBuckets(4), true, &steps{last: time.Now()}, func(ranges []query.BlobRange) ([]candidate, error) {
			if calls++; len(ranges) == 1 {
				return row("half"), c.err // the rows that came before the failure
			}
			if c.all != nil {
				return nil, c.all
			}
			return row("whole"), nil
		})
		if calls != c.calls || !errors.Is(err, c.want) {
			t.Errorf("%s: %d lists, %v; want %d, %v", c.name, calls, err, c.calls, c.want)
		}
		if c.want == nil && !slices.Equal(out, row("whole")) || c.want != nil && out != nil {
			t.Errorf("%s: candidates %v", c.name, out)
		}
	}
}
