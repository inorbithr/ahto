package source

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rs/zerolog"

	sourcev1 "github.com/inorbithr/ahto/sdk/go/ahto/source/v1"
	"github.com/inorbithr/ahto/src/git"
	"github.com/inorbithr/ahto/src/git/gittest"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/query"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// GetFile on the generated repository of agenttools_bench_test.go: a hot file (the target's,
// changed by one commit in fifty) read with content and a range of lines. Every iteration
// asks for a different range, as an agent paging through a file does, so no call repeats
// an earlier request. Run with go test ./src/source -run '^$' -bench GetFile -benchtime 200x.

func getFileFixture(b testing.TB) (*Server, string, string) {
	b.Helper()
	srv, id := benchServer(b, benchRepo(b))
	return srv, id, benchTargetPath
}

// BenchmarkGetFile is one GetFile with a line range, each call a new range of the file.
func BenchmarkGetFile(b *testing.B) {
	srv, id, p := getFileFixture(b)
	ctx := b.Context()
	if _, err := srv.GetFile(ctx, &sourcev1.GetFileRequest{Repo: id, Path: p, Content: true}); err != nil { // warm the repo
		b.Fatal(err)
	}
	b.ResetTimer()
	for i := range b.N {
		s := int32(i%20 + 1) // the end changes every call, so no two requests are equal
		if _, err := srv.GetFile(ctx, &sourcev1.GetFileRequest{Repo: id, Path: p, StartLine: s, EndLine: s + 5 + int32(i)}); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkGetFileRangeFirst is the first read of some lines of a file, as an agent reading
// code asks it: each iteration reads lines 1 to 10 of a file no call has read, so nothing of
// it is in the cache. Run with -benchtime 99x (the repository has 100 files; the first warms
// the repository).
func BenchmarkGetFileRangeFirst(b *testing.B) {
	srv, id, p := getFileFixture(b)
	ctx := b.Context()
	if _, err := srv.GetFile(ctx, &sourcev1.GetFileRequest{Repo: id, Path: p, Content: true}); err != nil { // warm the repo
		b.Fatal(err)
	}
	b.ResetTimer()
	for i := range b.N {
		j := (i + 1) % (benchPkgs * benchFiles)
		path := fmt.Sprintf("p%d/f%d.go", j/benchFiles, j%benchFiles)
		if _, err := srv.GetFile(ctx, &sourcev1.GetFileRequest{Repo: id, Path: path, StartLine: 1, EndLine: 10}); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkGetFilePastEnd is a start_line past the last line, which GetFile refuses.
func BenchmarkGetFilePastEnd(b *testing.B) {
	srv, id, p := getFileFixture(b)
	ctx := b.Context()
	if _, err := srv.GetFile(ctx, &sourcev1.GetFileRequest{Repo: id, Path: p, Content: true}); err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for i := range b.N {
		if _, err := srv.GetFile(ctx, &sourcev1.GetFileRequest{Repo: id, Path: p, StartLine: int32(10000 + i)}); err == nil {
			b.Fatal("want an error")
		}
	}
}

// BenchmarkGetFileManifest is a file whose packages GetFile counts too.
func BenchmarkGetFileManifest(b *testing.B) {
	srv, id, _ := getFileFixture(b)
	ctx := b.Context()
	b.ReportAllocs()
	for b.Loop() {
		if f, err := srv.GetFile(ctx, &sourcev1.GetFileRequest{Repo: id, Path: "go.mod", Content: true}); err != nil || f.GetManifest() == nil {
			b.Fatal(f.GetManifest(), err)
		}
	}
}

// TestGetFileBreakdown times the parts of one cold GetFile: query.Repo.File (owners and
// co-changes), Logins, the blob and fileText, and manifestCounts.
func TestGetFileBreakdown(t *testing.T) {
	if testing.Short() {
		t.Skip("timing")
	}
	srv, id, p := getFileFixture(t)
	ctx := t.Context()
	if _, err := srv.GetFile(ctx, &sourcev1.GetFileRequest{Repo: id, Path: p, Content: true}); err != nil {
		t.Fatal(err)
	}
	st, release, err := srv.acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	r, err := st.repo(id)
	if err != nil {
		t.Fatal(err)
	}
	commit, err := commitArg(ctx, r, "")
	if err != nil {
		t.Fatal(err)
	}
	const n = 20
	avg := func(f func()) time.Duration {
		t0 := time.Now()
		for range n {
			f()
		}
		return time.Since(t0) / n
	}
	tFile := avg(func() { _, _ = r.File(ctx, commit, p) })
	tLogins := avg(func() { _, _ = r.Logins(ctx) })
	f, _ := r.File(ctx, commit, p)
	var data []byte
	tBlob := avg(func() { data, _ = srv.blob(ctx, id, git.OID(f.Entry.OID)) })
	tText := avg(func() { fileText(data, 3, 9, nil) })
	req := &sourcev1.GetFileRequest{Repo: id, Path: "go.mod", Content: true}
	gm, _ := srv.GetFile(ctx, req)
	tManifest := avg(func() { srv.manifestCounts(ctx, req, string(commit), gm.GetEntry().GetOid(), []byte(gm.GetText())) })
	tNonManifest := avg(func() {
		srv.manifestCounts(ctx, &sourcev1.GetFileRequest{Repo: id, Path: p}, string(commit), f.Entry.OID, data)
	})
	seq := 0
	tTotal := avg(func() {
		seq++
		_, _ = srv.GetFile(ctx, &sourcev1.GetFileRequest{Repo: id, Path: p, StartLine: int32(seq), EndLine: int32(seq + 5)})
	})
	t0 := time.Now()
	_, err = srv.GetFile(ctx, &sourcev1.GetFileRequest{Repo: id, Path: p, StartLine: 99999, EndLine: 100000})
	tPast := time.Since(t0)
	t.Logf("r.File %v | Logins %v | blob %v | fileText %v | manifestCounts(go.mod) %v | manifestCounts(non-manifest) %v | GetFile(range, new each call) %v | GetFile past end, first %v (%v)",
		tFile, tLogins, tBlob, tText, tManifest, tNonManifest, tTotal, tPast, err)
}

// TestGetFileRangesShareOneAnswer reads one file whole, by ranges and past its end, and
// checks that the entry with its owners and co-changes was computed once: the cache holds
// one GetFile answer, not one per content, start_line and end_line, and a refused call
// leaves the answers of the others as they were. The ranges answer the same entry without
// the owners and co-changes, from one entry answer of their own.
func TestGetFileRangesShareOneAnswer(t *testing.T) {
	f := serve(t, fixture(t))
	ctx := t.Context()
	reqs := []*sourcev1.GetFileRequest{
		{Path: "README.md"}, {Path: "README.md", Content: true},
		{Path: "README.md", StartLine: 1, EndLine: 1}, {Path: "README.md", StartLine: 1, EndLine: 2},
		{Path: "README.md", StartLine: 99, EndLine: 100}, // past the end: refused
	}
	var first *sourcev1.GetFileResponse
	for _, req := range reqs {
		got, err := f.srv.GetFile(ctx, req)
		if req.GetStartLine() == 99 {
			if err == nil {
				t.Fatal("a start_line past the end was answered")
			}
			continue
		}
		if err != nil {
			t.Fatalf("GetFile %v: %v", req, err)
		}
		if first == nil {
			first = got
		}
		if got.GetEntry().GetOid() != first.GetEntry().GetOid() || got.GetCommit() != first.GetCommit() {
			t.Errorf("GetFile %v: the entry differs from the first read:\n got %v\nwant %v", req, got, first)
		}
		if ranged := req.GetStartLine() > 0 || req.GetEndLine() > 0; ranged {
			if len(got.GetOwners())+len(got.GetCoChanges()) > 0 {
				t.Errorf("GetFile %v: a range answered owners or co-changes: %v", req, got)
			}
		} else if len(got.GetOwners()) != len(first.GetOwners()) || len(got.GetCoChanges()) != len(first.GetCoChanges()) {
			t.Errorf("GetFile %v: owners or co-changes differ from the first read:\n got %v\nwant %v", req, got, first)
		}
	}
	st, release, err := f.srv.acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	n, entries := 0, 0
	st.cache.c.Oldest(func(k string, _ any) bool {
		if strings.HasPrefix(k, "GetFile\x00") {
			n++
		}
		if strings.HasPrefix(k, "GetFileEntry\x00") {
			entries++
		}
		return true
	})
	if n != 1 || entries != 1 {
		t.Errorf("the cache holds %d GetFile and %d entry answers for one file, want 1 and 1", n, entries)
	}
}

// TestGetFileRangeSkipsOwners: a range of lines read first, on a server that has answered
// nothing, answers the entry and the lines without reading the owners and co-changes, which
// were about half of such an answer (Study 0009). A whole read still answers them.
func TestGetFileRangeSkipsOwners(t *testing.T) {
	f := serve(t, fixture(t))
	ctx := t.Context()
	repos, err := f.srv.ListRepositories(ctx, &sourcev1.ListRepositoriesRequest{})
	if err != nil {
		t.Fatal(err)
	}
	req := &sourcev1.GetFileRequest{Repo: repos.GetRepositories()[0].GetId(), Path: "README.md", StartLine: 1, EndLine: 1}
	got, err := f.srv.GetFile(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	if got.GetText() == "" || got.GetEntry().GetOid() == "" || got.GetRawUrl() == "" {
		t.Errorf("a range answered no text, entry or raw_url: %v", got)
	}
	if len(got.GetOwners())+len(got.GetCoChanges()) > 0 {
		t.Errorf("a range answered owners or co-changes: %v", got)
	}
	tr := &callTrace{method: "GetFile", start: time.Now(), file: &query.FileTimings{}}
	if _, err := f.srv.file(ctx, &sourcev1.GetFileRequest{Repo: req.Repo, Path: "docs/guide.md"}, tr, nil, true); err != nil {
		t.Fatal(err)
	}
	if tr.file.Owners != 0 || tr.file.CoChanges != 0 {
		t.Errorf("an entry-only read timed owners %v and co-changes %v", tr.file.Owners, tr.file.CoChanges)
	}
	whole, err := f.srv.GetFile(ctx, &sourcev1.GetFileRequest{Repo: req.Repo, Path: "README.md"})
	if err != nil {
		t.Fatal(err)
	}
	if len(whole.GetOwners()) == 0 {
		t.Errorf("a whole read answered no owners: %v", whole)
	}
}

// coldLake is the settings of a lake with the bench repository crawled and parsed, for the
// benchmarks that start a server on it per iteration.
func coldLake(b *testing.B) lake.Settings {
	b.Helper()
	w := benchRepo(b)
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(b.TempDir(), "lake")
	crawlParsed(b, s, w)
	return s
}

// BenchmarkGetFileCold is the first get_file of a path on a gateway that has served nothing
// (a new snapshot state, the case that follows each manifest a busy gateway installs). It
// reports the phases File spent its time in (issue 348) and, as past-end, the first call that
// asks for a line past the end of the file, which is refused.
func BenchmarkGetFileCold(b *testing.B) {
	s := coldLake(b)
	for _, arm := range []struct {
		name  string
		start int32
	}{{"whole", 0}, {"past-end", 1 << 20}} {
		b.Run(arm.name, func(b *testing.B) {
			var look, ents, own, co time.Duration
			var d time.Duration
			for range b.N {
				b.StopTimer()
				srv, err := New(s, "bench", zerolog.Nop())
				if err != nil {
					b.Fatal(err)
				}
				srv.Start()
				<-srv.Warmed() // Start gates a cold repository (#1422); the bench reads once the heads are in
				repos, err := srv.ListRepositories(b.Context(), &sourcev1.ListRepositoriesRequest{})
				if err != nil {
					b.Fatal(err)
				}
				req := &sourcev1.GetFileRequest{Repo: repos.GetRepositories()[0].GetId(), Path: benchTargetPath, StartLine: arm.start}
				tr := &callTrace{method: "GetFile", start: time.Now(), file: &query.FileTimings{}}
				b.StartTimer()
				t := time.Now()
				_, err = srv.GetFile(b.Context(), req)
				d += time.Since(t)
				b.StopTimer()
				if (arm.start > 0) != (err != nil) {
					b.Fatalf("start %d: %v", arm.start, err)
				}
				// The phases come from a second cold state: Timed on the same repo again would hit the cache.
				srv2, _ := New(s, "bench", zerolog.Nop())
				srv2.Start()
				<-srv2.Warmed() // Start gates a cold repository (#1422); the bench reads once the heads are in
				req2 := &sourcev1.GetFileRequest{Repo: req.Repo, Path: benchTargetPath}
				_, _ = srv2.file(b.Context(), req2, tr, nil, false)
				ft := tr.file
				look += ft.Lookup
				ents += ft.Entries
				own += ft.Owners
				co += ft.CoChanges
				_ = srv.Close()
				_ = srv2.Close()
			}
			n := float64(b.N)
			b.ReportMetric(float64(d)/n, "call-ns")
			b.ReportMetric(float64(look)/n, "lookup-ns")
			b.ReportMetric(float64(ents)/n, "entries-ns")
			b.ReportMetric(float64(own)/n, "owners-ns")
			b.ReportMetric(float64(co)/n, "cochanges-ns")
		})
	}
}

// TestGetFileSurvivesANewManifest: a manifest that leaves the repository's snapshot as it was
// (a crawl or a sync of another repository) starts a new state with a cold cache, and the
// file answer is still the one computed before. A crawl that makes a new snapshot reads it
// again (issue 348, ADR 0041).
func TestGetFileSurvivesANewManifest(t *testing.T) {
	f := serve(t, fixture(t))
	ctx := t.Context()
	repos, err := f.srv.ListRepositories(ctx, &sourcev1.ListRepositoriesRequest{})
	if err != nil {
		t.Fatal(err)
	}
	req := &sourcev1.GetFileRequest{Repo: repos.GetRepositories()[0].GetId(), Path: "README.md"}
	first, err := f.srv.file(ctx, req, nil, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	req.Commit = first.GetCommit()
	before := f.srv.peek()

	other := gittest.Init(t)
	gittest.Commit(t, other, "o.txt", "other\n", "other")
	gittest.Git(t, other, "tag", "v1")
	crawlInto(t, f.s, other, true)
	if err := f.srv.refresh(ctx); err != nil {
		t.Fatal(err)
	}
	if f.srv.peek() == before {
		t.Fatal("the crawl of another repository made no new manifest")
	}
	again, err := f.srv.file(ctx, req, nil, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	if again != first {
		t.Error("a new manifest on the same snapshot read the file again")
	}

	gittest.Commit(t, f.w, "new.txt", "new\n", "new")
	crawlInto(t, f.s, f.w, true)
	if err := f.srv.refresh(ctx); err != nil {
		t.Fatal(err)
	}
	next, err := f.srv.file(ctx, req, nil, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	if next == first {
		t.Error("a new snapshot was answered from the old one")
	}
}

// TestGetFilePastEndSkipsOwners: a start_line past the end is refused from the entry, before
// the owners and co-changes are read, and a gate that refuses stops FileTimed there.
func TestGetFilePastEndSkipsOwners(t *testing.T) {
	f := serve(t, fixture(t))
	ctx := t.Context()
	repos, err := f.srv.ListRepositories(ctx, &sourcev1.ListRepositoriesRequest{})
	if err != nil {
		t.Fatal(err)
	}
	tr := &callTrace{method: "GetFile", start: time.Now(), file: &query.FileTimings{}}
	req := &sourcev1.GetFileRequest{Repo: repos.GetRepositories()[0].GetId(), Path: "README.md", StartLine: 99}
	if _, err := f.srv.file(ctx, req, tr, func(query.Entry) error { return status.Error(codes.InvalidArgument, "past") }, false); err == nil {
		t.Fatal("the gate's refusal was not returned")
	}
	if tr.file.Owners != 0 || tr.file.CoChanges != 0 {
		t.Errorf("a refused call read owners %v and co-changes %v", tr.file.Owners, tr.file.CoChanges)
	}
	if _, err := f.srv.GetFile(ctx, req); status.Code(err) != codes.InvalidArgument {
		t.Errorf("GetFile past the end: %v", err)
	}
	tr = &callTrace{method: "GetFile", start: time.Now(), file: &query.FileTimings{}}
	if _, err := f.srv.file(ctx, &sourcev1.GetFileRequest{Repo: req.Repo, Path: "README.md"}, tr, nil, false); err != nil {
		t.Fatal(err)
	}
	if tr.file.Owners == 0 && tr.file.CoChanges == 0 {
		t.Error("an answered call timed no owners or co-changes")
	}
}

// TestLoginsOf: a file answer is kept across manifests by the author_logins files, which a
// sync changes without a new snapshot.
func TestLoginsOf(t *testing.T) {
	m := lake.Manifest{Tables: map[string][]lake.File{lake.TableAuthorLogins: {{Path: "l1"}}, "commits": {{Path: "c1"}}}}
	base := loginsOf(m)
	m.Tables["commits"] = append(m.Tables["commits"], lake.File{Path: "c2"})
	if loginsOf(m) != base {
		t.Error("a new commits file changed the logins key")
	}
	m.Tables[lake.TableAuthorLogins] = append(m.Tables[lake.TableAuthorLogins], lake.File{Path: "l2"})
	if loginsOf(m) == base {
		t.Error("a new author_logins file kept the logins key")
	}
}

// BenchmarkGetFileNewManifest is a get_file whose manifest changed since the same file was
// last read (another repository was crawled): the state is new and its cache cold, so
// without the cross-manifest answer it costs what BenchmarkGetFileCold/whole does.
func BenchmarkGetFileNewManifest(b *testing.B) {
	s := coldLake(b)
	srv, err := New(s, "bench", zerolog.Nop())
	if err != nil {
		b.Fatal(err)
	}
	srv.Start()
	<-srv.Warmed() // Start gates a cold repository (#1422); the bench reads once the heads are in
	defer func() { _ = srv.Close() }()
	repos, err := srv.ListRepositories(b.Context(), &sourcev1.ListRepositoriesRequest{})
	if err != nil {
		b.Fatal(err)
	}
	req := &sourcev1.GetFileRequest{Repo: repos.GetRepositories()[0].GetId(), Path: benchTargetPath}
	if _, err := srv.GetFile(b.Context(), req); err != nil {
		b.Fatal(err)
	}
	var d time.Duration
	for range b.N {
		b.StopTimer()
		other := gittest.Init(b)
		gittest.Commit(b, other, "o.txt", "other\n", "other")
		gittest.Git(b, other, "tag", "v1")
		crawlInto(b, s, other, true)
		if err := srv.refresh(b.Context()); err != nil {
			b.Fatal(err)
		}
		b.StartTimer()
		t := time.Now()
		if _, err := srv.GetFile(b.Context(), req); err != nil {
			b.Fatal(err)
		}
		d += time.Since(t)
	}
	b.ReportMetric(float64(d)/float64(b.N), "call-ns")
}

// BenchmarkGetFileColdRace is the first get_file with a path and no repository on a gateway
// that has just started, so the read races the warm-up: it never waits for the head file
// index, it takes ResolveHeads and the batched walk until the index is there. "named" gives
// the repository, as BenchmarkGetFileCold does.
func BenchmarkGetFileColdRace(b *testing.B) {
	s := coldLake(b)
	for _, named := range []bool{false, true} {
		name := "path-only"
		if named {
			name = "named"
		}
		b.Run(name, func(b *testing.B) {
			var d time.Duration
			for range b.N {
				b.StopTimer()
				srv, err := New(s, "bench", zerolog.Nop())
				if err != nil {
					b.Fatal(err)
				}
				req := &sourcev1.GetFileRequest{Path: benchTargetPath}
				if named {
					repos, err := srv.ListRepositories(b.Context(), &sourcev1.ListRepositoriesRequest{})
					if err != nil {
						b.Fatal(err)
					}
					req.Repo = repos.GetRepositories()[0].GetId()
				}
				srv.Start()
				<-srv.Warmed() // Start gates a cold repository (#1422): a read no longer races the head load
				b.StartTimer()
				t := time.Now()
				_, err = srv.GetFile(b.Context(), req)
				d += time.Since(t)
				b.StopTimer()
				if err != nil {
					b.Fatal(err)
				}
				_ = srv.Close()
			}
			b.ReportMetric(float64(d)/float64(b.N), "call-ns")
		})
	}
}
