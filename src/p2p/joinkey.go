package p2p

import (
	"crypto"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"math/big"

	"github.com/inorbithr/ahto/src/p2p/paircode"
)

// The phone's answer key in the join request (RFC 0052, "The pin"): a P-256 key, 65 bytes,
// X9.63 uncompressed, with a proof that the device holds it.
const (
	// SigningKeyLen is the length of an uncompressed P-256 point.
	SigningKeyLen = 65
	// SigningProofLen is the length of the proof: r || s.
	SigningProofLen = 64

	ReasonSigningKeyInvalid   = "signing_key_invalid"
	ReasonSigningProofInvalid = "signing_proof_invalid"
	// ReasonSigningKeyChanged is AdmitMember's refusal when the pending request holds another key.
	ReasonSigningKeyChanged = "signing_key_changed"
)

// AnswerKeyID is the first 32 hex characters of SHA-256 of the key bytes: the id the terminal app
// computes for the same key. Empty for no key.
func AnswerKeyID(key []byte) string {
	if len(key) == 0 {
		return ""
	}
	h := sha256.Sum256(key)
	return hex.EncodeToString(h[:16])
}

// EncodeSigningKey is the text form of a key on the rpc surface: base64url, no padding.
func EncodeSigningKey(key []byte) string { return base64.RawURLEncoding.EncodeToString(key) }

// ValidSigningKeyShape is the cheap check made before the invite is opened: no key, or 65 bytes
// that start with 0x04. Whether the point is on the curve is checked with the proof.
func ValidSigningKeyShape(key []byte) bool {
	return len(key) == 0 || (len(key) == SigningKeyLen && key[0] == 4)
}

var errNotP256 = errors.New("p2p join: the answer key must be a P-256 key")

// p256N2 is half the order of P-256: a proof with a larger s is refused (the phone sends the low
// form; VerifyKey accepts both).
var p256N2, _ = new(big.Int).SetString("7fffffff800000007fffffffffffffffde737d56d38bcf4279dce5617e3192a8", 16)

// checkSigningProof verifies, for a non-empty key, the proof of possession over the network, the
// joiner's peer id and the invite id. A device with no key sends no proof.
func checkSigningProof(key, proof []byte, network string, joiner []byte, inviteID string) error {
	if len(key) == 0 {
		if len(proof) != 0 {
			return joinRefusal(ReasonSigningProofInvalid)
		}
		return nil
	}
	v2 := make([]byte, 0, 1+SigningKeyLen)
	v2 = append(append(v2, KeyP256), key...)
	if P256Key(v2) == nil {
		return joinRefusal(ReasonSigningKeyInvalid)
	}
	if len(proof) != SigningProofLen || new(big.Int).SetBytes(proof[32:]).Cmp(p256N2) > 0 ||
		!VerifyDomain(v2, paircode.ProofDomain, paircode.ProofMessage(network, joiner, inviteID), proof) {
		return joinRefusal(ReasonSigningProofInvalid)
	}
	return nil
}

// signingProof is the joiner's side: the key's public bytes and the proof, for a signer.
func signingProof(k crypto.Signer, network string, joiner []byte, inviteID string) (key, proof []byte, err error) {
	v2, err := KeyV2(k)
	if err != nil || len(v2) != 1+SigningKeyLen || v2[0] != KeyP256 {
		return nil, nil, errNotP256
	}
	proof, err = SignDomain(k, paircode.ProofDomain, paircode.ProofMessage(network, joiner, inviteID))
	return v2[1:], proof, err
}
