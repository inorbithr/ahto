package source

import (
	"context"

	"github.com/inorbithr/ahto/src/lake"
)

// ListTables is the one list of tables the lake shows a reader: the tables of the lake in
// their order (lake.Tables), then the derived tables of the engine (query.Engine.Derived,
// sorted). The workbench's GetSchema and the query service's Flight SQL GetTables both
// walk it, so the two answers list the same tables in the same order.
func ListTables(derived []string) []string {
	out := make([]string, 0, len(lake.Tables)+len(derived))
	out = append(out, lake.Tables...)
	for _, n := range derived {
		if _, ok := lake.Rows[n]; !ok {
			out = append(out, n)
		}
	}
	return out
}

// WalkTables reads each of names in order with read, and stops at the first error. It is
// the one walk behind the schema listings (see ListTables); read is where the two callers
// differ: the workbench reads the columns as text, the query service as an Arrow schema.
func WalkTables[T any](ctx context.Context, names []string, read func(ctx context.Context, name string) (T, error)) ([]T, error) {
	out := make([]T, 0, len(names))
	for _, n := range names {
		v, err := read(ctx, n)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, nil
}
