package debug

import (
	"crypto"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"time"

	lcrypto "github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/peer"

	"github.com/inorbithr/ahto/src/p2p"
)

// The per-sender intake credential (atlas/rfc/0021, issue #779): a short-lived bearer token
// a workload signs with its own RFC 0014 key. The OTel SDK sends it as a static
// Authorization header, so no helper runs beside the exporter. The intake accepts it next to
// the shared token; it asks the membership snapshot whether the key is an admitted, live
// workload, so a revoke ends a sender with no change to any other.

// TokenPrefix starts every sender token, so the intake tells it from the shared token.
const TokenPrefix = "ahto1."

// signDomain separates this signature from every other a node key makes (p2p.SignDomain).
const signDomain = "ahto.debug.intake.v1"

// MaxTokenTTL is the longest life the intake accepts, counted from now: a token that
// claims more is refused, whatever the sender signed.
const MaxTokenTTL = time.Hour

// tokenBody is the signed part: the sender's tagged public key and the unix expiry.
type tokenBody struct {
	K string `json:"k"`
	E int64  `json:"e"`
}

// MintToken signs a token that expires ttl after now (0 or less is 10 minutes, more than
// MaxTokenTTL is cut to it), as `Authorization: Bearer <token>`.
func MintToken(k crypto.Signer, ttl time.Duration, now time.Time) (string, error) {
	if ttl <= 0 {
		ttl = 10 * time.Minute
	}
	ttl = min(ttl, MaxTokenTTL)
	key, err := p2p.KeyV2(k)
	if err != nil {
		return "", err
	}
	if key[0] != p2p.KeyEd25519 {
		return "", errors.New("debug token: this node's key is not ed25519, and the intake only accepts ed25519 sender tokens")
	}
	body, err := json.Marshal(tokenBody{K: hex.EncodeToString(key), E: now.Add(ttl).Unix()})
	if err != nil {
		return "", err
	}
	sig, err := p2p.SignDomain(k, signDomain, body)
	if err != nil {
		return "", err
	}
	enc := base64.RawURLEncoding
	return TokenPrefix + enc.EncodeToString(body) + "." + enc.EncodeToString(sig), nil
}

// VerifyToken checks a sender token against the membership snapshot snap answers: the
// signature, the expiry (and that it is not further off than MaxTokenTTL), and that the key
// is a live workload, not a person's device, in the log. The error never says which part of
// the token was wrong beyond that; the caller answers 401.
func VerifyToken(tok string, snap func() *p2p.Snapshot, now time.Time) error {
	rest, ok := strings.CutPrefix(tok, TokenPrefix)
	if !ok || snap == nil {
		return errBadToken
	}
	b, s, ok := strings.Cut(rest, ".")
	if !ok {
		return errBadToken
	}
	enc := base64.RawURLEncoding
	body, err1 := enc.DecodeString(b)
	sig, err2 := enc.DecodeString(s)
	if err1 != nil || err2 != nil {
		return errBadToken
	}
	var tb tokenBody
	if json.Unmarshal(body, &tb) != nil {
		return errBadToken
	}
	key, err := hex.DecodeString(tb.K)
	if err != nil || len(key) < 2 || key[0] != p2p.KeyEd25519 || !p2p.VerifyDomain(key, signDomain, body, sig) {
		return errBadToken
	}
	if exp := time.Unix(tb.E, 0); !exp.After(now) || exp.After(now.Add(MaxTokenTTL)) {
		return errors.New("the intake token is expired or lives too long")
	}
	pub, err := lcrypto.UnmarshalEd25519PublicKey(key[1:])
	if err != nil {
		return errBadToken
	}
	id, err := peer.IDFromPublicKey(pub)
	if err != nil {
		return errBadToken
	}
	sn := snap()
	// A workload's grant names the peer itself as its person; a person's device names the
	// person, and its key does not write telemetry.
	if live, _ := sn.AdmitsAt(id, now); !live {
		return errors.New("the intake token's key is not an admitted workload")
	}
	if g, _ := sn.Lookup(id); g.Person != string(id) {
		return errors.New("the intake token's key is not an admitted workload")
	}
	return nil
}

var errBadToken = errors.New("the intake token is malformed or wrongly signed")
