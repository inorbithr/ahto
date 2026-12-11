package runs

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/inorbithr/ahto/src/internal/redact"
)

// SetAnswer keeps a run's final answer whole in its row, cleaned like an event's text but
// cut at max bytes instead of MaxText (the answer event keeps the first MaxText). It also
// keeps whether it was cut and how long it was. max 0 keeps nothing: the row's answer
// stays empty.
func (st *Store) SetAnswer(ctx context.Context, id, text string, max int) error {
	if max <= 0 || text == "" {
		return nil
	}
	kept, cut := redact.TextCut(text, max)
	return st.write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE runs SET answer = ?, answer_truncated = ?, answer_bytes = ? WHERE id = ?`,
			kept, cut, len(text), id)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil || n != 1 {
			return errors.Join(err, fmt.Errorf("%w: %s", ErrNotFound, id))
		}
		return nil
	})
}

// Answer is the answer SetAnswer kept: its text, whether it was cut, and its length in
// bytes before the cut. A run that kept none gives "", false, 0.
func (st *Store) Answer(ctx context.Context, id string) (text string, truncated bool, bytes int64, err error) {
	err = st.db.QueryRowContext(ctx, `SELECT COALESCE(answer, ''), COALESCE(answer_truncated, false), COALESCE(answer_bytes, 0)
		FROM runs WHERE id = ?`, id).Scan(&text, &truncated, &bytes)
	if errors.Is(err, sql.ErrNoRows) {
		err = fmt.Errorf("%w: %s", ErrNotFound, id)
	}
	return text, truncated, bytes, err
}

// KeepDiff keeps a run's diff, when it fits: a diff over maxBytes is not kept (its hash
// and size are in the patch row), and with maxBytes or budget 0 none is. Past budget bytes
// of diffs in all, the oldest are emptied and marked dropped, their rows staying; a diff
// that alone is over budget is kept as dropped. It says whether the diff was kept.
func (st *Store) KeepDiff(ctx context.Context, id string, diff []byte, maxBytes, budget int64) (bool, error) {
	if maxBytes <= 0 || budget <= 0 || len(diff) == 0 || int64(len(diff)) > maxBytes {
		return false, nil
	}
	size := int64(len(diff))
	drop := size > budget
	kept := !drop
	err := st.write(ctx, func(tx *sql.Tx) error {
		body := diff
		if drop {
			body = []byte{}
		}
		if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO run_diffs VALUES (?, ?, ?, ?, ?)`, id, body, size, drop, st.now()); err != nil {
			return err
		}
		if drop {
			return nil
		}
		var total int64
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(SUM(size), 0)::BIGINT FROM run_diffs WHERE NOT dropped`).Scan(&total); err != nil {
			return err
		}
		if total <= budget {
			return nil
		}
		rows, err := tx.QueryContext(ctx, `SELECT run_id, size FROM run_diffs WHERE NOT dropped ORDER BY created_at, run_id`)
		if err != nil {
			return err
		}
		var oldest []string
		for rows.Next() {
			var rid string
			var n int64
			if err := rows.Scan(&rid, &n); err != nil {
				return errors.Join(err, rows.Close())
			}
			if total <= budget {
				break
			}
			oldest, total = append(oldest, rid), total-n
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return err
		}
		for _, rid := range oldest {
			if _, err := tx.ExecContext(ctx, `UPDATE run_diffs SET diff = ''::BLOB, dropped = true WHERE run_id = ?`, rid); err != nil {
				return err
			}
			if rid == id {
				kept = false
			}
		}
		return nil
	})
	return kept && err == nil, err
}

// Diff is the diff KeepDiff kept for a run, and whether it was dropped since to stay
// inside the budget. A run with none gives nil, false.
func (st *Store) Diff(ctx context.Context, id string) (diff []byte, dropped bool, err error) {
	err = st.db.QueryRowContext(ctx, `SELECT diff, dropped FROM run_diffs WHERE run_id = ?`, id).Scan(&diff, &dropped)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	return diff, dropped, err
}
