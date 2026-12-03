package source

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/rs/zerolog"

	sourcev1 "github.com/inorbithr/ahto/sdk/go/ahto/source/v1"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/perf"
)

// TestFirstReadLake times a file read with a path and no repository on a fresh state of a
// real lake, opened for reading (#644): the first call, the lookup of the repositories that
// hold the path split into heads and walk, a warm call, and a read that names the
// repository on its own fresh state. It runs only with AHTO_FIRSTREAD_LAKE set to a lake
// directory and AHTO_FIRSTREAD_PATHS to the paths, comma separated. It never syncs.
func TestFirstReadLake(t *testing.T) {
	dir, paths := os.Getenv("AHTO_FIRSTREAD_LAKE"), os.Getenv("AHTO_FIRSTREAD_PATHS")
	if dir == "" || paths == "" {
		t.Skip("set AHTO_FIRSTREAD_LAKE and AHTO_FIRSTREAD_PATHS")
	}
	fresh := func() *Server {
		var s lake.Settings
		s.SetDefaults()
		s.Dir = dir
		srv, err := New(s, "bench", zerolog.Nop())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = srv.Close() })
		if err := srv.refresh(t.Context()); err != nil {
			t.Fatal(err)
		}
		return srv
	}
	read := func(ctx context.Context, srv *Server, repo, p string) (time.Duration, error) {
		t0 := time.Now()
		_, err := srv.GetFile(ctx, &sourcev1.GetFileRequest{Repo: repo, Path: p, StartLine: 1, EndLine: 20})
		return time.Since(t0), err
	}
	for p := range strings.SplitSeq(paths, ",") {
		srv := fresh()
		rec := perf.NewRecorder()
		first, err := read(perf.WithRecorder(t.Context(), rec), srv, "", p)
		var heads, walk time.Duration
		parts := 0
		by := map[string]time.Duration{}
		cnt := map[string]int{}
		for _, r := range rec.Records() {
			if strings.HasPrefix(r.Name, "head.") {
				by[r.Name] += r.Wall
				cnt[r.Name]++
			}
			switch r.Name {
			case "holders.heads":
				heads += r.Wall
			case "holders.part":
				walk += r.Wall
				parts++
			}
		}
		for k, v := range by {
			t.Logf("  %s: %d queries, %v", k, cnt[k], v.Round(10*time.Microsecond))
		}
		warm, _ := read(t.Context(), srv, "", p)
		// The holders of the path, for a read that names one on a fresh state.
		st, release, aerr := srv.acquire(t.Context())
		if aerr != nil {
			t.Fatal(aerr)
		}
		ids, _ := srv.holdersOfPath(t.Context(), st, p)
		nrepos := len(st.repos)
		release()
		named := "-"
		if len(ids) > 0 {
			d, nerr := read(t.Context(), fresh(), ids[0], p)
			named = d.Round(10 * time.Microsecond).String()
			if nerr != nil {
				named += " (" + nerr.Error() + ")"
			}
		}
		code := "ok"
		if err != nil {
			code = err.Error()
			if len(code) > 60 {
				code = code[:60]
			}
		}
		t.Logf("%-40s repos %d holders %d | first %v [heads %v, walk %v in %d parts] | warm %v | named, fresh %s | %s",
			p, nrepos, len(ids), first.Round(10*time.Microsecond), heads.Round(10*time.Microsecond), walk.Round(10*time.Microsecond), parts,
			warm.Round(10*time.Microsecond), named, code)
	}
}
