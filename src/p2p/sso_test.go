package p2p

import (
	"bytes"
	"crypto"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"testing"
	"time"

	identityv1 "github.com/inorbithr/ahto/sdk/go/ahto/identity/v1"
	"google.golang.org/protobuf/proto"
)

// ssoFixture is the co-sign network at reader 10: four holders h1 to h4 (k 3), "adm" and
// "adm2" admins that hold no holder key, "req" and "out" ordinary members.
type ssoFixture struct {
	*cosignFixture
}

// newSSOFull is the co-sign network at reader 10 with the two admins.
func newSSOFull(t testing.TB) *ssoFixture {
	t.Helper()
	f := &ssoFixture{newCosign(t)}
	for _, id := range []string{"adm", "adm2"} {
		f.newPerson(t, id, edKey(t))
		f.add(t, f.admin, Draft{Kind: KindGrant, Arg: uint64(RoleAdmin), F: [][]byte{[]byte(id), nil}})
	}
	f.add(t, f.admin, Draft{Kind: KindMinReader, Arg: ssoReader})
	return f
}

func (f *ssoFixture) withHolders(t testing.TB) {
	t.Helper()
	if err := f.setHolders(); err != nil {
		t.Fatal(err)
	}
}

func (f *ssoFixture) try(d Draft) error {
	_, err := f.log.Add(f.admin, d)
	return err
}

func (f *ssoFixture) suspendOf(who string) Draft {
	return Draft{Kind: KindSuspend, F: [][]byte{[]byte(who), f.personAdm[who]}}
}

func (f *ssoFixture) revokeOf(who string) Draft {
	return Draft{Kind: KindRevokePerson, F: [][]byte{[]byte(who), f.personAdm[who]}}
}

// approved opens a log-applied action for op by requester, has the first k holders approve it
// and returns the log time from which an entry may use it (ActWindowD later).
func (f *ssoFixture) approved(t testing.TB, requester string, op [32]byte) uint64 {
	t.Helper()
	exp := uint64(clock().Unix()) + 3600
	msg := RequestMessage("acme", exp, op, nil)
	sig, err := SignDomain(f.keys[requester], domainRequest, msg)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := f.log.Add(f.admin, Draft{Kind: KindAction, Expires: exp, F: [][]byte{f.tagged[requester], op[:], nil, sig}})
	if err != nil {
		t.Fatal(err)
	}
	id := sha256.Sum256(raw)
	for _, who := range f.holders[:f.k] {
		if err := f.approve(t, id, who); err != nil {
			t.Fatalf("%s: %v", who, err)
		}
	}
	open := f.snap().Cosign().Open
	return uint64(open[len(open)-1].Times[f.k-1]) + uint64(ActWindowD/time.Second) //nolint:gosec // a stored entry time
}

func (f *ssoFixture) lift(who, by string) error {
	s, ok := f.snap().Suspension(who)
	if !ok {
		return errors.New("not suspended")
	}
	sig, err := SignDomain(f.keys[by], LiftDomain, LiftPayload("acme", who, s.Admission, s.Entry))
	if err != nil {
		return err
	}
	return f.try(Draft{Kind: KindLift, F: [][]byte{[]byte(who), s.Admission[:], f.tagged[by], sig}})
}

func sub(b byte) []byte { return append([]byte{1}, bytes.Repeat([]byte{b}, 32)...) }

func (f *ssoFixture) link(who, prov string, s []byte, at uint64) error {
	return f.try(Draft{Kind: KindLink, Arg: at, F: [][]byte{[]byte(who), []byte(prov), s}})
}

func rules(r *identityv1.SignInRules) []byte {
	b, err := proto.MarshalOptions{Deterministic: true}.Marshal(r)
	if err != nil {
		panic(err)
	}
	return b
}

func edKey(t testing.TB) crypto.Signer {
	t.Helper()
	_, k, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func now() uint64 { return uint64(time.Now().Unix()) }

// All four kinds need KindMinReader 10 and are never non-critical, and a node that reads
// less is fenced by it.
func TestSsoKindsFenced(t *testing.T) {
	f := newCosign(t) // reader 9
	s := sub(1)
	drafts := map[string]Draft{
		"link":    {Kind: KindLink, Arg: now(), F: [][]byte{[]byte("out"), []byte("google"), s}},
		"rules":   {Kind: KindSsoRules, Arg: rulesVersion, F: [][]byte{rules(&identityv1.SignInRules{})}},
		"suspend": {Kind: KindSuspend, F: [][]byte{[]byte("out"), f.personAdm["out"]}},
		"lift":    {Kind: KindLift, F: [][]byte{[]byte("out"), f.personAdm["out"], f.tagged["h1"], make([]byte, 64)}},
	}
	for name, d := range drafts {
		if _, err := f.log.Add(f.admin, d); err == nil {
			t.Fatalf("%s applied below reader 10", name)
		}
	}
	f.add(t, f.admin, Draft{Kind: KindMinReader, Arg: ssoReader})
	for name, d := range drafts {
		d.Flags = FlagNonCritical
		if _, err := f.log.Add(f.admin, d); err == nil {
			t.Fatalf("%s applied as non-critical", name)
		}
	}
	// A node that reads 9 is fenced once the log needs 10, and stores none of them.
	g := newCosign(t)
	g.log.pretend(ReaderVersion-1, KindApprove)
	g.add(t, g.admin, Draft{Kind: KindMinReader, Arg: ssoReader})
	if !g.log.Snapshot().blocked {
		t.Fatal("a node one reader behind is not fenced")
	}
	if _, err := g.log.Add(g.admin, Draft{Kind: KindLink, Arg: now(), F: [][]byte{[]byte("out"), []byte("google"), s}}); err == nil {
		t.Fatal("a fenced node took a link")
	}
}

// Rules 1 to 3: a live person, one account one live person, a replace only forward.
func TestSsoLink(t *testing.T) {
	f := newSSOFull(t)
	at := now() - 10
	if err := f.link("out", "google", sub(1), at); err != nil {
		t.Fatal(err)
	}
	if l, ok := f.snap().Link("out", "google"); !ok || l.At != at || l.Subject != [33]byte(sub(1)) {
		t.Fatalf("link %v %v", l, ok)
	}
	for name, c := range map[string]struct {
		who, prov string
		sub       []byte
		at        uint64
	}{
		"another person, same account":    {"req", "google", sub(1), at},
		"the same person, another one":    {"out", "google", sub(2), at + 1},
		"an older check":                  {"out", "google", sub(1), at - 1},
		"no such person":                  {"nobody", "google", sub(3), at},
		"a provider with a capital":       {"req", "Google", sub(3), at},
		"a provider of 17 letters":        {"req", "abcdefghijklmnopq", sub(3), at},
		"a hash without its version byte": {"req", "github", append([]byte{0}, sub(3)[1:]...), at},
		"a short hash":                    {"req", "github", sub(3)[:32], at},
		"a check after the entry":         {"req", "github", sub(3), now() + 1000},
	} {
		if err := f.link(c.who, c.prov, c.sub, c.at); err == nil {
			t.Errorf("%s applied", name)
		}
	}
	if err := f.link("out", "google", sub(1), at+5); err != nil {
		t.Fatalf("a re-sign-in moves the time forward: %v", err)
	}
	if err := f.link("req", "github", sub(1), at); err == nil {
		t.Fatal("the same hash under another provider name linked a second person")
	}
	// One person, one link per provider.
	if err := f.link("out", "github", sub(4), at); err != nil {
		t.Fatalf("a second provider: %v", err)
	}
	// A removed person's link does not count: the account links to a new person.
	f.add(t, f.admin, f.revokeOf("out"))
	if _, ok := f.snap().Link("out", "google"); ok {
		t.Fatal("a removed person still has a link")
	}
	if err := f.link("req", "google", sub(1), at); err != nil {
		t.Fatalf("the account of a removed person: %v", err)
	}
	if err := f.link("out", "google", sub(5), at); err == nil {
		t.Fatal("a removed person was linked")
	}
	f.add(t, f.admin, Draft{Kind: KindPerson, F: [][]byte{[]byte("out"), []byte("out")}}) // admitted again, as a new person
	if _, ok := f.snap().Link("out", "google"); ok {
		t.Fatal("a person admitted again kept the old person's link")
	}
	if err := f.link("out", "google", sub(6), at); err != nil {
		t.Fatalf("a new person's link: %v", err)
	}
}

// One subject, one person, even while the first is suspended.
func TestSsoLinkOfSuspendedPersonCounts(t *testing.T) {
	f := newSSOFull(t)
	f.withHolders(t)
	if err := f.link("adm", "google", sub(1), now()-1); err != nil {
		t.Fatal(err)
	}
	if err := f.try(f.suspendOf("adm")); err != nil {
		t.Fatal(err)
	}
	if err := f.link("out", "google", sub(1), now()-1); err == nil {
		t.Fatal("the account of a suspended person linked to a second person")
	}
	if err := f.link("adm", "google", sub(1), now()-1); err == nil {
		t.Fatal("a suspended person re-linked")
	}
}

// Rule 5 and class D for the rules.
func TestSsoRules(t *testing.T) {
	f := newSSOFull(t)
	ok := &identityv1.SignInRules{DefaultGrants: []string{"read"}, OrgRules: []*identityv1.OrgRule{{Org: "acme", Grants: []string{"tasks.write"}}}, AdmitByHand: true}
	set := func(r *identityv1.SignInRules) error {
		return f.try(Draft{Kind: KindSsoRules, Arg: rulesVersion, F: [][]byte{rules(r)}})
	}
	for name, r := range map[string]*identityv1.SignInRules{
		"admin by default":     {DefaultGrants: []string{"network.admin"}},
		"admin by an org rule": {OrgRules: []*identityv1.OrgRule{{Org: "acme", Grants: []string{"read", "network.admin"}}}},
		"an unknown grant":     {DefaultGrants: []string{"root"}},
		"a negative limit":     {RemovalsPerAdminHour: -1},
	} {
		if err := set(r); err == nil {
			t.Errorf("%s: applied", name)
		}
	}
	if err := f.try(Draft{Kind: KindSsoRules, Arg: 2, F: [][]byte{rules(ok)}}); err == nil {
		t.Fatal("schema version 2 applied")
	}
	if err := f.try(Draft{Kind: KindSsoRules, Arg: rulesVersion, F: [][]byte{{0xff, 0xff}}}); err == nil {
		t.Fatal("a message that does not parse applied")
	}
	if err := set(ok); err != nil {
		t.Fatalf("with no holder set the rules are ungated: %v", err)
	}
	if !bytes.Equal(f.snap().SignInRules(), rules(ok)) {
		t.Fatal("the rules in force are not the last entry's")
	}
	// With a holder set the rules are class D: k approvals of these very bytes, once.
	f.withHolders(t)
	next := &identityv1.SignInRules{DefaultGrants: []string{"read"}, AdmitByHand: true, ResignDays: 7}
	if err := set(next); !errors.Is(err, ErrNeedsApproval) {
		t.Fatalf("rules with a holder set and no approval: %v", err)
	}
	at := f.approved(t, "adm", OpDigest(KindSsoRules, rules(next)))
	if err := set(&identityv1.SignInRules{DefaultGrants: []string{"read"}, AdmitByHand: true, ResignDays: 8}); !errors.Is(err, ErrNeedsApproval) {
		t.Fatalf("other rules with an approval for these: %v", err)
	}
	if err := f.try(Draft{Kind: KindSsoRules, Time: at - 1, Arg: rulesVersion, F: [][]byte{rules(next)}}); !errors.Is(err, ErrNeedsApproval) {
		t.Fatalf("inside the act-after window: %v", err)
	}
	if err := f.try(Draft{Kind: KindSsoRules, Time: at, Arg: rulesVersion, F: [][]byte{rules(next)}}); err != nil {
		t.Fatalf("with k approvals: %v", err)
	}
	if err := f.try(Draft{Kind: KindSsoRules, Time: at, Arg: rulesVersion, F: [][]byte{rules(next)}}); !errors.Is(err, ErrNeedsApproval) {
		t.Fatalf("an approval used twice: %v", err)
	}
	// A holder set stands: admission by hand cannot go off over a write grant.
	if err := f.try(Draft{Kind: KindSsoRules, Time: at, Arg: rulesVersion, F: [][]byte{rules(&identityv1.SignInRules{DefaultGrants: []string{"tasks.write"}})}}); err == nil {
		t.Fatal("admit_by_hand off with a write grant under a holder set")
	}
}

// Rule 6: a suspension, its floor, its lift by any live holder and nothing by waiting.
func TestSsoSuspendAndLift(t *testing.T) {
	f := newSSOFull(t)
	if err := f.try(f.suspendOf("adm2")); err == nil {
		t.Fatal("a suspension with no holder set applied")
	}
	f.withHolders(t)
	key := f.tagged["adm2"]
	if _, ok := f.snap().Credential(key); !ok {
		t.Fatal("the admin has no live credential")
	}
	if err := f.try(Draft{Kind: KindSuspend, F: [][]byte{[]byte("adm2"), f.personAdm["out"]}}); err == nil {
		t.Fatal("a suspension naming another admission applied")
	}
	if err := f.try(f.suspendOf("adm2")); err != nil {
		t.Fatal(err)
	}
	if _, ok := f.snap().Credential(key); ok {
		t.Fatal("a suspended person's credential still counts")
	}
	if s, ok := f.snap().Suspension("adm2"); !ok || s.Admission != [32]byte(f.personAdm["adm2"]) {
		t.Fatalf("suspension %v %v", s, ok)
	}
	if err := f.try(f.suspendOf("adm2")); err == nil {
		t.Fatal("a person was suspended twice")
	}
	if err := f.try(Draft{Kind: KindPerson, F: [][]byte{[]byte("adm2"), []byte("adm2")}}); err == nil {
		t.Fatal("a suspended person was admitted again")
	}
	// No removal by waiting: ten days on, still suspended, and nothing the log does ends it.
	clock = func() time.Time { return time.Now().Add(240 * time.Hour) }
	t.Cleanup(func() { clock = time.Now })
	f.add(t, f.admin, Draft{Kind: KindGrant, Arg: uint64(roleRead), F: [][]byte{[]byte("out"), nil}})
	if _, ok := f.snap().Suspension("adm2"); !ok {
		t.Fatal("the suspension ended by waiting")
	}
	if _, ok := f.snap().Credential(key); ok {
		t.Fatal("the credential came back by waiting")
	}
	// Only a holder lifts: not an outsider, not the person, not by a non-holder key.
	if err := f.lift("adm2", "out"); err == nil {
		t.Fatal("a non-holder lifted")
	}
	if err := f.lift("adm2", "adm2"); err == nil {
		t.Fatal("the suspended person lifted their own suspension")
	}
	// A holder that holds no admin role lifts (TestLiftByNonAdminHolder).
	if err := f.lift("adm2", "h1"); err != nil {
		t.Fatalf("a holder who is no admin: %v", err)
	}
	if _, ok := f.snap().Credential(key); !ok {
		t.Fatal("a lifted person's credential does not count")
	}
	if _, ok := f.snap().Suspension("adm2"); ok {
		t.Fatal("a lifted person is still suspended")
	}
	// After a lift one admin cannot suspend the same admission again.
	if err := f.try(f.suspendOf("adm2")); !errors.Is(err, ErrNeedsApproval) {
		t.Fatalf("a second suspension by one admin: %v", err)
	}
	// The holders' quorum path does, with no admin and no limit.
	at := f.approved(t, "h4", OpDigest(KindSuspend, []byte("adm2"), f.personAdm["adm2"]))
	d := f.suspendOf("adm2")
	d.Time = at
	if err := f.try(d); err != nil {
		t.Fatalf("a quorum suspension: %v", err)
	}
	if _, ok := f.snap().Suspension("adm2"); !ok {
		t.Fatal("the quorum suspension left no suspension")
	}
}

func TestLiftRefusedForOtherSuspension(t *testing.T) {
	f := newSSOFull(t)
	f.withHolders(t)
	if err := f.try(f.suspendOf("adm2")); err != nil {
		t.Fatal(err)
	}
	s, _ := f.snap().Suspension("adm2")
	// The signature binds the suspend entry: one made for another entry lifts nothing.
	sig, _ := SignDomain(f.keys["h1"], LiftDomain, LiftPayload("acme", "adm2", s.Admission, [32]byte{1}))
	if err := f.try(Draft{Kind: KindLift, F: [][]byte{[]byte("adm2"), s.Admission[:], f.tagged["h1"], sig}}); err == nil {
		t.Fatal("a lift signed for another suspension applied")
	}
	other, _ := SignDomain(f.keys["h1"], domainApprove, LiftPayload("acme", "adm2", s.Admission, s.Entry))
	if err := f.try(Draft{Kind: KindLift, F: [][]byte{[]byte("adm2"), s.Admission[:], f.tagged["h1"], other}}); err == nil {
		t.Fatal("a lift signed under another domain applied")
	}
	if err := f.lift("adm2", "h1"); err != nil {
		t.Fatal(err)
	}
	if err := f.lift("adm2", "h1"); err == nil {
		t.Fatal("a lift of a person who is not suspended applied")
	}
}

// A suspended holder neither co-signs nor lifts, and counts for nothing.
func TestSuspendedHolderCannotApproveOrLift(t *testing.T) {
	f := newSSOFull(t)
	f.withHolders(t)
	id, err := f.request("adm", "op")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.try(f.suspendOf("h4")); err != nil {
		t.Fatal(err)
	}
	if err := f.approve(t, id, "h4"); err == nil {
		t.Fatal("a suspended holder approved")
	}
	if err := f.try(f.suspendOf("adm2")); err != nil {
		t.Fatal(err)
	}
	if err := f.lift("adm2", "h4"); err == nil {
		t.Fatal("a suspended holder lifted")
	}
	if err := f.lift("h4", "h1"); err != nil {
		t.Fatalf("another holder lifts the holder: %v", err)
	}
	if err := f.approve(t, id, "h4"); err != nil {
		t.Fatalf("a lifted holder approves again: %v", err)
	}
}

// A stored approval of a person who is then suspended no longer counts toward a use.
func TestSuspendedApproverDoesNotCount(t *testing.T) {
	f := newSSOFull(t)
	f.withHolders(t)
	f.add(t, f.admin, Draft{Kind: KindGrant, Arg: uint64(RoleAdmin), F: [][]byte{[]byte("out"), nil}})
	op := OpDigest(KindRevokePerson, []byte("out"), f.personAdm["out"])
	at := f.approved(t, "adm", op)
	// h3 is suspended after the approvals reached k: the suspension voids the action (G3), and
	// a suspended approver counts for nothing either way.
	d := f.suspendOf("h3")
	d.Time = at
	if err := f.try(d); err != nil {
		t.Fatal(err)
	}
	r := f.revokeOf("out")
	r.Time = at
	if err := f.try(r); !errors.Is(err, ErrNeedsApproval) {
		t.Fatalf("a removal with a suspended approver among k: %v", err)
	}
}

func TestSuspendFloors(t *testing.T) {
	f := newSSOFull(t)
	f.withHolders(t) // n 4, k 3
	if err := f.try(f.suspendOf("h1")); err != nil {
		t.Fatal(err)
	}
	// Three live holders are the least: suspending a second leaves two, fewer than k.
	if err := f.try(f.suspendOf("h2")); !errors.Is(err, ErrHolderFloor) {
		t.Fatalf("a suspension under k live holders: %v", err)
	}
	if err := f.try(f.suspendOf("adm")); err != nil {
		t.Fatal(err)
	}
	// The last live admin is protected as ever.
	if err := f.try(f.suspendOf("adm2")); !errors.Is(err, ErrLastAdmin) {
		t.Fatalf("the last admin: %v", err)
	}
}

// The class D split by target, behind the reader fence.
func TestRevokeClassByTarget(t *testing.T) {
	f := newSSOFull(t)
	// No holder set: everything as RFC 0050 has it, ungated.
	if got := f.snap().PersonRemoval("adm"); got != RemovalUngated {
		t.Fatalf("with no holder set an admin is %v", got)
	}
	f.withHolders(t)
	for who, want := range map[string]Removal{"out": RemovalUngated, "req": RemovalUngated, "adm": RemovalSuspend, "adm2": RemovalSuspend, "h1": RemovalSuspend, "nobody": RemovalUngated} {
		if got := f.snap().PersonRemoval(who); got != want {
			t.Errorf("%s: %v, want %v", who, got, want)
		}
	}
	if err := f.try(f.revokeOf("adm2")); !errors.Is(err, ErrNeedsApproval) {
		t.Fatalf("a final revoke of an admin without approvals: %v", err)
	}
	if err := f.try(f.revokeOf("h1")); !errors.Is(err, ErrNeedsApproval) {
		t.Fatalf("a final revoke of a holder without approvals: %v", err)
	}
	// An ordinary member is ungated and at once.
	if err := f.try(f.revokeOf("out")); err != nil {
		t.Fatalf("an ordinary member: %v", err)
	}
	// A holder's credential is class D too: one admin could otherwise leave fewer than k.
	if err := f.try(Draft{Kind: KindRevokeCredential, F: [][]byte{f.tagged["h1"], f.credAdm["h1"]}}); !errors.Is(err, ErrNeedsApproval) {
		t.Fatalf("a holder's credential: %v", err)
	}
	// A device or key of anyone else is ungated.
	if err := f.try(Draft{Kind: KindRevokeCredential, F: [][]byte{f.tagged["req"], f.credAdm["req"]}}); err != nil {
		t.Fatalf("an ordinary credential: %v", err)
	}
	// RevokeRole of network.admin is a role-only ungrant, class D with a holder set.
	var gh [32]byte
	for _, raw := range f.log.raws() {
		e, _ := ParseV2(raw)
		if e.Kind == KindGrant && string(e.F[0]) == "adm2" {
			gh = sha256.Sum256(raw)
		}
	}
	if err := f.try(Draft{Kind: KindUngrant, F: [][]byte{[]byte("adm2"), gh[:]}}); !errors.Is(err, ErrNeedsApproval) {
		t.Fatalf("an ungrant of network.admin: %v", err)
	}
	// Suspended first, then final with k approvals, once.
	if err := f.try(f.suspendOf("adm2")); err != nil {
		t.Fatal(err)
	}
	at := f.approved(t, "adm", OpDigest(KindRevokePerson, []byte("adm2"), f.personAdm["adm2"]))
	d := f.revokeOf("adm2")
	d.Time = at - 1
	if err := f.try(d); !errors.Is(err, ErrNeedsApproval) {
		t.Fatalf("inside the act-after window: %v", err)
	}
	d.Time = at
	if err := f.try(d); err != nil {
		t.Fatalf("a final removal with k approvals: %v", err)
	}
	if _, ok := f.snap().Suspension("adm2"); ok {
		t.Fatal("a removed person is still suspended")
	}
	if len(f.snap().Cosign().Open) != 0 {
		t.Fatal("the approvals were not spent")
	}
}

// The final removal of a suspended admin is refused with k-1 approvals and completes once the
// k-th stands, after the act-after window; the snapshot then says the revoke took effect.
func TestFinalRemovalCompletesAtK(t *testing.T) {
	f := newSSOFull(t)
	f.withHolders(t) // n 4, k 3
	if err := f.try(f.suspendOf("adm2")); err != nil {
		t.Fatal(err)
	}
	op := OpDigest(KindRevokePerson, []byte("adm2"), f.personAdm["adm2"])
	exp := uint64(clock().Unix()) + 3600
	sig, err := SignDomain(f.keys["adm"], domainRequest, RequestMessage("acme", exp, op, nil))
	if err != nil {
		t.Fatal(err)
	}
	raw, err := f.log.Add(f.admin, Draft{Kind: KindAction, Expires: exp, F: [][]byte{f.tagged["adm"], op[:], nil, sig}})
	if err != nil {
		t.Fatal(err)
	}
	id := sha256.Sum256(raw)
	lastTime := func() uint64 {
		open := f.snap().Cosign().Open
		a := open[len(open)-1]
		return uint64(a.Times[len(a.Times)-1]) + uint64(ActWindowD/time.Second) //nolint:gosec // a stored entry time
	}
	for i, who := range f.holders[:f.k] {
		if uint64(i) == f.k-1 {
			d := f.revokeOf("adm2")
			d.Time = lastTime()
			if err := f.try(d); !errors.Is(err, ErrNeedsApproval) {
				t.Fatalf("with %d of %d approvals: %v", i, f.k, err)
			}
		}
		if err := f.approve(t, id, who); err != nil {
			t.Fatalf("%s: %v", who, err)
		}
	}
	d := f.revokeOf("adm2")
	d.Time = lastTime()
	if err := f.try(d); err != nil {
		t.Fatalf("the final removal with %d approvals: %v", f.k, err)
	}
	if !f.snap().RevokeStands("adm2", f.personAdm["adm2"]) {
		t.Fatal("the snapshot does not show the removal")
	}
	if f.snap().RevokeStands("adm2", make([]byte, 32)) {
		t.Fatal("a revoke of another admission stands")
	}
}

// Below reader 10 every revoke is as it was: an admin's revoke needs no approval, and the
// predicate says ungated.
func TestRevokeClassBelowFence(t *testing.T) {
	f := newCosign(t) // reader 9, no fence 10
	f.newPerson(t, "adm", edKey(t))
	f.add(t, f.admin, Draft{Kind: KindGrant, Arg: uint64(RoleAdmin), F: [][]byte{[]byte("adm"), nil}})
	f.newPerson(t, "adm2", edKey(t))
	f.add(t, f.admin, Draft{Kind: KindGrant, Arg: uint64(RoleAdmin), F: [][]byte{[]byte("adm2"), nil}})
	if err := f.setHolders(); err != nil {
		t.Fatal(err)
	}
	if got := f.snap().PersonRemoval("adm"); got != RemovalUngated {
		t.Fatalf("below the fence: %v", got)
	}
	if err := f.try0(Draft{Kind: KindRevokePerson, F: [][]byte{[]byte("adm"), f.personAdm["adm"]}}); err != nil {
		t.Fatalf("below the fence an admin's revoke needs no approval: %v", err)
	}
}

func (f *cosignFixture) snap() *Snapshot { return f.log.Snapshot() }

func (f *cosignFixture) try0(d Draft) error {
	_, err := f.log.Add(f.admin, d)
	return err
}

// The limits are in apply: per signer and per network over an hour of log time, the same on
// every node, and a refused entry leaves the state as it was.
func TestRemovalRateLimits(t *testing.T) {
	f := newSSOFull(t)
	var out []string
	for i := range 12 {
		id := fmt.Sprintf("m%d", i)
		f.newPerson(t, id, edKey(t))
		out = append(out, id)
	}
	start := now()
	byAdm := func(i int, who string, signer string) error {
		d := f.revokeOf(who)
		d.Time = start + uint64(i)
		d.F = append(d.F, f.tagged[signer])
		return f.try(d)
	}
	for i := range 5 {
		if err := byAdm(i, out[i], "adm"); err != nil {
			t.Fatalf("removal %d: %v", i, err)
		}
	}
	before := f.log.st.encode()
	if err := byAdm(5, out[5], "adm"); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("the sixth removal of one signer in an hour: %v", err)
	}
	if !bytes.Equal(before, f.log.st.encode()) {
		t.Fatal("a refused removal changed the state")
	}
	for i := 5; i < 10; i++ {
		if err := byAdm(i, out[i], "adm2"); err != nil {
			t.Fatalf("removal %d by the second signer: %v", i, err)
		}
	}
	if err := byAdm(10, out[10], "req"); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("the eleventh removal of the network by a third signer: %v", err)
	}
	// An hour of log time later the window is empty.
	clock = func() time.Time { return time.Unix(int64(start)+4000, 0) } //nolint:gosec // a test time
	t.Cleanup(func() { clock = time.Now })
	if err := f.try(Draft{Kind: KindRevokePerson, Time: start + 3620, F: [][]byte{[]byte(out[10]), f.personAdm[out[10]], f.tagged["adm"]}}); err != nil {
		t.Fatalf("an hour later: %v", err)
	}
	// The same entries replay alike: a log rebuilt from its bytes holds the same state.
	g := NewLogV2("acme", nil)
	if err := g.Restore(f.log.Encode()); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(g.st.encode(), f.log.st.encode()) {
		t.Fatal("a replay holds another state")
	}
}

// The rules' own limits replace the defaults.
func TestRemovalLimitsFromRules(t *testing.T) {
	f := newSSOFull(t)
	f.add(t, f.admin, Draft{Kind: KindSsoRules, Arg: rulesVersion, F: [][]byte{rules(&identityv1.SignInRules{RemovalsPerAdminHour: 1})}})
	for i := range 2 {
		f.newPerson(t, fmt.Sprintf("m%d", i), edKey(t))
	}
	if err := f.try(f.revokeOf("m0")); err != nil {
		t.Fatal(err)
	}
	if err := f.try(f.revokeOf("m1")); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("a limit of one: %v", err)
	}
}

// The state of links, suspensions, rules and the hour's counters survives a checkpoint, and
// a node started from it decides as one that replayed.
func TestSsoCheckpointRoundTrip(t *testing.T) {
	f := newSSOFull(t)
	f.add(t, f.admin, Draft{Kind: KindSsoRules, Arg: rulesVersion, F: [][]byte{rules(&identityv1.SignInRules{RemovalsPerNetworkHour: 7, AdmitByHand: true})}})
	f.withHolders(t)
	if err := f.link("out", "google", sub(1), now()-1); err != nil {
		t.Fatal(err)
	}
	if err := f.link("adm", "github", sub(2), now()-1); err != nil {
		t.Fatal(err)
	}
	if err := f.try(f.suspendOf("adm2")); err != nil {
		t.Fatal(err)
	}
	f.add(t, f.admin, f.revokeOf("req"))
	g := decodeAgain(t, f.log)
	if l, ok := g.Snapshot().Link("out", "google"); !ok || l.Subject != [33]byte(sub(1)) {
		t.Fatalf("link after decode %v %v", l, ok)
	}
	if _, ok := g.Snapshot().Suspension("adm2"); !ok {
		t.Fatal("suspension after decode")
	}
	if !bytes.Equal(g.Snapshot().SignInRules(), f.snap().SignInRules()) || g.st.limNet != 7 {
		t.Fatal("rules after decode")
	}
	if g.st.liveHolders("") != 4 || len(g.st.holderWho) != 4 {
		t.Fatalf("holder persons after decode: %v", g.st.holderWho)
	}
	// The decoded node refuses what the first does: one account, and a repeated suspension.
	if err := g.st.link(EntryV2{Time: now(), Arg: now() - 1, F: [maxFields][]byte{[]byte("adm"), []byte("google"), sub(1)}}); err == nil {
		t.Fatal("the decoded node took a second person for one account")
	}
	// A cut checkpoint is refused.
	if _, err := decodeState(f.log.st.encode()[:len(f.log.st.encode())-1], "acme", nil); err == nil {
		t.Fatal("a cut checkpoint decoded")
	}
}

// A refused KindLink, KindSuspend or KindLift never changes the state, so every replica
// encodes the same bytes whether it saw the refused entry or not.
func TestSsoRefusedChangesNothing(t *testing.T) {
	f := newSSOFull(t)
	f.withHolders(t)
	before := f.log.st.encode()
	for _, d := range []Draft{
		{Kind: KindLink, Arg: now() + 99, F: [][]byte{[]byte("out"), []byte("google"), sub(1)}},
		f.suspendOf("nobody"),
		{Kind: KindLift, F: [][]byte{[]byte("out"), f.personAdm["out"], f.tagged["h1"], make([]byte, 64)}},
		{Kind: KindSsoRules, Arg: rulesVersion, F: [][]byte{rules(&identityv1.SignInRules{DefaultGrants: []string{"network.admin"}})}},
		f.revokeOf("h1"),
	} {
		if err := f.try(d); err == nil {
			t.Fatalf("kind %d applied", d.Kind)
		}
	}
	if !bytes.Equal(before, f.log.st.encode()) {
		t.Fatal("a refused entry changed the state")
	}
}

// A lift never brings a removed person back (RFC 0059, SsoLink.tla LiftNeverRevives): once the
// k approvals remove a suspended person, the holder's signature over the suspension ends no
// suspension, the person's keys stay dead, and an admission of the same name again is a new person
// that the old signature does not reach either.
func TestLiftNeverRevivesRemovedPerson(t *testing.T) {
	f := newSSOFull(t)
	f.withHolders(t)
	if err := f.try(f.suspendOf("adm2")); err != nil {
		t.Fatal(err)
	}
	s, _ := f.snap().Suspension("adm2")
	sig, err := SignDomain(f.keys["h1"], LiftDomain, LiftPayload("acme", "adm2", s.Admission, s.Entry))
	if err != nil {
		t.Fatal(err)
	}
	liftWithOld := Draft{Kind: KindLift, F: [][]byte{[]byte("adm2"), s.Admission[:], f.tagged["h1"], sig}}

	at := f.approved(t, "h4", OpDigest(KindRevokePerson, []byte("adm2"), f.personAdm["adm2"]))
	d := f.revokeOf("adm2")
	d.Time = at
	if err := f.try(d); err != nil {
		t.Fatalf("the final removal: %v", err)
	}
	if err := f.try(liftWithOld); err == nil {
		t.Fatal("a lift brought a removed person back")
	}
	if _, ok := f.snap().Credential(f.tagged["adm2"]); ok {
		t.Fatal("a removed person's credential counts")
	}
	if _, ok := f.snap().Suspension("adm2"); ok {
		t.Fatal("a removed person is still listed as suspended")
	}
	// The same name admitted again is a new person; the old lift does not reach it.
	f.add(t, f.admin, Draft{Kind: KindPerson, F: [][]byte{[]byte("adm2"), []byte("adm2")}})
	if err := f.try(liftWithOld); err == nil {
		t.Fatal("the old lift reached the person admitted again")
	}
}
