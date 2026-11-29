package duckdb_test

import (
	"context"
	"database/sql"
	sqldriver "database/sql/driver"
	"errors"
	"iter"
	"strings"
	"testing"

	driver "github.com/duckdb/duckdb-go/v2"

	"github.com/inorbithr/ahto/src/adapters/duckdb"
)

func double(_ context.Context, x int64) (int64, error) { return 2 * x, nil }

// TestFunctionsBelongToTheDatabase registers a function while two connections of the
// pool are open, then calls it on both and on a new one: a function registered on one
// connection is seen by all of them.
func TestFunctionsBelongToTheDatabase(t *testing.T) {
	db := open(t, func(s *duckdb.Settings) { s.Pool.MaxOpen, s.Pool.MaxIdle = 3, 3 })
	ctx := t.Context()
	var conns []*sql.Conn
	take := func() {
		t.Helper()
		c, err := db.Conn(ctx)
		if err != nil {
			t.Fatal(err)
		}
		conns = append(conns, c)
	}
	take()
	take()
	if err := db.Register(ctx, duckdb.Scalar1("double", double)); err != nil {
		t.Fatal(err)
	}
	take()
	for i, c := range conns {
		var got int64
		if err := c.QueryRowContext(ctx, "SELECT double(21)").Scan(&got); err != nil || got != 42 {
			t.Fatalf("connection %d: double(21) = %d, %v", i+1, got, err)
		}
	}
	if got := db.Stats().OpenConnections; got != 3 {
		t.Fatalf("%d connections open, want 3", got)
	}
	for _, c := range conns {
		if err := c.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestTypedScalars(t *testing.T) {
	errNegative := errors.New("negative input")
	db := open(t, nil)
	ctx := t.Context()
	err := db.Register(ctx,
		duckdb.Scalar1("sqrt_int", func(_ context.Context, x int) (float64, error) {
			if x < 0 {
				return 0, errNegative
			}
			f := float64(x)
			z := f / 2
			for range 30 {
				z -= (z*z - f) / (2 * z)
			}
			return z, nil
		}),
		duckdb.Scalar2("greet", func(_ context.Context, name string, times uint8) (string, error) {
			return strings.Repeat("hi "+name+" ", int(times)), nil
		}),
		duckdb.Scalar3("pick", func(_ context.Context, ok bool, a, b []byte) ([]byte, error) {
			if ok {
				return a, nil
			}
			return b, nil
		}),
		// With NullsIn a NULL reaches the function, as nil for a pointer.
		duckdb.Scalar1("or_zero", func(_ context.Context, x *int32) (int32, error) {
			if x == nil {
				return 0, nil
			}
			return *x, nil
		}, duckdb.NullsIn()),
		// A nil pointer result is NULL.
		duckdb.Scalar1("null_if_odd", func(_ context.Context, x int16) (*int16, error) {
			if x%2 == 1 {
				return nil, nil
			}
			return &x, nil
		}),
		duckdb.Scalar0("answer", func(context.Context) (int, error) { return 42, nil }, duckdb.Volatile()),
	)
	if err != nil {
		t.Fatal(err)
	}

	var (
		root      float64
		greeting  string
		picked    []byte
		zero      int32
		null      sql.NullInt16
		answer    int64
		notCalled sql.NullFloat64
	)
	err = db.QueryRowContext(ctx, `SELECT sqrt_int(16), greet('ana', 2), pick(false, 'a'::BLOB, 'b'::BLOB),
		or_zero(NULL), null_if_odd(3), answer(), sqrt_int(NULL)`).
		Scan(&root, &greeting, &picked, &zero, &null, &answer, &notCalled)
	if err != nil {
		t.Fatal(err)
	}
	if root != 4 || greeting != "hi ana hi ana " || string(picked) != "b" || zero != 0 || null.Valid || answer != 42 || notCalled.Valid {
		t.Fatalf("got %v %q %q %v %v %v %v", root, greeting, picked, zero, null, answer, notCalled)
	}

	// The error of a function reaches the caller of the query, after the function's name.
	err = db.QueryRowContext(ctx, "SELECT sqrt_int(-1)").Scan(&root)
	if err == nil || !strings.Contains(err.Error(), "sqrt_int: negative input") {
		t.Fatalf("error of sqrt_int(-1): %v", err)
	}

	// A Go type with no DuckDB type fails at registration.
	err = db.Register(ctx, duckdb.Scalar1("bad", func(_ context.Context, x struct{}) (int, error) { return 0, nil }))
	if err == nil || !strings.Contains(err.Error(), "function bad") {
		t.Fatalf("struct argument: %v", err)
	}
}

// rawFn is a scalar function of the driver over two arguments of one type.
type rawFn struct {
	in  driver.Type
	run func([]sqldriver.Value) (any, error)
}

func (f rawFn) Config() driver.ScalarFuncConfig {
	info, _ := driver.NewTypeInfo(f.in)
	return driver.ScalarFuncConfig{InputTypeInfos: []driver.TypeInfo{info, info}, ResultTypeInfo: info}
}

func (f rawFn) Executor() driver.ScalarFuncExecutor {
	return driver.ScalarFuncExecutor{RowExecutor: f.run}
}

func TestScalarRawSet(t *testing.T) {
	db := open(t, nil)
	ctx := t.Context()
	err := db.Register(ctx, duckdb.ScalarRaw("plus",
		rawFn{driver.TYPE_VARCHAR, func(v []sqldriver.Value) (any, error) { return v[0].(string) + v[1].(string), nil }},
		rawFn{driver.TYPE_BIGINT, func(v []sqldriver.Value) (any, error) { return v[0].(int64) + v[1].(int64), nil }},
	))
	if err != nil {
		t.Fatal(err)
	}
	var s string
	var n int64
	if err := db.QueryRowContext(ctx, "SELECT plus('a', 'b'), plus(2::BIGINT, 3::BIGINT)").Scan(&s, &n); err != nil || s != "ab" || n != 5 {
		t.Fatalf("plus = %q, %d, %v", s, n, err)
	}
}

func TestTableFromIterator(t *testing.T) {
	db := open(t, nil)
	ctx := t.Context()
	stopped := 0
	err := db.Register(ctx, duckdb.Table("numbers", duckdb.TableSpec{
		Columns: []duckdb.Column{{Name: "n", Type: driver.TYPE_BIGINT}, {Name: "label", Type: driver.TYPE_VARCHAR}},
		Args:    []duckdb.Column{{Type: driver.TYPE_BIGINT}},
		Named:   map[string]duckdb.Column{"fail_at": {Type: driver.TYPE_BIGINT}},
		Rows: func(_ context.Context, named map[string]any, args ...any) (iter.Seq2[[]any, error], error) {
			count := args[0].(int64)
			if count < 0 {
				return nil, errors.New("count is negative")
			}
			failAt, _ := named["fail_at"].(int64)
			return func(yield func([]any, error) bool) {
				defer func() { stopped++ }()
				for i := range count {
					if failAt > 0 && i == failAt {
						yield(nil, errors.New("broke at row 3"))
						return
					}
					var label any = "n" + string(rune('0'+i%10))
					if i == 1 {
						label = nil
					}
					if !yield([]any{i, label}, nil) {
						return
					}
				}
			}, nil
		},
	}))
	if err != nil {
		t.Fatal(err)
	}

	// 5000 rows are more than one chunk of 2048.
	var n, sum, nulls int64
	err = db.QueryRowContext(ctx, "SELECT count(*), sum(n), count(*) - count(label) FROM numbers(5000, fail_at := 0)").Scan(&n, &sum, &nulls)
	if err != nil || n != 5000 || sum != 4999*5000/2 || nulls != 1 {
		t.Fatalf("count %d sum %d nulls %d, %v", n, sum, nulls, err)
	}
	var label string
	if err := db.QueryRowContext(ctx, "SELECT label FROM numbers(3, fail_at := 0) WHERE n = 2").Scan(&label); err != nil || label != "n2" {
		t.Fatalf("label = %q, %v", label, err)
	}
	if stopped != 2 {
		t.Fatalf("the iterator was stopped %d times, want 2", stopped)
	}
	err = db.QueryRowContext(ctx, "SELECT count(*) FROM numbers(10, fail_at := 3)").Scan(&n)
	if err == nil || !strings.Contains(err.Error(), "numbers: broke at row 3") {
		t.Fatalf("error mid-stream: %v", err)
	}
	err = db.QueryRowContext(ctx, "SELECT count(*) FROM numbers(-1, fail_at := 0)").Scan(&n)
	if err == nil || !strings.Contains(err.Error(), "numbers: count is negative") {
		t.Fatalf("error at bind: %v", err)
	}
	// The driver, at v2.20000.0, fails a call that leaves a named argument out. This
	// fails once a driver lets it be left out; then TableSpec.Named says so.
	err = db.QueryRowContext(ctx, "SELECT count(*) FROM numbers(3)").Scan(&n)
	if err == nil || !strings.Contains(err.Error(), "INVALID") {
		t.Fatalf("a call without the named argument: %d rows, %v", n, err)
	}
}

func TestOpenWithFunctionsInInit(t *testing.T) {
	var s duckdb.Settings
	s.SetDefaults()
	s.Init = []string{"SET VARIABLE ready = tag('init')"}
	tag := duckdb.Scalar1("tag", func(_ context.Context, x string) (string, error) { return "<" + x + ">", nil })
	db, err := duckdb.OpenWith(t.Context(), s, duckdb.Options{
		Functions: []duckdb.Function{tag},
		ReplacementScan: func(name string) (string, []any, error) {
			if name == "virtual_range" {
				return "range", []any{int64(4)}, nil
			}
			return "", nil, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	ctx := t.Context()
	var got string
	if err := db.QueryRowContext(ctx, "SELECT getvariable('ready')").Scan(&got); err != nil || got != "<init>" {
		t.Fatalf("variable set by Init = %q, %v", got, err)
	}
	var n int64
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM virtual_range").Scan(&n); err != nil || n != 4 {
		t.Fatalf("replacement scan: %d rows, %v", n, err)
	}
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM no_such_table").Scan(&n); err == nil {
		t.Fatal("an unknown name the replacement scan leaves alone: no error")
	}
	// A replacement scan set after open is for the whole database too.
	db.ReplacementScan(func(name string) (string, []any, error) {
		if name == "later" {
			return "range", []any{int64(2)}, nil
		}
		return "", nil, nil
	})
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM later").Scan(&n); err != nil || n != 2 {
		t.Fatalf("replacement scan after open: %d rows, %v", n, err)
	}
}

func TestProfile(t *testing.T) {
	db := open(t, nil)
	info, err := db.Profile(t.Context(), "SELECT sum(i) FROM range(?) t(i)", 100000)
	if err != nil {
		t.Fatal(err)
	}
	// The root is the query; its children are the operators, each with its metrics.
	nodes, metrics := 0, 0
	var walk func(n driver.ProfilingInfo)
	walk = func(n driver.ProfilingInfo) {
		nodes++
		metrics += len(n.Metrics)
		for _, c := range n.Children {
			walk(c)
		}
	}
	walk(info)
	if nodes < 2 || metrics == 0 {
		t.Fatalf("profile has %d nodes and %d metrics", nodes, metrics)
	}
	t.Logf("profile: %d nodes, %d metrics, first operator %v", nodes, metrics, info.Children[0].Metrics)
	if _, err := db.Profile(t.Context(), "SELECT * FROM no_such_table"); err == nil {
		t.Fatal("profile of a failing query: no error")
	}
	// Profiling is off again on the connection the pool gets back.
	conn, err := db.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	if _, err := driver.GetProfilingInfo(conn); err == nil {
		t.Fatal("profiling is still on")
	}
}
