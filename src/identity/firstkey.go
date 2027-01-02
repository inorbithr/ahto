package identity

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"strings"

	"github.com/inorbithr/ahto/src/p2p"
)

// FirstKeyContext opens the text a person's first key signs, so the signature fits no other step.
const FirstKeyContext = "ahto/first-key/v1"

// FirstKey is what the first key of a network agrees to (RFC 0059, "the first key turns sign-in
// on"): to be a key of the owner of this network, at this node, once.
type FirstKey struct {
	Network     string
	Peer        string // the node's peer id
	Fingerprint string // the member log's, as `ahto p2p network` prints it
	Nonce       []byte // 32 bytes
	Key         []byte // the new key as the log keeps it: the type byte, then the raw public key
}

// Text is the text both signatures are over: six lines, one line feed between them, none at the end.
func (k FirstKey) Text() []byte {
	return []byte(strings.Join([]string{FirstKeyContext, k.Network, k.Peer, k.Fingerprint,
		hex.EncodeToString(k.Nonce), hex.EncodeToString(k.Key)}, "\n"))
}

// digest is the SHA-256 of the text: a P-256 key's ECDSA with SHA-256 is over the text itself,
// and the node's Ed25519 key signs these 32 bytes.
func (k FirstKey) digest() []byte {
	h := sha256.Sum256(k.Text())
	return h[:]
}

// SignNode is the node key's signature of k: it says that whoever asks can read that key.
func (k FirstKey) SignNode(node ed25519.PrivateKey) []byte { return ed25519.Sign(node, k.digest()) }

// SignedBy reports that sig is a signature of k by the tagged public key: the new key's own for
// k.Key, the node's for the node key. Either form of a P-256 signature's s counts, as this one is
// checked once and never written into a log.
func (k FirstKey) SignedBy(key, sig []byte) bool { return p2p.VerifyKey(key, k.digest(), sig) }

// FirstKeyDiscardContext opens the text that sets the founding of an unfinished first key aside.
const FirstKeyDiscardContext = "ahto/first-key-discard/v1"

// FirstKeyDiscard is what the node key signs to set such a founding aside.
type FirstKeyDiscard struct {
	Network  string
	Peer     string // the node's peer id
	Founding string // the SHA-256 of the founding file, as sha256:<hex>
	Nonce    []byte // 32 bytes
}

func (d FirstKeyDiscard) digest() []byte {
	h := sha256.Sum256([]byte(strings.Join([]string{FirstKeyDiscardContext, d.Network, d.Peer, d.Founding, hex.EncodeToString(d.Nonce)}, "\n")))
	return h[:]
}

// SignNode is the node key's signature of d.
func (d FirstKeyDiscard) SignNode(node ed25519.PrivateKey) []byte {
	return ed25519.Sign(node, d.digest())
}

// SignedBy reports that sig is a signature of d by the tagged node key.
func (d FirstKeyDiscard) SignedBy(node, sig []byte) bool { return p2p.VerifyKey(node, d.digest(), sig) }
