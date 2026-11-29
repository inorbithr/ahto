package arrow_test

import (
	"bytes"
	"strconv"
	"testing"

	goarrow "github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/memory"

	"github.com/inorbithr/ahto/src/adapters/arrow"
)

// records makes a reader of two batches: ids 1 to 3 and 4 to 5, with names.
func records(t *testing.T) array.RecordReader {
	t.Helper()
	schema := goarrow.NewSchema([]goarrow.Field{
		{Name: "id", Type: goarrow.PrimitiveTypes.Int64},
		{Name: "name", Type: goarrow.BinaryTypes.String, Nullable: true},
	}, nil)
	b := array.NewRecordBuilder(memory.NewGoAllocator(), schema)
	defer b.Release()
	var batches []goarrow.RecordBatch
	for _, ids := range [][]int64{{1, 2, 3}, {4, 5}} {
		for _, id := range ids {
			b.Field(0).(*array.Int64Builder).Append(id)
			b.Field(1).(*array.StringBuilder).Append("n" + strconv.FormatInt(id, 10))
		}
		batches = append(batches, b.NewRecordBatch())
	}
	r, err := array.NewRecordReader(schema, batches)
	if err != nil {
		t.Fatal(err)
	}
	for _, rec := range batches {
		rec.Release()
	}
	return r
}

func TestIPCRoundTrip(t *testing.T) {
	in := records(t)
	defer in.Release()
	var buf bytes.Buffer
	n, err := arrow.WriteIPC(&buf, in)
	if err != nil || n != 5 {
		t.Fatalf("WriteIPC = %d, %v; want 5 rows", n, err)
	}

	out, err := arrow.ReadIPC(&buf)
	if err != nil {
		t.Fatal(err)
	}
	defer out.Release()
	if got := out.Schema().String(); got != in.Schema().String() {
		t.Fatalf("schema = %s, want %s", got, in.Schema())
	}
	var ids []int64
	var names []string
	for out.Next() {
		rec := out.RecordBatch()
		for i := range int(rec.NumRows()) {
			ids = append(ids, rec.Column(0).(*array.Int64).Value(i))
			names = append(names, rec.Column(1).(*array.String).Value(i))
		}
	}
	if err := out.Err(); err != nil {
		t.Fatal(err)
	}
	if len(ids) != 5 || ids[0] != 1 || ids[4] != 5 || names[2] != "n3" {
		t.Fatalf("read ids %v names %v", ids, names)
	}
}

func TestReadIPCNeedsASchema(t *testing.T) {
	if _, err := arrow.ReadIPC(bytes.NewReader([]byte("not arrow"))); err == nil {
		t.Fatal("ReadIPC of text: no error")
	}
}
