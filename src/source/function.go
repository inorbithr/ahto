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

// FunctionRepoOf is function.ServerOptions.RepoOf, for a call with no repository: the
// one that holds its path (repoOf), else the one that defines the symbol name (repoOfSymbol).
func (s *Server) FunctionRepoOf() func(ctx context.Context, path, name, commit string) (string, error) {
	return func(ctx context.Context, path, name, commit string) (string, error) {
		if path != "" || name == "" {
			return s.repoOf(ctx, "", commit, path)
		}
		return s.repoOfSymbol(ctx, commit, name)
	}
}

// repoOfSymbol is the repository of a call with no repository that names a symbol
// (Type.Method, Type::Method, pkg.Func or a name): at a commit other than HEAD the one
// that has the commit; else the lake's only repository, or the one repository whose head
// defines it. Several are refused with their names; none, or a name that does not parse,
// keeps "", for the call's own refusal.
func (s *Server) repoOfSymbol(ctx context.Context, commit, symbol string) (string, error) {
	if commit != "" && commit != "HEAD" {
		return s.repoOf(ctx, "", commit, "")
	}
	st, release, err := s.acquire(ctx)
	if err != nil {
		return "", nil
	}
	defer release()
	if _, err := st.repo(""); err == nil {
		return "", nil // the lake's only repository
	}
	name, container, fromName, err := symbolName(function.BuiltinCall{Args: map[string]string{"name": symbol}})
	if err != nil {
		return "", nil
	}
	ids, err := s.holdersOfName(ctx, st, name, container, fromName)
	return oneHolder(st, "", ids, err, symbol+" is defined in")
}

// FunctionResolve resolves a function call's repository, an id or a name, to its id, and
// answers NotFound for one the lake does not have or has removed. A commit the call names
// is resolved as Resolve takes a rev (query.Repo.At) to the full id of a commit of that
// repository; another repository's commit is NotFound, for a built-in and a wasm call
// alike (an MCP retest, 2026-11-27).
func (s *Server) FunctionResolve() func(ctx context.Context, repository, commit string) (string, string, error) {
	return func(ctx context.Context, name, commit string) (string, string, error) {
		st, release, err := s.acquire(ctx)
		if err != nil {
			return "", "", err
		}
		defer release()
		row, err := st.catalog.Select(name, "repo")
		if err != nil {
			r, rerr := st.repoAt(ctx, name, commit)
			if rerr != nil {
				return "", "", rerr
			}
			row = r.Row
		}
		if row.RemovedRun != nil {
			return "", "", removedStatus(row, name)
		}
		if commit == "" {
			return row.RepoID, "", nil
		}
		r, err := st.repo(row.RepoID)
		if err != nil {
			return "", "", err
		}
		o, err := r.AnswerAt(ctx, commit)
		if err != nil {
			return "", "", StatusOf(err)
		}
		return row.RepoID, string(o), nil
	}
}

// FunctionBlobs serves a function's read_blob from the repository its call names
// (function.Repository), through the same cat-file stream as GetFile.
func (s *Server) FunctionBlobs() function.BlobReader { return functionBlobs{s} }

type functionBlobs struct{ s *Server }

func (b functionBlobs) ReadBlob(ctx context.Context, oid string) ([]byte, error) {
	data, done, err := b.s.wholeFile(ctx, function.Repository(ctx), git.OID(oid), b.s.reads, b.s.placeWait)
	if err == nil {
		defer done() // the run copies it into its own memory, which has a limit
	}
	if status.Code(err) == codes.NotFound {
		return nil, fmt.Errorf("%w: %s", function.ErrNotFound, status.Convert(err).Message())
	}
	return data, err
}

// FunctionSQL serves a function's query import over the lake, read only and with at most
// query.MaxSelectRows rows, like the SQL workbench; in public mode it is bounded like a
// workbench query (admitQuery) until the reader is released.
func (s *Server) FunctionSQL() ahtoarrow.Querier { return functionSQL{s} }

type functionSQL struct{ s *Server }

func (q functionSQL) QueryArrow(ctx context.Context, sql string, args ...any) (array.RecordReader, error) {
	if len(args) > 0 {
		return nil, status.Error(codes.InvalidArgument, "a function's query takes no arguments")
	}
	ctx, done, err := q.s.admitQuery(ctx, 0)
	if err != nil {
		return nil, err
	}
	st, release, err := q.s.acquire(ctx)
	if err != nil {
		done()
		return nil, err
	}
	r, err := q.s.workers.selectArrow(ctx, st.engine, sql, query.MaxSelectRows)
	if err != nil {
		release()
		done()
		return nil, err
	}
	return &heldReader{RecordReader: r, done: func() { release(); done() }}, nil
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
