package derive

import (
	"bytes"
	"errors"
	"io"
	"math"
	"testing"

	pq "github.com/parquet-go/parquet-go"
	"github.com/parquet-go/parquet-go/format"

	functionv1 "github.com/inorbithr/ahto/sdk/go/ahto/function/v1"
	"github.com/inorbithr/ahto/src/function"
	"github.com/inorbithr/ahto/src/function/guest"
)

// TestUint64Table writes a derived uint64 column to Parquet as an unsigned 64-bit
// integer, which DuckDB reads as UBIGINT, and reads 2^63 and 2^64-1 back exactly.
func TestUint64Table(t *testing.T) {
	want := []uint64{1 << 63, math.MaxUint64}
	b := &functionv1.Batch{Rows: 3, Columns: []*functionv1.Column{{
		Name: "n", Type: functionv1.ColumnType_COLUMN_TYPE_UINT64, Uints: append(want, 0), Nulls: []bool{false, false, true},
	}}}
	schema := schemaOf(function.Columns{{Name: "n", Type: guest.Uint64}})
	var buf bytes.Buffer
	w := pq.NewGenericWriter[map[string]any](&buf, schema)
	if _, err := w.Write(mapRows(b)); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}

	f, err := pq.OpenFile(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if err != nil {
		t.Fatal(err)
	}
	col := f.Schema().Fields()[0]
	if it, ok := col.Type().LogicalType().Value.(*format.IntType); !ok || it.IsSigned || it.BitWidth != 64 {
		t.Fatalf("logical type %v, want an unsigned 64-bit integer", col.Type().LogicalType())
	}
	rows := make([]pq.Row, 3)
	n, err := f.RowGroups()[0].Rows().ReadRows(rows)
	if err != nil && !errors.Is(err, io.EOF) {
		t.Fatal(err)
	}
	if n != 3 {
		t.Fatalf("%d rows, want 3", n)
	}
	for i, v := range want {
		if got := rows[i][0].Uint64(); got != v {
			t.Errorf("row %d: %d, want %d", i, got, v)
		}
	}
	if !rows[2][0].IsNull() {
		t.Errorf("row 2: %v, want null", rows[2][0])
	}
}
