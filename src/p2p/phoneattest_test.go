package p2p

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/binary"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/fxamacker/cbor/v2"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	"google.golang.org/protobuf/proto"

	p2pv1 "github.com/inorbithr/ahto/sdk/go/ahto/p2p/v1"
)

const testAppID = "TEAM123456.hr.example.phone"

// fakeApple stands in for Apple's App Attest CA: a root, an intermediate and the means to make
// attestations and assertions the way a device does.
type fakeApple struct {
	root  *x509.CertPool
	inter *x509.Certificate
	ikey  *ecdsa.PrivateKey
	rder  []byte
}

func newFakeApple(t testing.TB) *fakeApple {
	t.Helper()
	mk := func(name string, parent *x509.Certificate, pkey, key *ecdsa.PrivateKey, ca bool) (*x509.Certificate, []byte) {
		tpl := &x509.Certificate{SerialNumber: big.NewInt(time.Now().UnixNano()), Subject: pkix.Name{CommonName: name},
			NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), BasicConstraintsValid: true, IsCA: ca,
			KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature}
		if parent == nil {
			parent = tpl
		}
		der, err := x509.CreateCertificate(rand.Reader, tpl, parent, &key.PublicKey, pkey)
		if err != nil {
			t.Fatal(err)
		}
		c, _ := x509.ParseCertificate(der)
		return c, der
	}
	rkey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	rc, _ := mk("Fake App Attestation Root", nil, rkey, rkey, true)
	ikey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	ic, ider := mk("Fake App Attestation CA 1", rc, rkey, ikey, true)
	pool := x509.NewCertPool()
	pool.AddCert(rc)
	return &fakeApple{root: pool, inter: ic, ikey: ikey, rder: ider}
}

// attestOpts break one step of an attestation.
type attestOpts struct {
	badNonce, badKeyID, noChain bool
	trailing, twoNonces         bool   // garbage after the extension; a second element inside it
	rp                          string // app id; testAppID when empty
	counter                     uint32
	aaguid                      [16]byte // aaguidProd when zero
	other                       *fakeApple
}

// device is a phone's App Attest key.
type device struct {
	key *ecdsa.PrivateKey
	id  []byte
}

func newDevice(t testing.TB) *device {
	k, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	pt, _ := k.PublicKey.Bytes()
	id := sha256.Sum256(pt)
	return &device{key: k, id: id[:]}
}

func authData(app string, counter uint32, aaguid [16]byte, credID []byte) []byte {
	rp := sha256.Sum256([]byte(app))
	ad := append(rp[:], 0x40)
	ad = binary.BigEndian.AppendUint32(ad, counter)
	if credID == nil {
		return ad
	}
	ad = append(ad, aaguid[:]...)
	ad = binary.BigEndian.AppendUint16(ad, uint16(len(credID)))
	return append(ad, credID...)
}

func (f *fakeApple) attest(t testing.TB, d *device, challenge, signing []byte, o attestOpts) *p2pv1.PhoneAttest {
	t.Helper()
	if o.rp == "" {
		o.rp = testAppID
	}
	if o.aaguid == ([16]byte{}) {
		o.aaguid = aaguidProd
	}
	cred := d.id
	if o.badKeyID {
		cred = make([]byte, 32)
	}
	ad := authData(o.rp, o.counter, o.aaguid, cred)
	cdh := sha256.Sum256(append(append([]byte{}, challenge...), signing...))
	nonce := sha256.Sum256(append(append([]byte{}, ad...), cdh[:]...))
	n := nonce[:]
	if o.badNonce {
		n = make([]byte, 32)
	}
	ext, _ := asn1.Marshal(struct {
		N []byte `asn1:"tag:1,explicit"`
	}{n})
	if o.trailing {
		ext = append(ext, 0x05, 0x00)
	}
	if o.twoNonces {
		ext, _ = asn1.Marshal(struct {
			N  []byte `asn1:"tag:1,explicit"`
			N2 []byte
		}{n, n})
	}
	tpl := &x509.Certificate{SerialNumber: big.NewInt(7), Subject: pkix.Name{CommonName: "leaf"},
		NotBefore: time.Now().Add(-time.Minute), NotAfter: time.Now().Add(time.Hour),
		ExtraExtensions: []pkix.Extension{{Id: oidAppAttestNonce, Value: ext}}}
	issuer, ikey := f.inter, f.ikey
	if o.other != nil {
		issuer, ikey = o.other.inter, o.other.ikey
	}
	der, err := x509.CreateCertificate(rand.Reader, tpl, issuer, &d.key.PublicKey, ikey)
	if err != nil {
		t.Fatal(err)
	}
	x5c := [][]byte{der, f.inter.Raw}
	if o.noChain {
		x5c = x5c[:1]
	}
	obj, err := cbor.Marshal(map[string]any{"fmt": "apple-appattest", "attStmt": map[string]any{"x5c": x5c, "receipt": []byte("r")}, "authData": ad})
	if err != nil {
		t.Fatal(err)
	}
	id := d.id
	return &p2pv1.PhoneAttest{KeyId: id, Attestation: obj}
}

func (d *device) assert(t testing.TB, signed []byte, counter uint32, app string) []byte {
	t.Helper()
	ad := authData(app, counter, [16]byte{}, nil)
	cdh := sha256.Sum256(signed)
	nonce := sha256.Sum256(append(append([]byte{}, ad...), cdh[:]...))
	dg := sha256.Sum256(nonce[:])
	sig, err := ecdsa.SignASN1(rand.Reader, d.key, dg[:])
	if err != nil {
		t.Fatal(err)
	}
	b, _ := cbor.Marshal(map[string]any{"signature": sig, "authenticatorData": ad})
	return b
}

func signingKey(t testing.TB) []byte {
	k, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	b, _ := k.PublicKey.Bytes()
	return b
}

// attestHub is a hub with App Attest on, one paired phone connected and the app watching.
type attestHub struct {
	h       *PhoneHub
	c       *PhoneConn
	w       *phoneWatcher
	f       *fakeApple
	d       *device
	signing []byte
}

func newAttestHub(t testing.TB, mode, path string, signing ...[]byte) *attestHub {
	t.Helper()
	a := &attestHub{h: NewPhoneHub("acme", "gw"), f: newFakeApple(t), d: newDevice(t), signing: signingKey(t)}
	a.h.SetAttest(mode, testAppID, path, a.f.root)
	if _, err := a.h.Publish(&p2pv1.PublishItemsRequest{Snapshot: true, Upserts: []*p2pv1.PhoneItem{item("a")}, PairedPeers: []string{"phone"}}); err != nil {
		t.Fatal(err)
	}
	a.w = &phoneWatcher{ch: make(chan *p2pv1.WatchLinkResponse, phoneWatchQueue), taken: make(chan struct{})}
	a.h.watch = a.w
	c, err := a.h.Attach("phone", "phone", "ios", false, 0)
	if err != nil {
		t.Fatal(err)
	}
	a.c = c
	if len(signing) > 0 {
		a.signing = signing[0]
	}
	a.h.NoteSigningKey("phone", a.signing)
	a.drain()
	return a
}

func (a *attestHub) drain() {
	for len(a.c.out) > 0 {
		<-a.c.out
	}
	for len(a.w.ch) > 0 {
		<-a.w.ch
	}
}

// challenge takes the challenge the hub sent the stream.
func (a *attestHub) challenge(t testing.TB) []byte {
	t.Helper()
	a.h.sendChallenge(a.c)
	var f p2pv1.PhoneFrame
	if err := proto.Unmarshal(<-a.c.out, &f); err != nil || len(f.GetAttestChallenge().GetChallenge()) != 32 {
		t.Fatalf("challenge frame = %v, %v", &f, err)
	}
	return f.GetAttestChallenge().GetChallenge()
}

// attested runs a good attestation and checks the hub kept the key.
func (a *attestHub) attested(t testing.TB) {
	t.Helper()
	ch := a.challenge(t)
	a.h.HandleFrame(a.c, attestFrame(a.f.attest(t, a.d, ch, a.signing, attestOpts{})), 0)
	if n, _ := a.h.AttestCounts(); n != 1 {
		t.Fatalf("attested = %d", n)
	}
}

func attestFrame(m *p2pv1.PhoneAttest) []byte {
	b, _ := proto.Marshal(&p2pv1.PhoneFrame{Body: &p2pv1.PhoneFrame_Attest{Attest: m}})
	return b
}

// answer sends one answer with the assertion and says whether the app was told and what the phone got.
func (a *attestHub) answer(t testing.TB, id string, assertion []byte) (forwarded bool, refusal string) {
	t.Helper()
	signed := []byte(`{"code":"allow_once","item":"a","op":"` + id + `","v":1}`)
	return a.send(t, id, signed, assertion)
}

func (a *attestHub) send(t testing.TB, id string, signed, assertion []byte) (bool, string) {
	t.Helper()
	b, _ := proto.Marshal(&p2pv1.PhoneFrame{Body: &p2pv1.PhoneFrame_Answer{Answer: &p2pv1.PhoneAnswer{
		ItemId: "a", AnswerId: id, Signed: signed, Signature: make([]byte, 64), Assertion: assertion}}})
	a.h.HandleFrame(a.c, b, 0)
	var fwd bool
	var why string
	select {
	case <-a.w.ch:
		fwd = true
	default:
	}
	select {
	case fr := <-a.c.out:
		var f p2pv1.PhoneFrame
		_ = proto.Unmarshal(fr, &f)
		why = f.GetResult().GetReason()
	default:
	}
	if fwd { // free the pending slot so the next answer is a fresh one
		a.h.mu.Lock()
		clear(a.h.pending)
		clear(a.h.perItem)
		a.h.mu.Unlock()
	}
	return fwd, why
}

func TestAttestVerifyEachStep(t *testing.T) {
	f := newFakeApple(t)
	d := newDevice(t)
	signing := signingKey(t)
	a := newAttestState(AttestWarn, testAppID, "", f.root, time.Now)
	ch := make([]byte, 32)
	rand.Read(ch)
	var c32 [32]byte
	copy(c32[:], ch)
	cases := []struct {
		name string
		o    attestOpts
		want string
	}{
		{"good", attestOpts{}, ""},
		{"good development", attestOpts{aaguid: aaguidDev}, ""},
		{"chain: another root", attestOpts{other: newFakeApple(t)}, "chain"},
		{"chain: no intermediate", attestOpts{noChain: true}, "chain"},
		{"nonce", attestOpts{badNonce: true}, "nonce"},
		{"nonce extension with trailing garbage", attestOpts{trailing: true}, "nonce"},
		{"nonce extension with a second element", attestOpts{twoNonces: true}, "nonce"},
		{"key id", attestOpts{badKeyID: true}, "key_id"},
		{"rp id hash", attestOpts{rp: "TEAM123456.hr.example.other"}, "rp_id"},
		{"counter not zero", attestOpts{counter: 1}, "counter"},
		{"aaguid", attestOpts{aaguid: [16]byte{'x'}}, "aaguid"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := f.attest(t, d, ch, signing, tc.o)
			pub, env, why := a.verifyAttestation(m, c32, signing, time.Now())
			if why != tc.want || (why == "" && (pub == nil || env == "")) {
				t.Fatalf("reason = %q, want %q", why, tc.want)
			}
			if tc.name == "good development" && env != pushEnvDev {
				t.Fatalf("env = %q", env)
			}
		})
	}
	// A key id that is not the certificate key's hash.
	m := f.attest(t, d, ch, signing, attestOpts{})
	m.KeyId = make([]byte, 32)
	if _, _, why := a.verifyAttestation(m, c32, signing, time.Now()); why != "key_id" {
		t.Fatalf("foreign key id: %q", why)
	}
	// A different challenge, or a different signing key, is a different nonce.
	if _, _, why := a.verifyAttestation(f.attest(t, d, ch, signing, attestOpts{}), [32]byte{1}, signing, time.Now()); why != "nonce" {
		t.Fatalf("wrong challenge: %q", why)
	}
	if _, _, why := a.verifyAttestation(f.attest(t, d, ch, signing, attestOpts{}), c32, signingKey(t), time.Now()); why != "nonce" {
		t.Fatalf("wrong signing key: %q", why)
	}
	// With no root set nothing is trusted.
	if _, _, why := newAttestState(AttestWarn, testAppID, "", appleAttestRoots(), time.Now).verifyAttestation(m, c32, signing, time.Now()); why != "chain" {
		t.Fatalf("no root: %q", why)
	}
}

func TestAttestAssertionsAndModes(t *testing.T) {
	t.Run("require accepts a rising counter and refuses the rest", func(t *testing.T) {
		a := newAttestHub(t, AttestRequire, "")
		if fwd, why := a.answer(t, "x0", nil); fwd || why != phoneReasonAttestRequired {
			t.Fatalf("before attestation: fwd=%v why=%q", fwd, why)
		}
		a.attested(t)
		signed := []byte(`{"code":"allow_once","item":"a","op":"x1","v":1}`)
		good := a.d.assert(t, signed, 1, testAppID)
		if fwd, why := a.send(t, "x1", signed, good); !fwd || why != "" {
			t.Fatalf("good assertion: fwd=%v why=%q", fwd, why)
		}
		// A replay of the same assertion on a new answer: the counter did not rise (and the hash differs).
		if fwd, why := a.send(t, "x2", signed, good); fwd || why != phoneReasonAttestInvalid {
			t.Fatalf("replay: fwd=%v why=%q", fwd, why)
		}
		// The same counter again over a new answer, validly signed: not rising.
		s2 := []byte(`{"op":"x3"}`)
		if fwd, why := a.send(t, "x3", s2, a.d.assert(t, s2, 1, testAppID)); fwd || why != phoneReasonAttestInvalid {
			t.Fatalf("flat counter: fwd=%v why=%q", fwd, why)
		}
		if fwd, why := a.send(t, "x3", s2, a.d.assert(t, s2, 2, testAppID)); !fwd || why != "" {
			t.Fatalf("counter 2: fwd=%v why=%q", fwd, why)
		}
		// An assertion over other bytes than the answer's, another app, no assertion, garbage.
		if fwd, _ := a.send(t, "x4", s2, a.d.assert(t, []byte("other"), 3, testAppID)); fwd {
			t.Fatal("assertion over other bytes was accepted")
		}
		if fwd, _ := a.send(t, "x4", s2, a.d.assert(t, s2, 3, "TEAM123456.hr.example.other")); fwd {
			t.Fatal("assertion for another app was accepted")
		}
		if fwd, why := a.send(t, "x4", s2, nil); fwd || why != phoneReasonAttestRequired {
			t.Fatalf("none: fwd=%v why=%q", fwd, why)
		}
		if fwd, _ := a.send(t, "x4", s2, []byte{0xff, 0x00}); fwd {
			t.Fatal("garbage was accepted")
		}
		// A bad assertion consumed no counter: 3 still works.
		if fwd, why := a.send(t, "x4", s2, a.d.assert(t, s2, 3, testAppID)); !fwd || why != "" {
			t.Fatalf("counter 3 after failures: fwd=%v why=%q", fwd, why)
		}
	})
	t.Run("a retry of a pending answer is not asserted again", func(t *testing.T) {
		a := newAttestHub(t, AttestRequire, "")
		a.attested(t)
		signed := []byte(`{"op":"r1"}`)
		as := a.d.assert(t, signed, 1, testAppID)
		b, _ := proto.Marshal(&p2pv1.PhoneFrame{Body: &p2pv1.PhoneFrame_Answer{Answer: &p2pv1.PhoneAnswer{ItemId: "a", AnswerId: "r1", Signed: signed, Assertion: as}}})
		a.h.HandleFrame(a.c, b, 0)
		a.h.HandleFrame(a.c, b, 0)
		if len(a.w.ch) != 1 || len(a.c.out) != 0 {
			t.Fatalf("events=%d out=%d", len(a.w.ch), len(a.c.out))
		}
	})
	t.Run("warn accepts and counts", func(t *testing.T) {
		a := newAttestHub(t, AttestWarn, "")
		if fwd, why := a.answer(t, "w0", nil); !fwd || why != "" {
			t.Fatalf("warn, no assertion: fwd=%v why=%q", fwd, why)
		}
		if _, failed := a.h.AttestCounts(); failed != 1 {
			t.Fatalf("failed = %d", failed)
		}
		a.attested(t)
		if fwd, _ := a.answer(t, "w1", []byte{1, 2}); !fwd {
			t.Fatal("warn refused a bad assertion")
		}
		if _, failed := a.h.AttestCounts(); failed != 2 {
			t.Fatalf("failed = %d", failed)
		}
	})
	t.Run("off sends no challenge and checks nothing", func(t *testing.T) {
		h := NewPhoneHub("acme", "gw")
		publish(t, h, &p2pv1.PublishItemsRequest{PairedPeers: []string{"phone"}})
		c, _ := h.Attach("phone", "p", "ios", false, 0)
		for len(c.out) > 0 {
			<-c.out
		}
		h.sendChallenge(c)
		if len(c.out) != 0 {
			t.Fatal("a challenge was sent with attest off")
		}
		h.HandleFrame(c, attestFrame(&p2pv1.PhoneAttest{KeyId: make([]byte, 32), Attestation: []byte{1}}), 0) // ignored
	})
}

func TestAttestChallengeSingleUseAndPerStream(t *testing.T) {
	a := newAttestHub(t, AttestRequire, "")
	ch := a.challenge(t)
	if ch2 := a.challenge(t); string(ch) == string(ch2) {
		t.Fatal("two challenges are equal")
	}
	// The attestation was made over the first challenge, which the second replaced.
	a.h.HandleFrame(a.c, attestFrame(a.f.attest(t, a.d, ch, a.signing, attestOpts{})), 0)
	if n, f := a.h.AttestCounts(); n != 0 || f != 1 {
		t.Fatalf("stale challenge: attested=%d failed=%d", n, f)
	}
	// The challenge is spent by the first try, good or not.
	ch = a.challenge(t)
	m := a.f.attest(t, a.d, ch, a.signing, attestOpts{})
	a.h.HandleFrame(a.c, attestFrame(m), 0)
	a.h.HandleFrame(a.c, attestFrame(m), 0)
	if n, f := a.h.AttestCounts(); n != 1 || f != 1 {
		t.Fatalf("replayed attestation: attested=%d failed=%d", n, f)
	}
}

func TestAttestNeedsTheAdmittedSigningKey(t *testing.T) {
	a := newAttestHub(t, AttestRequire, "")
	ch := a.challenge(t)
	other := signingKey(t)
	a.h.HandleFrame(a.c, attestFrame(a.f.attest(t, a.d, ch, other, attestOpts{})), 0) // made for a key the phone did not pair with
	if n, _ := a.h.AttestCounts(); n != 0 {
		t.Fatal("an attestation over another signing key was kept")
	}
	h := NewPhoneHub("acme", "gw")
	h.SetAttest(AttestWarn, testAppID, "", a.f.root)
	publish(t, h, &p2pv1.PublishItemsRequest{PairedPeers: []string{"stranger"}})
	c, _ := h.Attach("stranger", "s", "ios", false, 0)
	h.sendChallenge(c)
	h.HandleFrame(c, attestFrame(a.f.attest(t, a.d, <-challengeOf(c), a.signing, attestOpts{})), 0)
	if n, f := h.AttestCounts(); n != 0 || f != 1 {
		t.Fatalf("no admitted key: attested=%d failed=%d", n, f)
	}
}

func challengeOf(c *PhoneConn) chan []byte {
	ch := make(chan []byte, 1)
	var f p2pv1.PhoneFrame
	for len(c.out) > 0 {
		_ = proto.Unmarshal(<-c.out, &f)
		if x := f.GetAttestChallenge(); x != nil {
			ch <- x.Challenge
		}
	}
	return ch
}

func TestAttestStoreSurvivesRestartAndFollowsPairing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "acme"+attestStoreSuffix)
	a := newAttestHub(t, AttestRequire, path)
	a.attested(t)
	signed := []byte(`{"op":"s1"}`)
	if fwd, _ := a.send(t, "s1", signed, a.d.assert(t, signed, 5, testAppID)); !fwd {
		t.Fatal("assertion refused")
	}
	a.h.attest.Load().flush()
	if st, err := osStat(path); err != nil || st&0o077 != 0 {
		t.Fatalf("store mode %v err %v", st, err)
	}
	// A restart: the key and the counter come back, so a replay of counter 5 fails.
	b := newAttestHub(t, AttestRequire, path, a.signing)
	b.d, b.f = a.d, a.f
	if fwd, _ := b.send(t, "s2", signed, a.d.assert(t, signed, 5, testAppID)); fwd {
		t.Fatal("a replay after a restart was accepted")
	}
	if fwd, _ := b.send(t, "s2", signed, a.d.assert(t, signed, 6, testAppID)); !fwd {
		t.Fatal("the next counter after a restart was refused")
	}
	// A phone that leaves the paired list loses its record; the key of a phone admitted a moment ago stays.
	b.h.NoteSigningKey("fresh", signingKey(t))
	if _, err := b.h.Publish(&p2pv1.PublishItemsRequest{PairedPeers: []string{"other"}}); err != nil {
		t.Fatal(err)
	}
	as := b.h.attest.Load()
	as.mu.Lock()
	_, gone := as.m["phone"]
	_, fresh := as.m["fresh"]
	as.mu.Unlock()
	if gone || !fresh {
		t.Fatalf("phone kept=%v fresh kept=%v", gone, fresh)
	}
	// A new signing key (a re-pair) starts the record over.
	b.h.NoteSigningKey("fresh", signingKey(t))
}

// A busy refusal does not spend the counter: the phone's retry carries the same one.
func TestAttestBusyRetryKeepsTheCounter(t *testing.T) {
	a := newAttestHub(t, AttestRequire, "")
	a.attested(t)
	for len(a.w.ch) < cap(a.w.ch) { // the app's side is full
		a.w.ch <- &p2pv1.WatchLinkResponse{}
	}
	signed := []byte(`{"op":"b1"}`)
	as := a.d.assert(t, signed, 4, testAppID)
	if _, why := a.send(t, "b1", signed, as); why != phoneReasonBusy { // send's forwarded flag reads the full queue, so it is not used
		t.Fatalf("full: why=%q", why)
	}
	a.drain()
	if fwd, why := a.send(t, "b1", signed, as); !fwd || why != "" {
		t.Fatalf("retry with the same counter: fwd=%v why=%q", fwd, why)
	}
}

// The counter is written off the hub's lock by a coalescing writer: many answers, one file, and it
// never holds a counter lower than one already written.
func TestAttestCounterIsPersistedCoalesced(t *testing.T) {
	path := filepath.Join(t.TempDir(), "acme"+attestStoreSuffix)
	a := newAttestHub(t, AttestRequire, path)
	a.attested(t)
	as := a.h.attest.Load()
	for i := uint32(1); i <= 20; i++ {
		signed := []byte(fmt.Sprintf(`{"op":"c%d"}`, i))
		if fwd, _ := a.send(t, fmt.Sprintf("c%d", i), signed, a.d.assert(t, signed, i, testAppID)); !fwd {
			t.Fatalf("answer %d refused", i)
		}
	}
	as.flush()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var recs map[string]attestRec
	if err := json.Unmarshal(b, &recs); err != nil || recs["phone"].Counter != 20 {
		t.Fatalf("stored counter = %d, %v", recs["phone"].Counter, err)
	}
	as.mu.Lock()
	dirty, pending := as.dirty, as.timer != nil
	as.mu.Unlock()
	if dirty || pending {
		t.Fatalf("after a flush: dirty=%v timer=%v", dirty, pending)
	}
}

// With no Apple root (rootPEM empty), an app id (and a mode that is not off) is a startup error.
func TestAttestNeedsARootToStart(t *testing.T) {
	f := newFakeApple(t)
	rootPEM := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: f.rder}))
	if err := attestRootsError(testAppID, AttestWarn, ""); err == nil {
		t.Fatal("an app id with an empty root pool started")
	}
	if err := attestRootsError(testAppID, AttestRequire, "not pem"); err == nil {
		t.Fatal("an app id with an unreadable root started")
	}
	if err := attestRootsError("", AttestWarn, ""); err != nil {
		t.Fatalf("no app id is App Attest off: %v", err)
	}
	if err := attestRootsError(testAppID, AttestOff, ""); err != nil {
		t.Fatalf("mode off: %v", err)
	}
	if err := attestRootsError(testAppID, AttestWarn, rootPEM); err != nil { // f.rder is the intermediate; any certificate fills the pool
		t.Fatalf("a root is set: %v", err)
	}
	s := Settings{Enabled: true, Phone: Phone{Enabled: true, AttestAppID: testAppID}}
	s.SetDefaults()
	// Apple's root is built in, so an app id is no startup error of its own (the settings may
	// still fail for other reasons, as here, where no network is set).
	if err := s.Validate(); err != nil && strings.Contains(err.Error(), "phone.attest_app_id") {
		t.Fatalf("the settings with an app id and the built-in root: %v", err)
	}
}

// Apple's root must be pasted into appleAppAttestRootPEM before a release; this fails until it is.
func TestAppleAttestRootIsBuiltIn(t *testing.T) {
	if len(appleAttestRoots().Subjects()) == 0 { //nolint:staticcheck // only counts the pool
		t.Fatal("appleAppAttestRootPEM is empty: no attestation can be trusted (RFC 0052, App Attest)")
	}
}

func TestAttestOverAStream(t *testing.T) {
	r := newPhoneRig(t)
	f, d, signing := newFakeApple(t), newDevice(t), signingKey(t)
	r.hub.SetAttest(AttestRequire, testAppID, "", f.root)
	r.hub.NoteSigningKey(r.kid.ID().String(), signing)
	s := r.mustDial(t, 0)
	var ch []byte
	for ch == nil {
		fr := mustRecv(t, s)
		if x := fr.GetAttestChallenge(); x != nil {
			ch = s.AttestChallenge()
			if string(ch) != string(x.Challenge) || len(ch) != 32 {
				t.Fatalf("challenge %x", ch)
			}
		}
	}
	if err := s.SendAttest(&p2pv1.PhoneAttest{KeyId: []byte{1}, Attestation: []byte{1}}); err == nil {
		t.Fatal("a short key id was sent")
	}
	if err := s.SendAttest(f.attest(t, d, ch, signing, attestOpts{})); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for n, _ := r.hub.AttestCounts(); n == 0 && time.Now().Before(deadline); n, _ = r.hub.AttestCounts() {
		time.Sleep(5 * time.Millisecond)
	}
	if n, f := r.hub.AttestCounts(); n != 1 || f != 0 {
		t.Fatalf("attested=%d failed=%d", n, f)
	}
	signed := []byte(`{"code":"allow_once","item":"a","op":"op1","v":1}`)
	// Without an assertion, require refuses on the stream.
	if err := s.SendAnswer(&p2pv1.PhoneAnswer{ItemId: "a", AnswerId: "op0", Signed: signed, Signature: make([]byte, 64)}); err != nil {
		t.Fatal(err)
	}
	for {
		if res := mustRecv(t, s).GetResult(); res != nil {
			if res.GetReason() != phoneReasonAttestRequired || res.GetStatus() != p2pv1.PhoneAnswerStatus_PHONE_ANSWER_STATUS_REFUSED {
				t.Fatalf("result = %v", res)
			}
			break
		}
	}
	if err := s.SendAnswer(&p2pv1.PhoneAnswer{ItemId: "a", AnswerId: "op1", Signed: signed, Signature: make([]byte, 64), Assertion: d.assert(t, signed, 1, testAppID)}); err != nil {
		t.Fatal(err)
	}
	for {
		if got := r.app.next(t).GetAnswerReceived(); got != nil {
			if got.GetAnswerId() != "op1" {
				t.Fatalf("answer = %v", got)
			}
			break
		}
	}
}

func TestAttestOffSendsNoChallengeOverAStream(t *testing.T) {
	r := newPhoneRig(t)
	s := r.mustDial(t, 0)
	_ = mustRecv(t, s) // the table
	if fr, err := recv(s, 200*time.Millisecond); err == nil {
		t.Fatalf("an extra frame with attest off: %v", fr)
	}
	if s.AttestChallenge() != nil {
		t.Fatal("a challenge with attest off")
	}
}

func TestPhoneAttestSettings(t *testing.T) {
	s := Settings{}
	s.SetDefaults()
	if s.Phone.AttestMode() != AttestWarn {
		t.Fatal("the default is warn")
	}
	if err := s.Validate(); err != nil {
		t.Fatalf("the default needs no phone: %v", err)
	}
	for _, p := range []Phone{{Attest: AttestRequire}, {Attest: AttestOff}, {AttestAppID: testAppID}} {
		c := Settings{Phone: p}
		c.SetDefaults()
		if err := c.Validate(); err == nil || !strings.Contains(err.Error(), "phone.attest") {
			t.Errorf("%+v without phone.enabled: %v", p, err)
		}
	}
	c := Settings{Phone: Phone{Attest: "loud", Enabled: true}}
	c.SetDefaults()
	if err := c.Validate(); err == nil || !strings.Contains(err.Error(), "off, warn or require") {
		t.Errorf("an unknown mode: %v", err)
	}
}

// BenchmarkPhoneAnswerAssertion is one answer frame with its App Attest assertion through the
// hub in require mode: the scan, the assertion's CBOR, two hashes and one P-256 verify, then the
// forward. persist adds the counter's file write.
func BenchmarkPhoneAnswerAssertion(b *testing.B) {
	old := log.Logger
	log.Logger = zerolog.Nop()
	b.Cleanup(func() { log.Logger = old })
	for _, persist := range []bool{false, true} {
		name := map[bool]string{false: "memory", true: "persist"}[persist]
		b.Run(name, func(b *testing.B) {
			path := ""
			if persist {
				path = filepath.Join(b.TempDir(), "acme"+attestStoreSuffix)
			}
			a := newAttestHub(b, AttestRequire, path)
			a.attested(b)
			frames := make([][]byte, b.N)
			signed := make([]byte, 400)
			for i := range frames {
				id := "op" + string(rune('a'+i%26)) + big.NewInt(int64(i)).String()
				frames[i], _ = proto.Marshal(&p2pv1.PhoneFrame{Body: &p2pv1.PhoneFrame_Answer{Answer: &p2pv1.PhoneAnswer{
					ItemId: "a", AnswerId: id, Signed: signed, Signature: make([]byte, 64), Assertion: a.d.assert(b, signed, uint32(i+1), testAppID)}}})
			}
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				a.h.HandleFrame(a.c, frames[i], 0)
				b.StopTimer()
				a.h.mu.Lock()
				clear(a.h.pending)
				clear(a.h.perItem)
				a.h.mu.Unlock()
				for len(a.w.ch) > 0 {
					<-a.w.ch
				}
				b.StartTimer()
			}
			if _, failed := a.h.AttestCounts(); failed != 0 {
				b.Fatalf("failed = %d", failed)
			}
		})
	}
}

func osStat(p string) (os.FileMode, error) {
	st, err := os.Stat(p)
	if err != nil {
		return 0, err
	}
	return st.Mode().Perm(), nil
}
