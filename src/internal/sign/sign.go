// Package sign is the one ed25519 signer and verifier of ahto's published files: crawl
// bundle manifests (RFC 0044) and release statements (RFC 0054). A signature covers a
// domain prefix and then the body, so a signature made for one kind of file never verifies
// as another, whichever key made it.
package sign

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/inorbithr/ahto/src/internal/digest"
)

// file is the content of a .sig file.
type file struct {
	V     int    `json:"v"`
	Alg   string `json:"alg"`
	KeyID string `json:"key_id"`
	Sig   string `json:"sig"`
}

// ErrBad is returned by Verify for a signature that does not check against any key.
var ErrBad = errors.New("the signature does not match the document")

// ErrUnreadable is returned for a .sig file that is not one.
var ErrUnreadable = errors.New("unreadable signature file")

// ErrDomain is returned for a domain that does not end in a newline: a domain is a prefix
// line of its own, so a caller can never verify a raw signature that has none.
var ErrDomain = errors.New("a signature domain must end in a newline")

var keyIDForm = regexp.MustCompile(`^[0-9a-f]{16}$`)

// ParseRevoked reads a list of revoked key ids (comma, space or newline separated). Each id is
// lowercased and must be 16 hex characters, so a padded or upper-case id still revokes; an id
// that is neither is an error, never silently ignored. This is the one revoked list: release
// statements and crawl bundles both refuse a key on it (RFC 0054).
func ParseRevoked(list string) ([]string, error) {
	var ids []string
	for _, f := range strings.FieldsFunc(list, func(r rune) bool { return r == ',' || r == ' ' || r == '\n' || r == '\t' || r == '\r' }) {
		id := strings.ToLower(f)
		if !keyIDForm.MatchString(id) {
			return nil, fmt.Errorf("revoked key id %q is not 16 hex characters", f)
		}
		ids = append(ids, id)
	}
	return ids, nil
}

// Unrevoked is keys without the ones whose id is on the revoked list.
func Unrevoked(keys []ed25519.PublicKey, revoked []string) []ed25519.PublicKey {
	var out []ed25519.PublicKey
	for _, k := range keys {
		if !slices.Contains(revoked, KeyID(k)) {
			out = append(out, k)
		}
	}
	return out
}

// KeyID names a public key in a signature: the first 8 bytes of its sha256, hex.
func KeyID(pub ed25519.PublicKey) string { return digest.Hex(8, pub) }

// Sign is the .sig file for body under a domain: ed25519 over domain then body.
func Sign(priv ed25519.PrivateKey, domain string, body []byte) ([]byte, error) {
	sig := ed25519.Sign(priv, append([]byte(domain), body...))
	pub, _ := priv.Public().(ed25519.PublicKey)
	return json.Marshal(file{V: 1, Alg: "ed25519", KeyID: KeyID(pub), Sig: base64.StdEncoding.EncodeToString(sig)})
}

// SignerID is the id of the key a .sig file says made it, before anything is checked (so a
// reader can refuse a revoked key by name).
func SignerID(sig []byte) (string, error) {
	var s file
	if err := json.Unmarshal(sig, &s); err != nil || s.V != 1 || s.Alg != "ed25519" {
		return "", ErrUnreadable
	}
	return s.KeyID, nil
}

// Verify checks a .sig file for body against the trusted keys. A reader holds the keys; the
// place the file came from does not.
func Verify(trusted []ed25519.PublicKey, domain string, body, sig []byte) error {
	if !strings.HasSuffix(domain, "\n") {
		return ErrDomain
	}
	id, err := SignerID(sig)
	if err != nil {
		return err
	}
	var s file
	_ = json.Unmarshal(sig, &s)
	raw, err := base64.StdEncoding.DecodeString(s.Sig)
	if err != nil {
		return ErrUnreadable
	}
	msg := append([]byte(domain), body...)
	for _, k := range trusted {
		if KeyID(k) == id && ed25519.Verify(k, msg, raw) {
			return nil
		}
	}
	return ErrBad
}

// Envelope is the three signature fields a document may carry inline (latest.json).
func Envelope(sig []byte) (alg, keyID, b64 string, err error) {
	var s file
	if err := json.Unmarshal(sig, &s); err != nil {
		return "", "", "", err
	}
	return s.Alg, s.KeyID, s.Sig, nil
}

// FromEnvelope is the .sig file of the fields Envelope returned.
func FromEnvelope(alg, keyID, b64 string) ([]byte, error) {
	return json.Marshal(file{V: 1, Alg: alg, KeyID: keyID, Sig: b64})
}
