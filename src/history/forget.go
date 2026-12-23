package history

import (
	"context"
	"database/sql"

	"github.com/rs/zerolog/log"
)

// Forgotten says what a forget removed.
type Forgotten struct {
	Events, Parts, Bytes int64
	// Rewritten is true when the file holds no byte of what was removed; false when the
	// rewrite failed and runs again at the next start.
	Rewritten bool
}

// Forget removes one session of the owner's, or with session "" everything, and rewrites
// the file. The mark that it was asked for is written first, so a stop in the middle is
// finished at the next start and a later send of the same events is refused. ErrNotFound
// for a session that was never the owner's.
func (st *Store) Forget(ctx context.Context, owner, session string) (Forgotten, error) {
	var out Forgotten
	unlock, err := st.lock(ctx)
	if err != nil {
		return out, err
	}
	defer unlock()
	what := "all"
	if session != "" {
		what = "session"
		var kept, before bool
		if err := st.db.QueryRowContext(ctx, `SELECT (SELECT count(*) > 0 FROM history_events WHERE owner = ? AND session_id = ?),
			(SELECT count(*) > 0 FROM history_forgotten WHERE owner = ? AND what = 'session' AND id = ?)`, owner, session, owner, session).Scan(&kept, &before); err != nil {
			return out, err
		}
		if !kept && !before {
			return out, ErrNotFound
		}
	}
	now := st.now()
	if err := st.write(ctx, func(_ *sql.Conn, tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, "INSERT INTO history_forgotten VALUES (?, ?, ?, ?, NULL)", owner, what, session, now)
		return err
	}); err != nil {
		return out, err
	}
	// Marked: it is finished whether or not the caller still waits, since a rewrite cut in
	// the middle would leave the store shut for everyone.
	ctx = context.WithoutCancel(ctx)
	r, err := st.erase(ctx, owner, what, session)
	if err != nil {
		return out, err
	}
	out.Events, out.Parts, out.Bytes = r.events, r.parts, r.bytes
	if err := st.rewrite(ctx); err != nil {
		log.Error().Err(err).Msg("history: the file was not rewritten; it runs again at the next start")
		return out, nil
	}
	out.Rewritten = true
	return out, nil
}

// erase removes the rows of one forget. A part that no kept event names goes too, however
// new: it may hold what was forgotten.
func (st *Store) erase(ctx context.Context, owner, what, session string) (removed, error) {
	var out removed
	err := st.write(ctx, func(_ *sql.Conn, tx *sql.Tx) error {
		where, args := "true", []any(nil)
		if what == "session" {
			where, args = "session_id = ?", []any{session}
		}
		// The ids stay marked, so no later version of a forgotten row is kept.
		now := st.now()
		mark := "INSERT INTO history_forgotten SELECT owner, 'event', id, ?, ? FROM history_events WHERE owner = ? AND (" + where + ")" //nolint:gosec // this package's SQL
		if _, err := tx.ExecContext(ctx, mark, append([]any{now, now, owner}, args...)...); err != nil {
			return err
		}
		r, err := remove(ctx, tx, owner, where, args...)
		if err != nil {
			return err
		}
		rest, err := unnamed(ctx, tx, owner, st.now().Add(orphanAge))
		r.add(rest)
		out = r
		return err
	})
	return out, err
}

// rewrite compacts the file and marks every forget as done.
func (st *Store) rewrite(ctx context.Context) error {
	if err := st.compact(ctx); err != nil {
		return err
	}
	_, err := st.db.ExecContext(ctx, "UPDATE history_forgotten SET done_at = ? WHERE done_at IS NULL", st.now())
	return err
}

// finishForgets runs again every forget that has no done_at.
func (st *Store) finishForgets(ctx context.Context) error {
	type asked struct{ owner, what, id string }
	var open []asked
	if err := each(ctx, st.db, "SELECT owner, what, id FROM history_forgotten WHERE done_at IS NULL", nil, func(r *sql.Rows) error {
		var a asked
		if err := r.Scan(&a.owner, &a.what, &a.id); err != nil {
			return err
		}
		open = append(open, a)
		return nil
	}); err != nil {
		return err
	}
	if len(open) == 0 {
		return nil
	}
	ctx = context.WithoutCancel(ctx)
	for _, a := range open {
		if _, err := st.erase(ctx, a.owner, a.what, a.id); err != nil {
			return err
		}
	}
	return st.rewrite(ctx)
}
