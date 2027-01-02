package identity_test

import (
	"bytes"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/sha256"
	"encoding/hex"
	"math/big"
	"testing"

	"github.com/inorbithr/ahto/src/identity"
	"github.com/inorbithr/ahto/src/p2p"
)

// The bytes other programs sign: the test vector of RFC 0059. Changing it breaks them.
func TestFirstKeyVector(t *testing.T) {
	t.Parallel()
	unhex := func(s string) []byte {
		b, err := hex.DecodeString(s)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	k := identity.FirstKey{Network: "home", Peer: "12D3KooWExamplePeer", Fingerprint: "sha256:example",
		Key: unhex("02046b17d1f2e12c4247f8bce6e563a440f277037d812deb33a0f4a13945d898c2964fe342e2fe1a7f9b8ee7eb4a7c0f9e162bce33576b315ececbb6406837bf51f5")}
	for i := range 32 {
		k.Nonce = append(k.Nonce, byte(i))
	}
	if h := sha256.Sum256(k.Text()); len(k.Text()) != 255 || hex.EncodeToString(h[:]) != "0e639df88fd374b202a3499ed65b2bdf3435753c9374600504ecb42e33bbbd89" {
		t.Fatalf("the text is %d bytes with SHA-256 %x:\n%s", len(k.Text()), h, k.Text())
	}
	sig := unhex("2b70e72fd9739bd64941ba3acec1693f679f6f54dabe86799a920c34692647c2" + "6a44542501dbdb4ea7f16f6a2089d0abb97fea77bbef941d0e34ebe100495414")
	if !k.SignedBy(k.Key, sig) {
		t.Fatal("the vector's signature does not verify")
	}
	high := new(big.Int).Sub(elliptic.P256().Params().N, new(big.Int).SetBytes(sig[32:]))
	if !k.SignedBy(k.Key, append(bytes.Clone(sig[:32]), high.FillBytes(make([]byte, 32))...)) {
		t.Error("the same signature with the high s is refused")
	}

	_, node, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	nodeKey, err := p2p.KeyV2(node)
	if err != nil {
		t.Fatal(err)
	}
	nodeSig := k.SignNode(node)
	if !k.SignedBy(nodeKey, nodeSig) || k.SignedBy(k.Key, nodeSig) || k.SignedBy(nodeKey, sig) {
		t.Error("a signature counts for the key that made it, and only for that one")
	}
	// Neither signature stands for another network, node, log, nonce or key.
	for name, change := range map[string]func(*identity.FirstKey){
		"network":     func(k *identity.FirstKey) { k.Network = "work" },
		"peer":        func(k *identity.FirstKey) { k.Peer = "12D3KooWExampleOther" },
		"fingerprint": func(k *identity.FirstKey) { k.Fingerprint = "sha256:other" },
		"nonce":       func(k *identity.FirstKey) { k.Nonce = bytes.Clone(k.Nonce); k.Nonce[31] ^= 1 },
		"key":         func(k *identity.FirstKey) { k.Key = nodeKey },
	} {
		other := k
		change(&other)
		if other.SignedBy(k.Key, sig) || other.SignedBy(nodeKey, nodeSig) {
			t.Errorf("another %s: the signature still counts", name)
		}
	}
	sig[63] ^= 1
	if k.SignedBy(k.Key, sig) {
		t.Error("a changed signature counts")
	}
}
