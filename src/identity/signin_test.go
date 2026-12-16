package identity

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	identityv1 "github.com/inorbithr/ahto/sdk/go/ahto/identity/v1"
	"github.com/inorbithr/ahto/src/p2p"
	"github.com/inorbithr/ahto/src/p2p/authority"
	"github.com/inorbithr/ahto/src/p2p/p2ptest"
	"github.com/inorbithr/ahto/src/protocol"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

const origin = "https://app.example"

// testSelf and testOther are node ids: the fixture node's own and another node's.
const (
	testSelf  = "12D3KooWPjceQrSwdWXPyLLeABRXmuqt69Rg3sBYbU1Nft9HyQ6X"
	testOther = "12D3KooWH3uVF6wv47WnArKHk5p6cvgCJEb74UTmxztmQDc298L3"
)

func hexKey(b []byte) string { return hex.EncodeToString(b) }

// sessionID is the id the gateway sends for a session secret: its SHA-256 in hex.
func sessionID(t testing.TB, secret string) string {
	t.Helper()
	b, err := hex.DecodeString(secret)
	if err != nil || len(b) != 32 {
		t.Fatalf("the session secret is not 32 bytes of hex: %q", secret)
	}
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

func code(t *testing.T, err error, want codes.Code) {
	t.Helper()
	if status.Code(err) != want {
		t.Fatalf("got %v, want %v", err, want)
	}
}

// A device key signs a challenge in; the node keeps only the secret's hash, and the
// challenge works once.
func TestSignIn(t *testing.T) {
	f := newFixture(t)
	dev := f.person(t, "p1", RoleMember, "")
	c := ctx(origin, "")
	ch, err := f.client.CreateSignInChallenge(c, &identityv1.CreateSignInChallengeRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if len(ch.GetNonce()) != nonceLen || ch.GetExpiresAt().AsTime().Sub(f.clock) != nonceLife {
		t.Fatalf("challenge %x until %v", ch.GetNonce(), ch.GetExpiresAt().AsTime())
	}
	if h, _ := f.log.HeadAt(1); ch.GetNetworkFingerprint() != hex.EncodeToString(h[:]) {
		t.Fatal("the fingerprint is not the genesis hash")
	}
	resp, secret, err := f.answer(c, dev, ch.GetNonce(), ch.GetNetworkFingerprint(), origin)
	if err != nil {
		t.Fatal(err)
	}
	id := sessionID(t, secret)
	if resp.GetSession().GetId() != id || resp.GetPerson().GetId() != "p1" || resp.GetSession().GetClient() != "test" {
		t.Fatalf("signed in as %v", resp)
	}
	if resp.GetSession().GetExpiresAt() != nil || resp.GetSession().GetIdleExpiresAt().AsTime().Sub(f.clock) != personalIdle {
		t.Fatalf("personal profile limits: %v", resp.GetSession())
	}
	if len(f.svc.sessions.of("p1")) != 1 {
		t.Fatal("the session was not stored")
	}
	_, _, err = f.answer(c, dev, ch.GetNonce(), ch.GetNetworkFingerprint(), origin)
	code(t, err, codes.Unauthenticated)
}

// Many answers to one challenge, sent at once, sign in exactly once: the check and the
// record of a spent nonce happen under one lock.
func TestSignInRace(t *testing.T) {
	f := newFixture(t)
	dev := f.person(t, "p1", RoleMember, "")
	c := ctx(origin, "")
	ch, err := f.client.CreateSignInChallenge(c, &identityv1.CreateSignInChallengeRequest{})
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	var won, refused atomic.Int32
	for range 16 {
		wg.Go(func() {
			_, _, err := f.answer(c, dev, ch.GetNonce(), ch.GetNetworkFingerprint(), origin)
			switch status.Code(err) {
			case codes.OK:
				won.Add(1)
			case codes.Unauthenticated:
				refused.Add(1)
			default:
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if won.Load() != 1 || refused.Load() != 15 || len(f.svc.sessions.of("p1")) != 1 {
		t.Fatalf("%d signed in, %d refused, %d sessions; want 1, 15, 1", won.Load(), refused.Load(), len(f.svc.sessions.of("p1")))
	}
}

// A challenge is bound to its origin, the signer's live credential, and five minutes.
func TestSignInRefused(t *testing.T) {
	f := newFixture(t)
	dev := f.person(t, "p1", RoleMember, "")
	stranger := newFixture(t).person(t, "p9", RoleAdmin, "")
	c := ctx(origin, "")
	ch, err := f.client.CreateSignInChallenge(c, &identityv1.CreateSignInChallengeRequest{})
	if err != nil {
		t.Fatal(err)
	}
	fp := ch.GetNetworkFingerprint()

	_, _, err = f.answer(ctx("https://evil.example", ""), dev, ch.GetNonce(), fp, "https://evil.example")
	code(t, err, codes.Unauthenticated)
	_, _, err = f.answer(c, stranger, ch.GetNonce(), fp, origin)
	code(t, err, codes.Unauthenticated)
	forged := append([]byte(nil), ch.GetNonce()...)
	forged[9]++
	_, _, err = f.answer(c, dev, forged, fp, origin)
	code(t, err, codes.Unauthenticated)

	f.clock = f.clock.Add(nonceLife)
	_, _, err = f.answer(c, dev, ch.GetNonce(), fp, origin)
	code(t, err, codes.Unauthenticated)

	// None of those spent the challenge: a refusal records nothing.
	f.clock = f.clock.Add(-time.Second)
	if _, _, err = f.answer(c, dev, ch.GetNonce(), fp, origin); err != nil {
		t.Fatal(err)
	}
	f.svc.mu.Lock()
	n := len(f.svc.used)
	f.svc.mu.Unlock()
	if n != 1 {
		t.Fatalf("%d challenges recorded, want 1", n)
	}
}

// A restart voids every challenge it issued: one still open is refused, and a sign-in's
// exact answer cannot be replayed, though the node no longer knows that nonce was spent.
func TestChallengeLivesOneBoot(t *testing.T) {
	f := newFixture(t)
	dev := f.person(t, "p1", RoleMember, "")
	c := ctx(origin, "")
	open, err := f.client.CreateSignInChallenge(c, &identityv1.CreateSignInChallengeRequest{})
	if err != nil {
		t.Fatal(err)
	}
	spent, err := f.client.CreateSignInChallenge(c, &identityv1.CreateSignInChallengeRequest{})
	if err != nil {
		t.Fatal(err)
	}
	fp := spent.GetNetworkFingerprint()
	if _, _, err = f.answer(c, dev, spent.GetNonce(), fp, origin); err != nil {
		t.Fatal(err)
	}

	f.boot(t)
	// Ed25519 signs deterministically, so answering again sends the same bytes: a replay.
	_, _, err = f.answer(c, dev, spent.GetNonce(), fp, origin)
	code(t, err, codes.Unauthenticated)
	_, _, err = f.answer(c, dev, open.GetNonce(), fp, origin)
	code(t, err, codes.Unauthenticated)
	if _, _, err = f.signIn(c, dev, origin); err != nil {
		t.Fatalf("a fresh challenge after the restart: %v", err)
	}
}

// With a session present, sign-in takes only that session's own person: another person's
// key is refused, and the same person keeps the session.
func TestReauthSamePersonOnly(t *testing.T) {
	f := newFixture(t)
	a := f.person(t, "p1", RoleMember, "")
	b := f.person(t, "p2", RoleAdmin, "")
	_, secret, err := f.signIn(ctx(origin, ""), a, origin)
	if err != nil {
		t.Fatal(err)
	}
	id := sessionID(t, secret)
	_, _, err = f.signIn(ctx(origin, id), b, origin)
	code(t, err, codes.PermissionDenied)
	resp, again, err := f.signIn(ctx(origin, id), a, origin)
	if err != nil {
		t.Fatal(err)
	}
	if again != "" || resp.GetSession().GetId() != id || len(f.svc.sessions.of("")) != 1 {
		t.Fatalf("reauth made a new session: %q %v", again, resp.GetSession())
	}
}

// A node without a log refuses sign-in.
func TestSignInNotServed(t *testing.T) {
	off, err := New("", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, err = off.CreateSignInChallenge(t.Context(), &identityv1.CreateSignInChallengeRequest{})
	code(t, err, codes.FailedPrecondition)
}

// A member whose network has no genesis is not identity off: it answers a readable error
// that names `ahto p2p ca init`, and not FAILED_PRECONDITION, which callers read as off.
func TestSignInNoGenesis(t *testing.T) {
	svc, err := New(t.TempDir(), p2p.NewLogV2("acme", nil), &testLease{serving: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	// /readyz reads NotReady: no genesis is not ready, a founded network and identity off are (issue #1583).
	if !strings.Contains(svc.NotReady(), "genesis") {
		t.Errorf("a member with no genesis is ready: %q", svc.NotReady())
	}
	if r := newFixture(t).svc.NotReady(); r != "" {
		t.Errorf("a founded network is not ready: %q", r)
	}
	if off, err := New(t.TempDir(), nil, nil); err != nil || off.NotReady() != "" {
		t.Errorf("identity off is not ready: %v %v", off, err)
	}
	_, err = svc.CreateSignInChallenge(t.Context(), &identityv1.CreateSignInChallengeRequest{})
	code(t, err, codes.NotFound)
	if !strings.Contains(err.Error(), "ahto p2p ca init") {
		t.Errorf("the answer does not name p2p ca init: %v", err)
	}
}

// /readyz through the real handler, with the hook the gateway installs: 503 naming the missing
// genesis until the network is founded, then 200; identity off stays 200 (issue #1583).
func TestReadyzWaitsForGenesis(t *testing.T) {
	get := func(url string) (int, string) {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, url+"/readyz", nil)
		if err != nil {
			t.Fatal(err)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = res.Body.Close() }()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(b)
	}
	serve := func(svc *Service) string {
		t.Helper()
		g, err := protocol.New(t.Context(), protocol.Settings{}, protocol.Options{
			Version: "test", Environment: "development",
			Local: []protocol.Local{svc.Local()},
			NotReady: func() (string, string) {
				if r := svc.NotReady(); r != "" {
					return "identity", r
				}
				return "", ""
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		srv := httptest.NewServer(g.Router())
		t.Cleanup(func() { srv.Close(); g.Close() })
		return srv.URL
	}

	l := p2p.NewLogV2("acme", nil)
	svc, err := New(t.TempDir(), l, &testLease{serving: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	url := serve(svc)
	if code, body := get(url); code != http.StatusServiceUnavailable || !strings.Contains(body, "the authority has no genesis yet") {
		t.Errorf("readyz before the genesis: %d %s", code, body)
	}
	_, ca, _ := ed25519.GenerateKey(rand.Reader)
	admin, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	_, gpub := p2ptest.Guardians(4)
	if err := authority.Found(l, authority.Founding{CA: ca, Guardians: gpub, K: 3, Admin: admin, Time: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if code, body := get(url); code != http.StatusOK {
		t.Errorf("readyz once the genesis exists: %d %s", code, body)
	}

	off, err := New(t.TempDir(), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = off.Close() })
	if code, body := get(serve(off)); code != http.StatusOK {
		t.Errorf("readyz with identity off: %d %s", code, body)
	}
}

// Each refusal of a device-key sign-in carries its own ErrorInfo reason; an unknown credential
// and a wrong signature share one, so a caller cannot probe which keys are enrolled (RFC 0047).
func TestSignInRefusalReasons(t *testing.T) {
	f := newFixture(t)
	dev := f.person(t, "p1", RoleMember, "")
	stranger := newFixture(t).person(t, "p9", RoleAdmin, "")
	c := ctx(origin, "")
	fresh := func() ([]byte, string) {
		ch, err := f.client.CreateSignInChallenge(c, &identityv1.CreateSignInChallengeRequest{})
		if err != nil {
			t.Fatal(err)
		}
		return ch.GetNonce(), ch.GetNetworkFingerprint()
	}
	raw := func(nonce []byte, id string, sig []byte) error {
		_, err := f.client.VerifySignIn(c, &identityv1.VerifySignInRequest{Nonce: nonce, Proof: &identityv1.VerifySignInRequest_Key{
			Key: &identityv1.KeySignature{CredentialId: id, Signature: sig}}})
		return err
	}
	key, _ := p2p.KeyV2(dev)
	check := func(name string, err error, want codes.Code, reason string) {
		t.Helper()
		code(t, err, want)
		if got := protocol.Reason(err); got != reason {
			t.Errorf("%s: reason %q, want %q (%v)", name, got, reason, err)
		}
	}

	nonce, fp := fresh()
	check("not hex", raw(nonce, "zz", make([]byte, 64)), codes.InvalidArgument, ReasonBadCredentialID)
	check("short nonce", raw(nonce[:10], hexKey(key), make([]byte, 64)), codes.InvalidArgument, ReasonBadNonce)
	check("DER-sized signature", raw(nonce, hexKey(key), make([]byte, 71)), codes.Unauthenticated, ReasonBadSignatureEncoding)
	check("empty signature", raw(nonce, hexKey(key), nil), codes.Unauthenticated, ReasonBadSignatureEncoding)

	// The encoding is judged before the credential is looked up: an enrolled key and an
	// unknown one answer alike.
	other, _ := p2p.KeyV2(stranger)
	check("unknown key, DER-sized", raw(nonce, hexKey(other), make([]byte, 71)), codes.Unauthenticated, ReasonBadSignatureEncoding)

	// A wrong signature, a key that is not enrolled and a wrong origin text share one reason.
	_, _, err := f.answer(c, stranger, nonce, fp, origin)
	check("unknown credential", err, codes.Unauthenticated, ReasonCredentialOrSignature)
	check("wrong signature", raw(nonce, hexKey(key), make([]byte, 64)), codes.Unauthenticated, ReasonCredentialOrSignature)
	_, _, err = f.answer(c, dev, nonce, fp, "https://evil.example")
	check("wrong text", err, codes.Unauthenticated, ReasonCredentialOrSignature)

	forged := append([]byte(nil), nonce...)
	forged[20] ^= 1
	_, _, err = f.answer(c, dev, forged, fp, origin)
	check("forged challenge", err, codes.Unauthenticated, ReasonChallengeMismatch)
	_, _, err = f.answer(ctx("https://evil.example", ""), dev, nonce, fp, "https://evil.example")
	check("other origin", err, codes.Unauthenticated, ReasonChallengeMismatch)

	if _, _, err = f.answer(c, dev, nonce, fp, origin); err != nil {
		t.Fatal(err)
	}
	_, _, err = f.answer(c, dev, nonce, fp, origin)
	check("used", err, codes.Unauthenticated, ReasonChallengeUsed)

	nonce, fp = fresh()
	f.clock = f.clock.Add(nonceLife)
	_, _, err = f.answer(c, dev, nonce, fp, origin)
	check("expired", err, codes.Unauthenticated, ReasonChallengeExpired)
}

// The full refusal of an unknown key, a revoked key and a wrong signature is the same bytes:
// gRPC code, message and every detail. Any difference would tell a holder of a challenge which
// keys are enrolled (RFC 0047, 2026-12-13).
func TestSignInRefusalIsIdentical(t *testing.T) {
	f := newFixture(t)
	dev := f.person(t, "p1", RoleMember, "")
	_, gone, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	stranger := newFixture(t).person(t, "p9", RoleAdmin, "")
	c := ctx(origin, "")
	goneKey, _ := p2p.KeyV2(gone)
	f.add(t, f.admin, p2p.Draft{Kind: p2p.KindPerson, F: [][]byte{[]byte("p2"), []byte("p2")}})
	cred, err := f.log.Add(f.admin, p2p.Draft{Kind: p2p.KindCredential, F: [][]byte{[]byte("p2"), goneKey, nil, nil}})
	if err != nil {
		t.Fatal(err)
	}
	f.add(t, f.admin, p2p.Draft{Kind: p2p.KindGrant, Arg: uint64(RoleMember), F: [][]byte{[]byte("p2"), nil}})
	if _, ok := f.log.Snapshot().Credential(goneKey); !ok {
		t.Fatal("the credential is not live before its revoke")
	}
	h := sha256.Sum256(cred)
	f.add(t, f.admin, p2p.Draft{Kind: p2p.KindRevokeCredential, F: [][]byte{goneKey, h[:]}})
	if _, ok := f.log.Snapshot().Credential(goneKey); ok {
		t.Fatal("the credential is still live after its revoke")
	}

	ch, err := f.client.CreateSignInChallenge(c, &identityv1.CreateSignInChallengeRequest{})
	if err != nil {
		t.Fatal(err)
	}
	_, _, unknown := f.answer(c, stranger, ch.GetNonce(), ch.GetNetworkFingerprint(), origin)
	_, _, revoked := f.answer(c, gone, ch.GetNonce(), ch.GetNetworkFingerprint(), origin)
	devKey, _ := p2p.KeyV2(dev)
	_, wrong := f.client.VerifySignIn(c, &identityv1.VerifySignInRequest{Nonce: ch.GetNonce(), Proof: &identityv1.VerifySignInRequest_Key{
		Key: &identityv1.KeySignature{CredentialId: hexKey(devKey), Signature: make([]byte, 64)}}})

	want := status.Convert(wrong).Proto()
	for name, err := range map[string]error{"unknown key": unknown, "revoked key": revoked} {
		got := status.Convert(err).Proto()
		if got.GetCode() != want.GetCode() || got.GetMessage() != want.GetMessage() || len(got.GetDetails()) != len(want.GetDetails()) {
			t.Fatalf("%s: %v, want %v", name, got, want)
		}
		for i := range got.GetDetails() {
			a, errA := proto.Marshal(got.GetDetails()[i])
			b, errB := proto.Marshal(want.GetDetails()[i])
			if errA != nil || errB != nil || !bytes.Equal(a, b) {
				t.Errorf("%s: detail %d differs: %x vs %x", name, i, a, b)
			}
		}
		if protocol.Reason(err) != ReasonCredentialOrSignature {
			t.Errorf("%s: reason %q", name, protocol.Reason(err))
		}
	}
}

// A refused sign-in does not spend its challenge: after each refusal below the same challenge
// still signs in once with the right signature, and then no more. The check of a signature comes
// before the record of a spent nonce, so a refusal records nothing.
func TestSignInRefusalLeavesChallengeUnspent(t *testing.T) {
	f := newFixture(t)
	dev := f.person(t, "p1", RoleMember, "")
	stranger := newFixture(t).person(t, "p9", RoleAdmin, "")
	c := ctx(origin, "")
	ch, err := f.client.CreateSignInChallenge(c, &identityv1.CreateSignInChallengeRequest{})
	if err != nil {
		t.Fatal(err)
	}
	nonce, fp := ch.GetNonce(), ch.GetNetworkFingerprint()
	key, _ := p2p.KeyV2(dev)
	raw := func(id string, sig []byte) error {
		_, err := f.client.VerifySignIn(c, &identityv1.VerifySignInRequest{Nonce: nonce, Proof: &identityv1.VerifySignInRequest_Key{
			Key: &identityv1.KeySignature{CredentialId: id, Signature: sig}}})
		return err
	}
	_, _, err = f.answer(c, stranger, nonce, fp, origin)
	if protocol.Reason(err) != ReasonCredentialOrSignature {
		t.Fatalf("unknown key: %v", err)
	}
	if protocol.Reason(raw(hexKey(key), make([]byte, 64))) != ReasonCredentialOrSignature {
		t.Fatal("wrong signature was not refused")
	}
	if protocol.Reason(raw(hexKey(key), make([]byte, 71))) != ReasonBadSignatureEncoding {
		t.Fatal("DER-sized signature was not refused")
	}
	if protocol.Reason(raw("zz", make([]byte, 64))) != ReasonBadCredentialID {
		t.Fatal("bad credential id was not refused")
	}
	f.svc.mu.Lock()
	n := len(f.svc.used)
	f.svc.mu.Unlock()
	if n != 0 {
		t.Fatalf("%d challenges recorded after refusals, want 0", n)
	}
	if _, _, err = f.answer(c, dev, nonce, fp, origin); err != nil {
		t.Fatalf("the challenge was spent by a refusal: %v", err)
	}
	_, _, err = f.answer(c, dev, nonce, fp, origin)
	if protocol.Reason(err) != ReasonChallengeUsed {
		t.Fatalf("second use: %v", err)
	}
}

// BenchmarkVerifyKey is the success path of a device-key check: challenge, hex decode, signature
// length, credential lookup and verify. It spends nothing, so it repeats on one challenge.
func BenchmarkVerifyKey(b *testing.B) {
	f := newFixture(b)
	dev := f.person(b, "p1", RoleMember, "")
	c := ctx(origin, "")
	ch, err := f.client.CreateSignInChallenge(c, &identityv1.CreateSignInChallengeRequest{})
	if err != nil {
		b.Fatal(err)
	}
	key, _ := p2p.KeyV2(dev)
	digest := sha256.Sum256(SignText(ch.GetNetworkFingerprint(), ch.GetNonce(), origin, f.svc.Self))
	sig, err := dev.Sign(rand.Reader, digest[:], crypto.Hash(0))
	if err != nil {
		b.Fatal(err)
	}
	in := metadata.NewIncomingContext(b.Context(), metadata.Pairs(protocol.MDOrigin, origin))
	proof := &identityv1.KeySignature{CredentialId: hexKey(key), Signature: sig}
	now := f.svc.now()
	b.ReportAllocs()
	for b.Loop() {
		if _, _, err := f.svc.verify(in, ch.GetNonce(), proof, now); err != nil {
			b.Fatal(err)
		}
	}
}

// TestSignInUnknownKeyStillVerifies: a credential that is not enrolled runs the same one signature
// verify as an enrolled key with a wrong signature, against a dummy key, so the two refusals cost
// alike (issue #1624). Counted by calls, not by time.
func TestSignInUnknownKeyStillVerifies(t *testing.T) {
	f := newFixture(t)
	dev := f.person(t, "p1", RoleMember, "")
	stranger := newFixture(t).person(t, "p9", RoleAdmin, "")
	c := ctx(origin, "")
	ch, err := f.client.CreateSignInChallenge(c, &identityv1.CreateSignInChallengeRequest{})
	if err != nil {
		t.Fatal(err)
	}
	var keys [][]byte
	old := verifyDomain
	verifyDomain = func(key []byte, domain string, msg, sig []byte) bool {
		keys = append(keys, key)
		return old(key, domain, msg, sig)
	}
	t.Cleanup(func() { verifyDomain = old })

	devKey, _ := p2p.KeyV2(dev)
	strangerKey, _ := p2p.KeyV2(stranger)
	if _, _, err := f.answer(c, stranger, ch.GetNonce(), ch.GetNetworkFingerprint(), origin); protocol.Reason(err) != ReasonCredentialOrSignature {
		t.Fatalf("unknown key: %v", err)
	}
	if len(keys) != 1 || bytes.Equal(keys[0], strangerKey) {
		t.Fatalf("unknown key: %d verifies, want one against a dummy key", len(keys))
	}
	keys = nil
	_, err = f.client.VerifySignIn(c, &identityv1.VerifySignInRequest{Nonce: ch.GetNonce(), Proof: &identityv1.VerifySignInRequest_Key{
		Key: &identityv1.KeySignature{CredentialId: hexKey(devKey), Signature: make([]byte, 64)}}})
	if protocol.Reason(err) != ReasonCredentialOrSignature {
		t.Fatalf("wrong signature: %v", err)
	}
	if len(keys) != 1 || !bytes.Equal(keys[0], devKey) {
		t.Fatalf("wrong signature: %d verifies, want one against the enrolled key", len(keys))
	}
	for _, tag := range []byte{p2p.KeyEd25519, p2p.KeyP256} {
		if k := dummyKey(tag, 64); len(k) == 0 || k[0] != tag {
			t.Errorf("dummy key for type %d: %x", tag, k)
		}
	}
	if k := dummyKey(p2p.KeyMLDSA65, 3309); len(k) == 0 || k[0] != p2p.KeyMLDSA65 {
		t.Errorf("dummy ML-DSA key: %d bytes", len(k))
	}
}
