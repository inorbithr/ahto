package p2p

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"slices"
	"time"

	identityv1 "github.com/inorbithr/ahto/sdk/go/ahto/identity/v1"
	"github.com/inorbithr/ahto/src/internal/grants"
	"google.golang.org/protobuf/proto"
)

// Provider links, sign-in rules, suspension and its lift (atlas/rfc/0059, section 5, PR 2):
// KindLink binds a provider account to a person, KindSsoRules is the network's sign-in rules,
// KindSuspend ends a person's access at once without removing them, and KindLift gives it
// back. Every one needs KindMinReader ssoReader and is never non-critical, so a node that
// does not know them is fenced by the log and authorizes nothing. The same fence splits
// class D (RFC 0050): below it every revoke is as it was.
//
//   - A subject hash is linked to at most one person that still exists (live or suspended).
//   - A suspension is only for a network with a holder set. It never ends by waiting: a
//     KindLift by another live holder, or a final KindRevokePerson that k approvals back.
//   - A revoke of a person who holds network.admin or a holder key, of a holder's credential,
//     and an ungrant that takes network.admin away are class D while a holder set stands:
//     they apply only with an open action that k holders approved (OpDigest names the
//     operation, ActWindowD has passed), and the action is used up. Any other revoke is
//     ungated and counted per signer and per network over a sliding hour of log time.
const (
	ssoReader = 10
	SsoReader = ssoReader

	// rulesVersion is the schema version a KindSsoRules entry carries in its arg.
	rulesVersion = 1
	// maxRules is the longest rules message, and the most a field may hold.
	maxRules = 4096
	// subjectLen is the subject hash: a key version byte, then the 32-byte HMAC.
	subjectLen = 33
	// maxProvider is the longest provider name.
	maxProvider = 16

	// domainLift is the SignDomain domain of a lift: the holder's own signature in a KindLift.
	domainLift = "ahto-lift-v1"
	tagLift    = "ahto-lift"
	tagOp      = "ahto-op-v1"

	// defaultPerSigner and defaultPerNetwork are the removals one signer, and all signers
	// together, may make in an hour of log time when the rules do not say (0 in them).
	defaultPerSigner  = 5
	defaultPerNetwork = 10
	rateWindow        = 3600 // seconds of log time
)

var (
	// ErrHolderFloor is the refusal of a suspension or removal that would leave fewer than k
	// live, non-suspended holders.
	ErrHolderFloor = errors.New("p2p: the network keeps at least k live holders")
	// ErrRateLimited is the refusal of an ungated removal or suspension over the hour's limit
	// of the signer or of the network. It is judged on log time, so every node refuses alike.
	ErrRateLimited = errors.New("p2p: too many removals this hour")
	// ErrNeedsApproval is the refusal of a class D operation with no action that k holders
	// approved.
	ErrNeedsApproval = errors.New("p2p: this needs k holder approvals")
)

// Removal says how a removal of a person goes in a network: what the log accepts for it.
type Removal byte

const (
	// RemovalUngated is a person who holds neither network.admin nor a holder key, or any
	// person while no holder set stands: one admin, the final entry at once.
	RemovalUngated Removal = iota
	// RemovalSuspend is an admin or a holder while a holder set stands: an ungated KindSuspend
	// first, and a final KindRevokePerson only with k approvals.
	RemovalSuspend
)

// removalOf is the one predicate of class D by target (RFC 0059, D6). Below ssoReader every
// revoke is as RFC 0050 had it, so it answers ungated: the log applies the old rules.
func removalOf(minReader uint64, holders []byte, holderWho []string, p principal) Removal {
	if minReader < ssoReader || len(holders) == 0 {
		return RemovalUngated
	}
	if p.roles&RoleAdmin != 0 || slices.Contains(holderWho, p.who) {
		return RemovalSuspend
	}
	return RemovalUngated
}

// PersonRemoval is how a removal of the person goes in this snapshot (RemovalUngated for a
// person it does not know). The identity service and apply read the same predicate.
func (s *Snapshot) PersonRemoval(person string) Removal {
	if s == nil {
		return RemovalUngated
	}
	p, ok := s.person([]byte(person))
	if !ok {
		return RemovalUngated
	}
	var holders []byte
	if s.cos != nil {
		holders = s.cos.Holders
	}
	return removalOf(s.rot.MinReader, holders, s.holderWho, p)
}

// RevokeStands says whether a KindRevokePerson that names the admission adm took effect in
// this snapshot: the person is gone, or the admission is the one the snapshot holds and it is
// no longer live. A revoke of an admission that was since replaced ends nothing (apply), so
// the person's new sessions and streams stay.
func (s *Snapshot) RevokeStands(person string, adm []byte) bool {
	if s == nil {
		return true
	}
	p, ok := s.person([]byte(person))
	if !ok {
		return true
	}
	return bytes.Equal(p.adm[:], adm) && !p.live
}

// linkRow is a person's link to one provider: the subject hash, the unix seconds of the
// provider check, and the gen of the principal it belongs to (a person admitted again after
// a removal is a new principal, with no link).
type linkRow struct {
	sub [subjectLen]byte
	at  uint64
	gen uint32
}

// subOwner is the person a subject hash is linked to.
type subOwner struct {
	who string
	gen uint32
}

const (
	suspended byte = iota + 1
	lifted
	removed
)

// suspRow is the suspension of one admission: the hash of the admission and of the suspend
// entry, its log time and where it stands. A lifted row stays, so a second suspension by one
// admin is refused for as long as the admission stands.
type suspRow struct {
	adm   [32]byte
	entry [32]byte
	at    uint64
	state byte
}

// Link is what a snapshot says about a person's link to a provider.
type Link struct {
	Subject [subjectLen]byte // the subject hash
	At      uint64           // unix seconds of the provider check that made it
}

// Link is the link the person holds to provider; false when it has none.
func (s *Snapshot) Link(person, provider string) (Link, bool) {
	if s == nil {
		return Link{}, false
	}
	p, ok := s.person([]byte(person))
	if !ok {
		return Link{}, false
	}
	r, ok := s.links.get(linkKey(person, provider))
	if !ok || r.gen != p.gen || !standing(s.susp, p) {
		return Link{}, false
	}
	return Link{Subject: r.sub, At: r.at}, true
}

// SubjectState is what a snapshot says of a subject hash.
type SubjectState byte

const (
	// SubjectFree is a hash no person was ever linked to.
	SubjectFree SubjectState = iota
	// SubjectLive is a hash linked to a live person.
	SubjectLive
	// SubjectSuspended is a hash linked to a person who is suspended.
	SubjectSuspended
	// SubjectRemoved is a hash whose person was removed: the account is not admitted again
	// without an admin, as a new person.
	SubjectRemoved
)

// Subject says whom the subject hash is linked to and how that person stands.
func (s *Snapshot) Subject(sub []byte) (person string, st SubjectState) {
	if s == nil {
		return "", SubjectFree
	}
	o, ok := getString(s.subs, sub)
	if !ok {
		return "", SubjectFree
	}
	p, ok := s.person([]byte(o.who))
	switch {
	case !ok || p.gen != o.gen:
		return o.who, SubjectRemoved
	case p.live:
		return o.who, SubjectLive
	case standing(s.susp, p):
		return o.who, SubjectSuspended
	}
	return o.who, SubjectRemoved
}

// HasLinks reports whether any provider link was ever made. The authority refuses a sign-in
// while its subject key is missing and this is true, so a lost key never makes a second person
// of one account.
func (s *Snapshot) HasLinks() bool { return s != nil && s.subs.len() > 0 }

// Suspension is the standing suspension of a person.
type Suspension struct {
	Admission [32]byte // the admission suspended
	Entry     [32]byte // the hash of the KindSuspend entry; a lift signs it
	At        uint64   // its log time, unix seconds
}

// Suspension is the person's suspension, false when they are not suspended now.
func (s *Snapshot) Suspension(person string) (Suspension, bool) {
	if s == nil {
		return Suspension{}, false
	}
	r, ok := s.susp.get(person)
	if !ok || r.state != suspended {
		return Suspension{}, false
	}
	if p, ok := s.person([]byte(person)); !ok || p.adm != r.adm {
		return Suspension{}, false
	}
	return Suspension{Admission: r.adm, Entry: r.entry, At: r.at}, true
}

// SignInRules is the KindSsoRules message in force, nil when the log has none. The caller
// must not change it.
func (s *Snapshot) SignInRules() []byte {
	if s == nil {
		return nil
	}
	return s.rules
}

func linkKey(person, provider string) string { return person + "\x00" + provider }

func validProvider(b []byte) bool {
	if len(b) == 0 || len(b) > maxProvider {
		return false
	}
	for _, c := range b {
		if c < 'a' || c > 'z' {
			return false
		}
	}
	return true
}

// OpDigest is the digest of a class D operation of the log, as the holders' action names it
// (Action.Op): the kind of the entry it authorizes and that entry's own fields. The request
// that asks for approvals and the entry that uses them build it from the same fields.
func OpDigest(kind byte, fields ...[]byte) [32]byte {
	h := sha256.New()
	h.Write([]byte(tagOp))
	h.Write([]byte{kind})
	var n [2]byte
	for _, f := range fields {
		binary.BigEndian.PutUint16(n[:], uint16(len(f))) //nolint:gosec // a field is at most maxField bytes
		h.Write(n[:])
		h.Write(f)
	}
	return [32]byte(h.Sum(nil))
}

// LiftPayload is what a holder signs under domainLift to lift a suspension: the network, the
// person, the admission and the suspend entry, so a signature lifts that suspension only.
func LiftPayload(network string, person string, adm, suspend [32]byte) []byte {
	b := make([]byte, 0, len(tagLift)+2+len(network)+len(person)+64)
	b = append(b, tagLift...)
	b = append(append(b, byte(len(network))), network...)
	b = binary.BigEndian.AppendUint16(b, uint16(len(person))) //nolint:gosec // a field is at most maxField bytes
	b = append(b, person...)
	return append(append(b, adm[:]...), suspend[:]...)
}

// LiftDomain is the signing domain of LiftPayload, for a signer outside this package.
const LiftDomain = domainLift

// ssoKind reports whether k is one of the four kinds of this file.
func ssoKind(k byte) bool { return k >= KindLink && k <= KindLift }

// rateState counts the ungated removals and suspensions of the last hour of log time: the
// network's, and per signer.
type rateState struct {
	net []uint64
	per map[string][]uint64
}

func inWindow(ts []uint64, t uint64) int {
	n := 0
	for _, v := range ts {
		if v+rateWindow > t {
			n++
		}
	}
	return n
}

func prune(ts []uint64, t uint64, add bool) []uint64 {
	out := make([]uint64, 0, len(ts)+1)
	for _, v := range ts {
		if v+rateWindow > t {
			out = append(out, v)
		}
	}
	if add {
		out = append(out, t)
	}
	return out
}

// limits are the removals one signer and the network may make in an hour, from the rules.
func (s *state) limits() (per, net int) {
	per, net = s.limAdmin, s.limNet
	if per <= 0 {
		per = defaultPerSigner
	}
	if net <= 0 {
		net = defaultPerNetwork
	}
	return per, net
}

// signerOf is who counts against the limits for e: the person of the credential that asked,
// or else the delegate key that signed.
func (s *state) signerOf(e EntryV2) string {
	if a := e.Actor(); len(a) > 0 {
		if who, ok := s.credPerson(a, e.Time); ok {
			return who
		}
	}
	return string(e.Signer)
}

// rateCheck refuses (ErrRateLimited) an ungated removal over a limit. Nothing changes: a
// refused entry leaves the counters as they were, so every replica encodes alike.
func (s *state) rateCheck(e EntryV2) error {
	per, net := s.limits()
	if inWindow(s.rate.net, e.Time) >= net || inWindow(s.rate.per[s.signerOf(e)], e.Time) >= per {
		return ErrRateLimited
	}
	return nil
}

// rateCount records an ungated removal that applied.
func (s *state) rateCount(e EntryV2) {
	who := s.signerOf(e)
	s.rate.net = prune(s.rate.net, e.Time, true)
	if s.rate.per == nil {
		s.rate.per = map[string][]uint64{}
	}
	s.rate.per[who] = prune(s.rate.per[who], e.Time, true)
	// A signer with nothing left in the window is dropped, so the map stays as small as the limits.
	for k, ts := range s.rate.per {
		if k != who && inWindow(ts, e.Time) == 0 {
			delete(s.rate.per, k)
		}
	}
}

// approved is the action that k holders approved for op, which an entry at time t may use:
// open, run by the log itself (no executor), complete at least ActWindowD ago, and with k of
// its approvers still live. ok is false when there is none. use then spends it.
func (s *state) approved(op [32]byte, t uint64) (id [32]byte, ok bool) {
	for _, a := range s.actions {
		if a.Op != op || len(a.Executor) != 0 || a.Expires <= int64(t) { //nolint:gosec // unix seconds checked at apply
			continue
		}
		done := a.done(s.holderK)
		if done == 0 || t < uint64(done)+uint64(ActWindowD/time.Second) { //nolint:gosec // done is a stored entry time
			continue
		}
		live := 0
		for _, who := range a.Persons {
			if p, ok := s.person([]byte(who)); ok && p.live {
				live++
			}
		}
		if live >= s.holderK {
			return a.ID, true
		}
	}
	return id, false
}

// use drops the action id: an approval is spent once. A fresh slice, since snapshots share the old.
func (s *state) use(id [32]byte) {
	s.actions = slices.DeleteFunc(slices.Clone(s.actions), func(a *Action) bool { return a.ID == id })
}

// holderSet is the persons that hold a holder key and are live now, as a count and whether
// who is one of them.
func (s *state) liveHolders(skip string) int {
	n := 0
	for _, who := range s.holderWho {
		if who == skip {
			continue
		}
		if p, ok := s.person([]byte(who)); ok && p.live {
			n++
		}
	}
	return n
}

// applySSO applies one of the four kinds. e.Kind is a kind of this file, the reader fence
// and the field count are checked.
func (s *state) applySSO(e EntryV2, h [32]byte) error {
	switch e.Kind {
	case KindLink:
		return s.link(e)
	case KindSsoRules:
		return s.setRules(e)
	case KindSuspend:
		return s.suspend(e, h)
	}
	return s.lift(e)
}

// link applies KindLink (rules 1 to 3 of RFC 0059 section 5).
func (s *state) link(e EntryV2) error {
	who, prov, sub := e.F[0], e.F[1], e.F[2]
	p, ok := s.person(who)
	switch {
	case !ok || !p.live:
		return errors.New("a link needs a live person")
	case !validProvider(prov) || len(sub) != subjectLen || sub[0] == 0:
		return errors.New("a link names a provider of 1 to 16 letters a-z and a 33-byte subject hash with a version")
	case e.Arg > e.Time:
		return errors.New("the provider check is after the entry")
	}
	if o, ok := getString(s.subs, sub); ok && o.who != p.who {
		// One account, one person: another person that still exists holds it.
		if q, ok := s.person([]byte(o.who)); ok && q.gen == o.gen && standing(s.susp, q) {
			return errors.New("the account is linked to another person already")
		}
	}
	key := linkKey(string(who), string(prov))
	if r, ok := s.links.get(key); ok && r.gen == p.gen {
		if !bytes.Equal(r.sub[:], sub) {
			return errors.New("the person is linked to another account of this provider")
		}
		if e.Arg < r.at {
			return errors.New("the provider check is older than the one the link has")
		}
	}
	s.links.set(key, linkRow{sub: [subjectLen]byte(sub), at: e.Arg, gen: p.gen})
	s.subs.set(string(sub), subOwner{who: p.who, gen: p.gen})
	return nil
}

// standing reports whether p is live, or suspended under its admission and so still the person
// a link belongs to; a removed one is not.
func standing(susp layered[string, suspRow], p principal) bool {
	if p.live {
		return true
	}
	r, ok := susp.get(p.who)
	return ok && r.state == suspended && r.adm == p.adm
}

// setRules applies KindSsoRules: the message is valid, names no gated grant, and, while a
// holder set stands, k holders approved this very message.
func (s *state) setRules(e EntryV2) error {
	if e.Arg != rulesVersion || len(e.F[0]) > maxRules {
		return fmt.Errorf("the rules are schema version %d and at most %d bytes", rulesVersion, maxRules)
	}
	var r identityv1.SignInRules
	if err := proto.Unmarshal(e.F[0], &r); err != nil {
		return fmt.Errorf("the rules do not parse: %w", err)
	}
	if err := checkRules(&r, len(s.holders) > 0); err != nil {
		return err
	}
	var id [32]byte
	if len(s.holders) > 0 {
		var ok bool
		if id, ok = s.approved(OpDigest(KindSsoRules, e.F[0]), e.Time); !ok {
			return ErrNeedsApproval
		}
		s.use(id)
	}
	s.rules = bytes.Clone(e.F[0])
	s.limAdmin, s.limNet = int(r.GetRemovalsPerAdminHour()), int(r.GetRemovalsPerNetworkHour())
	return nil
}

// SignInRulesApproved is whether the log would take rules at time at as far as co-signing goes:
// true when no holder set stands, or when k holders approved exactly this message. The service
// asks it before it writes the reader fence, so a refused change writes nothing.
func (l *LogV2) SignInRulesApproved(rules []byte, at time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.st.holders) == 0 {
		return true
	}
	_, ok := l.st.approved(OpDigest(KindSsoRules, rules), max(uint64(max(at.Unix(), 0)), l.st.time))
	return ok
}

// CheckSignInRules is checkRules for the service that writes the rules: it refuses before an
// entry is built what apply would refuse. holders is whether a holder set stands.
func CheckSignInRules(r *identityv1.SignInRules, holders bool) error { return checkRules(r, holders) }

// checkRules is every rule of the message that needs no state (RFC 0059 section 5, rule 5).
// Grants are named, and none may be one that needs co-signing; with a holder set in force
// the admission by hand may be switched off only when every grant is read only.
func checkRules(r *identityv1.SignInRules, holders bool) error {
	if r.GetRemovalsPerAdminHour() < 0 || r.GetRemovalsPerNetworkHour() < 0 || r.GetResignDays() < 0 {
		return errors.New("a limit or a day count is below zero")
	}
	if d := r.GetCheckEvery(); d != nil && d.AsDuration() != 0 && d.AsDuration() < 5*time.Minute {
		return errors.New("check_every is 0 or at least 5 minutes")
	}
	names := slices.Clone(r.GetDefaultGrants())
	for _, o := range r.GetOrgRules() {
		names = append(names, o.GetGrants()...)
	}
	for _, n := range names {
		row, ok := grants.ByName(n)
		switch {
		case !ok:
			return fmt.Errorf("no grant %q", n)
		case row.Bit&grants.Admin != 0:
			return fmt.Errorf("the rules may not grant %s: a role that needs co-signing is granted by an admin by hand", n)
		case holders && !r.GetAdmitByHand() && row.Write:
			return fmt.Errorf("admit_by_hand may not be off while a holder set stands and a rule grants %s", n)
		}
	}
	return nil
}

// suspend applies KindSuspend (rule 6).
func (s *state) suspend(e EntryV2, h [32]byte) error {
	who, adm := e.F[0], e.F[1]
	if len(s.holders) == 0 {
		return errors.New("a suspension needs a holder set: with none, no one could approve the removal")
	}
	p, ok := s.person(who)
	if !ok || !p.live || len(adm) != len(h) || !bytes.Equal(p.adm[:], adm) {
		return errors.New("the person is not live under that admission")
	}
	if s.lastAdmin(string(who), "", e.Time) {
		return ErrLastAdmin
	}
	if slices.Contains(s.holderWho, p.who) && s.liveHolders(p.who) < s.holderK {
		return ErrHolderFloor
	}
	// The holders' quorum path: k approvals of this suspension, no admin, no limit.
	id, quorum := s.approved(OpDigest(KindSuspend, who, adm), e.Time)
	if !quorum {
		if r, ok := s.susp.get(p.who); ok && r.adm == p.adm && r.state == lifted {
			return ErrNeedsApproval // a lifted suspension is not repeated by one admin
		}
		if err := s.rateCheck(e); err != nil {
			return err
		}
		s.rateCount(e)
	} else {
		s.use(id)
	}
	p.live = false
	s.put(p)
	s.susp.set(p.who, suspRow{adm: p.adm, entry: h, at: e.Time, state: suspended})
	s.voidActions(e.Time, func(a *Action) bool { return slices.Contains(a.Persons, p.who) })
	return nil
}

// lift applies KindLift: a live holder, not the person, signed it for this suspension.
func (s *state) lift(e EntryV2) error {
	who, adm, key, sig := e.F[0], e.F[1], e.F[2], e.F[3]
	p, ok := s.person(who)
	var r suspRow
	if ok {
		r, ok = s.susp.get(p.who)
	}
	if !ok || r.state != suspended || !bytes.Equal(r.adm[:], adm) || p.adm != r.adm {
		return errors.New("the person is not suspended under that admission")
	}
	if len(s.holders) == 0 || !validKey(key) {
		return errors.New("a lift is signed by a holder's credential key")
	}
	hash := sha256.Sum256(key)
	by, live := s.credPerson(key, e.Time)
	switch {
	case keyIndex(s.holders, string(hash[:])) < 0:
		return errors.New("the key is not a holder in force")
	case !live:
		return errors.New("the holder is not live: a suspended holder lifts nothing")
	case by == p.who:
		return errors.New("a person may not lift their own suspension")
	case !VerifyDomain(key, domainLift, LiftPayload(s.network, p.who, r.adm, r.entry), sig):
		return errors.New("the signature is not the holder's over this suspension")
	}
	p.live = true
	s.put(p)
	r.state = lifted
	s.susp.set(p.who, r)
	return nil
}

// classDRevoke is the check of a person's final removal: with a holder set, an admin or
// holder needs an approved action. It returns the action to spend, if any.
func (s *state) classDRevoke(e EntryV2, p principal) (id [32]byte, gated bool, err error) {
	if removalOf(s.minReader, s.holders, s.holderWho, p) != RemovalSuspend {
		return id, false, nil
	}
	id, ok := s.approved(OpDigest(KindRevokePerson, e.F[0], e.F[1]), e.Time)
	if !ok {
		return id, true, ErrNeedsApproval
	}
	return id, true, nil
}
