package p2p

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"errors"
	"github.com/inorbithr/ahto/src/p2p/p2ptest"
	"maps"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"
)

func hashOf(raw []byte) []byte { h := sha256.Sum256(raw); return h[:] }

// admitted returns a fixture with one person, "p1", and one node of theirs holding read.
func admitted(t testing.TB) (*v2Fixture, peer.ID, []byte) {
	t.Helper()
	f := newV2(t)
	id := randomID(t)
	f.add(t, f.admin, Draft{Kind: KindPerson, F: [][]byte{[]byte("p1"), []byte("Ada")}})
	adm := f.add(t, f.admin, Draft{Kind: KindAdmit, F: [][]byte{[]byte(id), []byte("laptop"), []byte("p1")}})
	f.add(t, f.admin, Draft{Kind: KindGrant, Arg: uint64(roleRead), F: [][]byte{[]byte("p1"), nil}})
	return f, id, adm
}

func TestSnapshotAuthorize(t *testing.T) {
	f, id, _ := admitted(t)
	s := f.log.Snapshot()
	if !s.Authorize(id, "read") {
		t.Fatal("a granted role is denied")
	}
	if s.Authorize(id, "admin") {
		t.Fatal("a role the person lacks is allowed")
	}
	if s.Authorize(id, "unknown") {
		t.Fatal("a method outside the table is allowed")
	}
	if s.Authorize(randomID(t), "read") {
		t.Fatal("an unknown peer is allowed")
	}
	var nilSnap *Snapshot
	if nilSnap.Authorize(id, "read") || NewLogV2("acme", nil).Authorize(id, "read") {
		t.Fatal("no snapshot must deny")
	}
	if _, ok := nilSnap.Lookup(id); ok {
		t.Fatal("no snapshot has a grant")
	}
	if _, ok := nilSnap.Idle("x"); ok {
		t.Fatal("no snapshot has a policy")
	}
	if n := testing.AllocsPerRun(1000, func() { _ = s.Authorize(id, "read") }); n != 0 {
		t.Fatalf("Authorize allocates %v", n)
	}
}

func TestSnapshotCredential(t *testing.T) {
	f, _, _ := admitted(t)
	key, _ := KeyV2(f.admin)
	cred := f.add(t, f.admin, Draft{Kind: KindCredential, F: [][]byte{[]byte("p1"), key, nil, nil}})
	if !f.log.Snapshot().AuthorizeCredential(key, "read") {
		t.Fatal("a credential of a granted person is denied")
	}
	f.add(t, f.admin, Draft{Kind: KindRevokeCredential, F: [][]byte{key, hashOf(cred)}})
	if f.log.Snapshot().AuthorizeCredential(key, "read") {
		t.Fatal("a revoked credential is allowed")
	}
	if _, ok := f.log.Snapshot().Credential(key); ok {
		t.Fatal("a revoked credential has a grant")
	}
}

// A passkey binds with its WebAuthn id, AAGUID and backup flags, which the snapshot keeps
// by id; a key or an id seen before is refused, revoked or not, and a device key carries none
// of them.
func TestPasskeyBinding(t *testing.T) {
	f, _, _ := admitted(t)
	_, gpub := p2ptest.Guardians(2)
	key, other := TagEd25519(gpub[:32]), TagEd25519(gpub[32:])
	id, aaguid := []byte("raw-id"), bytes.Repeat([]byte{0xaa}, 16)
	for name, d := range map[string]Draft{
		"a device key with an AAGUID": {F: [][]byte{[]byte("p1"), key, nil, aaguid}},
		"a device key with flags":     {Arg: PasskeyBackedUp, F: [][]byte{[]byte("p1"), key, nil, nil}},
		"a short AAGUID":              {F: [][]byte{[]byte("p1"), key, id, aaguid[:15]}},
		"an unknown flag":             {Arg: 0x01, F: [][]byte{[]byte("p1"), key, id, aaguid}},
		"an id past MaxPasskeyID":     {F: [][]byte{[]byte("p1"), key, make([]byte, MaxPasskeyID+1), aaguid}},
	} {
		d.Kind = KindCredential
		if _, err := f.log.Add(f.admin, d); err == nil {
			t.Errorf("%s was bound", name)
		}
	}
	cred := f.add(t, f.admin, Draft{Kind: KindCredential, Arg: PasskeyBackupEligible | PasskeyBackedUp, F: [][]byte{[]byte("p1"), key, id, aaguid}})
	s := f.log.Snapshot()
	if p, ok := s.Passkey(id); !ok || p.Key != string(key) || p.AAGUID != [16]byte(aaguid) || p.Flags != PasskeyBackupEligible|PasskeyBackedUp {
		t.Fatalf("passkey = %+v, %v", p, ok)
	}
	if g, ok := s.Credential(key); !ok || g.Person != "p1" {
		t.Fatalf("the passkey's grant = %+v, %v", g, ok)
	}
	if n := testing.AllocsPerRun(1000, func() { _, _ = s.Passkey(id) }); n != 0 {
		t.Fatalf("Passkey allocates %v", n)
	}
	for name, d := range map[string]Draft{
		"a bound passkey id": {F: [][]byte{[]byte("p1"), other, id, aaguid}},
		"a bound key":        {F: [][]byte{[]byte("p1"), key, []byte("new-id"), aaguid}},
	} {
		d.Kind = KindCredential
		if _, err := f.log.Add(f.admin, d); err == nil {
			t.Errorf("%s was bound again", name)
		}
	}
	f.add(t, f.admin, Draft{Kind: KindRevokeCredential, F: [][]byte{key, hashOf(cred)}})
	s = f.log.Snapshot()
	if _, ok := s.Credential(key); ok {
		t.Fatal("a revoked passkey counts")
	}
	if _, ok := s.Passkey(id); !ok {
		t.Fatal("a revoked passkey's id is forgotten, so it could be bound again")
	}
	if _, err := f.log.Add(f.admin, Draft{Kind: KindCredential, F: [][]byte{[]byte("p1"), other, id, aaguid}}); err == nil {
		t.Error("a revoked passkey id was bound again")
	}
}

// An authenticators entry lets a passkey bind only from a listed AAGUID and, with
// RefuseSynced, only when it is not backed up; a device key binds either way, and sign-in
// reads the same rule through AdmitPasskey. An empty list allows any authenticator.
func TestAuthenticators(t *testing.T) {
	f, _, _ := admitted(t)
	_, gpub := p2ptest.Guardians(3)
	key := func(i int) []byte { return TagEd25519(gpub[32*i : 32*(i+1)]) }
	listed, other := bytes.Repeat([]byte{0xaa}, 16), bytes.Repeat([]byte{0xbb}, 16)
	for name, d := range map[string]Draft{
		"a short AAGUID":   {F: [][]byte{listed[:15]}},
		"too many AAGUIDs": {F: [][]byte{make([]byte, (MaxAuthenticators+1)*16)}},
		"an unknown flag":  {Arg: 2, F: [][]byte{listed}},
	} {
		d.Kind = KindAuthenticators
		if _, err := f.log.Add(f.admin, d); err == nil {
			t.Errorf("%s was set", name)
		}
	}
	f.add(t, f.admin, Draft{Kind: KindAuthenticators, Arg: RefuseSynced, F: [][]byte{listed}})
	s := f.log.Snapshot()
	if p, _ := s.PasskeyPolicy(); !bytes.Equal(p.AAGUIDs, listed) || !p.RefuseSynced {
		a, synced := p.AAGUIDs, p.RefuseSynced
		t.Fatalf("authenticators = %x, %v", a, synced)
	}
	for name, d := range map[string]Draft{
		"an unlisted passkey": {F: [][]byte{[]byte("p1"), key(0), []byte("id-1"), other}},
		"a synced passkey":    {Arg: PasskeyBackupEligible | PasskeyBackedUp, F: [][]byte{[]byte("p1"), key(0), []byte("id-1"), listed}},
	} {
		d.Kind = KindCredential
		if _, err := f.log.Add(f.admin, d); err == nil {
			t.Errorf("%s was bound", name)
		}
	}
	f.add(t, f.admin, Draft{Kind: KindCredential, Arg: PasskeyBackupEligible, F: [][]byte{[]byte("p1"), key(0), []byte("id-1"), listed}})
	f.add(t, f.admin, Draft{Kind: KindCredential, F: [][]byte{[]byte("p1"), key(1), nil, nil}})
	s = f.log.Snapshot()
	for _, c := range []struct {
		aaguid []byte
		flags  byte
		ok     bool
	}{{listed, PasskeyBackupEligible, true}, {other, 0, false}, {listed, PasskeyBackupEligible | PasskeyBackedUp, false}} {
		if err := s.AdmitPasskey(Passkey{AAGUID: [16]byte(c.aaguid), Flags: c.flags}); (err == nil) != c.ok {
			t.Errorf("AdmitPasskey(%x, %#x) = %v", c.aaguid, c.flags, err)
		}
	}
	if n := testing.AllocsPerRun(1000, func() { _ = s.AdmitPasskey(Passkey{AAGUID: [16]byte(listed)}) }); n != 0 {
		t.Fatalf("AdmitPasskey allocates %v", n)
	}
	f.add(t, f.admin, Draft{Kind: KindAuthenticators, F: [][]byte{nil}})
	s = f.log.Snapshot()
	if p, _ := s.PasskeyPolicy(); len(p.AAGUIDs) != 0 || p.RefuseSynced || s.AdmitPasskey(Passkey{AAGUID: [16]byte(other), Flags: PasskeyBackedUp}) != nil {
		t.Fatalf("an empty list still restricts: %+v", p)
	}
	f.add(t, f.admin, Draft{Kind: KindCredential, Arg: PasskeyBackupEligible | PasskeyBackedUp, F: [][]byte{[]byte("p1"), key(2), []byte("id-2"), other}})
	var none *Snapshot
	if p, roots := none.PasskeyPolicy(); p.AAGUIDs != nil || p.RefuseSynced || roots != nil || none.AdmitPasskey(Passkey{AAGUID: [16]byte(other), Flags: PasskeyBackedUp}) != nil {
		t.Fatal("a nil snapshot restricts")
	}
}

// An authenticators entry reaches the passkeys bound before it: the ones it refuses stop
// counting until a later entry admits them again, on the log that made it and on one that
// replays it. It may not refuse every admin's credential.
func TestAuthenticatorsReachBound(t *testing.T) {
	f, _, _ := admitted(t)
	_, gpub := p2ptest.Guardians(3)
	key := func(i int) []byte { return TagEd25519(gpub[32*i : 32*(i+1)]) }
	listed, other := bytes.Repeat([]byte{0xaa}, 16), bytes.Repeat([]byte{0xbb}, 16)
	synced := uint64(PasskeyBackupEligible | PasskeyBackedUp)
	f.add(t, f.admin, Draft{Kind: KindGrant, Arg: uint64(roleAdmin), F: [][]byte{[]byte("p1"), nil}})
	f.add(t, f.admin, Draft{Kind: KindCredential, Arg: synced, F: [][]byte{[]byte("p1"), key(0), []byte("id-0"), listed}})
	if _, err := f.log.Add(f.admin, Draft{Kind: KindAuthenticators, Arg: RefuseSynced, F: [][]byte{nil}}); !errors.Is(err, ErrLastAdmin) {
		t.Fatalf("refusing the only admin's passkey: %v, want ErrLastAdmin", err)
	}
	if _, ok := f.log.Snapshot().Credential(key(0)); !ok {
		t.Fatal("a refused entry still took the passkey away")
	}
	device := f.add(t, f.admin, Draft{Kind: KindCredential, F: [][]byte{[]byte("p1"), key(1), nil, nil}})
	want := func(l *LogV2, name string, pk bool) {
		t.Helper()
		s := l.Snapshot()
		if _, ok := s.Credential(key(0)); ok != pk {
			t.Errorf("%s: the passkey counts = %v, want %v", name, ok, pk)
		}
		if _, ok := s.Credential(key(1)); !ok {
			t.Errorf("%s: the device key stopped counting", name)
		}
		k0 := key(0)
		if n := testing.AllocsPerRun(100, func() { _, _ = s.Credential(k0) }); n != 0 {
			t.Errorf("%s: Credential allocates %v", name, n)
		}
	}
	for _, c := range []struct {
		name string
		d    Draft
		pk   bool
	}{
		{"refuse synced", Draft{Arg: RefuseSynced, F: [][]byte{nil}}, false},
		{"allow synced again", Draft{F: [][]byte{nil}}, true},
		{"list another authenticator", Draft{F: [][]byte{other}}, false},
		{"list its authenticator", Draft{F: [][]byte{append(bytes.Clone(other), listed...)}}, true},
		{"list another again", Draft{F: [][]byte{other}}, false},
	} {
		c.d.Kind = KindAuthenticators
		f.add(t, f.admin, c.d)
		want(f.log, c.name, c.pk)
	}
	l2 := NewLogV2("acme", nil)
	if err := l2.Restore(f.log.Encode()); err != nil {
		t.Fatal(err)
	}
	want(l2, "replayed", false)
	if _, err := f.log.Add(f.admin, Draft{Kind: KindRevokeCredential, F: [][]byte{key(1), hashOf(device)}}); !errors.Is(err, ErrLastAdmin) {
		t.Errorf("revoking the last usable admin key: %v, want ErrLastAdmin", err)
	}
}

// An attestation entry names the roots a passkey must chain to: a passkey binds only with
// the tag of one of them, a later authenticators entry keeps them, and an empty entry
// clears them. Each root is a DER public key and the entry has no arg.
func TestAttestationRoots(t *testing.T) {
	f, _, _ := admitted(t)
	_, gpub := p2ptest.Guardians(3)
	key := func(i int) []byte { return TagEd25519(gpub[32*i : 32*(i+1)]) }
	ck, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKIXPublicKey(&ck.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	tag, aaguid := RootTag(der), bytes.Repeat([]byte{0xaa}, 16)
	for name, d := range map[string]Draft{
		"a root that is not DER": {F: [][]byte{der[1:], nil, nil, nil, nil}},
		"an arg":                 {Arg: 1, F: [][]byte{der, nil, nil, nil, nil}},
		"an arg and no roots":    {Arg: 1, F: [][]byte{nil, nil, nil, nil, nil}},
	} {
		d.Kind = KindAttestation
		if _, err := f.log.Add(f.admin, d); err == nil {
			t.Errorf("%s was set", name)
		}
	}
	f.add(t, f.admin, Draft{Kind: KindAttestation, F: [][]byte{nil, der, nil, nil, nil}})
	f.add(t, f.admin, Draft{Kind: KindAuthenticators, F: [][]byte{nil}})
	s := f.log.Snapshot()
	if p, roots := s.PasskeyPolicy(); len(p.Roots) != 1 || p.Roots[0] != tag || len(roots) != 1 || !bytes.Equal(roots[0], der) {
		t.Fatalf("policy %+v, roots %x: want the one root", p, roots)
	}
	if _, err := f.log.Add(f.admin, Draft{Kind: KindCredential, F: [][]byte{[]byte("p1"), key(0), []byte("id-0"), aaguid}}); err == nil {
		t.Error("an unattested passkey was bound")
	}
	if _, err := f.log.Add(f.admin, Draft{Kind: KindCredential, Arg: RootTag([]byte("other")) << 8, F: [][]byte{[]byte("p1"), key(0), []byte("id-0"), aaguid}}); err == nil {
		t.Error("a passkey of another root was bound")
	}
	f.add(t, f.admin, Draft{Kind: KindCredential, Arg: tag<<8 | PasskeyBackupEligible, F: [][]byte{[]byte("p1"), key(1), []byte("id-1"), aaguid}})
	s = f.log.Snapshot()
	if p, ok := s.Passkey([]byte("id-1")); !ok || p.Root != tag || p.Flags != PasskeyBackupEligible {
		t.Fatalf("passkey %+v, %v: want root %x", p, ok, tag)
	}
	if err := s.AdmitPasskey(Passkey{AAGUID: [16]byte(aaguid)}); err == nil {
		t.Error("an unattested passkey signs in")
	}
	if n := testing.AllocsPerRun(1000, func() { _ = s.AdmitPasskey(Passkey{AAGUID: [16]byte(aaguid), Root: tag}) }); n != 0 {
		t.Fatalf("AdmitPasskey allocates %v", n)
	}
	l2 := NewLogV2("acme", nil)
	if err := l2.Restore(f.log.Encode()); err != nil {
		t.Fatal(err)
	}
	if p, roots := l2.Snapshot().PasskeyPolicy(); len(p.Roots) != 1 || !bytes.Equal(roots[0], der) {
		t.Fatalf("replayed policy %+v: want the root", p)
	}
	f.add(t, f.admin, Draft{Kind: KindAttestation, F: [][]byte{nil, nil, nil, nil, nil}})
	s = f.log.Snapshot()
	if p, roots := s.PasskeyPolicy(); len(p.Roots) != 0 || roots != nil || s.AdmitPasskey(Passkey{AAGUID: [16]byte(aaguid)}) != nil {
		t.Fatalf("cleared, yet %+v, %x", p, roots)
	}
	f.add(t, f.admin, Draft{Kind: KindCredential, F: [][]byte{[]byte("p1"), key(2), []byte("id-2"), aaguid}})
}

// Every time and expiry is at most the largest int64, so the state's signed second counts
// and the uint64 the log carries never disagree.
func TestTimeRange(t *testing.T) {
	f, _, _ := admitted(t)
	for name, d := range map[string]Draft{
		"a time past MaxInt64":    {Time: math.MaxInt64 + 1},
		"an expiry past MaxInt64": {Expires: math.MaxInt64 + 1},
	} {
		d.Kind, d.F = KindPerson, [][]byte{[]byte("p2"), []byte("Bo")}
		if _, err := f.log.Add(f.admin, d); err == nil {
			t.Errorf("%s was applied", name)
		}
	}
	f.add(t, f.admin, Draft{Kind: KindPerson, Expires: math.MaxInt64, F: [][]byte{[]byte("p2"), []byte("Bo")}})
}

// A grant names a resource glob: "" is network-wide, any other holds only for the resources
// it matches, and an ungrant takes back only the grant it names.
func TestScopedGrant(t *testing.T) {
	f, _, _ := admitted(t)
	key, _ := KeyV2(f.admin)
	f.add(t, f.admin, Draft{Kind: KindCredential, F: [][]byte{[]byte("p1"), key, nil, nil}})
	scoped := f.add(t, f.admin, Draft{Kind: KindGrant, Arg: uint64(roleAdmin), F: [][]byte{[]byte("p1"), []byte("acme/*")}})
	s := f.log.Snapshot()
	g, ok := s.Credential(key)
	if !ok || g.Person != "p1" || g.Roles != roleRead {
		t.Fatalf("credential grant = %+v, %v", g, ok)
	}
	if len(g.Scoped) != 1 || g.Scoped[0] != (Scope{Glob: "acme/*", Roles: roleAdmin}) {
		t.Fatalf("scoped = %+v", g.Scoped)
	}
	if n := testing.AllocsPerRun(1000, func() { _, _ = s.Credential(key) }); n != 0 {
		t.Fatalf("Credential allocates %v", n)
	}
	f.add(t, f.admin, Draft{Kind: KindUngrant, F: [][]byte{[]byte("p1"), hashOf(scoped)}})
	if g, _ := f.log.Snapshot().Credential(key); len(g.Scoped) != 0 || g.Roles != roleRead {
		t.Fatalf("after the ungrant: %+v", g)
	}
	// Two grants on one glob: an ungrant takes back its own roles and keeps the other's, and
	// a second ungrant of the same grant is refused.
	rd := f.add(t, f.admin, Draft{Kind: KindGrant, Arg: uint64(roleRead), F: [][]byte{[]byte("p1"), []byte("acme/*")}})
	ad := f.add(t, f.admin, Draft{Kind: KindGrant, Arg: uint64(roleAdmin), F: [][]byte{[]byte("p1"), []byte("acme/*")}})
	f.add(t, f.admin, Draft{Kind: KindUngrant, F: [][]byte{[]byte("p1"), hashOf(ad)}})
	if g, _ := f.log.Snapshot().Credential(key); len(g.Scoped) != 1 || g.Scoped[0] != (Scope{Glob: "acme/*", Roles: roleRead}) {
		t.Fatalf("one of two grants on a glob taken back: scoped = %+v", g.Scoped)
	}
	if _, err := f.log.Add(f.admin, Draft{Kind: KindUngrant, F: [][]byte{[]byte("p1"), hashOf(ad)}}); !errors.Is(err, ErrBadEntry) {
		t.Fatalf("a grant taken back twice: %v, want %v", err, ErrBadEntry)
	}
	f.add(t, f.admin, Draft{Kind: KindUngrant, F: [][]byte{[]byte("p1"), hashOf(rd)}})
	if g, _ := f.log.Snapshot().Credential(key); len(g.Scoped) != 0 || g.Roles != roleRead {
		t.Fatalf("both grants on a glob taken back: %+v", g)
	}
	if _, err := f.log.Add(f.admin, Draft{Kind: KindGrant, Arg: 1, F: [][]byte{[]byte("p1"), []byte("[")}}); err == nil {
		t.Fatal("a malformed glob is granted")
	}
}

func TestRevokeSwapsSnapshot(t *testing.T) {
	f, id, adm := admitted(t)
	old := f.log.Snapshot()
	f.add(t, f.admin, Draft{Kind: KindRevokeNode, F: [][]byte{[]byte(id), hashOf(adm)}})
	now := f.log.Snapshot()
	if old == now {
		t.Fatal("the snapshot was not swapped")
	}
	if !old.Authorize(id, "read") {
		t.Fatal("a published snapshot changed under its reader")
	}
	if now.Authorize(id, "read") {
		t.Fatal("a revoked node is allowed")
	}
	// A revoke naming a stale admission ends nothing: re-admit, then replay the old revoke.
	f.add(t, f.admin, Draft{Kind: KindAdmit, F: [][]byte{[]byte(id), []byte("laptop"), []byte("p1")}, Expires: 1}) // new hash
	f.add(t, f.admin, Draft{Kind: KindRevokeNode, F: [][]byte{[]byte(id), hashOf(adm)}})
	if g, _ := f.log.Snapshot().Lookup(id); !g.Live {
		t.Fatal("a stale revoke ended the new admission")
	}
}

func TestRevokePersonEndsNodes(t *testing.T) {
	f, id, _ := admitted(t)
	_, gpub := p2ptest.Guardians(1)
	cred := TagEd25519(gpub)
	f.add(t, f.admin, Draft{Kind: KindCredential, F: [][]byte{[]byte("p1"), cred, nil, nil}})
	p := f.log.raws()[2] // the person entry
	f.add(t, f.admin, Draft{Kind: KindRevokePerson, F: [][]byte{[]byte("p1"), hashOf(p)}})
	if f.log.Authorize(id, "read") || f.log.Snapshot().AuthorizeCredential(cred, "read") {
		t.Fatal("a node or credential of a revoked person is allowed")
	}
	// Admitted again, the person starts with no bindings: the old ones stay dead.
	f.add(t, f.admin, Draft{Kind: KindPerson, F: [][]byte{[]byte("p1"), []byte("Ada")}})
	f.add(t, f.admin, Draft{Kind: KindGrant, Arg: uint64(roleRead), F: [][]byte{[]byte("p1"), nil}})
	if f.log.Authorize(id, "read") || f.log.Snapshot().AuthorizeCredential(cred, "read") {
		t.Fatal("a re-admitted person's old node or credential is allowed")
	}
	f.add(t, f.admin, Draft{Kind: KindAdmit, Arg: 1, F: [][]byte{[]byte(id), []byte("laptop"), []byte("p1")}})
	if !f.log.Authorize(id, "read") {
		t.Fatal("a node admitted again is denied")
	}
}

func TestReadmissionWorks(t *testing.T) {
	f, id, adm := admitted(t)
	f.add(t, f.admin, Draft{Kind: KindRevokeNode, F: [][]byte{[]byte(id), hashOf(adm)}})
	f.add(t, f.admin, Draft{Kind: KindAdmit, Arg: 1, F: [][]byte{[]byte(id), []byte("again"), []byte("p1")}})
	if !f.log.Authorize(id, "read") {
		t.Fatal("a re-admitted node is denied")
	}
}

func TestUngrantAndExpiry(t *testing.T) {
	f, id, _ := admitted(t)
	var read []byte
	for _, raw := range f.log.Since(0) {
		if e, _ := ParseV2(raw); e.Kind == KindGrant {
			read = hashOf(raw)
		}
	}
	for _, d := range []Draft{
		{Kind: KindUngrant, F: [][]byte{[]byte("p1"), hashOf([]byte("no such grant"))}},
		{Kind: KindUngrant, F: [][]byte{[]byte("p1"), []byte("acme/*")}},
		{Kind: KindUngrant, F: [][]byte{[]byte("p2"), read}},
	} {
		if _, err := f.log.Add(f.admin, d); !errors.Is(err, ErrBadEntry) {
			t.Fatalf("ungrant %q: %v, want ErrBadEntry", d.F[1], err)
		}
	}
	f.add(t, f.admin, Draft{Kind: KindUngrant, F: [][]byte{[]byte("p1"), read}})
	if f.log.Authorize(id, "read") {
		t.Fatal("an ungranted role is allowed")
	}
	g := newV2(t)
	n := randomID(t)
	g.add(t, g.admin, Draft{Kind: KindPerson, Expires: 1000, F: [][]byte{[]byte("p"), []byte("x")}})
	g.add(t, g.admin, Draft{Kind: KindAdmit, F: [][]byte{[]byte(n), []byte("n"), []byte("p")}})
	g.add(t, g.admin, Draft{Kind: KindGrant, Arg: uint64(roleRead), F: [][]byte{[]byte("p"), nil}})
	if g.log.Authorize(n, "read") {
		t.Fatal("an expired person is allowed")
	}
}

// allowNewestReader lets the log take KindMinReader up to ReaderVersion (maxReader), which
// production does not until a service writes it. The one switch.
func allowNewestReader(t testing.TB) {
	t.Helper()
	was := maxReader
	maxReader = ReaderVersion
	t.Cleanup(func() { maxReader = was })
}

func TestMinReaderBlocks(t *testing.T) {
	allowNewestReader(t)
	f, id, _ := admitted(t)
	f.log.pretend(ReaderVersion-1, 0) // a node one reader behind
	f.add(t, f.admin, Draft{Kind: KindMinReader, Arg: ReaderVersion - 1})
	if !f.log.Authorize(id, "read") {
		t.Fatal("a min reader this code meets blocks")
	}
	f.add(t, f.admin, Draft{Kind: KindMinReader, Arg: ReaderVersion})
	if f.log.Authorize(id, "read") {
		t.Fatal("a log needing a newer reader still authorizes")
	}
}

// A policy entry makes its profile the network's, sets that profile's idle expiry and the
// network's outage policy: 0 is fail_closed, 1 to 60 serves the last verified snapshot that
// many minutes. Anything else, an entry without the outage byte, and a profile name other
// than personal or enterprise, is refused and changes nothing.
func TestPolicyOutage(t *testing.T) {
	f, _, _ := admitted(t)
	if d, p := f.log.Snapshot().Outage(), f.log.Snapshot().Profile(); d != 0 || p != "" {
		t.Fatalf("outage %v, profile %q before any policy, want fail_closed and none", d, p)
	}
	for _, tc := range []struct {
		f1   []byte
		want time.Duration
	}{{[]byte{15}, 15 * time.Minute}, {[]byte{60}, time.Hour}, {[]byte{0}, 0}, {[]byte{1}, time.Minute}} {
		f.add(t, f.admin, Draft{Kind: KindPolicy, Arg: 3600, F: [][]byte{[]byte("enterprise"), tc.f1}})
		if d := f.log.Snapshot().Outage(); d != tc.want {
			t.Fatalf("outage %v for %v, want %v", d, tc.f1, tc.want)
		}
	}
	if v, ok := f.log.Snapshot().Idle("enterprise"); !ok || v != 3600 || f.log.Snapshot().Profile() != "enterprise" {
		t.Fatalf("idle %d %v, profile %q", v, ok, f.log.Snapshot().Profile())
	}
	// The last policy entry names the network's profile; the other keeps its idle value.
	f.add(t, f.admin, Draft{Kind: KindPolicy, Arg: 7200, F: [][]byte{[]byte("personal"), {1}}})
	if p := f.log.Snapshot().Profile(); p != "personal" {
		t.Fatalf("profile %q after a personal policy", p)
	}
	f.add(t, f.admin, Draft{Kind: KindPolicy, Arg: 3600, F: [][]byte{[]byte("enterprise"), {1}}})
	for _, fs := range [][][]byte{
		{[]byte("enterprise"), {61}}, {[]byte("enterprise"), {255}}, {[]byte("enterprise"), nil},
		{[]byte("enterprise"), {0, 15}}, {[]byte("enterprise")}, {nil, {15}},
		{[]byte("team"), {15}}, {[]byte("Enterprise"), {15}}, {[]byte("enterprise\x00"), {15}},
	} {
		if _, err := f.log.Add(f.admin, Draft{Kind: KindPolicy, Arg: 60, F: fs}); !errors.Is(err, ErrBadEntry) {
			t.Fatalf("policy %v: %v", fs, err)
		}
	}
	if d := f.log.Snapshot().Outage(); d != time.Minute {
		t.Fatalf("a refused policy changed the outage to %v", d)
	}
	if v, _ := f.log.Snapshot().Idle("enterprise"); v != 3600 {
		t.Fatalf("a refused policy changed the idle expiry to %d", v)
	}
	if p := f.log.Snapshot().Profile(); p != "enterprise" {
		t.Fatalf("a refused policy changed the profile to %q", p)
	}
	if (*Snapshot)(nil).Outage() != 0 || (*Snapshot)(nil).Profile() != "" {
		t.Fatal("no snapshot serves")
	}
}

func TestUnknownKinds(t *testing.T) {
	f, id, _ := admitted(t)
	n := f.log.Len()
	if _, err := f.log.Add(f.admin, Draft{Kind: 99}); !errors.Is(err, ErrBadEntry) || !errors.Is(err, errCritical) {
		t.Fatalf("a critical unknown kind: %v", err)
	}
	if f.log.Len() != n {
		t.Fatal("a refused entry was kept")
	}
	if _, err := f.log.Add(f.admin, Draft{Kind: 99, Flags: FlagNonCritical, F: [][]byte{{1}}}); err != nil {
		t.Fatalf("a non-critical unknown kind: %v", err)
	}
	if f.log.Len() != n+1 || !f.log.Authorize(id, "read") {
		t.Fatal("skipping changed authorization")
	}
}

func TestSignerRules(t *testing.T) {
	f, _, _ := admitted(t)
	other := newV2(t).admin
	if _, err := f.log.Add(other, Draft{Kind: KindPerson, F: [][]byte{[]byte("x"), []byte("x")}}); err == nil {
		t.Fatal("a stranger's entry was taken")
	}
	adminKey, _ := KeyV2(f.admin)
	if _, err := f.log.Add(f.admin, Draft{Kind: KindDelegate, F: [][]byte{adminKey}}); err == nil {
		t.Fatal("a delegated admin delegated")
	}
	f.add(t, f.ca, Draft{Kind: KindUndelegate, F: [][]byte{adminKey}})
	if _, err := f.log.Add(f.admin, Draft{Kind: KindPerson, F: [][]byte{[]byte("x"), []byte("x")}}); err == nil {
		t.Fatal("an undelegated admin signed")
	}
}

func TestAppendContract(t *testing.T) {
	f, _, _ := admitted(t)
	g := NewLogV2("acme", nil)
	for _, r := range f.log.raws() {
		if ok, err := g.Append(r); !ok || err != nil {
			t.Fatalf("append: %v %v", ok, err)
		}
	}
	if ok, err := g.Append(f.log.raws()[0]); ok || err != nil {
		t.Fatalf("a held entry: %v %v", ok, err)
	}
	if _, err := g.Append(f.log.raws()[len(f.log.raws())-1][:10]); !errors.Is(err, ErrBadEntry) {
		t.Fatalf("a short entry: %v", err)
	}
	h := NewLogV2("acme", nil)
	if _, err := h.Append(f.log.raws()[2]); !errors.Is(err, ErrGap) {
		t.Fatalf("a gap: %v", err)
	}
	// A different admin-signed entry at a held index is a fork.
	fork, _ := f.log.dom.seal(f.admin, 2, sha256.Sum256(f.log.raws()[1]), Draft{Kind: KindPerson, Time: 5, F: [][]byte{[]byte("z"), []byte("z")}})
	if _, err := g.Append(fork); !errors.Is(err, ErrFork) {
		t.Fatalf("a fork: %v", err)
	}
	if _, err := NewLogV2("other", nil).Append(f.log.raws()[0]); !errors.Is(err, ErrBadEntry) {
		t.Fatalf("another network: %v", err)
	}
}

// A fork is judged by the admins in force at its index, not by today's.
func TestForkUsesAdminsAtIndex(t *testing.T) {
	f, _, _ := admitted(t)
	late, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	lateKey, _ := KeyV2(late)
	adminKey, _ := KeyV2(f.admin)
	f.add(t, f.ca, Draft{Kind: KindDelegate, F: [][]byte{lateKey}})
	f.add(t, f.ca, Draft{Kind: KindUndelegate, F: [][]byte{adminKey}})
	forkAt2 := func(key crypto.Signer) []byte {
		raw, _ := f.log.dom.seal(key, 2, sha256.Sum256(f.log.raws()[1]), Draft{Kind: KindPerson, Time: 5, F: [][]byte{[]byte("z"), []byte("z")}})
		return raw
	}
	if _, err := f.log.Append(forkAt2(f.admin)); !errors.Is(err, ErrFork) {
		t.Fatalf("a fork by the admin of that time: %v", err)
	}
	if _, err := f.log.Append(forkAt2(late)); !errors.Is(err, ErrBadEntry) {
		t.Fatalf("a fork by a key delegated later: %v", err)
	}
}

// A fork is classified by our own admin timeline, at the entry where the branches part,
// where the other branch chains on ours: a key this log delegated later is a bad entry
// there. An entry further along the other branch chains on entries we lack, so it is only
// diverged, whatever its signer, and a sync walks back to the parting entry.
func TestForkUsesOwnBranchTimeline(t *testing.T) {
	f := newV2(t)
	late, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	lateKey, _ := KeyV2(late)
	other := NewLogV2("acme", nil)
	for _, raw := range f.log.raws() {
		if _, err := other.Append(raw); err != nil {
			t.Fatal(err)
		}
	}
	parts := f.log.Len()
	person := Draft{Kind: KindPerson, F: [][]byte{[]byte("p1"), []byte("Ada")}}
	// This branch: the admin adds two entries, then the CA delegates late. The other: the
	// CA delegates late first, and late signs.
	f.add(t, f.admin, person)
	f.add(t, f.admin, Draft{Kind: KindPerson, F: [][]byte{[]byte("p2"), []byte("Bo")}})
	f.add(t, f.ca, Draft{Kind: KindDelegate, F: [][]byte{lateKey}})
	if _, err := other.Add(f.ca, Draft{Kind: KindDelegate, F: [][]byte{lateKey}}); err != nil {
		t.Fatal(err)
	}
	theirs, err := other.Add(late, person)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.log.Append(theirs); !errors.Is(err, ErrDiverged) {
		t.Fatalf("an entry of a delegate on another branch: %v, want %v", err, ErrDiverged)
	}
	// The entry where the branches part is the CA's delegation, which we hold only later.
	if _, err := f.log.Append(other.raws()[parts]); !errors.Is(err, ErrFork) {
		t.Fatalf("the entry where the branches part: %v, want %v", err, ErrFork)
	}
}

// A validly signed entry of a key this log never saw, on another branch, is diverged, not
// a bad entry: it may sit above a fork, which the parting entry shows. The same key at the
// parting entry is a bad entry.
func TestForkUnknownKeyIsDiverged(t *testing.T) {
	f := newV2(t)
	f.add(t, f.admin, Draft{Kind: KindPerson, F: [][]byte{[]byte("p1"), []byte("Ada")}})
	f.add(t, f.admin, Draft{Kind: KindPerson, F: [][]byte{[]byte("p2"), []byte("Bo")}})
	stranger := newV2(t)
	stranger.add(t, stranger.admin, Draft{Kind: KindPerson, F: [][]byte{[]byte("p1"), []byte("Cy")}})
	if _, err := f.log.Append(stranger.log.raws()[2]); !errors.Is(err, ErrDiverged) {
		t.Fatalf("an unknown key's entry on another branch: %v, want %v", err, ErrDiverged)
	}
}

func TestSaveLoad(t *testing.T) {
	f, id, _ := admitted(t)
	path := filepath.Join(t.TempDir(), "sub", "log.v2")
	if err := f.log.Save(path); err != nil {
		t.Fatal(err)
	}
	l, err := LoadLogV2(path, "acme", nil)
	if err != nil {
		t.Fatal(err)
	}
	if l.Len() != f.log.Len() || l.Head() != f.log.Head() || !l.Authorize(id, "read") {
		t.Fatal("the loaded log differs")
	}
	if l2, err := LoadLogV2(filepath.Join(t.TempDir(), "none"), "acme", nil); err != nil || l2.Len() != 0 {
		t.Fatal("a missing file is not an empty log")
	}
	b, _ := os.ReadFile(path)
	for _, i := range []int{10, len(b) / 2, len(b) - 3} {
		c := append([]byte(nil), b...)
		c[i] ^= 1
		bad := filepath.Join(t.TempDir(), "bad")
		if err := os.WriteFile(bad, c, 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadLogV2(bad, "acme", nil); err == nil {
			t.Fatalf("a file with byte %d flipped loaded", i)
		}
	}
	trunc := filepath.Join(t.TempDir(), "trunc")
	if err := os.WriteFile(trunc, b[:len(b)-1], 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadLogV2(trunc, "acme", nil); err == nil {
		t.Fatal("a truncated file loaded")
	}
	if _, err := LoadLogV2(path, "other", nil); err == nil {
		t.Fatal("a file loaded in another network")
	}
	// A file cut at a frame boundary is a shorter log; cut anywhere else, it is refused.
	ends, end := map[int]uint64{0: 0}, 0
	for i, r := range f.log.raws() {
		end += 4 + len(r)
		ends[end] = uint64(i + 1)
	}
	for cut := range len(b) {
		if err := os.WriteFile(trunc, b[:cut], 0o600); err != nil {
			t.Fatal(err)
		}
		l, err := LoadLogV2(trunc, "acme", nil)
		if n, ok := ends[cut]; ok != (err == nil) || ok && l.Len() != n {
			t.Fatalf("a file cut at byte %d: %v", cut, err)
		}
	}
}

func TestAuthorizeConcurrent(t *testing.T) {
	f, id, adm := admitted(t)
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for range 20000 {
				f.log.Authorize(id, "read")
			}
		})
	}
	f.add(t, f.admin, Draft{Kind: KindRevokeNode, F: [][]byte{[]byte(id), hashOf(adm)}})
	wg.Wait()
	if f.log.Authorize(id, "read") {
		t.Fatal("allowed after revoke")
	}
}

// Concurrent Adds must each take the next index: every one succeeds and the chain verifies.
func TestAddConcurrent(t *testing.T) {
	f := newV2(t)
	var wg sync.WaitGroup
	errs := make([]error, 8)
	for i := range errs {
		wg.Go(func() {
			_, errs[i] = f.log.Add(f.admin, Draft{Kind: KindPerson, F: [][]byte{{byte(i)}, []byte("x")}})
		})
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "log.v2")
	if err := f.log.Save(path); err != nil {
		t.Fatal(err)
	}
	if l, err := LoadLogV2(path, "acme", nil); err != nil || l.Len() != 2+8 {
		t.Fatalf("the chain does not load: %v", err)
	}
}

// TestSaveConcurrent: the node and the admin CLI may save one log at once; each save
// must succeed, every result must load, and the file stays private to its owner.
func TestSaveConcurrent(t *testing.T) {
	f, _, _ := admitted(t)
	path := filepath.Join(t.TempDir(), "log.v2")
	for range 100 {
		var wg sync.WaitGroup
		errs := make([]error, 2)
		for i := range errs {
			wg.Go(func() { errs[i] = f.log.Save(path) })
		}
		wg.Wait()
		if err := errors.Join(errs...); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadLogV2(path, "acme", nil); err != nil {
			t.Fatal(err)
		}
	}
	if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v, %v: want 0600", fi.Mode().Perm(), err)
	}
}

// TestOwnership: what Add returns and the methods table a log is given are the caller's;
// changing them changes nothing in the log. A signer seal cannot sign with is refused,
// not sealed unsigned.
func TestOwnership(t *testing.T) {
	f, id, _ := admitted(t)
	raw := f.add(t, f.admin, Draft{Kind: KindPerson, F: [][]byte{[]byte("p2"), []byte("Bo")}})
	clear(raw)
	path := filepath.Join(t.TempDir(), "log.v2")
	if err := f.log.Save(path); err != nil {
		t.Fatal(err)
	}
	methods := maps.Clone(testMethods)
	l, err := LoadLogV2(path, "acme", nil)
	if err != nil {
		t.Fatalf("the log kept the bytes Add returned: %v", err)
	}
	methods["read"] = roleAdmin
	if !l.Authorize(id, "read") {
		t.Fatal("the log shares the caller's methods table")
	}
	type opaque struct{ crypto.Signer }
	if _, err := f.log.Add(opaque{f.admin}, Draft{Kind: KindPerson, F: [][]byte{[]byte("p3"), []byte("Cy")}}); err != nil {
		t.Fatalf("the admin key behind crypto.Signer alone cannot sign: %v", err)
	}
}

// TestInviteJoin: an invite admits one person with one credential, once, before it expires;
// the log holds its hash and never the token.
func TestInviteJoin(t *testing.T) {
	f, _, _ := admitted(t)
	token := []byte("a token of thirty-two bytes, yes")
	h := sha256.Sum256(token)
	now := uint64(time.Now().Unix())
	inv := func(h []byte, by string, arg, exp uint64) error {
		_, err := f.log.Add(f.admin, Draft{Kind: KindInvite, Arg: arg, Expires: exp, F: [][]byte{h, []byte(by)}})
		return err
	}
	for name, err := range map[string]error{
		"short hash":   inv(h[:31], "p1", uint64(roleRead), now+60),
		"no roles":     inv(h[:], "p1", 0, now+60),
		"no expiry":    inv(h[:], "p1", uint64(roleRead), 0),
		"past expiry":  inv(h[:], "p1", uint64(roleRead), now-1),
		"not a person": inv(h[:], "nobody", uint64(roleRead), now+60),
	} {
		if err == nil {
			t.Errorf("an invite with %s was taken", name)
		}
	}
	if err := inv(h[:], "p1", uint64(roleRead), now+60); err != nil {
		t.Fatal(err)
	}
	if inv(h[:], "p1", uint64(roleRead), now+60) == nil {
		t.Error("one token hash was invited twice")
	}
	key, _ := KeyV2(f.admin)
	join := func(h []byte, who string, cred []byte, at uint64) error {
		_, err := f.log.Add(f.admin, Draft{Kind: KindJoin, Time: at, F: [][]byte{h, []byte(who), cred, nil, nil}})
		return err
	}
	other := sha256.Sum256([]byte("another token"))
	for name, err := range map[string]error{
		"a tampered token": join(other[:], "p2", key, 0),
		"a known person":   join(h[:], "p1", key, 0),
		"no key":           join(h[:], "p2", []byte{KeyEd25519, 1}, 0),
	} {
		if err == nil {
			t.Errorf("a join with %s was taken", name)
		}
	}
	if err := join(h[:], "p2", key, 0); err != nil {
		t.Fatal(err)
	}
	s := f.log.Snapshot()
	if g, ok := s.Credential(key); !ok || !g.Live || g.Person != "p2" || g.Roles != roleRead || !s.AuthorizeCredential(key, "read") {
		t.Fatalf("the joined credential: %+v %v", g, ok)
	}
	if i, ok := s.Invite(h); !ok || i.UsedBy != "p2" || i.By != "p1" || len(s.Invites()) != 1 {
		t.Fatalf("the used invite: %+v %v", i, ok)
	}
	_, gk := p2ptest.Guardians(1)
	k2 := TagEd25519(gk)
	if join(h[:], "p3", k2, 0) == nil {
		t.Error("a used invite admitted again")
	}
	h2 := sha256.Sum256([]byte("a second token"))
	if err := inv(h2[:], "p1", uint64(roleRead), now+60); err != nil {
		t.Fatal(err)
	}
	if join(h2[:], "p3", key, 0) == nil {
		t.Error("a bound credential joined again")
	}
	if join(h2[:], "p3", k2, now+60) == nil {
		t.Error("an expired invite admitted")
	}
	if join(h2[:], "p3", k2, 1<<63) == nil {
		t.Error("an invite was joined at a time past 2^63, which wraps negative as an int64")
	}
	if bytes.Contains(f.log.Encode(), token) {
		t.Error("the log holds the token")
	}
	if i, _ := s.Invite(h2); i.By != "" {
		t.Error("an older snapshot sees a newer invite")
	}
}

// An open invite can be revoked once; a used, revoked or unknown one cannot, and a revoked
// invite admits no one.
func TestRevokeInvite(t *testing.T) {
	f, _, _ := admitted(t)
	now := uint64(time.Now().Unix())
	h := sha256.Sum256([]byte("a token"))
	f.add(t, f.admin, Draft{Kind: KindInvite, Arg: uint64(roleRead), Expires: now + 60, F: [][]byte{h[:], []byte("p1")}})
	revoke := func(h []byte) error {
		_, err := f.log.Add(f.admin, Draft{Kind: KindRevokeInvite, F: [][]byte{h}})
		return err
	}
	other := sha256.Sum256([]byte("unknown"))
	if revoke(other[:]) == nil || revoke(h[:16]) == nil {
		t.Error("an unknown invite was revoked")
	}
	if err := revoke(h[:]); err != nil {
		t.Fatal(err)
	}
	if i, ok := f.log.Snapshot().Invite(h); !ok || !i.Revoked {
		t.Fatalf("the revoked invite: %+v %v", i, ok)
	}
	if revoke(h[:]) == nil {
		t.Error("an invite was revoked twice")
	}
	key, _ := KeyV2(f.admin)
	if _, err := f.log.Add(f.admin, Draft{Kind: KindJoin, F: [][]byte{h[:], []byte("p2"), key, nil, nil}}); err == nil {
		t.Error("a revoked invite admitted")
	}
	h2 := sha256.Sum256([]byte("a used token"))
	f.add(t, f.admin, Draft{Kind: KindInvite, Arg: uint64(roleRead), Expires: now + 60, F: [][]byte{h2[:], []byte("p1")}})
	f.add(t, f.admin, Draft{Kind: KindJoin, F: [][]byte{h2[:], []byte("p2"), key, nil, nil}})
	if revoke(h2[:]) == nil {
		t.Error("a used invite was revoked")
	}
}

// Any kind may carry the key of the person who asked for it and a short note after its own
// fields; a non-key actor, a long note or a third extra field is refused.
func TestActorAndNote(t *testing.T) {
	f, _, _ := admitted(t)
	key, _ := KeyV2(f.admin)
	grant := func(extra ...[]byte) error {
		_, err := f.log.Add(f.admin, Draft{Kind: KindGrant, Arg: uint64(roleRead), F: append([][]byte{[]byte("p1"), nil}, extra...)})
		return err
	}
	for name, extra := range map[string][][]byte{
		"a non-key actor":   {[]byte("someone")},
		"a long note":       {key, bytes.Repeat([]byte("x"), MaxNote+1)},
		"three extra field": {key, nil, nil},
	} {
		if grant(extra...) == nil {
			t.Errorf("a grant with %s was taken", name)
		}
	}
	for _, extra := range [][][]byte{nil, {key}, {nil, []byte("why")}, {key, bytes.Repeat([]byte("x"), MaxNote)}} {
		if err := grant(extra...); err != nil {
			t.Fatalf("a grant with %d extra fields: %v", len(extra), err)
		}
	}
	raw := f.add(t, f.admin, Draft{Kind: KindGrant, Arg: uint64(roleRead), F: [][]byte{[]byte("p1"), nil, key, []byte("why")}})
	e, err := ParseV2(raw)
	if err != nil || !bytes.Equal(e.Actor(), key) || string(e.Note()) != "why" {
		t.Fatalf("actor %x note %q: %v", e.Actor(), e.Note(), err)
	}
	if e, _ := ParseV2(f.add(t, f.admin, Draft{Kind: KindGrant, Arg: uint64(roleRead), F: [][]byte{[]byte("p1"), nil}})); e.Actor() != nil || e.Note() != nil {
		t.Error("an entry without an actor names one")
	}
}

// Credentials walks the credentials that count and skips revoked ones.
func TestCredentials(t *testing.T) {
	f, _, _ := admitted(t)
	key, _ := KeyV2(f.admin)
	cred := f.add(t, f.admin, Draft{Kind: KindCredential, F: [][]byte{[]byte("p1"), key, nil, nil}})
	count := func() (n int) {
		for k, g := range f.log.Snapshot().Credentials() {
			if k != string(key) || g.Person != "p1" {
				t.Errorf("credential %x of %q", k, g.Person)
			}
			n++
		}
		return n
	}
	if n := count(); n != 1 {
		t.Fatalf("%d credentials, want 1", n)
	}
	f.add(t, f.admin, Draft{Kind: KindRevokeCredential, F: [][]byte{key, hashOf(cred)}})
	if n := count(); n != 0 {
		t.Fatalf("%d credentials after the revoke, want 0", n)
	}
}

// CheckPolicy is the one check the log's apply and SetNetworkPolicy share.
func TestCheckPolicy(t *testing.T) {
	for _, c := range []struct {
		profile string
		outage  time.Duration
		ok      bool
	}{
		{ProfilePersonal, 0, true},
		{ProfileEnterprise, MaxOutage, true},
		{"team", 0, false},
		{ProfilePersonal, MaxOutage + time.Minute, false},
		{ProfilePersonal, -time.Minute, false},
	} {
		if err := CheckPolicy(c.profile, c.outage); (err == nil) != c.ok {
			t.Errorf("CheckPolicy(%q, %v) = %v", c.profile, c.outage, err)
		}
	}
}

// TestSnapshotAt: a node revoked at T2 was live at T1 and is gone at T3, and a node admitted
// after T1 was not a member at T1 (RFC 0037, issue 287).
func TestSnapshotAt(t *testing.T) {
	f := newV2(t)
	base := uint64(time.Now().Unix()) + 100
	at := func(s uint64) time.Time { return time.Unix(int64(base+s), 0) }
	gone, late := randomID(t), randomID(t)
	f.add(t, f.admin, Draft{Kind: KindPerson, Time: base, F: [][]byte{[]byte("p1"), []byte("Ada")}})
	adm := f.add(t, f.admin, Draft{Kind: KindAdmit, Time: base + 10, F: [][]byte{[]byte(gone), []byte("laptop"), []byte("p1")}})
	f.add(t, f.admin, Draft{Kind: KindRevokeNode, Time: base + 20, F: [][]byte{[]byte(gone), hashOf(adm)}})
	f.add(t, f.admin, Draft{Kind: KindAdmit, Time: base + 30, F: [][]byte{[]byte(late), []byte("laptop"), []byte("p1")}})
	for _, c := range []struct {
		name        string
		id          peer.ID
		when        uint64
		live, named bool
	}{
		{"before it was admitted", gone, 5, false, false},
		{"live, revoked later", gone, 15, true, true},
		{"after the revoke", gone, 25, false, true},
		{"another node, before its admit", late, 25, false, false},
		{"another node, after its admit", late, 35, true, true},
	} {
		live, named := f.log.SnapshotAt(at(c.when)).AdmitsAt(c.id, at(c.when))
		if live != c.live || named != c.named {
			t.Errorf("%s: live=%v named=%v, want %v %v", c.name, live, named, c.live, c.named)
		}
	}
	if f.log.SnapshotAt(time.Unix(0, 0)) != nil {
		t.Error("a time before the log began has a snapshot")
	}
	if live, _ := f.log.Snapshot().Admits(gone); live {
		t.Error("the current snapshot changed by the replay")
	}
}

// An admit with no person makes the peer a workload and rebinds the peer if it is bound
// already, so the log refuses one for a peer that is live as a workload or as a person's
// device, and takes it again once the peer is revoked (#571).
func TestApplyRefusesWorkloadAdmitOfLivePeer(t *testing.T) {
	f, device, _ := admitted(t)
	workload := randomID(t)
	f.add(t, f.admin, Draft{Kind: KindAdmit, F: [][]byte{[]byte(workload), []byte("svc"), nil}})
	old, err := f.log.Add(f.admin, Draft{Kind: KindAdmit, F: [][]byte{[]byte(workload), []byte("svc"), nil}})
	if err != nil {
		t.Fatalf("a log below reader %d replays an older double admit: %v", admitReader, err)
	}
	f.add(t, f.admin, Draft{Kind: KindRevokeNode, F: [][]byte{[]byte(workload), hashOf(old)}})
	f.add(t, f.admin, Draft{Kind: KindMinReader, Arg: admitReader})
	admit := func(id peer.ID) ([]byte, error) {
		return f.log.Add(f.admin, Draft{Kind: KindAdmit, F: [][]byte{[]byte(id), []byte("svc"), nil}})
	}
	first, err := admit(workload)
	if err != nil {
		t.Fatalf("first admit: %v", err)
	}
	if _, err := admit(workload); !errors.Is(err, ErrBadEntry) {
		t.Fatalf("second admit of a live workload = %v, want ErrBadEntry", err)
	}
	if _, err := admit(device); !errors.Is(err, ErrBadEntry) {
		t.Fatalf("admit of a person's live device = %v, want ErrBadEntry", err)
	}
	if g, ok := f.log.Snapshot().Lookup(device); !ok || g.Person != "p1" {
		t.Fatalf("the device was rebound: %+v", g)
	}
	f.add(t, f.admin, Draft{Kind: KindRevokeNode, F: [][]byte{[]byte(workload), hashOf(first)}})
	if _, err := admit(workload); err != nil {
		t.Fatalf("admit after a revoke: %v", err)
	}
}

// An ungrant may name a join, the roles an invite gave (atlas/rfc/0047, P2): it is refused
// until the log's minimum reader is 6, takes back that join's roles and leaves the person's
// other grants and the person itself, and a checkpoint keeps the rule.
func TestUngrantOfAJoin(t *testing.T) {
	f, _, _ := admitted(t)
	now := uint64(time.Now().Unix())
	token := sha256.Sum256([]byte("a token"))
	key, _ := KeyV2(f.admin)
	f.add(t, f.admin, Draft{Kind: KindInvite, Arg: uint64(roleRead | 4), Expires: now + 600, F: [][]byte{token[:], []byte("p1")}})
	join := f.add(t, f.admin, Draft{Kind: KindJoin, F: [][]byte{token[:], []byte("p2"), key, nil, nil}})
	grant := f.add(t, f.admin, Draft{Kind: KindGrant, Arg: 8, F: [][]byte{[]byte("p2"), nil}})
	held := func() RoleSet { g, _ := f.log.Snapshot().Credential(key); return g.Roles }
	if held() != roleRead|4|8 {
		t.Fatalf("before: %v", held())
	}
	ungrantJoin := Draft{Kind: KindUngrant, F: [][]byte{[]byte("p2"), hashOf(join)}}
	if _, err := f.log.Add(f.admin, ungrantJoin); !errors.Is(err, ErrBadEntry) {
		t.Fatalf("an ungrant of a join before reader %d: %v, want %v", UngrantJoinReader, err, ErrBadEntry)
	}
	// An ungrant of a plain grant needs no reader: it never did.
	f.add(t, f.admin, Draft{Kind: KindUngrant, F: [][]byte{[]byte("p2"), hashOf(grant)}})
	if held() != roleRead|4 {
		t.Fatalf("after a plain ungrant: %v", held())
	}
	f.add(t, f.admin, Draft{Kind: KindMinReader, Arg: UngrantJoinReader})
	f.add(t, f.admin, ungrantJoin)
	if g, ok := f.log.Snapshot().Credential(key); !ok || g.Roles != 0 || !g.Live || g.Person != "p2" {
		t.Fatalf("after the ungrant of the join: %+v %v, want a live person with no roles", g, ok)
	}
	if _, err := f.log.Add(f.admin, ungrantJoin); !errors.Is(err, ErrBadEntry) {
		t.Fatalf("a join taken back twice: %v", err)
	}
	// A node one reader behind is fenced by the entry that gates the rule: it authorizes
	// nothing, never more.
	old, id, _ := admitted(t)
	old.log.pretend(UngrantJoinReader-1, 0)
	if !old.log.Authorize(id, "read") {
		t.Fatal("a node one reader behind authorizes nothing before the gate")
	}
	old.add(t, old.admin, Draft{Kind: KindMinReader, Arg: UngrantJoinReader})
	if old.log.Authorize(id, "read") {
		t.Fatal("a node that does not know the rule still authorizes")
	}
}

// A grant entry's expires field is the grant's end from reader 7 (atlas/rfc/0047, D9): before
// the log is fenced to it the field is ignored on a grant, as it always was; after it the
// grant gives nothing once its time has come, network-wide and on a glob, while the person's
// other grants stay; admin never expires; a checkpoint keeps the times.
func TestGrantExpiry(t *testing.T) {
	f, _, _ := admitted(t)
	key, _ := KeyV2(f.admin)
	f.add(t, f.admin, Draft{Kind: KindCredential, F: [][]byte{[]byte("p1"), key, nil, nil}})
	// The clock stands still, or an entry the log stamps itself can be a second later than the
	// grant with now's time that follows it, which the log refuses.
	now := time.Now()
	still := func() time.Time { return now }
	clock = still
	t.Cleanup(func() { clock = time.Now })
	held := func() (RoleSet, []Scope) { g, _ := f.log.Snapshot().Credential(key); return g.Roles, g.Scoped }
	at := func(d time.Duration) uint64 { return uint64(now.Add(d).Unix()) }
	grant := func(bits RoleSet, glob string, exp uint64) error {
		_, err := f.log.Add(f.admin, Draft{Kind: KindGrant, Arg: uint64(bits), Time: uint64(now.Unix()), Expires: exp, F: [][]byte{[]byte("p1"), []byte(glob)}})
		return err
	}
	// Before reader 7 the field is ignored: the grant holds past the time it names.
	if err := grant(4, "", at(time.Hour)); err != nil {
		t.Fatal(err)
	}
	clock = func() time.Time { return now.Add(2 * time.Hour) }
	if r, _ := held(); r != roleRead|4 {
		t.Fatalf("before the fence: %b, want the grant to hold (the field was ignored)", r)
	}
	clock = still
	f.add(t, f.admin, Draft{Kind: KindMinReader, Arg: ExpiryReader})
	for name, err := range map[string]error{
		"expiring before it starts": grant(8, "", at(-time.Hour)),
		"an admin that expires":     grant(roleAdmin, "", at(time.Hour)),
	} {
		if !errors.Is(err, ErrBadEntry) {
			t.Errorf("%s: %v, want %v", name, err, ErrBadEntry)
		}
	}
	// Past the fence: a grant for an hour, a grant for a day, one on a glob for an hour.
	for _, g := range []struct {
		bits RoleSet
		glob string
		for_ time.Duration
	}{{8, "", time.Hour}, {16, "", 24 * time.Hour}, {32, "acme/*", time.Hour}, {64, "acme/*", 24 * time.Hour}} {
		if err := grant(g.bits, g.glob, at(g.for_)); err != nil {
			t.Fatal(err)
		}
	}
	if r, sc := held(); r != roleRead|4|8|16 || len(sc) != 1 || sc[0] != (Scope{Glob: "acme/*", Roles: 32 | 64}) {
		t.Fatalf("before the hour: roles %b scoped %+v", r, sc)
	}
	clock = func() time.Time { return now.Add(2 * time.Hour) }
	if r, sc := held(); r != roleRead|4|16 || len(sc) != 1 || sc[0] != (Scope{Glob: "acme/*", Roles: 64}) {
		t.Fatalf("after the hour: roles %b scoped %+v; want read, 4 (never timed) and 16; 64 on acme/*", r, sc)
	}
	// The state a checkpoint restores holds the same: the times are in it.
	st, err := decodeState(f.log.st.encode(), f.log.st.network, nil)
	if err != nil {
		t.Fatal(err)
	}
	if g, _ := st.snapshot().Credential(key); g.Roles != roleRead|4|16 || len(g.Scoped) != 1 || g.Scoped[0].Roles != 64 {
		t.Fatalf("after a checkpoint round trip: %+v", g)
	}
	clock = func() time.Time { return now.Add(48 * time.Hour) }
	if r, sc := held(); r != roleRead|4 || len(sc) != 0 {
		t.Fatalf("after the day: roles %b scoped %+v", r, sc)
	}
}

// From reader 8 the log refuses an entry stamped past the reader's clock plus WallSkew, in
// Append and in the writer's own seal; before it any time is taken, as it always was. The
// refusal is not a split: the same entry is taken once the clock has caught up. Load and
// SnapshotAt read no wall clock (atlas/rfc/0050, Phase 2 step 1).
func TestEntryTimeUpperBound(t *testing.T) {
	allowNewestReader(t)
	t.Cleanup(func() { clock = time.Now })
	now := time.Now()
	ahead := uint64(now.Add(2 * WallSkew).Unix())
	person := func(f *v2Fixture) Draft {
		return Draft{Kind: KindPerson, Time: ahead, F: [][]byte{[]byte("p2"), []byte("Bo")}}
	}
	signed := func(f *v2Fixture) []byte { // bypasses the writer's bound: a peer's entry
		raw, err := f.log.dom.seal(f.admin, uint64(f.log.ents.len()), f.log.head, person(f))
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}

	// minReader < 8: taken, and the log's time jumps there.
	old := newV2(t)
	if ok, err := old.log.Append(signed(old)); err != nil || !ok {
		t.Fatalf("minReader below %d: %v %v, want the entry taken", TimeReader, ok, err)
	}

	// minReader >= 8: refused, not stored, then taken once the clock is there.
	f := newV2(t)
	f.add(t, f.ca, Draft{Kind: KindMinReader, Arg: TimeReader})
	n, raw := f.log.Len(), signed(f)
	if _, err := f.log.Seal(f.admin, person(f)); !errors.Is(err, ErrBadEntry) {
		t.Fatalf("the writer sealed an entry past its clock: %v", err)
	}
	if ok, err := f.log.Append(raw); ok || !errors.Is(err, ErrBadEntry) || !errors.Is(err, errTimeAhead) {
		t.Fatalf("an entry stamped too far ahead: %v %v, want %v", ok, err, errTimeAhead)
	}
	if f.log.Len() != n || f.log.LastTime().Unix() > now.Add(time.Minute).Unix() {
		t.Fatal("a refused entry was stored or moved the log's time")
	}
	inside := Draft{Kind: KindPerson, Time: uint64(now.Add(WallSkew / 2).Unix()), F: [][]byte{[]byte("p3"), []byte("Cy")}}
	if _, err := f.log.Add(f.admin, inside); err != nil {
		t.Fatalf("an entry inside the skew was refused: %v", err)
	}
	if _, err := f.log.Add(f.admin, Draft{Kind: KindPerson, Time: ahead, F: [][]byte{[]byte("p4"), []byte("Di")}}); !errors.Is(err, ErrBadEntry) {
		t.Fatalf("Add stamped past the clock: %v", err)
	}
	// The retry after the clock catches up: sealed on the head it names, so seal it again.
	clock = func() time.Time { return now.Add(2 * WallSkew) }
	if _, err := f.log.Add(f.admin, person(f)); err != nil {
		t.Fatalf("after the clock caught up: %v", err)
	}

	// An entry a consensus group committed is taken whatever this node's clock says: the
	// proposer bounded it, and every voter must take what was committed.
	c := newV2(t)
	c.add(t, c.ca, Draft{Kind: KindMinReader, Arg: TimeReader})
	if ok, err := c.log.AppendCommitted(signed(c)); err != nil || !ok {
		t.Fatalf("AppendCommitted of an entry ahead of the clock: %v %v", ok, err)
	}

	// Replay reads no wall clock: a log whose last entry is ahead of the clock loads, and
	// SnapshotAt answers.
	clock = time.Now
	g := NewLogV2("acme", nil)
	if err := g.load(f.log.Encode(), nil, nil); err != nil || g.Len() != f.log.Len() {
		t.Fatalf("replay with a slow clock: %v", err)
	}
	if g.SnapshotAt(now.Add(3*WallSkew)) == nil {
		t.Fatal("SnapshotAt answered nothing")
	}
}

// Production takes KindMinReader up to ssoReader, the newest a service writes (SetSignInRules),
// and refuses one above it, so a leaked CA cannot fence every node.
func TestProductionRefusesReaderAboveSso(t *testing.T) {
	f := newV2(t)
	d := Draft{Kind: KindMinReader, Arg: ssoReader + 1}
	if _, err := f.log.Add(f.ca, d); err == nil || !strings.Contains(err.Error(), "is above 10, the newest there is") {
		t.Fatalf("a production node took reader 11: %v", err)
	}
}

// A fence over a log whose last entry is stamped past now plus WallSkew would lock the writer
// out (every stamp is the last time, which the log then refuses): the writer refuses the fence
// with the gap named, and takes it once the clock has passed the entry.
func TestFenceOverFarAheadLog(t *testing.T) {
	allowNewestReader(t)
	t.Cleanup(func() { clock = time.Now })
	now := time.Now()
	f := newV2(t)
	ahead := uint64(now.Add(2 * WallSkew).Unix())
	f.add(t, f.admin, Draft{Kind: KindPerson, Time: ahead, F: [][]byte{[]byte("p2"), []byte("Bo")}}) // pre-8: any time
	n := f.log.Len()
	_, err := f.log.Add(f.ca, Draft{Kind: KindMinReader, Arg: timeReader})
	if !errors.Is(err, ErrBadEntry) || !strings.Contains(err.Error(), "past this node's clock") || f.log.Len() != n {
		t.Fatalf("the fence over a far-ahead log: %v (len %d, want %d)", err, f.log.Len(), n)
	}
	clock = func() time.Time { return now.Add(2 * WallSkew) }
	f.add(t, f.ca, Draft{Kind: KindMinReader, Arg: timeReader})
	f.add(t, f.admin, Draft{Kind: KindPerson, F: [][]byte{[]byte("p3"), []byte("Cy")}})
	if f.log.Len() != n+2 {
		t.Fatal("writes did not proceed after the fence")
	}
}
