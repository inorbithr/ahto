package crawl

import (
	"testing"

	"github.com/inorbithr/ahto/src/git"
	"github.com/inorbithr/ahto/src/git/gittest"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/lake/laketest"
)

// TestDetachedTargetRepairedOnRecrawl: a detached snapshot with a NULL head_target (a lake
// crawled before issue 731) keeps its id on a re-crawl, so the crawl is unchanged; it still
// writes the target, once, and a second re-crawl writes nothing (issue 758).
func TestDetachedTargetRepairedOnRecrawl(t *testing.T) {
	src := fixture(t)
	older := gittest.Git(t, src, "rev-parse", "HEAD~1")
	gittest.Git(t, src, "checkout", "-q", "--detach", older)
	s := testSettings(t)
	first := crawlOnce(t, s, src, Options{})
	if first.Status != StatusPublished {
		t.Fatalf("first crawl: %+v", first)
	}
	target := func() *string {
		snaps := rows[lake.SnapshotRow](t, s, lake.TableSnapshots)
		if len(snaps) != 1 || snaps[0].HeadState != git.HeadDetached.String() {
			t.Fatalf("snapshots %+v", snaps)
		}
		return snaps[0].HeadTarget
	}
	if g := target(); g == nil || *g != older {
		t.Fatalf("head_target after a detached crawl = %v, want %s", g, older)
	}
	laketest.NullHeadTargets(t, s)
	if target() != nil {
		t.Fatal("the fixture did not null the target")
	}
	// SkipUnchanged must not skip a repair.
	again := crawlOnce(t, s, src, Options{SkipUnchanged: true})
	if again.Status != StatusUnchanged || again.SnapshotID != first.SnapshotID || again.RunID == "" {
		t.Fatalf("re-crawl: %+v", again)
	}
	if g := target(); g == nil || *g != older {
		t.Fatalf("head_target after the repair = %v, want %s", g, older)
	}
	if third := crawlOnce(t, s, src, Options{SkipUnchanged: true}); third.RunID != "" {
		t.Fatalf("a repaired lake still writes a run: %+v", third)
	}
}
