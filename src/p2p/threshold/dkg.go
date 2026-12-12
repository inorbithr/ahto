//go:build threshold_spike

package threshold

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"math/big"
	"slices"

	"go.dedis.ch/kyber/v4"
	"go.dedis.ch/kyber/v4/share"
)

// Bounds of RFC 0050 (Holder set rules).
const (
	minN = 3
	maxN = 32
)

// Holder is one member of a holder set: a slot (its x coordinate is slot+1), its person and
// credential key as the membership log maps them, and its KEM key (a G1 point) that deals
// to it are encrypted to.
type Holder struct {
	Slot   uint16
	Person string
	Cred   []byte // tagged credential key, as p2p.KeyV2 writes it
	KEM    []byte // 48 bytes
}

// Spec is the exact content of a ceremony's opening entry. Its hash is what a reshare's
// approval is bound to.
type Spec struct {
	Reshare     bool
	Epoch       uint64 // the epoch the ceremony makes
	T           int
	Holders     []Holder // the new set, by slot
	DealBy      int64    // unix seconds: the deal window closes
	RespondBy   int64
	JustifyBy   int64
	OldEpoch    uint64 // a reshare: the epoch whose holders deal
	OldGroupKey []byte // a reshare: the key that must stay
}

func (s *Spec) encode() []byte {
	x := new(w).u8(b2u(s.Reshare)).u64(s.Epoch).u8(uint8(s.T)).u8(uint8(len(s.Holders))) //nolint:gosec // bounded by the checks
	x.i64(s.DealBy).i64(s.RespondBy).i64(s.JustifyBy).u64(s.OldEpoch).bytes(s.OldGroupKey)
	for _, h := range s.Holders {
		x.u16(h.Slot).str(h.Person).bytes(h.Cred).bytes(h.KEM)
	}
	return x.out()
}

func b2u(b bool) uint8 {
	if b {
		return 1
	}
	return 0
}

func decodeSpec(b []byte) (*Spec, error) {
	x := &r{b: b}
	s := &Spec{Reshare: x.u8() == 1, Epoch: x.u64(), T: int(x.u8())}
	n := int(x.u8())
	s.DealBy, s.RespondBy, s.JustifyBy, s.OldEpoch, s.OldGroupKey = x.i64(), x.i64(), x.i64(), x.u64(), x.bytes()
	for range n {
		s.Holders = append(s.Holders, Holder{Slot: x.u16(), Person: x.str(), Cred: x.bytes(), KEM: x.bytes()})
	}
	if err := x.done(); err != nil {
		return nil, err
	}
	return s, nil
}

// OpenHash is what an approval of a reshare names as its target: SHA-256 of the exact content
// of the opening entry (holders, t, n, epoch, deadlines, old epoch and group key).
func OpenHash(network string, s *Spec) [32]byte {
	h := sha256.New()
	h.Write([]byte("ahto-ceremony-open\x00" + network + "\x00"))
	h.Write(s.encode())
	return [32]byte(h.Sum(nil))
}

// checkBounds is the RFC's holder-set bound over a set of n holders and threshold t.
func checkBounds(t int, hs []Holder) error {
	n := len(hs)
	persons := map[string]bool{}
	slots := map[uint16]bool{}
	for _, h := range hs {
		persons[h.Person] = true
		slots[h.Slot] = true
	}
	switch {
	case n < minN || n > maxN:
		return fmt.Errorf("threshold: n = %d is outside %d..%d", n, minN, maxN)
	case t < 2 || t > n-1:
		return fmt.Errorf("threshold: t = %d is outside 2..n-1 for n = %d", t, n)
	case 2*t <= n:
		return fmt.Errorf("threshold: t = %d is not more than n/2 for n = %d", t, n)
	case len(persons) != n:
		return errors.New("threshold: one share per person: two holders share a person")
	case len(persons) < t+1:
		return errors.New("threshold: fewer than t + 1 distinct persons")
	case len(slots) != n:
		return errors.New("threshold: two holders share a slot")
	}
	return nil
}

// Deal is one dealer's message: commitments to its polynomial, a Schnorr proof of possession
// of the constant term, and one share per recipient, masked to that recipient's KEM key.
type Deal struct {
	Dealer  uint16
	Commits []kyber.Point // t points of G2; the first is the commitment to the constant term
	Pop     []byte        // R (96) || z (32)
	E       []byte        // r * G1 (48): the dealer's one-time KEM point
	Cts     map[uint16][]byte
	slots   []uint16
	plain   map[uint16]kyber.Scalar // dealer side only: the shares in the clear, for a justification
}

func (d *Deal) encode() []byte {
	x := new(w).u8(uint8(len(d.Commits))) //nolint:gosec // at most 32
	for _, c := range d.Commits {
		x.raw(encodePoint(c))
	}
	x.raw(d.Pop).raw(d.E).u8(uint8(len(d.Cts))) //nolint:gosec // at most 32
	for _, s := range slices.Sorted(mapKeys(d.Cts)) {
		x.u16(s).raw(d.Cts[s])
	}
	return x.out()
}

func mapKeys[K comparable, V any](m map[K]V) func(func(K) bool) {
	return func(yield func(K) bool) {
		for k := range m {
			if !yield(k) {
				return
			}
		}
	}
}

// decodeDeal parses a deal and refuses an infinity or off-subgroup point anywhere in it.
func decodeDeal(dealer uint16, b []byte) (*Deal, error) {
	x := &r{b: b}
	d := &Deal{Dealer: dealer, Cts: map[uint16][]byte{}}
	nc := int(x.u8())
	if nc < 1 || nc > maxN {
		return nil, errors.New("threshold: bad commitment count")
	}
	for range nc {
		c, err := decodeG2(x.raw(g2Len))
		if err != nil {
			return nil, err
		}
		d.Commits = append(d.Commits, c)
	}
	d.Pop, d.E = x.raw(g2Len+scalarLen), x.raw(g1Len)
	nct := int(x.u8())
	for range nct {
		s := x.u16()
		d.Cts[s] = x.raw(scalarLen)
		d.slots = append(d.slots, s)
	}
	if err := x.done(); err != nil {
		return nil, err
	}
	if _, err := decodeG1(d.E); err != nil {
		return nil, err
	}
	for _, ct := range d.Cts {
		if _, err := decodeScalar(ct); err != nil {
			return nil, err
		}
	}
	return d, nil
}

// popChallenge is the Schnorr challenge, bound to the ceremony, the epoch and the dealer's
// slot so a proof cannot be copied to another dealer or ceremony.
func popChallenge(id [32]byte, epoch uint64, dealer uint16, c0, rr kyber.Point) kyber.Scalar {
	return hashScalar([]byte("ahto-dkg-pop"), id[:], new(w).u64(epoch).u16(dealer).out(), encodePoint(c0), encodePoint(rr))
}

func popProve(id [32]byte, epoch uint64, dealer uint16, a0 kyber.Scalar, c0 kyber.Point) []byte {
	k := randScalar()
	rr := grpKey.Point().Mul(k, nil)
	c := popChallenge(id, epoch, dealer, c0, rr)
	z := newScalar().Add(k, newScalar().Mul(c, a0))
	return append(encodePoint(rr), encodeScalar(z)...)
}

func popVerify(id [32]byte, epoch uint64, dealer uint16, c0 kyber.Point, pop []byte) bool {
	if len(pop) != g2Len+scalarLen {
		return false
	}
	rr, err := decodeG2(pop[:g2Len])
	if err != nil {
		return false
	}
	z, err := decodeScalar(pop[g2Len:])
	if err != nil {
		return false
	}
	c := popChallenge(id, epoch, dealer, c0, rr)
	lhs := grpKey.Point().Mul(z, nil)
	rhs := grpKey.Point().Add(rr, grpKey.Point().Mul(c, c0))
	return lhs.Equal(rhs)
}

// pad masks a share for one recipient: the one-time pad is a hash of the KEM point.
func pad(id [32]byte, dealer, recipient uint16, k kyber.Point) kyber.Scalar {
	return hashScalar([]byte("ahto-dkg-pad"), id[:], new(w).u16(dealer).u16(recipient).out(), encodePoint(k))
}

// NewDeal makes dealer's deal for spec. A DKG deal has a fresh secret; a reshare deal's
// constant term is the dealer's old share, so its first commitment must equal the dealer's old
// public share.
func NewDeal(id [32]byte, spec *Spec, dealer uint16, secret kyber.Scalar) (*Deal, error) {
	poly := share.NewPriPoly(grpKey, uint32(spec.T), secret, suite.RandomStream()) //nolint:gosec // T is at most 31
	_, commits := poly.Commit(baseG2()).Info()
	d := &Deal{Dealer: dealer, Commits: commits, Cts: map[uint16][]byte{}, plain: map[uint16]kyber.Scalar{}}
	d.Pop = popProve(id, spec.Epoch, dealer, poly.Secret(), commits[0])
	rr := randScalar()
	d.E = encodePoint(grpSig.Point().Mul(rr, nil))
	for _, h := range spec.Holders {
		pk, err := decodeG1(h.KEM)
		if err != nil {
			return nil, fmt.Errorf("threshold: KEM key of slot %d: %w", h.Slot, err)
		}
		k := grpSig.Point().Mul(rr, pk)
		s := poly.Eval(uint32(h.Slot)).V
		d.plain[h.Slot] = s
		d.Cts[h.Slot] = encodeScalar(newScalar().Add(s, pad(id, dealer, h.Slot, k)))
		d.slots = append(d.slots, h.Slot)
	}
	return d, nil
}

// checkShare reports whether s is the share of slot under the dealer's commitments.
func checkShare(commits []kyber.Point, slot uint16, s kyber.Scalar) bool {
	return share.NewPubPoly(grpKey, baseG2(), commits).Check(&share.PriShare{I: uint32(slot), V: s})
}

// Open decrypts the share a deal holds for the holder with KEM secret x.
func (d *Deal) Open(id [32]byte, slot uint16, x kyber.Scalar) (kyber.Scalar, error) {
	e, err := decodeG1(d.E)
	if err != nil {
		return nil, err
	}
	return d.unmask(id, slot, grpSig.Point().Mul(x, e))
}

func (d *Deal) unmask(id [32]byte, slot uint16, k kyber.Point) (kyber.Scalar, error) {
	ct, ok := d.Cts[slot]
	if !ok {
		return nil, errors.New("threshold: the deal has no share for this slot")
	}
	c, err := decodeScalar(ct)
	if err != nil {
		return nil, err
	}
	return newScalar().Sub(c, pad(id, d.Dealer, slot, k)), nil
}

// Complaint is a recipient's accusation of a dealer. With a decryption proof (K = x*E and a
// proof that K and the recipient's KEM key share the discrete log x) anyone can decrypt the
// share and decide the complaint; without one it is decided by the dealer's justification.
type Complaint struct {
	Dealer uint16
	K      []byte // x * E (48), empty for a bare complaint
	Proof  []byte // c (32) || z (32)
}

func dleqChallenge(id [32]byte, slot, dealer uint16, e, pk, k, a, b kyber.Point) kyber.Scalar {
	return hashScalar([]byte("ahto-dkg-dleq"), id[:], new(w).u16(slot).u16(dealer).out(), encodePoint(e), encodePoint(pk), encodePoint(k), encodePoint(a), encodePoint(b))
}

// NewComplaint makes a complaint with a decryption proof against deal d.
func NewComplaint(id [32]byte, slot uint16, d *Deal, x kyber.Scalar) (Complaint, error) {
	e, err := decodeG1(d.E)
	if err != nil {
		return Complaint{}, err
	}
	pk := grpSig.Point().Mul(x, nil)
	k := grpSig.Point().Mul(x, e)
	v := randScalar()
	a, b := grpSig.Point().Mul(v, nil), grpSig.Point().Mul(v, e)
	c := dleqChallenge(id, slot, d.Dealer, e, pk, k, a, b)
	z := newScalar().Add(v, newScalar().Mul(c, x))
	return Complaint{Dealer: d.Dealer, K: encodePoint(k), Proof: append(encodeScalar(c), encodeScalar(z)...)}, nil
}

// provenShare checks the decryption proof of c against deal d and the recipient's KEM key and
// returns the share the deal's ciphertext really holds for that slot.
func (c Complaint) provenShare(id [32]byte, d *Deal, slot uint16, kem []byte) (kyber.Scalar, bool) {
	if len(c.K) == 0 || len(c.Proof) != 2*scalarLen {
		return nil, false
	}
	e, err1 := decodeG1(d.E)
	pk, err2 := decodeG1(kem)
	k, err3 := decodeG1(c.K)
	cs, err4 := decodeScalar(c.Proof[:scalarLen])
	z, err5 := decodeScalar(c.Proof[scalarLen:])
	if err1 != nil || err2 != nil || err3 != nil || err4 != nil || err5 != nil {
		return nil, false
	}
	// z*G - c*PK and z*E - c*K are the commitments a and b of an honest proof.
	a := grpSig.Point().Sub(grpSig.Point().Mul(z, nil), grpSig.Point().Mul(cs, pk))
	b := grpSig.Point().Sub(grpSig.Point().Mul(z, e), grpSig.Point().Mul(cs, k))
	if !dleqChallenge(id, slot, d.Dealer, e, pk, k, a, b).Equal(cs) {
		return nil, false
	}
	s, err := d.unmask(id, slot, k)
	return s, err == nil
}

// lagrange0 is the coefficient of the point of x = slot+1 when interpolating at zero over the
// points of the given slots.
func lagrange0(slots []uint16, i uint16) kyber.Scalar {
	num, den := big.NewInt(1), big.NewInt(1)
	xi := big.NewInt(int64(i) + 1)
	for _, s := range slots {
		if s == i {
			continue
		}
		xj := big.NewInt(int64(s) + 1)
		num.Mul(num, xj).Mod(num, order)
		den.Mul(den, new(big.Int).Sub(xj, xi)).Mod(den, order)
	}
	den.ModInverse(den, order)
	return scalarFromBig(num.Mul(num, den).Mod(num, order))
}
