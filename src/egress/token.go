package egress

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
)

// newToken returns a fresh secret for one Route or Gate: 32 random bytes, base64url
// without padding (43 characters, safe in a URL and in a header).
func newToken() string {
	var b [32]byte
	_, _ = rand.Read(b[:]) // crypto/rand.Read never fails
	return base64.RawURLEncoding.EncodeToString(b[:])
}

// tokenOK reports whether got is want, in a time that does not depend on where they
// differ. An empty want matches nothing.
func tokenOK(got, want string) bool {
	return want != "" && subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1
}
