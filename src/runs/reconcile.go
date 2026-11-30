package runs

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"time"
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
