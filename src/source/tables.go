package source

import (
	"context"
)

// WalkTables reads each of names in order with read, and stops at the first error. It is
// the one walk behind the schema listings (see lake.TableNames); read is where the two callers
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
