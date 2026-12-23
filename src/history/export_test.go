package history

import "context"

// Turn is one turn of Run.
func (st *Store) Turn(ctx context.Context) error { return st.turn(ctx) }
