package p2p

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"errors"
	"io/fs"
	"maps"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/rs/zerolog/log"

	"github.com/inorbithr/ahto/src/internal/atomicfile"
)

// The ErrorInfo reasons of RevokeInvite and AdmitMember (RFC 0051 section 7), domain
// protocol.ErrorDomain.
const (
	// ReasonInviteRevoked: an admit under an invite id the admin revoked (FAILED_PRECONDITION).
	ReasonInviteRevoked = "invite_revoked"
	// ReasonInviteUnknown: a revoke of an id that is not a well-formed invite id (INVALID_ARGUMENT).
	ReasonInviteUnknown = "invite_unknown"
	// ReasonRevokedFull: the network already holds MaxRevoked live ids (RESOURCE_EXHAUSTED).
	ReasonRevokedFull = "revoked_invites_full"
)

// MaxRevoked is the most revoked invite ids a network keeps; a further revoke is refused.
const MaxRevoked = 4096

// RevokedTTL is how long a revoked id is kept when the caller gives no expiry: the longest
// any invite lives (invite.MaxTTL).
const RevokedTTL = 7 * 24 * time.Hour

// inviteIDLen is the length of an invite id: crypto/rand.Text, 26 base32 characters.
const inviteIDLen = 26

// NewInviteID is a new random invite id. ValidInviteID accepts exactly what it makes.
func NewInviteID() string { return rand.Text() }

// ValidInviteID reports whether id is shaped like an id NewInviteID makes.
func ValidInviteID(id string) bool {
	if len(id) != inviteIDLen {
		return false
	}
	for i := 0; i < len(id); i++ {
		if c := id[i]; (c < 'A' || c > 'Z') && (c < '2' || c > '7') {
			return false
		}
	}
	return true
}

// RevokedPath is the network's file of revoked invite ids, <id>.revoked in Dir, beside the log.
func (s Settings) RevokedPath(n Network) string { return s.file(n.ID + ".revoked") }

// Revoked is the revoked invite ids of each network: in memory, and in a small file of ids
// and their expiry per network, written before a revoke answers so a crash cannot forget
// one. A lookup is one atomic load and two map reads, no lock and no allocation: the state
// is replaced whole by a revoke, which is rare.
type Revoked struct {
	path func(network string) string

	mu  sync.Mutex                                  // loads and revokes
	cur atomic.Pointer[map[string]map[string]int64] // network -> id -> expiry, unix seconds
}

// NewRevoked is a Revoked whose files are at path(network).
func NewRevoked(path func(network string) string) *Revoked { return &Revoked{path: path} }

// Has reports whether id is revoked on network at now(). It reads the file the first time it
// sees a network; an error there is returned, so the caller fails closed.
func (r *Revoked) Has(network, id string, now func() time.Time) (bool, error) {
	ids, ok := r.set(network)
	if !ok {
		var err error
		if ids, err = r.load(network); err != nil {
			return false, err
		}
	}
	exp, found := ids[id]
	return found && now().Unix() < exp, nil // the clock is read only for a listed id
}

func (r *Revoked) set(network string) (map[string]int64, bool) {
	if m := r.cur.Load(); m != nil {
		ids, ok := (*m)[network]
		return ids, ok
	}
	return nil, false
}

// load reads network's file into the state, once.
func (r *Revoked) load(network string) (map[string]int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if ids, ok := r.set(network); ok {
		return ids, nil
	}
	ids, err := readRevoked(r.path(network))
	if err != nil {
		return nil, err
	}
	r.store(network, ids)
	return ids, nil
}

// store replaces network's set; the caller holds mu.
func (r *Revoked) store(network string, ids map[string]int64) {
	next := map[string]map[string]int64{}
	if m := r.cur.Load(); m != nil {
		maps.Copy(next, *m)
	}
	next[network] = ids
	r.cur.Store(&next)
}

// Forget drops network's ids from memory, for a network this node left; its file is deleted
// by LeaveNetwork.
func (r *Revoked) Forget(network string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if m := r.cur.Load(); m != nil {
		next := maps.Clone(*m)
		delete(next, network)
		r.cur.Store(&next)
	}
}

// ErrRevokedFull is a revoke refused because the network holds MaxRevoked live ids.
var ErrRevokedFull = errors.New("p2p: the network holds the most revoked invite ids")

// Add revokes id on network until exp (RevokedTTL from now at most; unset is that), writes
// the file, and only then makes it count in memory. Entries past their expiry are dropped.
// Revoking an id again keeps the later expiry. It returns when the id is forgotten.
func (r *Revoked) Add(network, id string, exp, now time.Time) (time.Time, error) {
	limit := now.Add(RevokedTTL)
	if exp.IsZero() || exp.After(limit) {
		exp = limit
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	cur, ok := r.set(network)
	if !ok {
		var err error
		if cur, err = readRevoked(r.path(network)); err != nil {
			return time.Time{}, err
		}
	}
	next := make(map[string]int64, len(cur)+1)
	for k, e := range cur {
		if now.Unix() < e {
			next[k] = e
		}
	}
	if _, known := next[id]; !known && len(next) >= MaxRevoked {
		return time.Time{}, ErrRevokedFull
	}
	next[id] = max(next[id], exp.Unix())
	if err := writeRevoked(r.path(network), next); err != nil {
		return time.Time{}, err
	}
	r.store(network, next)
	return time.Unix(next[id], 0).UTC(), nil
}

// readRevoked reads a file of "<id> <expiry unix seconds>" lines; a missing file is empty and
// a line that does not read is skipped and counted in one warning, so a damaged file shows.
func readRevoked(path string) (map[string]int64, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return map[string]int64{}, nil
		}
		return nil, err
	}
	ids := map[string]int64{}
	skipped := 0
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		if strings.TrimSpace(sc.Text()) == "" {
			continue
		}
		id, e, ok := strings.Cut(sc.Text(), " ")
		if n, err := strconv.ParseInt(e, 10, 64); ok && err == nil && ValidInviteID(id) {
			ids[id] = n
		} else {
			skipped++
		}
	}
	if skipped > 0 {
		log.Warn().Str("path", path).Int("skipped", skipped).Msg("p2p: the revoked file has lines that do not read; those invite ids are not revoked")
	}
	return ids, nil
}

func writeRevoked(path string, ids map[string]int64) error {
	var b bytes.Buffer
	for id, e := range ids {
		b.WriteString(id + " " + strconv.FormatInt(e, 10) + "\n")
	}
	return atomicfile.Write(path, b.Bytes())
}
