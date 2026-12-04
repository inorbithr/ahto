package lake

import (
	"slices"
	"testing"
)

// TableNames is the one order of every table listing: the lake's tables in Tables order,
// then the derived tables, sorted, each once; a derived name that is a lake table is not
// listed twice.
func TestTableNamesOrder(t *testing.T) {
	t.Parallel()
	file := []File{{Path: "a.parquet", Rows: 1, Bytes: 1}}
	a := Manifest{Tables: map[string][]File{"fn_b": file, "fn_a": file, "commits": file, "fn_empty": nil}}
	b := Manifest{Tables: map[string][]File{"fn_c": file, "fn_a": file}}

	derived := DerivedOf(a, b)
	if want := []string{"fn_a", "fn_b", "fn_c"}; !slices.Equal(derived, want) {
		t.Fatalf("DerivedOf = %v, want %v", derived, want)
	}
	got := TableNames(derived)
	want := slices.Concat(Tables, []string{"fn_a", "fn_b", "fn_c"})
	if !slices.Equal(got, want) {
		t.Errorf("TableNames = %v, want %v", got, want)
	}
	if got := TableNames(nil); !slices.Equal(got, Tables) {
		t.Errorf("TableNames(nil) = %v, want the lake tables", got)
	}
	if got := TableNames([]string{Tables[0]}); !slices.Equal(got, Tables) {
		t.Errorf("a derived name that is a lake table was listed twice: %v", got)
	}
}
