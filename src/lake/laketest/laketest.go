// Package laketest holds lake helpers shared by tests in several packages. Only tests
// import it.
package laketest

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/inorbithr/ahto/src/lake"
)

// OpenWrite opens the lake of s for writing and closes it when the test ends (an earlier
// Close is fine). A server on the same lake may still hold the writer lock for its
// warm-up, so the open waits for it (one minute), as a second ahto process would with
// lake.lock_timeout, instead of failing at once.
func OpenWrite(t testing.TB, s lake.Settings) *lake.Lake {
	t.Helper()
	s.LockTimeout = time.Minute
	l, err := lake.Open(t.Context(), s, lake.Write)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	return l
}

// TempLake opens a new empty lake in a temp dir for writing (default settings) through
// OpenWrite. Its settings, with the dir, come from the lake's Settings method.
func TempLake(t testing.TB) *lake.Lake {
	t.Helper()
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	return OpenWrite(t, s)
}

// ReopenRead closes the writer w and opens the same lake read-only, closing it when the
// test ends.
func ReopenRead(t testing.TB, w *lake.Lake) *lake.Lake {
	t.Helper()
	s := w.Settings()
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	l, err := lake.Open(t.Context(), s, lake.Read)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	return l
}

// NullHeadTargets rewrites the snapshots table as a crawl before issue 731 left it: the
// target of a detached HEAD is NULL. It opens the lake with OpenWrite and closes it before
// it returns.
func NullHeadTargets(t testing.TB, s lake.Settings) {
	t.Helper()
	l := OpenWrite(t, s)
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
