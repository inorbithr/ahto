// Package paircode is the six-digit compare code of a phone pairing (RFC 0051, section 7,
// "The compare code"): the commit to the joiner's nonce, the transcript hash both sides
// compute, and the unbiased six digits taken from it. Pure functions over SHA-256 from the
// standard library; no stream, no state, no import of src/p2p.
package paircode

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/binary"
	"errors"
	"io"
)

const (
	// Domain starts the transcript hash.
	Domain = "ahto/p2p-pair/v1\n"
	// CommitDomain starts the commit hash.
	CommitDomain = "ahto/p2p-pair/v1/commit\n"
	// NonceLen is the length of Nj and Na.
	NonceLen = 32
	// CommitLen is the length of a commit (a SHA-256 digest).
	CommitLen = sha256.Size
	// Digits is the length of the code.
	Digits = 6
	// TailLen is the length of the peer id hint.
	TailLen = 8

	// limit is the largest multiple of 1 000 000 at or below 2^32: a word at or above it
	// is rejected, so every residue mod 1 000 000 is equally likely.
	limit = 4_294_000_000
)

// ErrCommitLen is returned for a commit that is not exactly CommitLen bytes.
var ErrCommitLen = errors.New("paircode: commit is not 32 bytes")

// ErrNonceLen is returned for a nonce that is not exactly NonceLen bytes.
var ErrNonceLen = errors.New("paircode: nonce is not 32 bytes")

// NewNonce returns 32 random bytes for Nj or Na.
func NewNonce() ([]byte, error) {
	n := make([]byte, NonceLen)
	if _, err := io.ReadFull(rand.Reader, n); err != nil {
		return nil, err
	}
	return n, nil
}

// Commit is SHA-256("ahto/p2p-pair/v1/commit\n" || nj). nj must be 32 bytes.
func Commit(nj []byte) ([CommitLen]byte, error) {
	var out [CommitLen]byte
	if len(nj) != NonceLen {
		return out, ErrNonceLen
	}
	h := sha256.New()
	h.Write([]byte(CommitDomain))
	h.Write(nj)
	h.Sum(out[:0])
	return out, nil
}

// CheckCommit reports whether the revealed nj matches commit. It refuses a commit or a
// nonce of any other length, and compares in constant time.
func CheckCommit(commit, nj []byte) error {
	if len(commit) != CommitLen {
		return ErrCommitLen
	}
	got, err := Commit(nj)
	if err != nil {
		return err
	}
	if subtle.ConstantTimeCompare(got[:], commit) != 1 {
		return errors.New("paircode: nonce does not match the commit")
	}
	return nil
}

// Transcript holds every value either side contributed. Peer ids are their binary form
// from the authenticated connection.
type Transcript struct {
	Network      string
	InviteID     string
	JoinerPeerID []byte
	AdminPeerID  []byte
	Name         string
	DeviceKind   string
	Commit       []byte
	Nj           []byte
	Na           []byte
	// SigningKey is the joiner's answer key as it sent it (RFC 0052: a P-256 key, 65 bytes,
	// X9.63 uncompressed), empty for a device that sends none. It is the tenth field, so the
	// person who compares the code has compared the key.
	SigningKey []byte
}

// appendField appends a 4-byte big-endian length and then the field.
func appendField[T string | []byte](dst []byte, f T) []byte {
	dst = binary.BigEndian.AppendUint32(dst, uint32(len(f)))
	return append(dst, f...)
}

// appendFields appends the ten fields in the RFC's order.
func (t *Transcript) appendFields(dst []byte) []byte {
	dst = appendField(dst, t.Network)
	dst = appendField(dst, t.InviteID)
	dst = appendField(dst, t.JoinerPeerID)
	dst = appendField(dst, t.AdminPeerID)
	dst = appendField(dst, t.Name)
	dst = appendField(dst, t.DeviceKind)
	dst = appendField(dst, t.Commit)
	dst = appendField(dst, t.Nj)
	dst = appendField(dst, t.Na)
	return appendField(dst, t.SigningKey)
}

// Hash is T = SHA-256(Domain || the ten length-prefixed fields, the last the signing key, which
// is empty for a device that sends none). The message is built in
// a stack buffer (640 bytes holds a typical one) and hashed once, so a normal pairing
// allocates nothing.
func (t *Transcript) Hash() [sha256.Size]byte {
	var arr [640]byte
	return sha256.Sum256(t.appendFields(append(arr[:0], Domain...)))
}

// Code returns the six-digit code of T, zero padded. It reads T as big-endian 4-byte
// words and rejects a word at or above 4 294 000 000; if all eight words are rejected it
// hashes T || counter (a 4-byte big-endian counter from 1) and continues on the digest.
// The result is uniform over 000000 to 999999.
func Code(t [sha256.Size]byte) string {
	cur := t
	for counter := uint32(1); ; counter++ {
		for i := 0; i+4 <= len(cur); i += 4 {
			if x := binary.BigEndian.Uint32(cur[i:]); x < limit {
				return digits(x % 1_000_000)
			}
		}
		var buf [sha256.Size + 4]byte
		copy(buf[:], t[:])
		binary.BigEndian.PutUint32(buf[sha256.Size:], counter)
		cur = sha256.Sum256(buf[:])
	}
}

func digits(v uint32) string {
	var b [Digits]byte
	for i := Digits - 1; i >= 0; i-- {
		b[i] = byte('0' + v%10)
		v /= 10
	}
	return string(b[:])
}

// PeerTail is the last TailLen characters of a peer id's text form (all of it when
// shorter): a hint shown next to the code, never a check, since a key can be ground to
// match a tail.
func PeerTail(id string) string {
	if len(id) <= TailLen {
		return id
	}
	return id[len(id)-TailLen:]
}

// ProofDomain starts the message a phone signs to prove it holds its answer key (RFC 0052).
const ProofDomain = "ahto-phone-pair-v1"

// ProofMessage is what the proof of possession covers: the network id, the joiner's member peer
// id (binary form) and the invite id, each as a 4-byte big-endian length and the field. The
// signature is over SHA-256(ProofDomain || ProofMessage), r || s with the low s.
func ProofMessage(network string, joiner []byte, inviteID string) []byte {
	dst := make([]byte, 0, 12+len(network)+len(joiner)+len(inviteID))
	dst = appendField(dst, network)
	dst = appendField(dst, joiner)
	return appendField(dst, inviteID)
}
