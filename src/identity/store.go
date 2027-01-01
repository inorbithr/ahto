package identity

import (
	"cmp"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/rs/zerolog/log"

	"github.com/inorbithr/ahto/src/internal/atomicfile"
)

const (
	// sessionFile holds the node's sessions, in its identity folder.
	sessionFile = "sessions.json"
	// personalIdle is the personal profile's idle limit where the log sets none.
	personalIdle = 30 * 24 * time.Hour
	// enterpriseIdle and enterpriseLife are the enterprise profile's limits (NIST AAL2):
	// an hour idle asks for a reauth, a day from sign-in ends the session.
	enterpriseIdle = time.Hour
	enterpriseLife = 24 * time.Hour
	// touchEvery is how often a session's last use is moved and written: at most once a
	// day, or a twelfth of a shorter idle limit, so a busy session costs no write per call.
	touchEvery = 24 * time.Hour
	// freshProof is how recent a sign-in or reauth must be to bind a lasting credential,
	// so a stolen session does not become a permanent key (NIST SP 800-63B, binding an
	// additional authenticator).
	freshProof = 5 * time.Minute
)

// endReason is why a session ended, as the gateway's log says it.
type endReason string

const (
	endRevoked       endReason = "revoked"            // RevokeSession
	endSignedOut     endReason = "signed_out"         // SignOut
	endKeyRemoved    endReason = "credential_removed" // the membership log no longer holds its credential
	endPersonRemoved endReason = "person_removed"
	endSuspended     endReason = "person_suspended"
	endRekey         endReason = "rekey"         // opened before the log replaced its CA
	endIdle          endReason = "idle"          // the personal profile's limit
	endLife          endReason = "life"          // the enterprise profile's limit
	endUndelivered   endReason = "not_delivered" // its secret never reached the client
	endOnePart       endReason = "one_part"      // a browser's from before its secret had two parts
)

// limitReason is why a session over its limits ended, by the rule of over.
func limitReason(life time.Duration) endReason {
	if life > 0 {
		return endLife
	}
	return endIdle
}

// session is one signed-in browser or client. The node keeps only the SHA-256 of its
// secret, beside the credential it was signed in with.
type session struct {
	id      [32]byte
	person  string
	cred    []byte // the tagged credential key
	client  string
	created int64
	parts   int          // how many parts its secret has: 2 for a page, 1 for a program
	used    atomic.Int64 // unix seconds, moved at most every touchEvery
	proved  atomic.Int64 // unix seconds of the last sign-in or reauth; kept in memory only
}

// sessionJSON is a session as the file holds it.
type sessionJSON struct {
	ID         string `json:"id"`
	Person     string `json:"person"`
	Credential string `json:"credential"`
	Client     string `json:"client,omitempty"`
	Created    int64  `json:"created"`
	Used       int64  `json:"used"`
	// Parts is 2 for a page's session, whose secret is in two parts, and 1 for a program's. A
	// record without it is from before pages had two.
	Parts int `json:"parts,omitempty"`
}

// store is a node's sessions: read without a lock or an allocation, written whole to
// one file through an atomic rename on every change, so a restart keeps them.
type store struct {
	root *os.Root
	mu   sync.Mutex // serializes writers
	all  atomic.Pointer[map[[32]byte]*session]
}

// openStore reads the sessions in root and ends those over the limits idle and life.
func openStore(root *os.Root, now time.Time, idle, life time.Duration) (*store, error) {
	st := &store{root: root}
	all := map[[32]byte]*session{}
	var gone, onePart []*session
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
			s := &session{person: r.Person, client: r.Client, created: r.Created, parts: max(r.Parts, 1)}
			s.used.Store(r.Used)
			id, err1 := hex.DecodeString(r.ID)
			cred, err2 := hex.DecodeString(r.Credential)
			if err := errors.Join(err1, err2); err != nil || len(id) != len(s.id) {
				return nil, errors.New("identity: a malformed session in " + sessionFile)
			}
			s.id, s.cred = [32]byte(id), cred
			switch {
			case r.Parts == 0 && strings.HasPrefix(r.Client, "Mozilla/"): // a browser's, in one part: sign in again
				onePart = append(onePart, s)
			case over(s, now, idle, life):
				gone = append(gone, s)
			default:
				all[s.id] = s
			}
		}
	}
	st.all.Store(&all)
	// Out of the file too, or each start would log them again. A failed write does not stop
	// the node: they are left out all the same, and the next start tries again.
	if len(gone)+len(onePart) > 0 && st.saveLocked(all) == nil {
		logEnds(gone, limitReason(life))
		logEnds(onePart, endOnePart)
	}
	return st, nil
}

// idleAt reports whether s has been idle past idle at now.
func idleAt(s *session, now time.Time, idle time.Duration) bool {
	return now.Unix()-s.used.Load() >= int64(idle/time.Second)
}

// over reports whether s has ended at now. A profile with a life (enterprise) ends a
// session that long after sign-in, and only stales it when idle; one without (personal)
// ends it idle.
func over(s *session, now time.Time, idle, life time.Duration) bool {
	if life > 0 {
		return now.Unix()-s.created >= int64(life/time.Second)
	}
	return idleAt(s, now, idle)
}

// get is the session id names, nil for none, and whether it is stale: idle past idle
// under a profile with a life, kept for a reauth by its own key. It ends a session over
// its limits and moves the last use of a live one: the only writes, both rare.
func (st *store) get(id [32]byte, now time.Time, idle, life time.Duration) (*session, bool) {
	s := (*st.all.Load())[id]
	switch {
	case s == nil:
		return nil, false
	case over(s, now, idle, life):
		_, _ = st.end(id, limitReason(life))
		return nil, false
	case idleAt(s, now, idle):
		return s, true
	}
	st.touch(s, now, min(touchEvery, idle/12))
	return s, false
}

// touch moves the last use of s to now and writes it, when it is at least every old.
func (st *store) touch(s *session, now time.Time, every time.Duration) {
	if now.Unix()-s.used.Load() < int64(every/time.Second) {
		return
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	if now.Unix()-s.used.Load() >= int64(every/time.Second) {
		s.used.Store(now.Unix())
		_ = st.saveLocked(*st.all.Load())
	}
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

// end ends the session id names for why and reports whether there was one.
func (st *store) end(id [32]byte, why endReason) (bool, error) {
	n, err := st.endWhere(why, func(s *session) bool { return s.id == id })
	return n > 0, err
}

// endWhere ends every session match takes for why, in one write, and reports how many it
// took. A removal ends all of a person's sessions with one file write, not one per session.
// Each session that ended gets one log line, once the file no longer holds it.
func (st *store) endWhere(why endReason, match func(*session) bool) (int, error) {
	gone, err := st.remove(match)
	if err == nil {
		logEnds(gone, why)
	}
	return len(gone), err
}

// remove takes the sessions match takes out of the file and the store. It is the one way
// a session leaves a running store.
func (st *store) remove(match func(*session) bool) ([]*session, error) {
	st.mu.Lock()
	defer st.mu.Unlock()
	all := *st.all.Load()
	var gone []*session
	for _, s := range all {
		if match(s) {
			gone = append(gone, s)
		}
	}
	if len(gone) == 0 {
		return nil, nil
	}
	next := maps.Clone(all)
	for _, s := range gone {
		delete(next, s.id)
	}
	return gone, st.swapLocked(next)
}

// logEnds writes one info line per ended session: why it ended, its id (the SHA-256 of its
// secret, never the secret) and the public key it was signed in with.
func logEnds(gone []*session, why endReason) {
	for _, s := range gone {
		log.Info().Str("reason", string(why)).Hex("session", s.id[:]).Hex("credential", s.cred).Msg("identity: session ended")
	}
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
			Client: s.client, Created: s.created, Used: s.used.Load(), Parts: s.parts,
		})
	}
	slices.SortFunc(recs, func(a, b sessionJSON) int { return strings.Compare(a.ID, b.ID) })
	b, err := json.Marshal(recs)
	if err != nil {
		return err
	}
	return atomicfile.WriteIn(st.root, sessionFile, b)
}
