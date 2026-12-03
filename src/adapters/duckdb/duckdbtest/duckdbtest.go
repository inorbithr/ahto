// Package duckdbtest holds the build checks DuckDB-backed tests share.
package duckdbtest

import (
	"testing"

	"github.com/inorbithr/ahto/src/adapters/duckdb"
)

// NeedArrow skips a test or benchmark that needs DuckDB's Arrow interface when the
// binary is built without -tags=duckdb_arrow: the built-in functions, the self-review
// passes and the /arrow routes run over Arrow and answer duckdb.ErrArrowNotBuilt there.
// mise sets the tag in GOFLAGS, so `mise run test` and CI run these tests. A test that
// checks both builds branches on duckdb.ArrowBuilt itself instead.
func NeedArrow(tb testing.TB) {
	tb.Helper()
	if !duckdb.ArrowBuilt {
		tb.Skip("built without -tags=duckdb_arrow: no Arrow interface (duckdb.ErrArrowNotBuilt)")
	}
}
