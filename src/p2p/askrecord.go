package p2p

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// A kept answer an outside verifier re-checks (RFC 0052, "A kept answer an outside verifier
// re-checks"): the signed bytes of a PhoneAnswer, the signature over them and the id of the
// device key, stored as one JSON record. VerifyAskRecord is the whole check, over the same
// verifyPhoneSigned and signedFields as the terminal app's answer check.

// AskRecord is the kept record: Signed is the canonical JSON the device signed, exactly as
// signed; Signature is r || s in base64url; KeyID is AskKeyID of the signer's key.
type AskRecord struct {
	Signed    string `json:"signed"`
	Signature string `json:"signature"`
	KeyID     string `json:"key_id"`
}

// AskAnswer is what a verified record says.
type AskAnswer struct {
	Ask, Option, Code, Repo, Head, Nonce string
	PR                                   int64
	SignedAt, ExpiresAt                  time.Time
}

// AskWant is what a merge go must name: the repository, the pull request and the full head.
type AskWant struct {
	Repo string
	PR   int64
	Head string
}

// askMaxLife is the longest validity of a kept answer, the ordinary limit of RFC 0052.
const askMaxLife = 600 * time.Second

// AskKeyID is the id of a device key (KeyV2's form): the lower-case hex SHA-256 of the key, the
// hash the sign-in already commits to (device_key_hash).
func AskKeyID(key []byte) string {
	h := sha256.Sum256(key)
	return hex.EncodeToString(h[:])
}

// VerifyAskRecord checks that rec is a merge go for want: the key named by key_id is one of keys,
// the signature is a valid low-s P-256 signature over the signed bytes, the signed bytes parse by
// the strict rule and name an option starting with "Merge" and want's repository, pull request
// and head, and now is within the signed window. The error is one plain reason.
func VerifyAskRecord(rec []byte, keys [][]byte, want AskWant, now time.Time) (*AskAnswer, error) {
	var r AskRecord
	if err := json.Unmarshal(rec, &r); err != nil || r.Signed == "" || r.Signature == "" || r.KeyID == "" {
		return nil, errors.New("the record is not a signed answer with signed, signature and key_id")
	}
	var key []byte
	for _, k := range keys {
		if AskKeyID(k) == r.KeyID {
			key = k
			break
		}
	}
	if key == nil {
		return nil, errors.New("the signer is not a known device key")
	}
	sig, err := base64.RawURLEncoding.DecodeString(r.Signature)
	if err != nil || !verifyPhoneSigned(PhoneAnswerDomain, key, []byte(r.Signed), sig) {
		return nil, errors.New("the signature is not valid")
	}
	a, err := parseAsk([]byte(r.Signed))
	if err != nil {
		return nil, err
	}
	switch {
	case a.Repo != want.Repo:
		return nil, fmt.Errorf("the answer is for the repository %q, not %q", a.Repo, want.Repo)
	case a.PR != want.PR:
		return nil, fmt.Errorf("the answer is for pull request %d, not %d", a.PR, want.PR)
	case a.Head != want.Head:
		return nil, errors.New("the answer names another head")
	case a.Option != "Merge" && a.Option != fmt.Sprintf("Merge #%d", want.PR):
		return nil, fmt.Errorf("the option %q is not a merge", a.Option)
	case now.After(a.ExpiresAt):
		return nil, errors.New("the answer has expired")
	case a.SignedAt.After(now.Add(phoneClockSkew)):
		return nil, errors.New("the answer is signed in the future")
	}
	return a, nil
}

// parseAsk reads the signed bytes of a kept answer; every key it needs is required.
func parseAsk(signed []byte) (*AskAnswer, error) {
	f, err := signedFields(signed)
	if err != nil {
		return nil, err
	}
	for k := range f {
		if !askKeys[k] {
			return nil, fmt.Errorf("the key %q is not allowed in a merge go", k)
		}
	}
	str := func(k string, ascii bool) (string, error) {
		raw, ok := f[k]
		if !ok {
			return "", fmt.Errorf("the signed answer has no %s", k)
		}
		var s string
		if json.Unmarshal(raw, &s) != nil || strings.ContainsRune(string(raw), '\\') {
			return "", fmt.Errorf("%s is not a plain string", k)
		}
		for _, c := range s {
			if phoneBadRune(c) {
				return "", fmt.Errorf("%s has a control, format or separator character", k)
			}
		}
		if ascii && !askASCII(s) {
			return "", fmt.Errorf("%s is not plain ASCII", k)
		}
		return s, nil
	}
	num := func(k string) (int64, error) {
		raw, ok := f[k]
		if !ok {
			return 0, fmt.Errorf("the signed answer has no %s", k)
		}
		n, err := strconv.ParseInt(string(raw), 10, 64)
		if err != nil || n <= 0 || n >= 1<<53 || (len(raw) > 1 && raw[0] == '0') {
			return 0, fmt.Errorf("%s is not a plain integer", k)
		}
		return n, nil
	}
	var a AskAnswer
	var v, sa, ea int64
	for _, e := range []struct {
		dst   *string
		key   string
		ascii bool
	}{{&a.Ask, "ask", true}, {&a.Option, "option", false}, {&a.Repo, "repo", true}, {&a.Head, "head", true}, {&a.Nonce, "nonce", true}, {&a.Code, "code", true}} {
		if *e.dst, err = str(e.key, e.ascii); err != nil {
			return nil, err
		}
	}
	if a.Code != PhoneCodeMerge {
		return nil, fmt.Errorf("the code %q is not %q", a.Code, PhoneCodeMerge)
	}
	if n, err := base64.RawURLEncoding.DecodeString(a.Nonce); a.Ask == "" || err != nil || len(n) < askMinNonce {
		return nil, fmt.Errorf("ask is required and nonce is base64url of at least %d bytes", askMinNonce)
	}
	for _, e := range []struct {
		dst *int64
		key string
	}{{&v, "v"}, {&a.PR, "pr"}, {&sa, "signed_at"}, {&ea, "expires_at"}} {
		if *e.dst, err = num(e.key); err != nil {
			return nil, err
		}
	}
	if v != 1 {
		return nil, fmt.Errorf("the format version %d is not known", v)
	}
	if !askHead(a.Head) {
		return nil, errors.New("head is not a full lower-case hex commit id")
	}
	a.SignedAt, a.ExpiresAt = time.UnixMilli(sa), time.UnixMilli(ea)
	if ea <= sa || a.ExpiresAt.Sub(a.SignedAt) > askMaxLife {
		return nil, errors.New("the validity window is empty or over 10 minutes")
	}
	return &a, nil
}

// askKeys is the closed key set of a merge go: nothing of an ordinary answer (item, hash, aud, op,
// net, node, request_hash, edit_sha256, text) is read here.
var askKeys = map[string]bool{"v": true, "ask": true, "option": true, "repo": true, "pr": true, "head": true,
	"nonce": true, "signed_at": true, "expires_at": true, "code": true}

// askMinNonce is the fewest bytes a nonce decodes to, the 16 random bytes of RFC 0052.
const askMinNonce = 16

// askASCII reports whether s is printable ASCII with no space.
func askASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] <= ' ' || s[i] > '~' {
			return false
		}
	}
	return true
}

// askHead reports whether s is a full commit id: 40 (SHA-1) or 64 (SHA-256) lower-case hex digits.
func askHead(s string) bool {
	if len(s) != 40 && len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if c := s[i]; (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}
