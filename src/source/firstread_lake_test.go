package source

import (
	"context"
	"os"
	"slices"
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
// directory and AHTO_FIRSTREAD_PATHS to the paths, comma separated. With
// AHTO_FIRSTREAD_WARM=1 each fresh state first waits for its background warm-up, as a
// server up for a few seconds has. It never syncs.
func TestFirstReadLake(t *testing.T) {
	dir, paths := os.Getenv("AHTO_FIRSTREAD_LAKE"), os.Getenv("AHTO_FIRSTREAD_PATHS")
	if dir == "" || paths == "" {
		t.Skip("set AHTO_FIRSTREAD_LAKE and AHTO_FIRSTREAD_PATHS")
	}
	fresh := func(log ...zerolog.Logger) *Server {
		var s lake.Settings
		s.SetDefaults()
		s.Dir = dir
		lg := zerolog.Nop()
		if len(log) > 0 {
			lg, s.Limits.SlowCall = log[0], time.Nanosecond
		}
		srv, err := New(s, "bench", lg)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = srv.Close() })
		if err := srv.refresh(t.Context()); err != nil {
			t.Fatal(err)
		}
		if os.Getenv("AHTO_FIRSTREAD_WARM") == "1" {
			// The same warm-up again, in step: it returns once the one swap started is done
			// with every chain, as both take the repository's lock.
			st := srv.peek()
			st.users.Add(1)
			t0 := time.Now()
			srv.warmHeads(st)
			waited := time.Since(t0)
			t.Logf("  warm-up waited %v", waited.Round(time.Millisecond))
			// The head files and authors are built after the warm-up, in the background: a
			// read before they are there takes the walk, so the reads below start when they are.
			select {
			case <-st.indexed:
				t.Logf("  index ready %v after the wait", (time.Since(t0) - waited).Round(time.Millisecond))
			case <-time.After(time.Minute):
				t.Fatal("the head index was not built in a minute")
			}
		}
		return srv
	}
	read := func(ctx context.Context, srv *Server, repo, p string) (time.Duration, error) {
		t0 := time.Now()
		_, err := srv.GetFile(ctx, &sourcev1.GetFileRequest{Repo: repo, Path: p, StartLine: 1, EndLine: 20})
		return time.Since(t0), err
	}
	// One process, each path read once in turn: a path's first read once the engine is warm.
	one := fresh()
	for p := range strings.SplitSeq(paths, ",") {
		rec := perf.NewRecorder()
		d, err := read(perf.WithRecorder(t.Context(), rec), one, "", p)
		by := map[string]time.Duration{}
		for _, r := range rec.Records() {
			by[r.Name] += r.Wall
		}
		names := make([]string, 0, len(by))
		for k := range by {
			names = append(names, k)
		}
		slices.Sort(names)
		for _, k := range names {
			t.Logf("  span %-24s %v", k, by[k].Round(10*time.Microsecond))
		}
		t.Logf("same process, first read of %-40s %v [heads %v, walk %v, entries.tree %v, entries.stats %v] err=%v", p, d.Round(10*time.Microsecond),
			by["holders.heads"].Round(10*time.Microsecond), by["holders.part"].Round(10*time.Microsecond),
			by["entries.tree"].Round(10*time.Microsecond), by["entries.stats"].Round(10*time.Microsecond), err != nil)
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
			nrec := perf.NewRecorder()
			var calls strings.Builder
			d, nerr := read(perf.WithRecorder(t.Context(), nrec), fresh(zerolog.New(&calls)), ids[0], p)
			t.Logf("  named phases: %s", strings.TrimSpace(calls.String()))
			nby, ncnt := map[string]time.Duration{}, map[string]int{}
			for _, r := range nrec.Records() {
				nby[r.Name] += r.Wall
				ncnt[r.Name]++
			}
			for k, v := range nby {
				t.Logf("  named %s: %d, %v", k, ncnt[k], v.Round(10*time.Microsecond))
			}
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
