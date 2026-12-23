package debug

import (
	"context"
	"fmt"
	"testing"

	debugv1 "github.com/inorbithr/ahto/sdk/go/ahto/debug/v1"
)

// BenchmarkList reads a page of 100 of 1,000 log records and 1,000 traces of 20 builds, for a
// caller that reads all of them and for one whose answers the gateway filters.
func BenchmarkList(b *testing.B) {
	st, err := Open(b.Context(), Settings{Path: b.TempDir() + "/debug.duckdb", RetentionDays: 7})
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { _ = st.Close() })
	for i := range 20 {
		bd := build{Service: fmt.Sprint("svc", i), Version: rev, Revisions: []string{rev}, Commit: rev}
		logs, spans := make([]logRow, 50), make([]spanRow, 50)
		for j := range logs {
			n := int64(i*50 + j + 1)
			logs[j] = logRow{TimeUS: n, Service: bd.Service, Version: rev, SeverityNumber: 9, Body: fmt.Sprint("request ", n, " done")}
			spans[j] = spanRow{TraceID: fmt.Sprintf("%032x", n), SpanID: fmt.Sprintf("%016x", n), Service: bd.Service, Version: rev, Name: "GET /x", StartUS: n, EndUS: n + 5}
		}
		if err := st.addLogs(b.Context(), bd, logs); err != nil {
			b.Fatal(err)
		}
		if err := st.addSpans(b.Context(), bd, spans); err != nil {
			b.Fatal(err)
		}
	}
	s := NewServer(st, nil, lake{})
	callers := map[string]context.Context{"all": b.Context()}
	s.SetOpenRepository(func(string) bool { return true }) // new
	callers["filtered"] = filtered(b)                      // new
	for name, ctx := range callers {
		b.Run("ListLogs/"+name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if r, err := s.ListLogs(ctx, &debugv1.ListLogsRequest{PageSize: 100}); err != nil || len(r.GetLogs()) != 100 {
					b.Fatal(r, err)
				}
			}
		})
		b.Run("FindTraces/"+name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if r, err := s.FindTraces(ctx, &debugv1.FindTracesRequest{PageSize: 100}); err != nil || len(r.GetTraces()) != 100 {
					b.Fatal(r, err)
				}
			}
		})
	}
}
