package identity

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/fxamacker/cbor/v2"
	"github.com/google/uuid"
	identityv1 "github.com/inorbithr/ahto/sdk/go/ahto/identity/v1"
	"github.com/inorbithr/ahto/src/p2p"
	"github.com/inorbithr/ahto/src/protocol"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

// passkey is a software authenticator: it writes the client data, authenticator data,
// attestation object and assertion a browser and a platform authenticator would. Its
// fields are what a test bends.
type passkey struct {
	key    crypto.Signer // *ecdsa.PrivateKey (ES256) or ed25519.PrivateKey (EdDSA)
	id     []byte        // the raw credential id
	user   []byte        // user.id at registration, user_handle in an assertion
	aaguid [16]byte
	flags  byte
	count  uint32
	rp     string // the rp id hashed into the authenticator data
	typ    string // "" is the ceremony's own
	origin string
	cross  bool
	extra  []byte // after the authenticator data
	cose   []byte // nil is the key's own COSE key
	alg    int    // 0 is the key's polymorphic COSE algorithm (-7, -8)
	fmt    string
	stmt   map[string]any
	rs     bool      // ES256 as r || s, not ASN.1 DER
	att    *attester // nil writes fmt and stmt as they are; else the packed statement it signs
}

func newPasskey(t testing.TB, ed bool) *passkey {
	t.Helper()
	pk := &passkey{id: make([]byte, 32), flags: flagUP | flagUV, rp: "app.example", origin: origin, fmt: "none", stmt: map[string]any{}}
	_, _ = rand.Read(pk.id)
	_, _ = rand.Read(pk.aaguid[:])
	var err error
	if ed {
		_, pk.key, err = ed25519.GenerateKey(rand.Reader)
	} else {
		pk.key, err = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	}
	if err != nil {
		t.Fatal(err)
	}
	return pk
}

// tagged is the key as the log keeps it.
func (pk *passkey) tagged() []byte {
	k, _ := p2p.KeyV2(pk.key)
	return k
}

func (pk *passkey) coseKey() []byte {
	if pk.cose != nil {
		return pk.cose
	}
	k := pk.tagged()
	m := map[int]any{1: 1, 3: -8, -1: 6, -2: k[1:]}
	if k[0] == p2p.KeyP256 {
		m = map[int]any{1: 2, 3: -7, -1: 1, -2: k[2:34], -3: k[34:]}
	}
	if pk.alg != 0 {
		m[3] = pk.alg
	}
	b, _ := cbor.Marshal(m)
	return b
}

func (pk *passkey) authData(attested bool) []byte {
	h := sha256.Sum256([]byte(pk.rp))
	flags := pk.flags
	if attested {
		flags |= flagAT
	}
	b := binary.BigEndian.AppendUint32(append(h[:], flags), pk.count)
	if attested {
		b = append(binary.BigEndian.AppendUint16(append(b, pk.aaguid[:]...), uint16(len(pk.id))), pk.id...)
		b = append(b, pk.coseKey()...)
	}
	return append(b, pk.extra...)
}

func (pk *passkey) clientData(typ string, nonce []byte) []byte {
	if pk.typ != "" {
		typ = pk.typ
	}
	b, _ := json.Marshal(map[string]any{
		"type": typ, "challenge": base64.RawURLEncoding.EncodeToString(nonce), "origin": pk.origin, "crossOrigin": pk.cross,
	})
	return b
}

func (pk *passkey) register(nonce []byte) *identityv1.NewCredential {
	ad, cdj := pk.authData(true), pk.clientData("webauthn.create", nonce)
	format, stmt := pk.fmt, pk.stmt
	if pk.att != nil {
		format, stmt = "packed", pk.att.statement(ad, cdj)
	}
	att, _ := cbor.Marshal(map[string]any{"fmt": format, "attStmt": stmt, "authData": ad})
	return &identityv1.NewCredential{Key: &identityv1.NewCredential_Passkey{Passkey: &identityv1.WebAuthnRegistration{
		ClientDataJson: cdj, AttestationObject: att,
	}}}
}

func (pk *passkey) assert(nonce []byte) *identityv1.WebAuthnAssertion {
	ad, cdj := pk.authData(false), pk.clientData("webauthn.get", nonce)
	h := sha256.Sum256(cdj)
	msg := append(ad[:len(ad):len(ad)], h[:]...)
	var sig []byte
	switch k := pk.key.(type) {
	case ed25519.PrivateKey:
		sig = ed25519.Sign(k, msg)
	case *ecdsa.PrivateKey:
		d := sha256.Sum256(msg)
		if pk.rs {
			r, s, _ := ecdsa.Sign(rand.Reader, k, d[:])
			sig = make([]byte, 64)
			r.FillBytes(sig[:32])
			s.FillBytes(sig[32:])
		} else {
			sig, _ = ecdsa.SignASN1(rand.Reader, k, d[:])
		}
	}
	return &identityv1.WebAuthnAssertion{
		CredentialId: base64.RawURLEncoding.EncodeToString(pk.id), ClientDataJson: cdj, AuthenticatorData: ad, Signature: sig, UserHandle: pk.user,
	}
}

func (f *fixture) nonce(t testing.TB, c context.Context) []byte {
	t.Helper()
	ch, err := f.client.CreateSignInChallenge(c, &identityv1.CreateSignInChallengeRequest{})
	if err != nil {
		t.Fatal(err)
	}
	return ch.GetNonce()
}

// passkeyIn signs in with pk's assertion over nonce from c, and answers the session secret.
func (f *fixture) passkeyIn(c context.Context, pk *passkey, nonce []byte) (*identityv1.VerifySignInResponse, string, error) {
	var hdr metadata.MD
	resp, err := f.client.VerifySignIn(c, &identityv1.VerifySignInRequest{
		Nonce: nonce, Proof: &identityv1.VerifySignInRequest_Passkey{Passkey: pk.assert(nonce)},
	}, grpc.Header(&hdr))
	return resp, setSession(hdr), err
}

// join accepts a fresh member invite of the admin session as with pk, whose user.id
// becomes the joined person's id, and answers that person and the session secret.
func (f *fixture) join(t testing.TB, as context.Context, pk *passkey) (string, string) {
	t.Helper()
	inv, err := f.client.CreateInvite(as, &identityv1.CreateInviteRequest{Role: identityv1.Role_ROLE_MEMBER})
	if err != nil {
		t.Fatal(err)
	}
	c := ctx(origin, "")
	nonce := f.nonce(t, c)
	pk.user = []byte(joinID(nonce))
	var hdr metadata.MD
	resp, err := f.client.AcceptInvite(c, &identityv1.AcceptInviteRequest{Token: inv.GetToken(), Nonce: nonce, Credential: pk.register(nonce)}, grpc.Header(&hdr))
	if err != nil {
		t.Fatal(err)
	}
	if p := resp.GetPerson().GetId(); p != string(pk.user) {
		t.Fatalf("joined as %q, the passkey's user.id is %q", p, pk.user)
	}
	return resp.GetPerson().GetId(), setSession(hdr)
}

// addPasskey binds pk to the person of the session secret.
func (f *fixture) addPasskey(t *testing.T, secret string, pk *passkey) (*identityv1.Credential, error) {
	t.Helper()
	c := ctx(origin, sessionID(t, secret))
	nonce := f.nonce(t, c)
	resp, err := f.client.AddCredential(c, &identityv1.AddCredentialRequest{Nonce: nonce, Credential: pk.register(nonce)})
	return resp.GetCredential(), err
}

// passkeyFixture is a fixture that commits, with an admin session.
func passkeyFixture(t *testing.T) (*fixture, context.Context) {
	t.Helper()
	f := newFixture(t)
	f.writes()
	admin := f.person(t, "admin", RoleAdmin, "")
	return f, ctx(origin, sessionID(t, f.session(t, admin)))
}

// A passkey of each algorithm, by its polymorphic and its fully specified name (RFC 9864),
// joins with an invite, signs in, adds a second passkey that signs in too, and a revoked
// one signs in no more. A replayed assertion is refused.
func TestPasskey(t *testing.T) {
	for name, tc := range map[string]struct {
		ed  bool
		alg int
	}{"ES256": {false, 0}, "EdDSA": {true, 0}, "ESP256": {false, -9}, "Ed25519": {true, -19}} {
		t.Run(name, func(t *testing.T) {
			ed := tc.ed
			f, as := passkeyFixture(t)
			pk := newPasskey(t, ed)
			pk.alg = tc.alg
			pk.flags |= flagBE | flagBS
			p, secret := f.join(t, as, pk)
			snap := f.log.Snapshot()
			if g, ok := snap.Credential(pk.tagged()); !ok || g.Person != p || g.Roles != RoleMember {
				t.Fatalf("the log binds %v %v", g, ok)
			}
			if got, ok := snap.Passkey(pk.id); !ok || got.Key != string(pk.tagged()) || got.AAGUID != pk.aaguid || got.Flags != flagBE|flagBS {
				t.Fatalf("the passkey is kept as %v %v", got, ok)
			}

			c := ctx(origin, "")
			nonce := f.nonce(t, c)
			resp, s2, err := f.passkeyIn(c, pk, nonce)
			if err != nil || resp.GetPerson().GetId() != p || s2 == "" || s2 == secret {
				t.Fatalf("passkey sign-in: %v %q %v", resp, s2, err)
			}
			_, _, err = f.passkeyIn(c, pk, nonce)
			code(t, err, codes.Unauthenticated) // the challenge was used already

			second := newPasskey(t, !ed)
			second.user = []byte(p)
			cred, err := f.addPasskey(t, secret, second)
			if err != nil {
				t.Fatal(err)
			}
			if cred.GetKind() != identityv1.Credential_KIND_PASSKEY || cred.GetPersonId() != p || cred.GetId() != hexKey(second.tagged()) ||
				cred.GetAaguid() != uuid.UUID(second.aaguid).String() || cred.GetKeyType() != identityv1.KeyType(second.tagged()[0]) {
				t.Fatalf("added %v", cred)
			}
			if resp, _, err := f.passkeyIn(c, second, f.nonce(t, c)); err != nil || resp.GetPerson().GetId() != p {
				t.Fatalf("the added passkey signs in: %v %v", resp, err)
			}
			_, err = f.addPasskey(t, secret, second)
			code(t, err, codes.FailedPrecondition) // bound already

			if _, err := f.client.Revoke(as, &identityv1.RevokeRequest{Target: &identityv1.RevokeRequest_CredentialId{CredentialId: hexKey(second.tagged())}}); err != nil {
				t.Fatal(err)
			}
			_, _, err = f.passkeyIn(c, second, f.nonce(t, c))
			code(t, err, codes.Unauthenticated)
			if _, _, err := f.passkeyIn(c, pk, f.nonce(t, c)); err != nil {
				t.Fatalf("the other passkey still signs in: %v", err)
			}
		})
	}
}

// Each check of an assertion refuses its own fault, for both algorithms; extensions are
// read when ED says so.
func TestPasskeyAssertionRefused(t *testing.T) {
	for name, ed := range map[string]bool{"ES256": false, "EdDSA": true} {
		t.Run(name, func(t *testing.T) {
			f, as := passkeyFixture(t)
			good := newPasskey(t, ed)
			p, _ := f.join(t, as, good)
			c := ctx(origin, "")
			ext, _ := cbor.Marshal(map[string]any{"credProps": true})
			cases := map[string]struct {
				bend func(*passkey)
				want codes.Code
			}{
				"wrong type":         {func(pk *passkey) { pk.typ = "webauthn.create" }, codes.Unauthenticated},
				"wrong origin":       {func(pk *passkey) { pk.origin = "https://evil.example" }, codes.Unauthenticated},
				"cross origin":       {func(pk *passkey) { pk.cross = true }, codes.Unauthenticated},
				"wrong rp id hash":   {func(pk *passkey) { pk.rp = "evil.example" }, codes.Unauthenticated},
				"user not present":   {func(pk *passkey) { pk.flags = flagUV }, codes.Unauthenticated},
				"user not verified":  {func(pk *passkey) { pk.flags = flagUP }, codes.Unauthenticated},
				"backed up only":     {func(pk *passkey) { pk.flags |= flagBS }, codes.InvalidArgument},
				"trailing bytes":     {func(pk *passkey) { pk.extra = []byte{0} }, codes.InvalidArgument},
				"extensions not map": {func(pk *passkey) { pk.flags, pk.extra = pk.flags|flagED, []byte{1} }, codes.InvalidArgument},
				"attested data":      {func(pk *passkey) { pk.flags |= flagAT }, codes.InvalidArgument},
				"another person":     {func(pk *passkey) { pk.user = []byte("admin") }, codes.Unauthenticated},
				"unknown id":         {func(pk *passkey) { pk.id = []byte("unknown") }, codes.Unauthenticated},
				"empty id":           {func(pk *passkey) { pk.id = nil }, codes.InvalidArgument},
				"another key":        {func(pk *passkey) { pk.key = newPasskey(t, ed).key }, codes.Unauthenticated},
				"r || s":             {func(pk *passkey) { pk.rs = true }, codes.Unauthenticated},
				"extensions":         {func(pk *passkey) { pk.flags, pk.extra = pk.flags|flagED, ext }, codes.OK},
				"no user handle":     {func(pk *passkey) { pk.user = nil }, codes.OK},
			}
			for name, tc := range cases {
				if ed && name == "r || s" {
					continue
				}
				pk := *good
				tc.bend(&pk)
				resp, _, err := f.passkeyIn(c, &pk, f.nonce(t, c))
				if status.Code(err) != tc.want || (err == nil && resp.GetPerson().GetId() != p) {
					t.Errorf("%s: %v %v; want %v", name, resp, err, tc.want)
				}
			}
			var hdr metadata.MD
			nonce := f.nonce(t, c)
			a := good.assert(nonce)
			a.CredentialId = base64.RawURLEncoding.EncodeToString(good.id) + "="
			_, err := f.client.VerifySignIn(c, &identityv1.VerifySignInRequest{Nonce: nonce, Proof: &identityv1.VerifySignInRequest_Passkey{Passkey: a}}, grpc.Header(&hdr))
			code(t, err, codes.InvalidArgument) // padded base64url is not the encoding
		})
	}
}

// A credential that lasts needs a sign-in from the last five minutes: an older session is
// refused until it reauthenticates, then binds.
func TestAddCredentialFresh(t *testing.T) {
	f, as := passkeyFixture(t)
	first := newPasskey(t, false)
	_, secret := f.join(t, as, first)
	f.clock = f.clock.Add(freshProof + time.Second)
	pk := newPasskey(t, true)
	_, err := f.addPasskey(t, secret, pk)
	code(t, err, codes.Unauthenticated)
	if _, ok := f.log.Snapshot().Passkey(pk.id); ok {
		t.Fatal("a stale session bound a passkey")
	}
	c := ctx(origin, sessionID(t, secret))
	if _, _, err := f.passkeyIn(c, first, f.nonce(t, c)); err != nil {
		t.Fatal(err)
	}
	if _, err := f.addPasskey(t, secret, pk); err != nil {
		t.Fatalf("after a reauth: %v", err)
	}
}

// A device key is added with a challenge that lives five minutes and works once: an expired
// one and a replayed one are refused and bind nothing (`ahto identity add-key`, 2026-12-12).
func TestAddDeviceKeyNonce(t *testing.T) {
	f := newFixture(t)
	f.writes()
	admin := f.person(t, "owner", RoleAdmin, "")
	challenge := func(c context.Context) *identityv1.CreateSignInChallengeResponse {
		ch, err := f.client.CreateSignInChallenge(c, &identityv1.CreateSignInChallengeRequest{})
		if err != nil {
			t.Fatal(err)
		}
		return ch
	}
	oldCh := challenge(ctx(origin, ""))
	f.clock = f.clock.Add(time.Minute)
	c := ctx(origin, sessionID(t, f.session(t, admin))) // a session fresher than the challenge
	add := func(ch *identityv1.CreateSignInChallengeResponse, k *ecdsa.PrivateKey) error {
		pk, _ := p2p.KeyV2(k)
		digest := sha256.Sum256(PossessionText(ch.GetNetworkFingerprint(), ch.GetNonce(), pk))
		r, ss, _ := ecdsa.Sign(rand.Reader, k, digest[:])
		sig := make([]byte, 64)
		r.FillBytes(sig[:32])
		ss.FillBytes(sig[32:])
		_, err := f.client.AddCredential(c, &identityv1.AddCredentialRequest{Nonce: ch.GetNonce(), Credential: &identityv1.NewCredential{
			Key: &identityv1.NewCredential_DeviceKey{DeviceKey: &identityv1.DeviceKey{KeyType: identityv1.KeyType(pk[0]), PublicKey: pk[1:], Signature: sig}}}})
		return err
	}
	k1, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	k2, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)

	f.clock = f.clock.Add(4*time.Minute + 10*time.Second) // the session is 4m10s old, the challenge past its five minutes
	err := add(oldCh, k1)
	if status.Code(err) != codes.Unauthenticated || !strings.Contains(err.Error(), "expired") {
		t.Fatalf("an expired nonce: %v", err)
	}
	fresh := challenge(c)
	if err := add(fresh, k1); err != nil {
		t.Fatalf("a fresh nonce: %v", err)
	}
	code(t, add(fresh, k2), codes.Unauthenticated) // a replay with another key and a good proof
}

// Each check of a registration refuses its own fault and binds nothing; RS256 is refused
// by name, and an attestation statement other than none is accepted unverified.
func TestPasskeyRegistrationRefused(t *testing.T) {
	f, as := passkeyFixture(t)
	_, secret := f.join(t, as, newPasskey(t, false))
	rsa, _ := cbor.Marshal(map[int]any{1: 3, 3: -257, -1: make([]byte, 256), -2: []byte{1, 0, 1}})
	offCurve, _ := cbor.Marshal(map[int]any{1: 2, 3: -7, -1: 1, -2: make([]byte, 32), -3: make([]byte, 32)})
	okpAsEC, _ := cbor.Marshal(map[int]any{1: 1, 3: -7, -1: 6, -2: make([]byte, 32)})
	ecAsOKP, _ := cbor.Marshal(map[int]any{1: 2, 3: -19, -1: 1, -2: make([]byte, 32), -3: make([]byte, 32)})
	identity := make([]byte, 32) // the Ed25519 identity point, which every signature fits
	identity[0] = 1
	smallOrder, _ := cbor.Marshal(map[int]any{1: 1, 3: -8, -1: 6, -2: identity})
	cases := map[string]struct {
		bend func(*passkey)
		want codes.Code
		msg  string
	}{
		"wrong type":        {func(pk *passkey) { pk.typ = "webauthn.get" }, codes.Unauthenticated, ""},
		"wrong origin":      {func(pk *passkey) { pk.origin = "https://evil.example" }, codes.Unauthenticated, ""},
		"cross origin":      {func(pk *passkey) { pk.cross = true }, codes.Unauthenticated, ""},
		"wrong rp id hash":  {func(pk *passkey) { pk.rp = "evil.example" }, codes.Unauthenticated, ""},
		"user not present":  {func(pk *passkey) { pk.flags = flagUV }, codes.Unauthenticated, ""},
		"user not verified": {func(pk *passkey) { pk.flags = flagUP }, codes.Unauthenticated, ""},
		"RS256":             {func(pk *passkey) { pk.cose = rsa }, codes.InvalidArgument, "COSE algorithm -257 is refused"},
		"off the curve":     {func(pk *passkey) { pk.cose = offCurve }, codes.InvalidArgument, "off its curve or weak"},
		"small order":       {func(pk *passkey) { pk.cose = smallOrder }, codes.InvalidArgument, "off its curve or weak"},
		"key of another":    {func(pk *passkey) { pk.cose = okpAsEC }, codes.InvalidArgument, "does not fit its algorithm"},
		"EC2 as Ed25519":    {func(pk *passkey) { pk.cose = ecAsOKP }, codes.InvalidArgument, "does not fit its algorithm"},
		"trailing bytes":    {func(pk *passkey) { pk.extra = []byte{0} }, codes.InvalidArgument, "trailing bytes"},
		"empty id":          {func(pk *passkey) { pk.id = nil }, codes.InvalidArgument, "bad length"},
		"long id":           {func(pk *passkey) { pk.id = make([]byte, p2p.MaxPasskeyID+1) }, codes.InvalidArgument, "bad length"},
		"none with a stmt":  {func(pk *passkey) { pk.stmt = map[string]any{"sig": []byte{1}} }, codes.InvalidArgument, "empty statement"},
		"no fmt":            {func(pk *passkey) { pk.fmt = "" }, codes.InvalidArgument, ""},
	}
	for name, tc := range cases {
		pk := newPasskey(t, false)
		tc.bend(pk)
		_, err := f.addPasskey(t, secret, pk)
		if status.Code(err) != tc.want || !strings.Contains(status.Convert(err).Message(), tc.msg) {
			t.Errorf("%s: %v; want %v %q", name, err, tc.want, tc.msg)
		}
		if _, ok := f.log.Snapshot().Passkey(pk.id); ok && len(pk.id) > 0 {
			t.Errorf("%s: the passkey was bound", name)
		}
	}

	// Not an attested authenticator data: an assertion's data in an attestation object.
	pk := newPasskey(t, false)
	c := ctx(origin, sessionID(t, secret))
	nonce := f.nonce(t, c)
	att, _ := cbor.Marshal(map[string]any{"fmt": "none", "attStmt": map[string]any{}, "authData": pk.authData(false)})
	_, err := f.client.AddCredential(c, &identityv1.AddCredentialRequest{Nonce: nonce, Credential: &identityv1.NewCredential{
		Key: &identityv1.NewCredential_Passkey{Passkey: &identityv1.WebAuthnRegistration{ClientDataJson: pk.clientData("webauthn.create", nonce), AttestationObject: att}},
	}})
	code(t, err, codes.InvalidArgument)

	packed := newPasskey(t, true)
	packed.fmt, packed.stmt = "packed", map[string]any{"alg": -8, "sig": []byte{1}}
	if cred, err := f.addPasskey(t, secret, packed); err != nil || cred.GetAaguid() != uuid.UUID(packed.aaguid).String() {
		t.Fatalf("a packed passkey, statement unverified: %v %v", cred, err)
	}
}

// A counter that is not zero only moves up, on this node and across its restart; a synced
// passkey that always says 0 signs in again and again, until it once says more.
func TestPasskeyCounter(t *testing.T) {
	f, as := passkeyFixture(t)
	c := ctx(origin, "")
	pk := newPasskey(t, false)
	pk.count = 5
	f.join(t, as, pk)
	try := func(n uint32, want codes.Code) {
		t.Helper()
		pk.count = n
		_, _, err := f.passkeyIn(c, pk, f.nonce(t, c))
		code(t, err, want)
	}
	try(5, codes.Unauthenticated)
	try(4, codes.Unauthenticated)
	try(0, codes.Unauthenticated)
	try(6, codes.OK)
	f.boot(t)
	f.writes()
	try(6, codes.Unauthenticated)
	try(7, codes.OK)

	synced := newPasskey(t, true)
	f.join(t, as, synced)
	pk = synced
	try(0, codes.OK)
	try(0, codes.OK)
	try(3, codes.OK)
	try(0, codes.Unauthenticated)
}

// An authenticators entry is checked when a passkey binds and again at every sign-in, as
// it may come after the passkey bound: an unlisted AAGUID is refused both times, a synced
// passkey is refused under RefuseSynced, and a listed one still signs in. A refused sign-in
// does not move the counter.
func TestPasskeyAuthenticators(t *testing.T) {
	f, as := passkeyFixture(t)
	c := ctx(origin, "")
	listed, other := newPasskey(t, false), newPasskey(t, true)
	listed.flags |= flagBE
	f.join(t, as, listed)
	_, secret := f.join(t, as, other)
	f.add(t, f.admin, p2p.Draft{Kind: p2p.KindAuthenticators, Arg: p2p.RefuseSynced, F: [][]byte{listed.aaguid[:]}})
	try := func(pk *passkey, want codes.Code) {
		t.Helper()
		_, _, err := f.passkeyIn(c, pk, f.nonce(t, c))
		code(t, err, want)
	}
	try(other, codes.PermissionDenied)
	try(listed, codes.OK)
	listed.flags |= flagBS
	listed.count = 1
	try(listed, codes.PermissionDenied)
	listed.flags &^= flagBS
	try(listed, codes.OK) // the refused count of 1 did not stick

	unlisted := newPasskey(t, true)
	if _, err := f.addPasskey(t, secret, unlisted); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("an unlisted passkey bound: %v", err)
	}
	f.add(t, f.admin, p2p.Draft{Kind: p2p.KindAuthenticators, F: [][]byte{nil}})
	try(other, codes.OK)
	if _, err := f.addPasskey(t, secret, unlisted); err != nil {
		t.Fatalf("any authenticator, yet: %v", err)
	}
}

// A policy that now refuses a signed-in passkey ends its session at the next call, and a
// later policy that allows it again does not bring the session back.
func TestPasskeyRefusedEndsSession(t *testing.T) {
	f, as := passkeyFixture(t)
	g, _ := f.gateway(t)
	ping, _ := g.Lookup("base.Ping")
	synced := newPasskey(t, false)
	synced.flags |= flagBE | flagBS
	f.join(t, as, synced)
	c := ctx(origin, "")
	_, secret, err := f.passkeyIn(c, synced, f.nonce(t, c))
	if err != nil {
		t.Fatal(err)
	}
	cl := caller(t, secret)
	authorize := func(name string, want codes.Code) {
		t.Helper()
		if _, err := f.svc.Authorize(cl, ping, nil); status.Code(err) != want {
			t.Fatalf("%s: %v, want %v", name, err, want)
		}
	}
	authorize("signed in", codes.OK)
	f.add(t, f.admin, p2p.Draft{Kind: p2p.KindAuthenticators, Arg: p2p.RefuseSynced, F: [][]byte{nil}})
	authorize("refused", codes.Unauthenticated)
	f.add(t, f.admin, p2p.Draft{Kind: p2p.KindAuthenticators, F: [][]byte{nil}})
	authorize("allowed again", codes.Unauthenticated)
	if _, _, err := f.passkeyIn(c, synced, f.nonce(t, c)); err != nil {
		t.Fatalf("signing in again: %v", err)
	}
}

// The enterprise tap: an idle session is renewed by the passkey it signed in with, not by
// another passkey of the same person nor by another person's; the tap never moves its
// 24 hours.
func TestPasskeyEnterpriseTap(t *testing.T) {
	f, as := passkeyFixture(t)
	g, _ := f.gateway(t)
	ping, _ := g.Lookup("base.Ping")
	a, b, other := newPasskey(t, false), newPasskey(t, true), newPasskey(t, false)
	p, joined := f.join(t, as, a)
	b.user = []byte(p)
	if _, err := f.addPasskey(t, joined, b); err != nil {
		t.Fatal(err)
	}
	f.join(t, as, other)
	f.add(t, f.admin, p2p.Draft{Kind: p2p.KindPolicy, Arg: uint64(enterpriseIdle / time.Second), F: [][]byte{[]byte(enterprise), {0}}})

	start := f.clock
	_, secret, err := f.passkeyIn(ctx(origin, ""), a, f.nonce(t, ctx(origin, "")))
	if err != nil {
		t.Fatal(err)
	}
	cl, id := caller(t, secret), sessionID(t, secret)
	authorize := func(want codes.Code) {
		t.Helper()
		if _, err := f.svc.Authorize(cl, ping, nil); status.Code(err) != want {
			t.Fatalf("Ping at %v: %v; want %v", f.clock.Sub(start), err, want)
		}
	}
	authorize(codes.OK)
	f.clock = start.Add(enterpriseIdle + time.Second)
	authorize(codes.Unauthenticated)
	c := ctx(origin, id)
	for _, pk := range []*passkey{b, other} {
		_, _, err := f.passkeyIn(c, pk, f.nonce(t, c))
		code(t, err, codes.PermissionDenied)
	}
	authorize(codes.Unauthenticated)
	resp, again, err := f.passkeyIn(c, a, f.nonce(t, c))
	if err != nil || again != "" || resp.GetSession().GetId() != id || resp.GetSession().GetNeedsReauth() ||
		!resp.GetSession().GetExpiresAt().AsTime().Equal(start.Add(enterpriseLife)) {
		t.Fatalf("the tap: %q %v %v", again, resp.GetSession(), err)
	}
	authorize(codes.OK)
	f.clock = start.Add(enterpriseLife - time.Second)
	_, _, err = f.passkeyIn(c, a, f.nonce(t, c))
	if err != nil {
		t.Fatal(err)
	}
	f.clock = start.Add(enterpriseLife)
	authorize(codes.Unauthenticated)
}

// p256 signs a digest with P-256 as r || s, the log's form, or in ASN.1 DER, WebAuthn's.
type p256 struct {
	*ecdsa.PrivateKey
	der bool
}

func (k p256) Sign(rnd io.Reader, digest []byte, _ crypto.SignerOpts) ([]byte, error) {
	if k.der {
		return ecdsa.SignASN1(rnd, k.PrivateKey, digest)
	}
	r, s, err := ecdsa.Sign(rnd, k.PrivateKey, digest)
	sig := make([]byte, 64)
	r.FillBytes(sig[:32])
	s.FillBytes(sig[32:])
	return sig, err
}

// A P-256 device key signs r || s, as the log does, and its ASN.1 DER form is refused on
// sign-in and on a proof of possession; a passkey's ES256 is the other way round
// (TestPasskeyAssertionRefused).
func TestP256SignatureForm(t *testing.T) {
	f, as := passkeyFixture(t)
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	key, _ := p2p.KeyV2(k)
	f.add(t, f.admin, p2p.Draft{Kind: p2p.KindCredential, F: [][]byte{[]byte("admin"), key, nil, nil}})
	c := ctx(origin, "")
	_, _, err = f.signIn(c, p256{k, true}, origin)
	code(t, err, codes.Unauthenticated)
	_, _, err = f.signIn(c, p256{k, false}, origin)
	code(t, err, codes.OK)

	j, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	for _, tc := range []struct {
		der  bool
		want codes.Code
	}{{true, codes.Unauthenticated}, {false, codes.OK}} {
		inv, err := f.client.CreateInvite(as, &identityv1.CreateInviteRequest{Role: identityv1.Role_ROLE_MEMBER})
		if err != nil {
			t.Fatal(err)
		}
		_, _, err = f.accept(c, inv.GetToken(), p256{j, tc.der}, possession)
		code(t, err, tc.want)
	}
}

// The attestation object and authenticator data parsers take any bytes: a refusal is
// InvalidArgument, and what they accept is a well-formed passkey. The seeds are the
// software authenticator's own ceremonies.
func FuzzWebAuthn(f *testing.F) {
	nonce := make([]byte, nonceLen)
	for _, ed := range []bool{false, true} {
		pk := newPasskey(f, ed)
		f.Add(pk.register(nonce).GetPasskey().GetAttestationObject())
		f.Add(pk.authData(true))
		f.Add(pk.authData(false))
		pk.flags |= flagED
		pk.extra, _ = cbor.Marshal(map[string]any{"credProps": true})
		f.Add(pk.authData(true))
	}
	refused := func(t *testing.T, err error) {
		t.Helper()
		if c := status.Code(err); c != codes.InvalidArgument {
			t.Fatalf("refused with %v: %v", c, err)
		}
	}
	f.Fuzz(func(t *testing.T, b []byte) {
		for _, attested := range []bool{false, true} {
			a, err := parseAuthData(b, attested)
			switch {
			case err != nil:
				refused(t, err)
			case attested != (a.flags&flagAT != 0) || attested != (a.key != nil) || attested != (len(a.id) > 0):
				t.Fatalf("accepted %x as attested=%v: %+v", b, attested, a)
			}
		}
		a, _, err := attestation(b, [32]byte{}, nil, time.Time{})
		if err != nil {
			refused(t, err)
			return
		}
		if len(a.id) == 0 || len(a.id) > p2p.MaxPasskeyID || len(a.key) < 2 || (a.key[0] != p2p.KeyEd25519 && a.key[0] != p2p.KeyP256) {
			t.Fatalf("accepted %x: %+v", b, a)
		}
	})
}

// TestPasskeyOrigin: a passkey is for the host its origin names, so the node uses one
// only from a loopback origin or one it lists in protocol.origins, never from an origin
// a request claims on its own.
func TestPasskeyOrigin(t *testing.T) {
	f, as := passkeyFixture(t)
	good := newPasskey(t, false)
	f.join(t, as, good)
	evil := ctx("https://evil.example", "")
	pk := *good
	pk.origin, pk.rp = "https://evil.example", "evil.example"
	_, _, err := f.passkeyIn(evil, &pk, f.nonce(t, evil))
	code(t, err, codes.PermissionDenied)

	s := &Service{Origins: []string{origin}}
	for in, want := range map[string]string{
		"http://localhost:8080": "localhost", "http://127.0.0.1:8080": "127.0.0.1",
		origin: "app.example", "https://app.example:8443": "", "https://evil.example": "", "": "",
	} {
		c := metadata.NewIncomingContext(context.Background(), metadata.Pairs(protocol.MDOrigin, in))
		_, rp, err := s.relyingParty(c)
		if rp != want || (want == "") != (err != nil) {
			t.Errorf("%q: %q %v; want %q", in, rp, err, want)
		}
	}
}

// ListCredentials answers a member its own credentials, a passkey with its AAGUID, and an
// admin the whole network's in pages ordered by key.
func TestListCredentials(t *testing.T) {
	f, as := passkeyFixture(t)
	pk := newPasskey(t, false)
	p, secret := f.join(t, as, pk)
	mine, err := f.client.ListCredentials(ctx(origin, sessionID(t, secret)), &identityv1.ListCredentialsRequest{})
	if err != nil || mine.GetTotalSize() != 1 || len(mine.GetCredentials()) != 1 || mine.GetNextPageToken() != "" {
		t.Fatalf("own credentials: %v %v", mine, err)
	}
	if c := mine.GetCredentials()[0]; c.GetKind() != identityv1.Credential_KIND_PASSKEY || c.GetPersonId() != p || c.GetId() != hexKey(pk.tagged()) ||
		c.GetAaguid() != uuid.UUID(pk.aaguid).String() || c.GetState() != identityv1.State_STATE_ACTIVE {
		t.Fatalf("own passkey listed as %v", c)
	}

	first, err := f.client.ListCredentials(as, &identityv1.ListCredentialsRequest{PageSize: 1})
	if err != nil || first.GetTotalSize() != 2 || len(first.GetCredentials()) != 1 || first.GetNextPageToken() == "" {
		t.Fatalf("first page: %v %v", first, err)
	}
	next, err := f.client.ListCredentials(as, &identityv1.ListCredentialsRequest{PageSize: 1, PageToken: first.GetNextPageToken()})
	if err != nil || len(next.GetCredentials()) != 1 || next.GetNextPageToken() != "" {
		t.Fatalf("second page: %v %v", next, err)
	}
	a, b := first.GetCredentials()[0], next.GetCredentials()[0]
	if a.GetId() >= b.GetId() || a.GetKind() == b.GetKind() {
		t.Fatalf("the network's credentials are %v then %v", a, b)
	}
	one, err := f.client.ListCredentials(as, &identityv1.ListCredentialsRequest{PersonId: "admin"})
	if err != nil || one.GetTotalSize() != 1 || one.GetCredentials()[0].GetKind() != identityv1.Credential_KIND_DEVICE_KEY {
		t.Fatalf("the admin's credentials: %v %v", one, err)
	}
}
