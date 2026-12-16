package identity

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/mldsa"
	"crypto/rand"
	"sync"

	"github.com/inorbithr/ahto/src/p2p"
)

// verifyDomain is the one signature check of a device-key sign-in; a test swaps it to count calls.
var verifyDomain = p2p.VerifyDomain

// dummy holds one public key per key type, made once and never enrolled. A sign-in for a credential
// that is not enrolled verifies against the one of the claimed type, so it costs one verify like a
// wrong signature for an enrolled key (issue #1624). A type this build cannot make stays nil and
// its verify refuses at once, as it does for an enrolled key of that type.
var dummy struct {
	once              sync.Once
	ed25519, p256, ml []byte
}

func dummyKey(tag byte, sigLen int) []byte {
	dummy.once.Do(func() {
		for _, s := range []struct {
			dst *[]byte
			gen func() (crypto.Signer, error)
		}{
			{&dummy.ed25519, func() (crypto.Signer, error) { _, k, err := ed25519.GenerateKey(rand.Reader); return k, err }},
			{&dummy.p256, func() (crypto.Signer, error) { return ecdsa.GenerateKey(elliptic.P256(), rand.Reader) }},
			{&dummy.ml, func() (crypto.Signer, error) { return mldsa.GenerateKey(mldsa.MLDSA65()) }},
		} {
			if k, err := s.gen(); err == nil {
				*s.dst, _ = p2p.KeyV2(k)
			}
		}
	})
	switch {
	case sigLen != 64:
		return dummy.ml
	case tag == p2p.KeyP256:
		return dummy.p256
	}
	return dummy.ed25519
}
