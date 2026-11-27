// Package p2ptest holds what the tests of the p2p, authority and identity packages share.
package p2ptest

import (
	"bytes"
	"crypto/ed25519"
)

// Guardians is n guardian keys from fixed seeds (seed i is the byte i+1 repeated) and
// their public keys back to back, as a genesis names them.
func Guardians(n int) ([]ed25519.PrivateKey, []byte) {
	var keys []ed25519.PrivateKey
	var pub []byte
	for i := range n {
		k := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{byte(i + 1)}, ed25519.SeedSize))
		keys, pub = append(keys, k), append(pub, k.Public().(ed25519.PublicKey)...)
	}
	return keys, pub
}

// Guardian is guardian i of Guardians.
func Guardian(i int) ed25519.PrivateKey {
	keys, _ := Guardians(i + 1)
	return keys[i]
}
