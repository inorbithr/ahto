package identity

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"math/big"
	"slices"
	"testing"
	"time"

	"github.com/inorbithr/ahto/src/p2p"
	identityv1 "github.com/inorbithr/ahto/src/pb/ahto/identity/v1"
	"google.golang.org/grpc/codes"
)

// attester signs a passkey's packed attestation statement with its certificate's key.
type attester struct {
	key *ecdsa.PrivateKey
	x5c [][]byte // the leaf first
	bad bool     // the signature does not verify
}

// statement is the packed statement over the authenticator data and the client data's hash.
func (a *attester) statement(ad, cdj []byte) map[string]any {
	h := sha256.Sum256(cdj)
	d := sha256.Sum256(slices.Concat(ad, h[:]))
	sig, _ := ecdsa.SignASN1(rand.Reader, a.key, d[:])
	if a.bad {
		sig[len(sig)-1] ^= 1
	}
	return map[string]any{"alg": -7, "sig": sig, "x5c": a.x5c}
}

// testCA is a certificate authority of an authenticator's maker.
type testCA struct {
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
}

var serial int64

func certify(t *testing.T, tmpl *x509.Certificate, parent *testCA) (*x509.Certificate, *ecdsa.PrivateKey) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	serial++
	tmpl.SerialNumber = big.NewInt(serial)
	pc, pkey := tmpl, key
	if parent != nil {
		pc, pkey = parent.cert, parent.key
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, pc, &key.PublicKey, pkey)
	if err != nil {
		t.Fatal(err)
	}
	c, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return c, key
}

// newCA is a CA valid around now, signed by parent, or by itself when parent is nil.
func newCA(t *testing.T, parent *testCA, now time.Time) *testCA {
	t.Helper()
	c, k := certify(t, &x509.Certificate{
		Subject: pkix.Name{CommonName: "Maker CA"}, NotBefore: now.Add(-time.Hour), NotAfter: now.AddDate(1, 0, 0),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign,
	}, parent)
	return &testCA{cert: c, key: k}
}

// leaf is an attester whose certificate ca signs for aaguid, after mut bends its template.
func leaf(t *testing.T, ca *testCA, aaguid [16]byte, now time.Time, mut func(*x509.Certificate)) *attester {
	t.Helper()
	ext, _ := asn1.Marshal(aaguid[:])
	tmpl := &x509.Certificate{
		Subject:   pkix.Name{CommonName: "Maker Authenticator", OrganizationalUnit: []string{"Authenticator Attestation"}},
		NotBefore: now.Add(-time.Hour), NotAfter: now.AddDate(1, 0, 0), BasicConstraintsValid: true,
		ExtraExtensions: []pkix.Extension{{Id: idFidoAAGUID, Value: ext}},
	}
	if mut != nil {
		mut(tmpl)
	}
	c, k := certify(t, tmpl, ca)
	return &attester{key: k, x5c: [][]byte{c.Raw}}
}

// Once the network names attestation roots, only a passkey whose packed attestation chains
// to one binds or signs in, and its credential keeps the root it chained to. A policy that
// refuses the caller's own passkey is refused; an admin's device key sets it; clearing the
// roots lets an unattested passkey in again.
func TestPasskeyAttestation(t *testing.T) {
	f, as := passkeyFixture(t)
	c := ctx(origin, "")
	root := newCA(t, nil, f.clock)
	inter := newCA(t, root, f.clock)
	spki := root.cert.RawSubjectPublicKeyInfo
	set := func(c context.Context, roots ...[]byte) error {
		_, err := f.client.SetNetworkPolicy(c, &identityv1.SetNetworkPolicyRequest{Policy: &identityv1.NetworkPolicy{
			Authenticators: &identityv1.NetworkPolicy_Authenticators{AttestationRoots: roots},
		}})
		return err
	}
	try := func(pk *passkey, want codes.Code) {
		t.Helper()
		_, _, err := f.passkeyIn(c, pk, f.nonce(t, c))
		code(t, err, want)
	}

	plain := newPasskey(t, false)
	p, secret := f.join(t, as, plain)
	f.add(t, f.admin, p2p.Draft{Kind: p2p.KindGrant, Arg: uint64(RoleAdmin), F: [][]byte{[]byte(p), nil}})
	code(t, set(ctx(origin, sessionID(t, secret)), spki), codes.FailedPrecondition)

	n := len(f.log.Since(0))
	code(t, set(as, spki), codes.OK)
	if got := len(f.log.Since(0)); got != n+1 {
		t.Fatalf("setting the roots wrote %d entries, want 1", got-n)
	}
	e := f.lastEntry(t)
	if e.Kind != p2p.KindAttestation || e.Arg != 0 || !bytes.Equal(e.F[0], spki) {
		t.Fatalf("entry %d arg %d, want the attestation roots", e.Kind, e.Arg)
	}
	got, err := f.client.GetNetworkPolicy(as, &identityv1.GetNetworkPolicyRequest{})
	if err != nil || len(got.GetPolicy().GetAuthenticators().GetAttestationRoots()) != 1 {
		t.Fatalf("policy %v, %v: want the root", got, err)
	}
	ev, err := f.client.ListAuditEvents(as, &identityv1.ListAuditEventsRequest{Action: "policy.attestation"})
	if err != nil || len(ev.GetEvents()) != 1 {
		t.Fatalf("audit %v, %v: want one policy.attestation", ev, err)
	}
	ch, err := f.client.CreateSignInChallenge(c, &identityv1.CreateSignInChallengeRequest{})
	if err != nil || !ch.GetAttestationRequired() {
		t.Fatalf("challenge %v, %v: attestation required", ch, err)
	}
	try(plain, codes.PermissionDenied)

	attested := newPasskey(t, false)
	attested.att = leaf(t, inter, attested.aaguid, f.clock, nil)
	attested.att.x5c = append(attested.att.x5c, inter.cert.Raw)
	_, secret = f.join(t, as, attested)
	if pk, ok := f.log.Snapshot().Passkey(attested.id); !ok || pk.Root != p2p.RootTag(spki) {
		t.Fatalf("passkey %+v, want root %x", pk, p2p.RootTag(spki))
	}
	try(attested, codes.OK)

	other := newCA(t, nil, f.clock)
	for name, tc := range map[string]struct {
		att  func(pk *passkey) *attester
		want codes.Code
	}{
		"none":       {func(*passkey) *attester { return nil }, codes.PermissionDenied},
		"other root": {func(pk *passkey) *attester { return leaf(t, other, pk.aaguid, f.clock, nil) }, codes.PermissionDenied},
		"broken chain": {func(pk *passkey) *attester {
			a := leaf(t, inter, pk.aaguid, f.clock, nil)
			a.x5c = append(a.x5c, other.cert.Raw)
			return a
		}, codes.PermissionDenied},
		"no intermediate": {func(pk *passkey) *attester { return leaf(t, inter, pk.aaguid, f.clock, nil) }, codes.PermissionDenied},
		"expired": {func(pk *passkey) *attester {
			return leaf(t, root, pk.aaguid, f.clock, func(c *x509.Certificate) { c.NotAfter = f.clock.Add(-time.Minute) })
		}, codes.PermissionDenied},
		"other aaguid": {func(*passkey) *attester { return leaf(t, root, [16]byte{1}, f.clock, nil) }, codes.PermissionDenied},
		"no ou": {func(pk *passkey) *attester {
			return leaf(t, root, pk.aaguid, f.clock, func(c *x509.Certificate) { c.Subject.OrganizationalUnit = nil })
		}, codes.PermissionDenied},
		"not der": {func(pk *passkey) *attester {
			a := leaf(t, root, pk.aaguid, f.clock, nil)
			a.x5c[0] = a.x5c[0][1:]
			return a
		}, codes.InvalidArgument},
		"bad signature": {func(pk *passkey) *attester {
			a := leaf(t, root, pk.aaguid, f.clock, nil)
			a.bad = true
			return a
		}, codes.Unauthenticated},
	} {
		t.Run(name, func(t *testing.T) {
			pk := newPasskey(t, false)
			pk.att = tc.att(pk)
			_, err := f.addPasskey(t, secret, pk)
			code(t, err, tc.want)
		})
	}

	direct := newPasskey(t, false)
	direct.att = leaf(t, root, direct.aaguid, f.clock, nil)
	if _, err := f.addPasskey(t, secret, direct); err != nil {
		t.Fatalf("a leaf the root signs: %v", err)
	}

	code(t, set(as), codes.OK)
	if ch, _ := f.client.CreateSignInChallenge(c, &identityv1.CreateSignInChallengeRequest{}); ch.GetAttestationRequired() {
		t.Fatal("no roots, yet attestation required")
	}
	try(plain, codes.OK)
}
