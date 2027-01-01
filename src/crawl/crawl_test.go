package crawl

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/inorbithr/ahto/src/git"
	"github.com/inorbithr/ahto/src/git/gittest"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/lake/laketest"
)

func testSettings(t *testing.T) lake.Settings {
	t.Helper()
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	return s
}

// crawlOnce opens the lake for writing, crawls src and closes the lake.
func crawlOnce(t *testing.T, s lake.Settings, src string, o Options) Result {
	t.Helper()
	l := laketest.OpenWrite(t, s)
	defer func() { _ = l.Close() }()
	in, err := ResolveInputs(s, []string{src})
	if err != nil {
		t.Fatal(err)
	}
	res, err := Crawl(t.Context(), l, in[0], o)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func rows[T any](t *testing.T, s lake.Settings, table string) []T {
	t.Helper()
	l, err := lake.Open(t.Context(), s, lake.Read)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	out, err := lake.ReadTable[T](l, table)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// fixture is a repository with a file, an executable, a symlink, a subdirectory, a binary
// blob, an annotated tag and a second branch.
func fixture(t *testing.T) string {
	t.Helper()
	dir := gittest.Init(t)
	gittest.Commit(t, dir, "README.md", "hello\nworld", "first")
	if err := os.WriteFile(filepath.Join(dir, "run.sh"), []byte("#!/bin/sh\n"), 0o755); err != nil { //nolint:gosec // an executable fixture file
		t.Fatal(err)
	}
	if err := os.Symlink("README.md", filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "data.bin"), []byte{1, 0, 2}, 0o600); err != nil {
		t.Fatal(err)
	}
	gittest.Git(t, dir, "add", "--", "run.sh", "link", "data.bin")
	gittest.Git(t, dir, "commit", "-q", "-m", "second")
	gittest.Commit(t, dir, "sub/a.txt", "a\n", "third")
	gittest.Git(t, dir, "tag", "-a", "-m", "release one", "v1")
	gittest.Git(t, dir, "branch", "dev", "HEAD~1")
	return dir
}

func TestCrawlFixture(t *testing.T) {
	src := fixture(t)
	s := testSettings(t)
	res := crawlOnce(t, s, src, Options{Selection: Selection{AllBranches: true, Tags: []string{"*"}}})
	if res.Status != StatusPublished || res.NewCommits != 3 || res.NewTags != 1 || res.RefsSelected != 3 {
		t.Fatalf("result %+v", res)
	}
	if res.NewBlobs != 5 { // README.md, run.sh, link, data.bin, sub/a.txt
		t.Fatalf("new blobs %d, want 5", res.NewBlobs)
	}
	kinds := map[string]string{}
	for _, e := range rows[lake.TreeEntryRow](t, s, lake.TableTreeEntries) {
		kinds[*e.Name] = e.Kind + " " + e.Mode
	}
	want := map[string]string{"README.md": "file 100644", "run.sh": "exec 100755", "link": "symlink 120000",
		"data.bin": "file 100644", "sub": "tree 040000", "a.txt": "file 100644"}
	for k, v := range want {
		if kinds[k] != v {
			t.Errorf("entry %s: %q, want %q", k, kinds[k], v)
		}
	}
	for _, b := range rows[lake.BlobRow](t, s, lake.TableBlobs) {
		if !b.Scanned || b.IsBinary == nil {
			t.Fatalf("blob %+v not scanned", b)
		}
		if b.Size == 3 && (!*b.IsBinary || b.LineCount != nil) {
			t.Errorf("data.bin: binary %v lines %v", *b.IsBinary, b.LineCount)
		}
		if b.Size == 11 && (*b.IsBinary || *b.LineCount != 2) { // "hello\nworld"
			t.Errorf("README.md: binary %v lines %d", *b.IsBinary, *b.LineCount)
		}
	}
	tags := rows[lake.TagRow](t, s, lake.TableTags)
	if len(tags) != 1 || *tags[0].Name != "v1" || tags[0].TargetType != "commit" {
		t.Fatalf("tags %+v", tags)
	}
	if rc := rows[lake.RepoCommitRow](t, s, lake.TableRepoCommits); len(rc) != 3 {
		t.Fatalf("repo_commits %d rows, want 3", len(rc))
	}
	snaps := rows[lake.SnapshotRow](t, s, lake.TableSnapshots)
	if len(snaps) != 1 || snaps[0].HeadState != "normal" || *snaps[0].HeadTarget != "refs/heads/main" {
		t.Fatalf("snapshots %+v", snaps)
	}
	if ups := rows[lake.RefUpdateRow](t, s, lake.TableRefUpdates); len(ups) != 3 || ups[0].Kind != "created" {
		t.Fatalf("ref_updates %+v", ups)
	}
}

func TestCrawlIdempotent(t *testing.T) {
	src := fixture(t)
	s := testSettings(t)
	first := crawlOnce(t, s, src, Options{})
	second := crawlOnce(t, s, src, Options{})
	if second.Status != StatusUnchanged || second.SnapshotID != first.SnapshotID || second.RepoID != first.RepoID {
		t.Fatalf("second crawl %+v, first %+v", second, first)
	}
	if n := len(rows[lake.CommitRow](t, s, lake.TableCommits)); n != 3 {
		t.Fatalf("commits %d after two crawls, want 3", n)
	}
	if n := len(rows[lake.CrawlRunRow](t, s, lake.TableCrawlRuns)); n != 2 {
		t.Fatalf("crawl_runs %d, want 2", n)
	}
	if n := len(rows[lake.RepositoryRow](t, s, lake.TableRepositories)); n != 1 {
		t.Fatalf("repositories %d, want 1", n)
	}
}

func oids[T any](t *testing.T, s lake.Settings, table string, id func(T) string) []string {
	t.Helper()
	var out []string
	for _, r := range rows[T](t, s, table) {
		out = append(out, id(r))
	}
	slices.Sort(out)
	return out
}

func TestIncrementalEqualsFull(t *testing.T) {
	src := fixture(t)
	inc := testSettings(t)
	crawlOnce(t, inc, src, Options{})
	gittest.Commit(t, src, "sub/b.txt", "b\n", "fourth")
	gittest.Commit(t, src, "README.md", "changed\n", "fifth")
	res := crawlOnce(t, inc, src, Options{})
	if res.NewCommits != 2 {
		t.Fatalf("incremental crawl: %+v", res)
	}
	full := testSettings(t)
	crawlOnce(t, full, src, Options{})
	for _, table := range []string{lake.TableCommits, lake.TableTrees, lake.TableBlobs, lake.TableRepoCommits} {
		var a, b []string
		switch table {
		case lake.TableCommits:
			a = oids(t, inc, table, func(r lake.CommitRow) string { return r.CommitOID })
			b = oids(t, full, table, func(r lake.CommitRow) string { return r.CommitOID })
		case lake.TableTrees:
			a = oids(t, inc, table, func(r lake.TreeRow) string { return r.TreeOID })
			b = oids(t, full, table, func(r lake.TreeRow) string { return r.TreeOID })
		case lake.TableBlobs:
			a = oids(t, inc, table, func(r lake.BlobRow) string { return r.BlobOID })
			b = oids(t, full, table, func(r lake.BlobRow) string { return r.BlobOID })
		case lake.TableRepoCommits:
			a = oids(t, inc, table, func(r lake.RepoCommitRow) string { return r.CommitOID })
			b = oids(t, full, table, func(r lake.RepoCommitRow) string { return r.CommitOID })
		}
		if !slices.Equal(a, b) {
			t.Errorf("%s: incremental %d rows, full %d rows", table, len(a), len(b))
		}
	}
}

func TestForcePush(t *testing.T) {
	src := fixture(t)
	s := testSettings(t)
	crawlOnce(t, s, src, Options{})
	old := gittest.Git(t, src, "rev-parse", "HEAD")
	gittest.Git(t, src, "reset", "-q", "--hard", "HEAD~1")
	gittest.Commit(t, src, "other.txt", "x\n", "rewritten")
	res := crawlOnce(t, s, src, Options{})
	if res.NewCommits != 1 {
		t.Fatalf("after force-push: %+v", res)
	}
	var kinds []string
	for _, u := range rows[lake.RefUpdateRow](t, s, lake.TableRefUpdates) {
		kinds = append(kinds, u.Name+" "+u.Kind)
	}
	if !slices.Contains(kinds, "refs/heads/main forced") {
		t.Fatalf("ref_updates %v", kinds)
	}
	// The force-pushed commit stays in the mirror under its keep ref.
	l, err := lake.Open(t.Context(), s, lake.Read)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	dir, err := l.MirrorDir(res.RepoID)
	if err != nil {
		t.Fatal(err)
	}
	if got := gittest.Git(t, dir, "rev-parse", git.KeepRef(git.OID(old))); got != old {
		t.Fatalf("keep ref %s, want %s", got, old)
	}
}

func TestEmptyRepository(t *testing.T) {
	src := gittest.Init(t)
	s := testSettings(t)
	res := crawlOnce(t, s, src, Options{})
	if res.Status != StatusPublished || res.RefsSelected != 0 || res.NewCommits != 0 {
		t.Fatalf("empty repository: %+v", res)
	}
	snaps := rows[lake.SnapshotRow](t, s, lake.TableSnapshots)
	if len(snaps) != 1 || snaps[0].RefCount != 0 || snaps[0].ObjectFormat != "sha1" {
		t.Fatalf("snapshots %+v", snaps)
	}
	if again := crawlOnce(t, s, src, Options{}); again.Status != StatusUnchanged {
		t.Fatalf("second crawl of the empty repository: %+v", again)
	}
}

func TestShallowThenFull(t *testing.T) {
	src := fixture(t)
	s := testSettings(t)
	// A file:// URL, so the fetch honours --depth.
	url := "file://" + src
	res := crawlOnce(t, s, url, Options{Depth: 1})
	if res.NewCommits != 1 {
		t.Fatalf("depth 1: %+v", res)
	}
	rc := rows[lake.RepoCommitRow](t, s, lake.TableRepoCommits)
	if len(rc) != 1 || !rc[0].Shallow {
		t.Fatalf("repo_commits after depth 1: %+v", rc)
	}
	res = crawlOnce(t, s, url, Options{})
	if res.Status != StatusPublished || res.NewCommits != 2 {
		t.Fatalf("full after shallow: %+v", res)
	}
	shallow := map[string]bool{}
	for _, r := range rows[lake.RepoCommitRow](t, s, lake.TableRepoCommits) {
		shallow[r.CommitOID] = r.Shallow // later rows win; files are in publish order
	}
	for id, sh := range shallow {
		if sh {
			t.Errorf("commit %s still shallow after the full crawl", id)
		}
	}
	if len(shallow) != 3 {
		t.Fatalf("%d commits, want 3", len(shallow))
	}
}

// TestMirrorHead: the mirror's HEAD is the default branch's tip, so a tool that asks git for
// HEAD in the mirror gets it (issue 1122), after a crawl and after an unchanged crawl of a
// mirror made before HEAD was set.
func TestMirrorHead(t *testing.T) {
	src := fixture(t)
	s := testSettings(t)
	res := crawlOnce(t, s, src, Options{})
	l := laketest.OpenWrite(t, s)
	mirror, err := l.MirrorDir(res.RepoID)
	_ = l.Close()
	if err != nil {
		t.Fatal(err)
	}
	want := gittest.Git(t, src, "rev-parse", "HEAD")
	if got := gittest.Git(t, mirror, "rev-parse", "HEAD"); got != want {
		t.Fatalf("mirror HEAD %q, want %q", got, want)
	}
	// A mirror from before: HEAD is an unborn branch. An unchanged crawl sets it.
	if err := os.WriteFile(filepath.Join(mirror, "HEAD"), []byte("ref: refs/heads/master\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if again := crawlOnce(t, s, src, Options{}); again.Status != StatusUnchanged {
		t.Fatalf("second crawl %+v", again)
	}
	if got := gittest.Git(t, mirror, "rev-parse", "HEAD"); got != want {
		t.Fatalf("mirror HEAD after an unchanged crawl %q, want %q", got, want)
	}
}

// TestCrawlLargeCommit: a commit too large to be held ends the crawl of its repository with the reason. Not parallel: it lowers
// the size.
func TestCrawlLargeCommit(t *testing.T) {
	before := largestObject
	largestObject = 10_000
	t.Cleanup(func() { largestObject = before })
	w := gittest.Init(t)
	gittest.Commit(t, w, "a.txt", "one\n", "small")
	s := testSettings(t)
	crawlOnce(t, s, w, Options{})
	head := gittest.Commit(t, w, "b.txt", "two\n", strings.Repeat("a line of the message\n", 1000))
	l := laketest.OpenWrite(t, s)
	defer func() { _ = l.Close() }()
	in, err := ResolveInputs(s, []string{w})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Crawl(t.Context(), l, in[0], Options{}); err == nil || !strings.Contains(err.Error(), "commit "+head+" has 22") {
		t.Errorf("a commit over the size: %v", err)
	}
}
