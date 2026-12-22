package p2p

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"math"
	"slices"
	"time"
)

// Co-signed approvals on the membership log (atlas/rfc/0050, phase 2 step 2). A holder set
// of 3 to 32 credential keys and a threshold k beside the guardians (KindHolders); an action
// request, one for an operation by its digest (KindAction); and each holder's own signature
// of that request's payload, one entry each (KindApprove). Every rule is checked when the
// entry applies, so a replica that replays the log decides alike. Nothing in the log or
// the gateway is blocked by them yet: no rpc asks for an approval (the gate is a later step),
// and the kinds need KindMinReader cosignReader. The one service that writes a fence is SetSignInRules (RFC 0059 step 4), at ssoReader (10), which includes this one.
//
//   - the holder set is the SHA-256 hashes of the holders' tagged credential keys (a tagged
//     ML-DSA-65 key does not fit 32 to a field), each one a live credential of its own person,
//     one key per person, n/2 < k <= n-1 (the guardians' majority rule, majority), written by
//     the CA alone; a new set voids every open action;
//   - an action expires after its time and within MaxActionAge; its requester is a live
//     credential, which gives the person; at most maxActions are open in all and
//     maxActionsPerPerson per requester, so one admin cannot fill the table;
//   - an approval names an open action, a key whose hash is in the holder set and that is a
//     live credential at the entry's time, of a person who is not the requester's and has not
//     approved it, and a signature that VerifyDomain accepts under domainApprove over the
//     action's own payload. A refused entry is not stored, so garbage cannot poison the count.
//     The entry itself is signed by an admin who carries the holder's signature, as a guardian's
//     KindQuorumSign is; the holder's own key is the one that signs the payload.
//
// The payload a holder signs is
//
//	[8] "ahto-act" | u8 version | [32] id | u64 expires (unix s) | u8 len, network |
//	[32] holder-set digest | [32] operation digest | [32] requester key hash |
//	u8 len, executor
//
// The id is the hash of the entry that opened the action, so a signature counts for that
// action only; the digest of the set in force binds it to that set; the operation digest is
// what the holder's signer rebuilt from the operation it showed; the requester and the
// executor are the ones the request names.
//
// The request is an entry authored by the person who asks (RFC 0050 "The binding"): it
// carries that person's own signature, under domainRequest, of
//
//	u8 len, network | u64 expires (unix s) | [32] operation digest | u8 len, executor
//
// (RequestMessage), checked against the key the entry names, as an approval's is. The entry
// is still written by an admin node, as an approval is; the signature is what makes the
// request the requester's. It cannot name the action's id, which is the hash of the entry
// that carries it; the network, the expiry, the operation and the executor are what it
// binds. A signed request opens at most one action, ever, until its signed
// expiry: the used set below outlives the action it opened.
const (
	tagAction = "ahto-act"
	// actionVersion is 3: version 1 had no requester hash or executor in the payload and its
	// request carried no signature; version 2's request signature did not cover the
	// executor. No production log holds an action (maxReader stays
	// below cosignReader), and the payload is rebuilt from fields, never read from a log, so
	// there is nothing to read compatibly: a version 1 request is a two-field KindAction,
	// which the entry parser refuses, and a signature over a version 1 payload does not
	// verify.
	actionVersion = 3
	// domainApprove is the SignDomain domain of an approval, so a sign-in, a guardian or any
	// other signature of a credential key counts as none.
	domainApprove = "ahto-approve-v1"
	// domainRequest is the SignDomain domain of a request: the requester's own signature in
	// a KindAction entry. No other domain is a prefix of it or has it as one (see
	// TestSignDomainsArePrefixFree).
	domainRequest = "ahto-request-v1"

	// MaxActionAge is how long an action stays open at most: a day, so a forgotten request
	// is not approved days later.
	MaxActionAge = 24 * time.Hour
	// MaxHolders caps the holder set, so its hashes fit one field and an approval's holders
	// a bitmap of 32.
	MaxHolders = 32
	// minHolders is the smallest set: with k <= n-1 and k >= 2.
	minHolders = 3

	maxActions          = 16 // open actions in all
	maxActionsPerPerson = 4  // open actions one requester may have
	// A signed request is used once until its signed expiry, even after its action was
	// cancelled, voided or dropped by a new holder set. The used set is bounded: entries
	// drop at their expiry and one person holds at most maxUsedPerPerson; a full share
	// refuses a new request rather than evicting one (an evicted request could be
	// replayed). There is no global cap: the persons are bounded by the membership, and a
	// global one would let a few requesters lock everyone out for up to MaxActionAge.
	maxUsedPerPerson = 4 * maxActionsPerPerson
)

// usedRequest is a signed request that has opened an action: the person and the SHA-256 of
// the message they signed (network, expiry, operation, executor), kept until that expiry.
type usedRequest struct {
	Who     string
	Digest  [32]byte
	Expires int64
}

// The act-after window D (atlas/rfc/0014 "Ordering and checking the log against lying
// writers", G3). After an action's approvals reach k, a cancel, a new holder set or a revoke
// of a counted approver's credential that lands within D of that moment voids the action:
// it leaves the open list, so nothing counts and no later entry can use it. Class D (remove,
// revoke) waits ActWindowD, class W (policy, grants, invites, guard keys) ActWindowW; the
// floor is ActWindowFloor, a lease round plus a heads round plus slack. The class comes
// from the method table, which step 3 adds with the gate and the used entry; an action here
// carries only an opaque operation digest, so apply uses the longest window, ActWindowW:
// more entries void an action, never fewer (fail closed). Step 3 keeps the window per class
// and measures it from the used entry's time; the executor's wait of D is step 3's too.
const (
	ActWindowD     = 60 * time.Second
	ActWindowW     = 15 * time.Minute
	ActWindowFloor = 30 * time.Second
)

// cosignReader is the reader version from which apply takes the co-sign kinds; before the
// log's KindMinReader is this high it refuses them. CosignReader is it, for the service that
// writes the fence. The sign-in rules write ssoReader (10), which turns this on, and a node refuses a KindMinReader above 10 (maxReader).
const (
	cosignReader = 9
	CosignReader = cosignReader
)

// Action is a co-sign request as the log holds it. It is immutable once stored: an approval
// makes a new one. Its byte fields are views of log entries and must not be changed.
type Action struct {
	ID        [32]byte // the hash of the entry that opened it
	Requester string   // the person who asked, from the log
	Key       []byte   // the requester's tagged credential key
	Op        [32]byte // the digest of the operation, as its holders rebuilt it
	Executor  []byte   // the peer that carries the action out, "" for a log-applied one
	Created   int64    // unix seconds, the opening entry's time
	Expires   int64    // unix seconds; no approval counts from then on
	Signers   []byte   // the approving holders' key hashes, 32 bytes each, in order
	Persons   []string // parallel to Signers
	Times     []int64  // parallel to Signers: each approval's entry time
	payload   []byte   // what a holder signs, built once when the action opens
}

// done is the log time the k-th approval landed, 0 while fewer have. Times is in apply
// order and entry times are monotone, so no scan and no new field are needed.
func (a *Action) done(k int) int64 {
	if k < 1 || len(a.Times) < k {
		return 0
	}
	return a.Times[k-1]
}

// Count is how many of the holders in set (their key hashes) have approved a: the quorum
// count the guardians use (countIn).
func (a *Action) Count(holders []byte) int { return countIn(a.Signers, holders) }

// Payload is the bytes a holder signs for a. It is built when the action opens; the caller
// must not change it.
func (a *Action) Payload() []byte { return a.payload }

// Cosign is the co-sign state of a snapshot: the holder set and the open actions. The caller
// must not change it.
type Cosign struct {
	Holders []byte    // n x 32 SHA-256 hashes of the holders' tagged credential keys
	K       int       // approvals that complete an action
	Digest  [32]byte  // of the set and k in force, which every payload names
	Open    []*Action // oldest first; one that expired is dropped by the next co-sign entry
}

// Cosign is the snapshot's co-sign state.
func (s *Snapshot) Cosign() Cosign {
	if s == nil || s.cos == nil {
		return Cosign{}
	}
	return *s.cos
}

// HolderHash is the hash a holder set holds for a tagged credential key.
func HolderHash(key []byte) [32]byte { return sha256.Sum256(key) }

// ActionPayload is the bytes a holder signs, from the fields every node holds.
func ActionPayload(network string, id [32]byte, expires int64, digest, op, requester [32]byte, executor []byte) []byte {
	b := make([]byte, 0, len(tagAction)+1+32+8+1+len(network)+32+32+32+1+len(executor))
	b = append(append(b, tagAction...), actionVersion)
	b = append(b, id[:]...)
	b = binary.BigEndian.AppendUint64(b, uint64(expires))
	b = append(append(b, byte(len(network))), network...)
	b = append(b, digest[:]...)
	b = append(b, op[:]...)
	b = append(b, requester[:]...)
	return append(append(b, byte(len(executor))), executor...)
}

// RequestMessage is what a requester signs under domainRequest to open an action: the
// network, the expiry, the operation digest and the executor. A signer outside this package
// builds it here.
func RequestMessage(network string, expires uint64, op [32]byte, executor []byte) []byte {
	b := make([]byte, 0, 1+len(network)+8+32+1+len(executor))
	b = append(append(b, byte(len(network))), network...)
	b = binary.BigEndian.AppendUint64(b, expires)
	b = append(b, op[:]...)
	return append(append(b, byte(len(executor))), executor...)
}

// holdersDigest binds a payload to the set and k it was made under.
func holdersDigest(hashes []byte, k uint64) [32]byte {
	h := sha256.New()
	h.Write([]byte("ahto-holders"))
	h.Write([]byte{byte(k)})
	h.Write(hashes)
	return [32]byte(h.Sum(nil))
}

// checkHolders is every rule of a holder set that needs no state: 3 to MaxHolders distinct
// hashes and 2 <= k <= n-1 with the guardians' majority.
func checkHolders(hashes []byte, k uint64) error {
	n := uint64(len(hashes) / keySize)
	if len(hashes)%keySize != 0 || n < minHolders || n > MaxHolders || k < 2 || k > n-1 || !majority(n, k) {
		return QuorumError(fmt.Sprintf("a holder set is %d to %d hashes of %d bytes with n/2 < k and 2 <= k <= n-1, not %d bytes and k %d", minHolders, MaxHolders, keySize, len(hashes), k))
	}
	for i := keySize; i < len(hashes); i += keySize {
		if keyIndex(hashes[:i], string(hashes[i:i+keySize])) >= 0 {
			return QuorumError(fmt.Sprintf("holder %d is named twice", i/keySize))
		}
	}
	return nil
}

// credPerson is the person a credential key stands for at entry time t: its binding is live
// and unexpired, and so is its person. false for any other key.
func (s *state) credPerson(key []byte, t uint64) (string, bool) {
	b, ok := getString(s.creds, key)
	if !ok {
		return "", false
	}
	p := s.of(b)
	if exp := earliest(b.exp, p.exp); !b.usable(p.live, s.auth) || (exp != 0 && uint64(exp) <= t) {
		return "", false
	}
	return p.who, true
}

// setHolders applies a KindHolders entry: the CA's alone, since a set that others could write
// would be the way around the approvals. Every hash is a live credential, of distinct
// persons. A new set voids every open action: each was signed for the old one.
func (s *state) setHolders(e EntryV2) error {
	hashes := e.F[0]
	if !bytes.Equal(e.Signer, s.ca) {
		return QuorumError("only the CA writes the holder set")
	}
	if err := checkHolders(hashes, e.Arg); err != nil {
		return err
	}
	var persons []string
	found := 0
	for k := range s.creds.all() {
		h := sha256.Sum256([]byte(k))
		if keyIndex(hashes, string(h[:])) < 0 {
			continue
		}
		who, ok := s.credPerson([]byte(k), e.Time)
		switch {
		case !ok:
			return QuorumError("a holder is not a live credential")
		case slices.Contains(persons, who):
			return QuorumError("a person holds two holder keys; one key per person")
		}
		persons, found = append(persons, who), found+1
	}
	if found != len(hashes)/keySize {
		return QuorumError("a holder is not a credential of the log")
	}
	s.holders, s.holderK, s.holderDigest = bytes.Clone(hashes), int(e.Arg), holdersDigest(hashes, e.Arg)
	s.holderWho = slices.Sorted(slices.Values(persons)) // the credentials come in no fixed order
	s.actions = nil
	return nil
}

// openAction applies a KindAction entry whose hash is h. It checks everything before it
// changes anything.
func (s *state) openAction(e EntryV2, h [32]byte) error {
	key, op, executor, sig := e.F[0], e.F[1], e.F[2], e.F[3]
	if len(s.holders) == 0 {
		return QuorumError("no holder set is in force")
	}
	if !validKey(key) || len(op) != sha256.Size {
		return QuorumError("an action names the requester's credential key and a 32-byte operation digest")
	}
	if len(executor) > math.MaxUint8 {
		return QuorumError("an action's executor is at most 255 bytes")
	}
	if e.Expires <= e.Time || e.Expires-e.Time > uint64(MaxActionAge/time.Second) {
		return QuorumError(fmt.Sprintf("an action expires after its time and within %v", MaxActionAge))
	}
	if len(s.network) > math.MaxUint8 {
		return QuorumError("the network name is too long to sign")
	}
	who, ok := s.credPerson(key, e.Time)
	if !ok {
		return QuorumError("the requester is not a live credential")
	}
	as := liveAt(s.actions, e.Time)
	mine := 0
	for _, a := range as {
		if a.Requester == who {
			mine++
		}
	}
	if len(as) >= maxActions || mine >= maxActionsPerPerson {
		return QuorumError(fmt.Sprintf("%d actions are open, %d of them this person's", len(as), mine))
	}
	// A signed request is used once until its expiry, whether or not its action is still
	// open. The digest is of what the requester signed, so it needs no second encoding.
	msg := RequestMessage(s.network, e.Expires, [32]byte(op), executor)
	used := usedRequest{Who: who, Digest: sha256.Sum256(msg), Expires: int64(e.Expires)}
	live, theirs := 0, 0
	for _, u := range s.used {
		if u.Expires <= int64(e.Time) {
			continue
		}
		if u.Who == who {
			if u.Digest == used.Digest {
				return QuorumError("this signed request was already used")
			}
			theirs++
		}
		live++
	}
	if theirs >= maxUsedPerPerson {
		return QuorumError("too many signed requests of this person are still unexpired")
	}
	// The requester's own signature last, as an approval's: refused entries stay cheap.
	if !VerifyDomain(key, domainRequest, msg, sig) {
		return QuorumError("the request is not signed by the requester over this network, expiry, operation and executor")
	}
	a := &Action{ID: h, Requester: who, Key: bytes.Clone(key), Op: [32]byte(op), Executor: bytes.Clone(executor), Created: int64(e.Time), Expires: int64(e.Expires)}
	a.payload = ActionPayload(s.network, h, a.Expires, s.holderDigest, a.Op, HolderHash(a.Key), a.Executor)
	s.actions = append(as[:len(as):len(as)], a)
	// A fresh slice, since snapshots share the old one; the expired entries are left behind.
	nu := make([]usedRequest, 0, live+1)
	for _, u := range s.used {
		if u.Expires > int64(e.Time) {
			nu = append(nu, u)
		}
	}
	s.used = append(nu, used)
	return nil
}

// approveAction applies a KindApprove entry: the cheap checks first, the signature last, so
// a flood of refused entries costs no more than a bad one.
func (s *state) approveAction(e EntryV2) error {
	id, key, sig := e.F[0], e.F[1], e.F[2]
	as := liveAt(s.actions, e.Time)
	i := slices.IndexFunc(as, func(a *Action) bool { return string(a.ID[:]) == string(id) })
	if i < 0 {
		return QuorumError("no open action by that id, or it has expired")
	}
	a := as[i]
	if !validKey(key) {
		return QuorumError("the approval's key is not a credential key")
	}
	hash := sha256.Sum256(key)
	who, live := s.credPerson(key, e.Time)
	switch {
	case keyIndex(s.holders, string(hash[:])) < 0:
		return QuorumError("the key is not a holder in force")
	case !live:
		return QuorumError("the holder's credential is not live")
	case who == a.Requester:
		return QuorumError("the requester's person may not approve")
	case slices.Contains(a.Persons, who):
		return QuorumError("this person has approved already")
	case !VerifyDomain(key, domainApprove, a.payload, sig):
		return QuorumError("the signature is not the holder's over this action's payload")
	}
	// A fresh action and fresh arrays: snapshots share the old ones.
	n := *a
	n.Signers = append(a.Signers[:len(a.Signers):len(a.Signers)], hash[:]...)
	n.Persons = append(a.Persons[:len(a.Persons):len(a.Persons)], who)
	n.Times = append(a.Times[:len(a.Times):len(a.Times)], int64(e.Time))
	s.actions = slices.Clone(as)
	s.actions[i] = &n
	return nil
}

// voidActions applies the act-after window at log time t: it drops the open actions whose
// approvals reached k within ActWindowW before t and for which counted says the entry
// touches an approver. Cheap gates first: no open action, no hash, no allocation. A fresh
// slice when it drops any, since snapshots share the old one; s.actions is left alone when
// it drops none. Callers run it after the entry's own checks passed, so a refused entry
// voids nothing.
func (s *state) voidActions(t uint64, counted func(*Action) bool) {
	if len(s.actions) == 0 {
		return
	}
	void := func(a *Action) bool {
		d := a.done(s.holderK)
		return d != 0 && t < uint64(d)+uint64(ActWindowW/time.Second) && counted(a)
	}
	if !slices.ContainsFunc(s.actions, void) {
		return
	}
	s.actions = slices.DeleteFunc(slices.Clone(s.actions), void)
}

// cancelAction applies a KindQuorumCancel entry that names an open action: an admin drops
// it, whether or not its approvals reached k. It is final: the id is the hash of the
// opening entry, so it never reopens, and an approval of it is refused. A cancel that lands
// after the window of a used action (step 3) will be a no-op there; step 2 has no use.
func (s *state) cancelAction(e EntryV2) error {
	as := liveAt(s.actions, e.Time)
	i := slices.IndexFunc(as, func(a *Action) bool { return string(a.ID[:]) == string(e.F[0]) })
	if i < 0 {
		return QuorumError("no open quorum request or action by that id")
	}
	s.actions = slices.Delete(slices.Clone(as), i, i+1)
	return nil
}
