package source

import (
	"strings"
	"testing"
	"time"

	sourcev1 "github.com/inorbithr/ahto/sdk/go/ahto/source/v1"
	"github.com/inorbithr/ahto/src/git"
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
	tText := avg(func() { fileText(data, 3, 9) })
	req := &sourcev1.GetFileRequest{Repo: id, Path: "go.mod", Content: true}
	gm, _ := srv.GetFile(ctx, req)
	tManifest := avg(func() { srv.manifestCounts(ctx, req, string(commit), []byte(gm.GetText())) })
	tNonManifest := avg(func() { srv.manifestCounts(ctx, &sourcev1.GetFileRequest{Repo: id, Path: p}, string(commit), data) })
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
// leaves the answers of the others as they were.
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
		if got.GetEntry().GetOid() != first.GetEntry().GetOid() || len(got.GetOwners()) != len(first.GetOwners()) ||
			len(got.GetCoChanges()) != len(first.GetCoChanges()) || got.GetCommit() != first.GetCommit() {
			t.Errorf("GetFile %v: entry, owners or co-changes differ from the first read:\n got %v\nwant %v", req, got, first)
		}
	}
	st, release, err := f.srv.acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	n := 0
	st.cache.c.Oldest(func(k string, _ any) bool {
		if strings.HasPrefix(k, "GetFile\x00") {
			n++
		}
		return true
	})
	if n != 1 {
		t.Errorf("the cache holds %d GetFile answers for one file, want 1", n)
	}
}
