package syncer

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/rs/zerolog"

	"github.com/inorbithr/ahto/src/crawl"
	"github.com/inorbithr/ahto/src/git/gittest"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/query"
)

// Unchanged syncs each add a crawl_runs file of one row; once there are more than
// query.CompactMinFiles of them, the next sync compacts them and every run is kept.
func TestSyncCompactsSmallFiles(t *testing.T) {
	src := gittest.Init(t)
	gittest.Commit(t, src, "main.go", "package main\n\nfunc main() {}\n", "first")
	y := newSyncer(t, settings(t))
	y.AllowLocal(true)
	y.Start()
	j, err := y.Add(AddRequest{URL: src})
	if err != nil {
		t.Fatal(err)
	}
	if j = wait(t, y, j.ID); j.State != StateDone {
		t.Fatalf("add finished as %+v", j)
	}
	runs := query.CompactMinFiles + 1
	for range runs {
		if j, err = y.Sync(t.Context(), j.Repo); err != nil {
			t.Fatal(err)
		}
		if j = wait(t, y, j.ID); j.State != StateDone || j.Result.Status != crawl.StatusUnchanged {
			t.Fatalf("sync finished as %+v", j)
		}
	}

	l, release, err := y.OpenWrite(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	m := l.Current()
	if n := len(m.Files(lake.TableCrawlRuns)); n > 2 {
		t.Errorf("crawl_runs has %d files after %d syncs, want them compacted", n, runs)
	}
	if got := m.Rows(lake.TableCrawlRuns); got != int64(runs+1) {
		t.Errorf("crawl_runs has %d rows, want %d", got, runs+1)
	}
	last, err := LastRuns(l)
	if err != nil {
		t.Fatal(err)
	}
	if r := last[j.Repo]; r.RunID != j.Result.RunID {
		t.Errorf("last run %s, want the last sync's %s", r.RunID, j.Result.RunID)
	}
}

// addSmallFiles adds copies of the first file of each table by hand, more than query.CompactMinFiles
// of them, so no sync compacts them away first.
func addSmallFiles(t *testing.T, l *lake.Lake, tables ...string) {
	t.Helper()
	r, err := l.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(l.Dir(), filepath.FromSlash(r.Dir()))
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	for _, table := range tables {
		data, err := os.ReadFile(filepath.Join(l.Dir(), filepath.FromSlash(l.Current().Files(table)[0])))
		if err != nil {
			t.Fatal(err)
		}
		for i := range query.CompactMinFiles + 2 {
			name := filepath.ToSlash(filepath.Join(r.Dir(), "copy-"+table+"-"+strconv.Itoa(i)+".parquet"))
			if err := os.WriteFile(filepath.Join(l.Dir(), filepath.FromSlash(name)), data, 0o600); err != nil {
				t.Fatal(err)
			}
			if err := r.AddFile(table, name); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := r.Publish(t.Context(), lake.ManifestChange{}); err != nil {
		t.Fatal(err)
	}
}

// Each table's line of a compaction has the table's own time, so the lines add up to no more than the
// line of the whole: they all had the time of the whole (2026-12-30).
func TestCompactSmallLogsEachTablesTime(t *testing.T) {
	src := gittest.Init(t)
	gittest.Commit(t, src, "main.go", "package main\n\nfunc main() {}\n", "first")
	y := newSyncer(t, settings(t))
	y.AllowLocal(true)
	y.Start()
	j, err := y.Add(AddRequest{URL: src})
	if err != nil {
		t.Fatal(err)
	}
	if j = wait(t, y, j.ID); j.State != StateDone {
		t.Fatalf("add finished as %+v", j)
	}
	l, release, err := y.OpenWrite(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	addSmallFiles(t, l, lake.TableCrawlRuns, lake.TableSnapshots, lake.TableRefs)
	var buf bytes.Buffer
	CompactSmall(t.Context(), l, zerolog.New(&buf))
	var tables, sum, whole float64
	for line := range strings.Lines(buf.String()) {
		var x struct {
			Message, Table string
			Tables, Took   float64
		}
		if err := json.Unmarshal([]byte(line), &x); err != nil {
			t.Fatal(err)
		}
		switch {
		case x.Table != "" && x.Took > 0:
			tables, sum = tables+1, sum+x.Took
		case x.Tables > 0:
			whole = x.Took
			if x.Tables != 3 {
				t.Errorf("the line of the whole names %v tables, want 3", x.Tables)
			}
		}
	}
	if tables != 3 || whole == 0 || sum > whole {
		t.Errorf("%v tables took %v ms together, the whole %v ms:\n%s", tables, sum, whole, buf.String())
	}
}

// A compaction that fails (here: a small file that is not parquet) is logged once, not
// tried again at the next crawl, never panics out of CompactSmall, and ends nothing: the
// caller goes on (#1330).
func TestCompactSmallFailureLogsOnceAndBacksOff(t *testing.T) {
	src := gittest.Init(t)
	gittest.Commit(t, src, "main.go", "package main\n\nfunc main() {}\n", "first")
	y := newSyncer(t, settings(t))
	y.AllowLocal(true)
	y.Start()
	j, err := y.Add(AddRequest{URL: src})
	if err != nil {
		t.Fatal(err)
	}
	if j = wait(t, y, j.ID); j.State != StateDone {
		t.Fatalf("add finished as %+v", j)
	}
	old := compactBackoff
	compactBackoff = 0 // the first syncs must not be held back by the test's own failure
	t.Cleanup(func() { compactBackoff = old })
	l, release, err := y.OpenWrite(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	// One of the small files is broken.
	addSmallFiles(t, l, lake.TableCrawlRuns)
	broken := l.Current().Files(lake.TableCrawlRuns)[3]
	if err := os.WriteFile(filepath.Join(l.Dir(), filepath.FromSlash(broken)), []byte("not parquet"), 0o600); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	logger := zerolog.New(&buf)
	compactBackoff = 1 << 40 // the backoff after the failure holds the next tries back
	t.Cleanup(func() { compactBackoffs = &backoffs{} })
	for range 5 {
		CompactSmall(t.Context(), l, logger)
	}
	if n := strings.Count(buf.String(), "could not compact the small files"); n != 1 {
		t.Fatalf("%d failure lines in 5 crawls, want 1:\n%s", n, buf.String())
	}
	if !compactBackoffs.ready("other") || compactBackoffs.ready(l.Dir()) {
		t.Fatal("the failed lake is not held back, or another lake is")
	}
}
