package history

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/rs/zerolog/log"
)

// Both ends of the history (keep_days, max_bytes) and the one way rows and parts leave:
// a part goes when no kept event names it. The caller of everything here holds mu.

// orphanAge is how long a part that no event names waits for its event.
const orphanAge = 15 * time.Minute

// MaxWaitingBytes is the most one owner's parts hold, compressed, that no event has named
// yet; past it the ones put first go. They are counted apart from max_bytes, so parts whose
// event never comes push no kept history out.
const MaxWaitingBytes = 64 << 20

// rewriteEvery is how often the end of old rows may write the file anew.
const rewriteEvery = 24 * time.Hour

// rewriteReserve is the disk space that must be left beside the new file when the store
// writes itself anew by itself.
const rewriteReserve = 1 << 30

// removed counts what left.
type removed struct{ events, parts, bytes int64 }

func (r *removed) add(o removed) {
	r.events, r.parts, r.bytes = r.events+o.events, r.parts+o.parts, r.bytes+o.bytes
}

// remove deletes the owner's events that match where (with its args), the parts only they
// name and the sessions they leave empty. where is this package's SQL.
func remove(ctx context.Context, tx *sql.Tx, owner, where string, args ...any) (removed, error) {
	var out removed
	match := append([]any{owner}, args...)
	var eventBytes int64
	if err := tx.QueryRowContext(ctx, "SELECT count(*), coalesce(sum(size), 0)::BIGINT FROM history_events WHERE owner = ? AND ("+where+")", match...).Scan(&out.events, &eventBytes); err != nil {
		return out, err
	}
	if out.events == 0 {
		return out, nil
	}
	out.bytes = eventBytes
	named := "SELECT unnest(parts) FROM history_events WHERE owner = ? AND "
	gone := " FROM history_parts WHERE owner = ? AND part_no IN (" + named + "(" + where + ")) AND part_no NOT IN (" + named + "NOT (" + where + "))"
	both := append(append([]any{owner}, match...), match...)
	var partBytes int64
	if err := tx.QueryRowContext(ctx, "SELECT count(*), coalesce(sum(stored_bytes), 0)::BIGINT"+gone, both...).Scan(&out.parts, &partBytes); err != nil {
		return out, err
	}
	out.bytes += partBytes
	if _, err := tx.ExecContext(ctx, "DELETE"+gone, both...); err != nil {
		return out, err
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM history_events WHERE owner = ? AND ("+where+")", match...); err != nil { //nolint:gosec // this package's SQL
		return out, err
	}
	if err := left(ctx, tx); err != nil {
		return out, err
	}
	_, err := tx.ExecContext(ctx, "DELETE FROM history_sessions WHERE owner = ? AND id NOT IN (SELECT session_id FROM history_events WHERE owner = ?)", owner, owner)
	return out, err
}

// unnamed deletes the owner's parts that no kept event names and that were put before the
// time given.
func unnamed(ctx context.Context, tx *sql.Tx, owner string, before time.Time) (removed, error) {
	var out removed
	q := " FROM history_parts WHERE owner = ? AND put_at < ? AND part_no NOT IN (SELECT unnest(parts) FROM history_events WHERE owner = ?)"
	if err := tx.QueryRowContext(ctx, "SELECT count(*), coalesce(sum(stored_bytes), 0)::BIGINT"+q, owner, before, owner).Scan(&out.parts, &out.bytes); err != nil {
		return out, err
	}
	if out.parts == 0 {
		return out, nil
	}
	if err := left(ctx, tx); err != nil {
		return out, err
	}
	_, err := tx.ExecContext(ctx, "DELETE"+q, owner, before, owner)
	return out, err
}

// left notes that the file holds bytes of rows that are gone, until compact.
func left(ctx context.Context, tx *sql.Tx) error {
	_, err := tx.ExecContext(ctx, "UPDATE history_file SET removed = true WHERE NOT removed")
	return err
}

// trimWaiting removes the owner's waiting parts past most bytes, the ones put first.
func trimWaiting(ctx context.Context, tx *sql.Tx, owner string, most int64) error {
	var n int64
	if err := tx.QueryRowContext(ctx, "SELECT coalesce(sum(stored_bytes), 0)::BIGINT FROM history_parts WHERE owner = ? AND waiting", owner).Scan(&n); err != nil || n <= most {
		return err
	}
	if err := left(ctx, tx); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `DELETE FROM history_parts WHERE owner = ? AND waiting AND part_no IN (SELECT part_no FROM (
		SELECT part_no, sum(stored_bytes) OVER (ORDER BY put_at DESC, part_no DESC) AS kept FROM history_parts WHERE owner = ? AND waiting) WHERE kept > ?)`, owner, owner, most)
	return err
}

// used is what counts against max_bytes: not the parts that wait for their event.
func used(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, owner string,
) (int64, error) {
	var n int64
	err := q.QueryRowContext(ctx, `SELECT ((SELECT coalesce(sum(size), 0) FROM history_events WHERE owner = ?) +
		(SELECT coalesce(sum(stored_bytes), 0) FROM history_parts WHERE owner = ? AND NOT waiting))::BIGINT`, owner, owner).Scan(&n)
	return n, err
}

// tidy writes the file anew when rows left since the last time, at most once in
// rewriteEvery, so what is past its end does not stay readable in the file. A try that failed
// or found too little free space counts too.
func (st *Store) tidy(ctx context.Context) error {
	now := st.now()
	var removed bool
	var at sql.NullTime
	if err := st.db.QueryRowContext(ctx, "SELECT removed, rewritten_at FROM history_file").Scan(&removed, &at); err != nil {
		return err
	}
	if !removed || now.Sub(st.tidied) < rewriteEvery || at.Valid && now.Sub(at.Time) < rewriteEvery {
		return nil
	}
	st.tidied = now
	info, err := os.Stat(st.file.Path)
	if err != nil {
		return err
	}
	if free, ok := st.free(filepath.Dir(st.file.Path)); ok && free < uint64(info.Size())+rewriteReserve { //nolint:gosec // a file's size
		log.Warn().Int64("file_bytes", info.Size()).Uint64("free_bytes", free).Msg("history: too little free disk space to write the file anew; it is tried again in a day")
		return nil
	}
	return st.compact(context.WithoutCancel(ctx))
}

// sweepAll ends old history of every owner and the parts that never got an event.
func (st *Store) sweepAll(ctx context.Context) error {
	var owners []string
	if err := each(ctx, st.db, "SELECT owner FROM history_events UNION SELECT owner FROM history_parts", nil, func(r *sql.Rows) error {
		var o string
		if err := r.Scan(&o); err != nil {
			return err
		}
		owners = append(owners, o)
		return nil
	}); err != nil {
		return err
	}
	now := st.now()
	var errs []error
	for _, o := range owners {
		errs = append(errs, st.write(ctx, func(_ *sql.Conn, tx *sql.Tx) error {
			_, err := unnamed(ctx, tx, o, now.Add(-orphanAge))
			return err
		}), st.sweep(ctx, o, now))
	}
	return errors.Join(errs...)
}

// sweep ends the owner's history by age, then by size.
func (st *Store) sweep(ctx context.Context, owner string, now time.Time) error {
	over := false
	if st.maxBytes > 0 {
		n, err := used(ctx, st.db, owner)
		if err != nil {
			return err
		}
		over = n > st.maxBytes
	}
	old := false
	var cutoff time.Time
	if st.keepDays > 0 {
		cutoff = midnight(now).AddDate(0, 0, -st.keepDays)
		if err := st.db.QueryRowContext(ctx, "SELECT count(*) > 0 FROM history_events WHERE owner = ? AND happened < ?", owner, cutoff).Scan(&old); err != nil {
			return err
		}
	}
	if !old && !over {
		return nil
	}
	return st.write(ctx, func(_ *sql.Conn, tx *sql.Tx) error {
		if old {
			r, err := remove(ctx, tx, owner, "happened < ?", cutoff)
			if err != nil {
				return err
			}
			if err := count(ctx, tx, owner, "age_removed_events = age_removed_events + ?, age_removed_bytes = age_removed_bytes + ?", r.events, r.bytes); err != nil {
				return err
			}
		}
		if st.maxBytes > 0 {
			return st.shrink(ctx, tx, owner, now)
		}
		return nil
	})
}

// shrink removes the oldest history until the owner is within max_bytes: whole finished
// days first, then whole sessions. The session with the newest event is never removed.
func (st *Store) shrink(ctx context.Context, tx *sql.Tx, owner string, now time.Time) error {
	var total removed
	var floor time.Time
	// A new version of an event may have dropped parts no other event names: they count with
	// the waiting ones from here, so they push nothing out.
	if _, err := tx.ExecContext(ctx, `UPDATE history_parts SET waiting = true WHERE owner = ? AND NOT waiting
		AND part_no NOT IN (SELECT unnest(parts) FROM history_events WHERE owner = ?)`, owner, owner); err != nil {
		return err
	}
	if err := trimWaiting(ctx, tx, owner, st.waiting); err != nil {
		return err
	}
	for {
		n, err := used(ctx, tx, owner)
		if err != nil {
			return err
		}
		if n <= st.maxBytes {
			break
		}
		var newest string
		err = tx.QueryRowContext(ctx, "SELECT session_id FROM history_events WHERE owner = ? ORDER BY happened DESC, session_id LIMIT 1", owner).Scan(&newest)
		if errors.Is(err, sql.ErrNoRows) {
			break
		}
		if err != nil {
			return err
		}
		var oldest sql.NullTime
		if err := tx.QueryRowContext(ctx, "SELECT min(happened) FROM history_events WHERE owner = ? AND session_id <> ? AND happened < ?", owner, newest, midnight(now)).Scan(&oldest); err != nil {
			return err
		}
		if oldest.Valid {
			day := midnight(oldest.Time)
			end := day.AddDate(0, 0, 1)
			r, err := remove(ctx, tx, owner, "session_id <> ? AND happened >= ? AND happened < ?", newest, day, end)
			if err != nil {
				return err
			}
			total.add(r)
			floor = end
			continue
		}
		var session string
		var last time.Time
		err = tx.QueryRowContext(ctx, "SELECT session_id, max(happened) FROM history_events WHERE owner = ? AND session_id <> ? GROUP BY session_id ORDER BY max(happened), session_id LIMIT 1", owner, newest).Scan(&session, &last)
		if errors.Is(err, sql.ErrNoRows) {
			break
		}
		if err != nil {
			return err
		}
		r, err := remove(ctx, tx, owner, "session_id = ?", session)
		if err != nil {
			return err
		}
		total.add(r)
		if last.After(floor) {
			floor = last
		}
	}
	if total.events == 0 && total.parts == 0 {
		return nil
	}
	set, args := "size_removed_events = size_removed_events + ?, size_removed_bytes = size_removed_bytes + ?, size_removed_at = ?", []any{total.events, total.bytes, now}
	if !floor.IsZero() {
		set, args = set+", size_floor = greatest(coalesce(size_floor, ?), ?)", append(args, floor, floor)
	}
	return count(ctx, tx, owner, set, args...)
}
