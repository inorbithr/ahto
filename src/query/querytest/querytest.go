// Package querytest opens query engines for tests.
package querytest

import (
	"path/filepath"
	"testing"

	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/query"
)

// Engine is a locked-down query engine over an empty lake in a temporary folder, closed
// when the test ends.
func Engine(tb testing.TB) *query.Engine {
	tb.Helper()
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(tb.TempDir(), "lake")
	w, err := lake.Open(tb.Context(), s, lake.Write)
	if err != nil {
		tb.Fatal(err)
	}
	_ = w.Close()
	l, err := lake.Open(tb.Context(), s, lake.Read)
	if err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(func() { _ = l.Close() })
	e, err := query.Open(tb.Context(), l)
	if err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(func() { _ = e.Close() })
	if err := e.LockDown(tb.Context()); err != nil {
		tb.Fatal(err)
	}
	return e
}
