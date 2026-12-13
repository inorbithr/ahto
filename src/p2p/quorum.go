package p2p

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"log/slog"
	"math"
	"slices"
	"strings"
	"time"
)

// Guardian quorum requests (RFC 0014, "Recovery"). An admin opens one, KindGuardians to
// replace the guardian set and its threshold or KindRehearsal to have the guardians sign a
// throwaway successor; each guardian then signs its payload, and each signature is a
// KindQuorumSign entry. The log checks every rule when it applies the entry, so a replica
// that replays the log decides alike and no RPC can skip one:
//
//   - the set is 1 to maxGuardians distinct 32-byte Ed25519 keys and n/2 < k <= n (the
//     recovery rule on top of it, RecoverableSet, is not a log rule: every version must
//     apply the same entries, so it is kept where one node chooses, see CheckNewGuardians);
//   - a request expires after its entry's time and at most MaxQuorumAge after it;
//   - a signer is a guardian of the set in force or, for a change, a key it proposes that is
//     not in force yet; it signs once, and its signature verifies
//     against the request's payload, which names the network, the kind and the request id;
//   - the k-th signature of the set in force applies the request, and for a change only once
//     every proposed key not in force has signed too (proof of possession, so no one is made
//     a guardian of a key it cannot sign with): a change replaces the set, voids every open
//     request and clears the last rehearsal, which proved the old set; a rehearsal records
//     its time and changes nothing else.
//
// The payload a guardian signs is
//
//	[8] "ahto-grd" | "ahto-reh" | u8 version | [32] id | u64 expires (unix s) |
//	u8 len, network | u8 k | u8 n | n x ([32] Ed25519 key | u8 len, label)
//
// The id is the hash of the entry that opened the request, so a signature counts for that
// request only; the tag differs from a certificate's and from a log entry's context, so it
// counts as neither.
const (
	tagGuardians  = "ahto-grd"
	tagRehearsal  = "ahto-reh"
	tagRekey      = "ahto-rkc"
	quorumVersion = 1

	// MaxQuorumAge is how long a quorum request stays open at most: long enough for
	// guardians who keep their keys offline to reach them, short enough that a forgotten
	// request is not signed months later by a set that has moved on.
	MaxQuorumAge = 7 * 24 * time.Hour
	// MaxLabel caps a guardian's label, in bytes: 32 labels and their separators fit one
	// log field.
	MaxLabel = 31
	// maxOpen caps the unexpired open requests, so an admin cannot grow the snapshot
	// without bound and applying a signature stays a short scan.
	maxOpen = 8
)

// QuorumError is a quorum request or signature the log refuses, with the reason a caller
// may be shown.
type QuorumError string

func (e QuorumError) Error() string { return string(e) }

// Quorum is a guardian quorum request as the log holds it. Its byte fields are views of
// log entries and must not be changed.
type Quorum struct {
	Kind    byte     // KindGuardians, KindRehearsal or KindRekey
	ID      [32]byte // the hash of the entry that opened it
	Keys    []byte   // the proposed set, n x 32 Ed25519 keys; for a rekey the one new CA key, tagged
	K       int      // the proposed threshold
	Labels  []string // the proposed keys' labels, nil when unnamed
	Created int64    // unix seconds, the opening entry's time
	Expires int64    // unix seconds; no signature counts from then on
	Signers []byte   // who signed, 32 bytes each, in order: guardians in force and, for a change, the proposed keys not in force
	Times   []int64  // parallel to Signers: each signature's entry time

	// Proof and ByGuardian are a rekey's: the new key has signed the payload, and a guardian
	// of the set in force opened it, so an admin may not cancel it.
	Proof, ByGuardian bool
}

// Recovery is the guardian state beside Snapshot.Guardians: who the guardians are, when
// each last signed, the last rehearsal and the open requests. The caller must not change it.
type Recovery struct {
	Labels    []string // parallel to the guardian keys; nil when none were named
	SignedAt  []int64  // parallel to the guardian keys: each one's last quorum signature, 0 never
	Rehearsed int64    // the entry time of the last rehearsal that reached k under this set, 0 never
	Open      []Quorum // oldest first; one that expired is dropped by the next quorum entry
	Rekey     *Quorum  // the open CA rekey, if any; it has its own slot outside Open
}

// Recovery is the snapshot's guardian state.
func (s *Snapshot) Recovery() Recovery {
	if s == nil {
		return Recovery{}
	}
	return s.rec
}

// Rekey is the open CA rekey request and whether it has not expired at t, unix seconds.
func (s *Snapshot) Rekey(t int64) (Quorum, bool) {
	if s == nil || s.rec.Rekey == nil || t >= s.rec.Rekey.Expires {
		return Quorum{}, false
	}
	return *s.rec.Rekey, true
}

// CheckGuardians reports whether keys, 32-byte Ed25519 keys back to back, and k form a
// guardian set: 1 to maxGuardians distinct keys, at most 32 so a certificate's signer bitmap
// holds them, and n/2 < k <= n. Any two quorums of k then share a guardian, so two
// certificates of one epoch, or two changes of the set, cannot both be signed by honest
// guardians who each sign once. It is the whole of what the log asks of a set, in apply and
// replay on every version; whether a set can recover is asked elsewhere (CheckNewGuardians).
func CheckGuardians(keys []byte, k uint64) error {
	n := uint64(len(keys) / keySize)
	if n == 0 || n > maxGuardians || len(keys)%keySize != 0 || !majority(n, k) {
		return QuorumError(fmt.Sprintf("a guardian set is 1 to %d keys of %d bytes with n/2 < k <= n, not %d bytes and k %d", maxGuardians, keySize, len(keys), k))
	}
	for i := 0; i < len(keys); i += keySize {
		if !strongKey(keys[i : i+keySize]) {
			return QuorumError(fmt.Sprintf("guardian %d is not a strong Ed25519 key: off the curve, not canonical or of small order", i/keySize))
		}
		if i > 0 && keyIndex(keys[:i], string(keys[i:i+keySize])) >= 0 {
			return QuorumError(fmt.Sprintf("guardian %d is named twice", i/keySize))
		}
	}
	return nil
}

// majority is the one rule on a threshold that two quorums must share a member: n/2 < k <= n.
// The guardian set (CheckGuardians) and the holder set (checkHolders) both ask it.
func majority(n, k uint64) bool { return k <= n && 2*k > n }

// countIn is the quorum count: how many of signers, 32-byte entries back to back, are
// members of set, 32-byte entries too. It allocates nothing. A signer is stored once (every
// request refuses a second signature of one), so it is a count of distinct members. The
// guardian quorum (Quorum.complete) and the holder approvals (Action.Count) both count by it.
func countIn(signers, set []byte) int {
	n := 0
	for i := 0; i+keySize <= len(signers); i += keySize {
		if keyIndex(set, string(signers[i:i+keySize])) >= 0 {
			n++
		}
	}
	return n
}

// CheckNewGuardians is CheckGuardians plus the recovery rule on k and n (RecoverableSet): the
// check for a set a KindGuardians request proposes, where the request is built
// (identity.SetGuardians) and where a guardian signs it (Quorum.Signable). It is not a rule
// of the log's apply or replay, which stay on CheckGuardians so that every node, old or new,
// applies the same entries. The genesis set and a rehearsal's throwaway key take
// CheckGuardians alone.
func CheckNewGuardians(keys []byte, k uint64) error {
	if err := CheckGuardians(keys, k); err != nil {
		return err
	}
	return RecoverableSet(len(keys)/keySize, int(k)) //nolint:gosec // CheckGuardians holds k <= 32
}

// RecoverableSet reports why n guardians with threshold k cannot recover the network (RFC
// 0014, "Recovery"), or nil: the set survives one lost guardian (k < n) and one compromised
// (2k - n > 1, so two quorums share an honest guardian). 3 of 4 is the smallest such set.
func RecoverableSet(n, k int) error {
	switch {
	case k >= n:
		return QuorumError(fmt.Sprintf("%d of %d guardians: losing one leaves too few to sign; add guardians (3 of 4 is the smallest set that recovers)", k, n))
	case 2*k-n <= 1:
		return QuorumError(fmt.Sprintf("%d of %d guardians: one compromised guardian could sign two answers; raise k (3 of 4 is the smallest set that recovers)", k, n))
	}
	return nil
}

// CheckKeys checks the keys a request names: a guardian set for a change or a rehearsal, one
// strong tagged Ed25519 key for a rekey.
func (q Quorum) CheckKeys() error {
	if q.Kind != KindRekey {
		return CheckGuardians(q.Keys, uint64(q.K))
	}
	if len(q.Keys) != 1+keySize || q.Keys[0] != KeyEd25519 || !strongKey(q.Keys[1:]) {
		return QuorumError("a rekey names one strong tagged Ed25519 key")
	}
	return nil
}

// Signable reports why a guardian must not sign q: a change to a set RecoverableSet refuses.
// Refusing to sign is one node's choice and changes no entry, so it cannot fork the log; a
// weak set cannot complete once enough guardians refuse. A rehearsal is always signable.
func (q Quorum) Signable() error {
	if q.Kind != KindGuardians {
		return nil
	}
	return RecoverableSet(len(q.Keys)/keySize, q.K)
}

// warnWeakSet warns, once per change of set, that the guardian set in force at next cannot
// recover the network: a log may hold one from before the recovery rule, and it stays
// readable. prev is the snapshot before, nil on a load.
func warnWeakSet(network string, prev, next *Snapshot) {
	keys, k := next.Guardians()
	if len(keys) == 0 {
		return
	}
	if prev != nil {
		if pk, pn := prev.Guardians(); pn == k && bytes.Equal(pk, keys) {
			return
		}
	}
	if err := RecoverableSet(len(keys)/keySize, k); err != nil {
		slog.Warn("p2p: the guardian set is k of n and cannot recover the network; rotate it with ahto p2p guardian set", "network", network, "k", k, "n", len(keys)/keySize, "err", err)
	}
}

// RecoveryReady reports why n guardians with threshold k, rehearsed or not, cannot yet be
// relied on to recover the network, or nil once they can: RecoverableSet holds and a
// rehearsal passed under the set.
func RecoveryReady(n, k int, rehearsed bool) error {
	if err := RecoverableSet(n, k); err != nil {
		return err
	}
	if !rehearsed {
		return QuorumError(fmt.Sprintf("%d of %d guardians: no rehearsal has passed under this set; ahto p2p guardian rehearse, then each guardian signs", k, n))
	}
	return nil
}

// quorumKinds is every kind of quorum request, with the name a person reads. The one list
// the API and the CLI read, so a new kind is added here and nowhere else by name.
var quorumKinds = map[byte]string{KindGuardians: "guardian change", KindRehearsal: "rehearsal", KindRekey: "CA rekey"}

// QuorumKindName is the name of a quorum request kind, "guardian change" for one it does not
// know.
func QuorumKindName(kind byte) string {
	if n, ok := quorumKinds[kind]; ok {
		return n
	}
	return quorumKinds[KindGuardians]
}

// Payload is the bytes each guardian signs for q in network.
func (q Quorum) Payload(network string) []byte {
	tag := tagGuardians
	switch q.Kind {
	case KindRehearsal:
		tag = tagRehearsal
	case KindRekey:
		tag = tagRekey
		// ahto-rkc ... u8 len, network | u16 len, the new key; the key is u16 because a
		// tagged ML-DSA-65 key is 1953 bytes.
		b := make([]byte, 0, len(tag)+1+32+8+1+len(network)+2+len(q.Keys))
		b = append(append(b, tag...), quorumVersion)
		b = append(b, q.ID[:]...)
		b = binary.BigEndian.AppendUint64(b, uint64(q.Expires))
		b = append(append(b, byte(len(network))), network...)
		b = binary.BigEndian.AppendUint16(b, uint16(len(q.Keys))) //nolint:gosec // a field is at most maxField
		return append(b, q.Keys...)
	}
	n := len(q.Keys) / keySize
	b := make([]byte, 0, len(tag)+1+32+8+1+len(network)+2+n*(keySize+1+MaxLabel))
	b = append(append(b, tag...), quorumVersion)
	b = append(b, q.ID[:]...)
	b = binary.BigEndian.AppendUint64(b, uint64(q.Expires))
	b = append(append(b, byte(len(network))), network...)
	b = append(b, byte(q.K), byte(n))
	for i := range n {
		var l string
		if i < len(q.Labels) {
			l = q.Labels[i]
		}
		b = append(b, q.Keys[i*keySize:(i+1)*keySize]...)
		b = append(append(b, byte(len(l))), l...)
	}
	return b
}

// ParseQuorum reads a payload as Payload writes it, refusing anything else, trailing bytes
// included, and returns the request and the network it names. Created and Signers are not
// in a payload.
func ParseQuorum(b []byte) (Quorum, string, error) {
	var q Quorum
	bad := func(what string) (Quorum, string, error) {
		return Quorum{}, "", QuorumError("not a quorum payload: " + what)
	}
	const hdr = len(tagGuardians) + 1 + 32 + 8
	if len(b) < hdr+1 || b[len(tagGuardians)] != quorumVersion {
		return bad("short or another version")
	}
	switch string(b[:len(tagGuardians)]) {
	case tagGuardians:
		q.Kind = KindGuardians
	case tagRehearsal:
		q.Kind = KindRehearsal
	case tagRekey:
		q.Kind = KindRekey
	default:
		return bad("tag")
	}
	q.ID = [32]byte(b[len(tagGuardians)+1:])
	exp := binary.BigEndian.Uint64(b[hdr-8:])
	p := hdr + 1 + int(b[hdr])
	if exp > math.MaxInt64 || p+2 > len(b) {
		return bad("expiry or network")
	}
	network := string(b[hdr+1 : p])
	if q.Kind == KindRekey {
		kl := int(binary.BigEndian.Uint16(b[p:]))
		if p+2+kl != len(b) {
			return bad("key length or trailing bytes")
		}
		q.Expires, q.Keys = int64(exp), bytes.Clone(b[p+2:])
		return q, network, nil
	}
	q.Expires, q.K = int64(exp), int(b[p])
	n := int(b[p+1])
	p += 2
	named := false
	for range n {
		if p+keySize+1 > len(b) {
			return bad("keys")
		}
		q.Keys = append(q.Keys, b[p:p+keySize]...)
		l := int(b[p+keySize])
		p += keySize + 1
		if l > MaxLabel || p+l > len(b) {
			return bad("label")
		}
		q.Labels = append(q.Labels, string(b[p:p+l]))
		named = named || l > 0
		p += l
	}
	if p != len(b) {
		return bad("trailing bytes")
	}
	if !named {
		q.Labels = nil
	}
	return q, network, nil
}

// openQuorum applies a KindGuardians or KindRehearsal entry whose hash is h. It checks
// everything before it changes anything.
func (s *state) openQuorum(e EntryV2, h [32]byte) error {
	keys, names := e.F[0], e.F[1]
	// Replicated: every node, whatever its version, applies the same entries, so the set is
	// held to CheckGuardians alone (RecoverableSet is asked where one node chooses).
	if err := CheckGuardians(keys, e.Arg); err != nil {
		return err
	}
	var labels []string
	if len(names) > 0 {
		if e.Kind == KindRehearsal {
			return QuorumError("a rehearsal's throwaway keys carry no labels")
		}
		labels = strings.Split(string(names), "\n")
		if len(labels) != len(keys)/keySize {
			return QuorumError(fmt.Sprintf("%d labels for %d guardians", len(labels), len(keys)/keySize))
		}
		for _, l := range labels {
			if !Text(l, MaxLabel) {
				return QuorumError(fmt.Sprintf("a label is at most %d bytes of text", MaxLabel))
			}
		}
	}
	if e.Expires <= e.Time || e.Expires-e.Time > uint64(MaxQuorumAge/time.Second) {
		return QuorumError(fmt.Sprintf("a quorum request expires after its time and within %v", MaxQuorumAge))
	}
	if len(s.network) > math.MaxUint8 {
		return QuorumError("the network name is too long to sign")
	}
	now := int64(e.Time)
	qs := s.live(e.Time)
	if len(qs) >= maxOpen {
		return QuorumError(fmt.Sprintf("%d quorum requests are open already", len(qs)))
	}
	s.quorums = append(qs[:len(qs):len(qs)], Quorum{Kind: e.Kind, ID: h, Keys: bytes.Clone(keys), K: int(e.Arg), Labels: labels, Created: now, Expires: int64(e.Expires)})
	return nil
}

// live is the open requests that have not expired at entry time t: every quorum entry
// starts from it, so an expired request is gone before the entry acts and never counts
// against maxOpen. Unsigned, so a time past 2^63 cannot wrap. It never changes s.quorums,
// which an entry that is refused must leave alone; a fresh slice when it drops any.
func (s *state) live(t uint64) []Quorum { return liveAt(s.quorums, t) }

// expirer is a request that has an expiry: a guardian quorum request or a co-sign action.
type expirer interface{ expiry() int64 }

func (q Quorum) expiry() int64  { return q.Expires }
func (a *Action) expiry() int64 { return a.Expires }

// liveAt is the part of l, oldest first, that has not expired at entry time t: l itself when
// nothing has, else a fresh slice, so l, which snapshots share, is never changed.
func liveAt[T expirer](l []T, t uint64) []T {
	if !slices.ContainsFunc(l, func(q T) bool { return t >= uint64(q.expiry()) }) {
		return l
	}
	return slices.DeleteFunc(slices.Clone(l), func(q T) bool { return t >= uint64(q.expiry()) })
}

// cancelQuorum applies a KindQuorumCancel entry: the admin who wrote it drops an open
// request, which frees its slot at once. A fresh slice, since snapshots share the old one.
func (s *state) cancelQuorum(e EntryV2) error {
	id := e.F[0]
	if rk := s.openRekey(e.Time); rk != nil && string(rk.ID[:]) == string(id) {
		if rk.ByGuardian {
			// A leaked CA could otherwise cancel every request the guardians open.
			return QuorumError("a guardian opened this rekey; only the guardians' set ends it: it completes, expires or is replaced by a guardian's")
		}
		s.rekey = nil
		return nil
	}
	qs := s.live(e.Time)
	i := slices.IndexFunc(qs, func(q Quorum) bool { return string(q.ID[:]) == string(id) })
	if i < 0 {
		return QuorumError("no open quorum request by that id")
	}
	s.quorums = slices.Delete(slices.Clone(qs), i, i+1)
	return nil
}

// signQuorum applies a KindQuorumSign entry. It checks everything before it changes
// anything. A guardian change applies with the signature that completes both of its needs:
// k signers of the set in force, and every proposed key not in force having signed too.
func (s *state) signQuorum(e EntryV2) error {
	id, key, sig := e.F[0], e.F[1], e.F[2]
	if rk := s.openRekey(e.Time); rk != nil && string(rk.ID[:]) == string(id) {
		return s.signRekey(e, *rk)
	}
	qs := s.live(e.Time)
	i := slices.IndexFunc(qs, func(q Quorum) bool { return string(q.ID[:]) == string(id) })
	if i < 0 {
		return QuorumError("no open quorum request by that id, or it has expired")
	}
	q := qs[i]
	g := -1
	if len(key) == keySize {
		g = keyIndex(s.guardians, string(key))
	}
	newcomer := g < 0 && len(key) == keySize && q.Kind == KindGuardians && keyIndex(q.Keys, string(key)) >= 0
	switch {
	case g < 0 && !newcomer:
		return QuorumError("the key is not one of the guardians in force, or a new one this request proposes")
	case keyIndex(q.Signers, string(key)) >= 0:
		return QuorumError("the guardian has signed this request already")
	case len(sig) != ed25519.SignatureSize || !ed25519.Verify(key, q.Payload(s.network), sig):
		return QuorumError("the signature is not the guardian's over this request's payload")
	}
	// Fresh arrays: snapshots share the old ones.
	q.Signers = append(q.Signers[:len(q.Signers):len(q.Signers)], key...)
	q.Times = append(q.Times[:len(q.Times):len(q.Times)], int64(e.Time))
	if g >= 0 {
		s.signedAt[g] = int64(e.Time)
	}
	switch {
	case !q.complete(s.guardians, s.threshold):
		s.quorums = slices.Clone(qs)
		s.quorums[i] = q
	case q.Kind == KindRehearsal:
		s.rehearsed = int64(e.Time)
		s.quorums = slices.Delete(slices.Clone(qs), i, i+1)
	default:
		// A kept guardian keeps its last signature; a new one's is the one it proved its key with.
		at := make([]int64, len(q.Keys)/keySize)
		for j := range at {
			k := q.Keys[j*keySize : (j+1)*keySize]
			if o := keyIndex(s.guardians, string(k)); o >= 0 {
				at[j] = s.signedAt[o]
			} else {
				at[j] = q.Times[keyIndex(q.Signers, string(k))]
			}
		}
		// Every open request was signed for the old set; none may apply under the new one.
		// A rehearsal proves the set that signed it, so the new set has passed none yet.
		s.guardians, s.threshold, s.labels, s.signedAt, s.quorums, s.rehearsed = q.Keys, q.K, q.Labels, at, nil, 0
		// A rekey open for the old set holds signatures that count for no one now.
		s.rekey, s.opened = nil, nil
		s.certStale = s.cert.Epoch > 0
	}
	return nil
}

// complete reports whether q's signatures are enough under the guardians in force: k of
// them signed, and for a change every proposed key not in force signed as well, proving
// its holder has the private key.
func (q Quorum) complete(guardians []byte, k int) bool {
	n := countIn(q.Signers, guardians)
	if n < k {
		return false
	}
	if q.Kind == KindRekey {
		return q.Proof
	}
	if q.Kind == KindGuardians {
		for i := 0; i < len(q.Keys); i += keySize {
			key := string(q.Keys[i : i+keySize])
			if keyIndex(guardians, key) < 0 && keyIndex(q.Signers, key) < 0 {
				return false
			}
		}
	}
	return true
}

// openRekey is the rekey request that has not expired at entry time t, nil when none.
func (s *state) openRekey(t uint64) *Quorum {
	if s.rekey == nil || t >= uint64(s.rekey.Expires) {
		return nil
	}
	return s.rekey
}

// guardianSigner reports whether e's signer is a guardian of the set in force: an
// Ed25519 key, tagged, among s.guardians.
func (s *state) guardianSigner(e EntryV2) bool {
	return len(e.Signer) == 1+keySize && e.Signer[0] == KeyEd25519 && keyIndex(s.guardians, string(e.Signer[1:])) >= 0
}

// rekeyAuthor reports whether e may be authored by someone who is no admin, for a rekey
// request only (RFC 0014, "Who signs the entries"): a guardian opens one, a guardian signs
// it with its own key, and a guardian or the new CA key submits the proof. Every check
// reads the state, so a replay decides alike.
func (s *state) rekeyAuthor(e EntryV2) bool {
	switch e.Kind {
	case KindRekey:
		return s.guardianSigner(e)
	case KindQuorumSign:
		rk := s.openRekey(e.Time)
		return rk != nil && e.N >= 3 && string(rk.ID[:]) == string(e.F[0]) && s.guardianSigner(e) && string(e.F[1]) == string(e.Signer[1:])
	case KindRekeyProof:
		rk := s.openRekey(e.Time)
		return rk != nil && e.N >= 2 && string(rk.ID[:]) == string(e.F[0]) && (s.guardianSigner(e) || bytes.Equal(e.Signer, rk.Keys))
	}
	return false
}

// startRekey applies a KindRekey entry whose hash is h: it opens the one rekey request,
// which sits outside maxOpen so a leaked CA cannot crowd the guardians out with eight
// others. It checks everything before it changes anything.
func (s *state) startRekey(e EntryV2, h [32]byte) error {
	key := e.F[0]
	if !e.signingKey(0) {
		return QuorumError("the new CA is not a strong key")
	}
	for _, c := range s.cas {
		if bytes.Equal(c, key) {
			return QuorumError("the new CA is the CA in force or an earlier one; a key that may have leaked is never CA again")
		}
	}
	if e.Expires <= e.Time || e.Expires-e.Time > uint64(MaxQuorumAge/time.Second) {
		return QuorumError(fmt.Sprintf("a quorum request expires after its time and within %v", MaxQuorumAge))
	}
	if len(s.network) > math.MaxUint8 {
		return QuorumError("the network name is too long to sign")
	}
	byG := s.guardianSigner(e)
	if byG && keyIndex(s.opened, string(e.Signer[1:])) >= 0 {
		return QuorumError("this guardian opened a rekey already; it may open another once a rotation completes")
	}
	if cur := s.openRekey(e.Time); cur != nil && !byG {
		return QuorumError("a rekey is open; only a guardian may replace it")
	}
	if byG {
		s.opened = append(s.opened[:len(s.opened):len(s.opened)], e.Signer[1:]...)
	}
	s.rekey = &Quorum{Kind: KindRekey, ID: h, Keys: bytes.Clone(key), Created: int64(e.Time), Expires: int64(e.Expires), ByGuardian: byG}
	return nil
}

// signRekey applies a guardian's KindQuorumSign on the open rekey rk.
func (s *state) signRekey(e EntryV2, rk Quorum) error {
	key, sig := e.F[1], e.F[2]
	g := -1
	if len(key) == keySize {
		g = keyIndex(s.guardians, string(key))
	}
	switch {
	case g < 0:
		return QuorumError("the key is not one of the guardians in force")
	case keyIndex(rk.Signers, string(key)) >= 0:
		return QuorumError("the guardian has signed this request already")
	case len(sig) != ed25519.SignatureSize || !ed25519.Verify(key, rk.Payload(s.network), sig):
		return QuorumError("the signature is not the guardian's over this request's payload")
	}
	rk.Signers = append(rk.Signers[:len(rk.Signers):len(rk.Signers)], key...)
	rk.Times = append(rk.Times[:len(rk.Times):len(rk.Times)], int64(e.Time))
	s.signedAt[g] = int64(e.Time)
	return s.stepRekey(e.Index, e.Time, rk)
}

// proveRekey applies a KindRekeyProof entry: the new CA key's signature of the request's
// payload, which shows its holder has the private key.
func (s *state) proveRekey(e EntryV2) error {
	rk := s.openRekey(e.Time)
	if rk == nil || string(rk.ID[:]) != string(e.F[0]) {
		return QuorumError("no open rekey by that id, or it has expired")
	}
	if rk.Proof {
		return QuorumError("the new key has proved itself already")
	}
	sum := sha256.Sum256(rk.Payload(s.network))
	if !VerifyKey(rk.Keys, sum[:], e.F[1]) {
		return QuorumError("the signature is not the new CA's over this request's payload")
	}
	q := *rk
	q.Proof = true
	return s.stepRekey(e.Index, e.Time, q)
}

// stepRekey keeps rk, or completes it at entry index r, made at time t, when k guardians of
// the set in force and the new key have signed, whichever entry made it so. It keeps t, so
// a session made before it can be refused, and the keys it fenced off, so the new CA can
// delegate the honest ones again.
func (s *state) stepRekey(r, t uint64, rk Quorum) error {
	if !rk.complete(s.guardians, s.threshold) {
		s.rekey = &rk
		return nil
	}
	s.ca = bytes.Clone(rk.Keys)
	s.cas = append(s.cas[:len(s.cas):len(s.cas)], s.ca)
	// Every delegation ends at r, and the old CA stops being an admin: a leaked key may have
	// delegated keys the network does not know about.
	s.fenced = nil
	for k, f := range s.admins {
		if f.now() {
			s.admins[k] = f.set(r, false)
			s.fenced = append(s.fenced, []byte(k))
		}
	}
	slices.SortFunc(s.fenced, bytes.Compare)
	s.admins[string(s.ca)] = s.admins[string(s.ca)].set(r, true)
	// The guardians are unchanged, so the rehearsal and the certificate stand; the open
	// guardian-change requests were made while the old CA could open them, so none applies.
	s.quorums, s.rekey, s.opened, s.rekeyAt, s.rekeyTime = nil, nil, nil, r, t
	return nil
}
