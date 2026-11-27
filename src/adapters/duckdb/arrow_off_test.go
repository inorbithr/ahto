//go:build !duckdb_arrow

package duckdb_test

import (
	"errors"
	"testing"

	"github.com/inorbithr/ahto/src/adapters/arrow"
	"github.com/inorbithr/ahto/src/adapters/duckdb"
)

var (
	_ arrow.Querier  = (*duckdb.DB)(nil)
	_ arrow.Importer = (*duckdb.DB)(nil)
)

func TestArrowNotBuilt(t *testing.T) {
	if duckdb.ArrowBuilt {
		t.Fatal("ArrowBuilt is true in a build without the tag")
	}
	db := open(t, nil)
	ctx := t.Context()
	if _, err := db.QueryArrow(ctx, "SELECT 1"); !errors.Is(err, duckdb.ErrArrowNotBuilt) {
		t.Fatalf("QueryArrow: %v", err)
	}
	if _, err := db.ImportArrow(ctx, "", "t", nil); !errors.Is(err, duckdb.ErrArrowNotBuilt) {
		t.Fatalf("ImportArrow: %v", err)
	}
	if _, err := db.Arrow(ctx); !errors.Is(err, duckdb.ErrArrowNotBuilt) {
		t.Fatalf("Arrow: %v", err)
	}
}
