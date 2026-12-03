package p2p

import (
	"bytes"
	"crypto"
	"crypto/sha256"
	"crypto/x509"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"iter"
	"log/slog"
	"maps"
	"math"
	"os"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"

	"github.com/inorbithr/ahto/src/internal/repoglob"
)

// RoleSet is a set of application roles, one bit each. What a bit means is the network's
// method table (the methods NewLogV2 takes), not this code, except RoleAdmin.
type RoleSet uint32

// RoleAdmin is the one bit the log itself guards: no entry takes it, by an ungrant or a
// revoke, from the last live credential that holds it network-wide (ErrLastAdmin).
const RoleAdmin RoleSet = 1 << 0

// ErrLastAdmin is the refusal of an entry that would leave no live credential holding
// RoleAdmin network-wide. It is checked when the entry applies, so of two revokes signed
// against one state the second to commit is refused.
var ErrLastAdmin = errors.New("p2p: the network keeps at least one admin")

// Grant is what a snapshot says about one peer or credential.
type Grant struct {
	Person    string  // the person id, or the peer's own id for a workload
	Roles     RoleSet // application roles of the person, network-wide
	Scoped    []Scope // roles that hold only for the resources a glob matches, by glob
	Transport RoleSet // transport roles of the node, bits of Roles (v1's list); 0 for a credential
	Expires   int64   // unix seconds, 0 never; the earliest of the binding and the person
	Live      bool    // admitted and not revoked, the person too
}

// held is a binding as a snapshot keeps it: the person's side is one view shared by every
// binding under the person, so a binding costs 24 bytes in the maps, not a whole Grant (#423).
type held struct {
	by        *view
	exp       int64
	transport RoleSet
	live      bool
}

// view is what a person gives every node and credential bound under them.
type view struct {
	person string
	roles  RoleSet
	scoped *[]Scope // nil for the many with none: a slice header would make the view 48 bytes, not 32
}

// grant is h as the Grant the API returns; the zero held is the zero Grant.
func (h held) grant() Grant {
	if h.by == nil {
		return Grant{}
	}
	g := Grant{Person: h.by.person, Roles: h.by.roles, Transport: h.transport, Expires: h.exp, Live: h.live}
	if h.by.scoped != nil {
		g.Scoped = *h.by.scoped
	}
	return g
}

// Scope is the roles a grant gives for the resources Glob matches (path.Match syntax). For a
// repository the resource is its identity key, such as github.com/acme/app (repoglob).
type Scope struct {
	Glob  string
	Roles RoleSet
}

// Snapshot is an immutable view of who may do what, built from the applied entries.
type Snapshot struct {
	blocked   bool // the log needs a newer reader: authorize nothing
	certStale bool
	peers     layered[peer.ID, held]
	creds     layered[string, held]
	idle      map[string]uint64
	profile   string // the session profile the last policy entry names
	need      map[string]RoleSet
	cert      Cert
	guards    []byte // the guardian keys in force, 32 bytes each
	k         int    // how many guardians sign a certificate
	outage    time.Duration
	invites   layered[int, Invite] // by the order they were made
	nInv      int
	inv       layered[[32]byte, int] // index into invites, by token hash
	rec       Recovery
	pass      layered[string, Passkey] // by WebAuthn credential id (rawId), revoked ones too
	auth      PasskeyPolicy
	roots     [][]byte // the attestation roots' DER public keys, as auth.Roots tags them
	rot       Rotation
}

// Rotation is what a snapshot knows of the CA and its rekeys (RFC 0014, "A guardian-quorum
// CA rekey").
type Rotation struct {
	CA        []byte   // the tagged CA key in force
	At        uint64   // the index of the last completed rekey, 0 for none
	Time      uint64   // that entry's time, 0 for none: a session made before it is void
	MinReader uint64   // the reader version the log requires; a rekey needs 4
	Fenced    [][]byte // the admin keys the last rekey ended, tagged and sorted
}

// Rotation is the CA in force and the last rekey. The zero Rotation for a nil snapshot.
func (s *Snapshot) Rotation() Rotation {
	if s == nil {
		return Rotation{}
	}
	return s.rot
}

// Passkey is what the log holds of a WebAuthn credential beside its key: the id the
// browser names it by, the authenticator model, the backup flags it registered with and
// the attestation root it chained to. The network's PasskeyPolicy decides which may bind and
// sign in.
type Passkey struct {
	Key    string   // the credential key, type tag then key, as Credential takes it
	AAGUID [16]byte // all zero when the authenticator does not say
	Flags  byte     // the authenticator data's BE (0x08) and BS (0x10) bits at registration
	Root   uint64   // the RootTag of the attestation root it chained to, 0 unattested
}

// Passkey flag bits a credential entry may carry in its arg, as WebAuthn sets them.
const (
	PasskeyBackupEligible = 0x08
	PasskeyBackedUp       = 0x10
)

// RefuseSynced is the authenticators entry's flag that refuses a passkey backed up to a
// sync service (BS set): only one that stays on its device may bind or sign in.
const RefuseSynced = 1

// MaxAuthenticators is the most AAGUIDs an authenticators entry lists, as one field holds.
const MaxAuthenticators = maxFieldV2 / 16

// MaxAttestationRoots is the most roots an attestation entry names, one a field.
const MaxAttestationRoots = 5

// PasskeyPolicy is the network's passkey policy, from the last authenticators and attestation
// entries: the AAGUIDs a passkey may come from, whether a synced one is refused, and the
// roots its attestation must chain to.
type PasskeyPolicy struct {
	AAGUIDs      []byte   // 16 bytes each, none for any
	RefuseSynced bool     // a passkey with BS set is refused
	Roots        []uint64 // the RootTag of each root; none, attestation is not required
}

var (
	errSynced        = errors.New("the network refuses a synced passkey")
	errAuthenticator = errors.New("the network does not allow this authenticator")
	errUnattested    = errors.New("the network requires an attested passkey")
)

// Admit is nil when pk, with the flags it asserts now, passes the policy.
func (p PasskeyPolicy) Admit(pk Passkey) error {
	if p.RefuseSynced && pk.Flags&PasskeyBackedUp != 0 {
		return errSynced
	}
	if len(p.Roots) > 0 && !slices.Contains(p.Roots, pk.Root) {
		return errUnattested
	}
	if len(p.AAGUIDs) == 0 {
		return nil
	}
	for l := p.AAGUIDs; len(l) > 0; l = l[16:] {
		if [16]byte(l) == pk.AAGUID {
			return nil
		}
	}
	return errAuthenticator
}

// RootTag names an attestation root by its DER public key in the 56 bits above a
// credential entry's flags: never zero, so zero stays unattested.
func RootTag(spki []byte) uint64 {
	h := sha256.Sum256(spki)
	return binary.BigEndian.Uint64(h[:8])>>8 | 1<<55
}

// MaxPasskeyID is the longest passkey credential id (WebAuthn L3 section 6.5.1, Attested
// Credential Data), so the log cannot be made to hold a larger one for good.
const MaxPasskeyID = 1023

// Invite is an invitation to join as the log holds it: the hash of its token, never the
// token, so a log that leaks admits no one.
type Invite struct {
	Hash    [32]byte // sha256 of the token
	Roles   RoleSet  // the network-wide roles of the person who joins with it
	By      string   // the person who made it
	Created int64    // unix seconds
	Expires int64    // unix seconds; the invite admits no one from then on
	UsedBy  string   // the person who joined with it, "" while unused; an invite admits once
	Revoked bool     // an admin closed it before anyone joined
}

// Invite is the invite whose token hashes to h.
func (s *Snapshot) Invite(h [32]byte) (Invite, bool) {
	i, ok := s.inv.get(h)
	if !ok {
		return Invite{}, false
	}
	return s.invites.get(i)
}

// Invites is every invite in the order they were made, in a new slice.
func (s *Snapshot) Invites() []Invite {
	out := make([]Invite, s.nInv)
	for i, v := range s.invites.all() {
		out[i] = v
	}
	return out
}

// Guardians is the guardian keys in force, 32 bytes each back to back, and how many of them
// sign a certificate or a quorum request; none before the genesis.
func (s *Snapshot) Guardians() ([]byte, int) {
	if s == nil {
		return nil, 0
	}
	return s.guards, s.k
}

// CertStale reports that the guardian set changed after the epoch certificate in force was
// made, so the certificate was signed by guardians that no longer rule: it is renewed at
// once, by the new set, not when half its lifetime is gone.
func (s *Snapshot) CertStale() bool { return s != nil && s.certStale }

// Cert is the epoch certificate in force, the zero Cert before the first. No snapshot has
// none.
func (s *Snapshot) Cert() Cert {
	if s == nil {
		return Cert{}
	}
	return s.cert
}

// Lookup is the grant of a peer. No snapshot has none.
func (s *Snapshot) Lookup(id peer.ID) (Grant, bool) {
	if s == nil {
		return Grant{}, false
	}
	g, ok := s.peers.get(id)
	return g.grant(), ok
}

// Outage is how long remote calls go on against the last verified snapshot once the
// lease is lost: 0 is fail_closed, the default; otherwise serve_last_verified for up to
// MaxOutage. No snapshot is fail_closed.
func (s *Snapshot) Outage() time.Duration {
	if s == nil {
		return 0
	}
	return s.outage
}

// Idle is the idle expiry in seconds a session profile policy sets. No snapshot sets none.
func (s *Snapshot) Idle(profile string) (uint64, bool) {
	if s == nil {
		return 0, false
	}
	v, ok := s.idle[profile]
	return v, ok
}

// Profile is the network's session profile: the one the last policy entry names, "" before
// any. No snapshot has none.
func (s *Snapshot) Profile() string {
	if s == nil {
		return ""
	}
	return s.profile
}

// CheckPolicy is the one check of a policy entry's values: a session profile of
// ProfilePersonal or ProfileEnterprise, and an outage of 0 to MaxOutage.
func CheckPolicy(profile string, outage time.Duration) error {
	if profile != ProfilePersonal && profile != ProfileEnterprise {
		return fmt.Errorf("session profile %q is not %s or %s", profile, ProfilePersonal, ProfileEnterprise)
	}
	if outage < 0 || outage > MaxOutage {
		return fmt.Errorf("an outage that is not 0 to %d minutes", int(MaxOutage/time.Minute))
	}
	return nil
}

// live reports whether a grant counts: found, live, unexpired, and the log readable here.
func (s *Snapshot) live(g Grant, ok bool) bool { return s.liveAt(g, ok, time.Now()) }

// liveAt is live as of at: the grant's expiry is judged against at, not now.
func (s *Snapshot) liveAt(g Grant, ok bool, at time.Time) bool {
	return ok && !s.blocked && g.Live && (g.Expires == 0 || at.Unix() < g.Expires)
}

// AdmitsAt is Admits judged on the grant as the log stood at at: build s with
// LogV2.SnapshotAt(at), so a later revoke or expiry change does not count.
func (s *Snapshot) AdmitsAt(id peer.ID, at time.Time) (live, named bool) {
	if s == nil || s.blocked {
		return false, false
	}
	g, ok := s.peers.get(id)
	return s.liveAt(g.grant(), ok, at), ok
}

// Admits says whether the log lets peer id connect, and whether it decides at all: named is
// false when there is no snapshot, the log needs a newer reader, or it does not name id,
// and the older rules then decide. It takes no lock and allocates nothing.
func (s *Snapshot) Admits(id peer.ID) (live, named bool) {
	if s == nil || s.blocked {
		return false, false
	}
	g, ok := s.peers.get(id)
	return s.live(g.grant(), ok), ok
}

// allows is the one rule: a live, unexpired grant holding every role the method needs. A
// method the table does not name needs nothing and is denied.
func (s *Snapshot) allows(g Grant, ok bool, method string) bool {
	if !s.live(g, ok) {
		return false
	}
	need := s.need[method]
	return need != 0 && g.Roles&need == need
}

// Authorize reports whether peer may call method. It takes no lock and allocates nothing.
func (s *Snapshot) Authorize(id peer.ID, method string) bool {
	if s == nil {
		return false
	}
	g, ok := s.peers.get(id)
	return s.allows(g.grant(), ok, method)
}

// AuthorizeCredential is Authorize for a credential key (type tag, then key).
func (s *Snapshot) AuthorizeCredential(key []byte, method string) bool {
	if s == nil {
		return false
	}
	g, ok := getString(s.creds, key)
	return s.allows(g.grant(), ok, method)
}

// Credential is the grant of a credential key (type tag, then key) while it counts: live,
// unexpired and readable here. It takes no lock and allocates nothing.
func (s *Snapshot) Credential(key []byte) (Grant, bool) {
	if s == nil {
		return Grant{}, false
	}
	h, ok := getString(s.creds, key)
	if g := h.grant(); s.live(g, ok) {
		return g, true
	}
	return Grant{}, false
}

// Passkey is the passkey a WebAuthn credential id (rawId) names, revoked or not; Credential
// says whether its key counts. It takes no lock and allocates nothing.
func (s *Snapshot) Passkey(id []byte) (Passkey, bool) {
	if s == nil {
		return Passkey{}, false
	}
	return getString(s.pass, id)
}

// PasskeyPolicy is the network's passkey policy, and the DER public keys of the attestation
// roots its Roots tag. The slices are the snapshot's; do not change them.
func (s *Snapshot) PasskeyPolicy() (PasskeyPolicy, [][]byte) {
	if s == nil {
		return PasskeyPolicy{}, nil
	}
	return s.auth, s.roots
}

// AdmitPasskey is nil when pk, with the flags it asserts now, passes the network's
// passkey policy. Sign-in asks it, as a policy can change after a passkey bound.
func (s *Snapshot) AdmitPasskey(pk Passkey) error {
	if s == nil {
		return nil
	}
	return s.auth.Admit(pk)
}

// Passkeys walks every passkey the log holds, revoked ones too, by credential id (rawId).
func (s *Snapshot) Passkeys() iter.Seq2[string, Passkey] {
	return func(yield func(string, Passkey) bool) {
		if s == nil {
			return
		}
		for id, p := range s.pass.all() {
			if !yield(id, p) {
				return
			}
		}
	}
}

// Credentials walks every credential key that counts, with the grant Credential gives it.
func (s *Snapshot) Credentials() iter.Seq2[string, Grant] {
	return func(yield func(string, Grant) bool) {
		if s == nil {
			return
		}
		for k, g := range s.creds.all() {
			if gr := g.grant(); s.live(gr, true) && !yield(k, gr) {
				return
			}
		}
	}
}

// principal is a person, or a workload (keyed by its peer id).
type principal struct {
	id     string   // the key it is under in state.who; its bindings name it through this one string
	adm    [32]byte // hash of the entry that admitted it; a revoke names this
	live   bool
	roles  RoleSet     // the union of its network-wide grants
	grants []roleGrant // few per principal, so a slice: a map costs about 500 bytes for one
	exp    uint64
	peer0  peer.ID // the nodes and credential keys bound under it, so a change to it marks
	cred0  string  // theirs; one rebound since stays listed, which only re-marks it. The first
	more   *extra  // of each is inline, since most persons have one, and a slice costs 40 bytes (#439)
}

// extra is what most principals lack, so that they do not pay for it (#439): the nodes and
// credential keys past the first of each, and the roles that hold for a resource glob only.
type extra struct {
	peers  []peer.ID
	creds  []string
	scoped map[string]RoleSet // by resource glob, the union of its grants on the glob
}

// scopes is the principal's roles by resource glob; nil for none.
func (p *principal) scopes() map[string]RoleSet {
	if p.more == nil {
		return nil
	}
	return p.more.scoped
}

// addPeer lists the node id under p.
func (p *principal) addPeer(id peer.ID) {
	if p.peer0 == "" {
		p.peer0 = id
		return
	}
	if p.more == nil {
		p.more = &extra{}
	}
	p.more.peers = append(p.more.peers, id)
}

// addCred lists the credential key under p.
func (p *principal) addCred(k string) {
	if p.cred0 == "" {
		p.cred0 = k
		return
	}
	if p.more == nil {
		p.more = &extra{}
	}
	p.more.creds = append(p.more.creds, k)
}

// mark puts every node and credential key of p in d.
func (p *principal) mark(d dirty) {
	if p.peer0 != "" {
		d.peers[p.peer0] = struct{}{}
	}
	if p.cred0 != "" {
		d.creds[p.cred0] = struct{}{}
	}
	if p.more != nil {
		for _, id := range p.more.peers {
			d.peers[id] = struct{}{}
		}
		for _, k := range p.more.creds {
			d.creds[k] = struct{}{}
		}
	}
}

// roleGrant is what one entry granted, by the entry's hash: a grant, or the join's invite.
type roleGrant struct {
	h     [32]byte
	glob  string // "" is network-wide
	roles RoleSet
}

// union is the roles p's grants other than skip give on glob.
func (p *principal) union(glob string, skip [32]byte) (r RoleSet) {
	for _, g := range p.grants {
		if g.glob == glob && g.h != skip {
			r |= g.roles
		}
	}
	return r
}

// set makes r p's roles on glob.
func (p *principal) set(glob string, r RoleSet) {
	switch {
	case glob == "":
		p.roles = r
	case r == 0:
		delete(p.scopes(), glob)
	default:
		if p.more == nil {
			p.more = &extra{}
		}
		if p.more.scoped == nil {
			p.more.scoped = map[string]RoleSet{}
		}
		p.more.scoped[glob] = r
	}
}

// binding ties a node or a credential to the principal it was made under. A principal
// admitted again after a revoke is a new one, so the old bindings stay dead.
type binding struct {
	p         *principal
	adm       [32]byte
	exp       uint64
	pass      *Passkey // a passkey's, which the policy must still admit; nil for a device key
	transport RoleSet
	live      bool // the small fields share the last word: 64 bytes, not 72 that rounds to a 80-byte object (#439)
}

type state struct {
	network   string
	ca        []byte
	guardians []byte // n x 32 Ed25519 keys, from the genesis
	threshold int    // k of them sign an epoch certificate
	cert      Cert
	certStale bool             // the guardian set changed after the certificate in force was made
	admins    map[string]flips // per key, the indices at which it became an admin or stopped
	keys      keys             // the strings below are keyed by, packed
	who       map[string]*principal
	peers     map[peer.ID]*binding
	creds     map[string]*binding
	idle      map[string]uint64
	profile   string // from the last policy entry
	outage    byte   // minutes, from the last policy entry
	minReader uint64
	time      uint64 // the last taken entry's time; the next is no earlier
	invites   []Invite
	inv       map[[32]byte]int // index into invites, by token hash
	pass      map[string]Passkey
	auth      PasskeyPolicy // from the last authenticators and attestation entries
	roots     [][]byte      // the attestation roots' DER public keys
	labels    []string      // the guardians' labels, parallel to guardians; nil when unnamed
	signedAt  []int64       // parallel to guardians: each one's last quorum signature, entry time
	quorums   []Quorum      // the open quorum requests, oldest first
	rehearsed int64         // the entry time of the last rehearsal that reached k
	genesisCA []byte        // the CA the genesis named, the pin a checkpoint must match
	cas       [][]byte      // every CA the log has had, oldest first; the last is ca
	rekeyAt   uint64        // the index of the last completed rekey, 0 for none
	rekeyTime uint64        // that entry's time: a session made before it is void
	fenced    [][]byte      // the admins the last rekey ended, tagged keys, sorted
	rekey     *Quorum       // the open rekey request, nil for none
	opened    []byte        // the guardian keys that opened a rekey since the last completed one, 32 bytes each
	reader    uint64        // test hook: the reader version this node claims, 0 for ReaderVersion
	maxKind   byte          // test hook: the highest kind this node knows, 0 for all
	last      *Snapshot     // the snapshot published last; the next one shares its maps
	dirty     dirty         // what changed since last; nil maps until the first snapshot
}

// dirty is the keys of each snapshot map that changed since the last snapshot, and the
// principals whose change reaches every binding made under them. Marking a key that did
// not change only copies it again.
type dirty struct {
	who     map[*principal]struct{}
	peers   map[peer.ID]struct{}
	creds   map[string]struct{}
	pass    map[string]struct{}
	inv     map[[32]byte]struct{}
	invites map[int]struct{}
}

func newDirty() dirty {
	return dirty{who: map[*principal]struct{}{}, peers: map[peer.ID]struct{}{}, creds: map[string]struct{}{},
		pass: map[string]struct{}{}, inv: map[[32]byte]struct{}{}, invites: map[int]struct{}{}}
}

// put marks k in m; before the first snapshot m is nil and there is nothing to mark,
// since that one is built in full. A replay so pays nothing for the marks.
func put[K comparable](m map[K]struct{}, k K) {
	if m != nil {
		m[k] = struct{}{}
	}
}

// putBytes is put for a []byte key; converting it only here, once m is there, keeps a
// replay from copying every key it would not mark.
func putBytes[K ~string](m map[K]struct{}, k []byte) {
	if m != nil {
		m[K(k)] = struct{}{}
	}
}

func (d dirty) clear() {
	clear(d.who)
	clear(d.peers)
	clear(d.creds)
	clear(d.pass)
	clear(d.inv)
	clear(d.invites)
}

// usable reports whether b's credential still signs in: bound, its principal live, and,
// for a passkey, admitted by the passkey policy now in force. A policy change so
// ends a passkey it refuses, and loosening it again brings the passkey back.
func (s *state) usable(b *binding) bool {
	return b.live && b.p.live && (b.pass == nil || s.auth.Admit(*b.pass) == nil)
}

// lastAdmin reports whether taking admin from person, or ending the credential key, at
// time t leaves no usable, unexpired credential holding RoleAdmin network-wide. With
// neither, it reports whether there is none now.
func (s *state) lastAdmin(person, key string, t uint64) bool {
	held, left := person == "" && key == "", false
	for k, b := range s.creds {
		exp := earliest(b.exp, b.p.exp)
		switch {
		case !s.usable(b) || b.p.roles&RoleAdmin == 0 || (exp != 0 && uint64(exp) <= t):
		case b.p.id == person || k == key:
			held = true
		default:
			left = true
		}
	}
	return held && !left
}

func earliest(a, b uint64) int64 {
	if a == 0 || (b != 0 && b < a) {
		a = b
	}
	return int64(a)
}

// snapshot is the state as an immutable Snapshot. After the first it builds on the last
// one, copying only what changed since (dirty), so an entry costs O(√n), not O(n).
func (s *state) snapshot(need map[string]RoleSet) *Snapshot {
	n := &Snapshot{rot: Rotation{CA: s.ca, At: s.rekeyAt, Time: s.rekeyTime, MinReader: s.minReader, Fenced: s.fenced},
		blocked: s.minReader > s.readerV(), need: need, cert: s.cert, certStale: s.certStale, guards: s.guardians, k: s.threshold,
		outage: time.Duration(s.outage) * time.Minute, profile: s.profile, idle: maps.Clone(s.idle), nInv: len(s.invites), auth: s.auth, roots: s.roots,
		rec: Recovery{Labels: s.labels, SignedAt: slices.Clone(s.signedAt), Rehearsed: s.rehearsed, Open: slices.Clone(s.quorums), Rekey: s.rekey}}
	if n.idle == nil {
		n.idle = map[string]uint64{}
	}
	views := map[*principal]*view{} // built once per principal, shared by its bindings
	grant := func(b *binding) held {
		v, ok := views[b.p]
		if !ok {
			v = &view{person: b.p.id, roles: b.p.roles}
			if sc := b.p.scopes(); len(sc) > 0 {
				l := make([]Scope, 0, len(sc))
				for glob, r := range sc {
					l = append(l, Scope{Glob: glob, Roles: r})
				}
				slices.SortFunc(l, func(a, b Scope) int { return strings.Compare(a.Glob, b.Glob) })
				v.scoped = &l
			}
			views[b.p] = v
		}
		return held{by: v, transport: b.transport, exp: earliest(b.exp, b.p.exp), live: s.usable(b)}
	}
	peerOf := func(id peer.ID) held { return grant(s.peers[id]) }
	credOf := func(k string) held { return grant(s.creds[k]) }
	passOf := func(id string) Passkey { return s.pass[id] }
	invOf := func(h [32]byte) int { return s.inv[h] }
	inviteOf := func(i int) Invite { return s.invites[i] }
	if l := s.last; l == nil {
		n.peers, n.creds, n.pass, n.inv = layerSorted(s.peers, peerOf), layerSorted(s.creds, credOf), layer(s.pass, passOf), layer(s.inv, invOf)
		inv := make(mapStore[int, Invite], len(s.invites))
		for i, v := range s.invites {
			inv[i] = v
		}
		n.invites = layered[int, Invite]{base: inv}
	} else {
		d := s.dirty
		for p := range d.who {
			p.mark(d)
		}
		n.peers, n.creds, n.pass = l.peers.next(d.peers, peerOf), l.creds.next(d.creds, credOf), l.pass.next(d.pass, passOf)
		n.inv, n.invites = l.inv.next(d.inv, invOf), l.invites.next(d.invites, inviteOf)
	}
	s.dirty.clear()
	if s.dirty.who == nil {
		s.dirty = newDirty()
		for k, b := range s.peers {
			b.p.addPeer(k)
		}
		for k, b := range s.creds {
			b.p.addCred(k)
		}
	}
	s.last = n
	return n
}

// apply checks e against the state and applies it; a refused entry changes nothing. h is
// the hash of e.Raw. The signature and the chain are the caller's.
func (s *state) apply(e EntryV2, h [32]byte) error {
	if (e.Index == 0) != (e.Kind == KindGenesis) {
		return errors.New("the genesis is entry 0, and only entry 0")
	}
	if e.Time == 0 || e.Time < s.time {
		return fmt.Errorf("time %d is zero or before the previous entry's %d", e.Time, s.time)
	}
	if e.Time > math.MaxInt64 || e.Expires > math.MaxInt64 {
		return errors.New("a time or expiry is past the largest unix second the state holds") // every int64 below is then exact
	}
	if e.wide && e.Index != 0 && s.minReader < mldsaReader {
		return fmt.Errorf("an ML-DSA-65 key or a field over %d bytes needs KindMinReader %d first", maxFieldV2, mldsaReader)
	}
	if s.minReader > s.readerV() && (s.knows(e.Kind) || e.Flags&FlagNonCritical != 0) {
		return errStale
	}
	if e.Kind != KindGenesis && e.Kind != KindEpoch && !s.admins[string(e.Signer)].at(e.Index) && !s.rekeyAuthor(e) {
		return errors.New("the signer is not the CA or a key it delegated")
	}
	if !s.knows(e.Kind) {
		if e.Flags&FlagNonCritical != 0 {
			return nil
		}
		return errCritical
	}
	if (e.Kind == KindRekey || e.Kind == KindRekeyProof) && (e.Flags&FlagNonCritical != 0 || s.minReader < rekeyReader) {
		return errors.New("a rekey entry is never non-critical, and needs KindMinReader 4 first")
	}
	if n := fieldCount[e.Kind]; e.N < n || e.N > n+2 {
		return fmt.Errorf("kind %d has %d fields, want %d and an optional actor and note", e.Kind, e.N, n)
	}
	if a := e.Actor(); (len(a) > 0 && !validKey(a)) || len(e.Note()) > MaxNote {
		return fmt.Errorf("the actor is not a key, or the note is longer than %d bytes", MaxNote)
	}
	f0, f1 := e.F[0], e.F[1]
	switch e.Kind {
	case KindGenesis:
		if !e.signingKey(0) || !bytes.Equal(f0, e.Signer) {
			return errors.New("the genesis is signed by its own key")
		}
		if s.ca != nil && !bytes.Equal(f0, s.ca) {
			return errors.New("the genesis names another CA than this node's config")
		}
		if err := CheckGuardians(f1, e.Arg); err != nil {
			return err
		}
		// The state copies what it keeps out of the entry, so a restored snapshot's bytes are
		// not held alive by a few key bytes (#423).
		s.ca, s.guardians, s.threshold, s.signedAt = bytes.Clone(f0), bytes.Clone(f1), int(e.Arg), make([]int64, len(f1)/keySize)
		s.genesisCA, s.cas = s.ca, [][]byte{s.ca}
		s.admins[string(f0)] = s.admins[string(f0)].set(0, true)
		if e.wide {
			s.minReader = mldsaReader // an older reader cannot parse the log at all
		}
	case KindEpoch:
		// The group proposes its own certificate; the guardians' signatures are the authority.
		// The bounds on not_after are the entry's own time, so replaying the log decides alike.
		c, err := VerifyCert(f0, s.network, s.guardians, s.threshold)
		if err != nil {
			return err
		}
		if c.Epoch != s.cert.Epoch+1 {
			return fmt.Errorf("epoch %d does not follow %d", c.Epoch, s.cert.Epoch)
		}
		if !c.Fresh(int64(e.Time)) {
			return fmt.Errorf("not_after %d is outside (%d, %d + T max]", c.NotAfter, e.Time, e.Time)
		}
		if e.Signer[0] != KeyEd25519 || keyIndex(c.Keys, string(e.Signer[1:])) < 0 {
			return errors.New("the certificate is not proposed by one of its group")
		}
		c.Network, c.Keys, c.Body = bytes.Clone(c.Network), bytes.Clone(c.Keys), bytes.Clone(c.Body)
		s.cert, s.certStale = c, false
	case KindDelegate, KindUndelegate:
		// A new admin key must be strong; removing one only needs it well formed, so a weak
		// key an older log admitted can still be taken away.
		ok := validKey(f0)
		if e.Kind == KindDelegate {
			ok = e.signingKey(0)
		}
		if !bytes.Equal(e.Signer, s.ca) {
			return errors.New("only the CA delegates")
		}
		if !ok || bytes.Equal(f0, s.ca) {
			return errors.New("the admin key is not a key, or is the CA's own")
		}
		s.admins[string(f0)] = s.admins[string(f0)].set(e.Index, e.Kind == KindDelegate)
	case KindAdmit:
		if _, err := peer.IDFromBytes(f0); err != nil {
			return fmt.Errorf("peer: %w", err)
		}
		if e.Arg>>len(Roles) != 0 {
			return fmt.Errorf("transport roles %#x are not among %v", e.Arg, Roles)
		}
		who := string(e.F[2])
		if who == "" {
			who = s.keys.of(f0) // a workload is its own principal
			s.who[who] = &principal{id: who, adm: h, live: true, exp: e.Expires}
		}
		p := s.who[who]
		if p == nil {
			return errors.New("the person is not admitted")
		}
		id := peer.ID(s.keys.of(f0))
		s.peers[id] = &binding{p: p, adm: h, live: true, exp: e.Expires, transport: RoleSet(max(e.Arg, 1))}
		if s.dirty.who != nil {
			p.addPeer(id)
		}
		putBytes(s.dirty.peers, f0)
	case KindPerson:
		if len(f0) == 0 {
			return errors.New("no person id")
		}
		p := s.who[string(f0)]
		if p == nil || !p.live {
			p = &principal{id: s.keys.of(f0)}
		}
		p.adm, p.live, p.exp = h, true, e.Expires
		s.who[p.id] = p
		put(s.dirty.who, p)
	case KindCredential:
		p := s.who[string(f0)]
		if p == nil {
			return errors.New("the person is not admitted")
		}
		return s.bind(e, h, p, 1)
	case KindGrant:
		p := s.who[string(f0)]
		if p == nil || e.Arg>>32 != 0 {
			return errors.New("no such principal, or role bits past 32")
		}
		glob := string(f1) // "" is network-wide
		if err := repoglob.Syntax(glob); err != nil {
			return fmt.Errorf("resource glob: %w", err)
		}
		p.set(glob, p.union(glob, h)|RoleSet(e.Arg))
		p.grants = append(p.grants, roleGrant{h: h, glob: glob, roles: RoleSet(e.Arg)})
		put(s.dirty.who, p)
	case KindUngrant:
		// An ungrant names one grant by its hash and takes back that grant only: the glob
		// keeps what the principal's other grants give.
		p := s.who[string(f0)]
		if p == nil || len(f1) != len(h) {
			return errors.New("no such principal, or the ungrant names no grant hash")
		}
		i := slices.IndexFunc(p.grants, func(g roleGrant) bool { return g.h == [32]byte(f1) })
		if i < 0 {
			return errors.New("the principal holds no grant by that hash")
		}
		g := p.grants[i]
		r := p.union(g.glob, g.h)
		if g.glob == "" && p.roles&RoleAdmin != 0 && r&RoleAdmin == 0 && s.lastAdmin(string(f0), "", e.Time) {
			return ErrLastAdmin
		}
		p.grants = slices.Delete(p.grants, i, i+1)
		p.set(g.glob, r)
		put(s.dirty.who, p)
	case KindRevokePerson, KindRevokeCredential, KindRevokeNode:
		if len(f1) != len(h) {
			return errors.New("the revoke names no admission hash")
		}
		// A revoke of an admission that was since replaced ends nothing: the new one stands.
		switch e.Kind {
		case KindRevokePerson:
			if p := s.who[string(f0)]; p != nil && bytes.Equal(p.adm[:], f1) {
				if s.lastAdmin(string(f0), "", e.Time) {
					return ErrLastAdmin
				}
				p.live = false
				put(s.dirty.who, p)
			}
		case KindRevokeCredential:
			if b := s.creds[string(f0)]; b != nil && bytes.Equal(b.adm[:], f1) {
				if s.lastAdmin("", string(f0), e.Time) {
					return ErrLastAdmin
				}
				b.live = false
				putBytes(s.dirty.creds, f0)
			}
		default:
			if b := s.peers[peer.ID(f0)]; b != nil && bytes.Equal(b.adm[:], f1) {
				b.live = false
				putBytes(s.dirty.peers, f0)
			}
		}
	case KindMinReader:
		if e.Arg > maxReader {
			return fmt.Errorf("reader version %d is above %d, the newest there is", e.Arg, maxReader)
		}
		s.minReader = max(s.minReader, e.Arg)
	case KindCheckpoint:
		if len(f0) != len(h) {
			return errors.New("the checkpoint holds no state hash")
		}
	case KindPolicy:
		if len(f1) != 1 {
			return errors.New("the outage is not one byte of minutes")
		}
		if err := CheckPolicy(string(f0), time.Duration(f1[0])*time.Minute); err != nil {
			return err
		}
		s.idle[string(f0)], s.profile, s.outage = e.Arg, string(f0), f1[0]
	case KindAuthenticators:
		if len(f0)%16 != 0 || len(f0) > MaxAuthenticators*16 || e.Arg&^RefuseSynced != 0 {
			return errors.New("the authenticators are 16-byte AAGUIDs and only the RefuseSynced flag")
		}
		next := s.auth
		next.AAGUIDs, next.RefuseSynced = bytes.Clone(f0), e.Arg != 0
		return s.setPolicy(e, next, s.roots)
	case KindAttestation:
		next, roots := s.auth, [][]byte(nil)
		next.Roots = nil
		for _, f := range e.F[:MaxAttestationRoots] {
			if len(f) == 0 && e.Arg == 0 {
				continue
			}
			if _, err := x509.ParsePKIXPublicKey(f); err != nil || e.Arg != 0 {
				return errors.New("an attestation root is a DER public key, and the entry has no arg")
			}
			roots, next.Roots = append(roots, bytes.Clone(f)), append(next.Roots, RootTag(f))
		}
		return s.setPolicy(e, next, roots)
	case KindInvite:
		if len(f0) != sha256.Size || e.Arg == 0 || e.Arg>>32 != 0 || e.Expires <= e.Time {
			return errors.New("an invite is a token hash, some roles and an expiry after its time")
		}
		if _, ok := s.invite(f0); ok || s.who[string(f1)] == nil {
			return errors.New("the invite is in the log already, or its maker is not a person")
		}
		s.inv[[32]byte(f0)] = len(s.invites)
		put(s.dirty.inv, [32]byte(f0))
		put(s.dirty.invites, len(s.invites))
		s.invites = append(s.invites, Invite{Hash: [32]byte(f0), Roles: RoleSet(e.Arg), By: string(f1), Created: int64(e.Time), Expires: int64(e.Expires)})
	case KindJoin:
		// One entry admits the person, binds the credential and spends the invite, so a join
		// is all or nothing and two joins with one invite cannot both commit.
		i, ok := s.invite(f0)
		switch {
		case !ok:
			return errors.New("no such invite")
		case s.invites[i].UsedBy != "" || s.invites[i].Revoked:
			return errors.New("the invite is used or revoked")
		case e.Time >= uint64(s.invites[i].Expires):
			return errors.New("the invite has expired")
		case len(f1) == 0 || s.who[string(f1)] != nil:
			return errors.New("no person id, or one the log has already")
		}
		r := s.invites[i].Roles
		p := &principal{id: string(f1), adm: h, live: true, roles: r, grants: []roleGrant{{h: h, roles: r}}, exp: e.Expires}
		if err := s.bind(e, h, p, 2); err != nil {
			return err
		}
		s.who[p.id] = p
		s.invites[i].UsedBy = p.id
		put(s.dirty.invites, i)
	case KindRevokeInvite:
		i, ok := s.invite(f0)
		if !ok || s.invites[i].UsedBy != "" || s.invites[i].Revoked {
			return errors.New("no open invite to revoke: unknown, used or revoked already")
		}
		s.invites[i].Revoked = true
		put(s.dirty.invites, i)
	case KindGuardians, KindRehearsal:
		return s.openQuorum(e, h)
	case KindQuorumSign:
		return s.signQuorum(e)
	case KindQuorumCancel:
		return s.cancelQuorum(e)
	case KindRekey:
		return s.startRekey(e, h)
	case KindRekeyProof:
		return s.proveRekey(e)
	}
	return nil
}

// readerV is the reader version this state claims: ReaderVersion, or a test's lower one.
func (s *state) readerV() uint64 {
	if s.reader != 0 {
		return s.reader
	}
	return ReaderVersion
}

// knows is knownKind, cut at a test's older kind table.
func (s *state) knows(k byte) bool {
	return knownKind(k) && (s.maxKind == 0 || k <= s.maxKind)
}

// setPolicy makes next the passkey policy and roots its attestation roots. The policy
// reaches the passkeys bound already: those it refuses stop signing in, so it may not
// refuse every admin's.
func (s *state) setPolicy(e EntryV2, next PasskeyPolicy, roots [][]byte) error {
	had, was, wasRoots := !s.lastAdmin("", "", e.Time), s.auth, s.roots
	s.auth, s.roots = next, roots
	if had && s.lastAdmin("", "", e.Time) {
		s.auth, s.roots = was, wasRoots
		return ErrLastAdmin
	}
	for _, pk := range s.pass {
		if s.dirty.creds == nil {
			break
		}
		s.dirty.creds[pk.Key] = struct{}{}
	}
	return nil
}

// bind ties the credential at e.F[at] to person p: the key, then the passkey id and
// AAGUID, both empty for a device key, and the passkey's flags in the arg's low byte, its
// attestation root's tag above them. A key or a
// passkey id the log has seen is refused, revoked or not (WebAuthn L3 section 7.1), so a
// registration without attestation cannot take over another person's key.
func (s *state) bind(e EntryV2, h [32]byte, p *principal, at int) error {
	key, id, aaguid := e.F[at], e.F[at+1], e.F[at+2]
	pk, want := len(id) > 0, 0
	if pk {
		want = 16
	}
	switch {
	case !e.signingKey(at):
		return errors.New("the credential is not a key")
	case s.creds[string(key)] != nil:
		return errors.New("the credential is bound already")
	case len(id) > MaxPasskeyID:
		return fmt.Errorf("a passkey id is at most %d bytes", MaxPasskeyID)
	case len(aaguid) != want || byte(e.Arg)&^(PasskeyBackupEligible|PasskeyBackedUp) != 0 || !pk && e.Arg != 0:
		return errors.New("a passkey has an id, a 16-byte AAGUID and only the BE and BS flags; a device key has none")
	case pk && s.pass[string(id)].Key != "":
		return errors.New("the passkey id is bound already")
	}
	b := &binding{p: p, adm: h, live: true, exp: e.Expires}
	if pk {
		b.pass = &Passkey{Key: string(key), AAGUID: [16]byte(aaguid), Flags: byte(e.Arg), Root: e.Arg >> 8}
		if err := s.auth.Admit(*b.pass); err != nil {
			return err
		}
	}
	k := s.keys.of(key)
	s.creds[k] = b
	if s.dirty.who != nil {
		p.addCred(k)
	}
	putBytes(s.dirty.creds, key)
	if pk {
		s.pass[string(id)] = *b.pass
		putBytes(s.dirty.pass, id)
	}
	return nil
}

// invite is the index of the invite whose token hash is h.
func (s *state) invite(h []byte) (int, bool) {
	if len(h) != sha256.Size {
		return -1, false
	}
	i, ok := s.inv[[32]byte(h)]
	return i, ok
}

// LogV2 is a network's binary membership log. Appending is serialized; reading the
// snapshot is not. Entries are kept as the bytes they arrived in.
type LogV2 struct {
	mu      sync.Mutex
	methods map[string]RoleSet // the roles each method needs; a method it does not name is denied
	network string
	ca      []byte // the CA key the log was opened with, nil to take the genesis's
	dom     *domainV2
	ents    entries
	head    [32]byte
	st      state
	snap    atomic.Pointer[Snapshot]
	changed atomic.Pointer[func()]
	trust   atomic.Pointer[Trust]
	skipped int // the entries the last load took on trust
	cp      atomic.Pointer[Checkpoint]
	started int // the entries the last load took from a state checkpoint, 0 for none

	signed   atomic.Pointer[Checkpoint] // the signed checkpoint the next Restore may start from
	onSigned func(Checkpoint)           // told of each CA-signed checkpoint this log takes
	reader   uint64                     // test hook: see state.reader
	maxKind  byte                       // test hook: see state.maxKind
	lastCP   uint64                     // the entry count just after the last CA-signed checkpoint entry taken; 0 for none
}

// Trust is what this node itself verified: the log's first N entries, whose last hashes to
// Head. Head binds the whole prefix, since every entry carries the hash of the one before.
type Trust struct {
	N    uint64
	Head [32]byte
}

// TrustNext makes the next Restore skip the signature check of the entries t covers, when
// the restored log's entry N-1 hashes to t.Head; any other log is checked in full. Every
// entry is still parsed, chained and applied with its role checks, and a trusted load that
// fails is rerun in full, so trust never changes the answer. The next Restore clears it;
// nil clears it now.
func (l *LogV2) TrustNext(t *Trust) { l.trust.Store(t) }

// CheckpointNext makes the next Restore start from c, a state checkpoint, instead of
// applying the entries it covers. It is used only when the trust set by TrustNext covers
// c.N entries, entry c.N-1 hashes to c.Head and the body's sum and every field decode; any
// other checkpoint is ignored and the entries are applied, so a checkpoint never changes
// the answer. The next Restore clears it; nil clears it now.
func (l *LogV2) CheckpointNext(c *Checkpoint) { l.cp.Store(c) }

// SignedNext makes the next Restore start from c, the state a CA-signed KindCheckpoint
// entry commits to, when this log knows its CA key. Unlike CheckpointNext it needs no
// trust: the CA's signature over the entry, the entry's hash of the entry before it and
// the chain of the entries before that bind c's state to the log. Any c that does not
// fit is ignored and the entries are applied. The next Restore clears it; nil clears it now.
func (l *LogV2) SignedNext(c *Checkpoint) { l.signed.Store(c) }

// OnSigned sets f, called under the log's lock with the state each CA-signed KindCheckpoint
// entry committed to, as the entry is appended. Entries loaded or restored do not call it.
// Set it before the log is used.
func (l *LogV2) OnSigned(f func(Checkpoint)) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.onSigned = f
}

// CheckpointDraft is the entry that commits the group to the log's state now: a
// KindCheckpoint whose F0 is the SHA-256 of the state's encoding, and that encoding. Seal
// it with the CA's key (Add). The entry lands at c.N unless another entry gets there
// first; then the state is stale and the caller asks again.
func (l *LogV2) CheckpointDraft() (Draft, Checkpoint) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.checkpointDraft()
}

// checkpointDraft is CheckpointDraft's work; the caller holds the lock.
func (l *LogV2) checkpointDraft() (Draft, Checkpoint) {
	c := sealCheckpoint(uint64(l.ents.len()), l.head, l.st.encode())
	sum := sha256.Sum256(c.Raw[checkpointHdr:])
	return Draft{Kind: KindCheckpoint, F: [][]byte{sum[:]}}, c
}

// CheckpointUnsigned is CheckpointDraft's entry as bytes ready to sign, with its index, the
// previous entry's hash, its time and the CA's key as the signer, so the CA's key can sign
// it on another machine (SignOffline) and the group take the result (Group.CommitSigned).
// It needs the log's genesis, which names the CA key. The entry is stale once another one lands first.
func (l *LogV2) CheckpointUnsigned() ([]byte, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	d, _ := l.checkpointDraft()
	return l.unsigned(l.st.ca, d)
}

// Unsigned is d as an entry at the log's next index, as bytes ready to sign by signer, a
// tagged key: the same offline step as CheckpointUnsigned for the other entries a key that
// is kept off the gateway writes (SignOffline takes a checkpoint, a delegation and a rekey
// proof). It is stale once another entry lands first.
func (l *LogV2) Unsigned(signer []byte, d Draft) ([]byte, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.unsigned(signer, d)
}

// unsigned is Unsigned's work; the caller holds the lock.
func (l *LogV2) unsigned(signer []byte, d Draft) ([]byte, error) {
	if len(l.st.ca) == 0 {
		return nil, errors.New("p2p: the log has no genesis, so no CA key")
	}
	if len(signer) == 0 {
		return nil, errors.New("p2p: no signer")
	}
	d.Time = max(uint64(time.Now().Unix()), l.st.time)
	return l.dom.body(signer, uint64(l.ents.len()), l.head, d)
}

// OfflineKinds are the entry kinds SignOffline signs: the three a key kept off the gateway
// writes.
var OfflineKinds = []byte{KindCheckpoint, KindDelegate, KindRekeyProof}

// SignOffline signs body, an Unsigned or CheckpointUnsigned answer, with key, for the log of
// network, and answers the entry. It signs nothing but an entry of an OfflineKinds kind
// made for key as the signer.
func SignOffline(network string, key crypto.Signer, body []byte) ([]byte, error) {
	signer, err := KeyV2(key)
	if err != nil {
		return nil, err
	}
	if len(body) <= hdrLen || body[0] != 2 || !slices.Contains(OfflineKinds, body[1]) || !bytes.HasSuffix(body, signer) {
		return nil, fmt.Errorf("%w: not a checkpoint, delegation or rekey proof draft for this key", ErrBadEntry)
	}
	sig, err := sign(key, signer[0], newDomainV2(network).digest(body))
	if err != nil {
		return nil, err
	}
	return append(bytes.Clone(body), sig...), nil
}

// CheckpointAge is how many entries the log took since its last CA-signed checkpoint entry,
// or all of them when it took none (a log started from a marker or a state checkpoint knows
// no earlier one). A scheduler that holds the CA key issues the next checkpoint when this
// reaches its interval.
func (l *LogV2) CheckpointAge() uint64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return uint64(l.ents.len()) - l.lastCP
}

// Started is how many entries the last Restore took from a state checkpoint and did not
// apply; 0 when it applied every entry.
func (l *LogV2) Started() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.started
}

// NewLogV2 is an empty log of network. ca is the tagged CA key the genesis must carry, or
// nil to take the first genesis's; methods names the roles each method needs and is never
// changed after.
func NewLogV2(network string, ca []byte, methods map[string]RoleSet) *LogV2 {
	return &LogV2{methods: maps.Clone(methods), network: network, ca: ca, dom: newDomainV2(network), st: state{
		network: network, ca: ca, admins: map[string]flips{}, who: map[string]*principal{}, peers: map[peer.ID]*binding{},
		creds: map[string]*binding{}, idle: map[string]uint64{}, inv: map[[32]byte]int{}, pass: map[string]Passkey{},
	}}
}

// pretend makes the log read as an older node: reader is the version it claims and maxKind
// the highest kind it knows, 0 for the real ones. For tests; call it on an empty log.
func (l *LogV2) pretend(reader uint64, maxKind byte) {
	l.reader, l.maxKind = reader, maxKind
	l.st.reader, l.st.maxKind = reader, maxKind
}

// Snapshot is the current authorization snapshot, nil while the log is empty.
func (l *LogV2) Snapshot() *Snapshot { return l.snap.Load() }

// OnChange makes f run after every new snapshot is published, replacing the f before; nil
// removes it. f runs with the log locked, so it must not block or call the log.
func (l *LogV2) OnChange(f func()) {
	if f == nil {
		l.changed.Store(nil)
		return
	}
	l.changed.Store(&f)
}

// publish makes s the current snapshot and tells the OnChange hook.
func (l *LogV2) publish(s *Snapshot) {
	warnWeakSet(l.network, l.snap.Load(), s)
	l.snap.Store(s)
	if f := l.changed.Load(); f != nil {
		(*f)()
	}
}

// Authorize is Snapshot().Authorize: lock-free, allocation-free, default deny.
func (l *LogV2) Authorize(id peer.ID, method string) bool { return l.snap.Load().Authorize(id, method) }

// Spill moves the log's raw entries into a file at path, so the heap keeps only where each
// entry starts, and every entry from then on is written there too (RFC 0014, "Raw entries
// on disk"). The file is this node's own cache: a start empties it, and a restore or a
// replay fills it again. Call it before Raft replays into the log. Close releases it.
func (l *LogV2) Spill(path string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.ents.spill(path)
}

// Close reads the entries back into memory and closes the file Spill opened, so the log
// stays usable. It does nothing for a log that holds its entries in memory.
func (l *LogV2) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.ents.unspill()
}

// Network is the name of the network the log belongs to.
func (l *LogV2) Network() string { return l.network }

// Len is the number of entries.
func (l *LogV2) Len() uint64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return uint64(l.ents.len())
}

// Trusted is how many entries the last Restore took on this node's own earlier check,
// without checking their signatures again; 0 after a full check.
func (l *LogV2) Trusted() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.skipped
}

// Head is the hash of the last entry, zero for an empty log.
func (l *LogV2) Head() [32]byte {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.head
}

// HeadAt is the head after the first n entries, and false when the log is shorter.
func (l *LogV2) HeadAt(n uint64) (h [32]byte, ok bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	switch {
	case n > uint64(l.ents.len()):
		return h, false
	case n == uint64(l.ents.len()):
		return l.head, true
	case n > 0:
		raw, err := l.ents.at(int(n - 1))
		if err != nil {
			return h, false
		}
		return sha256.Sum256(raw), true
	}
	return h, true
}

// Fingerprint is the hash of the genesis entry in hex, "" while the log is empty: the
// network's identity, the same definition as Log.Fingerprint.
func (l *LogV2) Fingerprint() string {
	h, ok := l.HeadAt(1)
	if !ok {
		return ""
	}
	return hex.EncodeToString(h[:])
}

// Since is the entries from index n on, nil when there are none, or when a spilled log's
// file cannot be read. The caller must not change them.
func (l *LogV2) Since(n uint64) [][]byte {
	l.mu.Lock()
	defer l.mu.Unlock()
	raws, err := l.ents.from(int(min(n, uint64(l.ents.len()))))
	if err != nil {
		slog.Error("p2p: reading the log's entries", "network", l.network, "err", err)
	}
	return raws
}

// Append adds raw when it is the next entry and checks, with the contract of Log.Append:
// false and no error for one already held, ErrFork for a different signed one at a held
// index, ErrGap past the next index, ErrBadEntry for one that fails a check. The log keeps
// raw; the caller must not change it.
func (l *LogV2) Append(raw []byte) (bool, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.append(raw)
}

func (l *LogV2) append(raw []byte) (bool, error) {
	e, err := ParseV2(raw)
	if err != nil {
		return false, fmt.Errorf("%w: %w", ErrBadEntry, err)
	}
	n := uint64(l.ents.len())
	switch {
	case e.Index < n:
		held, err := l.ents.at(int(e.Index))
		if err != nil {
			return false, err
		}
		if bytes.Equal(raw, held) {
			return false, nil
		}
		// A fork is judged by our own timeline; classify holds the rule.
		var prev, h string
		if e.Index > 0 {
			p, err := l.ents.at(int(e.Index - 1))
			if err != nil {
				return false, err
			}
			sum := sha256.Sum256(p)
			h = string(sum[:])
		}
		prev = string(e.Prev)
		switch classify(l.dom.verify(e) == nil, sameBranch(e.Index, prev, h), l.st.admins[string(e.Signer)].at(e.Index)) {
		case classDiverged:
			return false, fmt.Errorf("%w: entry %d", ErrDiverged, e.Index)
		case classBad:
			return false, fmt.Errorf("%w: entry %d differs from ours and is not signed by an admin", ErrBadEntry, e.Index)
		}
		return false, fmt.Errorf("%w: entry %d", ErrFork, e.Index)
	case e.Index > n:
		return false, fmt.Errorf("%w: got %d, want %d", ErrGap, e.Index, n)
	}
	if err := l.dom.verify(e); err != nil {
		return false, fmt.Errorf("%w %d: %w", ErrBadEntry, e.Index, err)
	}
	var signed *Checkpoint
	if l.onSigned != nil && e.Kind == KindCheckpoint && e.N > 0 && l.ca != nil && bytes.Equal(e.Signer, l.st.ca) {
		// The state before this entry is what its F0 commits to.
		if c := sealCheckpoint(e.Index, l.head, l.st.encode()); sha256.Sum256(c.Raw[checkpointHdr:]) == [32]byte(e.F[0]) {
			signed = &c
		}
	}
	if err := l.take(e, sha256.Sum256(raw)); err != nil {
		return false, err
	}
	l.publish(l.st.snapshot(l.methods))
	if signed != nil {
		l.onSigned(*signed)
	}
	return true, nil
}

// take chains and applies a verified entry. The caller holds the lock.
func (l *LogV2) take(e EntryV2, h [32]byte) error {
	if !bytes.Equal(e.Prev, l.head[:]) {
		return fmt.Errorf("%w %d: prev does not match", ErrBadEntry, e.Index)
	}
	if err := l.ents.add(e.Raw); err != nil {
		return fmt.Errorf("p2p: keeping entry %d: %w", e.Index, err)
	}
	if err := l.st.apply(e, h); err != nil {
		l.ents.pop()
		return fmt.Errorf("%w %d: %w", ErrBadEntry, e.Index, err)
	}
	l.st.time = e.Time
	l.head = h
	if e.Kind == KindCheckpoint && e.N > 0 && l.ca != nil && bytes.Equal(e.Signer, l.st.ca) {
		l.lastCP = e.Index + 1
	}
	return nil
}

// SnapshotAt is the snapshot the log had at at: the entries made at or before at, applied
// in order, so a peer revoked later is still live in it. It replays held entries, which were
// verified when they came in, so it checks no signature. Entry times never go back, so the
// replay stops at the first later entry. Nil when no entry is that old.
func (l *LogV2) SnapshotAt(at time.Time) *Snapshot {
	l.mu.Lock()
	raws, err := l.ents.from(0)
	l.mu.Unlock()
	if err != nil {
		return nil
	}
	past := NewLogV2(l.network, l.ca, l.methods)
	past.pretend(l.reader, l.maxKind)
	for _, raw := range raws {
		e, err := ParseV2(raw)
		if err != nil || at.Unix() < 0 || e.Time > uint64(at.Unix()) {
			break
		}
		if past.take(e, sha256.Sum256(raw)) != nil {
			return nil
		}
	}
	if past.ents.len() == 0 {
		return nil
	}
	return past.st.snapshot(past.methods)
}

// Add signs d as the next entry with key and appends it, filling index, prev, signer and,
// when zero, the time. The lock spans the signing, so concurrent Adds chain one after
// another, and the log's one digest is never shared.
func (l *LogV2) Add(key crypto.Signer, d Draft) ([]byte, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	raw, err := l.seal(key, d)
	if err != nil {
		return nil, err
	}
	_, err = l.append(raw)
	return bytes.Clone(raw), err
}

// Seal signs d as the next entry, as Add does, without appending it: for a log that only
// takes entries through consensus, which proposes the result.
func (l *LogV2) Seal(key crypto.Signer, d Draft) ([]byte, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.seal(key, d)
}

// seal is Add's signing; a zero time is now, or the last entry's when that is later. The
// caller holds the lock.
func (l *LogV2) seal(key crypto.Signer, d Draft) ([]byte, error) {
	if d.Time == 0 {
		d.Time = max(uint64(time.Now().Unix()), l.st.time)
	}
	return l.dom.seal(key, uint64(l.ents.len()), l.head, d)
}

// LoadLogV2 reads a log file of u32-length-framed entries and checks every one. The
// signatures, the slow part, are verified on every core; applying stays in order. A
// missing file is an empty log.
func LoadLogV2(path, network string, ca []byte, methods map[string]RoleSet) (*LogV2, error) {
	l := NewLogV2(network, ca, methods)
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return l, nil
	}
	if err != nil {
		return nil, err
	}
	if err := l.load(b, nil, nil); err != nil {
		return nil, fmt.Errorf("p2p: %s: %w", path, err)
	}
	return l, nil
}

// loadBlock is how many entries a worker checks at a time.
const loadBlock = 256

// checked is a block of entries a worker parsed and verified: the first n, with their
// hashes, then err for the entry that failed, if one did.
type checked struct {
	ents   []EntryV2
	hashes [][32]byte
	n      int
	err    error
}

// load checks and applies b's entries. Workers parse, verify and hash blocks of entries
// on every core while this goroutine applies the finished blocks in order, so applying
// overlaps verifying. Each entry is parsed once. At most two blocks a worker are in
// flight, so memory stays bounded however long the log is. The first bad entry in log
// order is the error. When t covers a prefix of b (see Trust), that prefix's signatures
// are not checked again.
func (l *LogV2) load(b []byte, t *Trust, cp *Checkpoint) error {
	n := 0
	for rest := b; len(rest) > 0; n++ {
		var err error
		if _, rest, err = NextFrame(rest, maxEntry); err != nil {
			return err
		}
	}
	raws := make([][]byte, n)
	for i := range raws {
		raws[i], b, _ = NextFrame(b, maxEntry)
	}
	// The log keeps this array: take appends each entry's Raw, which is raws[i] itself, at i.
	// A worker reads only its own block, and i is written only after its block is received.
	l.ents.mem = raws[:0]
	skip := 0
	if t != nil && t.N > 0 && t.N <= uint64(len(raws)) && sha256.Sum256(raws[t.N-1]) == t.Head {
		skip = int(t.N)
	}
	l.skipped = skip
	// A state checkpoint inside the trusted prefix replaces applying that prefix: the state
	// is decoded, the chain resumes at its head, and only the entries after it are parsed.
	from := 0
	if cp != nil && skip > 0 && cp.N > 0 && cp.N <= uint64(skip) && sha256.Sum256(raws[cp.N-1]) == cp.Head {
		if c, body, err := ParseCheckpoint(cp.Raw); err == nil && c.N == cp.N && c.Head == cp.Head {
			if st, err := decodeState(body, l.network, l.ca); err == nil {
				l.st, l.head, from = *st, cp.Head, int(cp.N)
				l.st.reader, l.st.maxKind = l.reader, l.maxKind
				l.ents.mem = raws[:from]
				l.started = from
			}
		}
	}
	if sc := l.signed.Load(); from == 0 && sc != nil {
		if st := l.startSigned(raws, sc); st != nil {
			l.st, l.head, from = *st, sc.Head, int(sc.N)
			l.st.reader, l.st.maxKind = l.reader, l.maxKind
			l.ents.mem = raws[:from]
			l.started = from
		}
	}
	blocks := (len(raws) - from + loadBlock - 1) / loadBlock
	workers := min(runtime.GOMAXPROCS(0), blocks)
	free := make(chan *checked, 2*workers)
	for range cap(free) {
		free <- &checked{ents: make([]EntryV2, loadBlock), hashes: make([][32]byte, loadBlock)}
	}
	out := make([]chan *checked, blocks)
	for k := range out {
		out[k] = make(chan *checked, 1)
	}
	quit := make(chan struct{})
	var next atomic.Int64
	var wg sync.WaitGroup
	defer wg.Wait()
	defer close(quit)
	for range workers {
		wg.Go(func() {
			dom := newDomainV2(l.network)
			for {
				var c *checked
				select {
				case c = <-free:
				case <-quit:
					return
				}
				k := int(next.Add(1) - 1)
				if k >= blocks {
					return
				}
				lo := from + k*loadBlock
				c.n, c.err = 0, nil
				for _, raw := range raws[lo:min(lo+loadBlock, len(raws))] {
					e, err := ParseV2(raw)
					if err == nil && lo+c.n >= skip {
						err = dom.verify(e)
					}
					if err != nil {
						c.err = fmt.Errorf("%w %d: %w", ErrBadEntry, lo+c.n, err)
						break
					}
					e.strong = e.keyMark()
					c.ents[c.n], c.hashes[c.n] = e, sha256.Sum256(raw)
					c.n++
				}
				out[k] <- c
			}
		})
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	for k := range blocks {
		c := <-out[k]
		for j, e := range c.ents[:c.n] {
			if e.Index != uint64(l.ents.len()) {
				return fmt.Errorf("%w: got %d, want %d", ErrGap, e.Index, l.ents.len())
			}
			if err := l.take(e, c.hashes[j]); err != nil {
				return err
			}
		}
		if c.err != nil {
			return c.err
		}
		free <- c
	}
	if len(raws) > 0 {
		l.publish(l.st.snapshot(l.methods))
	}
	return nil
}

// startSigned is the state c commits to, or nil when c does not fit raws: c must name the
// entry at its N, which must be a KindCheckpoint signed by this log's CA key, carry the
// body's sum and chain to c's head, and the entries before it must chain, each carrying
// the hash of the one before. No other signature is checked here; the entries from N on are
// checked by load as any entry is.
func (l *LogV2) startSigned(raws [][]byte, c *Checkpoint) *state {
	if l.ca == nil || c.N == 0 || c.N >= uint64(len(raws)) {
		return nil
	}
	cc, body, err := ParseCheckpoint(c.Raw)
	if err != nil || cc.N != c.N || cc.Head != c.Head {
		return nil
	}
	e, err := ParseV2(raws[c.N])
	sum := sha256.Sum256(body)
	if err != nil || e.Kind != KindCheckpoint || e.N == 0 ||
		!bytes.Equal(e.F[0], sum[:]) || !bytes.Equal(e.Prev, c.Head[:]) {
		return nil
	}
	var prev [32]byte
	for i, raw := range raws[:c.N] {
		p, err := ParseV2(raw)
		if err != nil || p.Index != uint64(i) || (i > 0 && !bytes.Equal(p.Prev, prev[:])) {
			return nil
		}
		prev = sha256.Sum256(raw)
	}
	if prev != c.Head {
		return nil
	}
	st, err := decodeState(body, l.network, l.ca)
	// The checkpoint is signed by the CA in force at N, which the state it commits to names:
	// after a rekey that is not the genesis's.
	if err != nil || !bytes.Equal(e.Signer, st.ca) || l.dom.verify(e) != nil {
		return nil
	}
	return st
}

// Save writes the log to path, one u32-length-framed entry after another.
func (l *LogV2) Save(path string) error {
	b, _, _, err := l.encode(false)
	if err != nil {
		return err
	}
	return writeFile(path, b)
}

// Encode is the log in its file form, one u32-length-framed entry after another; nil when
// a spilled log's file cannot be read.
func (l *LogV2) Encode() []byte {
	b, _, _, _ := l.encode(false)
	return b
}

// EncodeAll is the log in its file form with what it covers and the state checkpoint of
// the same entries, which costs one encode of the state, taken under one lock. Every entry
// the log holds was verified by this node when it was appended or loaded. The error is a
// spilled log's file that cannot be read.
func (l *LogV2) EncodeAll() ([]byte, Trust, Checkpoint, error) { return l.encode(true) }

func (l *LogV2) encode(state bool) ([]byte, Trust, Checkpoint, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	buf, err := l.ents.framed()
	if err != nil {
		return nil, Trust{}, Checkpoint{}, err
	}
	n := uint64(l.ents.len())
	var cp Checkpoint
	if state && n > 0 {
		cp = sealCheckpoint(n, l.head, l.st.encode())
	}
	return buf, Trust{N: n, Head: l.head}, cp, nil
}

// Restore replaces the log with b, a log in its file form, checked as LoadLogV2 checks a
// file. On an error the log is unchanged. The log keeps b; the caller must not change it.
func (l *LogV2) Restore(b []byte) error {
	n := NewLogV2(l.network, l.ca, l.methods)
	n.pretend(l.reader, l.maxKind)
	n.signed.Store(l.signed.Swap(nil))
	err := n.load(b, l.trust.Swap(nil), l.cp.Swap(nil))
	if err != nil && (n.skipped > 0 || n.started > 0) {
		n = NewLogV2(l.network, l.ca, l.methods)
		n.pretend(l.reader, l.maxKind)
		err = n.load(b, nil, nil)
	}
	if err != nil {
		return err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if err := l.ents.replace(n.ents.mem, b); err != nil {
		return err
	}
	l.head, l.st, l.skipped, l.started, l.lastCP = n.head, n.st, n.skipped, n.started, n.lastCP
	l.publish(n.snap.Load())
	return nil
}
