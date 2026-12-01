package duckdb

import (
	"context"
	"database/sql"
	sqldriver "database/sql/driver"
	"errors"
	"fmt"
	"iter"
	"reflect"
	"runtime"
	"time"

	driver "github.com/duckdb/duckdb-go/v2"
)

// Function is a Go function that SQL can call: a scalar function from Scalar0 to Scalar3
// or ScalarRaw, or a table function from Table or TableRaw. It is given to OpenWith in
// Options.Functions, or to DB.Register on an open database. A function belongs to the
// database, so every connection of the pool sees it once it is registered.
type Function interface {
	// Name is the name SQL calls the function by.
	Name() string
	register(c *sql.Conn) error
}

// Register makes functions callable from SQL on an open database, such as one a config
// opened (adapters.As[*duckdb.DB] gives it). A name that is taken already fails.
func (db *DB) Register(ctx context.Context, fns ...Function) error {
	conn, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	return errors.Join(register(conn, fns), conn.Close())
}

// register registers functions on one connection, in order, and stops at the first
// error.
func register(conn *sql.Conn, fns []Function) error {
	for _, f := range fns {
		if err := f.register(conn); err != nil {
			return fmt.Errorf("function %s: %w", f.Name(), err)
		}
	}
	return nil
}

// ReplacementScan sets the function DuckDB asks about a table name it does not know: it
// returns the name of a table function and its arguments to read in its place, such as
// "read_parquet" and a path, or an empty name to leave the name unknown. It is for the
// whole database. A replacement scan given at open is in Options.ReplacementScan.
func (db *DB) ReplacementScan(cb driver.ReplacementScanCallback) {
	driver.RegisterReplacementScan(db.connector, cb)
}

// ScalarOption changes how DuckDB calls a scalar function from Scalar0 to Scalar3.
type ScalarOption func(*driver.ScalarFuncConfig)

// Volatile says the function may return a different value for the same arguments, as
// random() does, so DuckDB calls it for every row and never folds it to a constant.
func Volatile() ScalarOption { return func(c *driver.ScalarFuncConfig) { c.Volatile = true } }

// NullsIn calls the function for a NULL argument too. Without it a NULL argument makes the
// result NULL and the function is not called. A NULL reaches a pointer argument as nil and
// any other argument as its zero value.
func NullsIn() ScalarOption {
	return func(c *driver.ScalarFuncConfig) { c.SpecialNullHandling = true }
}

// Scalar0 is a scalar function with no argument. The Go types of the arguments and of
// the result map to DuckDB types: bool BOOLEAN; int8, int16, int32, int64 TINYINT to
// BIGINT; int BIGINT; uint8 to uint64 UTINYINT to UBIGINT; uint UBIGINT; float32 FLOAT;
// float64 DOUBLE; string VARCHAR; []byte BLOB; time.Time TIMESTAMP. A pointer to one of
// them is the same type and may be nil for NULL. ctx is the context of the query. An
// error stops the query with the error's text after the function's name. Any other
// type, or a function DuckDB needs more from (overloads, a variadic argument, a whole
// chunk at a time), goes through ScalarRaw.
func Scalar0[R any](name string, fn func(ctx context.Context) (R, error), opts ...ScalarOption) Function {
	return newScalar(name, opts, func(ctx context.Context, _ []sqldriver.Value) (R, error) {
		return fn(ctx)
	})
}

// Scalar1 is a scalar function with one argument; see Scalar0 for the types.
func Scalar1[A, R any](name string, fn func(ctx context.Context, a A) (R, error), opts ...ScalarOption) Function {
	return newScalar(name, opts, func(ctx context.Context, v []sqldriver.Value) (r R, err error) {
		a, err := arg[A](v, 0)
		if err != nil {
			return r, err
		}
		return fn(ctx, a)
	}, typeInfo[A])
}

// Scalar2 is a scalar function with two arguments; see Scalar0 for the types.
func Scalar2[A, B, R any](name string, fn func(ctx context.Context, a A, b B) (R, error), opts ...ScalarOption) Function {
	return newScalar(name, opts, func(ctx context.Context, v []sqldriver.Value) (r R, err error) {
		a, err := arg[A](v, 0)
		if err != nil {
			return r, err
		}
		b, err := arg[B](v, 1)
		if err != nil {
			return r, err
		}
		return fn(ctx, a, b)
	}, typeInfo[A], typeInfo[B])
}

// Scalar3 is a scalar function with three arguments; see Scalar0 for the types.
func Scalar3[A, B, C, R any](name string, fn func(ctx context.Context, a A, b B, c C) (R, error), opts ...ScalarOption) Function {
	return newScalar(name, opts, func(ctx context.Context, v []sqldriver.Value) (r R, err error) {
		a, err := arg[A](v, 0)
		if err != nil {
			return r, err
		}
		b, err := arg[B](v, 1)
		if err != nil {
			return r, err
		}
		c, err := arg[C](v, 2)
		if err != nil {
			return r, err
		}
		return fn(ctx, a, b, c)
	}, typeInfo[A], typeInfo[B], typeInfo[C])
}

// scalar is a typed scalar function: the driver's ScalarFunc and a Function.
type scalar struct {
	name   string
	config driver.ScalarFuncConfig
	exec   driver.ScalarFuncExecutor
	err    error // a Go type with no DuckDB type, told at registration
}

func (s *scalar) Name() string                        { return s.name }
func (s *scalar) Config() driver.ScalarFuncConfig     { return s.config }
func (s *scalar) Executor() driver.ScalarFuncExecutor { return s.exec }

func (s *scalar) register(c *sql.Conn) error {
	if s.err != nil {
		return s.err
	}
	return driver.RegisterScalarUDF(c, s.name, s)
}

// newScalar builds a typed scalar function from a call on the row's values and the
// types of its arguments.
func newScalar[R any](name string, opts []ScalarOption, call func(context.Context, []sqldriver.Value) (R, error), args ...func() (driver.TypeInfo, error)) Function {
	s := &scalar{name: name}
	var errs []error
	for _, t := range args {
		info, err := t()
		errs = append(errs, err)
		s.config.InputTypeInfos = append(s.config.InputTypeInfos, info)
	}
	var err error
	s.config.ResultTypeInfo, err = typeInfo[R]()
	s.err = errors.Join(append(errs, err)...)
	for _, o := range opts {
		o(&s.config)
	}
	s.exec.RowContextExecutor = func(ctx context.Context, v []sqldriver.Value) (any, error) {
		r, err := call(ctx, v)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		return result(r), nil
	}
	return s
}

// goTypes maps the Go types of Scalar0 to Scalar3 to DuckDB types.
var goTypes = map[reflect.Type]driver.Type{
	reflect.TypeFor[bool]():      driver.TYPE_BOOLEAN,
	reflect.TypeFor[int8]():      driver.TYPE_TINYINT,
	reflect.TypeFor[int16]():     driver.TYPE_SMALLINT,
	reflect.TypeFor[int32]():     driver.TYPE_INTEGER,
	reflect.TypeFor[int64]():     driver.TYPE_BIGINT,
	reflect.TypeFor[int]():       driver.TYPE_BIGINT,
	reflect.TypeFor[uint8]():     driver.TYPE_UTINYINT,
	reflect.TypeFor[uint16]():    driver.TYPE_USMALLINT,
	reflect.TypeFor[uint32]():    driver.TYPE_UINTEGER,
	reflect.TypeFor[uint64]():    driver.TYPE_UBIGINT,
	reflect.TypeFor[uint]():      driver.TYPE_UBIGINT,
	reflect.TypeFor[float32]():   driver.TYPE_FLOAT,
	reflect.TypeFor[float64]():   driver.TYPE_DOUBLE,
	reflect.TypeFor[string]():    driver.TYPE_VARCHAR,
	reflect.TypeFor[[]byte]():    driver.TYPE_BLOB,
	reflect.TypeFor[time.Time](): driver.TYPE_TIMESTAMP,
}

// typeInfo returns the DuckDB type of the Go type T, or of what T points to.
func typeInfo[T any]() (driver.TypeInfo, error) {
	t := reflect.TypeFor[T]()
	if t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	dt, ok := goTypes[t]
	if !ok {
		return nil, fmt.Errorf("the Go type %s has no DuckDB type here; use ScalarRaw", reflect.TypeFor[T]())
	}
	return driver.NewTypeInfo(dt)
}

// arg returns argument i of a row as T. DuckDB casts an argument to the type typeInfo
// gave, so the value is that Go type, or int64 and uint64 for int and uint.
func arg[T any](v []sqldriver.Value, i int) (T, error) {
	var zero T
	if i >= len(v) {
		return zero, fmt.Errorf("argument %d is missing", i+1)
	}
	if v[i] == nil {
		return zero, nil
	}
	if t, ok := v[i].(T); ok {
		return t, nil
	}
	want := reflect.TypeFor[T]()
	to := want
	if want.Kind() == reflect.Pointer {
		to = want.Elem()
	}
	rv := reflect.ValueOf(v[i])
	ints := rv.CanInt() && reflect.Zero(to).CanInt()
	uints := rv.CanUint() && reflect.Zero(to).CanUint()
	if !ints && !uints && rv.Type() != to {
		return zero, fmt.Errorf("argument %d is %T, not %s", i+1, v[i], want)
	}
	out := rv.Convert(to)
	if want.Kind() == reflect.Pointer {
		p := reflect.New(to)
		p.Elem().Set(out)
		out = p
	}
	return out.Interface().(T), nil
}

// result returns a function's result as a value DuckDB takes: nil for a nil pointer,
// what a pointer points to, and int64 and uint64 for int and uint.
func result(r any) any {
	rv := reflect.ValueOf(r)
	if rv.Kind() == reflect.Pointer {
		if rv.IsNil() {
			return nil
		}
		r = rv.Elem().Interface()
	}
	switch x := r.(type) {
	case int:
		return int64(x)
	case uint:
		return uint64(x)
	}
	return r
}

// ScalarRaw registers scalar functions of the driver as they are, all under one name:
// more than one is a set of overloads, one per list of argument types. It is for what
// Scalar0 to Scalar3 do not do: other types, a variadic argument, a binder, or a chunk
// executor that works on a whole vector at a time.
func ScalarRaw(name string, fns ...driver.ScalarFunc) Function {
	return rawScalar{name: name, fns: fns}
}

type rawScalar struct {
	name string
	fns  []driver.ScalarFunc
}

func (s rawScalar) Name() string { return s.name }

func (s rawScalar) register(c *sql.Conn) error {
	return driver.RegisterScalarUDFSet(c, s.name, s.fns...)
}

// Column is a column of a table function, or an argument of one. Type is a DuckDB type
// that needs nothing more, such as driver.TYPE_BIGINT or driver.TYPE_VARCHAR; Info is a
// type made with the driver's NewDecimalInfo, NewListInfo and the like, and wins over
// Type when it is set. List makes the column a list of Type, such as VARCHAR[]. An
// argument has no Name.
type Column struct {
	Name string
	Type driver.Type
	Info driver.TypeInfo
	List bool
}

func (c Column) info() (driver.TypeInfo, error) {
	if c.Info != nil {
		return c.Info, nil
	}
	info, err := driver.NewTypeInfo(c.Type)
	if err != nil || !c.List {
		return info, err
	}
	return driver.NewListInfo(info)
}

// TableSpec is a table function from a Go iterator.
type TableSpec struct {
	// Columns are the columns of the table, in order.
	Columns []Column
	// Args are the types of the arguments, in order.
	Args []Column
	// Named are the named arguments, such as limit in f(1, limit := 10). The driver, at
	// v2.20000.0, fails a call that leaves one out ("unsupported data type: INVALID"), so
	// a call gives all of them.
	Named map[string]Column
	// Rows is called when a query uses the function, with the query's context and the
	// arguments, and returns the rows. A row has one value per column, in order; nil is
	// NULL. An error from the iterator stops the query with its text. The iterator is
	// stopped when DuckDB is done, also when it needs fewer rows than there are.
	Rows func(ctx context.Context, named map[string]any, args ...any) (iter.Seq2[[]any, error], error)
}

// Table is a table function from a Go iterator: SELECT * FROM name(args) reads its rows.
// DuckDB reads it on one thread. A table function that fills whole chunks or runs on
// many threads goes through TableRaw.
func Table(name string, spec TableSpec) Function {
	return table{name: name, spec: spec}
}

type table struct {
	name string
	spec TableSpec
}

func (t table) Name() string { return t.name }

func (t table) register(c *sql.Conn) error {
	cols := make([]driver.ColumnInfo, len(t.spec.Columns))
	for i, col := range t.spec.Columns {
		info, err := col.info()
		if err != nil {
			return fmt.Errorf("column %s: %w", col.Name, err)
		}
		cols[i] = driver.ColumnInfo{Name: col.Name, T: info}
	}
	var config driver.TableFunctionConfig
	for i, a := range t.spec.Args {
		info, err := a.info()
		if err != nil {
			return fmt.Errorf("argument %d: %w", i+1, err)
		}
		config.Arguments = append(config.Arguments, info)
	}
	for name, a := range t.spec.Named {
		info, err := a.info()
		if err != nil {
			return fmt.Errorf("argument %s: %w", name, err)
		}
		if config.NamedArguments == nil {
			config.NamedArguments = map[string]driver.TypeInfo{}
		}
		config.NamedArguments[name] = info
	}
	return driver.RegisterTableUDF(c, t.name, driver.RowTableFunction{
		Config: config,
		BindArgumentsContext: func(ctx context.Context, named map[string]any, args ...any) (driver.RowTableSource, error) {
			rows, err := t.spec.Rows(ctx, named, args...)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", t.name, err)
			}
			return newRowSource(t.name, cols, rows), nil
		},
	})
}

// rowSource is the driver's RowTableSource over an iterator. The iterator starts at the
// first row DuckDB asks for and is stopped at its end, at an error, or, when DuckDB
// stops asking early, once the source is garbage: the driver tells a source nothing
// when a query is done with it.
type rowSource struct {
	name string
	cols []driver.ColumnInfo
	seq  iter.Seq2[[]any, error]
	pull *puller
}

type puller struct {
	next func() ([]any, error, bool)
	stop func()
}

func newRowSource(name string, cols []driver.ColumnInfo, seq iter.Seq2[[]any, error]) *rowSource {
	return &rowSource{name: name, cols: cols, seq: seq}
}

func (s *rowSource) ColumnInfos() []driver.ColumnInfo     { return s.cols }
func (s *rowSource) Cardinality() *driver.CardinalityInfo { return nil }
func (s *rowSource) Init()                                {}

func (s *rowSource) FillRow(row driver.Row) (bool, error) {
	if s.pull == nil {
		next, stop := iter.Pull2(s.seq)
		s.pull = &puller{next: next, stop: stop}
		runtime.AddCleanup(s, func(p *puller) { p.stop() }, s.pull)
	}
	vals, err, ok := s.pull.next()
	if !ok {
		s.pull.stop()
		return false, nil
	}
	if err == nil && len(vals) != len(s.cols) {
		err = fmt.Errorf("a row has %d values for %d columns", len(vals), len(s.cols))
	}
	for i := 0; err == nil && i < len(vals); i++ {
		if row.IsProjected(i) {
			err = row.SetRowValue(i, vals[i])
		}
	}
	if err != nil {
		s.pull.stop()
		return false, fmt.Errorf("%s: %w", s.name, err)
	}
	return true, nil
}

// TableRaw registers a table function of the driver as it is: a row or chunk function,
// on one thread or many.
func TableRaw[T driver.TableFunction](name string, f T) Function {
	return rawTable[T]{name: name, f: f}
}

type rawTable[T driver.TableFunction] struct {
	name string
	f    T
}

func (t rawTable[T]) Name() string { return t.name }

func (t rawTable[T]) register(c *sql.Conn) error { return driver.RegisterTableUDF(c, t.name, t.f) }
