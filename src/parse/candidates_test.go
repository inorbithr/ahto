package parse

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/inorbithr/ahto/src/crawl"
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

	cands, err := candidates(t.Context(), l, nil, false)
	if err != nil || len(cands) != 2 {
		t.Fatalf("before any parse: %d candidates, %v; want the 2 blobs of repository A", len(cands), err)
	}
	if _, err := Run(t.Context(), l, RunOptions{}); err != nil {
		t.Fatal(err)
	}
	crawlRepo(map[string]string{"c.go": "package c\n\nfunc C() {}\n", "d.go": "package c\n\nfunc D() {}\n", "e.go": "package a\n\nfunc A() {}\n"})

	cands, err = candidates(t.Context(), l, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(cands) != 2 { // e.go is A's blob again: the same id, parsed already
		t.Fatalf("after crawling repository B: %d candidates %v; want only B's 2 new blobs", len(cands), cands)
	}
	all, err := candidates(t.Context(), l, nil, true)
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

	cands, err := candidates(t.Context(), l, []string{small}, false)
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
