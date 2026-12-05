package protocol

import (
	"context"
	"io"
	"net/http"
	"time"

	"github.com/apache/arrow-go/v18/arrow/array"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/inorbithr/ahto/src/adapters/arrow"
	"github.com/inorbithr/ahto/src/internal/selectlimits"
)

// ArrowSelect runs one checked SELECT for ServeArrowQuery: sql, the row limit and the
// timeout, both after selectlimits.Check. It returns the reader and a done that frees what
// the query held (its context, a place in a queue); the handler calls done after it has
// released the reader. Its error is a gRPC status.
type ArrowSelect func(ctx context.Context, sql string, rows int, timeout time.Duration) (array.RecordReader, func(), error)

// ArrowHeaders marks an answer of the Arrow routes as an Arrow stream a browser never
// sniffs into another type.
func ArrowHeaders(w http.ResponseWriter) {
	w.Header().Set("Content-Type", arrow.ContentType)
	w.Header().Set("X-Content-Type-Options", "nosniff")
}

// ServeArrowQuery is the Arrow query route of the full and the light build: the SQL from
// ?sql= or a POST body (at most selectlimits.MaxQueryBytes), limit and timeout from the
// query, checked by selectlimits.Check, run by sel and written as an Arrow IPC stream,
// never cached. It never logs the SQL; cut is called when the stream fails after it
// started (nil to ignore it).
func ServeArrowQuery(w http.ResponseWriter, r *http.Request, sel ArrowSelect, cut func()) {
	q := r.URL.Query()
	sql := q.Get("sql")
	if r.Method == http.MethodPost {
		body, err := io.ReadAll(io.LimitReader(r.Body, selectlimits.MaxQueryBytes+1))
		if err != nil {
			FromError(status.Error(codes.InvalidArgument, "reading the body failed")).Write(w)
			return
		}
		if len(body) > selectlimits.MaxQueryBytes {
			FromError(status.Errorf(codes.InvalidArgument, "the query is over %d bytes", selectlimits.MaxQueryBytes)).Write(w)
			return
		}
		sql = string(body)
	}
	limit, err := selectlimits.IntParam(q, "limit")
	if err != nil {
		FromError(status.Error(codes.InvalidArgument, err.Error())).Write(w)
		return
	}
	timeout, err := selectlimits.DurationParam(q, "timeout")
	if err != nil {
		FromError(status.Error(codes.InvalidArgument, err.Error())).Write(w)
		return
	}
	rows, timeout, err := selectlimits.Check(limit, timeout)
	if err != nil {
		FromError(status.Error(codes.InvalidArgument, err.Error())).Write(w)
		return
	}
	rr, done, err := sel(r.Context(), sql, rows, timeout)
	if err != nil {
		FromError(err).Write(w)
		return
	}
	defer done()
	defer rr.Release()
	ArrowHeaders(w)
	w.Header().Set("Cache-Control", "no-store")
	ew := Encode(w, Encoding(r))
	defer func() { _ = ew.Close() }()
	if _, err := arrow.WriteIPC(ew, rr); err != nil && cut != nil {
		cut() // the status is sent: the client sees a stream cut short
	}
}
