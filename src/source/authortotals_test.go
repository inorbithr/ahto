package source

import (
	"bytes"
	"fmt"
	"os/exec"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	sourcev1 "github.com/inorbithr/ahto/sdk/go/ahto/source/v1"
	"github.com/inorbithr/ahto/src/git/gittest"
)

// TestListAuthorsActive: active_since answers, with the total and in the same call, how many
// authors have a commit at or after the moment, the number a since window lists, whatever the
// limit, at each author's last change and a second either side of it, for a path as well.
func TestListAuthorsActive(t *testing.T) {
	f := coldServer(t, fixture(t))
	ctx := t.Context()
	_, r := f.onlyRepo(t)
	id := r.Row.RepoID
	all, err := f.srv.ListAuthors(ctx, &sourcev1.ListAuthorsRequest{Repo: id})
	if err != nil {
		t.Fatal(err)
	}
	if all.GetActive() != 0 {
		t.Errorf("without active_since, active = %d, want 0", all.GetActive())
	}
	var moments []time.Time
	for _, a := range all.GetAuthors() {
		l := a.GetLastTime().AsTime()
		moments = append(moments, l.Add(-time.Second), l, l.Add(time.Second))
	}
	moments = append(moments, time.Unix(0, 0), time.Now().AddDate(1, 0, 0))
	for _, path := range []string{"", "src"} {
		for _, m := range moments {
			want, err := f.srv.ListAuthors(ctx, &sourcev1.ListAuthorsRequest{Repo: id, Path: path, Since: timestamppb.New(m)})
			if err != nil {
				t.Fatal(err)
			}
			full, err := f.srv.ListAuthors(ctx, &sourcev1.ListAuthorsRequest{Repo: id, Path: path})
			if err != nil {
				t.Fatal(err)
			}
			got, err := f.srv.ListAuthors(ctx, &sourcev1.ListAuthorsRequest{Repo: id, Path: path, Limit: 1, ActiveSince: timestamppb.New(m)})
			if err != nil {
				t.Fatal(err)
			}
			if got.GetActive() != want.GetTotal() || got.GetTotal() != full.GetTotal() || len(got.GetAuthors()) > 1 {
				t.Errorf("path %q since %s: active %d total %d (%d authors), want active %d total %d, one author",
					path, m.Format(time.RFC3339), got.GetActive(), got.GetTotal(), len(got.GetAuthors()), want.GetTotal(), full.GetTotal())
			}
		}
	}
	_, err = f.srv.ListAuthors(ctx, &sourcev1.ListAuthorsRequest{Repo: id, ActiveSince: &timestamppb.Timestamp{Seconds: 1 << 60}})
	if status.Code(err) != codes.InvalidArgument {
		t.Errorf("an invalid active_since answered %v, want InvalidArgument", err)
	}
}

// BenchmarkListAuthorsTotals is what Home asks of a repository with many authors (benchAuthors,
// one commit each): the totals (the first eight authors, the total, the active count) as the
// web UI asked before (two calls, the second a since window with one author) and as it asks
// now (one call with active_since), against listing every author. Each call has a key no
// earlier call had, so the answer cache never serves it.
func BenchmarkListAuthorsTotals(b *testing.B) {
	srv, id := benchServer(b, benchAuthorsRepo(b))
	ctx := b.Context()
	base := time.Unix(benchAuthorsT0+benchAuthors*60/2, 0)
	next := 0 // one count across runs and arms, so no two calls share a key
	ask := func(b *testing.B, req func(i int) *sourcev1.ListAuthorsRequest) {
		b.ReportAllocs()
		for range b.N {
			next++
			if _, err := srv.ListAuthors(ctx, req(next)); err != nil {
				b.Fatal(err)
			}
		}
	}
	at := func(i int) *timestamppb.Timestamp { return timestamppb.New(base.Add(time.Duration(i) * time.Second)) }
	b.Run("every_author", func(b *testing.B) {
		ask(b, func(i int) *sourcev1.ListAuthorsRequest {
			return &sourcev1.ListAuthorsRequest{Repo: id, Until: timestamppb.New(time.Unix(benchAuthorsT0+1<<30, 0).Add(time.Duration(i) * time.Second))}
		})
	})
	b.Run("two_calls_before", func(b *testing.B) {
		ask(b, func(i int) *sourcev1.ListAuthorsRequest {
			if i%2 == 0 {
				return &sourcev1.ListAuthorsRequest{Repo: id, Limit: 8, Until: at(i)}
			}
			return &sourcev1.ListAuthorsRequest{Repo: id, Limit: 1, Since: at(i)}
		})
		b.ReportMetric(2, "calls/home")
	})
	b.Run("one_call_after", func(b *testing.B) {
		ask(b, func(i int) *sourcev1.ListAuthorsRequest {
			return &sourcev1.ListAuthorsRequest{Repo: id, Limit: 8, ActiveSince: at(i)}
		})
		b.ReportMetric(1, "calls/home")
	})
}

const (
	benchAuthors   = 5000       // authors of benchAuthorsRepo, one commit each
	benchAuthorsT0 = 1767225600 // the first commit's author time
)

// benchAuthorsRepo writes a repository of benchAuthors authors with git fast-import.
func benchAuthorsRepo(b testing.TB) string {
	b.Helper()
	w := gittest.Init(b)
	var in bytes.Buffer
	for n := range benchAuthors {
		msg := fmt.Sprintf("change %d", n)
		fmt.Fprintf(&in, "commit refs/heads/main\nmark :%d\ncommitter dev%d <dev%d@example.com> %d +0000\ndata %d\n%s\n", n+1, n, n, benchAuthorsT0+n*60, len(msg), msg)
		if n > 0 {
			fmt.Fprintf(&in, "from :%d\n", n)
		}
		c := fmt.Sprintf("%d\n", n)
		fmt.Fprintf(&in, "M 100644 inline f%d.txt\ndata %d\n%s\n", n%50, len(c), c)
	}
	cmd := exec.CommandContext(b.Context(), "git", "fast-import", "--quiet")
	cmd.Dir, cmd.Stdin = w, &in
	if out, err := cmd.CombinedOutput(); err != nil {
		b.Fatalf("fast-import: %v: %s", err, out)
	}
	gittest.Git(b, w, "reset", "-q", "--hard", "main")
	gittest.Git(b, w, "tag", "v1.0.0") // the crawl reads tags
	return w
}
