package source

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/rs/zerolog"

	securityv1 "github.com/inorbithr/ahto/sdk/go/ahto/security/v1"
	sourcev1 "github.com/inorbithr/ahto/sdk/go/ahto/source/v1"
	"github.com/inorbithr/ahto/src/adapters/duckdb/duckdbtest"
	"github.com/inorbithr/ahto/src/lake"
)

// BenchmarkGetPosture measures GetPosture of a repository's head: cold is the first call of a
// gateway that has only loaded the lake (no warm-up ran, so the analysis, the code scan and the
// history are all read), warm is the call after that one. It reads the repository named by
// AHTO_BENCH_REPO (a path to a git checkout, e.g. the ahto repository) and is skipped without it.
func BenchmarkGetPosture(b *testing.B) {
	duckdbtest.NeedArrow(b)
	w := os.Getenv("AHTO_BENCH_REPO")
	if w == "" {
		b.Skip("AHTO_BENCH_REPO names the repository to read")
	}
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(b.TempDir(), "lake")
	crawlInto(b, s, w, true)
	open := func() (*Server, *securityv1.GetPostureRequest) {
		srv, err := New(s, "bench", zerolog.Nop())
		if err != nil {
			b.Fatal(err)
		}
		if err := srv.refresh(b.Context()); err != nil {
			b.Fatal(err)
		}
		repos, err := srv.ListRepositories(b.Context(), &sourcev1.ListRepositoriesRequest{})
		if err != nil || len(repos.GetRepositories()) != 1 {
			b.Fatalf("repositories: %v %v", repos, err)
		}
		return srv, &securityv1.GetPostureRequest{Repo: repos.GetRepositories()[0].GetId()}
	}
	b.Run("cold", func(b *testing.B) {
		for b.Loop() {
			b.StopTimer()
			srv, req := open()
			b.StartTimer()
			if _, err := srv.Security().GetPosture(b.Context(), req); err != nil {
				b.Fatal(err)
			}
			b.StopTimer()
			_ = srv.Close()
			b.StartTimer()
		}
	})
	b.Run("warm", func(b *testing.B) {
		srv, req := open()
		defer func() { _ = srv.Close() }()
		if _, err := srv.Security().GetPosture(b.Context(), req); err != nil {
			b.Fatal(err)
		}
		b.ReportAllocs()
		for b.Loop() {
			if _, err := srv.Security().GetPosture(b.Context(), req); err != nil {
				b.Fatal(err)
			}
		}
	})
}
