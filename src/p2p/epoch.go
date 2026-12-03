package p2p

import (
	"bytes"
	"crypto/ed25519"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"math/bits"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"
)

// The epoch certificate (RFC 0014): k of the n guardians in force state which keys form a
// network's authority group, in which epoch and until when. One is
//
//	[8] "ahto-epc" | u8 version | u64 epoch | u64 not_after (unix s) | u8 len, network |
//	u8 n, n x [32] Ed25519 group key | u32 signer bitmap | [64] signature per set bit
//
// Each guardian signs the body, every byte before the bitmap, as received; verifying
// re-encodes nothing. Bit i is guardian i of the set in force; the signatures follow in bit order,
// so one guardian cannot count twice.
const (
	certTag      = "ahto-epc"
	certVersion  = 1
	certHdr      = len(certTag) + 1 + 8 + 8 // tag, version, epoch, not_after
	keySize      = ed25519.PublicKeySize
	maxGuardians = 32 // one bit each

	// EpochLifetime is T, how long a certificate lasts unless the network sets otherwise.
	EpochLifetime = 24 * time.Hour
	// MaxEpochLifetime is the longest T a network may set.
	MaxEpochLifetime = 7 * 24 * time.Hour
	// WallSkew is ε, how far apart the wall clocks of a network's nodes may be.
	WallSkew = 5 * time.Minute
	// MaxOutage is the longest a network may serve its last verified snapshot without a
	// lease (serve_last_verified).
	MaxOutage = 60 * time.Minute
)

// ErrCert is a certificate that does not verify.
var ErrCert = errors.New("p2p: epoch certificate refused")

// Cert is a parsed epoch certificate, whose byte fields are views of the bytes it was read
// from. The zero Cert is epoch 0: no certificate yet.
type Cert struct {
	Epoch    uint64
	NotAfter int64 // unix seconds
	Network  []byte
	Keys     []byte // n x 32, the group's Ed25519 keys
	Body     []byte // what the guardians sign
}

// ParseCert reads the body of a certificate at the start of b, without checking any
// signature, and returns what follows it.
func ParseCert(b []byte) (Cert, []byte, error) {
	var c Cert
	if len(b) < certHdr+1 || string(b[:len(certTag)]) != certTag || b[len(certTag)] != certVersion {
		return c, nil, fmt.Errorf("%w: not a certificate", ErrCert)
	}
	c.Epoch = binary.BigEndian.Uint64(b[len(certTag)+1:])
	na := binary.BigEndian.Uint64(b[len(certTag)+9:])
	p := certHdr + 1 + int(b[certHdr])
	if na > math.MaxInt64 || p >= len(b) {
		return c, nil, fmt.Errorf("%w: short", ErrCert)
	}
	c.NotAfter, c.Network = int64(na), b[certHdr+1:p:p]
	n := int(b[p])
	p++
	if n == 0 || p+n*keySize > len(b) {
		return c, nil, fmt.Errorf("%w: no group keys", ErrCert)
	}
	c.Keys = b[p : p+n*keySize : p+n*keySize]
	p += n * keySize
	c.Body = b[:p:p]
	return c, b[p:], nil
}

// VerifyCert checks b, as received, as a certificate of network signed by at least k of
// guardians (n x 32 Ed25519 keys): every set bit names a guardian, every signature is valid,
// every group key is strong, and nothing trails. It allocates nothing.
func VerifyCert(b []byte, network string, guardians []byte, k int) (Cert, error) {
	c, rest, err := ParseCert(b)
	switch {
	case err != nil:
		return Cert{}, err
	case string(c.Network) != network:
		return Cert{}, fmt.Errorf("%w: network", ErrCert)
	case len(rest) < 4:
		return Cert{}, fmt.Errorf("%w: no signer bitmap", ErrCert)
	}
	m, sigs := binary.BigEndian.Uint32(rest), rest[4:]
	n := bits.OnesCount32(m)
	if k < 1 || n < k || uint64(m)>>(len(guardians)/keySize) != 0 || len(sigs) != n*ed25519.SignatureSize {
		return Cert{}, fmt.Errorf("%w: %d signers for %d of %d", ErrCert, n, k, len(guardians)/keySize)
	}
	for ; m != 0; m &= m - 1 {
		g := keySize * bits.TrailingZeros32(m)
		if !ed25519.Verify(guardians[g:g+keySize], c.Body, sigs[:ed25519.SignatureSize]) {
			return Cert{}, fmt.Errorf("%w: guardian %d's signature", ErrCert, g/keySize)
		}
		sigs = sigs[ed25519.SignatureSize:]
	}
	for i := 0; i < len(c.Keys); i += keySize {
		if !strongKey(c.Keys[i : i+keySize]) {
			return Cert{}, fmt.Errorf("%w: group key %d is weak", ErrCert, i/keySize)
		}
	}
	return c, nil
}

// NewCert is the body of a certificate for the guardians to sign.
func NewCert(network string, epoch uint64, notAfter int64, keys []byte) ([]byte, error) {
	if len(network) > math.MaxUint8 || len(keys) == 0 || len(keys)%keySize != 0 || len(keys)/keySize > math.MaxUint8 || notAfter < 0 {
		return nil, fmt.Errorf("%w: bad network, keys or not_after", ErrCert)
	}
	b := make([]byte, 0, certHdr+2+len(network)+len(keys))
	b = append(append(b, certTag...), certVersion)
	b = binary.BigEndian.AppendUint64(b, epoch)
	b = binary.BigEndian.AppendUint64(b, uint64(notAfter))
	b = append(append(b, byte(len(network))), network...)
	return append(append(b, byte(len(keys)/keySize)), keys...), nil
}

// Next is the body of c's renewal: the next epoch, the same network and keys, ending t after
// c ends, EpochLifetime when t is 0. It reads no clock, so a retried renewal is the same bytes
// and a guardian that locked them signs again. A t past MaxEpochLifetime is refused.
func (c Cert) Next(t time.Duration) ([]byte, error) {
	if t == 0 {
		t = EpochLifetime
	}
	if t < 0 || t > MaxEpochLifetime {
		return nil, fmt.Errorf("%w: lifetime %v is past %v", ErrCert, t, MaxEpochLifetime)
	}
	return NewCert(string(c.Network), c.Epoch+1, c.NotAfter+int64(t/time.Second), c.Keys)
}

// Renewal is the body of c's renewal at now, unix seconds: Next(0), or for a certificate
// that lapsed, the next whole EpochLifetime past c's end that is still ahead of now, so a
// group that was down past its not_after renews with its own keys. It is the same bytes
// for a retry within one EpochLifetime, so a guardian that locked them signs again.
func (c Cert) Renewal(now int64) ([]byte, error) {
	step := int64(EpochLifetime / time.Second)
	end := c.NotAfter + step
	if end <= now {
		end += ((now-end)/step + 1) * step
	}
	return NewCert(string(c.Network), c.Epoch+1, end, c.Keys)
}

// SignedCert is body behind its signer bitmap and signatures; sigs[i] is guardian i's, nil
// for one that did not sign.
func SignedCert(body []byte, sigs [][]byte) []byte {
	b := append(bytes.Clone(body), 0, 0, 0, 0)
	var m uint32
	for i, s := range sigs {
		if s != nil && i < maxGuardians {
			m |= 1 << i
			b = append(b, s...)
		}
	}
	binary.BigEndian.PutUint32(b[len(body):], m)
	return b
}

// idPrefix is how a libp2p peer ID of an Ed25519 key begins: an identity multihash of 36
// bytes holding the protobuf public key, type 1, 32 bytes of key.
const idPrefix = "\x00\x24\x08\x01\x12\x20"

// IDKey is the raw Ed25519 key a peer ID holds, false for a peer ID of any other key. It
// allocates nothing.
func IDKey(id peer.ID) (string, bool) {
	if len(id) != len(idPrefix)+keySize || id[:len(idPrefix)] != idPrefix {
		return "", false
	}
	return string(id[len(idPrefix):]), true
}

// KeyID is the peer ID of key, 32 raw Ed25519 bytes: the inverse of IDKey.
func KeyID(key []byte) peer.ID { return peer.ID(idPrefix + string(key)) }

// Holds reports whether id is the peer ID of one of c's group keys. It allocates nothing.
func (c Cert) Holds(id peer.ID) bool {
	k, ok := IDKey(id)
	return ok && keyIndex(c.Keys, k) >= 0
}

// Fresh reports whether c's not_after is after t, unix seconds, and no more than
// MaxEpochLifetime plus WallSkew past it: the window a guardian signs and the log installs.
func (c Cert) Fresh(t int64) bool {
	return c.NotAfter > t && c.NotAfter <= t+int64((MaxEpochLifetime+WallSkew)/time.Second)
}

// keyIndex is the position of key, 32 raw bytes, among keys, 32 bytes each back to back,
// -1 when it is not one of them. It allocates nothing.
func keyIndex(keys []byte, key string) int {
	for i := 0; i+keySize <= len(keys); i += keySize {
		if string(keys[i:i+keySize]) == key {
			return i / keySize
		}
	}
	return -1
}
