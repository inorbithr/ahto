package debug

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/inorbithr/ahto/src/internal/ulid"
)

// The limits on line probes (atlas/studies/0030). They began as defaults; PRD 0005 records what
// they cost (`mise run bench:probe`). A probe costs the service one atomic load per run of its line while it is not live, and a
// capture of at most probeCaptureMax bytes for each hit.
const (
	// ProbesPerBuild is how many probes of one build may be pending or live at once.
	ProbesPerBuild = 2
	// ProbeHits is how many hits a snapshot or logpoint takes before it is done.
	ProbeHits = 5
	// RecordHits is how many steps a record probe takes, over all its recordings, before
	// it is done. One recording keeps at most probe.RecordSteps of them.
	RecordHits = 64
	// ProbeTTL is how long a probe waits for approval, and then how long it stays live.
	ProbeTTL = 30 * time.Minute
	// ProbeMessageMax is the longest logpoint message, in bytes.
	ProbeMessageMax = 256
)

// The states of a probe, as the store writes them.
const (
	probePending = "pending"
	probeLive    = "live"
	probeDone    = "done"
	probeExpired = "expired"
	probeRemoved = "removed"
)

var (
	// errProbeLimit is a build that already has ProbesPerBuild probes pending or live.
	errProbeLimit = errors.New("probe limit reached")
	// errProbeState is a probe that is not in the state an action needs.
	errProbeState = errors.New("probe state")
)

// probeRow is one row of debug_probes.
type probeRow struct {
	ID, Service, Version, File string
	Line                       int32
	Kind, Message, State       string
	RequestedBy, ApprovedBy    string
	CreatedUS, ApprovedUS      int64
	EndedUS, ExpiresUS         int64
	Hits, MaxHits              int32
}

const probeCols = `id, service, version, file, line, kind, message, state, requested_by, approved_by,
  created_us, approved_us, ended_us, expires_us, hits, max_hits`

// scanProbe reads probeCols, then into more.
func scanProbe(sc interface{ Scan(...any) error }, more ...any) (probeRow, error) {
	var r probeRow
	err := sc.Scan(append([]any{&r.ID, &r.Service, &r.Version, &r.File, &r.Line, &r.Kind, &r.Message, &r.State,
		&r.RequestedBy, &r.ApprovedBy, &r.CreatedUS, &r.ApprovedUS, &r.EndedUS, &r.ExpiresUS, &r.Hits, &r.MaxHits}, more...)...)
	return r, err
}

// expireProbes ends the pending and live probes whose time is up, and answers how many.
func (st *Store) expireProbes(ctx context.Context) (int64, error) {
	res, err := st.db.ExecContext(ctx, `UPDATE debug_probes SET state = 'expired', ended_us = expires_us
WHERE state IN ('pending', 'live') AND expires_us < ?`, st.nowUS())
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// probe answers one probe, with its state current.
func (st *Store) probe(ctx context.Context, id string) (probeRow, error) {
	if _, err := st.expireProbes(ctx); err != nil {
		return probeRow{}, err
	}
	return st.probeRow(ctx, id)
}

func (st *Store) probeRow(ctx context.Context, id string) (probeRow, error) {
	r, err := scanProbe(st.db.QueryRowContext(ctx, `SELECT `+probeCols+` FROM debug_probes WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return r, errNotFound
	}
	return r, err
}

// createProbe records a pending probe. The caller has checked p; the store sets its id,
// state, times and hit limit. It refuses with errProbeLimit when the build already has
// ProbesPerBuild probes pending or live.
func (st *Store) createProbe(ctx context.Context, p probeRow) (probeRow, error) {
	st.probeMu.Lock()
	defer st.probeMu.Unlock()
	if _, err := st.expireProbes(ctx); err != nil {
		return probeRow{}, err
	}
	n, err := st.count(ctx, `SELECT count(*) FROM debug_probes WHERE service = ? AND version = ? AND state IN ('pending', 'live')`,
		p.Service, p.Version)
	if err != nil {
		return probeRow{}, err
	}
	if n >= ProbesPerBuild {
		return probeRow{}, errProbeLimit
	}
	now := st.now()
	p.ID = ulid.New(now)
	p.State = probePending
	p.ApprovedBy, p.ApprovedUS, p.EndedUS, p.Hits = "", 0, 0, 0
	p.CreatedUS = now.UnixMicro()
	p.ExpiresUS = now.Add(ProbeTTL).UnixMicro()
	p.MaxHits = ProbeHits
	if p.Kind == "record" {
		p.MaxHits = RecordHits
	}
	if _, err := st.db.ExecContext(ctx, `INSERT INTO debug_probes (`+probeCols+`)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		p.ID, p.Service, p.Version, p.File, p.Line, p.Kind, p.Message, p.State, p.RequestedBy, p.ApprovedBy,
		p.CreatedUS, p.ApprovedUS, p.EndedUS, p.ExpiresUS, p.Hits, p.MaxHits); err != nil {
		return probeRow{}, err
	}
	return p, nil
}

// approveProbe makes a pending probe live for ProbeTTL from now. It refuses with
// errProbeState when the probe is not pending (or its time is up), and with errProbeLimit
// when its build already has ProbesPerBuild live probes.
func (st *Store) approveProbe(ctx context.Context, id, by string) (probeRow, error) {
	st.probeMu.Lock()
	defer st.probeMu.Unlock()
	p, err := st.probe(ctx, id)
	if err != nil {
		return p, err
	}
	if p.State != probePending {
		return p, errProbeState
	}
	n, err := st.count(ctx, `SELECT count(*) FROM debug_probes WHERE service = ? AND version = ? AND state = 'live'`,
		p.Service, p.Version)
	if err != nil {
		return p, err
	}
	if n >= ProbesPerBuild {
		return p, errProbeLimit
	}
	now := st.now()
	if _, err := st.db.ExecContext(ctx, `UPDATE debug_probes SET state = 'live', approved_by = ?, approved_us = ?, expires_us = ?
WHERE id = ? AND state = 'pending'`, by, now.UnixMicro(), now.Add(ProbeTTL).UnixMicro(), id); err != nil {
		return p, err
	}
	return st.probeRow(ctx, id)
}

// removeProbe ends a pending or live probe. A probe that has already ended comes back as
// it is.
func (st *Store) removeProbe(ctx context.Context, id string) (probeRow, error) {
	st.probeMu.Lock()
	defer st.probeMu.Unlock()
	p, err := st.probe(ctx, id)
	if err != nil || (p.State != probePending && p.State != probeLive) {
		return p, err
	}
	if _, err := st.db.ExecContext(ctx, `UPDATE debug_probes SET state = 'removed', ended_us = ?
WHERE id = ? AND state IN ('pending', 'live')`, st.nowUS(), id); err != nil {
		return p, err
	}
	return st.probeRow(ctx, id)
}

// probes lists probes, newest first, and how many match in all.
func (st *Store) probes(ctx context.Context, only *buildSet, service, state string, offset, size int) ([]probeRow, int, error) {
	if _, err := st.expireProbes(ctx); err != nil {
		return nil, 0, err
	}
	where := `(? = '' OR service = ?) AND (? = '' OR state = ?)`
	args := []any{service, service, state, state}
	where, args = only.and(where, args, "service", "version")
	rows, err := st.db.QueryContext(ctx, `SELECT `+probeCols+`, count(*) OVER () FROM debug_probes WHERE `+where+
		` ORDER BY created_us DESC, id DESC LIMIT ? OFFSET ?`, append(args, size, offset)...)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = rows.Close() }()
	var out []probeRow
	total := 0
	for rows.Next() {
		r, err := scanProbe(rows, &total)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	if len(out) == 0 && offset > 0 {
		total, err = st.count(ctx, `SELECT count(*) FROM debug_probes WHERE `+where, args...)
	}
	return out, total, err
}

// liveProbes answers the live probes of one build: what its service sets at its lines.
func (st *Store) liveProbes(ctx context.Context, service, version string) ([]probeRow, error) {
	if _, err := st.expireProbes(ctx); err != nil {
		return nil, err
	}
	rows, err := st.db.QueryContext(ctx, `SELECT `+probeCols+` FROM debug_probes
WHERE service = ? AND version = ? AND state = 'live' ORDER BY id`, service, version)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []probeRow
	for rows.Next() {
		r, err := scanProbe(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// admitHits counts the hits a build sent, per probe id, against each probe's limit, and
// answers how many of each the store keeps. Only a live probe of that build takes hits;
// the hit that reaches max_hits makes it done. A service may send a few more than its
// limit between two polls, and those are dropped here, so a probe never keeps more than
// max_hits captures.
func (st *Store) admitHits(ctx context.Context, b build, want map[string]int) (map[string]int, error) {
	st.probeMu.Lock()
	defer st.probeMu.Unlock()
	if _, err := st.expireProbes(ctx); err != nil {
		return nil, err
	}
	got := make(map[string]int, len(want))
	now := st.nowUS()
	for id, n := range want {
		var hits, maxHits int32
		err := st.db.QueryRowContext(ctx, `SELECT hits, max_hits FROM debug_probes
WHERE id = ? AND service = ? AND version = ? AND state = 'live'`, id, b.Service, b.Version).Scan(&hits, &maxHits)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, err
		}
		k := min(n, int(maxHits-hits))
		if k <= 0 {
			continue
		}
		state, ended := probeLive, int64(0)
		if int(hits)+k >= int(maxHits) {
			state, ended = probeDone, now
		}
		if _, err := st.db.ExecContext(ctx, `UPDATE debug_probes SET hits = hits + ?, state = ?, ended_us = ? WHERE id = ?`,
			k, state, ended, id); err != nil {
			return nil, err
		}
		got[id] = k
	}
	return got, nil
}
