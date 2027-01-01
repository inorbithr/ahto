// Package task keeps the node's task tree (atlas/rfc/0020-native-task-tree.md): one
// DuckDB file with an append-only op log (task_ops) and the tasks and links the ops add
// up to. Every write goes through the rules in guards.go and appends one op per task it
// changes; reads use the materialised rows.
package task

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/inorbithr/ahto/src/adapters/duckdb"
	"github.com/inorbithr/ahto/src/internal/broadcast"
	"github.com/rs/zerolog/log"
)

// Options are what the node gives the store besides its settings.
type Options struct {
	// PeerID names the node in each op: its libp2p peer id when it has a p2p key.
	// Empty keeps a random id the store makes once and remembers.
	PeerID string
	// Sign signs an op_id with the node's p2p key. Nil leaves sig empty.
	Sign func(msg []byte) ([]byte, error)
	// Verify checks a signature over an op_id against the key that a peer id holds, and is
	// ErrNoKey when it holds none. Nil can check none.
	Verify func(peerID string, msg, sig []byte) error
	// Now is the wall clock; nil is time.Now. Tests set it.
	Now func() time.Time
	// Network names the network the node's shared artifact ops are written in (RFC 0066);
	// empty is "local". Private artifacts never use it.
	Network string
	// Artifacts are the artifact limits; a zero field is RFC 0066's default.
	Artifacts ArtifactLimits
}

// Store is the task store of one node. It is safe for concurrent use: writes are
// serialised, reads run beside them.
type Store struct {
	db      *duckdb.DB
	verify  func(peerID string, msg, sig []byte) error
	clock   clock
	changed broadcast.Signal

	mu   sync.Mutex // serialises writes; guards the identity (peer, sign, seq, heads) and formed
	peer string
	sign func([]byte) ([]byte, error)
	seq  int64
	// taken are the numbers above seq that ops naming this node have already (numbers).
	taken map[int64]bool
	// formed says some task may have a form setting (form.go). While it is false no write
	// looks for one, so a store without the setting does no more work than before it.
	formed bool

	network        string
	limits         ArtifactLimits
	afterBlobCheck func()     // a test hook: between the sweep's check of a blob and its removal
	blobs          *blobStore // the files of artifact blobs, in artifacts/ beside the store file
	// watchReplay and watchLag bound a WatchArtifacts stream (watchReplayMax, watchLagMax; tests lower them).
	watchReplay, watchLag int
	// heads are the last op ids of the node's two scoped chains (RFC 0066): the network
	// chain, and the node-local chain of private artifacts. Index by chainOf.
	heads [2]string
	// owed is since when the file may hold forgotten words (keyRewrite), nil when it holds none.
	owed atomic.Pointer[time.Time]
}

// schema_info keys the store keeps.
const (
	keyPeer    = "task_peer_id"
	keyRebuild = "task_rebuild"
)

// Open opens (or makes) the store file read-write and brings its schema up to date. It
// fails when another process holds the file.
func Open(ctx context.Context, s Settings, o Options) (*Store, error) {
	if err := s.Validate(); err != nil {
		return nil, err
	}
	file := duckdb.StoreFile{Name: "task", Migrations: "tasks", Key: "tasks.path", Path: s.Path, Limits: s.Limits}
	db, _, err := duckdb.OpenStore(ctx, file)
	if err != nil {
		return nil, err
	}
	if err := file.RemoveLeftovers(); err != nil {
		log.Warn().Err(err).Msg("task store: what an earlier stop left beside the file could not be removed; it may hold forgotten words")
	}
	blobs, err := openBlobStore(filepath.Join(filepath.Dir(s.Path), "artifacts"))
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	st := &Store{blobs: blobs, db: db, verify: o.Verify, clock: clock{nowFunc: o.Now}, network: o.Network, limits: o.Artifacts.withDefaults(), watchReplay: watchReplayMax, watchLag: watchLagMax}
	if st.network == "" {
		st.network = "local"
	}
	if err := st.init(ctx, o); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("task store %s: %w", s.Path, err)
	}
	if err := st.rewriteOwed(ctx, file); err != nil {
		return nil, fmt.Errorf("task store %s: %w", s.Path, err)
	}
	return st, nil
}

// SetIdentity changes who the store writes its ops as, while it runs: the id, its signature,
// the next number and the heads of both chains, in one step between two writes. It gives what a
// restart with the same Options gives: an empty peer is the store's own id again. On an error
// nothing changed.
func (st *Store) SetIdentity(ctx context.Context, peer string, sign func([]byte) ([]byte, error)) error {
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.identify(ctx, peer, sign)
}

// identify is SetIdentity under st.mu, or before the store is shared.
func (st *Store) identify(ctx context.Context, peer string, sign func([]byte) ([]byte, error)) error {
	if peer == "" {
		var err error
		if peer, err = st.info(ctx, keyPeer); err != nil {
			return err
		}
		if peer == "" {
			var b [10]byte
			_, _ = rand.Read(b[:])
			peer = "local-" + hex.EncodeToString(b[:])
			if err := st.setInfo(ctx, st.db.DB, keyPeer, peer); err != nil {
				return err
			}
		}
	}
	seq, taken, err := st.numbers(ctx, peer)
	if err != nil {
		return err
	}
	// The last scoped op by its clock reading, which only grows: a number can fill a hole (numbers).
	var heads [2]string
	for i, net := range []string{st.network, ""} {
		var head sql.NullString
		if err := st.db.QueryRowContext(ctx, `SELECT op_id FROM task_ops WHERE peer_id = ? AND scope <> '' AND network = ? ORDER BY hlc DESC LIMIT 1`, peer, net).Scan(&head); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		heads[i] = head.String
	}
	st.peer, st.sign, st.seq, st.taken, st.heads = peer, sign, seq, taken, heads
	return nil
}

func (st *Store) init(ctx context.Context, o Options) error {
	if err := st.identify(ctx, o.PeerID, o.Sign); err != nil {
		return err
	}
	var last sql.NullString
	if err := st.db.QueryRowContext(ctx, `SELECT max(hlc) FROM task_ops`).Scan(&last); err != nil {
		return err
	}
	st.clock.observe(last.String)
	// An import that stopped between its op log and its rows finishes here.
	pending, err := st.info(ctx, keyRebuild)
	if err != nil {
		return err
	}
	if pending != "" {
		if err := st.applyForgets(ctx); err != nil {
			return err
		}
		return st.rebuild(ctx)
	}
	return st.db.QueryRowContext(ctx, `SELECT count(*) > 0 FROM tasks WHERE form <> ''`).Scan(&st.formed)
}

// Close closes the file.
func (st *Store) Close() error { return st.db.Close() }

// PeerID is the id the store writes its ops as.
func (st *Store) PeerID() string {
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.peer
}

func (st *Store) info(ctx context.Context, key string) (string, error) {
	var v string
	err := st.db.QueryRowContext(ctx, `SELECT value FROM schema_info WHERE key = ?`, key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return v, err
}

type execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

func (st *Store) setInfo(ctx context.Context, x execer, key, value string) error {
	if value == "" {
		_, err := x.ExecContext(ctx, `DELETE FROM schema_info WHERE key = ?`, key)
		return err
	}
	_, err := x.ExecContext(ctx, `INSERT OR REPLACE INTO schema_info (key, value, updated_at) VALUES (?, ?, current_timestamp)`, key, value)
	return err
}

// row is a task as the tasks table holds it.
type row struct {
	ID, ParentID, Rank, Title, Body, State, Size string
	Hours                                        float64
	StartOn, DueOn                               string
	Labels                                       []string
	Assignee, RepositoryID                       string
	Acceptance, Evidence                         []string
	PR                                           string
	Issue                                        string // canonical ref of the linked issue, see issue.go
	Folders                                      []string
	Form                                         string // a project's form setting: "", tell or refuse
	Deleted                                      bool
	Version                                      string
	CreatedAt                                    time.Time
	CreatedBy                                    string
	UpdatedAt                                    time.Time
}

// rowColumns select a row in the order scanRow reads it.
const rowColumns = `t.id, COALESCE(t.parent_id, ''), t.rank, t.title, t.body, t.state, t.size,
	COALESCE(t.hours, 0), COALESCE(CAST(t.start_on AS VARCHAR), ''), COALESCE(CAST(t.due_on AS VARCHAR), ''),
	t.labels, t.assignee, COALESCE(t.repository_id, ''), t.acceptance, t.evidence, t.pr, t.deleted,
	t.version, t.created_at, t.created_by, t.updated_at, COALESCE(t.issue, ''), COALESCE(t.folders, []),
	COALESCE(t.form, '')`

type scanner interface{ Scan(dest ...any) error }

// scanRow reads rowColumns, then extra.
func scanRow(sc scanner, extra ...any) (*row, error) {
	var r row
	var labels, acceptance, evidence, folders strList
	dest := []any{&r.ID, &r.ParentID, &r.Rank, &r.Title, &r.Body, &r.State, &r.Size,
		&r.Hours, &r.StartOn, &r.DueOn, &labels, &r.Assignee, &r.RepositoryID, &acceptance,
		&evidence, &r.PR, &r.Deleted, &r.Version, &r.CreatedAt, &r.CreatedBy, &r.UpdatedAt, &r.Issue, &folders, &r.Form}
	if err := sc.Scan(append(dest, extra...)...); err != nil {
		return nil, err
	}
	r.Labels, r.Acceptance, r.Evidence, r.Folders = labels, acceptance, evidence, folders
	return &r, nil
}

// strList scans a VARCHAR[].
type strList []string

func (l *strList) Scan(v any) error {
	*l = (*l)[:0]
	if v == nil {
		return nil
	}
	items, ok := v.([]any)
	if !ok {
		return fmt.Errorf("task: a list column is %T", v)
	}
	out := make([]string, 0, len(items))
	for _, it := range items {
		s, _ := it.(string)
		out = append(out, s)
	}
	*l = out
	return nil
}

// values are the row's columns in table order, for an insert or the appender.
func (r *row) values() []any {
	nul := func(s string) any {
		if s == "" {
			return nil
		}
		return s
	}
	day := func(s string) any {
		if t, err := time.Parse(time.DateOnly, s); err == nil {
			return t
		}
		return nil
	}
	var hours any
	if r.Hours != 0 {
		hours = r.Hours
	}
	return []any{r.ID, nul(r.ParentID), r.Rank, r.Title, r.Body, r.State, r.Size, hours,
		day(r.StartOn), day(r.DueOn), list(r.Labels), r.Assignee, nul(r.RepositoryID),
		list(r.Acceptance), list(r.Evidence), r.PR, r.Deleted, r.Version, r.CreatedAt,
		r.CreatedBy, r.UpdatedAt, r.Issue, list(r.Folders), r.Form}
}

// body is what an op changes, as JSON. A nil field is not changed.
type body struct {
	Title        *string   `json:"title,omitempty"`
	Body         *string   `json:"body,omitempty"`
	Size         *string   `json:"size,omitempty"`
	Hours        *float64  `json:"hours,omitempty"`
	StartOn      *string   `json:"start_on,omitempty"`
	DueOn        *string   `json:"due_on,omitempty"`
	Labels       *[]string `json:"labels,omitempty"`
	Folders      *[]string `json:"folders,omitempty"`
	Assignee     *string   `json:"assignee,omitempty"`
	RepositoryID *string   `json:"repository_id,omitempty"`
	Acceptance   *[]string `json:"acceptance,omitempty"`
	Evidence     *[]string `json:"evidence,omitempty"`
	PR           *string   `json:"pr,omitempty"`
	// Issue is the canonical ref of the linked forge issue; "" unlinks.
	Issue *string `json:"issue,omitempty"`
	// Form is a project's form setting; "" is off.
	Form *string `json:"form,omitempty"`

	// Actor is who wrote the op when it was not a person at a node (forge-sync).
	Actor string `json:"actor,omitempty"`

	// move and create
	ParentID *string `json:"parent_id,omitempty"`
	Rank     string  `json:"rank,omitempty"`
	// create and state
	State       string   `json:"state,omitempty"`
	Reason      string   `json:"reason,omitempty"`
	AddEvidence []string `json:"add_evidence,omitempty"`
	// link and unlink: the task is from_id
	ToID     string `json:"to_id,omitempty"`
	LinkKind string `json:"kind,omitempty"`
	// comment
	Text string `json:"text,omitempty"`
	// Role is set on a comment op that is an event of a role (role.go).
	Role *roleEvent `json:"role,omitempty"`
	// ForceReason is why the rules in Forced were skipped.
	ForceReason string   `json:"force_reason,omitempty"`
	Forced      []string `json:"forced,omitempty"`
}

// newOp makes the node's next op; the caller holds st.mu and appends it in the same
// transaction, or gives seq back on a failure.
func (st *Store) newOp(task, kind string, b *body) (*op, error) {
	raw, err := json.Marshal(b)
	if err != nil {
		return nil, err
	}
	return st.seal(&op{Task: task, Kind: kind, Body: string(raw)})
}

// numbers finds where the ops of peer, this node, go on: above the highest one that its key signed, at
// the next number no op of its name has. An import does not prove who wrote an op, so one that
// only names this node takes up its number and moves nothing. An older op without a signature
// is stepped over the same way. The caller holds st.mu, or is Open.
func (st *Store) numbers(ctx context.Context, peer string) (seq int64, taken map[int64]bool, err error) {
	if peer == st.peer {
		seq = st.seq
	}
	// Normally the first is this node's own. When none of them is, the numbers from 1 on are read:
	// each is still given once, and many planted ops cost no more than that read.
	ops, err := st.ops(ctx, `SELECT `+opColumns+` FROM task_ops WHERE peer_id = ? ORDER BY seq DESC, op_id LIMIT 32`, peer)
	if err != nil {
		return 0, nil, err
	}
	for _, o := range ops {
		// The signature is over the id: a marker's other fields are not proved by it.
		if st.checkSig(o) == nil && o.hash() == o.ID {
			seq = max(seq, o.Seq)
			break
		}
	}
	rows, err := st.db.QueryContext(ctx, `SELECT seq FROM task_ops WHERE peer_id = ? AND seq > ?`, peer, seq)
	if err != nil {
		return 0, nil, err
	}
	defer func() { _ = rows.Close() }()
	taken = map[int64]bool{}
	for rows.Next() {
		var n int64
		if err := rows.Scan(&n); err != nil {
			return 0, nil, err
		}
		taken[n] = true
	}
	if err := rows.Err(); err != nil {
		return 0, nil, err
	}
	for taken[seq+1] {
		seq++
		delete(taken, seq)
	}
	return seq, taken, nil
}

// chainOf is the index in heads of the chain an op belongs to: the node-local chain has no
// network.
func chainOf(network string) int {
	if network == "" {
		return 1
	}
	return 0
}

// seal gives o its author, number, clock reading and, when it is scoped, the head of its
// chain, then its id and signature. The caller holds st.mu.
func (st *Store) seal(o *op) (*op, error) {
	before := st.seq
	for st.seq++; st.taken[st.seq]; st.seq++ {
	}
	o.Peer, o.Seq, o.HLC = st.peer, st.seq, st.clock.now()
	chain := chainOf(o.Network)
	if o.Scope != "" {
		o.PrevHash = st.heads[chain]
	}
	o.ID = o.hash()
	if st.sign != nil {
		// TODO(chunk 4): other nodes check sig when ops travel over P2P.
		var err error
		if o.Sig, err = st.sign([]byte(o.ID)); err != nil {
			st.seq = before
			return nil, fmt.Errorf("task: sign op: %w", err)
		}
	}
	if o.Scope != "" {
		st.heads[chain] = o.ID
	}
	return o, nil
}

// model is what apply reads and writes: the database in a write, memory in a rebuild.
type model interface {
	get(id string) (*row, error) // nil, nil when there is none
	put(r *row) error
	link(from, to, kind string, on bool) error
}

// apply changes the model as the op says. It is the one meaning of an op: a write
// applies the op it appends, and a rebuild applies the whole log in (hlc, peer_id)
// order. An op that no longer fits (a task that is gone, a move into its own subtree)
// changes nothing.
func apply(m model, o *op) error {
	if strings.HasPrefix(o.Kind, artifactKindPrefix) {
		return nil // the artifact tables have their own apply (artifact_store.go)
	}
	var b body
	if err := json.Unmarshal([]byte(o.Body), &b); err != nil {
		return fmt.Errorf("task: op %s: %w", o.ID, err)
	}
	at := hlcTime(o.HLC)
	switch o.Kind {
	case "link", "unlink":
		return m.link(o.Task, b.ToID, b.LinkKind, o.Kind == "link")
	case "comment":
		return nil
	}
	r, err := m.get(o.Task)
	if err != nil {
		return err
	}
	switch o.Kind {
	case "create":
		if r != nil {
			return nil
		}
		r = &row{ID: o.Task, Rank: b.Rank, State: b.State, CreatedAt: at, CreatedBy: o.Peer}
		if b.ParentID != nil {
			r.ParentID = *b.ParentID
		}
		b.setFields(r)
	case "set":
		if r == nil {
			return nil
		}
		b.setFields(r)
	case "move":
		if r == nil || b.ParentID == nil {
			return nil
		}
		if cyc, err := under(m, *b.ParentID, r.ID); err != nil || cyc {
			return err
		}
		r.ParentID, r.Rank = *b.ParentID, b.Rank
	case "state":
		if r == nil {
			return nil
		}
		r.State = b.State
		r.Evidence = append(r.Evidence, b.AddEvidence...)
		if b.PR != nil {
			r.PR = *b.PR
		}
	case "delete":
		if r == nil {
			return nil
		}
		r.Deleted = true
	default:
		return fmt.Errorf("task: op %s has kind %q", o.ID, o.Kind)
	}
	r.Version, r.UpdatedAt = o.HLC, at
	return m.put(r)
}

// under says whether id is top or under it; "" is under nothing.
func under(m model, id, top string) (bool, error) {
	for seen := 0; id != "" && seen < 100000; seen++ {
		if id == top {
			return true, nil
		}
		r, err := m.get(id)
		if err != nil || r == nil {
			return false, err
		}
		id = r.ParentID
	}
	return false, nil
}

// setFields copies the fields the body has.
func (b *body) setFields(r *row) {
	set := func(dst *string, v *string) {
		if v != nil {
			*dst = *v
		}
	}
	setList := func(dst *[]string, v *[]string) {
		if v != nil {
			*dst = append([]string(nil), (*v)...)
		}
	}
	set(&r.Title, b.Title)
	set(&r.Body, b.Body)
	set(&r.Size, b.Size)
	if b.Hours != nil {
		r.Hours = *b.Hours
	}
	set(&r.StartOn, b.StartOn)
	set(&r.DueOn, b.DueOn)
	setList(&r.Labels, b.Labels)
	setList(&r.Folders, b.Folders)
	set(&r.Assignee, b.Assignee)
	set(&r.RepositoryID, b.RepositoryID)
	setList(&r.Acceptance, b.Acceptance)
	setList(&r.Evidence, b.Evidence)
	set(&r.PR, b.PR)
	set(&r.Issue, b.Issue)
	set(&r.Form, b.Form)
}

// txModel is the model over a write's transaction.
type txModel struct {
	ctx context.Context
	tx  *sql.Tx
}

func (m txModel) get(id string) (*row, error) {
	r, err := scanRow(m.tx.QueryRowContext(m.ctx, `SELECT `+rowColumns+` FROM tasks t WHERE t.id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return r, err
}

func (m txModel) put(r *row) error {
	_, err := m.tx.ExecContext(m.ctx, `INSERT OR REPLACE INTO tasks VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, r.values()...)
	return err
}

func (m txModel) link(from, to, kind string, on bool) error {
	q := `DELETE FROM task_links WHERE from_id = ? AND to_id = ? AND kind = ?`
	if on {
		q = `INSERT OR IGNORE INTO task_links VALUES (?, ?, ?)`
	}
	_, err := m.tx.ExecContext(m.ctx, q, from, to, kind)
	return err
}

// memModel is the model of a rebuild.
type memModel struct {
	rows  map[string]*row
	order []string
	links map[[3]string]bool
}

func (m *memModel) get(id string) (*row, error) { return m.rows[id], nil }

func (m *memModel) put(r *row) error {
	if _, ok := m.rows[r.ID]; !ok {
		m.order = append(m.order, r.ID)
	}
	m.rows[r.ID] = r
	return nil
}

func (m *memModel) link(from, to, kind string, on bool) error {
	k := [3]string{from, to, kind}
	if on {
		m.links[k] = true
	} else {
		delete(m.links, k)
	}
	return nil
}

// rebuild works the tasks and links out again from the whole op log. The appender is
// not transactional, so the schema_info marker keyRebuild stays set until the rows are
// all in: Open finishes a rebuild a crash stopped.
func (st *Store) rebuild(ctx context.Context) error {
	m := &memModel{rows: map[string]*row{}, links: map[[3]string]bool{}}
	rows, err := st.db.QueryContext(ctx, `SELECT `+opColumns+` FROM task_ops ORDER BY hlc, peer_id, seq`)
	if err != nil {
		return err
	}
	for rows.Next() {
		o, err := scanOp(rows)
		if err != nil {
			return errors.Join(err, rows.Close())
		}
		if err := apply(m, o); err != nil {
			return errors.Join(err, rows.Close())
		}
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	for _, q := range []string{`DELETE FROM task_links`, `DELETE FROM tasks`} {
		if _, err := st.db.ExecContext(ctx, q); err != nil {
			return err
		}
	}
	tasks := make([][]any, 0, len(m.order))
	st.formed = false
	for _, id := range m.order {
		tasks = append(tasks, m.rows[id].values())
		st.formed = st.formed || m.rows[id].Form != ""
	}
	if _, err := st.db.AppendRows(ctx, "", "tasks", tasks); err != nil {
		return err
	}
	links := make([][]any, 0, len(m.links))
	for k := range m.links {
		links = append(links, []any{k[0], k[1], k[2]})
	}
	if _, err := st.db.AppendRows(ctx, "", "task_links", links); err != nil {
		return err
	}
	if err := st.rebuildArtifacts(ctx); err != nil {
		return err
	}
	return st.setInfo(ctx, st.db.DB, keyRebuild, "")
}

// write runs one write: fn reads in the transaction, checks the rules and returns the
// ops to append; each is applied as it is appended, and the changed rows are read back
// for the answer. Writes are serialised.
func (st *Store) write(ctx context.Context, fn func(w *writer) error) error {
	st.mu.Lock()
	defer st.mu.Unlock()
	seq, heads := st.seq, st.heads
	tx, err := st.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	w := &writer{st: st, ctx: ctx, tx: tx, m: txModel{ctx: ctx, tx: tx}}
	err = fn(w)
	// A refusal stays the status it is: joined with a nil rollback error it would reach
	// the client as "rpc error: ..." in its own message.
	if err == nil && (len(w.ops) > 0 || w.keep) {
		err = tx.Commit()
	} else if rb := tx.Rollback(); rb != nil {
		err = errors.Join(err, rb)
	}
	if err != nil {
		st.seq, st.heads = seq, heads
		return err
	}
	if len(w.ops) > 0 {
		st.changed.Notify()
	}
	return nil
}

// writer is one write in progress.
type writer struct {
	st  *Store
	ctx context.Context
	tx  *sql.Tx
	m   txModel
	ops []*op
	// keep commits the write although it appended no op: a role's lease renewal (role.go).
	keep bool
}

// append makes an op, appends it and applies it.
func (w *writer) append(task, kind string, b *body) (*op, error) {
	b.Actor = actorOf(w.ctx)
	o, err := w.st.newOp(task, kind, b)
	if err != nil {
		return nil, err
	}
	if err := insertOp(w.ctx, w.tx, o); err != nil {
		return nil, err
	}
	if err := apply(w.m, o); err != nil {
		return nil, err
	}
	w.ops = append(w.ops, o)
	w.st.formed = w.st.formed || b.Form != nil && *b.Form != ""
	return o, nil
}

// live is the task when it exists and is not removed.
func (w *writer) live(id string) (*row, error) {
	r, err := w.m.get(id)
	if err != nil || r == nil || r.Deleted {
		return nil, err
	}
	return r, nil
}
