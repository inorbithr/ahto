package cli

import (
	"os"
	"strings"
	"testing"

	"github.com/apache/arrow-go/v18/arrow/flight/flightsql"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	"github.com/inorbithr/ahto/sdk/go/ahto/source/v1"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/light"
	"github.com/inorbithr/ahto/src/query"
)

// The spike of atlas/studies/0052: the round trip of a small query and of a large Arrow
// result over Flight SQL, against the same statement in process (the engine the service
// and the gateway share). Run: go test -tags=duckdb_arrow -run '^$' -bench QueryService ./cli
func TestQueryServiceSpike(t *testing.T) {
	if os.Getenv("AHTO_SPIKE") == "" {
		t.Skip("set AHTO_SPIKE=1 to measure")
	}
	_, lakeDir, _ := lakeCLI(t)
	ctx := t.Context()
	var s lake.Settings
	s.SetDefaults()
	s.Dir = lakeDir
	ls, err := lake.OpenAll(ctx, s)
	if err != nil {
		t.Fatal(err)
	}
	e, err := query.OpenLakes(ctx, ls)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.LockDown(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = e.Close()
		closeLakes(ls)
	}()
	addr := startQueryService(t, lakeDir, "", 100000)
	cl, err := flightsql.NewClient(addr, nil, nil, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cl.Close() }()

	big := "SELECT a.commit_oid AS a, b.commit_oid AS b, c.commit_oid AS c FROM commits a, commits b, commits c" + strings.Repeat(", commits x", 9)
	for _, name := range []string{"small", "large"} {
		q := "SELECT count(*) AS n FROM commits"
		rows := 1000
		if name == "large" {
			q, rows = big, 100000
		}
		report := func(what string, r testing.BenchmarkResult, n int) {
			t.Logf("SPIKE %-5s %-10s %10.2f ms/op  %d rows", name, what, float64(r.NsPerOp())/1e6, n)
		}
		n := 0
		report("in-process", testing.Benchmark(func(b *testing.B) {
			for b.Loop() {
				rr, err := e.SelectArrow(ctx, q, rows)
				if err != nil {
					t.Fatal(err)
				}
				n = 0
				for rr.Next() {
					n += int(rr.RecordBatch().NumRows())
				}
				rr.Release()
			}
		}), n)
		got, err := flightRows(ctx, cl, q)
		if err != nil {
			t.Fatal(err)
		}
		report("flight", testing.Benchmark(func(b *testing.B) {
			for b.Loop() {
				if _, err := flightRows(ctx, cl, q); err != nil {
					t.Fatal(err)
				}
			}
		}), len(got)-1)
	}
}

// The per-statement cost of the light client over the service, and of a typed call (#830).
// The numbers go to atlas/studies/0052. Same gate: AHTO_SPIKE=1.
func TestLightRoundTrips(t *testing.T) {
	if os.Getenv("AHTO_SPIKE") == "" {
		t.Skip("set AHTO_SPIKE=1 to measure")
	}
	_, lakeDir, _ := lakeCLI(t)
	addr := startQueryService(t, lakeDir, "")
	cl, err := light.Dial(light.Options{Addr: addr})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cl.Close() }()
	ctx := t.Context()
	report := func(what string, r testing.BenchmarkResult) {
		t.Logf("ROUNDTRIP %-22s %8.2f ms/op", what, float64(r.NsPerOp())/1e6)
	}
	for _, q := range []struct{ name, sql string }{
		{"select-1", "SELECT 1 AS n"},
		{"count-commits", "SELECT count(*) AS n FROM commits"},
	} {
		report("SelectEach "+q.name, testing.Benchmark(func(b *testing.B) {
			for b.Loop() {
				if _, err := cl.SelectEach(ctx, q.sql, 1000, func(_, _ []string) error { return nil }, func([]any) error { return nil }); err != nil {
					t.Fatal(err)
				}
			}
		}))
	}
	report("Call ListRepositories", testing.Benchmark(func(b *testing.B) {
		for b.Loop() {
			if err := cl.Call(ctx, "ListRepositories", &sourcev1.ListRepositoriesRequest{}, &sourcev1.ListRepositoriesResponse{}); err != nil {
				t.Fatal(err)
			}
		}
	}))
	report("Call GetSchema", testing.Benchmark(func(b *testing.B) {
		for b.Loop() {
			if err := cl.Call(ctx, "GetSchema", &sourcev1.GetSchemaRequest{Table: "commits"}, &sourcev1.GetSchemaResponse{}); err != nil {
				t.Fatal(err)
			}
		}
	}))
}
