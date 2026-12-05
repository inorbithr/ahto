package cli

import (
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/apache/arrow-go/v18/arrow/flight/flightsql"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"

	"github.com/inorbithr/ahto/sdk/go/ahto/source/v1"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/light"
	"github.com/inorbithr/ahto/src/query"
)

// benchQueryService crawls the history fixture into a lake, serves it on a free loopback
// port and returns the lake directory and the address. Both the benchmarks below share it.
func benchQueryService(b *testing.B) (lakeDir, addr string) {
	b.Helper()
	_, lakeDir, _ = lakeCLI(b)
	return lakeDir, startQueryService(b, lakeDir, "", 100000)
}

// The benchmarks of the query service (atlas/studies/0052), for benchstat. The crawl is
// the small history fixture (no AHTO_SPIKE gate, it takes well under a second); the
// benchmarks run only under -bench. Run on the build host:
//
//	go test -tags=duckdb_arrow -run '^$' -bench QueryService -count=10 ./cli | benchstat -
//
// Arrow: the round trip of a small query and of a large Arrow result over Flight SQL,
// against the same statement in process (the engine the service and the gateway share).
// Light: the per-statement cost of the light client (SelectEach) and of a typed call
// (#830). Slots: SQL statements from many goroutines competing for the service's query
// slots (lake.limits.query_running); the typed path takes no slot on main yet. A refused statement is retried and counted.
func BenchmarkQueryService(b *testing.B) {
	lakeDir, addr := benchQueryService(b)
	ctx := b.Context()

	b.Run("Arrow", func(b *testing.B) {
		var s lake.Settings
		s.SetDefaults()
		s.Dir = lakeDir
		ls, err := lake.OpenAll(ctx, s)
		if err != nil {
			b.Fatal(err)
		}
		e, err := query.OpenLakes(ctx, ls)
		if err != nil {
			b.Fatal(err)
		}
		if err := e.LockDown(ctx); err != nil {
			b.Fatal(err)
		}
		b.Cleanup(func() {
			_ = e.Close()
			closeLakes(ls)
		})
		cl, err := flightsql.NewClient(addr, nil, nil, grpc.WithTransportCredentials(insecure.NewCredentials()))
		if err != nil {
			b.Fatal(err)
		}
		b.Cleanup(func() { _ = cl.Close() })

		big := "SELECT a.commit_oid AS a, b.commit_oid AS b, c.commit_oid AS c FROM commits a, commits b, commits c" + strings.Repeat(", commits x", 9)
		for _, q := range []struct {
			name, sql string
			rows      int
		}{
			{"small", "SELECT count(*) AS n FROM commits", 1000},
			{"large", big, 100000},
		} {
			b.Run(q.name+"/in-process", func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					rr, err := e.SelectArrow(ctx, q.sql, q.rows)
					if err != nil {
						b.Fatal(err)
					}
					for rr.Next() {
					}
					rr.Release()
				}
			})
			b.Run(q.name+"/flight", func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					if _, err := flightRows(ctx, cl, q.sql); err != nil {
						b.Fatal(err)
					}
				}
			})
		}
	})

	cl, err := light.Dial(light.Options{Addr: addr})
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { _ = cl.Close() })

	b.Run("Light/SelectEach", func(b *testing.B) {
		for _, q := range []struct{ name, sql string }{
			{"select-1", "SELECT 1 AS n"},
			{"count-commits", "SELECT count(*) AS n FROM commits"},
		} {
			b.Run(q.name, func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					if _, err := cl.SelectEach(ctx, q.sql, 1000, func(_, _ []string) error { return nil }, func([]any) error { return nil }); err != nil {
						b.Fatal(err)
					}
				}
			})
		}
	})

	b.Run("Light/Call", func(b *testing.B) {
		b.Run("ListRepositories", func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if err := cl.Call(ctx, "ListRepositories", &sourcev1.ListRepositoriesRequest{}, &sourcev1.ListRepositoriesResponse{}); err != nil {
					b.Fatal(err)
				}
			}
		})
		b.Run("GetSchema", func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if err := cl.Call(ctx, "GetSchema", &sourcev1.GetSchemaRequest{Table: "commits"}, &sourcev1.GetSchemaResponse{}); err != nil {
					b.Fatal(err)
				}
			}
		})
	})

	// Slots: p*GOMAXPROCS goroutines run SQL at once against the default four slots. The
	// service answers ResourceExhausted at once when all slots are taken (no queue), so a
	// goroutine that is refused tries again; rejected/op counts the refusals. At p=1 under
	// taskset 8-11 the goroutines equal the slots; p=4 has four for each slot.
	b.Run("Light/Slots", func(b *testing.B) {
		for _, p := range []int{1, 4} {
			b.Run("p"+strconv.Itoa(p), func(b *testing.B) {
				var rejected atomic.Int64
				b.ReportAllocs()
				b.SetParallelism(p)
				b.RunParallel(func(pb *testing.PB) {
					for pb.Next() {
						for {
							_, err := cl.SelectEach(ctx, "SELECT count(*) AS n FROM commits", 1000, func(_, _ []string) error { return nil }, func([]any) error { return nil })
							if status.Code(err) == codes.ResourceExhausted {
								rejected.Add(1)
								runtime.Gosched()
								continue
							}
							if err != nil {
								b.Error(err)
								return
							}
							break
						}
					}
				})
				b.ReportMetric(float64(rejected.Load())/float64(b.N), "rejected/op")
			})
		}
	})
}
