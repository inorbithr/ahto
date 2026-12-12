package identity

import (
	"crypto/sha256"
	"encoding/hex"
)

// AddKeyContext opens the text a short code and a key fingerprint are made from, so neither
// stands in for a sign-in text or a possession text.
const AddKeyContext = "ahto/add-key/v1\n"

// KeyFingerprint is the 16 hex characters of SHA-256 over a device key as the log keeps it
// (its type byte, then the raw key), in four groups of four: what the owner reads on both
// screens when a key is added with `ahto identity add-key` (RFC 0047).
func KeyFingerprint(key []byte) string {
	h := sha256.Sum256(append([]byte(AddKeyContext+"key\n"), key...))
	return group(hex.EncodeToString(h[:8]), 4)
}

// AddKeyCode is the short code both screens show for one key over one challenge: 10 hex
// characters of SHA-256 over the nonce and the key, in two groups of five. It changes with
// the nonce, so a code read once confirms nothing for another challenge.
func AddKeyCode(nonce, key []byte) string {
	h := sha256.Sum256(append([]byte(AddKeyContext+"code\n"+hex.EncodeToString(nonce)+"\n"), key...))
	return group(hex.EncodeToString(h[:5]), 5)
}

// group splits s into runs of n characters joined by a dash.
func group(s string, n int) string {
	var out string
	for i := 0; i < len(s); i += n {
		if i > 0 {
			out += "-"
		}
		out += s[i:min(i+n, len(s))]
	}
	return out
}
