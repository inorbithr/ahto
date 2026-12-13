package p2p

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/inorbithr/ahto/src/filelock"
	"github.com/inorbithr/ahto/src/internal/atomicfile"
	"github.com/inorbithr/ahto/src/internal/digest"
	"github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/peer"
)

// Actions of a membership entry.
const (
	ActGenesis    = "genesis"    // entry 0: the network and its CA key
	ActAdmit      = "admit"      // a peer joins, or its name, roles or expiry change
	ActRevoke     = "revoke"     // a peer is out
	ActDelegate   = "delegate"   // the CA lets another key sign entries
	ActUndelegate = "undelegate" // the CA takes that back
)

// Roles a member can hold.
const (
	RoleMember    = "member"
	RoleBootstrap = "bootstrap"
	RoleRelay     = "relay"
	RoleClient    = "client"
)

// Roles are the roles an admit entry may give.
var Roles = []string{RoleMember, RoleBootstrap, RoleRelay, RoleClient}

var (
	// ErrFork is a validly signed entry that differs from the one this node holds at the
	// same index. The node keeps its own chain; a fork means the CA key signed two
	// histories and is an incident.
	ErrFork = errors.New("p2p: fork in the membership log")
	// ErrGap is an entry past the next index.
	ErrGap = errors.New("p2p: the membership entries skip an index")
	// ErrInviteSpent is an admit that names an invite another peer was admitted under.
	ErrInviteSpent = errors.New("p2p: the invite is spent")
	// ErrBadEntry is an entry that does not check: signature, signer, chain or content.
	ErrBadEntry = errors.New("p2p: bad membership entry")
	// ErrDiverged is an entry that differs from ours and chains on entries we do not hold:
	// it is on another branch, and only the entry where the branches part says whether it is
	// a fork or junk. It is not an accusation. The sync walks back to that entry.
	ErrDiverged = errors.New("p2p: the membership log parted from ours earlier")
)

// signContext starts the bytes an entry signature covers, so the signature means nothing
// anywhere else.
const signContext = "ahto/members/v1\n"

// Entry is one block of a network's membership log (atlas/rfc/0008).
type Entry struct {
	Index   uint64    `json:"index"`
	Prev    string    `json:"prev"` // hex sha256 of the entry before, "" for genesis
	Network string    `json:"network"`
	Time    time.Time `json:"time"`
	Action  string    `json:"action"`
	Peer    string    `json:"peer,omitempty"`
	Name    string    `json:"name,omitempty"`
	Roles   []string  `json:"roles,omitempty"`
	Expires time.Time `json:"expires,omitzero"`
	// Invite is the id of the invite this admit spends (cli/p2p_invite.go). The log
	// refuses a second peer under the same id, so an invite admits one node.
	Invite string `json:"invite,omitempty"`
	Key    string `json:"key,omitempty"` // genesis: the CA; delegate, undelegate: the admin key
	Signer string `json:"signer"`        // ed25519:<base64>
	Sig    []byte `json:"sig,omitempty"` // over signContext + the entry without Sig
}

func (e Entry) signed() []byte {
	e.Sig = nil
	b, _ := json.Marshal(e) // a struct of plain fields always marshals
	return append([]byte(signContext), b...)
}

func (e Entry) hash() string {
	b, _ := json.Marshal(e)
	return digest.Hex(digest.Full, b)
}

func (e Entry) verify() error {
	pub, err := ParseCA(e.Signer)
	if err != nil {
		return fmt.Errorf("signer: %w", err)
	}
	if !ed25519.Verify(pub, e.signed(), e.Sig) {
		return errors.New("the signature does not match")
	}
	return nil
}

// Member is what the log says about one peer.
type Member struct {
	ID      peer.ID
	Name    string
	Roles   []string
	Expires time.Time // zero: never
	Revoked bool
	Since   uint64 // the index of its latest admit or revoke
}

// Live reports whether the member may connect at now: admitted, not revoked, not
// expired.
func (m Member) Live(now time.Time) bool {
	return !m.Revoked && (m.Expires.IsZero() || now.Before(m.Expires))
}

// Has reports whether the member holds role.
func (m Member) Has(role string) bool { return slices.Contains(m.Roles, role) }

// Log is a network's membership log: append-only, hash-chained and signed by the CA or a
// key it delegated. It is safe for concurrent use.
type Log struct {
	mu      sync.RWMutex
	network string
	ca      string // ed25519:<base64>; from the config, else from the genesis
	pin     string // the genesis hash the node saved at join; "": any genesis of ca
	entries []Entry
	hashes  []string
	admins  map[string]flips // per key, the indices at which it became an admin or stopped
	members map[peer.ID]*Member
	spent   map[string]peer.ID // invite id -> the peer it admitted
}

// NewLog is an empty log of network. ca is the CA public key the genesis must carry; nil
// takes the key of whatever genesis comes first, which only the admin tools do.
func NewLog(network string, ca ed25519.PublicKey) *Log {
	l := &Log{network: network, admins: map[string]flips{}, members: map[peer.ID]*Member{}, spent: map[string]peer.ID{}}
	if ca != nil {
		l.ca = FormatCA(ca)
	}
	return l
}

// Pin makes the log refuse a genesis that does not hash to fingerprint (a log's
// Fingerprint), the one the join saved. Empty takes any genesis the CA signed. Call it
// before the first Merge.
func (l *Log) Pin(fingerprint string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.pin = fingerprint
}

// PublicCA is the "ed25519:<base64>" public key of a private key.
func PublicCA(key crypto.PrivKey) (string, error) {
	k, err := Ed25519(key)
	if err != nil {
		return "", errors.New("p2p: the CA key is not ed25519")
	}
	return FormatCA(k.Public().(ed25519.PublicKey)), nil
}

// Network is the log's network id.
func (l *Log) Network() string { return l.network }

// CA is the CA public key: the one the log was opened with, else its genesis key.
func (l *Log) CA() string {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.ca
}

// Len is the number of entries.
func (l *Log) Len() uint64 {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return uint64(len(l.entries))
}

// Head is the number of entries and the hash of the last one.
func (l *Log) Head() (uint64, string) {
	l.mu.RLock()
	defer l.mu.RUnlock()
	if len(l.hashes) == 0 {
		return 0, ""
	}
	return uint64(len(l.entries)), l.hashes[len(l.hashes)-1]
}

// headAt is the hash of the last of the first n entries; "" when there are not n.
func (l *Log) headAt(n uint64) string {
	l.mu.RLock()
	defer l.mu.RUnlock()
	if n == 0 || n > uint64(len(l.hashes)) {
		return ""
	}
	return l.hashes[n-1]
}

// Fingerprint is the hash of the genesis entry: the network's identity, the same on
// every node that holds the same log.
func (l *Log) Fingerprint() string {
	l.mu.RLock()
	defer l.mu.RUnlock()
	if len(l.hashes) == 0 {
		return ""
	}
	return l.hashes[0]
}

func (l *Log) fingerprint() string {
	if l == nil {
		return ""
	}
	return l.Fingerprint()
}

// live counts the members that may connect at now; 0 for a nil log.
func (l *Log) live(now time.Time) int {
	if l == nil {
		return 0
	}
	l.mu.RLock()
	defer l.mu.RUnlock()
	n := 0
	for _, m := range l.members {
		if m.Live(now) {
			n++
		}
	}
	return n
}

// liveMember says whether id is a member the log admitted and neither revoked nor expired.
func (l *Log) liveMember(id peer.ID, now time.Time) bool {
	if l == nil {
		return false
	}
	m, ok := l.Member(id)
	return ok && m.Live(now)
}

func (l *Log) length() uint64 {
	if l == nil {
		return 0
	}
	return l.Len()
}

// Since returns a copy of the entries from index i on.
func (l *Log) Since(i uint64) []Entry {
	l.mu.RLock()
	defer l.mu.RUnlock()
	if i >= uint64(len(l.entries)) {
		return nil
	}
	return slices.Clone(l.entries[i:])
}

// Member is what the log says about id.
func (l *Log) Member(id peer.ID) (Member, bool) {
	l.mu.RLock()
	defer l.mu.RUnlock()
	m, ok := l.members[id]
	if !ok {
		return Member{}, false
	}
	c := *m
	c.Roles = slices.Clone(m.Roles)
	return c, true
}

// MemberAt is what the log held about id at time at: the entries stamped at or before at,
// applied in index order by the same apply the live view uses, and no later one. Live(at)
// on the answer says whether it could connect then. A later revoke, expiry change or
// rename does not show; a log that never named id gives false.
func (l *Log) MemberAt(id peer.ID, at time.Time) (Member, bool) {
	l.mu.RLock()
	defer l.mu.RUnlock()
	past := &Log{admins: map[string]flips{}, members: map[peer.ID]*Member{}, spent: map[string]peer.ID{}}
	for _, e := range l.entries {
		if e.Time.After(at) {
			continue
		}
		past.apply(e)
	}
	m, ok := past.members[id]
	if !ok {
		return Member{}, false
	}
	m.Roles = slices.Clone(m.Roles)
	return *m, true
}

// Members are every peer the log names, revoked ones too, by name then id.
func (l *Log) Members() []Member {
	l.mu.RLock()
	defer l.mu.RUnlock()
	out := make([]Member, 0, len(l.members))
	for _, m := range l.members {
		c := *m
		c.Roles = slices.Clone(m.Roles)
		out = append(out, c)
	}
	slices.SortFunc(out, func(a, b Member) int {
		if c := strings.Compare(a.Name, b.Name); c != 0 {
			return c
		}
		return strings.Compare(a.ID.String(), b.ID.String())
	})
	return out
}

// Append adds e when it is the next entry and checks. It returns false with no error for
// an entry the log already holds, ErrFork for a different signed entry at an index it
// holds, ErrGap for an entry past the next index, and ErrBadEntry for one that fails a
// check.
func (l *Log) Append(e Entry) (bool, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.append(e)
}

func (l *Log) append(e Entry) (bool, error) {
	n := uint64(len(l.entries))
	switch {
	case e.Index < n:
		if e.hash() == l.hashes[e.Index] {
			return false, nil
		}
		prev := ""
		if e.Index > 0 {
			prev = l.hashes[e.Index-1]
		}
		switch classify(e.verify() == nil, sameBranch(e.Index, e.Prev, prev), l.admins[e.Signer].at(e.Index)) {
		case classDiverged:
			return false, fmt.Errorf("%w: entry %d", ErrDiverged, e.Index)
		case classBad:
			return false, fmt.Errorf("%w: entry %d differs from ours and is not signed by an admin", ErrBadEntry, e.Index)
		}
		return false, fmt.Errorf("%w: entry %d (ours %s, theirs %s)", ErrFork, e.Index, short(l.hashes[e.Index]), short(e.hash()))
	case e.Index > n:
		return false, fmt.Errorf("%w: got %d, want %d", ErrGap, e.Index, n)
	}
	if err := l.check(e); err != nil {
		return false, fmt.Errorf("%w %d: %w", ErrBadEntry, e.Index, err)
	}
	l.entries = append(l.entries, e)
	l.hashes = append(l.hashes, e.hash())
	l.apply(e)
	return true, nil
}

func short(h string) string { return h[:min(12, len(h))] }

// forkClass is what an entry that differs from the one held at its index is.
type forkClass int

const (
	classBad      forkClass = iota // junk: a bad signature, or not an admin on our branch
	classFork                      // an admin of our branch signed another entry there
	classDiverged                  // on another branch: only its parting point can tell
)

// classify splits an entry that differs from the one held at its index, in both log
// versions. It needs a valid signature. On our branch (sameBranch: it chains on the entry
// we hold before it) our own timeline decides: a signer who was an admin there signed a
// second history, a fork, and anyone else is junk. On another branch our timeline says
// nothing about the signer, so it is only diverged, and the sync walks back until the
// first entry of the other branch chains on ours.
func classify(sigOK, sameBranch, admin bool) forkClass {
	switch {
	case !sigOK:
		return classBad
	case !sameBranch:
		return classDiverged
	case admin:
		return classFork
	}
	return classBad
}

// sameBranch reports whether an entry at index with previous hash prev chains on held,
// the hash of the entry we hold before that index. The genesis has none.
func sameBranch(index uint64, prev, held string) bool { return index == 0 || prev == held }

// flips are the indices at which a key became an admin or stopped being one, in both log
// versions: it is an admin from the entry after an odd flip on.
type flips []uint64

// now reports whether the key is an admin after every flip.
func (f flips) now() bool { return len(f)%2 == 1 }

// at reports whether the key was an admin when entry i was made: an odd count of flips
// before i.
func (f flips) at(i uint64) bool {
	n := 0
	for _, x := range f {
		if x < i {
			n++
		}
	}
	return n%2 == 1
}

// set makes the key an admin, or no longer one, from the entry after i on. It records a
// flip only on a change.
func (f flips) set(i uint64, on bool) flips {
	if f.now() != on {
		return append(f, i)
	}
	return f
}

// check says why e cannot be the next entry. The caller holds the lock.
func (l *Log) check(e Entry) error {
	if e.Network != l.network {
		return fmt.Errorf("network %q, this log is %q", e.Network, l.network)
	}
	prev := ""
	if e.Index > 0 {
		prev = l.hashes[e.Index-1]
	}
	if e.Prev != prev {
		return fmt.Errorf("prev %s does not match %s", short(e.Prev), short(prev))
	}
	if e.Time.IsZero() {
		return errors.New("no time")
	}
	if (e.Index == 0) != (e.Action == ActGenesis) {
		return errors.New("the genesis is entry 0, and only entry 0")
	}
	switch e.Action {
	case ActGenesis:
		if _, err := ParseCA(e.Key); err != nil {
			return fmt.Errorf("genesis key: %w", err)
		}
		if e.Signer != e.Key {
			return errors.New("the genesis is signed by its own key")
		}
		if l.ca != "" && e.Key != l.ca {
			return errors.New("the genesis names another CA than this node's config")
		}
		if l.pin != "" && e.hash() != l.pin {
			return fmt.Errorf("the genesis hashes to %s, not the fingerprint %s this node saved when it joined", short(e.hash()), short(l.pin))
		}
	case ActAdmit, ActRevoke:
		if !l.admins[e.Signer].now() {
			return errors.New("the signer is not the CA or a key it delegated")
		}
		if _, err := peer.Decode(e.Peer); err != nil {
			return fmt.Errorf("peer %q: %w", e.Peer, err)
		}
		for _, r := range e.Roles {
			if !slices.Contains(Roles, r) {
				return fmt.Errorf("role %q is not one of %v", r, Roles)
			}
		}
		if e.Action == ActAdmit && e.Invite != "" {
			if by, ok := l.spent[e.Invite]; ok && by.String() != e.Peer {
				return fmt.Errorf("%w: invite %s admitted %s already", ErrInviteSpent, short(e.Invite), by)
			}
		}
	case ActDelegate, ActUndelegate:
		if e.Signer != l.ca {
			return errors.New("only the CA delegates")
		}
		if _, err := ParseCA(e.Key); err != nil {
			return fmt.Errorf("admin key: %w", err)
		}
		if e.Key == l.ca {
			return errors.New("the CA cannot delegate to or from itself")
		}
	default:
		return fmt.Errorf("action %q", e.Action)
	}
	return e.verify()
}

// apply records a checked entry. The caller holds the lock.
func (l *Log) apply(e Entry) {
	switch e.Action {
	case ActGenesis:
		l.ca = e.Key
		l.admins[e.Key] = l.admins[e.Key].set(e.Index, true)
	case ActDelegate:
		l.admins[e.Key] = l.admins[e.Key].set(e.Index, true)
	case ActUndelegate:
		l.admins[e.Key] = l.admins[e.Key].set(e.Index, false)
	case ActAdmit:
		id, _ := peer.Decode(e.Peer)
		roles := slices.Clone(e.Roles)
		if len(roles) == 0 {
			roles = []string{RoleMember}
		}
		l.members[id] = &Member{ID: id, Name: e.Name, Roles: roles, Expires: e.Expires, Since: e.Index}
		if e.Invite != "" {
			l.spent[e.Invite] = id
		}
	case ActRevoke:
		id, _ := peer.Decode(e.Peer)
		m, ok := l.members[id]
		if !ok {
			m = &Member{ID: id, Name: e.Name}
			l.members[id] = m
		}
		m.Revoked, m.Since = true, e.Index
	}
}

// Add signs e with key as the next entry and appends it. Index, Prev, Network, Time and
// Signer are filled here.
func (l *Log) Add(key crypto.PrivKey, e Entry) (Entry, error) {
	signer, err := PublicCA(key)
	if err != nil {
		return Entry{}, err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	e.Index = uint64(len(l.entries))
	e.Prev = ""
	if e.Index > 0 {
		e.Prev = l.hashes[e.Index-1]
	}
	e.Network = l.network
	if e.Time.IsZero() {
		e.Time = time.Now().UTC().Truncate(time.Second)
	}
	e.Signer = signer
	e.Sig = nil
	if e.Sig, err = key.Sign(e.signed()); err != nil {
		return Entry{}, err
	}
	if _, err := l.append(e); err != nil {
		return Entry{}, err
	}
	return e, nil
}

// Merge appends the entries in order and returns how many were new. It stops at the
// first entry that does not append.
func (l *Log) Merge(entries []Entry) (int, error) {
	added := 0
	for _, e := range entries {
		ok, err := l.Append(e)
		if err != nil {
			return added, err
		}
		if ok {
			added++
		}
	}
	return added, nil
}

// LogPath is the network's membership log file, <id>.members in Dir.
func (s Settings) LogPath(n Network) string { return s.file(n.ID + ".members") }

// CAKeyPath is where `ahto p2p ca init` keeps the CA key unless told otherwise,
// <id>.ca.key in Dir. It belongs on the admin's machine only.
func (s Settings) CAKeyPath(n Network) string { return s.file(n.ID + ".ca.key") }

// ReadEntries reads a log file, one JSON entry per line. A missing file has no entries.
func ReadEntries(path string) ([]Entry, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []Entry
	sc := bufio.NewScanner(bytes.NewReader(b))
	sc.Buffer(make([]byte, 0, 64<<10), 1<<20)
	for line := 1; sc.Scan(); line++ {
		if len(bytes.TrimSpace(sc.Bytes())) == 0 {
			continue
		}
		var e Entry
		if err := json.Unmarshal(sc.Bytes(), &e); err != nil {
			return nil, fmt.Errorf("p2p: %s line %d: %w", path, line, err)
		}
		out = append(out, e)
	}
	return out, sc.Err()
}

// LoadLog reads the log of network at path, checking every entry, and the genesis against
// fingerprint when it is not empty (Pin). A missing file is an empty log.
func LoadLog(path, network string, ca ed25519.PublicKey, fingerprint string) (*Log, error) {
	entries, err := ReadEntries(path)
	if err != nil {
		return nil, err
	}
	l := NewLog(network, ca)
	l.Pin(fingerprint)
	if _, err := l.Merge(entries); err != nil {
		return nil, fmt.Errorf("p2p: %s: %w", path, err)
	}
	return l, nil
}

// logLockWait is how long a writer of the log file waits for another one to finish its
// read, merge and write, which takes a few milliseconds.
const logLockWait = 30 * time.Second

// logLockYield is how long a writer pauses after it released the lock, so one waiting for it
// takes the lock before the writer can take it again.
const logLockYield = 5 * time.Millisecond

// WithLogLock runs fn holding the exclusive lock of the log file at path, the one lock every
// writer of that file takes: the node's save and each admin command. A writer reads the
// file, adds to what it read and writes it back inside fn, so no other writer's entry can
// land between its read and its rename and be lost. The lock is on a file of its own,
// path plus ".lock", because the rename that replaces the log would drop a lock held on it.
// fn must not call WithLogLock or SaveMerged for the same path.
func WithLogLock(path string, fn func() error) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, 0o600) //nolint:gosec // beside the log, in the data folder
	if err != nil {
		return err
	}
	defer func() {
		_ = f.Close() // closing releases the lock
		// A holder that locks again at once would win every race against a waiter, as
		// flock queues no one, so it lets the waiters in first.
		time.Sleep(logLockYield)
	}()
	if err := filelock.Lock(context.Background(), f, logLockWait); err != nil {
		return fmt.Errorf("p2p: another process is writing %s: %w", path, err)
	}
	return fn()
}

// SaveMerged writes the log to path after taking in the entries the file holds that l does
// not, all under the lock of WithLogLock. It returns how many entries it took from the
// file and how many l held when it wrote, which is at least what the file holds. It is the
// one read, merge and write of the log file.
func (l *Log) SaveMerged(path string) (added int, saved uint64, err error) {
	err = WithLogLock(path, func() error {
		if on, err := ReadEntries(path); err == nil {
			added, _ = l.Merge(on)
		}
		saved = l.Len()
		return l.Save(path)
	})
	return added, saved, err
}

// Save writes the log to path, one JSON entry per line, without the lock: a caller that
// reads the file first holds WithLogLock around the read and this write, or uses SaveMerged.
func (l *Log) Save(path string) error {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	for _, e := range l.Since(0) {
		if err := enc.Encode(e); err != nil {
			return err
		}
	}
	return writeFile(path, buf.Bytes())
}

// writeFile writes b to path through atomicfile, so a reader never sees half of
// it and the file and its rename survive a power loss.
func writeFile(path string, b []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return atomicfile.Write(path, b)
}
