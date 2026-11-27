package identity

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"slices"
	"time"

	"github.com/0x19/ahto/src/adapters"
	"github.com/0x19/ahto/src/p2p"
	identityv1 "github.com/0x19/ahto/src/pb/ahto/identity/v1"
	"github.com/0x19/ahto/src/protocol"
	"github.com/fxamacker/cbor/v2"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// Passkeys are WebAuthn Level 3 (https://www.w3.org/TR/webauthn-3/), verified here with
// no WebAuthn library: the client data, the authenticator data, an ES256 or EdDSA key and
// the attestation object's fmt and authData. Attestation statements other than "none"
// are not verified; the AAGUID is kept for a later policy (RFC 0014, chunk h).

const (
	// maxWebAuthn caps each WebAuthn input, in bytes, before it is parsed.
	maxWebAuthn = 16 << 10
	// maxCredID is the longest credential id (§6.5.1 Attested Credential Data).
	maxCredID = 1023
	// signCountFile holds the passkeys' signature counters, on this node only.
	signCountFile = "signcounts.json"
)

// Authenticator data flags (§6.1 Authenticator Data).
const (
	flagUP = 0x01 // user present
	flagUV = 0x04 // user verified
	flagBE = 0x08 // backup eligible
	flagBS = 0x10 // backed up
	flagAT = 0x40 // attested credential data follows
	flagED = 0x80 // extensions follow
)

// cborDec reads the attestation object and the COSE key only: no duplicate keys, no
// indefinite lengths, no tags, shallow and small.
var cborDec = func() cbor.DecMode {
	dm, err := cbor.DecOptions{
		DupMapKey:         cbor.DupMapKeyEnforcedAPF,
		IndefLength:       cbor.IndefLengthForbidden,
		TagsMd:            cbor.TagsForbidden,
		MaxNestedLevels:   4,
		MaxArrayElements:  16,
		MaxMapPairs:       16,
		FieldNameMatching: cbor.FieldNameMatchingCaseSensitive,
	}.DecMode()
	if err != nil {
		panic(err) // constant options
	}
	return dm
}()

// authData is the authenticator data a ceremony signs; id and key only on registration.
type authData struct {
	rpIDHash [32]byte
	flags    byte
	count    uint32
	aaguid   [16]byte
	id, key  []byte // the credential id (rawId) and the key, tagged as the log keeps it
}

func badAuthData(why string) error {
	return status.Error(codes.InvalidArgument, "the authenticator data "+why)
}

// parseAuthData reads authenticator data (§6.1 Authenticator Data), with attested
// credential data (§6.5.1) exactly when attested, an extensions map only when ED is set,
// and nothing after them.
func parseAuthData(b []byte, attested bool) (authData, error) {
	var a authData
	if len(b) < 37 {
		return a, badAuthData("is short")
	}
	a.rpIDHash, a.flags, a.count = [32]byte(b[:32]), b[32], binary.BigEndian.Uint32(b[33:37])
	rest := b[37:]
	if (a.flags&flagAT != 0) != attested {
		return a, badAuthData("carries a new credential on registration, and only then")
	}
	if attested {
		if len(rest) < 18 {
			return a, badAuthData("is short")
		}
		a.aaguid = [16]byte(rest[:16])
		n := int(binary.BigEndian.Uint16(rest[16:18]))
		if rest = rest[18:]; n == 0 || n > maxCredID || n > len(rest) {
			return a, badAuthData("has a credential id of a bad length")
		}
		a.id, rest = rest[:n], rest[n:]
		var err error
		if a.key, rest, err = coseKey(rest); err != nil {
			return a, err
		}
	}
	if a.flags&flagED != 0 {
		var ext map[string]cbor.RawMessage
		var err error
		if rest, err = cborDec.UnmarshalFirst(rest, &ext); err != nil {
			return a, badAuthData("has extensions that are not a CBOR map")
		}
	}
	if len(rest) != 0 {
		return a, badAuthData("has trailing bytes")
	}
	return a, nil
}

// coseKey reads a credential public key (RFC 9052, §6.5.1) and answers it tagged as the
// log keeps it, with what follows it. ES256 is EC2 on P-256 (crv 1), EdDSA OKP on
// Ed25519 (crv 6); crv is compared as its one-byte CBOR form, the only one CTAP2 writes.
func coseKey(b []byte) (key, rest []byte, err error) {
	var k struct {
		Kty int             `cbor:"1,keyasint"`
		Alg int             `cbor:"3,keyasint"`
		Crv cbor.RawMessage `cbor:"-1,keyasint"` // RSA keeps n here, so read it raw
		X   []byte          `cbor:"-2,keyasint"`
		Y   []byte          `cbor:"-3,keyasint"`
	}
	if rest, err = cborDec.UnmarshalFirst(b, &k); err != nil {
		return nil, nil, status.Error(codes.InvalidArgument, "the credential public key is not a COSE key")
	}
	switch {
	case k.Alg == -7 && k.Kty == 2 && bytes.Equal(k.Crv, []byte{1}) && len(k.X) == 32 && len(k.Y) == 32:
		key = append(append([]byte{p2p.KeyP256, 4}, k.X...), k.Y...)
		if _, err := ecdsa.ParseUncompressedPublicKey(elliptic.P256(), key[1:]); err != nil {
			return nil, nil, status.Error(codes.InvalidArgument, "the ES256 key is not a point on P-256")
		}
	case k.Alg == -8 && k.Kty == 1 && bytes.Equal(k.Crv, []byte{6}) && len(k.X) == 32 && k.Y == nil:
		key = append([]byte{p2p.KeyEd25519}, k.X...)
	case k.Alg == -7 || k.Alg == -8:
		return nil, nil, status.Error(codes.InvalidArgument, "the COSE key does not fit its algorithm")
	default:
		return nil, nil, status.Errorf(codes.InvalidArgument, "a passkey is ES256 (P-256) or EdDSA (Ed25519); COSE algorithm %d is refused", k.Alg)
	}
	return key, rest, nil
}

// attestation reads an attestation object (§6.5.4 Generating an Attestation Object) and
// its authenticator data. "none" has an empty statement (§8.7 None Attestation Statement
// Format); any other format's statement is not verified, so it proves nothing here.
func attestation(b []byte) (authData, error) {
	var o struct {
		Fmt      string          `cbor:"fmt"`
		AttStmt  cbor.RawMessage `cbor:"attStmt"`
		AuthData []byte          `cbor:"authData"`
	}
	switch err := cborDec.Unmarshal(b, &o); {
	case err != nil || o.Fmt == "":
		return authData{}, status.Error(codes.InvalidArgument, "the attestation object is not CBOR of fmt, attStmt and authData")
	case o.Fmt == "none" && !bytes.Equal(o.AttStmt, []byte{0xa0}):
		return authData{}, status.Error(codes.InvalidArgument, "a none attestation has an empty statement")
	}
	return parseAuthData(o.AuthData, true)
}

// check is the relying party's part of §7.1 Registering a New Credential and §7.2
// Verifying an Authentication Assertion: this rp id, the user present and verified, and
// BS only with BE.
func (a *authData) check(rpID string) error {
	switch {
	case a.rpIDHash != sha256.Sum256([]byte(rpID)):
		return status.Error(codes.Unauthenticated, "the authenticator data is for another relying party")
	case a.flags&flagUP == 0:
		return status.Error(codes.Unauthenticated, "the user was not present")
	case a.flags&flagUV == 0:
		return status.Error(codes.Unauthenticated, "user verification is required")
	case a.flags&(flagBE|flagBS) == flagBS:
		return badAuthData("is backed up but not backup eligible")
	}
	return nil
}

// clientData checks the client data JSON (§5.8.1 CollectedClientData) of a ceremony of
// type typ over nonce at origin. A cross-origin call is refused, so topOrigin never
// counts; tokenBinding is not checked (no browser sends it).
func clientData(b []byte, typ string, nonce []byte, origin string) error {
	var c struct {
		Type        string `json:"type"`
		Challenge   string `json:"challenge"`
		Origin      string `json:"origin"`
		CrossOrigin bool   `json:"crossOrigin"`
	}
	if err := jsonv2.Unmarshal(b, &c); err != nil {
		return status.Error(codes.InvalidArgument, "the client data is not JSON of type, challenge and origin")
	}
	got, err := base64.RawURLEncoding.Strict().DecodeString(c.Challenge)
	switch {
	case c.Type != typ:
		return status.Errorf(codes.Unauthenticated, "the client data is not of type %s", typ)
	case err != nil || !bytes.Equal(got, nonce):
		return status.Error(codes.Unauthenticated, "the client data is not over this challenge")
	case c.Origin != origin:
		return status.Error(codes.Unauthenticated, "the client data is from another origin")
	case c.CrossOrigin:
		return status.Error(codes.Unauthenticated, "a passkey is not used from a cross-origin frame")
	}
	return nil
}

// relyingParty is the caller's origin and its relying party id, the origin's host, so a
// passkey is for one host name and never its parent domain (§5.1.3 step 7, §7.1 step 9).
// The origin must be loopback or one of Origins: the node chooses its relying party.
func (s *Service) relyingParty(ctx context.Context) (string, string, error) {
	origin := md(ctx, protocol.MDOrigin)
	u, err := url.Parse(origin)
	switch {
	case err != nil || u.Hostname() == "":
		return "", "", status.Error(codes.FailedPrecondition, "a passkey needs a web origin")
	case !protocol.LoopbackOrigin(origin) && !slices.Contains(s.Origins, origin):
		return "", "", status.Error(codes.PermissionDenied, "passkeys are not used from this origin; list it in protocol.origins")
	}
	return origin, u.Hostname(), nil
}

// signed reports whether sig signs msg by key (§6.5.5 Signature Formats for Packed
// Attestation, FIDO U2F Attestation, and Assertion Signatures): an ES256 signature is
// ASN.1 DER over SHA-256, unlike the log's r || s; EdDSA signs msg itself.
func signed(key, msg, sig []byte) bool {
	switch {
	case len(key) == 0:
		return false
	case key[0] == p2p.KeyEd25519:
		return p2p.VerifyKey(key, msg, sig)
	case key[0] == p2p.KeyP256:
		pub, err := ecdsa.ParseUncompressedPublicKey(elliptic.P256(), key[1:])
		d := sha256.Sum256(msg)
		return err == nil && ecdsa.VerifyASN1(pub, d[:], sig)
	}
	return false
}

// sized refuses a WebAuthn input over maxWebAuthn.
func sized(bs ...[]byte) error {
	for _, b := range bs {
		if len(b) > maxWebAuthn {
			return status.Errorf(codes.InvalidArgument, "a WebAuthn input is at most %d bytes", maxWebAuthn)
		}
	}
	return nil
}

// assert verifies a passkey's assertion over a challenge of this node for the caller's
// origin (§7.2 Verifying an Authentication Assertion): the grant and key it signs in, or
// why not. credential_id is the rawId in base64url without padding; user_handle, when
// sent, is the person id's bytes. It spends nothing but moves the signature counter.
func (s *Service) assert(ctx context.Context, nonce []byte, a *identityv1.WebAuthnAssertion, now time.Time) (p2p.Grant, []byte, error) {
	if _, err := s.challenged(ctx, nonce, now); err != nil {
		return p2p.Grant{}, nil, err
	}
	origin, rp, err := s.relyingParty(ctx)
	if err != nil {
		return p2p.Grant{}, nil, err
	}
	cdj, raw, sig := a.GetClientDataJson(), a.GetAuthenticatorData(), a.GetSignature()
	if err := sized(cdj, raw, sig, a.GetUserHandle()); err != nil {
		return p2p.Grant{}, nil, err
	}
	id, err := base64.RawURLEncoding.Strict().DecodeString(a.GetCredentialId())
	if err != nil || len(id) == 0 || len(id) > maxCredID {
		return p2p.Grant{}, nil, status.Error(codes.InvalidArgument, "the credential id is the passkey's raw id in base64url")
	}
	if err := clientData(cdj, "webauthn.get", nonce, origin); err != nil {
		return p2p.Grant{}, nil, err
	}
	ad, err := parseAuthData(raw, false)
	if err != nil {
		return p2p.Grant{}, nil, err
	}
	if err := ad.check(rp); err != nil {
		return p2p.Grant{}, nil, err
	}
	snap := s.log.Snapshot()
	pk, _ := snap.Passkey(id)
	key := []byte(pk.Key)
	g, ok := snap.Credential(key)
	h := sha256.Sum256(cdj)
	if !ok || !signed(key, append(raw[:len(raw):len(raw)], h[:]...), sig) {
		return p2p.Grant{}, nil, status.Error(codes.Unauthenticated, "the assertion does not sign this challenge with a live passkey")
	}
	if uh := a.GetUserHandle(); len(uh) > 0 && string(uh) != g.Person {
		return p2p.Grant{}, nil, status.Error(codes.Unauthenticated, "the user handle names another person")
	}
	if err := s.counted(key, ad.count); err != nil {
		return p2p.Grant{}, nil, err
	}
	return g, key, nil
}

// counted moves key's signature counter to n (§6.1.1 Signature Counter Considerations):
// once either is not zero, n must be greater, or the passkey may be cloned. A synced
// passkey always says 0. The counters are this node's alone, in signCountFile, not the
// log's: another node holds its own, so a clone is caught per node.
func (s *Service) counted(key []byte, n uint32) error {
	k := hex.EncodeToString(key)
	s.mu.Lock()
	defer s.mu.Unlock()
	old := s.counts[k]
	switch {
	case n == 0 && old == 0:
		return nil
	case n <= old:
		return status.Error(codes.Unauthenticated, "the passkey's signature counter went back; it may be cloned")
	}
	s.counts[k] = n
	b, err := json.Marshal(s.counts)
	if err == nil {
		err = adapters.WriteAtomic(s.root, signCountFile, b)
	}
	if err != nil {
		s.counts[k] = old
		return status.Error(codes.Internal, "the signature counter was not stored")
	}
	return nil
}

// loadCounts reads the signature counters in root; none for no file.
func loadCounts(root *os.Root) (map[string]uint32, error) {
	counts := map[string]uint32{}
	b, err := root.ReadFile(signCountFile)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return counts, nil
	case err != nil:
		return nil, err
	}
	if err := json.Unmarshal(b, &counts); err != nil {
		return nil, fmt.Errorf("identity: %s: %w", signCountFile, err)
	}
	return counts, nil
}

// newKey is a credential proved over a challenge, as the credential and join entries take
// it: the key, the passkey id and AAGUID (nil, nil for a device key), the BE and BS flags,
// and the passkey's first signature count.
type newKey struct {
	f     [][]byte
	flags uint64
	count uint32
}

// credential checks a new credential over the challenge nonce of the network fp: a device
// key's possession signature, or a passkey's registration (§7.1 Registering a New
// Credential). It spends nothing.
func (s *Service) credential(ctx context.Context, fp string, nonce []byte, nc *identityv1.NewCredential) (newKey, error) {
	if r := nc.GetPasskey(); r != nil {
		origin, rp, err := s.relyingParty(ctx)
		if err != nil {
			return newKey{}, err
		}
		if err := sized(r.GetClientDataJson(), r.GetAttestationObject()); err != nil {
			return newKey{}, err
		}
		if err := clientData(r.GetClientDataJson(), "webauthn.create", nonce, origin); err != nil {
			return newKey{}, err
		}
		ad, err := attestation(r.GetAttestationObject())
		if err != nil {
			return newKey{}, err
		}
		if err := ad.check(rp); err != nil {
			return newKey{}, err
		}
		return newKey{f: [][]byte{ad.key, ad.id, ad.aaguid[:]}, flags: uint64(ad.flags & (flagBE | flagBS)), count: ad.count}, nil
	}
	dk := nc.GetDeviceKey()
	switch {
	case dk == nil:
		return newKey{}, status.Error(codes.InvalidArgument, "a new credential is a device key or a passkey")
	case dk.GetTransportRole() != identityv1.TransportRole_TRANSPORT_ROLE_UNSPECIFIED:
		return newKey{}, status.Error(codes.Unimplemented, "a person's credential is not a node of the network")
	case dk.GetKeyType() != identityv1.KeyType_KEY_TYPE_ED25519 && dk.GetKeyType() != identityv1.KeyType_KEY_TYPE_P256:
		return newKey{}, status.Error(codes.InvalidArgument, "the key type is ed25519 or P-256")
	}
	key := append([]byte{byte(dk.GetKeyType())}, dk.GetPublicKey()...)
	digest := sha256.Sum256(PossessionText(fp, nonce, key))
	if !p2p.VerifyKey(key, digest[:], dk.GetSignature()) {
		return newKey{}, status.Error(codes.Unauthenticated, "the signature does not prove this key over the challenge")
	}
	return newKey{f: [][]byte{key, nil, nil}}, nil
}
