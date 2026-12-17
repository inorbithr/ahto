package provider

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"

	"golang.org/x/oauth2"
)

// challengeLen is the length of a base64url SHA-256, the S256 challenge.
const challengeLen = 43

// Verifier makes a PKCE code verifier (RFC 7636): 32 random bytes, base64url, 43 characters.
// The gateway keeps it and sends only its Challenge to the provider.
func Verifier() string { return oauth2.GenerateVerifier() }

// Challenge is the S256 challenge of a verifier: base64url(SHA-256(verifier)), no padding.
func Challenge(verifier string) string { return oauth2.S256ChallengeFromVerifier(verifier) }

// ChallengeMatches reports whether challenge belongs to verifier, in constant time. A
// provider does this at its token endpoint; the fake provider and tests use it too.
func ChallengeMatches(verifier, challenge string) bool {
	return subtle.ConstantTimeCompare([]byte(Challenge(verifier)), []byte(challenge)) == 1
}

// Random is n random bytes as base64url text, for a state or a nonce.
func Random(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b) // never fails since Go 1.24: it crashes the program instead
	return base64.RawURLEncoding.EncodeToString(b)
}
