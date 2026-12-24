// Package record is the table behind the gateway's request record (atlas/rfc/0049, A2): the
// rows of the keyed writes a caller sent with an Idempotency-Key. The gateway decides what a
// row means (src/protocol/records.go); a Table only keeps rows. It has no DuckDB in it, so
// the light build (no cgo, atlas/studies/0052) links it: NewMemory keeps rows for the life
// of the process. The stored table is in package duck, which `ahto serve` injects.
package record

import (
	"context"
	"crypto/rand"
	"slices"
	"sort"
	"sync"
	"time"
)

// The two states a row is stored in. Stale and expired are read from the rest of the row.
const (
	Pending = "pending"
	Done    = "done"
)

// Row is one keyed call.
type Row struct {
	Scope     string // a hash of client, person, token hash and key; never the key itself
	Method    string
	Caller    string // a keyed hash of the person, else of the client address
	Print     []byte // the hash of the rpc and the request
	State     string // Pending or Done
	Answer    []byte
	HasAnswer bool // false once the answer is gone: an empty answer is still an answer
	Epoch     string
	Created   time.Time
	Settled   time.Time // zero while pending
}

// Answer names the kept answer of one row.
type Answer struct {
	Scope string
	Size  int64
}

// Totals is the size of a table.
type Totals struct {
	Rows, AnswerBytes int64
	Oldest            time.Time // zero for an empty table
}

// Table keeps rows by scope. The gateway serialises its calls.
type Table interface {
	// Get returns the row of a scope, and whether there is one.
	Get(ctx context.Context, scope string) (Row, bool, error)
	// Insert adds a row.
	Insert(ctx context.Context, r Row) error
	// Delete removes a row.
	Delete(ctx context.Context, scope string) error
	// Settle makes a pending row done at the time, with the answer when keep is set. It
	// reports whether a pending row was there.
	Settle(ctx context.Context, scope string, answer []byte, keep bool, at time.Time) (bool, error)
	// Replayed counts one replay of a row.
	Replayed(ctx context.Context, scope string, at time.Time) error
	// DropPending removes a pending row written by the epoch, and reports whether it did.
	DropPending(ctx context.Context, scope, epoch string) (bool, error)
	// Reclaim gives a pending row of another epoch to this epoch, and reports whether it
	// did. It is one conditional write: of two callers that reclaim the same row at once,
	// exactly one gets true, and a row this epoch already holds is never reclaimed again.
	Reclaim(ctx context.Context, scope, epoch string, at time.Time) (bool, error)
	// ClearAnswer drops the answer of a row and keeps the row.
	ClearAnswer(ctx context.Context, scope string) error
	// ClearMethods drops every kept answer of these rpcs, from the disk too, and keeps the
	// rows. Call it before any other use of the table.
	ClearMethods(ctx context.Context, methods []string) error
	// OldestAnswers lists up to n kept answers, the oldest settled first.
	OldestAnswers(ctx context.Context, n int) ([]Answer, error)
	// Prune clears the answers settled before answers and deletes the rows settled (or, if
	// pending, created) before keys, except a pending row of the epoch. A zero time skips.
	Prune(ctx context.Context, answers, keys time.Time, epoch string) error
	// Callers counts the rows of each caller.
	Callers(ctx context.Context) (map[string]int64, error)
	// Totals reports the rows, the bytes of kept answers and the oldest row.
	Totals(ctx context.Context) (Totals, error)
	// Secret returns the key of the token hash: made once, and kept with the rows.
	Secret(ctx context.Context) ([]byte, error)
	// Close releases the table.
	Close() error
}

// Stored marks a Table whose rows survive a restart of the process (package duck). The
// gateway tells its clients so (GetInfo.keeps_request_record); a table with no Stored method,
// such as Memory, is told as not kept.
type Stored interface{ Stored() }

// Memory is a Table in memory: the same rows with no file, gone at the end of the process.
// The light build uses it, and a gateway that is not `ahto serve` does.
type Memory struct {
	mu     sync.Mutex
	rows   map[string]*Row
	secret []byte
}

// NewMemory returns an empty Memory table.
func NewMemory() *Memory { return &Memory{rows: map[string]*Row{}} }

func (m *Memory) Get(_ context.Context, scope string) (Row, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.rows[scope]
	if !ok {
		return Row{}, false, nil
	}
	out := *r
	out.Answer = append([]byte(nil), r.Answer...)
	return out, true, nil
}

func (m *Memory) Insert(_ context.Context, r Row) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	r.Answer = append([]byte(nil), r.Answer...)
	m.rows[r.Scope] = &r
	return nil
}

func (m *Memory) Delete(_ context.Context, scope string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.rows, scope)
	return nil
}

func (m *Memory) Settle(_ context.Context, scope string, answer []byte, keep bool, at time.Time) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.rows[scope]
	if !ok || r.State != Pending {
		return false, nil
	}
	r.State, r.Settled, r.HasAnswer = Done, at, keep
	r.Answer = nil
	if keep {
		r.Answer = append([]byte{}, answer...)
	}
	return true, nil
}

func (m *Memory) Replayed(context.Context, string, time.Time) error { return nil }

func (m *Memory) DropPending(_ context.Context, scope, epoch string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if r, ok := m.rows[scope]; ok && r.State == Pending && r.Epoch == epoch {
		delete(m.rows, scope)
		return true, nil
	}
	return false, nil
}

func (m *Memory) Reclaim(_ context.Context, scope, epoch string, at time.Time) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if r, ok := m.rows[scope]; ok && r.State == Pending && r.Epoch != epoch {
		r.Epoch, r.Created = epoch, at
		return true, nil
	}
	return false, nil
}

func (m *Memory) ClearAnswer(_ context.Context, scope string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if r, ok := m.rows[scope]; ok {
		r.Answer, r.HasAnswer = nil, false
	}
	return nil
}

func (m *Memory) ClearMethods(_ context.Context, methods []string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, r := range m.rows {
		if slices.Contains(methods, r.Method) {
			r.Answer, r.HasAnswer = nil, false
		}
	}
	return nil
}

func (m *Memory) OldestAnswers(_ context.Context, n int) ([]Answer, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var kept []*Row
	for _, r := range m.rows {
		if r.HasAnswer {
			kept = append(kept, r)
		}
	}
	sortBySettled(kept)
	if len(kept) > n {
		kept = kept[:n]
	}
	out := make([]Answer, len(kept))
	for i, r := range kept {
		out[i] = Answer{Scope: r.Scope, Size: int64(len(r.Answer))}
	}
	return out, nil
}

func (m *Memory) Prune(_ context.Context, answers, keys time.Time, epoch string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for s, r := range m.rows {
		if !answers.IsZero() && r.HasAnswer && r.Settled.Before(answers) {
			r.Answer, r.HasAnswer = nil, false
		}
		at := r.Created
		if !r.Settled.IsZero() {
			at = r.Settled
		}
		if !keys.IsZero() && at.Before(keys) && (r.State != Pending || r.Epoch != epoch) {
			delete(m.rows, s)
		}
	}
	return nil
}

func (m *Memory) Callers(context.Context) (map[string]int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := map[string]int64{}
	for _, r := range m.rows {
		out[r.Caller]++
	}
	return out, nil
}

func (m *Memory) Totals(context.Context) (Totals, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t := Totals{Rows: int64(len(m.rows))}
	for _, r := range m.rows {
		t.AnswerBytes += int64(len(r.Answer))
		if t.Oldest.IsZero() || r.Created.Before(t.Oldest) {
			t.Oldest = r.Created
		}
	}
	return t, nil
}

func (m *Memory) Secret(context.Context) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.secret == nil {
		m.secret = NewSecret()
	}
	return m.secret, nil
}

func (m *Memory) Close() error { return nil }

func sortBySettled(rs []*Row) {
	sort.Slice(rs, func(i, j int) bool { return rs[i].Settled.Before(rs[j].Settled) })
}

// NewSecret returns 32 random bytes: the key of the token hash.
func NewSecret() []byte {
	k := make([]byte, 32)
	if _, err := rand.Read(k); err != nil {
		panic("record: no randomness: " + err.Error())
	}
	return k
}
