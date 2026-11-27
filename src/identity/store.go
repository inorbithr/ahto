package identity

import (
	"cmp"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/0x19/ahto/src/adapters"
)

const (
	// sessionFile holds the node's sessions, in its identity folder.
	sessionFile = "sessions.json"
	// personalIdle is the personal profile's idle limit where the log sets none.
	personalIdle = 30 * 24 * time.Hour
	// touchEvery is how often a session's last use is moved and written: at most once a
	// day, so a busy session costs no write per call.
	touchEvery = 24 * time.Hour
)

// session is one signed-in browser or client. The node keeps only the SHA-256 of its
// secret, beside the credential it was signed in with.
type session struct {
	id      [32]byte
	person  string
	cred    []byte // the tagged credential key
	client  string
	created int64
	used    atomic.Int64 // unix seconds, moved at most once a day
}

// sessionJSON is a session as the file holds it.
type sessionJSON struct {
	ID         string `json:"id"`
	Person     string `json:"person"`
	Credential string `json:"credential"`
	Client     string `json:"client,omitempty"`
	Created    int64  `json:"created"`
	Used       int64  `json:"used"`
}

// store is a node's sessions: read without a lock or an allocation, written whole to
// one file through an atomic rename on every change, so a restart keeps them.
type store struct {
	root *os.Root
	mu   sync.Mutex // serializes writers
	all  atomic.Pointer[map[[32]byte]*session]
}

// openStore reads the sessions in root, leaving out those idle past idle.
func openStore(root *os.Root, now time.Time, idle time.Duration) (*store, error) {
	st := &store{root: root}
	all := map[[32]byte]*session{}
	b, err := root.ReadFile(sessionFile)
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return nil, err
	default:
		var recs []sessionJSON
		if err := json.Unmarshal(b, &recs); err != nil {
			return nil, err
		}
		for _, r := range recs {
			s := &session{person: r.Person, client: r.Client, created: r.Created}
			s.used.Store(r.Used)
			id, err1 := hex.DecodeString(r.ID)
			cred, err2 := hex.DecodeString(r.Credential)
			if err := errors.Join(err1, err2); err != nil || len(id) != len(s.id) {
				return nil, errors.New("identity: a malformed session in " + sessionFile)
			}
			s.id, s.cred = [32]byte(id), cred
			if !idleAt(s, now, idle) {
				all[s.id] = s
			}
		}
	}
	st.all.Store(&all)
	return st, nil
}

// idleAt reports whether s has been idle past idle at now.
func idleAt(s *session, now time.Time, idle time.Duration) bool {
	return now.Unix()-s.used.Load() >= int64(idle/time.Second)
}

// get is the live session id names, nil for none. It ends a session idle past idle and
// moves the last use of one unused for a day: the only writes, both rare.
func (st *store) get(id [32]byte, now time.Time, idle time.Duration) *session {
	s := (*st.all.Load())[id]
	switch {
	case s == nil:
		return nil
	case idleAt(s, now, idle):
		_, _ = st.end(id)
		return nil
	case now.Unix()-s.used.Load() >= int64(touchEvery/time.Second):
		st.mu.Lock()
		if now.Unix()-s.used.Load() >= int64(touchEvery/time.Second) {
			s.used.Store(now.Unix())
			_ = st.saveLocked(*st.all.Load())
		}
		st.mu.Unlock()
	}
	return s
}

// add keeps s.
func (st *store) add(s *session) error {
	st.mu.Lock()
	defer st.mu.Unlock()
	all := *st.all.Load()
	next := make(map[[32]byte]*session, len(all)+1)
	for k, v := range all {
		next[k] = v
	}
	next[s.id] = s
	return st.swapLocked(next)
}

// end removes the session id names and reports whether there was one.
func (st *store) end(id [32]byte) (bool, error) {
	st.mu.Lock()
	defer st.mu.Unlock()
	all := *st.all.Load()
	if all[id] == nil {
		return false, nil
	}
	next := make(map[[32]byte]*session, len(all))
	for k, v := range all {
		if k != id {
			next[k] = v
		}
	}
	return true, st.swapLocked(next)
}

// of is the sessions of person, newest first; every session for "".
func (st *store) of(person string) []*session {
	var out []*session
	for _, s := range *st.all.Load() {
		if person == "" || s.person == person {
			out = append(out, s)
		}
	}
	slices.SortFunc(out, func(a, b *session) int {
		if c := cmp.Compare(b.created, a.created); c != 0 {
			return c
		}
		return slices.Compare(a.id[:], b.id[:])
	})
	return out
}

// swapLocked writes next and then publishes it, so what readers see is on disk.
func (st *store) swapLocked(next map[[32]byte]*session) error {
	if err := st.saveLocked(next); err != nil {
		return err
	}
	st.all.Store(&next)
	return nil
}

func (st *store) saveLocked(all map[[32]byte]*session) error {
	recs := make([]sessionJSON, 0, len(all))
	for _, s := range all {
		recs = append(recs, sessionJSON{
			ID: hex.EncodeToString(s.id[:]), Person: s.person, Credential: hex.EncodeToString(s.cred),
			Client: s.client, Created: s.created, Used: s.used.Load(),
		})
	}
	slices.SortFunc(recs, func(a, b sessionJSON) int { return strings.Compare(a.ID, b.ID) })
	b, err := json.Marshal(recs)
	if err != nil {
		return err
	}
	return adapters.WriteAtomic(st.root, sessionFile, b)
}
