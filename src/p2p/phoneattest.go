package p2p

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/x509"
	"encoding/asn1"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/fxamacker/cbor/v2"
	"github.com/rs/zerolog/log"
	"google.golang.org/protobuf/proto"

	p2pv1 "github.com/inorbithr/ahto/sdk/go/ahto/p2p/v1"
)

// App Attest for the phone link (RFC 0052, "App Attest"). The gateway sends each phone stream one
// random challenge; the phone answers with Apple's attestation of a hardware key made for the
// phone's signing key, and from then on adds an assertion by that key to each answer. Both are
// checked offline against Apple's documented server-side steps. It proves the signing key was
// made on a genuine Apple device by the app named in p2p.phone.attest_app_id; it does not prove
// the person's consent (the answer's own signature does) or that the device is uncompromised.

// The modes of p2p.phone.attest.
const (
	AttestOff     = "off"     // no challenge, nothing checked
	AttestWarn    = "warn"    // everything is checked; a failure is logged and counted, the answer goes on
	AttestRequire = "require" // an answer without a valid assertion from an attested key is refused
)

const (
	attestStoreSuffix = ".phone-attest.json"
	phoneMaxAttest    = 16 << 10 // one PhoneAttest frame: Apple's object is about 5 KiB
	attestSigningKeep = 10 * 60  // seconds an admitted key is kept before its phone is on the paired list
	attestSaveDelay   = time.Second
	attestWarnEvery   = 10 // seconds between two warn lines for failed assertions

	phoneReasonAttestRequired = "attest_required"
	phoneReasonAttestInvalid  = "attest_invalid"

	tagAttest = 16<<3 | 2 // field 16's tag is two bytes, 0x82 0x01; the first is what the stream loop reads
)

// appleAppAttestRootPEM is Apple's App Attestation Root CA, the trust anchor of every attestation
// chain (https://www.apple.com/certificateauthority/Apple_App_Attestation_Root_CA.pem, the file
// Apple's "Validating apps that connect to your server" points to). Subject "Apple App
// Attestation Root CA", ECDSA P-384, valid 2020-03-18 to 2045-03-15. Fetched from that URL on
// 2026-12-16; SHA-256 fingerprint
// 1C:B9:82:3B:A2:8B:A6:AD:2D:33:A0:06:94:1D:E2:AE:4F:51:3E:F1:D4:E8:31:B9:F7:E0:FA:7B:62:42:C9:32.
const appleAppAttestRootPEM = `-----BEGIN CERTIFICATE-----
MIICITCCAaegAwIBAgIQC/O+DvHN0uD7jG5yH2IXmDAKBggqhkjOPQQDAzBSMSYw
JAYDVQQDDB1BcHBsZSBBcHAgQXR0ZXN0YXRpb24gUm9vdCBDQTETMBEGA1UECgwK
QXBwbGUgSW5jLjETMBEGA1UECAwKQ2FsaWZvcm5pYTAeFw0yMDAzMTgxODMyNTNa
Fw00NTAzMTUwMDAwMDBaMFIxJjAkBgNVBAMMHUFwcGxlIEFwcCBBdHRlc3RhdGlv
biBSb290IENBMRMwEQYDVQQKDApBcHBsZSBJbmMuMRMwEQYDVQQIDApDYWxpZm9y
bmlhMHYwEAYHKoZIzj0CAQYFK4EEACIDYgAERTHhmLW07ATaFQIEVwTtT4dyctdh
NbJhFs/Ii2FdCgAHGbpphY3+d8qjuDngIN3WVhQUBHAoMeQ/cLiP1sOUtgjqK9au
Yen1mMEvRq9Sk3Jm5X8U62H+xTD3FE9TgS41o0IwQDAPBgNVHRMBAf8EBTADAQH/
MB0GA1UdDgQWBBSskRBTM72+aEH/pwyp5frq5eWKoTAOBgNVHQ8BAf8EBAMCAQYw
CgYIKoZIzj0EAwMDaAAwZQIwQgFGnByvsiVbpTKwSga0kP0e8EeDS4+sQmTvb7vn
53O5+FRXgeLhpJ06ysC5PrOyAjEAp5U4xDgEgllF7En3VcE3iexZZtKeYnpqtijV
oyFraWVIyd/dganmrduC1bmTBGwD
-----END CERTIFICATE-----
`

// appleAttestRoots is the trust anchor pool: Apple's root, or an empty pool when it is not set.
func appleAttestRoots() *x509.CertPool { return rootsFromPEM(appleAppAttestRootPEM) }

func rootsFromPEM(p string) *x509.CertPool {
	pool := x509.NewCertPool()
	if blk, _ := pem.Decode([]byte(p)); blk != nil {
		if c, err := x509.ParseCertificate(blk.Bytes); err == nil {
			pool.AddCert(c)
		}
	}
	return pool
}

// attestRootsError is why the gateway cannot start with App Attest on: p2p.phone.attest_app_id is
// set (and the mode is not off) but no root certificate is built in, so no attestation could
// ever be trusted. Nil when App Attest is off or the pool has a root.
func attestRootsError(appID, mode, rootPEM string) error {
	if appID == "" || mode == AttestOff || len(rootsFromPEM(rootPEM).Subjects()) > 0 { //nolint:staticcheck // Subjects only counts the pool here
		return nil
	}
	return errors.New("is set but this gateway has no Apple App Attestation root certificate built in, so no attestation could be trusted; unset p2p.phone.attest_app_id or set p2p.phone.attest to off")
}

// oidAppAttestNonce is the leaf certificate extension that holds the attestation's nonce.
var oidAppAttestNonce = asn1.ObjectIdentifier{1, 2, 840, 113635, 100, 8, 2}

var (
	aaguidProd = [16]byte{'a', 'p', 'p', 'a', 't', 't', 'e', 's', 't'}
	aaguidDev  = [16]byte{'a', 'p', 'p', 'a', 't', 't', 'e', 's', 't', 'd', 'e', 'v', 'e', 'l', 'o', 'p'}
)

// StrictCBOR reads Apple's and the passkey ceremony's objects only: no duplicate keys, indefinite
// lengths or tags; shallow and small. The identity package's WebAuthn reader uses it too.
var StrictCBOR = func() cbor.DecMode {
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

// attestRec is what is kept for one phone.
type attestRec struct {
	SigningKey string `json:"signing_key,omitempty"` // hex, the 65 byte point the phone pairs with, noted at the admit
	SigningAt  int64  `json:"signing_at,omitempty"`  // unix seconds
	KeyID      string `json:"key_id,omitempty"`      // hex, 32 bytes
	Key        string `json:"key,omitempty"`         // hex, the attested public key as a 65 byte point
	Env        string `json:"env,omitempty"`         // production or development
	Counter    uint32 `json:"counter,omitempty"`     // the last assertion counter
	At         int64  `json:"attested_at,omitempty"` // unix seconds
}

// attestEntry is a record with its keys parsed once, so an assertion costs the verify alone.
type attestEntry struct {
	attestRec
	signing []byte
	pub     *ecdsa.PublicKey
}

func (e *attestEntry) parse() {
	e.signing, e.pub = nil, nil
	if b, err := hex.DecodeString(e.SigningKey); err == nil && len(b) == SigningKeyLen {
		e.signing = b
	}
	if b, err := hex.DecodeString(e.Key); err == nil {
		e.pub, _ = ecdsa.ParseUncompressedPublicKey(elliptic.P256(), b)
	}
}

// attestState is one hub's App Attest: the mode, the app, the trust anchors and the records.
type attestState struct {
	mode  string
	rpID  [32]byte
	roots *x509.CertPool
	now   func() time.Time
	path  string // "" keeps the records in memory only

	mu    sync.Mutex
	m     map[string]*attestEntry
	dirty bool        // records changed since the last write; under mu
	timer *time.Timer // the pending write, nil when none; under mu
	wmu   sync.Mutex  // one write at a time, so an older snapshot never lands over a newer one
	delay time.Duration

	attested atomic.Uint64
	failed   atomic.Uint64
	lastWarn atomic.Int64 // unix seconds of the last warn line, so a flood of bad answers logs once per attestWarnEvery
}

func newAttestState(mode, appID, path string, roots *x509.CertPool, now func() time.Time) *attestState {
	a := &attestState{mode: mode, rpID: sha256.Sum256([]byte(appID)), roots: roots, now: now, path: path, m: map[string]*attestEntry{}, delay: attestSaveDelay}
	if b, err := os.ReadFile(path); err == nil && path != "" {
		var recs map[string]attestRec
		if json.Unmarshal(b, &recs) == nil {
			for p, r := range recs {
				e := &attestEntry{attestRec: r}
				e.parse()
				a.m[p] = e
			}
		}
	}
	return a
}

// Persistence. The records are written off the hub's lock, by a coalescing writer: a change marks
// them dirty and, when no write is pending, arms one timer; the timer's write copies the records
// under mu, then marshals and writes outside it. So the answer path does no disk I/O, and a burst
// of answers is one write. A crash loses at most the changes of the last attestSaveDelay: a counter
// that was not yet written reloads lower, so one assertion in that window could be replayed once
// (a replay needs the phone's hardware key, and the answer's own signature and one-shot answer id
// still hold). The file itself never goes back: snapshots are taken and written one at a time under
// wmu, and a counter only rises in memory, so each snapshot has every counter at least as high as the
// one before.

// markDirtyLocked schedules a write; the caller holds mu.
func (a *attestState) markDirtyLocked() {
	if a.path == "" {
		return
	}
	a.dirty = true
	if a.timer == nil {
		a.timer = time.AfterFunc(a.delay, a.flush)
	}
}

// flush writes the records now if they changed (the timer, a test and the gateway's shutdown call it).
func (a *attestState) flush() {
	if a.path == "" {
		return
	}
	a.wmu.Lock()
	defer a.wmu.Unlock()
	a.mu.Lock()
	if a.timer != nil {
		a.timer.Stop()
		a.timer = nil
	}
	if !a.dirty {
		a.mu.Unlock()
		return
	}
	a.dirty = false
	recs := make(map[string]attestRec, len(a.m))
	for p, e := range a.m {
		recs[p] = e.attestRec
	}
	a.mu.Unlock()
	b, _ := json.Marshal(recs)
	writeStoreFile(a.path, b, "attest")
}

// warn logs one line per attestWarnEvery seconds at most; every failure is still counted.
func (a *attestState) warn(peer, reason, msg string) {
	now := a.now().Unix()
	if last := a.lastWarn.Load(); now-last < attestWarnEvery || !a.lastWarn.CompareAndSwap(last, now) {
		return
	}
	log.Warn().Str("peer", peer).Str("reason", reason).Msg(msg)
}

// writeStoreFile writes a phone store atomically with mode 0600 (the push tokens use it too).
func writeStoreFile(path string, b []byte, what string) {
	fail := func() {
		log.Warn().Str("path", path).Str("store", what).Msg("p2p: phone: the store could not be written")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		fail()
		return
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		fail()
		return
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		fail()
	}
}

// noteSigningKey keeps the key a phone paired with (65 bytes). A different key than the one held
// starts the phone's record over: an attestation is bound to one signing key.
func (a *attestState) noteSigningKey(peer string, key []byte) {
	if len(key) != SigningKeyLen {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if e := a.m[peer]; e != nil && bytes.Equal(e.signing, key) {
		return
	}
	e := &attestEntry{attestRec: attestRec{SigningKey: hex.EncodeToString(key), SigningAt: a.now().Unix()}}
	e.parse()
	a.m[peer] = e
	a.markDirtyLocked()
}

// keep drops the record of every phone that is no longer paired (one admitted a moment ago may
// not be on the app's list yet).
func (a *attestState) keep(paired map[string]struct{}) {
	a.mu.Lock()
	defer a.mu.Unlock()
	n, cut := len(a.m), a.now().Unix()-attestSigningKeep
	for p, e := range a.m {
		if _, ok := paired[p]; !ok && (e.Key != "" || e.SigningAt < cut) {
			delete(a.m, p)
		}
	}
	if len(a.m) != n {
		a.markDirtyLocked()
	}
}

// verifyAttestation runs Apple's server-side steps over one attestation and returns the attested
// key (a 65 byte point) and the environment, or the reason it failed. Reasons are short words,
// never bytes of the input.
func (a *attestState) verifyAttestation(m *p2pv1.PhoneAttest, challenge [32]byte, signing []byte, now time.Time) (pub *ecdsa.PublicKey, env, reason string) {
	if len(m.GetKeyId()) != sha256.Size || len(m.GetAttestation()) == 0 || len(m.GetAttestation()) > phoneMaxAttest {
		return nil, "", "bad_frame"
	}
	var o struct {
		Fmt     string `cbor:"fmt"`
		AttStmt struct {
			X5C [][]byte `cbor:"x5c"`
		} `cbor:"attStmt"`
		AuthData []byte `cbor:"authData"`
	}
	if StrictCBOR.Unmarshal(m.GetAttestation(), &o) != nil || o.Fmt != "apple-appattest" || len(o.AttStmt.X5C) == 0 {
		return nil, "", "bad_object"
	}
	// 1. The chain, to Apple's root.
	leaf, err := x509.ParseCertificate(o.AttStmt.X5C[0])
	if err != nil {
		return nil, "", "chain"
	}
	inter := x509.NewCertPool()
	for _, der := range o.AttStmt.X5C[1:] {
		c, err := x509.ParseCertificate(der)
		if err != nil {
			return nil, "", "chain"
		}
		inter.AddCert(c)
	}
	if _, err := leaf.Verify(x509.VerifyOptions{Roots: a.roots, Intermediates: inter, CurrentTime: now, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageAny}}); err != nil {
		return nil, "", "chain"
	}
	// 2-3. The nonce: SHA-256(authData || clientDataHash) is in the leaf's extension.
	cdh := sha256.New()
	cdh.Write(challenge[:])
	cdh.Write(signing)
	nonce := sha256.New()
	nonce.Write(o.AuthData)
	nonce.Write(cdh.Sum(nil))
	var got []byte // exactly one extension: SEQUENCE { [1] EXPLICIT OCTET STRING of 32 bytes }, nothing after or inside it
	for _, e := range leaf.Extensions {
		if e.Id.Equal(oidAppAttestNonce) {
			got = attestNonceOf(e.Value)
		}
	}
	if len(got) != sha256.Size || subtle.ConstantTimeCompare(got, nonce.Sum(nil)) != 1 {
		return nil, "", "nonce"
	}
	// 4-5. The key: the hash of the certificate's public key is the key id.
	pk, ok := leaf.PublicKey.(*ecdsa.PublicKey)
	if !ok || pk.Curve != elliptic.P256() {
		return nil, "", "key_id"
	}
	point, _ := pk.Bytes()
	if h := sha256.Sum256(point); !bytes.Equal(h[:], m.GetKeyId()) {
		return nil, "", "key_id"
	}
	// 6-9. The authenticator data: the app, a counter of 0, the environment, the credential id.
	ad := o.AuthData
	if len(ad) < 55 {
		return nil, "", "bad_object"
	}
	if !bytes.Equal(ad[:32], a.rpID[:]) {
		return nil, "", "rp_id"
	}
	if binary.BigEndian.Uint32(ad[33:37]) != 0 {
		return nil, "", "counter"
	}
	switch [16]byte(ad[37:53]) {
	case aaguidProd:
		env = pushEnvProd
	case aaguidDev:
		env = pushEnvDev
	default:
		return nil, "", "aaguid"
	}
	if n := int(binary.BigEndian.Uint16(ad[53:55])); n != sha256.Size || len(ad) < 55+n || !bytes.Equal(ad[55:55+n], m.GetKeyId()) {
		return nil, "", "key_id"
	}
	return pk, env, ""
}

// attestNonceOf reads the nonce extension's value strictly: one SEQUENCE holding one [1] holding one
// OCTET STRING, with nothing after any of them. It returns nil for anything else.
func attestNonceOf(v []byte) []byte {
	var seq, tagged asn1.RawValue
	if rest, err := asn1.Unmarshal(v, &seq); err != nil || len(rest) != 0 || seq.Class != asn1.ClassUniversal || seq.Tag != asn1.TagSequence {
		return nil
	}
	if rest, err := asn1.Unmarshal(seq.Bytes, &tagged); err != nil || len(rest) != 0 || tagged.Class != asn1.ClassContextSpecific || tagged.Tag != 1 || !tagged.IsCompound {
		return nil
	}
	var n []byte
	if rest, err := asn1.Unmarshal(tagged.Bytes, &n); err != nil || len(rest) != 0 || len(n) != sha256.Size {
		return nil
	}
	return n
}

// attest checks one phone's attestation against the challenge of its stream and keeps the key.
func (a *attestState) attest(peer string, challenge [32]byte, m *p2pv1.PhoneAttest) {
	fail := func(reason string) {
		a.failed.Add(1)
		a.warn(peer, reason, "p2p: phone attest: the attestation was refused")
	}
	a.mu.Lock()
	var signing []byte
	if e := a.m[peer]; e != nil {
		signing = e.signing
	}
	a.mu.Unlock()
	if len(signing) == 0 {
		fail("no_signing_key")
		return
	}
	pub, env, reason := a.verifyAttestation(m, challenge, signing, a.now())
	if reason != "" {
		fail(reason)
		return
	}
	point, _ := pub.Bytes()
	a.mu.Lock()
	defer a.mu.Unlock()
	e := a.m[peer]
	if e == nil || !bytes.Equal(e.signing, signing) { // unpaired or re-admitted while it was checked
		return
	}
	e.KeyID, e.Key, e.Env, e.Counter, e.At = hex.EncodeToString(m.GetKeyId()), hex.EncodeToString(point), env, 0, a.now().Unix()
	e.pub = pub
	a.attested.Add(1)
	a.markDirtyLocked()
	log.Info().Str("peer", peer).Str("env", env).Msg("p2p: phone attest: the phone's key is attested")
}

// checkAnswer verifies the assertion of one answer (signed is PhoneAnswer.signed). It returns the
// reason it failed, "" when it holds, and then the assertion's counter, which the caller passes to
// commit once the answer is really accepted (a busy refusal must not spend the counter, or the
// phone's retry, with the same counter, would fail). A failure is counted and logged. The lock
// covers the lookup only; the CBOR, the hashes and the verify run outside it.
func (a *attestState) checkAnswer(peer string, assertion, signed []byte) (reason string, counter uint32) {
	defer func() {
		if reason != "" {
			a.failed.Add(1)
			a.warn(peer, reason, "p2p: phone attest: the answer has no valid assertion")
		}
	}()
	a.mu.Lock()
	e := a.m[peer]
	var pub *ecdsa.PublicKey
	var last uint32
	if e != nil {
		pub, last = e.pub, e.Counter
	}
	a.mu.Unlock()
	if pub == nil {
		return "not_attested", 0
	}
	if len(assertion) == 0 {
		return "no_assertion", 0
	}
	var as struct {
		Signature         []byte `cbor:"signature"`
		AuthenticatorData []byte `cbor:"authenticatorData"`
	}
	if StrictCBOR.Unmarshal(assertion, &as) != nil || len(as.AuthenticatorData) < 37 {
		return "bad_assertion", 0
	}
	ad := as.AuthenticatorData
	if !bytes.Equal(ad[:32], a.rpID[:]) {
		return "rp_id", 0
	}
	cdh := sha256.Sum256(signed)
	h := sha256.New()
	h.Write(ad)
	h.Write(cdh[:])
	nonce := h.Sum(nil)
	digest := sha256.Sum256(nonce)
	if !ecdsa.VerifyASN1(pub, digest[:], as.Signature) {
		return "signature", 0
	}
	if c := binary.BigEndian.Uint32(ad[33:37]); c > last {
		return "", c
	}
	return "counter", 0
}

// commit moves the peer's counter up to c, after the answer it came with was accepted.
func (a *attestState) commit(peer string, c uint32) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if e := a.m[peer]; e != nil && c > e.Counter {
		e.Counter = c
		a.markDirtyLocked()
	}
}

// FlushAttest writes any records not yet on disk (the gateway's shutdown calls it).
func (s *PhoneLink) FlushAttest() {
	for _, h := range *s.hubs.Load() {
		if a := h.attest.Load(); a != nil {
			a.flush()
		}
	}
}

// SetAttest turns App Attest on for the hub: records are kept in path. roots nil means Apple's.
func (h *PhoneHub) SetAttest(mode, appID, path string, roots *x509.CertPool) {
	if roots == nil {
		roots = appleAttestRoots()
	}
	h.attest.Store(newAttestState(mode, appID, path, roots, h.now))
}

// AttestCounts is how many phone keys were attested and how many attestations or assertions
// failed since the hub started.
func (h *PhoneHub) AttestCounts() (attested, failed uint64) {
	if a := h.attest.Load(); a != nil {
		return a.attested.Load(), a.failed.Load()
	}
	return 0, 0
}

// NoteSigningKey keeps the signing key a phone paired with, for its attestation (AdmitMember
// calls it). A no-op with App Attest off.
func (h *PhoneHub) NoteSigningKey(peer string, key []byte) {
	if a := h.attest.Load(); a != nil {
		a.noteSigningKey(peer, key)
	}
}

// sendChallenge gives the stream its single-use challenge and queues it for the phone.
func (h *PhoneHub) sendChallenge(c *PhoneConn) {
	if h.attest.Load() == nil {
		return
	}
	var ch [32]byte
	_, _ = rand.Read(ch[:])
	h.mu.Lock()
	c.challenge, c.hasChallenge = ch, true
	h.mu.Unlock()
	c.offer(phoneFrame(&p2pv1.PhoneFrame{Body: &p2pv1.PhoneFrame_AttestChallenge{AttestChallenge: &p2pv1.PhoneAttestChallenge{Challenge: ch[:]}}}))
}

// attestFrame takes the phone's attestation: it spends the stream's challenge first, so a second
// attestation, or one nobody asked for, costs nothing. The checks run outside the hub's lock.
func (h *PhoneHub) attestFrame(c *PhoneConn, b []byte) {
	a := h.attest.Load()
	if a == nil {
		return
	}
	h.mu.Lock()
	_, attached := h.conns[c]
	ch, has := c.challenge, c.hasChallenge
	c.challenge, c.hasChallenge = [32]byte{}, false
	h.mu.Unlock()
	if !attached || !has {
		return
	}
	var m p2pv1.PhoneAttest
	if proto.Unmarshal(b, &m) != nil {
		a.failed.Add(1)
		return
	}
	a.attest(c.Peer, ch, &m)
}

// WithAttest turns App Attest on for every hub, existing and later (p2p.phone.attest): records are
// kept in dir, one file per network.
func (s *PhoneLink) WithAttest(mode, appID, dir string) *PhoneLink {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.attestMode, s.attestApp, s.attestDir = mode, appID, dir
	for id, h := range *s.hubs.Load() {
		h.SetAttest(mode, appID, filepath.Join(dir, id+attestStoreSuffix), nil)
	}
	return s
}

// hubOf is Hub, nil on a nil link (the gateway with the phone link off).
func (s *PhoneLink) hubOf(id string) *PhoneHub {
	if s == nil {
		return nil
	}
	return s.Hub(id)
}
