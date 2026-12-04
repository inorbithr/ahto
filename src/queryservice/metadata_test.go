package queryservice

import (
	"context"
	"net"
	"slices"
	"testing"

	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/flight"
	"github.com/apache/arrow-go/v18/arrow/flight/flightsql"
	"github.com/rs/zerolog"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	sourcev1 "github.com/inorbithr/ahto/sdk/go/ahto/source/v1"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/source"
)

// metaClient serves a service over an empty lake and returns a Flight SQL client of it.
func metaClient(t *testing.T) (*flightsql.Client, lake.Settings) {
	t.Helper()
	var s lake.Settings
	s.SetDefaults()
	s.Dir = t.TempDir()
	l, err := lake.Open(t.Context(), s, lake.Write)
	if err != nil {
		t.Fatal(err)
	}
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	svc, err := New(t.Context(), Options{Lake: s})
	if err != nil {
		t.Fatal(err)
	}
	lis, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- svc.Serve(ctx, lis) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("serve: %v", err)
		}
	})
	cl, err := flightsql.NewClient(lis.Addr().String(), nil, nil, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cl.Close() })
	return cl, s
}

func readAll(t *testing.T, cl *flightsql.Client, info *flight.FlightInfo) []arrow.RecordBatch {
	t.Helper()
	var out []arrow.RecordBatch
	for _, ep := range info.Endpoint {
		rr, err := cl.DoGet(t.Context(), ep.Ticket)
		if err != nil {
			t.Fatal(err)
		}
		for rr.Next() {
			r := rr.RecordBatch()
			r.Retain()
			out = append(out, r)
		}
		if err := rr.Err(); err != nil {
			t.Fatal(err)
		}
		rr.Release()
	}
	return out
}

// GetTables with include_schema lists the tables of the workbench's schema view, in its
// order, with the same columns.
func TestGetTablesSchemaMatchesWorkbench(t *testing.T) {
	cl, s := metaClient(t)
	info, err := cl.GetTables(t.Context(), &flightsql.GetTablesOpts{IncludeSchema: true})
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	cols := map[string][]string{}
	for _, rec := range readAll(t, cl, info) {
		for i := range int(rec.NumRows()) {
			name := rec.Column(2).(*array.String).Value(i)
			sch, err := flight.DeserializeSchema(rec.Column(4).(*array.Binary).Value(i), nil)
			if err != nil {
				t.Fatal(err)
			}
			names = append(names, name)
			for _, f := range sch.Fields() {
				cols[name] = append(cols[name], f.Name)
			}
		}
	}
	wb, err := source.New(s, "test", zerolog.Nop())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = wb.Close() }()
	got, err := wb.GetSchema(t.Context(), &sourcev1.GetSchemaRequest{})
	if err != nil {
		t.Fatal(err)
	}
	var want []string
	for _, tb := range got.GetTables() {
		want = append(want, tb.GetName())
		var c []string
		for _, col := range tb.GetColumns() {
			c = append(c, col.GetName())
		}
		if !slices.Equal(cols[tb.GetName()], c) {
			t.Errorf("%s: flight sql columns %v, workbench %v", tb.GetName(), cols[tb.GetName()], c)
		}
	}
	if !slices.Equal(names, want) {
		t.Errorf("tables: flight sql %v, workbench %v", names, want)
	}
	if len(names) < len(lake.Tables) {
		t.Errorf("%d tables, want at least %d", len(names), len(lake.Tables))
	}
}

func TestGetXdbcTypeInfo(t *testing.T) {
	cl, _ := metaClient(t)
	list := func(dt *int32) []string {
		info, err := cl.GetXdbcTypeInfo(t.Context(), dt)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, rec := range readAll(t, cl, info) {
			for i := range int(rec.NumRows()) {
				out = append(out, rec.Column(0).(*array.String).Value(i))
			}
		}
		return out
	}
	all := list(nil)
	for _, n := range []string{"VARCHAR", "BIGINT", "INTEGER", "DOUBLE", "BOOLEAN", "TIMESTAMP", "BLOB"} {
		if !slices.Contains(all, n) {
			t.Errorf("type %s is not listed in %v", n, all)
		}
	}
	for dt, want := range map[int32]string{12: "VARCHAR", -5: "BIGINT", 93: "TIMESTAMP"} {
		if got := list(&dt); !slices.Equal(got, []string{want}) {
			t.Errorf("data_type %d: %v, want [%s]", dt, got, want)
		}
	}
	none := int32(1234)
	if got := list(&none); len(got) != 0 {
		t.Errorf("an unknown data_type lists %v", got)
	}
}
