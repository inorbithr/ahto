package crawl

import (
	"testing"

	"github.com/inorbithr/ahto/src/git/gittest"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/lake/laketest"
)

// manifestSeq is the sequence number of the lake's current manifest.
func manifestSeq(t *testing.T, s lake.Settings) uint64 {
	t.Helper()
	l, err := lake.Open(t.Context(), s, lake.Read)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	return uint64(l.Current().Seq)
}

// TestShallowCrawlUnchanged: a shallow crawl that finds nothing new is an unchanged crawl. A
// scheduled one publishes no manifest, since a gateway builds its indexes anew for each.
func TestShallowCrawlUnchanged(t *testing.T) {
	src := fixture(t)
	s := testSettings(t)
	// A file:// URL, so the fetch honours --depth.
	url := "file://" + src
	scheduled := Options{Depth: 1, SkipUnchanged: true}
	first := crawlOnce(t, s, url, scheduled)
	if first.Status != StatusPublished || first.NewCommits != 1 {
		t.Fatalf("first crawl: %+v", first)
	}
	seq := manifestSeq(t, s)
	again := crawlOnce(t, s, url, scheduled)
	if again.Status != StatusUnchanged || again.RunID != "" || again.SnapshotID != first.SnapshotID || again.RepoID != first.RepoID {
		t.Fatalf("scheduled crawl with nothing new: %+v", again)
	}
	if got := manifestSeq(t, s); got != seq {
		t.Fatalf("a scheduled crawl with nothing new published manifest %d, the last was %d", got, seq)
	}
	// One that was asked for still records its run, and only that.
	asked := crawlOnce(t, s, url, Options{Depth: 1})
	if asked.Status != StatusUnchanged || asked.RunID == "" {
		t.Fatalf("crawl with nothing new: %+v", asked)
	}
	if got := rows[lake.CrawlRunRow](t, s, lake.TableCrawlRuns); len(got) != 2 {
		t.Fatalf("%d crawl_runs rows, want 2", len(got))
	}
}

// TestShallowCrawlChanged: with the last crawl's depth 1, whatever is new is still published:
// another depth, a moved branch, a moved tag, a snapshot to repair.
func TestShallowCrawlChanged(t *testing.T) {
	for name, tc := range map[string]struct {
		o       Options
		change  func(t *testing.T, src string, s lake.Settings)
		commits int64
	}{
		"depth 50":      {o: Options{Depth: 50}, commits: 2},
		"whole history": {o: Options{}, commits: 2},
		"moved branch": {o: Options{Depth: 1}, commits: 1, change: func(t *testing.T, src string, _ lake.Settings) {
			gittest.Commit(t, src, "later.txt", "later\n", "later")
		}},
		"moved tag": {o: Options{Depth: 1}, change: func(t *testing.T, src string, _ lake.Settings) {
			gittest.Git(t, src, "tag", "-f", "light", "HEAD~1")
		}},
	} {
		t.Run(name, func(t *testing.T) {
			src := fixture(t)
			gittest.Git(t, src, "tag", "light")
			s := testSettings(t)
			url := "file://" + src
			crawlOnce(t, s, url, Options{Depth: 1})
			if tc.change != nil {
				tc.change(t, src, s)
			}
			seq := manifestSeq(t, s)
			tc.o.SkipUnchanged = true
			res := crawlOnce(t, s, url, tc.o)
			if res.Status != StatusPublished || res.RunID == "" || res.NewCommits != tc.commits {
				t.Fatalf("crawl: %+v, want published with %d new commits", res, tc.commits)
			}
			if got := manifestSeq(t, s); got == seq {
				t.Fatal("no manifest was published")
			}
			// The same crawl again has nothing new, whatever the depth was.
			if again := crawlOnce(t, s, url, tc.o); again.Status != StatusUnchanged || again.RunID != "" {
				t.Fatalf("the same crawl again: %+v", again)
			}
		})
	}
}

// TestShallowCrawlRepairsDetachedTarget: a snapshot without its target (issue 758) is written
// anew by a shallow crawl too, once.
func TestShallowCrawlRepairsDetachedTarget(t *testing.T) {
	src := fixture(t)
	older := gittest.Git(t, src, "rev-parse", "HEAD~1")
	gittest.Git(t, src, "checkout", "-q", "--detach", older)
	s := testSettings(t)
	url := "file://" + src
	o := Options{Depth: 1, SkipUnchanged: true}
	crawlOnce(t, s, url, o)
	laketest.NullHeadTargets(t, s)
	if res := crawlOnce(t, s, url, o); res.RunID == "" {
		t.Fatalf("the repair was skipped: %+v", res)
	}
	snaps := rows[lake.SnapshotRow](t, s, lake.TableSnapshots)
	if len(snaps) != 1 || snaps[0].HeadTarget == nil || *snaps[0].HeadTarget != older {
		t.Fatalf("snapshots after the repair: %+v, want one at %s", snaps, older)
	}
	if res := crawlOnce(t, s, url, o); res.Status != StatusUnchanged || res.RunID != "" {
		t.Fatalf("a repaired lake still writes a run: %+v", res)
	}
}
