//go:build threshold_spike

package threshold

import (
	"crypto/sha512"
	"encoding/binary"
	"errors"
	"math/big"

	"go.dedis.ch/kyber/v4"
	"go.dedis.ch/kyber/v4/pairing/bls12381/circl"
	"go.dedis.ch/kyber/v4/share"
)

// DST is the RFC 0050 domain separation tag of the group signature: the RFC 9380 suite
// BLS12381G1_XMD:SHA-256_SSWU_RO_ (min-sig, signatures in G1) with the ahto suffix. kyber
// v4.0.2 can set it: its circl G1 point has Hash2(msg, dst), while its bls and tbls
// schemes always hash with DefaultDST. So partials are made here, not by tbls.
const DST = "BLS_SIG_BLS12381G1_XMD:SHA-256_SSWU_RO_NUL_AHTO-ACT-V1"

// DefaultDST is the tag kyber's own bls and tbls schemes use. Only the cross-check
// against plain kyber uses it.
const DefaultDST = "BLS_SIG_BLS12381G1_XMD:SHA-256_SSWU_RO_NUL_"

// Wire sizes: a compressed G1 point (a partial, a group signature, a KEM key), a compressed
// G2 point (a commitment, a public share, the group key) and a scalar.
const (
	g1Len     = 48
	g2Len     = 96
	scalarLen = 32
)

var (
	suite  = circl.NewSuite()
	grpSig = suite.G1() // signatures and KEM keys
	grpKey = suite.G2() // public keys, commitments, the group key

	// order is the prime order r of the BLS12-381 groups.
	order, _ = new(big.Int).SetString("73eda753299d7d483339d80809a1d80553bda402fffe5bfeffffffff00000001", 16)

	errPoint  = errors.New("threshold: not a valid point")
	errInf    = errors.New("threshold: the point at infinity")
	errScalar = errors.New("threshold: not a canonical scalar")
)

type hasher interface {
	Hash2(msg, dst []byte) kyber.Point
}

// hashToG1 is RFC 9380 hash to curve for G1 under dst.
func hashToG1(msg []byte, dst string) kyber.Point {
	return grpSig.Point().(hasher).Hash2(msg, []byte(dst))
}

func newScalar() kyber.Scalar { return grpSig.Scalar() }

func randScalar() kyber.Scalar { return newScalar().Pick(suite.RandomStream()) }

func scalarFromBig(x *big.Int) kyber.Scalar {
	var b [scalarLen]byte
	x.FillBytes(b[:])
	return newScalar().SetBytes(b[:])
}

func encodeScalar(s kyber.Scalar) []byte {
	b, _ := s.MarshalBinary()
	return b
}

// decodeScalar takes exactly 32 big endian bytes below the group order.
func decodeScalar(b []byte) (kyber.Scalar, error) {
	if len(b) != scalarLen || new(big.Int).SetBytes(b).Cmp(order) >= 0 {
		return nil, errScalar
	}
	return newScalar().SetBytes(b), nil
}

// hashScalar maps length-prefixed parts to a scalar, reduced from 512 bits so it is
// uniform to within 2^-250.
func hashScalar(parts ...[]byte) kyber.Scalar {
	h := sha512.New()
	for _, p := range parts {
		var l [4]byte
		binary.BigEndian.PutUint32(l[:], uint32(len(p))) //nolint:gosec // a part is a few hundred bytes
		h.Write(l[:])
		h.Write(p)
	}
	return scalarFromBig(new(big.Int).Mod(new(big.Int).SetBytes(h.Sum(nil)), order))
}

func encodePoint(p kyber.Point) []byte {
	b, _ := p.MarshalBinary()
	return b
}

// decodePoint takes a compressed point of g, in the prime-order subgroup and not infinity.
// kyber's circl point refuses an encoding that is off the curve or outside the subgroup
// (circl IsOnG1 and IsOnG2 include the subgroup check); infinity is refused here.
func decodePoint(g kyber.Group, b []byte, want int) (kyber.Point, error) {
	if len(b) != want {
		return nil, errPoint
	}
	p := g.Point()
	if err := p.UnmarshalBinary(b); err != nil {
		return nil, errPoint
	}
	if p.Equal(g.Point().Null()) {
		return nil, errInf
	}
	return p, nil
}

func decodeG1(b []byte) (kyber.Point, error) { return decodePoint(grpSig, b, g1Len) }
func decodeG2(b []byte) (kyber.Point, error) { return decodePoint(grpKey, b, g2Len) }

func baseG2() kyber.Point { return grpKey.Point().Base() }

// PartialSign is x * H(msg): a holder's partial signature, 48 bytes.
func PartialSign(x kyber.Scalar, msg []byte, dst string) []byte {
	return encodePoint(grpSig.Point().Mul(x, hashToG1(msg, dst)))
}

// VerifyBLS checks sig against the public key pub (in G2): e(sig, g2) = e(H(msg), pub). It
// refuses a sig or key that is infinity or not in the subgroup.
func VerifyBLS(pub kyber.Point, msg, sig []byte, dst string) error {
	s, err := decodeG1(sig)
	if err != nil {
		return err
	}
	if pub == nil || pub.Equal(grpKey.Point().Null()) {
		return errInf
	}
	if !suite.ValidatePairing(s, baseG2(), hashToG1(msg, dst), pub) {
		return errors.New("threshold: the signature does not verify")
	}
	return nil
}

// Partial is one holder's partial signature: the slot of its share and the 48 bytes.
type Partial struct {
	Slot uint16
	Sig  []byte
}

// Aggregate interpolates t partials, each checked against its public share by the caller or
// not, into one group signature. It does not verify the result: use VerifyBLS with the
// group key.
func Aggregate(parts []Partial, t int) ([]byte, error) {
	if len(parts) < t {
		return nil, errors.New("threshold: not enough partials")
	}
	seen := map[uint16]bool{}
	var pts []*share.PubShare
	for _, p := range parts {
		if seen[p.Slot] {
			return nil, errors.New("threshold: two partials of one slot")
		}
		seen[p.Slot] = true
		pt, err := decodeG1(p.Sig)
		if err != nil {
			return nil, err
		}
		pts = append(pts, &share.PubShare{I: uint32(p.Slot), V: pt})
		if len(pts) == t {
			break
		}
	}
	sig, err := share.RecoverCommit(grpSig, pts, uint32(t), uint32(len(pts))) //nolint:gosec // t is at most 32
	if err != nil {
		return nil, err
	}
	return encodePoint(sig), nil
}
