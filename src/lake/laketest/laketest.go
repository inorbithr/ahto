// Package laketest holds lake helpers shared by tests in several packages. Only tests
// import it.
package laketest

import (
	"testing"
	"time"

	"github.com/inorbithr/ahto/src/lake"
)

// NullHeadTargets rewrites the snapshots table as a crawl before issue 731 left it: the
// target of a detached HEAD is NULL. A server on the same lake may still hold the writer
// lock for its warm-up, so the open waits for it (one minute) instead of failing at once.
func NullHeadTargets(t testing.TB, s lake.Settings) {
	t.Helper()
	s.LockTimeout = time.Minute
	l, err := lake.Open(t.Context(), s, lake.Write)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	old, err := lake.ReadTable[lake.SnapshotRow](l, lake.TableSnapshots)
	if err != nil {
		t.Fatal(err)
	}
	r, err := l.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	w := lake.NewTableWriter[lake.SnapshotRow](l, r, lake.TableSnapshots)
	for i := range old {
		old[i].HeadTarget = nil
	}
	if _, err := w.Write(old...); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if err := r.Publish(t.Context(), lake.ManifestChange{Replace: []string{lake.TableSnapshots}}); err != nil {
		t.Fatal(err)
	}
}
