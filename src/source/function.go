package source

import (
	"context"
	"fmt"
	"sync"

	"github.com/apache/arrow-go/v18/arrow/array"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	ahtoarrow "github.com/inorbithr/ahto/src/adapters/arrow"
	"github.com/inorbithr/ahto/src/function"
	"github.com/inorbithr/ahto/src/git"
	"github.com/inorbithr/ahto/src/query"
)

// FunctionBlobs serves a function's read_blob from the repository its call names
// (function.Repository), through the same cat-file stream as GetFile.
func (s *Server) FunctionBlobs() function.BlobReader { return functionBlobs{s} }

type functionBlobs struct{ s *Server }

func (b functionBlobs) ReadBlob(ctx context.Context, oid string) ([]byte, error) {
	data, err := b.s.blob(ctx, function.Repository(ctx), git.OID(oid))
	if status.Code(err) == codes.NotFound {
		return nil, fmt.Errorf("%w: %s", function.ErrNotFound, status.Convert(err).Message())
	}
	return data, err
}

// FunctionSQL serves a function's query import over the lake, read only and with at most
// query.MaxSelectRows rows, like the SQL workbench.
func (s *Server) FunctionSQL() ahtoarrow.Querier { return functionSQL{s} }

type functionSQL struct{ s *Server }

func (q functionSQL) QueryArrow(ctx context.Context, sql string, args ...any) (array.RecordReader, error) {
	if len(args) > 0 {
		return nil, status.Error(codes.InvalidArgument, "a function's query takes no arguments")
	}
	st, release, err := q.s.acquire(ctx)
	if err != nil {
		return nil, err
	}
	r, err := st.engine.SelectArrow(ctx, sql, query.MaxSelectRows)
	if err != nil {
		release()
		return nil, err
	}
	return &heldReader{RecordReader: r, done: release}, nil
}

// heldReader keeps the lake state until the reader is released.
type heldReader struct {
	array.RecordReader
	once sync.Once
	done func()
}

func (r *heldReader) Release() {
	r.RecordReader.Release()
	r.once.Do(r.done)
}
