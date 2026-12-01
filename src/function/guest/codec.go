package guest

import (
	"fmt"
	"math"

	"google.golang.org/protobuf/encoding/protowire"
)

// The messages of proto/ahto/function/v1/function.proto, written and read with
// protowire. A module does not link the generated code and its reflection, which keeps
// it small; codec_test.go checks every message against the generated code.

func appendString(b []byte, num protowire.Number, s string) []byte {
	if s == "" {
		return b
	}
	b = protowire.AppendTag(b, num, protowire.BytesType)
	return protowire.AppendString(b, s)
}

func appendVarint(b []byte, num protowire.Number, v uint64) []byte {
	if v == 0 {
		return b
	}
	b = protowire.AppendTag(b, num, protowire.VarintType)
	return protowire.AppendVarint(b, v)
}

// appendMessage appends a length-delimited submessage that enc writes.
func appendMessage(b []byte, num protowire.Number, enc func([]byte) []byte) []byte {
	b = protowire.AppendTag(b, num, protowire.BytesType)
	at := len(b)
	b = append(b, 0, 0, 0, 0, 0) // room for the length, fixed below
	b = enc(b)
	n := len(b) - at - 5
	size := protowire.SizeVarint(uint64(n)) //nolint:gosec // a length, never negative
	copy(b[at+size:], b[at+5:])
	b = b[:len(b)-(5-size)]
	protowire.AppendVarint(b[at:at], uint64(n)) //nolint:gosec // a length, never negative
	return b
}

// fields calls fn for each field of a message. fn gets the number, the wire type and the
// field's value bytes: the payload of a length-delimited field, else the encoded value.
func fields(b []byte, fn func(num protowire.Number, typ protowire.Type, v []byte) error) error {
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return protowire.ParseError(n)
		}
		b = b[n:]
		var v []byte
		switch typ {
		case protowire.BytesType:
			p, m := protowire.ConsumeBytes(b)
			if m < 0 {
				return protowire.ParseError(m)
			}
			v, n = p, m
		default:
			n = protowire.ConsumeFieldValue(num, typ, b)
			if n < 0 {
				return protowire.ParseError(n)
			}
			v = b[:n]
		}
		if err := fn(num, typ, v); err != nil {
			return err
		}
		b = b[n:]
	}
	return nil
}

func varint(v []byte) (uint64, error) {
	x, n := protowire.ConsumeVarint(v)
	if n < 0 {
		return 0, protowire.ParseError(n)
	}
	return x, nil
}

// varints reads a repeated varint field, packed (BytesType) or not.
func varints(typ protowire.Type, v []byte, fn func(uint64)) error {
	if typ == protowire.VarintType {
		x, err := varint(v)
		fn(x)
		return err
	}
	for len(v) > 0 {
		x, n := protowire.ConsumeVarint(v)
		if n < 0 {
			return protowire.ParseError(n)
		}
		fn(x)
		v = v[n:]
	}
	return nil
}

// fixed64s reads a repeated fixed64 field, packed or not.
func fixed64s(typ protowire.Type, v []byte, fn func(uint64)) error {
	for len(v) > 0 {
		x, n := protowire.ConsumeFixed64(v)
		if n < 0 {
			return protowire.ParseError(n)
		}
		fn(x)
		v = v[n:]
		if typ == protowire.Fixed64Type {
			break
		}
	}
	return nil
}

func boolsOf(typ protowire.Type, v []byte) ([]bool, error) {
	var out []bool
	err := varints(typ, v, func(x uint64) { out = append(out, x != 0) })
	return out, err
}

// ColumnType is the type of a Column, as in the proto's ColumnType.
type ColumnType int32

// The column types.
const (
	Varchar ColumnType = 1
	Int32   ColumnType = 2
	Int64   ColumnType = 3
	Float64 ColumnType = 4
	Boolean ColumnType = 5
	Blob    ColumnType = 6
	// Uint64 is an unsigned 64-bit integer, in Uints. A module built before it reads such
	// a column as type column_type(7) with no values: Len is 0, nothing wraps.
	Uint64 ColumnType = 7
)

// String is the name the manifest uses.
func (t ColumnType) String() string {
	switch t {
	case Varchar:
		return "varchar"
	case Int32:
		return "int32"
	case Int64:
		return "int64"
	case Float64:
		return "float64"
	case Boolean:
		return "boolean"
	case Blob:
		return "blob"
	case Uint64:
		return "uint64"
	}
	return fmt.Sprintf("column_type(%d)", int32(t))
}

// Column is one column of a Batch. The value list that Type names holds the values.
type Column struct {
	Name    string
	Type    ColumnType
	Strings []string
	Ints    []int64
	Floats  []float64
	Bools   []bool
	Blobs   [][]byte
	Uints   []uint64
	// Nulls says which rows are null; nil when none is.
	Nulls []bool
}

// Len is the number of values in the column.
func (c *Column) Len() int {
	switch c.Type {
	case Varchar:
		return len(c.Strings)
	case Int32, Int64:
		return len(c.Ints)
	case Float64:
		return len(c.Floats)
	case Boolean:
		return len(c.Bools)
	case Blob:
		return len(c.Blobs)
	case Uint64:
		return len(c.Uints)
	}
	return 0
}

func (c *Column) append(b []byte) []byte {
	b = appendString(b, 1, c.Name)
	b = appendVarint(b, 2, uint64(c.Type)) //nolint:gosec // a ColumnType is small and positive
	for _, s := range c.Strings {
		b = protowire.AppendTag(b, 3, protowire.BytesType)
		b = protowire.AppendString(b, s)
	}
	if len(c.Ints) > 0 {
		b = appendMessage(b, 4, func(b []byte) []byte {
			for _, v := range c.Ints {
				b = protowire.AppendVarint(b, uint64(v)) //nolint:gosec // proto int64 is the two's complement
			}
			return b
		})
	}
	if len(c.Floats) > 0 {
		b = protowire.AppendTag(b, 5, protowire.BytesType)
		b = protowire.AppendVarint(b, uint64(8*len(c.Floats)))
		for _, v := range c.Floats {
			b = protowire.AppendFixed64(b, math.Float64bits(v))
		}
	}
	b = appendBools(b, 6, c.Bools)
	for _, v := range c.Blobs {
		b = protowire.AppendTag(b, 7, protowire.BytesType)
		b = protowire.AppendBytes(b, v)
	}
	b = appendBools(b, 8, c.Nulls)
	if len(c.Uints) > 0 {
		b = appendMessage(b, 9, func(b []byte) []byte {
			for _, v := range c.Uints {
				b = protowire.AppendVarint(b, v)
			}
			return b
		})
	}
	return b
}

func appendBools(b []byte, num protowire.Number, v []bool) []byte {
	if len(v) == 0 {
		return b
	}
	b = protowire.AppendTag(b, num, protowire.BytesType)
	b = protowire.AppendVarint(b, uint64(len(v)))
	for _, x := range v {
		b = protowire.AppendVarint(b, protowire.EncodeBool(x))
	}
	return b
}

func (c *Column) read(b []byte) error {
	return fields(b, func(num protowire.Number, typ protowire.Type, v []byte) error {
		var err error
		switch num {
		case 1:
			c.Name = string(v)
		case 2:
			var x uint64
			x, err = varint(v)
			c.Type = ColumnType(int32(x)) //nolint:gosec // proto enum values are int32
		case 3:
			c.Strings = append(c.Strings, string(v))
		case 4:
			err = varints(typ, v, func(x uint64) { c.Ints = append(c.Ints, int64(x)) }) //nolint:gosec // two's complement
		case 5:
			err = fixed64s(typ, v, func(x uint64) { c.Floats = append(c.Floats, math.Float64frombits(x)) })
		case 6:
			var bs []bool
			bs, err = boolsOf(typ, v)
			c.Bools = append(c.Bools, bs...)
		case 7:
			c.Blobs = append(c.Blobs, append([]byte(nil), v...))
		case 8:
			var bs []bool
			bs, err = boolsOf(typ, v)
			c.Nulls = append(c.Nulls, bs...)
		case 9:
			err = varints(typ, v, func(x uint64) { c.Uints = append(c.Uints, x) })
		}
		return err
	})
}

// Batch is a set of rows in column layout.
type Batch struct {
	Rows    int
	Columns []Column
}

// AppendTo appends the batch in proto wire format.
func (t *Batch) AppendTo(b []byte) []byte {
	b = appendVarint(b, 1, uint64(t.Rows)) //nolint:gosec // a row count is not negative
	for i := range t.Columns {
		b = appendMessage(b, 2, t.Columns[i].append)
	}
	return b
}

// ReadBatch reads a batch in proto wire format.
func ReadBatch(b []byte) (*Batch, error) {
	t := &Batch{}
	err := fields(b, func(num protowire.Number, _ protowire.Type, v []byte) error {
		switch num {
		case 1:
			x, err := varint(v)
			t.Rows = int(x) //nolint:gosec // a row count fits
			return err
		case 2:
			var c Column
			if err := c.read(v); err != nil {
				return err
			}
			t.Columns = append(t.Columns, c)
		}
		return nil
	})
	return t, err
}

// Error is an error with a stable code. A function returns one to set the code of its
// failure; the host returns one when a host call fails.
type Error struct {
	Code    string
	Message string
	InputID string
}

func (e *Error) Error() string {
	if e.InputID != "" {
		return e.Code + ": " + e.Message + " (input " + e.InputID + ")"
	}
	return e.Code + ": " + e.Message
}

func (e *Error) append(b []byte) []byte {
	b = appendString(b, 1, e.Code)
	b = appendString(b, 2, e.Message)
	return appendString(b, 3, e.InputID)
}

func readError(b []byte) (*Error, error) {
	e := &Error{}
	err := fields(b, func(num protowire.Number, _ protowire.Type, v []byte) error {
		switch num {
		case 1:
			e.Code = string(v)
		case 2:
			e.Message = string(v)
		case 3:
			e.InputID = string(v)
		}
		return nil
	})
	return e, err
}

// Request is what a function gets: one batch of input rows and where they come from.
type Request struct {
	Function   string
	Version    string
	Trigger    int32
	Repository string
	CommitOID  string
	Args       map[string]string
	Rows       *Batch
}

// ReadRequest reads a RunRequest in proto wire format.
func ReadRequest(b []byte) (*Request, error) {
	r := &Request{Rows: &Batch{}}
	err := fields(b, func(num protowire.Number, _ protowire.Type, v []byte) error {
		var err error
		switch num {
		case 1:
			r.Function = string(v)
		case 2:
			r.Version = string(v)
		case 3:
			var x uint64
			x, err = varint(v)
			r.Trigger = int32(x) //nolint:gosec // proto enum values are int32
		case 4:
			r.Repository = string(v)
		case 5:
			r.CommitOID = string(v)
		case 7:
			var k, val string
			err = fields(v, func(num protowire.Number, _ protowire.Type, v []byte) error {
				switch num {
				case 1:
					k = string(v)
				case 2:
					val = string(v)
				}
				return nil
			})
			if r.Args == nil {
				r.Args = map[string]string{}
			}
			r.Args[k] = val
		case 8:
			r.Rows, err = ReadBatch(v)
		}
		return err
	})
	return r, err
}

// AppendResponse appends a RunResponse with the rows or the error.
func AppendResponse(b []byte, rows *Batch, e *Error) []byte {
	if e != nil {
		return appendMessage(b, 3, e.append)
	}
	if rows != nil {
		b = appendMessage(b, 4, rows.AppendTo)
	}
	return b
}

func appendReadBlobRequest(b []byte, oid string) []byte { return appendString(b, 1, oid) }

func readReadBlobResponse(b []byte) ([]byte, error) {
	var data []byte
	var herr *Error
	err := fields(b, func(num protowire.Number, _ protowire.Type, v []byte) error {
		var err error
		switch num {
		case 1:
			data = v
		case 2:
			herr, err = readError(v)
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	if herr != nil {
		return nil, herr
	}
	if data == nil {
		data = []byte{}
	}
	return data, nil
}

func appendQueryRequest(b []byte, sql string, limit int32) []byte {
	b = appendString(b, 1, sql)
	return appendVarint(b, 2, uint64(int64(limit))) //nolint:gosec // proto int32 is sign extended
}

func readQueryResponse(b []byte) (*Batch, error) {
	rows := &Batch{}
	var herr *Error
	err := fields(b, func(num protowire.Number, _ protowire.Type, v []byte) error {
		var err error
		switch num {
		case 1:
			rows, err = ReadBatch(v)
		case 2:
			herr, err = readError(v)
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	if herr != nil {
		return nil, herr
	}
	return rows, nil
}
