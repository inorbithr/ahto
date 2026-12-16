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
	checkpointVersion = 5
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

// raw is the next bytes, not copied: for keys the state copies into its own.
func (r *cpr) raw() []byte {
	n := r.n()
	v := r.b[:n:n]
	r.b = r.b[n:]
	return v
}

func (r *cpr) bs() []byte {
	v := r.raw()
	if len(v) == 0 {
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
// first use. Anything rebuilt on decode (the snapshot, a principal's gen, the shared
// layers) is left out.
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
	ids := map[uint32]int{}
	var order []principal
	id := func(p principal, _ bool) {
		if _, ok := ids[p.gen]; !ok {
			ids[p.gen] = len(order)
			order = append(order, p)
		}
	}
	for _, g := range inOrder(s.who) {
		id(s.gens.get(g))
	}
	for _, b := range inOrder(s.peers) {
		id(s.gens.get(b.gen))
	}
	for _, b := range inOrder(s.creds) {
		id(s.gens.get(b.gen))
	}
	w.u(uint64(len(order)))
	for _, p := range order {
		w.h(p.adm)
		w.t(p.live)
		w.u(uint64(p.roles))
		var scoped []Scope
		if p.scoped != nil {
			scoped = *p.scoped
		}
		w.u(uint64(len(scoped)))
		for _, g := range scoped {
			w.s(g.Glob)
			w.u(uint64(g.Roles))
		}
		w.u(uint64(len(p.grants)))
		for _, g := range p.grants {
			w.h(g.h)
			w.s(g.glob)
			w.u(uint64(g.roles))
			w.u(g.exp)
		}
		w.u(p.exp)
	}
	w.u(uint64(s.who.len()))
	for k, g := range inOrder(s.who) {
		w.s(k)
		w.u(uint64(ids[g]))
	}
	bind := func(b binding) {
		w.s(s.of(b).who)
		w.u(uint64(ids[b.gen]))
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
	w.u(uint64(s.peers.len()))
	for k, b := range inOrder(s.peers) {
		w.s(string(k))
		bind(b)
	}
	w.u(uint64(s.creds.len()))
	for k, b := range inOrder(s.creds) {
		w.s(k)
		bind(b)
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
	w.u(uint64(s.nInv))
	for i := range s.nInv {
		v, _ := s.invites.get(i)
		w.h(v.Hash)
		w.u(uint64(v.Roles))
		w.s(v.By)
		w.i(v.Created)
		w.i(v.Expires)
		w.s(v.UsedBy)
		w.t(v.Revoked)
	}
	var inv [][32]byte
	for k := range s.inv.all() {
		inv = append(inv, k)
	}
	slices.SortFunc(inv, func(a, b [32]byte) int { return slices.Compare(a[:], b[:]) })
	w.u(uint64(len(inv)))
	for _, k := range inv {
		v, _ := s.inv.get(k)
		w.h(k)
		w.u(uint64(v))
	}
	w.u(uint64(s.pass.len()))
	for k, v := range inOrder(s.pass) {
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
	// The trailer is written only when a holder set or sign-in state exists, so the bytes of
	// every other state are unchanged: one flag byte, bit 0 the co-sign state (atlas/rfc/0050;
	// version 4 added the used signed requests and an action's executor), bit 1 the sign-in
	// state (atlas/rfc/0059; version 5). An older version is not read: the restore replays the log.
	var flags byte
	if s.holders != nil {
		flags |= 1
	}
	if s.links.len() > 0 || s.susp.len() > 0 || len(s.rules) > 0 || s.limAdmin != 0 || s.limNet != 0 || len(s.rate.net) > 0 {
		flags |= 2
	}
	if flags != 0 {
		w.u(uint64(flags))
	}
	if flags&1 != 0 {
		w.bs(s.holders)
		w.u(uint64(s.holderK))
		w.u(uint64(len(s.holderWho)))
		for _, v := range s.holderWho {
			w.s(v)
		}
		w.u(uint64(len(s.actions)))
		for _, a := range s.actions {
			w.action(a)
		}
		w.u(uint64(len(s.used)))
		for _, u := range s.used {
			w.s(u.Who)
			w.h(u.Digest)
			w.i(u.Expires)
		}
	}
	if flags&2 != 0 {
		s.encodeSSO(w, ids)
	}
	return w.b
}

// decode reads what encode wrote into a state with no snapshot yet; the first snapshot
// rebuilds the rest. The network and the genesis CA, the pin, must be the ones the log was
// opened with; the CA in force may be a later one (a rekey).
func decodeState(b []byte, network string, ca []byte) (*state, error) {
	r := &cpr{b: b}
	st := newState()
	s := &st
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
	ps, grants := make([]principal, r.n()), &grantArena{}
	for i := range ps {
		p := principal{adm: r.h(), live: r.t(), roles: RoleSet(r.u()), gen: uint32(i + 1)} //nolint:gosec // fewer than the bytes read
		if n := r.n(); n > 0 {
			l := make([]Scope, n)
			for j := range l {
				l[j] = Scope{Glob: r.s(), Roles: RoleSet(r.u())}
				if j > 0 && l[j-1].Glob >= l[j].Glob {
					r.fail(errOrder)
				}
			}
			p.scoped = &l
		}
		if n := r.n(); n > 0 {
			p.grants = grants.take(n)
			for j := range p.grants {
				p.grants[j] = roleGrant{h: r.h(), glob: r.s(), roles: RoleSet(r.u()), exp: r.u()}
				p.timed = p.timed || p.grants[j].exp != 0
			}
		}
		p.exp = r.u()
		ps[i] = p
	}
	s.gen = uint32(len(ps)) //nolint:gosec // as above
	pick := func() int {
		i := r.u()
		if i >= uint64(len(ps)) {
			r.fail(errors.New("a binding names no principal"))
			return -1
		}
		return int(i)
	}
	// The key each principal is under in who. A principal under none is one a revoke
	// replaced: its key is the one its bindings name.
	who := strs[string, uint32](r.n(), 0)
	for range cap(who.vals) {
		k := s.keys.of(r.raw())
		if i := pick(); i >= 0 {
			if ps[i].who != "" {
				r.fail(errors.New("a principal is under two keys"))
			}
			ps[i].who = k
			appendSorted(r, who, k, ps[i].gen)
		}
	}
	s.who.base = who.seal()
	// bind reads a binding and the bytes of the key it is under. Its own key is the one its
	// principal is under, as a workload's peer id is.
	bind := func() (key []byte, b binding) {
		key = r.raw()
		wb, i := r.raw(), pick()
		if i >= 0 {
			b.gen = ps[i].gen
			switch {
			case ps[i].who == "":
				ps[i].who = s.keys.of(wb)
			case ps[i].who != string(wb):
				r.fail(errors.New("a binding names another key than its principal"))
			}
		}
		var tr uint64
		b.adm, b.live, b.exp, tr = r.h(), r.t(), r.u(), r.u()
		if tr>>len(Roles) != 0 {
			r.fail(errors.New("a binding's transport roles are not among the roles"))
		}
		b.transport = uint8(tr) //nolint:gosec // checked above
		if r.t() {
			b.pass = &Passkey{}
			readPasskey(r, b.pass)
		}
		return key, b
	}
	peers := strs[peer.ID, binding](r.n(), 0)
	for range cap(peers.vals) {
		k, b := bind()
		appendSorted(r, peers, peer.ID(k), b)
	}
	s.peers.base = peers.seal()
	creds := strs[string, binding](r.n(), 0)
	for range cap(creds.vals) {
		k, b := bind()
		appendSorted(r, creds, string(k), b)
	}
	s.creds.base = creds.seal()
	s.gens.base = slabOf(ps)
	for range r.n() {
		k := r.s()
		s.idle[k] = r.u()
	}
	s.profile = r.s()
	s.outage = byte(r.u())
	s.minReader = r.u()
	s.time = r.u()
	s.nInv = r.n()
	invites := make(mapStore[int, Invite], s.nInv)
	for i := range s.nInv {
		invites[i] = Invite{Hash: r.h(), Roles: RoleSet(r.u()), By: r.s(), Created: r.i(), Expires: r.i(), UsedBy: r.s(), Revoked: r.t()}
	}
	s.invites.base = invites
	n := r.n()
	inv := make(mapStore[[32]byte, int], n)
	for range n {
		h := r.h()
		inv[h] = int(r.u())
	}
	s.inv.base = inv
	pass := strs[string, Passkey](r.n(), 0)
	for range cap(pass.vals) {
		k := r.s()
		var v Passkey
		readPasskey(r, &v)
		appendSorted(r, pass, k, v)
	}
	s.pass.base = pass.seal()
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
	if len(r.b) > 0 && r.err == nil {
		flags := r.u()
		if flags == 0 || flags > 3 {
			r.fail(errors.New("the trailer flags are not 1 to 3"))
		}
		if flags&1 != 0 && r.err == nil {
			s.holders, s.holderK = r.bs(), int(r.u())
			s.holderDigest = holdersDigest(s.holders, uint64(s.holderK))
			if n := r.n(); n > 0 {
				s.holderWho = make([]string, n)
				for i := range s.holderWho {
					s.holderWho[i] = r.s()
				}
			}
			if n := r.n(); n > 0 {
				s.actions = make([]*Action, n)
				for i := range s.actions {
					s.actions[i] = r.action(network, s.holderDigest)
				}
			}
			if n := r.n(); n > 0 {
				s.used = make([]usedRequest, n)
				per := map[string]int{}
				for i := range s.used {
					s.used[i] = usedRequest{Who: r.s(), Digest: r.h(), Expires: r.i()}
					// A checkpoint that holds more than the cap for one person is refused, not clamped.
					if per[s.used[i].Who]++; per[s.used[i].Who] > maxUsedPerPerson {
						r.fail(errors.New("a person has more used requests than the cap"))
						break
					}
				}
			}
			if r.err == nil && len(s.holders) == 0 {
				r.fail(errors.New("an empty holder trailer"))
			}
		}
		if flags&2 != 0 && r.err == nil {
			s.decodeSSO(r, ps)
		}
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

var errOrder = errors.New("keys out of order")

// appendSorted puts k and v after the rest of l; k must come after every key already in l.
func appendSorted[K ~string, V any](r *cpr, l *strStore[K, V], k K, v V) {
	if n := len(l.vals); n > 0 && l.key(n-1) >= k {
		r.fail(errOrder)
		return
	}
	l.add(k, v)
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

// action writes a co-sign action; the payload is not written, it is rebuilt.
func (w *cpw) action(a *Action) {
	w.h(a.ID)
	w.s(a.Requester)
	w.bs(a.Key)
	w.h(a.Op)
	w.bs(a.Executor)
	w.i(a.Created)
	w.i(a.Expires)
	w.bs(a.Signers)
	w.u(uint64(len(a.Persons)))
	for _, v := range a.Persons {
		w.s(v)
	}
	w.u(uint64(len(a.Times)))
	for _, v := range a.Times {
		w.i(v)
	}
}

// action reads an action as cpw.action wrote it and rebuilds its payload for network under
// the holder-set digest in force.
func (r *cpr) action(network string, digest [32]byte) *Action {
	a := &Action{}
	a.ID, a.Requester, a.Key, a.Op = r.h(), r.s(), r.bs(), r.h()
	a.Executor = r.bs()
	a.Created, a.Expires, a.Signers = r.i(), r.i(), r.bs()
	if n := r.n(); n > 0 {
		a.Persons = make([]string, n)
		for j := range a.Persons {
			a.Persons[j] = r.s()
		}
	}
	if n := r.n(); n > 0 {
		a.Times = make([]int64, n)
		for j := range a.Times {
			a.Times[j] = r.i()
		}
	}
	if r.err == nil && (len(a.Signers) != len(a.Persons)*keySize || len(a.Times) != len(a.Persons)) {
		r.fail(errors.New("an action's approvals are not parallel"))
	}
	a.payload = ActionPayload(network, a.ID, a.Expires, digest, a.Op, HolderHash(a.Key), a.Executor)
	return a
}

// encodeSSO writes the sign-in state: the links, the subject owners, the suspensions, the
// rules and the hour's removals. A principal is written by its number in the checkpoint
// (ids); a row of a principal the checkpoint does not hold is dead and is left out.
func (s *state) encodeSSO(w *cpw, ids map[uint32]int) {
	n := 0
	for _, r := range inOrder(s.links) {
		if _, ok := ids[r.gen]; ok {
			n++
		}
	}
	w.u(uint64(n))
	for k, r := range inOrder(s.links) {
		if i, ok := ids[r.gen]; ok {
			w.s(k)
			w.b = append(w.b, r.sub[:]...)
			w.u(r.at)
			w.u(uint64(i))
		}
	}
	n = 0
	for _, o := range inOrder(s.subs) {
		if _, ok := ids[o.gen]; ok {
			n++
		}
	}
	w.u(uint64(n))
	for k, o := range inOrder(s.subs) {
		if i, ok := ids[o.gen]; ok {
			w.s(k)
			w.s(o.who)
			w.u(uint64(i))
		}
	}
	w.u(uint64(s.susp.len()))
	for k, r := range inOrder(s.susp) {
		w.s(k)
		w.h(r.adm)
		w.h(r.entry)
		w.u(r.at)
		w.u(uint64(r.state))
	}
	w.bs(s.rules)
	w.u(uint64(s.limAdmin))
	w.u(uint64(s.limNet))
	w.u(uint64(len(s.rate.net)))
	for _, t := range s.rate.net {
		w.u(t)
	}
	w.u(uint64(len(s.rate.per)))
	for _, k := range sortedKeys(s.rate.per) {
		w.s(k)
		w.u(uint64(len(s.rate.per[k])))
		for _, t := range s.rate.per[k] {
			w.u(t)
		}
	}
}

// decodeSSO reads what encodeSSO wrote; ps are the principals, whose gen is their number plus one.
func (s *state) decodeSSO(r *cpr, ps []principal) {
	pick := func() uint32 {
		i := r.u()
		if i >= uint64(len(ps)) {
			r.fail(errors.New("a link names no principal"))
			return 0
		}
		return ps[i].gen
	}
	links := strs[string, linkRow](r.n(), 0)
	for range cap(links.vals) {
		k := r.s()
		var v linkRow
		copy(v.sub[:], r.raw1(subjectLen))
		v.at, v.gen = r.u(), pick()
		appendSorted(r, links, k, v)
	}
	s.links.base = links.seal()
	subs := strs[string, subOwner](r.n(), 0)
	for range cap(subs.vals) {
		k := r.s()
		who := s.keys.of(r.raw())
		appendSorted(r, subs, k, subOwner{who: who, gen: pick()})
	}
	s.subs.base = subs.seal()
	susp := strs[string, suspRow](r.n(), 0)
	for range cap(susp.vals) {
		k := r.s()
		v := suspRow{adm: r.h(), entry: r.h(), at: r.u(), state: byte(r.u())}
		if v.state < suspended || v.state > removed {
			r.fail(errors.New("a suspension is in no state"))
		}
		appendSorted(r, susp, k, v)
	}
	s.susp.base = susp.seal()
	s.rules = r.bs()
	s.limAdmin, s.limNet = int(r.u()), int(r.u())
	if n := r.n(); n > 0 {
		s.rate.net = make([]uint64, n)
		for i := range s.rate.net {
			s.rate.net[i] = r.u()
		}
	}
	if n := r.n(); n > 0 {
		s.rate.per = make(map[string][]uint64, n)
		for range n {
			k := r.s()
			ts := make([]uint64, r.n())
			for i := range ts {
				ts[i] = r.u()
			}
			s.rate.per[k] = ts
		}
	}
}

// raw1 is the next n bytes, or zeros after an error.
func (r *cpr) raw1(n int) []byte {
	if len(r.b) < n {
		r.fail(errShort)
		return make([]byte, n)
	}
	v := r.b[:n]
	r.b = r.b[n:]
	return v
}
