package function

import (
	"bytes"
	"fmt"
	"strings"

	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/memory"

	functionv1 "github.com/inorbithr/ahto/sdk/go/ahto/function/v1"
	ahtoarrow "github.com/inorbithr/ahto/src/adapters/arrow"
	"github.com/inorbithr/ahto/src/function/guest"
)

// Conversions between Arrow, which callers and the lake speak, and the column layout of
// functionv1.Batch, which a module reads and writes.

// rowRef is one row of one record.
type rowRef struct {
	rec arrow.RecordBatch
	row int
}

// columnType is the Batch type an Arrow type travels as.
func columnType(t arrow.DataType) functionv1.ColumnType {
	switch t.ID() {
	case arrow.STRING, arrow.LARGE_STRING, arrow.STRING_VIEW:
		return functionv1.ColumnType_COLUMN_TYPE_VARCHAR
	case arrow.INT8, arrow.INT16, arrow.INT32, arrow.UINT8, arrow.UINT16:
		return functionv1.ColumnType_COLUMN_TYPE_INT32
	case arrow.INT64, arrow.UINT32:
		return functionv1.ColumnType_COLUMN_TYPE_INT64
	case arrow.UINT64:
		return functionv1.ColumnType_COLUMN_TYPE_UINT64
	case arrow.FLOAT16, arrow.FLOAT32, arrow.FLOAT64:
		return functionv1.ColumnType_COLUMN_TYPE_FLOAT64
	case arrow.BOOL:
		return functionv1.ColumnType_COLUMN_TYPE_BOOLEAN
	case arrow.BINARY, arrow.LARGE_BINARY, arrow.BINARY_VIEW, arrow.FIXED_SIZE_BINARY:
		return functionv1.ColumnType_COLUMN_TYPE_BLOB
	}
	// Anything else (timestamps, decimals, lists) travels as its text.
	return functionv1.ColumnType_COLUMN_TYPE_VARCHAR
}

// toBatch builds the column layout of rows, taking the columns at fields of each row's
// record, named names.
func toBatch(rows []rowRef, names []string, fields map[arrow.RecordBatch][]int) *functionv1.Batch {
	out := &functionv1.Batch{Rows: int64(len(rows))}
	if len(rows) == 0 {
		return out
	}
	first := fields[rows[0].rec]
	for j, name := range names {
		col := &functionv1.Column{Name: name, Type: columnType(rows[0].rec.Column(first[j]).DataType())}
		for i, r := range rows {
			a := r.rec.Column(fields[r.rec][j])
			if a.IsNull(r.row) {
				if col.Nulls == nil {
					col.Nulls = make([]bool, len(rows))
				}
				col.Nulls[i] = true
			}
			appendValue(col, a, r.row)
		}
		out.Columns = append(out.Columns, col)
	}
	return out
}

// appendValue appends row i of a to col, a zero value when it is null.
func appendValue(col *functionv1.Column, a arrow.Array, i int) {
	null := a.IsNull(i)
	switch col.Type {
	case functionv1.ColumnType_COLUMN_TYPE_VARCHAR:
		s := ""
		if !null {
			if sl, ok := a.(array.StringLike); ok {
				// Value points into the record's buffer, which is freed when the record
				// is released, before the Batch is sent: copy it.
				s = strings.Clone(sl.Value(i))
			} else {
				s = a.ValueStr(i)
			}
		}
		col.Strings = append(col.Strings, s)
	case functionv1.ColumnType_COLUMN_TYPE_INT32, functionv1.ColumnType_COLUMN_TYPE_INT64:
		var v int64
		if !null {
			v = intValue(a, i)
		}
		col.Ints = append(col.Ints, v)
	case functionv1.ColumnType_COLUMN_TYPE_UINT64:
		var v uint64
		if u, ok := a.(*array.Uint64); ok && !null {
			v = u.Value(i)
		}
		col.Uints = append(col.Uints, v)
	case functionv1.ColumnType_COLUMN_TYPE_FLOAT64:
		var v float64
		if !null {
			switch a := a.(type) {
			case *array.Float64:
				v = a.Value(i)
			case *array.Float32:
				v = float64(a.Value(i))
			case *array.Float16:
				v = float64(a.Value(i).Float32())
			}
		}
		col.Floats = append(col.Floats, v)
	case functionv1.ColumnType_COLUMN_TYPE_BOOLEAN:
		col.Bools = append(col.Bools, !null && a.(*array.Boolean).Value(i))
	case functionv1.ColumnType_COLUMN_TYPE_BLOB:
		var v []byte
		if !null {
			switch a := a.(type) {
			case *array.Binary:
				v = a.Value(i)
			case *array.LargeBinary:
				v = a.Value(i)
			case *array.BinaryView:
				v = a.Value(i)
			case *array.FixedSizeBinary:
				v = a.Value(i)
			}
			v = bytes.Clone(v)
		}
		col.Blobs = append(col.Blobs, v)
	}
}

func intValue(a arrow.Array, i int) int64 {
	switch a := a.(type) {
	case *array.Int8:
		return int64(a.Value(i))
	case *array.Int16:
		return int64(a.Value(i))
	case *array.Int32:
		return int64(a.Value(i))
	case *array.Int64:
		return a.Value(i)
	case *array.Uint8:
		return int64(a.Value(i))
	case *array.Uint16:
		return int64(a.Value(i))
	case *array.Uint32:
		return int64(a.Value(i))
	}
	return 0
}

// recordToBatch converts a whole record, at most limit rows of it.
func recordToBatch(rec arrow.RecordBatch, limit int) *functionv1.Batch {
	n := min(int(rec.NumRows()), limit)
	rows := make([]rowRef, n)
	for i := range rows {
		rows[i] = rowRef{rec, i}
	}
	names := make([]string, rec.NumCols())
	idx := make([]int, rec.NumCols())
	for i := range names {
		names[i], idx[i] = rec.ColumnName(i), i
	}
	out := toBatch(rows, names, map[arrow.RecordBatch][]int{rec: idx})
	if n == 0 {
		for i, f := range rec.Schema().Fields() {
			out.Columns = append(out.Columns, &functionv1.Column{Name: names[i], Type: columnType(f.Type)})
		}
	}
	return out
}

// outputSchema is the Arrow schema of a manifest's output.
func outputSchema(m *Manifest) *arrow.Schema {
	fields := make([]arrow.Field, len(m.Output.Columns))
	for i, c := range m.Output.Columns {
		fields[i] = arrow.Field{Name: c.Name, Type: arrowType(c.Type), Nullable: true}
	}
	return arrow.NewSchema(fields, nil)
}

func arrowType(t guest.ColumnType) arrow.DataType {
	switch t {
	case guest.Varchar:
		return arrow.BinaryTypes.String
	case guest.Int32:
		return arrow.PrimitiveTypes.Int32
	case guest.Int64:
		return arrow.PrimitiveTypes.Int64
	case guest.Float64:
		return arrow.PrimitiveTypes.Float64
	case guest.Boolean:
		return arrow.FixedWidthTypes.Boolean
	case guest.Blob:
		return arrow.BinaryTypes.Binary
	case guest.Uint64:
		return arrow.PrimitiveTypes.Uint64
	}
	return arrow.Null
}

// checkOutput says how a module's output differs from the manifest, or nil.
func checkOutput(m *Manifest, b *functionv1.Batch) error {
	if len(b.GetColumns()) != len(m.Output.Columns) {
		return fmt.Errorf("%d columns, the manifest names %d", len(b.GetColumns()), len(m.Output.Columns))
	}
	for i, c := range b.GetColumns() {
		want := m.Output.Columns[i]
		if got := guest.ColumnType(c.GetType()); c.GetName() != want.Name || got != want.Type {
			return fmt.Errorf("column %d is %s %s, the manifest names %s %s", i, c.GetName(), got, want.Name, want.Type)
		}
	}
	return checkShape(b)
}

// checkShape says how a batch is not one toRecord can build, or nil: each column has a
// known type, one value per row in that type's list, nulls for every row or none, and
// int32 values in range.
func checkShape(b *functionv1.Batch) error {
	if b.GetRows() < 0 {
		return fmt.Errorf("rows %d", b.GetRows())
	}
	for _, c := range b.GetColumns() {
		var n int
		switch t := guest.ColumnType(c.GetType()); t {
		case guest.Varchar:
			n = len(c.GetStrings())
		case guest.Int32, guest.Int64:
			n = len(c.GetInts())
			if t == guest.Int32 {
				for _, v := range c.GetInts() {
					if v != int64(int32(v)) { //nolint:gosec // the overflow is the check
						return fmt.Errorf("column %s: %d is not an int32", c.GetName(), v)
					}
				}
			}
		case guest.Float64:
			n = len(c.GetFloats())
		case guest.Boolean:
			n = len(c.GetBools())
		case guest.Blob:
			n = len(c.GetBlobs())
		case guest.Uint64:
			n = len(c.GetUints())
		default:
			return fmt.Errorf("column %s has no type", c.GetName())
		}
		if int64(n) != b.GetRows() || (len(c.GetNulls()) != 0 && int64(len(c.GetNulls())) != b.GetRows()) {
			return fmt.Errorf("column %s has %d values for %d rows", c.GetName(), n, b.GetRows())
		}
	}
	return nil
}

// BatchToIPC is a batch as an Arrow IPC stream, one record with the batch's columns.
func BatchToIPC(b *functionv1.Batch) ([]byte, error) {
	if err := checkShape(b); err != nil {
		return nil, err
	}
	fields := make([]arrow.Field, len(b.GetColumns()))
	for i, c := range b.GetColumns() {
		fields[i] = arrow.Field{Name: c.GetName(), Type: arrowType(guest.ColumnType(c.GetType())), Nullable: true}
	}
	schema := arrow.NewSchema(fields, nil)
	rec := toRecord(schema, b, identity(int(b.GetRows())))
	defer rec.Release()
	rr, err := array.NewRecordReader(schema, []arrow.RecordBatch{rec})
	if err != nil {
		return nil, err
	}
	defer rr.Release()
	var buf bytes.Buffer
	if _, err := ahtoarrow.WriteIPC(&buf, rr); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// IPCToBatch is an Arrow IPC stream as one batch. A column of a type a batch has no type
// for travels as its text.
func IPCToBatch(ipc []byte) (*functionv1.Batch, error) {
	recs, err := readInput(ipc)
	defer release(recs)
	if err != nil || len(recs) == 0 {
		return &functionv1.Batch{}, err
	}
	rec := concat(recs[0].Schema(), recs)
	defer rec.Release()
	return recordToBatch(rec, int(rec.NumRows())), nil
}

// toRecord builds an Arrow record of a checked output batch, taking the rows in order.
func toRecord(schema *arrow.Schema, b *functionv1.Batch, order []int) arrow.RecordBatch {
	mem := memory.DefaultAllocator
	cols := make([]arrow.Array, len(b.GetColumns()))
	for j, c := range b.GetColumns() {
		nulls := c.GetNulls()
		switch guest.ColumnType(c.GetType()) {
		case guest.Varchar:
			cols[j] = build(array.NewStringBuilder(mem), c.GetStrings(), nulls, order)
		case guest.Int32:
			ints := make([]int32, len(c.GetInts()))
			for i, v := range c.GetInts() {
				ints[i] = int32(v) //nolint:gosec // checkOutput checked the range
			}
			cols[j] = build(array.NewInt32Builder(mem), ints, nulls, order)
		case guest.Int64:
			cols[j] = build(array.NewInt64Builder(mem), c.GetInts(), nulls, order)
		case guest.Uint64:
			cols[j] = build(array.NewUint64Builder(mem), c.GetUints(), nulls, order)
		case guest.Float64:
			cols[j] = build(array.NewFloat64Builder(mem), c.GetFloats(), nulls, order)
		case guest.Boolean:
			cols[j] = build(array.NewBooleanBuilder(mem), c.GetBools(), nulls, order)
		case guest.Blob:
			cols[j] = build(array.NewBinaryBuilder(mem, arrow.BinaryTypes.Binary), c.GetBlobs(), nulls, order)
		}
	}
	rec := array.NewRecordBatch(schema, cols, int64(len(order)))
	for _, a := range cols {
		a.Release()
	}
	return rec
}

// builder is an Arrow array builder of values of type T.
type builder[T any] interface {
	Append(T)
	AppendNull()
	NewArray() arrow.Array
	Release()
}

// build is the Arrow array of values in order, null where nulls says so (an empty nulls
// has none).
func build[T any](bl builder[T], values []T, nulls []bool, order []int) arrow.Array {
	defer bl.Release()
	for _, i := range order {
		if len(nulls) > 0 && nulls[i] {
			bl.AppendNull()
		} else {
			bl.Append(values[i])
		}
	}
	return bl.NewArray()
}
