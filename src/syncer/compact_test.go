package syncer

import (
	"testing"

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
