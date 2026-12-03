package p2p

import (
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/libp2p/go-libp2p/core/peer"
)

// A state checkpoint is the log's authorization state after its first N entries, in a
// canonical byte form, so a restart can start from it and apply only the entries after N
// (RFC 0014, "A state checkpoint"). It holds no entry and no trust of its own: it is used
// only for a prefix this node already verified (Trust), only when entry N-1 of the log it
// restores into hashes to its head, and only when its body hashes to its sum. Anything else
// falls back to a full apply.
//
// Layout: tag(4) version(1) N(8) head(32) sum(32) body. sum is the SHA-256 of the body.

const (
	checkpointTag     = "ahCP"
	checkpointVersion = 2
	checkpointHdr     = len(checkpointTag) + 1 + 8 + 32 + sha256.Size
)

// ErrCheckpoint is the refusal of a checkpoint that does not fit the log it restores into.
var ErrCheckpoint = errors.New("p2p: the checkpoint does not fit the log")

// Checkpoint is the encoded state after N entries; Head is the hash of entry N-1.
type Checkpoint struct {
	N    uint64
	Head [32]byte
	Raw  []byte // the whole encoding, header and body
}

// cpw writes the canonical form: unsigned varints, and bytes as a length then the bytes.
type cpw struct{ b []byte }

func (w *cpw) u(v uint64)  { w.b = binary.AppendUvarint(w.b, v) }
func (w *cpw) i(v int64)   { w.b = binary.AppendVarint(w.b, v) }
func (w *cpw) bs(v []byte) { w.u(uint64(len(v))); w.b = append(w.b, v...) }
func (w *cpw) s(v string)  { w.u(uint64(len(v))); w.b = append(w.b, v...) }
func (w *cpw) h(v [32]byte) {
	w.b = append(w.b, v[:]...)
}
func (w *cpw) t(v bool) {
	if v {
		w.b = append(w.b, 1)
	} else {
		w.b = append(w.b, 0)
	}
}

// cpr reads it; the first error sticks and every later read returns zero.
type cpr struct {
	b   []byte
	err error
}

var errShort = errors.New("the checkpoint is cut short")

func (r *cpr) fail(err error) {
	if r.err == nil {
		r.err = err
	}
	r.b = nil
}

func (r *cpr) u() uint64 {
	v, n := binary.Uvarint(r.b)
	if n <= 0 {
		r.fail(errShort)
		return 0
	}
	r.b = r.b[n:]
	return v
}

func (r *cpr) i() int64 {
	v, n := binary.Varint(r.b)
	if n <= 0 {
		r.fail(errShort)
		return 0
	}
	r.b = r.b[n:]
	return v
}

// n reads a count of items that each take at least one byte, so a count beyond what is
// left is refused before anything is allocated for it.
func (r *cpr) n() int {
	v := r.u()
	if v > uint64(len(r.b)) {
		r.fail(errShort)
		return 0
	}
	return int(v)
}

func (r *cpr) bs() []byte {
	n := r.n()
	v := r.b[:n:n]
	r.b = r.b[n:]
	if n == 0 {
		return nil
	}
	return slices.Clone(v)
}

func (r *cpr) s() string { return string(r.bs()) }

func (r *cpr) h() (v [32]byte) {
	if len(r.b) < 32 {
		r.fail(errShort)
		return
	}
	copy(v[:], r.b)
	r.b = r.b[32:]
	return
}

func (r *cpr) t() bool {
	if len(r.b) < 1 {
		r.fail(errShort)
		return false
	}
	v := r.b[0]
	r.b = r.b[1:]
	if v > 1 {
		r.fail(errors.New("a flag is neither 0 nor 1"))
	}
	return v == 1
}

func sortedKeys[K ~string, V any](m map[K]V) []K { return slices.Sorted(maps.Keys(m)) }

// encode is the state in its canonical form: maps in key order, principals numbered by
// first use. Anything derived from the entries alone and rebuilt by the first snapshot (the
// snapshot itself, the dirty marks and the back references of a principal) is left out.
func (s *state) encode() []byte {
	w := &cpw{b: make([]byte, 0, 1<<16)}
	w.s(s.network)
	w.bs(s.ca)
	w.bs(s.guardians)
	w.u(uint64(s.threshold))
	w.u(s.cert.Epoch)
	w.i(s.cert.NotAfter)
	w.bs(s.cert.Network)
	w.bs(s.cert.Keys)
	w.bs(s.cert.Body)
	w.t(s.certStale)
	w.u(uint64(len(s.admins)))
	for _, k := range sortedKeys(s.admins) {
		w.s(k)
		w.u(uint64(len(s.admins[k])))
		for _, v := range s.admins[k] {
			w.u(v)
		}
	}
	// Principals are numbered as they are first met, walking who, peers and creds in key
	// order. A principal a revoke replaced is reached only through its old bindings.
	ids := map[*principal]int{}
	var order []*principal
	id := func(p *principal) int {
		n, ok := ids[p]
		if !ok {
			n = len(order)
			ids[p] = n
			order = append(order, p)
		}
		return n
	}
	whoKeys := sortedKeys(s.who)
	for _, k := range whoKeys {
		id(s.who[k])
	}
	peerKeys := sortedKeys(s.peers)
	for _, k := range peerKeys {
		id(s.peers[k].p)
	}
	credKeys := sortedKeys(s.creds)
	for _, k := range credKeys {
		id(s.creds[k].p)
	}
	w.u(uint64(len(order)))
	for _, p := range order {
		w.h(p.adm)
		w.t(p.live)
		w.u(uint64(p.roles))
		w.u(uint64(len(p.scopes())))
		for _, g := range sortedKeys(p.scopes()) {
			w.s(g)
			w.u(uint64(p.scopes()[g]))
		}
		w.u(uint64(len(p.grants)))
		for _, g := range p.grants {
			w.h(g.h)
			w.s(g.glob)
			w.u(uint64(g.roles))
		}
		w.u(p.exp)
	}
	w.u(uint64(len(whoKeys)))
	for _, k := range whoKeys {
		w.s(k)
		w.u(uint64(ids[s.who[k]]))
	}
	bind := func(b *binding) {
		w.s(b.p.id)
		w.u(uint64(ids[b.p]))
		w.h(b.adm)
		w.t(b.live)
		w.u(b.exp)
		w.u(uint64(b.transport))
		w.t(b.pass != nil)
		if b.pass != nil {
			w.s(b.pass.Key)
			w.b = append(w.b, b.pass.AAGUID[:]...)
			w.b = append(w.b, b.pass.Flags)
			w.u(b.pass.Root)
		}
	}
	w.u(uint64(len(peerKeys)))
	for _, k := range peerKeys {
		w.s(string(k))
		bind(s.peers[k])
	}
	w.u(uint64(len(credKeys)))
	for _, k := range credKeys {
		w.s(k)
		bind(s.creds[k])
	}
	w.u(uint64(len(s.idle)))
	for _, k := range sortedKeys(s.idle) {
		w.s(k)
		w.u(s.idle[k])
	}
	w.s(s.profile)
	w.u(uint64(s.outage))
	w.u(s.minReader)
	w.u(s.time)
	w.u(uint64(len(s.invites)))
	for _, v := range s.invites {
		w.h(v.Hash)
		w.u(uint64(v.Roles))
		w.s(v.By)
		w.i(v.Created)
		w.i(v.Expires)
		w.s(v.UsedBy)
		w.t(v.Revoked)
	}
	w.u(uint64(len(s.inv)))
	for _, k := range slices.SortedFunc(maps.Keys(s.inv), func(a, b [32]byte) int { return slices.Compare(a[:], b[:]) }) {
		w.h(k)
		w.u(uint64(s.inv[k]))
	}
	w.u(uint64(len(s.pass)))
	for _, k := range sortedKeys(s.pass) {
		v := s.pass[k]
		w.s(k)
		w.s(v.Key)
		w.b = append(w.b, v.AAGUID[:]...)
		w.b = append(w.b, v.Flags)
		w.u(v.Root)
	}
	w.bs(s.auth.AAGUIDs)
	w.t(s.auth.RefuseSynced)
	w.u(uint64(len(s.auth.Roots)))
	for _, v := range s.auth.Roots {
		w.u(v)
	}
	w.u(uint64(len(s.roots)))
	for _, v := range s.roots {
		w.bs(v)
	}
	w.u(uint64(len(s.labels)))
	for _, v := range s.labels {
		w.s(v)
	}
	w.u(uint64(len(s.signedAt)))
	for _, v := range s.signedAt {
		w.i(v)
	}
	w.u(uint64(len(s.quorums)))
	for _, q := range s.quorums {
		w.quorum(q)
	}
	w.i(s.rehearsed)
	// The CA rekey (issue 441): the pin, every CA the log has had, where the last rekey
	// completed, the guardians that opened one since, and the open request.
	w.bs(s.genesisCA)
	w.u(uint64(len(s.cas)))
	for _, c := range s.cas {
		w.bs(c)
	}
	w.u(s.rekeyAt)
	w.u(s.rekeyTime)
	w.u(uint64(len(s.fenced)))
	for _, k := range s.fenced {
		w.bs(k)
	}
	w.bs(s.opened)
	w.t(s.rekey != nil)
	if s.rekey != nil {
		w.quorum(*s.rekey)
	}
	return w.b
}

// decode reads what encode wrote into a state with no snapshot yet; the first snapshot
// rebuilds the rest. The network and the genesis CA, the pin, must be the ones the log was
// opened with; the CA in force may be a later one (a rekey).
func decodeState(b []byte, network string, ca []byte) (*state, error) {
	r := &cpr{b: b}
	s := &state{admins: map[string]flips{}, who: map[string]*principal{}, peers: map[peer.ID]*binding{},
		creds: map[string]*binding{}, idle: map[string]uint64{}, inv: map[[32]byte]int{}, pass: map[string]Passkey{}}
	s.network, s.ca = r.s(), r.bs()
	if r.err == nil && s.network != network {
		return nil, fmt.Errorf("%w: another network or CA", ErrCheckpoint)
	}
	s.guardians = r.bs()
	s.threshold = int(r.u())
	s.cert = Cert{Epoch: r.u(), NotAfter: r.i(), Network: r.bs(), Keys: r.bs(), Body: r.bs()}
	s.certStale = r.t()
	for range r.n() {
		k := r.s()
		vs := make([]uint64, r.n())
		for j := range vs {
			vs[j] = r.u()
		}
		s.admins[k] = vs
	}
	ps := make([]*principal, r.n())
	for i := range ps {
		p := &principal{adm: r.h(), live: r.t(), roles: RoleSet(r.u())}
		if n := r.n(); n > 0 {
			p.more = &extra{scoped: make(map[string]RoleSet, n)}
			for range n {
				g := r.s()
				p.more.scoped[g] = RoleSet(r.u())
			}
		}
		if n := r.n(); n > 0 {
			p.grants = make([]roleGrant, n)
			for j := range p.grants {
				p.grants[j] = roleGrant{h: r.h(), glob: r.s(), roles: RoleSet(r.u())}
			}
		}
		p.exp = r.u()
		ps[i] = p
	}
	pick := func() *principal {
		i := r.u()
		if i >= uint64(len(ps)) {
			r.fail(errors.New("a binding names no principal"))
			return nil
		}
		return ps[i]
	}
	for range r.n() {
		k := s.keys.of(r.bs())
		if p := pick(); p != nil {
			p.id = k
			s.who[k] = p
		}
	}
	bind := func() *binding {
		who := r.s()
		b := &binding{p: pick(), adm: r.h(), live: r.t(), exp: r.u(), transport: RoleSet(r.u())}
		if b.p != nil && b.p.id == "" {
			b.p.id = who // a principal replaced since is held by its bindings only
		}
		if r.t() {
			b.pass = &Passkey{}
			readPasskey(r, b.pass)
		}
		return b
	}
	for range r.n() {
		k := s.keys.of(r.bs())
		s.peers[peer.ID(k)] = bind()
	}
	for range r.n() {
		k := s.keys.of(r.bs())
		s.creds[k] = bind()
	}
	for range r.n() {
		k := r.s()
		s.idle[k] = r.u()
	}
	s.profile = r.s()
	s.outage = byte(r.u())
	s.minReader = r.u()
	s.time = r.u()
	s.invites = make([]Invite, r.n())
	for i := range s.invites {
		s.invites[i] = Invite{Hash: r.h(), Roles: RoleSet(r.u()), By: r.s(), Created: r.i(), Expires: r.i(), UsedBy: r.s(), Revoked: r.t()}
	}
	for range r.n() {
		h := r.h()
		s.inv[h] = int(r.u())
	}
	for range r.n() {
		k := r.s()
		var v Passkey
		readPasskey(r, &v)
		s.pass[k] = v
	}
	s.auth.AAGUIDs = r.bs()
	s.auth.RefuseSynced = r.t()
	if n := r.n(); n > 0 {
		s.auth.Roots = make([]uint64, n)
		for i := range s.auth.Roots {
			s.auth.Roots[i] = r.u()
		}
	}
	if n := r.n(); n > 0 {
		s.roots = make([][]byte, n)
		for i := range s.roots {
			s.roots[i] = r.bs()
		}
	}
	if n := r.n(); n > 0 {
		s.labels = make([]string, n)
		for i := range s.labels {
			s.labels[i] = r.s()
		}
	}
	if n := r.n(); n > 0 {
		s.signedAt = make([]int64, n)
		for i := range s.signedAt {
			s.signedAt[i] = r.i()
		}
	}
	if n := r.n(); n > 0 {
		s.quorums = make([]Quorum, n)
		for i := range s.quorums {
			s.quorums[i] = r.quorum()
		}
	}
	s.rehearsed = r.i()
	s.genesisCA = r.bs()
	if n := r.n(); n > 0 {
		s.cas = make([][]byte, n)
		for i := range s.cas {
			s.cas[i] = r.bs()
		}
	}
	s.rekeyAt, s.rekeyTime = r.u(), r.u()
	if n := r.n(); n > 0 {
		s.fenced = make([][]byte, n)
		for i := range s.fenced {
			s.fenced[i] = r.bs()
		}
	}
	s.opened = r.bs()
	if r.t() {
		q := r.quorum()
		s.rekey = &q
	}
	if r.err == nil && ca != nil && string(s.genesisCA) != string(ca) {
		return nil, fmt.Errorf("%w: another network or CA", ErrCheckpoint)
	}
	if r.err == nil && len(r.b) != 0 {
		r.fail(errors.New("bytes follow the state"))
	}
	if r.err != nil {
		return nil, fmt.Errorf("%w: %w", ErrCheckpoint, r.err)
	}
	return s, nil
}

func readPasskey(r *cpr, p *Passkey) {
	p.Key = r.s()
	if len(r.b) < 17 {
		r.fail(errShort)
		return
	}
	copy(p.AAGUID[:], r.b)
	p.Flags, r.b = r.b[16], r.b[17:]
	p.Root = r.u()
}

// seal wraps an encoded state, taken after n entries whose last hashes to head.
func sealCheckpoint(n uint64, head [32]byte, body []byte) Checkpoint {
	b := make([]byte, 0, checkpointHdr+len(body))
	b = append(b, checkpointTag...)
	b = append(b, checkpointVersion)
	b = binary.BigEndian.AppendUint64(b, n)
	b = append(b, head[:]...)
	sum := sha256.Sum256(body)
	b = append(b, sum[:]...)
	return Checkpoint{N: n, Head: head, Raw: append(b, body...)}
}

// ParseCheckpoint checks the header and the body's sum and returns the checkpoint and its
// body. It does not decode the state.
func ParseCheckpoint(b []byte) (Checkpoint, []byte, error) {
	if len(b) < checkpointHdr || string(b[:len(checkpointTag)]) != checkpointTag || b[len(checkpointTag)] != checkpointVersion {
		return Checkpoint{}, nil, fmt.Errorf("%w: not a checkpoint of this version", ErrCheckpoint)
	}
	o := len(checkpointTag) + 1
	c := Checkpoint{N: binary.BigEndian.Uint64(b[o:]), Raw: b}
	copy(c.Head[:], b[o+8:])
	body := b[checkpointHdr:]
	if sha256.Sum256(body) != [32]byte(b[o+40:checkpointHdr]) {
		return Checkpoint{}, nil, fmt.Errorf("%w: the body does not match its sum", ErrCheckpoint)
	}
	return c, body, nil
}

// quorum writes a request: the open requests and the open rekey share this form.
func (w *cpw) quorum(q Quorum) {
	w.b = append(w.b, q.Kind)
	w.h(q.ID)
	w.bs(q.Keys)
	w.u(uint64(q.K))
	w.u(uint64(len(q.Labels)))
	for _, v := range q.Labels {
		w.s(v)
	}
	w.i(q.Created)
	w.i(q.Expires)
	w.bs(q.Signers)
	w.u(uint64(len(q.Times)))
	for _, v := range q.Times {
		w.i(v)
	}
	w.t(q.Proof)
	w.t(q.ByGuardian)
}

// quorum reads a request as cpw.quorum wrote it.
func (r *cpr) quorum() Quorum {
	var q Quorum
	if len(r.b) < 1 {
		r.fail(errShort)
		return q
	}
	q.Kind, r.b = r.b[0], r.b[1:]
	q.ID, q.Keys, q.K = r.h(), r.bs(), int(r.u())
	if n := r.n(); n > 0 {
		q.Labels = make([]string, n)
		for j := range q.Labels {
			q.Labels[j] = r.s()
		}
	}
	q.Created, q.Expires, q.Signers = r.i(), r.i(), r.bs()
	if n := r.n(); n > 0 {
		q.Times = make([]int64, n)
		for j := range q.Times {
			q.Times[j] = r.i()
		}
	}
	q.Proof, q.ByGuardian = r.t(), r.t()
	return q
}
