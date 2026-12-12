package runs

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"time"

	"github.com/inorbithr/ahto/src/internal/tick"
)

// Expire marks lost every assigned or running run whose lease ran out at or before
// now, with an event that says when, and returns them. It is the reconciler's lease
// pass: a plain call with the time to judge by, so a test passes the time it wants
// and the node calls it from its own ticker. A run renewed between the read and its
// update is left alone.
func (st *Store) Expire(ctx context.Context, now time.Time) ([]Run, error) {
	now = stamp(func() time.Time { return now })
	expired, err := st.expired(ctx, now)
	if err != nil {
		return nil, err
	}
	var lost []Run
	for _, id := range expired {
		var r Run
		err := st.write(ctx, func(tx *sql.Tx) error {
			cur, err := getRun(ctx, tx, id)
			if err != nil {
				return err
			}
			why := "lease expired at " + cur.LeaseUntil.Format(time.RFC3339Nano)
			r, err = move(ctx, tx, id, Change{From: cur.State, To: Lost, Error: why}, now, now)
			return err
		})
		if errors.Is(err, ErrRefused) {
			continue // moved or renewed since the read
		}
		if err != nil {
			return lost, err
		}
		lost = append(lost, r)
	}
	return lost, nil
}

func (st *Store) expired(ctx context.Context, now time.Time) ([]string, error) {
	rows, err := st.db.QueryContext(ctx, `SELECT id FROM runs
		WHERE state IN (?, ?) AND lease_until <= ? ORDER BY id`, Assigned, Running, now)
	if err != nil {
		return nil, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, errors.Join(err, rows.Close())
		}
		ids = append(ids, id)
	}
	return ids, errors.Join(rows.Err(), rows.Close())
}

// Report is what an alive-set reconcile found.
type Report struct {
	// Missing are the runs the table says the peer holds that the peer does not report
	// alive.
	Missing []Run
	// Orphans are the run ids the peer reports alive that the table does not give it.
	Orphans []string
}

// Empty says whether the table and the peer agree.
func (r Report) Empty() bool { return len(r.Missing) == 0 && len(r.Orphans) == 0 }

// Reconcile compares the runs the table gives a peer (claimed) with the run ids the
// peer reports alive at asOf. A claimed run that is assigned or running, was assigned
// at or before asOf and is not alive is Missing; a run assigned after asOf may simply
// not have reached the peer yet. An alive id with no claimed run is an Orphan. It
// only reports: the caller decides whether to Lose a missing run or stop an orphan.
func Reconcile(claimed []Run, alive []string, asOf time.Time) Report {
	live := make(map[string]bool, len(alive))
	for _, id := range alive {
		live[id] = true
	}
	var rep Report
	known := make(map[string]bool, len(claimed))
	for _, r := range claimed {
		known[r.ID] = true
		if r.State.Live() && !live[r.ID] && !r.AssignedAt.After(asOf) {
			rep.Missing = append(rep.Missing, r)
		}
	}
	for id := range live {
		if !known[id] {
			rep.Orphans = append(rep.Orphans, id)
		}
	}
	slices.Sort(rep.Orphans)
	return rep
}

// ReconcilePeer runs Reconcile for peer against the assigned and running runs the
// table gives it now.
func (st *Store) ReconcilePeer(ctx context.Context, peer string, alive []string, asOf time.Time) (Report, error) {
	claimed, err := st.List(ctx, Filter{Peer: peer, States: []State{Assigned, Running}})
	if err != nil {
		return Report{}, err
	}
	return Reconcile(claimed, alive, asOf), nil
}

// ExpireEvery runs Expire at the store's clock every interval until ctx ends, and
// hands each run it marks lost to lost (nil drops them). It is the reconciler's ticker:
// the node starts one per open store.
func (st *Store) ExpireEvery(ctx context.Context, every time.Duration, lost func([]Run, error)) {
	tick.Every(ctx, every, func(ctx context.Context) {
		runs, err := st.Expire(ctx, st.now())
		if lost != nil && (len(runs) > 0 || err != nil) && ctx.Err() == nil {
			lost(runs, err)
		}
	})
}

// Prune deletes every finished, failed, lost or cancelled run that ended before before, with its
// events, its patch summary and its diff, and every decision that was made before it, in one transaction, and returns how many runs it
// deleted. A live or queued run is never pruned, however old.
func (st *Store) Prune(ctx context.Context, before time.Time) (int64, error) {
	before = stamp(func() time.Time { return before })
	const old = `state IN ('finished', 'failed', 'lost', 'cancelled') AND ended_at < ?`
	var n int64
	err := st.write(ctx, func(tx *sql.Tx) error {
		// Each statement is a constant: the tables are fixed, not input.
		for _, del := range []string{
			`DELETE FROM run_events WHERE run_id IN (SELECT id FROM runs WHERE ` + old + `)`,
			`DELETE FROM run_patches WHERE run_id IN (SELECT id FROM runs WHERE ` + old + `)`,
			`DELETE FROM run_diffs WHERE run_id IN (SELECT id FROM runs WHERE ` + old + `)`,
		} {
			if _, err := tx.ExecContext(ctx, del, before); err != nil {
				return err
			}
		}
		res, err := tx.ExecContext(ctx, `DELETE FROM runs WHERE `+old, before)
		if err != nil {
			return err
		}
		n, err = res.RowsAffected()
		if err != nil {
			return err
		}
		// A decision is as old as the runs it is pruned with (runs.keep).
		_, err = tx.ExecContext(ctx, `DELETE FROM decisions WHERE decided_at < ?`, before)
		return err
	})
	return n, err
}

// PruneEvery runs Prune for the runs that ended more than keep ago, once now and then
// every interval until ctx ends, and hands each result that deleted something or
// failed to pruned (nil drops them). It shares the ticker of ExpireEvery.
func (st *Store) PruneEvery(ctx context.Context, every, keep time.Duration, pruned func(int64, error)) {
	prune := func(ctx context.Context) {
		n, err := st.Prune(ctx, st.now().Add(-keep))
		if pruned != nil && (n > 0 || err != nil) && ctx.Err() == nil {
			pruned(n, err)
		}
	}
	prune(ctx)
	tick.Every(ctx, every, prune)
}

// LoseMissing marks lost, for reason, every assigned or running run of peer ("" for
// every peer) that is not in alive and was assigned at or before asOf, and returns
// them. A node calls it at start with no runs alive: a run held before a crash or a
// restart is not running any more, whatever its lease says.
func (st *Store) LoseMissing(ctx context.Context, peer string, alive []string, asOf time.Time, reason string) ([]Run, error) {
	rep, err := st.ReconcilePeer(ctx, peer, alive, asOf)
	if err != nil {
		return nil, err
	}
	var lost []Run
	for _, r := range rep.Missing {
		r, err := st.Transition(ctx, r.ID, Change{From: r.State, To: Lost, Peer: peer, Error: reason})
		if errors.Is(err, ErrRefused) {
			continue // it moved since the read
		}
		if err != nil {
			return lost, err
		}
		lost = append(lost, r)
	}
	return lost, nil
}
