package query

import (
	"slices"
	"testing"

	"github.com/inorbithr/ahto/src/lake"
)

// Tables lists the lake tables in lake order, then the derived tables sorted, as every
// listing does (lake.TableNames), with the counts of every manifest summed.
func TestTablesOrderAndDerived(t *testing.T) {
	t.Parallel()
	one := lake.Manifest{Tables: map[string][]lake.File{"fn_z": {{Path: "z", Rows: 2, Bytes: 10}}}}
	two := lake.Manifest{Tables: map[string][]lake.File{"fn_a": {{Path: "a", Rows: 1, Bytes: 5}}, "fn_z": {{Path: "z2", Rows: 3, Bytes: 7}}}}
	got := Tables(one, two)
	var names []string
	for _, tb := range got {
		names = append(names, tb.Name)
	}
	if want := lake.TableNames([]string{"fn_a", "fn_z"}); !slices.Equal(names, want) {
		t.Fatalf("Tables = %v, want %v", names, want)
	}
	z := got[len(got)-1]
	if z.Name != "fn_z" || z.Files != 2 || z.Rows != 5 || z.Bytes != 17 {
		t.Errorf("fn_z = %+v, want 2 files, 5 rows, 17 bytes", z)
	}
}
