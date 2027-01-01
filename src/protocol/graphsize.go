package protocol

import (
	"context"
	"reflect"
	"runtime"
	"sync/atomic"

	"github.com/graphql-go/graphql"
	"github.com/graphql-go/graphql/gqlerrors"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// maxWritten is the size of what one GraphQL request may write. The calls have a size of their own (maxGraphQL), but one
// value can be asked for under many names, and the types of the schema lead to each other without end. The query a client
// asks for the schema with takes 3 MB of it. A variable for the test.
var maxWritten int64 = 16 << 20

// fieldBytes is what a field, or an object, takes in the answer beside its text.
const fieldBytes = 64

// written counts what one GraphQL request writes, while it runs.
type written struct {
	left   atomic.Int64
	object int64 // what one object takes: the library goes through the selection for each, so a long query makes it dearer
}

type writtenKey struct{}

// errAnswerTooLarge refuses the whole request. A mutation in it may have run.
var errAnswerTooLarge = status.Error(codes.ResourceExhausted, "the answer of this request is too large; ask for fewer fields or fewer items")

// doGraphQL runs one GraphQL request and ends it when its answer passes maxWritten.
func doGraphQL(ctx context.Context, p graphql.Params) *graphql.Result {
	w := &written{object: fieldBytes + int64(len(p.RequestString)/16)}
	w.left.Store(maxWritten)
	p.Context = context.WithValue(withRoom(ctx, maxGraphQL), writtenKey{}, w)
	res := graphql.Do(p)
	if w.left.Load() < 0 {
		over := gqlError{FromError(errAnswerTooLarge)}
		return &graphql.Result{Errors: []gqlerrors.FormattedError{{Message: over.Error(), Extensions: over.Extensions()}}}
	}
	return res
}

// answerSize is the extension of the schema that takes each field from the size of its request.
type answerSize struct{}

func (answerSize) Name() string                                                { return "ahto_answer_size" }
func (answerSize) Init(ctx context.Context, _ *graphql.Params) context.Context { return ctx }
func (answerSize) HasResult() bool                                             { return false }
func (answerSize) GetResult(context.Context) any                               { return nil }

func (answerSize) ParseDidStart(ctx context.Context) (context.Context, graphql.ParseFinishFunc) {
	return ctx, func(error) {}
}

func (answerSize) ValidationDidStart(ctx context.Context) (context.Context, graphql.ValidationFinishFunc) {
	return ctx, func([]gqlerrors.FormattedError) {}
}

func (answerSize) ExecutionDidStart(ctx context.Context) (context.Context, graphql.ExecutionFinishFunc) {
	return ctx, func(*graphql.Result) {}
}

func (answerSize) ResolveFieldDidStart(ctx context.Context, info *graphql.ResolveInfo) (context.Context, graphql.ResolveFieldFinishFunc) {
	w, _ := ctx.Value(writtenKey{}).(*written)
	return ctx, func(v any, _ error) {
		if w == nil {
			return
		}
		size := fieldBytes + leafBytes(v)
		if _, leaf := graphql.GetNamed(info.ReturnType).(*graphql.Scalar); !leaf {
			size = fieldBytes + w.object*items(v)
		}
		if w.left.Add(-size) < 0 {
			// The library has no way to stop a request: an error or a panic ends this field only. It runs each request in a
			// goroutine of its own that hands over its result in a deferred call, so ending that one ends the request.
			runtime.Goexit()
		}
	}
}

// leafBytes is the size of the text in a value that is written as it is.
func leafBytes(v any) int64 {
	switch v := v.(type) {
	case string:
		return int64(len(v))
	case []any:
		n := int64(0)
		for _, x := range v {
			n += 16 + leafBytes(x)
		}
		return n
	case map[string]any:
		n := int64(0)
		for k, x := range v {
			n += fieldBytes + int64(len(k)) + leafBytes(x)
		}
		return n
	}
	return 0
}

// items is the number of objects in v: those of a list, else one.
func items(v any) int64 {
	if r := reflect.ValueOf(v); r.Kind() == reflect.Slice {
		return int64(r.Len())
	}
	return 1
}
