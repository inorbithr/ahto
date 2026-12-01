// Package guest is what a Go function for ahto links: it reads the request the host
// writes, calls the function and writes the response back, so a function is a handler of
// a few lines:
//
//	//go:build wasip1
//
//	package main
//
//	import "github.com/inorbithr/ahto/src/function/guest"
//
//	func init() { guest.Handle(run) }
//
//	func run(req *guest.Request, host guest.Host) (*guest.Batch, error) { ... }
//
//	func main() {}
//
// Build it with GOOS=wasip1 GOARCH=wasm go build -buildmode=c-shared -o fn.wasm. The ABI is
// in proto/ahto/function/v1/function.proto. The package links no Arrow and no generated
// protobuf code: a module stays near 2 MB.
package guest

import "fmt"

// Host is what a function can ask of the host while it runs.
type Host interface {
	// ReadBlob returns the bytes of a blob. Needs the grant blobs.
	ReadBlob(oid string) ([]byte, error)
	// Query runs read-only SQL over the lake and returns at most limit rows. Needs the
	// grant sql.
	Query(sql string, limit int) (*Batch, error)
	// Log writes a line to the run's log; the host keeps at most 64 KiB per run.
	Log(format string, args ...any)
}

// Func is a function: it gets one batch of input rows and returns its output rows. An
// *Error sets the code of a failure; any other error fails with the code "function".
type Func func(req *Request, host Host) (*Batch, error)

var handler Func

// Handle sets the function this module runs. Call it from init.
func Handle(fn Func) { handler = fn }

// Run calls the handler on an encoded request and returns the encoded response. The ABI
// calls it; tests of a function call it directly.
func Run(request []byte, host Host) []byte {
	req, err := ReadRequest(request)
	if err != nil {
		return AppendResponse(nil, nil, &Error{Code: "bad_input", Message: err.Error()})
	}
	if handler == nil {
		return AppendResponse(nil, nil, &Error{Code: "not_found", Message: "no handler: call guest.Handle from init"})
	}
	out, err := call(req, host)
	if err != nil {
		e, ok := err.(*Error) //nolint:errorlint // a handler returns an *Error itself
		if !ok {
			e = &Error{Code: "function", Message: err.Error()}
		}
		return AppendResponse(nil, nil, e)
	}
	if out == nil {
		out = &Batch{}
	}
	return AppendResponse(nil, out, nil)
}

// call runs the handler and turns a panic into an error, so a module that panics still
// answers instead of trapping.
func call(req *Request, host Host) (out *Batch, err error) {
	defer func() {
		if p := recover(); p != nil {
			out, err = nil, &Error{Code: "panic", Message: fmt.Sprint(p)}
		}
	}()
	return handler(req, host)
}

// Column returns the column called name, or nil.
func (t *Batch) Column(name string) *Column {
	if t == nil {
		return nil
	}
	for i := range t.Columns {
		if t.Columns[i].Name == name {
			return &t.Columns[i]
		}
	}
	return nil
}

// Strings returns the values of a varchar column, or nil when there is no such column.
func (t *Batch) Strings(name string) []string {
	if c := t.Column(name); c != nil {
		return c.Strings
	}
	return nil
}

// Ints returns the values of an int32 or int64 column.
func (t *Batch) Ints(name string) []int64 {
	if c := t.Column(name); c != nil {
		return c.Ints
	}
	return nil
}

// Uints returns the values of a uint64 column.
func (t *Batch) Uints(name string) []uint64 {
	if c := t.Column(name); c != nil {
		return c.Uints
	}
	return nil
}

// Floats returns the values of a float64 column.
func (t *Batch) Floats(name string) []float64 {
	if c := t.Column(name); c != nil {
		return c.Floats
	}
	return nil
}

// Bools returns the values of a boolean column.
func (t *Batch) Bools(name string) []bool {
	if c := t.Column(name); c != nil {
		return c.Bools
	}
	return nil
}

// Blobs returns the values of a blob column.
func (t *Batch) Blobs(name string) [][]byte {
	if c := t.Column(name); c != nil {
		return c.Blobs
	}
	return nil
}

// AddStrings adds a varchar column and sets the row count to its length.
func (t *Batch) AddStrings(name string, v []string) *Batch {
	return t.add(Column{Name: name, Type: Varchar, Strings: v}, len(v))
}

// AddInt32 adds an int32 column.
func (t *Batch) AddInt32(name string, v []int64) *Batch {
	return t.add(Column{Name: name, Type: Int32, Ints: v}, len(v))
}

// AddInt64 adds an int64 column.
func (t *Batch) AddInt64(name string, v []int64) *Batch {
	return t.add(Column{Name: name, Type: Int64, Ints: v}, len(v))
}

// AddUint64 adds a uint64 column.
func (t *Batch) AddUint64(name string, v []uint64) *Batch {
	return t.add(Column{Name: name, Type: Uint64, Uints: v}, len(v))
}

// AddFloat64 adds a float64 column.
func (t *Batch) AddFloat64(name string, v []float64) *Batch {
	return t.add(Column{Name: name, Type: Float64, Floats: v}, len(v))
}

// AddBool adds a boolean column.
func (t *Batch) AddBool(name string, v []bool) *Batch {
	return t.add(Column{Name: name, Type: Boolean, Bools: v}, len(v))
}

// AddBlob adds a blob column.
func (t *Batch) AddBlob(name string, v [][]byte) *Batch {
	return t.add(Column{Name: name, Type: Blob, Blobs: v}, len(v))
}

func (t *Batch) add(c Column, n int) *Batch {
	t.Columns = append(t.Columns, c)
	t.Rows = n
	return t
}
