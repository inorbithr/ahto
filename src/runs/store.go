// Package runs keeps the node's run table (atlas/rfc/0024-run-table.md): one row per
// agent run, the state it is in, the peer that holds it and its lease, and an
// append-only log of its events. A run moves only along the transition table in
// state.go, by a compare and set on the state it is in, and each move adds its event
// with the run's next seq in the same transaction. The store has no goroutines: the
// reconciler is Expire and ReconcilePeer, called by whoever owns the ticker.
package runs

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/inorbithr/ahto/src/adapters/duckdb"
	"github.com/inorbithr/ahto/src/internal/broadcast"
	"github.com/inorbithr/ahto/src/internal/datadir"
	"github.com/inorbithr/ahto/src/internal/redact"
	"github.com/inorbithr/ahto/src/internal/ulid"
)

// Settings say where the node's run table is and how its leases are kept.
type Settings struct {
	// Path is the DuckDB file of the store. The default is runs/runs.duckdb in ahto's
	// data folder ($XDG_DATA_HOME/ahto, or ~/.local/share/ahto).
	Path string `yaml:"path"`
	// Limits cap the table's DuckDB threads and memory. The node sets them at open time from
	// lake.Limits.StoreEngine; they are not a setting.
	Limits duckdb.StoreLimits `yaml:"-"`
	// Lease is how long a run the node holds stays its own without a renewal. The node
	// renews it every third of that while the run lives. Default DefaultLease.
	Lease time.Duration `yaml:"lease"`
	// ExpireEvery is how often the node marks lost the runs whose lease ran out.
	// Default DefaultExpireEvery.
	ExpireEvery time.Duration `yaml:"expire_every"`
	// Keep is how long a finished, failed, lost or cancelled run and its events stay in the table
	// after it ended. The node prunes older ones at start and every hour. Default
	// DefaultKeep; at least an hour.
	Keep time.Duration `yaml:"keep"`
	// MaxDiffMiB is the largest diff of one run the table keeps, in MiB; a larger one is
	// named by its hash and size only. 0 keeps no diff. Default DefaultMaxDiffMiB.
	MaxDiffMiB int `yaml:"max_diff_mib"`
	// DiffBudgetMiB is the most all kept diffs hold together, in MiB: past it the oldest
	// diffs are dropped, their rows stay. 0 keeps no diff. Default DefaultDiffBudgetMiB.
	DiffBudgetMiB int `yaml:"diff_budget_mib"`
	// MaxAnswerKiB is the most of a run's final answer its row keeps, in KiB; a longer one
	// is cut and marked. 0 keeps no answer in the row. Default DefaultMaxAnswerKiB.
	MaxAnswerKiB int `yaml:"max_answer_kib"`
}

// The defaults of Settings.
const (
	DefaultLease         = 2 * time.Minute
	DefaultExpireEvery   = 30 * time.Second
	DefaultKeep          = 30 * 24 * time.Hour
	DefaultMaxDiffMiB    = 16
	DefaultDiffBudgetMiB = 512
	DefaultMaxAnswerKiB  = 256
	// PruneEvery is how often the node prunes runs older than Keep.
	PruneEvery = time.Hour
)

// SetDefaults fills the default path, lease, expire interval and keep.
func (s *Settings) SetDefaults() {
	s.Path = datadir.Join("runs", "runs.duckdb")
	s.Lease, s.ExpireEvery, s.Keep = DefaultLease, DefaultExpireEvery, DefaultKeep
	s.MaxDiffMiB, s.DiffBudgetMiB, s.MaxAnswerKiB = DefaultMaxDiffMiB, DefaultDiffBudgetMiB, DefaultMaxAnswerKiB
}

// Validate reports every problem of the settings.
func (s Settings) Validate() error {
	var errs []error
	if s.Path == "" {
		errs = append(errs, errors.New("runs.path is empty and there is no home folder to default to"))
	}
	if s.Lease < 3*time.Second {
		errs = append(errs, fmt.Errorf("runs.lease %s is under 3s", s.Lease))
	}
	if s.ExpireEvery < 100*time.Millisecond {
		errs = append(errs, fmt.Errorf("runs.expire_every %s is under 100ms", s.ExpireEvery))
	}
	if s.Keep < time.Hour {
		errs = append(errs, fmt.Errorf("runs.keep %s is under 1h", s.Keep))
	}
	if s.MaxDiffMiB < 0 || s.DiffBudgetMiB < 0 || s.MaxAnswerKiB < 0 {
		errs = append(errs, errors.New("runs.max_diff_mib, runs.diff_budget_mib and runs.max_answer_kib are 0 or more"))
	}
	return errors.Join(errs...)
}

// Outside refuses a Path inside dir, the folder of the setting key: a folder that
// another part of ahto lets its users read, such as lake.dir, which the query engine
// reads. The run table holds prompts and tool output, so it must live elsewhere.
func (s Settings) Outside(key, dir string) error {
	if datadir.Within(s.Path, dir) {
		return fmt.Errorf("runs.path %s is inside %s %s, which ahto lets its users read; move it out", s.Path, key, dir)
	}
	return nil
}

// Options are what the node gives the store besides its settings.
type Options struct {
	// Now is the wall clock; nil is time.Now. Tests set it.
	Now func() time.Time
}

// Store is the run table of one node. It is safe for concurrent use: writes are
// serialised, reads run beside them.
type Store struct {
	db      *duckdb.DB
	nowFunc func() time.Time
	key     []byte // the state-hash key (decision.go)
	keyPath string
	changed broadcast.Signal
	mu      sync.Mutex // serialises writes
}

// Open opens (or makes) the store file read-write and brings its schema up to date. It
// fails when another process holds the file. The file holds prompts and tool output,
// so it is private: its folder must be this user's alone, and the file is 0600 (see
// duckdb.StoreFile). Of the settings it reads only the path: the lease, the expire
// interval and the keep are the node's to apply.
func Open(ctx context.Context, s Settings, o Options) (*Store, error) {
	db, _, err := duckdb.OpenStore(ctx, duckdb.StoreFile{Name: "run", Migrations: "runs", Key: "runs.path", Path: s.Path, Private: true, Limits: s.Limits})
	if err != nil {
		return nil, err
	}
	key, err := loadKey(filepath.Dir(s.Path))
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	return &Store{db: db, nowFunc: o.Now, key: key, keyPath: filepath.Join(filepath.Dir(s.Path), keyName)}, nil
}

// Close closes the file.
func (st *Store) Close() error { return st.db.Close() }

// Changed is closed at the next write that adds an event. A watcher takes it, reads
// the events after the last seq it has, and waits on it.
func (st *Store) Changed() <-chan struct{} { return st.changed.C() }

// now is the clock in UTC, cut to the microseconds DuckDB keeps, so a time read back
// equals the time written.
func (st *Store) now() time.Time { return stamp(st.nowFunc) }

func stamp(f func() time.Time) time.Time {
	if f == nil {
		f = time.Now
	}
	return f().UTC().Truncate(time.Microsecond)
}

// Run is one row of the run table. A zero time is a step the run has not taken.
type Run struct {
	ID     string
	TaskID string // the task it serves; "" for none
	// ParentRunID is the run that started it (a subagent's parent), on the same task; "" for none.
	ParentRunID string
	Agent       string
	BaseCommit  string
	Provider    string // the sandbox provider it runs in; "" for none
	Repo        string // the repository it works on, cleaned; "" for none
	Peer        string // the peer it is assigned to; "" while queued
	State       State
	CreatedAt   time.Time
	QueuedAt    time.Time // the last time it entered queued
	AssignedAt  time.Time
	StartedAt   time.Time
	EndedAt     time.Time
	LeaseUntil  time.Time // zero unless assigned or running
	ExitCode    *int      // nil until it finished or failed with a code
	Error       string    // why it failed or was lost
	Seq         int64     // the seq of its newest event
	Model       string    // the model it ran with; "" when none was recorded
	StartedBy   string    // the person the gateway signed in; "" with identity off or before it was kept
	Usage       Usage     // what it used, set when it ends
	// The run record's plain labels (RFC 0056): ahto reads them as opaque text, a host or
	// the starter fills them. Harness names the tool family, Host a node or tab for display,
	// WaitingOn the notification id the run waits for a person on.
	Harness, Host, WaitingOn string
}

// KeptUntil is when a table that keeps runs for keep drops r: its end, or its start
// while it lives, plus keep. Pruning runs every PruneEvery, so the row may outlive it.
func (r Run) KeptUntil(keep time.Duration) time.Time {
	at := r.EndedAt
	if at.IsZero() {
		at = r.StartedAt
	}
	if at.IsZero() {
		at = r.CreatedAt
	}
	return at.Add(keep)
}

// Usage is what a run used, kept on its row.
type Usage struct {
	InputTokens, OutputTokens, CachedTokens int64
	CostUSD                                 float64
	CostKnown                               bool // CostUSD is a price; false is "unknown", not "free"
	Turns                                   int
	ToolCalls, FailedToolCalls              int
}

// Event is one entry of a run's log.
type Event struct {
	RunID string
	Seq   int64 // 1 for the first event of the run, then one more for each
	At    time.Time
	Kind  string // KindState for a transition, else what the writer named
	From  State  // a transition's states; "" for other kinds
	To    State
	Peer  string
	Text  string
	// Truncated is set when Text was cut at MaxText; FullBytes is then its length in
	// bytes before the cut. A row that was not cut has neither.
	Truncated bool
	FullBytes int64
}

// KindState is the kind of the event a transition adds to the run table. The stream
// event kind "state" of the agent service (agent.EventState) is another thing: a message
// with the run's id, never stored as a row.
const KindState = "state"

// New is what a new run is made from.
type New struct {
	TaskID string
	// ParentRunID is the run that starts this one; "" for none. The caller checked it exists.
	ParentRunID string
	Harness     string
	Host        string
	Agent       string
	BaseCommit  string
	Provider    string
	Model       string // the model the run uses; "" for none
	// StartedBy is the person that started the run (the gateway's); "" for none, kept as NULL.
	StartedBy string
	// Repo is the repository URL; the store keeps it cleaned, like an event's text.
	Repo string
}

// Change asks for one transition.
type Change struct {
	// From is the state the caller read. "" takes the state the row is in now; either
	// way the update is a compare and set on that state.
	From State
	To   State
	// Peer is the peer that takes the run when To is Assigned. For any other move a
	// non-empty Peer must be the peer the run is assigned to.
	Peer string
	// Lease is the lease from now when To is Assigned (required) or Running (optional:
	// zero keeps the lease the run has).
	Lease time.Duration
	// ExitCode is kept when To is Finished, Failed or Cancelled.
	ExitCode int
	// Error is why the run failed or was lost, kept on the row.
	Error string
	// Usage, when set, is kept when To is Finished, Failed or Cancelled.
	Usage *Usage
	// Model, when set, replaces the model the row records: a run sent to another peer
	// learns the model that peer resolved.
	Model string
	// Reason is the event's text.
	Reason string
}

const runColumns = `id, COALESCE(task_id, ''), agent, base_commit, provider, repo, peer, state, created_at, queued_at,
	assigned_at, started_at, ended_at, lease_until, exit_code, error, last_seq, model, input_tokens, output_tokens,
	cached_tokens, cost_usd, COALESCE(cost_known, false), turns, tool_calls, failed_tool_calls, COALESCE(started_by, ''),
	COALESCE(parent_run_id, ''), COALESCE(harness, ''), COALESCE(host, ''), COALESCE(waiting_on, '')`

type scanner interface{ Scan(dest ...any) error }

func scanRun(sc scanner) (Run, error) {
	var r Run
	var assigned, started, ended, lease sql.NullTime
	var code sql.NullInt64
	var state string
	if err := sc.Scan(&r.ID, &r.TaskID, &r.Agent, &r.BaseCommit, &r.Provider, &r.Repo, &r.Peer, &state, &r.CreatedAt,
		&r.QueuedAt, &assigned, &started, &ended, &lease, &code, &r.Error, &r.Seq, &r.Model, &r.Usage.InputTokens,
		&r.Usage.OutputTokens, &r.Usage.CachedTokens, &r.Usage.CostUSD, &r.Usage.CostKnown, &r.Usage.Turns,
		&r.Usage.ToolCalls, &r.Usage.FailedToolCalls, &r.StartedBy, &r.ParentRunID, &r.Harness, &r.Host, &r.WaitingOn); err != nil {
		return Run{}, err
	}
	r.State = State(state)
	r.CreatedAt, r.QueuedAt = r.CreatedAt.UTC(), r.QueuedAt.UTC()
	r.AssignedAt, r.StartedAt, r.EndedAt, r.LeaseUntil = utc(assigned), utc(started), utc(ended), utc(lease)
	if code.Valid {
		c := int(code.Int64)
		r.ExitCode = &c
	}
	return r, nil
}

func utc(t sql.NullTime) time.Time {
	if !t.Valid {
		return time.Time{}
	}
	return t.Time.UTC()
}

type querier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func getRun(ctx context.Context, q querier, id string) (Run, error) {
	r, err := scanRun(q.QueryRowContext(ctx, `SELECT `+runColumns+` FROM runs WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Run{}, fmt.Errorf("%w: %s", ErrNotFound, id)
	}
	return r, err
}

// write runs fn in one transaction, serialised with every other write, and wakes the
// watchers when it commits.
func (st *Store) write(ctx context.Context, fn func(tx *sql.Tx) error) error {
	st.mu.Lock()
	defer st.mu.Unlock()
	tx, err := st.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		// A refusal stays the *TransitionError it is when the rollback succeeds.
		if rb := tx.Rollback(); rb != nil {
			return errors.Join(err, rb)
		}
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	st.changed.Notify()
	return nil
}

// Create adds a queued run and its first event.
func (st *Store) Create(ctx context.Context, n New) (Run, error) {
	if strings.TrimSpace(n.Agent) == "" {
		return Run{}, errors.New("runs: a run needs an agent")
	}
	now := st.now()
	id := ulid.New(now)
	var task any
	if n.TaskID != "" {
		task = n.TaskID
	}
	var by any
	if n.StartedBy != "" {
		by = n.StartedBy
	}
	var out Run
	err := st.write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO runs (id, task_id, agent, base_commit, provider, repo, model, started_by, state, created_at, queued_at, last_seq, parent_run_id, harness, host)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 1, ?, ?, ?)`, id, task, n.Agent, n.BaseCommit, clean(n.Provider), clean(n.Repo), clean(n.Model), by, Queued, now, now,
			n.ParentRunID, clean(n.Harness), clean(n.Host)); err != nil {
			return err
		}
		if err := insertEvent(ctx, tx, &Event{RunID: id, Seq: 1, At: now, Kind: KindState, To: Queued}); err != nil {
			return err
		}
		var err error
		out, err = getRun(ctx, tx, id)
		return err
	})
	return out, err
}

// Get is one run.
func (st *Store) Get(ctx context.Context, id string) (Run, error) {
	return getRun(ctx, st.db, id)
}

// Filter narrows List. Empty fields do not filter.
type Filter struct {
	// StartedBy lists the runs of one person only (the gateway's person); "" lists every run.
	StartedBy string
	Peer      string
	TaskID    string
	// ParentRunID lists the children of one run.
	ParentRunID string
	Agent       string
	States      []State
	// Newest lists the newest run first; the default is the oldest first.
	Newest bool
	// After is the id of the last run of the page before: List starts after it, in the
	// order Newest says.
	After string
	// Limit caps the runs listed; 0 lists them all.
	Limit int
}

// List is the runs that match f, oldest first unless f.Newest.
func (st *Store) List(ctx context.Context, f Filter) ([]Run, error) {
	var where []string
	var args []any
	if f.Agent != "" {
		where, args = append(where, "agent = ?"), append(args, f.Agent)
	}
	order := "id"
	if f.After != "" {
		op := ">"
		if f.Newest {
			op = "<"
		}
		where, args = append(where, "id "+op+" ?"), append(args, f.After)
	}
	if f.Newest {
		order = "id DESC"
	}
	if f.StartedBy != "" {
		where, args = append(where, "started_by = ?"), append(args, f.StartedBy)
	}
	if f.Peer != "" {
		where, args = append(where, "peer = ?"), append(args, f.Peer)
	}
	if f.TaskID != "" {
		where, args = append(where, "task_id = ?"), append(args, f.TaskID)
	}
	if f.ParentRunID != "" {
		where, args = append(where, "parent_run_id = ?"), append(args, f.ParentRunID)
	}
	if len(f.States) > 0 {
		marks := make([]string, len(f.States))
		for i, s := range f.States {
			marks[i] = "?"
			args = append(args, string(s))
		}
		where = append(where, "state IN ("+strings.Join(marks, ", ")+")")
	}
	q := `SELECT ` + runColumns + ` FROM runs`
	if len(where) > 0 {
		q += ` WHERE ` + strings.Join(where, " AND ")
	}
	q += ` ORDER BY ` + order
	if f.Limit > 0 {
		q, args = q+` LIMIT ?`, append(args, f.Limit)
	}
	rows, err := st.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	var out []Run
	for rows.Next() {
		r, err := scanRun(rows)
		if err != nil {
			return nil, errors.Join(err, rows.Close())
		}
		out = append(out, r)
	}
	return out, errors.Join(rows.Err(), rows.Close())
}

// Transition moves a run as c asks and adds the event in the same transaction. A move
// the table does not allow, a row no longer in c.From, or a run held by another peer
// is refused with a *TransitionError and leaves the row as it was.
func (st *Store) Transition(ctx context.Context, id string, c Change) (Run, error) {
	if err := c.check(); err != nil {
		return Run{}, err
	}
	var out Run
	err := st.write(ctx, func(tx *sql.Tx) error {
		var err error
		out, err = move(ctx, tx, id, c, st.now(), time.Time{})
		return err
	})
	return out, err
}

// check refuses a change that could never succeed.
func (c Change) check() error {
	switch {
	case !c.To.Valid():
		return fmt.Errorf("runs: %q is not a state", c.To)
	case c.From != "" && !c.From.Valid():
		return fmt.Errorf("runs: %q is not a state", c.From)
	case c.Lease < 0:
		return errors.New("runs: a lease is not negative")
	case c.To == Assigned && (c.Peer == "" || c.Lease == 0):
		return errors.New("runs: an assignment needs a peer and a lease")
	}
	return nil
}

// move is one transition inside tx at the time at. A non-zero expiredBy also needs the
// lease to have run out by then, so the reconciler never takes a run renewed after it
// looked.
func move(ctx context.Context, tx *sql.Tx, id string, c Change, at, expiredBy time.Time) (Run, error) {
	r, err := getRun(ctx, tx, id)
	if err != nil {
		return Run{}, err
	}
	refuse := func(reason string) (Run, error) {
		return Run{}, &TransitionError{ID: id, From: r.State, To: c.To, Reason: reason}
	}
	switch {
	case c.From != "" && c.From != r.State:
		return refuse(ReasonStale)
	case !Allowed(r.State, c.To):
		return refuse(ReasonNotAllowed)
	case c.To != Assigned && c.Peer != "" && c.Peer != r.Peer:
		return refuse(ReasonOtherPeer)
	case c.To == Running && !r.LeaseUntil.After(at):
		return refuse(ReasonExpired)
	}
	set, args := "", []any{c.To}
	peer := r.Peer
	switch c.To {
	case Assigned:
		peer = c.Peer
		set, args = `peer = ?, assigned_at = ?, lease_until = ?`, append(args, c.Peer, at, at.Add(c.Lease))
	case Queued:
		set, args = `peer = '', lease_until = NULL, queued_at = ?`, append(args, at)
	case Running:
		set, args = `started_at = ?`, append(args, at)
		if c.Lease > 0 {
			set, args = set+`, lease_until = ?`, append(args, at.Add(c.Lease))
		}
	case Finished, Failed, Cancelled:
		set, args = `ended_at = ?, lease_until = NULL, exit_code = ?, error = ?`, append(args, at, c.ExitCode, clean(c.Error))
		if u := c.Usage; u != nil {
			set += `, input_tokens = ?, output_tokens = ?, cached_tokens = ?, cost_usd = ?, cost_known = ?, turns = ?, tool_calls = ?, failed_tool_calls = ?`
			args = append(args, u.InputTokens, u.OutputTokens, u.CachedTokens, u.CostUSD, u.CostKnown, u.Turns, u.ToolCalls, u.FailedToolCalls)
		}
	case Lost:
		set, args = `ended_at = ?, lease_until = NULL, error = ?`, append(args, at, clean(c.Error))
	}
	if c.Model != "" {
		set, args = set+`, model = ?`, append(args, c.Model)
	}
	q := `UPDATE runs SET state = ?, ` + set + `, last_seq = last_seq + 1 WHERE id = ? AND state = ? AND peer = ?`
	args = append(args, id, r.State, r.Peer)
	if !expiredBy.IsZero() {
		q, args = q+` AND lease_until <= ?`, append(args, expiredBy)
	}
	var seq int64
	if err := tx.QueryRowContext(ctx, q+` RETURNING last_seq`, args...).Scan(&seq); errors.Is(err, sql.ErrNoRows) {
		return refuse(ReasonStale)
	} else if err != nil {
		return Run{}, err
	}
	text := c.Reason
	if text == "" {
		text = c.Error
	}
	if err := insertEvent(ctx, tx, &Event{RunID: id, Seq: seq, At: at, Kind: KindState, From: r.State, To: c.To, Peer: peer, Text: text}); err != nil {
		return Run{}, err
	}
	return getRun(ctx, tx, id)
}

// MaxText is the most bytes of text an event or a run's error keeps: a longer text is
// cut at a character boundary and ends with "...". An event is a line of a log, not the
// output itself.
const MaxText = 8 << 10

// clean is text as the store keeps it (redact.Text): printable only, its secrets and
// URL passwords masked, and cut to MaxText. A prompt or a tool's output holds what the
// agent read, keys and tokens too.
func clean(text string) string { return redact.Text(text, MaxText) }

// insertEvent adds e with its text cleaned, which it writes back into e with whether
// the text was cut and how long it was.
func insertEvent(ctx context.Context, tx *sql.Tx, e *Event) error {
	full := len(e.Text)
	var cut bool
	e.Text, cut = redact.TextCut(e.Text, MaxText)
	e.Truncated, e.FullBytes = cut, 0
	if cut {
		e.FullBytes = int64(full)
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO run_events (run_id, seq, happened_at, kind, from_state, to_state, peer, text, truncated, full_bytes)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		e.RunID, e.Seq, e.At, e.Kind, string(e.From), string(e.To), e.Peer, e.Text, e.Truncated, e.FullBytes)
	return err
}

// Assign hands a queued run to peer with a lease from now.
func (st *Store) Assign(ctx context.Context, id, peer string, lease time.Duration) (Run, error) {
	return st.Transition(ctx, id, Change{From: Queued, To: Assigned, Peer: peer, Lease: lease})
}

// Refuse puts a run peer was assigned back in the queue, for reason.
func (st *Store) Refuse(ctx context.Context, id, peer, reason string) (Run, error) {
	return st.Transition(ctx, id, Change{From: Assigned, To: Queued, Peer: peer, Reason: reason})
}

// Start marks a run peer was assigned as running and renews its lease from now. A
// lease that has expired is not started: the run is lost once the reconciler runs.
func (st *Store) Start(ctx context.Context, id, peer string, lease time.Duration) (Run, error) {
	return st.Transition(ctx, id, Change{From: Assigned, To: Running, Peer: peer, Lease: lease})
}

// Finish ends a run peer runs, well, with its exit code.
func (st *Store) Finish(ctx context.Context, id, peer string, exitCode int) (Run, error) {
	return st.Transition(ctx, id, Change{From: Running, To: Finished, Peer: peer, ExitCode: exitCode})
}

// Fail ends a run peer runs with an error and its exit code.
func (st *Store) Fail(ctx context.Context, id, peer string, exitCode int, errText string) (Run, error) {
	return st.Transition(ctx, id, Change{From: Running, To: Failed, Peer: peer, ExitCode: exitCode, Error: errText})
}

// NoExitCode is the exit code of a run that ended with no process exit status: the
// agent talks HTTP, did not start, or was stopped before its process exited.
const NoExitCode = -1

// Lose marks an assigned or running run lost, for reason.
func (st *Store) Lose(ctx context.Context, id, reason string) (Run, error) {
	return st.Transition(ctx, id, Change{To: Lost, Error: reason})
}

// Renew moves the lease of a run peer holds to lease from now. It adds no event. It is
// refused when the run is not assigned or running, is held by another peer, or its
// lease has already run out: a run whose lease expired only waits for the reconciler
// to mark it lost.
func (st *Store) Renew(ctx context.Context, id, peer string, lease time.Duration) (Run, error) {
	if lease <= 0 {
		return Run{}, errors.New("runs: a lease is positive")
	}
	var out Run
	err := st.write(ctx, func(tx *sql.Tx) error {
		r, err := getRun(ctx, tx, id)
		if err != nil {
			return err
		}
		now := st.now()
		reason := ""
		switch {
		case !r.State.Live():
			reason = ReasonNoLease
		case r.Peer != peer:
			reason = ReasonOtherPeer
		case !r.LeaseUntil.After(now):
			reason = ReasonExpired
		}
		if reason != "" {
			return &TransitionError{ID: id, From: r.State, To: r.State, Reason: reason}
		}
		res, err := tx.ExecContext(ctx, `UPDATE runs SET lease_until = ? WHERE id = ? AND state = ? AND peer = ? AND lease_until > ?`,
			now.Add(lease), id, r.State, peer, now)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil || n != 1 {
			return errors.Join(err, &TransitionError{ID: id, From: r.State, To: r.State, Reason: ReasonStale})
		}
		out, err = getRun(ctx, tx, id)
		return err
	})
	return out, err
}

// AddEvent appends an event of kind to a run's log with its next seq. Any run takes
// events, a final one too; kind is not KindState, which only transitions write.
func (st *Store) AddEvent(ctx context.Context, id, kind, text string) (Event, error) {
	return st.addEvent(ctx, id, kind, text, nil)
}

// addEvent is AddEvent that also runs also, when set, in the same transaction.
func (st *Store) addEvent(ctx context.Context, id, kind, text string, also func(tx *sql.Tx) error) (Event, error) {
	if kind == "" || kind == KindState {
		return Event{}, fmt.Errorf("runs: an event kind is not empty and not %q", KindState)
	}
	var out Event
	err := st.write(ctx, func(tx *sql.Tx) error {
		e := Event{RunID: id, At: st.now(), Kind: kind, Text: text}
		err := tx.QueryRowContext(ctx, `UPDATE runs SET last_seq = last_seq + 1 WHERE id = ? RETURNING last_seq, peer`, id).Scan(&e.Seq, &e.Peer)
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("%w: %s", ErrNotFound, id)
		}
		if err != nil {
			return err
		}
		out = e
		if err := insertEvent(ctx, tx, &out); err != nil {
			return err
		}
		if also != nil {
			return also(tx)
		}
		return nil
	})
	return out, err
}

// The page sizes of Events.
const (
	DefaultEvents = 100
	MaxEvents     = 1000
)

// Events is up to limit events of a run with a seq above after, in seq order: 0 reads
// from the start, and a watcher that has read up to seq N asks for after N. limit 0 is
// DefaultEvents; more than MaxEvents is MaxEvents.
func (st *Store) Events(ctx context.Context, id string, after int64, limit int) ([]Event, error) {
	if limit <= 0 {
		limit = DefaultEvents
	}
	limit = min(limit, MaxEvents)
	rows, err := st.db.QueryContext(ctx, `SELECT run_id, seq, happened_at, kind, from_state, to_state, peer, text, COALESCE(truncated, false), COALESCE(full_bytes, 0)
		FROM run_events WHERE run_id = ? AND seq > ? ORDER BY seq LIMIT ?`, id, after, limit)
	if err != nil {
		return nil, err
	}
	var out []Event
	for rows.Next() {
		var e Event
		var from, to string
		if err := rows.Scan(&e.RunID, &e.Seq, &e.At, &e.Kind, &from, &to, &e.Peer, &e.Text, &e.Truncated, &e.FullBytes); err != nil {
			return nil, errors.Join(err, rows.Close())
		}
		e.At, e.From, e.To = e.At.UTC(), State(from), State(to)
		out = append(out, e)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, err
	}
	if len(out) == 0 {
		if _, err := st.Get(ctx, id); err != nil {
			return nil, err
		}
	}
	return out, nil
}
