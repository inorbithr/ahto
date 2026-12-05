package source

import (
	"context"
	"os"
	"slices"
	"strconv"
	"testing"
	"time"
)

// TestQueryWorkerTimings prints the time of one statement through the worker pool, as the
// query service runs it (SelectArrow, read to the end, released): a one-row statement and
// one of 100000 rows, the first call of each apart from the rest. It is the before and
// after of atlas/studies/0052 (issue 840), so it runs only with AHTO_TIMINGS=<runs>.
func TestQueryWorkerTimings(t *testing.T) {
	n, _ := strconv.Atoi(os.Getenv("AHTO_TIMINGS"))
	if n <= 0 {
		t.Skip("set AHTO_TIMINGS=<runs> to measure")
	}
	f := isolateFixture(t)
	st := f.srv.peek()
	for _, c := range []struct {
		name, sql string
		rows      int
	}{
		{"one row", "SELECT 1 AS one", 10},
		{"100000 rows", "SELECT range AS n, 'row ' || range AS s FROM range(100000)", 1000000},
	} {
		var ds []time.Duration
		for i := 0; i < n+1; i++ {
			start := time.Now()
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			rr, err := f.srv.workers.SelectArrow(ctx, st.engine, c.sql, c.rows)
			if err != nil {
				t.Fatal(err)
			}
			got := 0
			for rr.Next() {
				got += int(rr.RecordBatch().NumRows())
			}
			if err := rr.Err(); err != nil {
				t.Fatal(err)
			}
			rr.Release()
			cancel()
			ds = append(ds, time.Since(start))
			if i == 0 {
				t.Logf("%s: %d rows, first call %s", c.name, got, ds[0].Round(time.Millisecond))
			}
		}
		rest := slices.Clone(ds[1:])
		slices.Sort(rest)
		t.Logf("%s: %d later calls, min %s median %s max %s", c.name, n, rest[0].Round(time.Millisecond), rest[len(rest)/2].Round(time.Millisecond), rest[len(rest)-1].Round(time.Millisecond))
	}
}
