package p2p

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/mldsa"
	"crypto/rand"
	"crypto/sha256"
	"encoding/asn1"
	"encoding/binary"
	"errors"
	"fmt"
	"hash"
	"math/big"
	"time"
	"unicode"
	"unicode/utf8"

	"filippo.io/edwards25519"
)

// The binary membership log, version 2 (RFC 0008, "Membership log v2 format"; the design
// is RFC 0014, proposed). One entry is
//
//	ver kind flags | index time expires arg (8 each, big endian) | prev (32) | n |
//	n x (len u16, bytes) | key type, signer key | signature (64, or 3309 for ML-DSA-65)
//
// Every kind shares that layout, so a reader can step over a kind it does not know. The
// signature covers digest(signContextV2 + network + 0 + every byte before it), so verifying
// never re-encodes anything, and a signature means nothing in another network or format.
// Variable fields are uint16 length-prefixed, not uvarint: a fixed two bytes parse with no
// loop, and 64 KiB is far more than any field here needs (maxField is much lower). An
// ML-DSA-65 key in a field, or an ML-DSA-65 signer, makes an entry wide: a reader older than
// mldsaReader cannot parse it, so one is refused until a KindMinReader entry has stopped
// those readers, which then authorize nothing rather than stall before a later revocation.

// Entry kinds. A reader refuses an unknown kind unless its entry sets FlagNonCritical.
const (
	KindGenesis          = 1  // F0 the CA key, F1 the guardians' Ed25519 keys; arg k; entry 0 only, signed by the CA
	KindAdmit            = 2  // F0 peer, F1 name, F2 person ("" is a workload); arg transport roles
	KindPerson           = 3  // F0 person id, F1 name
	KindCredential       = 4  // F0 person id, F1 credential key, F2 passkey id, F3 its AAGUID (both empty for a device key); arg its BE and BS flags, then from bit 8 the RootTag of the attestation root its passkey chained to
	KindGrant            = 5  // F0 principal, F1 resource glob ("" network-wide); arg role bits to add
	KindUngrant          = 6  // F0 principal, F1 hash of the grant it takes back
	KindRevokePerson     = 7  // F0 person id, F1 hash of the admission entry it ends
	KindRevokeCredential = 8  // F0 credential key, F1 admission hash
	KindRevokeNode       = 9  // F0 peer, F1 admission hash
	KindMinReader        = 10 // arg the lowest reader version that may authorize
	KindCheckpoint       = 11 // F0 hash of the authorization state; the head is prev
	KindPolicy           = 12 // F0 the network's session profile from now on, F1 one byte of outage minutes; arg its idle expiry in seconds
	KindDelegate         = 13 // F0 admin key the CA lets sign entries
	KindUndelegate       = 14 // F0 admin key the CA takes back
	KindEpoch            = 15 // F0 an epoch certificate; signed by one of its group keys
	KindInvite           = 16 // F0 sha256 of the invite token, F1 the person who made it; arg role bits; expires required
	KindJoin             = 17 // F0 the invite's token hash, F1 the new person id, F2 their credential key, F3 and F4 and arg as F2, F3 and arg of a credential
	KindRevokeInvite     = 18 // F0 the token hash of an open invite, which admits no one from then on
	KindGuardians        = 19 // F0 a new guardian set's Ed25519 keys, F1 their labels ("\n"-joined, "" unnamed); arg its k; expires required
	KindRehearsal        = 20 // F0 a throwaway successor set's Ed25519 keys, F1 empty; arg its k; expires required
	KindQuorumSign       = 21 // F0 an open quorum request's id, F1 a guardian's Ed25519 key, F2 its signature of the request's payload
	KindQuorumCancel     = 22 // F0 an open quorum request's id, which is dropped; an admin writes it, no guardian signs
	KindAuthenticators   = 23 // F0 the 16-byte AAGUIDs a passkey may come from, "" any; arg RefuseSynced or 0
	KindAttestation      = 24 // F0..F4 the DER public keys of the roots a passkey's attestation must chain to, "" skipped, none not required
	KindRekey            = 25 // F0 a new CA's tagged key; opens the one rekey request, needs minReader 4; expires required; never non-critical
	KindRekeyProof       = 26 // F0 the rekey request's id, F1 the new key's signature of its payload; never non-critical
	KindHolders          = 27 // F0 the SHA-256 hashes of the holders' tagged credential keys, 32 bytes each; arg k; the CA's alone; needs cosignReader; never non-critical
	KindAction           = 28 // F0 the requester's tagged credential key, F1 the 32-byte digest of the operation, F2 the executor (peer id, "" for a log-applied action), F3 the requester's own signature of RequestMessage under ahto-request-v1; expires required; needs cosignReader; never non-critical
	KindApprove          = 29 // F0 an open action's id, F1 a holder's tagged credential key, F2 its signature of the action's payload; needs cosignReader; never non-critical
	KindLink             = 30 // F0 person id, F1 provider ("google", "github": 1 to 16 bytes of a-z), F2 the 33-byte subject hash; arg the unix seconds of the provider check; needs ssoReader; never non-critical
	KindSsoRules         = 31 // F0 the rules, a proto of ahto.identity.v1.SignInRules of at most 4096 bytes; arg its schema version (1); needs ssoReader; never non-critical; class D
	KindSuspend          = 32 // F0 person id, F1 hash of the admission it suspends; needs ssoReader; never non-critical; no time in it: it ends by KindLift or a final KindRevokePerson
	KindLift             = 33 // F0 person id, F1 hash of the admission, F2 the lifting holder's tagged credential key, F3 its signature of LiftPayload; ends a suspension; needs ssoReader; never non-critical
)

// Session profiles a policy entry may name; a write naming any other is refused, so a typo
// never makes a network personal by accident.
const (
	ProfilePersonal   = "personal"   // 30 days idle, no life limit
	ProfileEnterprise = "enterprise" // an hour idle asks for a reauth, a day from sign-in ends it
)

// Key types of a signer or credential: one tag byte and a switch, no registry.
const (
	KeyEd25519 = 1 // 32 bytes, crypto/ed25519
	KeyP256    = 2 // 65 bytes, uncompressed point, crypto/ecdsa; a signature is r || s
	KeyMLDSA65 = 3 // 1952 bytes, crypto/mldsa (FIPS 204); a 3309-byte signature of the digest, empty context
)

// FlagNonCritical on an entry of an unknown kind lets a reader skip it. Other bits are
// reserved and must be zero.
const FlagNonCritical = 1

// ReaderVersion is the newest format this code reads; a log whose KindMinReader is above
// it authorizes nothing here.
const ReaderVersion = ssoReader

// VerifyVersion names the log format and the rules a load checks each entry by. Bump it
// whenever either changes: a verified marker written under another version is ignored, so
// the first start after such an upgrade checks every entry again.
const VerifyVersion = 7

// mldsaReader is the reader version that parses wide entries; an earlier one refuses them.
const mldsaReader = 3

// rekeyReader is the reader version that knows the CA rekey kinds; apply refuses them
// before the log's KindMinReader is this high. maxReader is the newest version a node takes
// in a KindMinReader entry: one above it is refused, so a leaked CA cannot fence every node.
// It is ssoReader, the newest a service writes (SetSignInRules, RFC 0059 step 4); ReaderVersion is what the code reads. A test sets it to
// ReaderVersion (allowNewestReader): the one switch. RekeyReader is rekeyReader, for the service that writes
// the entry which requires it.
const RekeyReader = rekeyReader

const rekeyReader = 4

var maxReader uint64 = ssoReader

// SetClockForTest makes the log read its wall clock from now, for a test of another package that
// moves time on to test the hourly limit of removals. The returned func puts the clock back.
func SetClockForTest(now func() time.Time) (restore func()) {
	was := clock
	clock = now
	return func() { clock = was }
}

// AllowReaderForTest lets a test in another package write KindMinReader up to ReaderVersion,
// which production takes as well since SetSignInRules writes ssoReader (so today it changes nothing, and
// stays for the tests that name the intent). The returned func puts the limit back.
func AllowReaderForTest() (restore func()) {
	was := maxReader
	maxReader = ReaderVersion
	return func() { maxReader = was }
}

// admitReader is the reader version from which apply refuses an admit with no person for a
// peer that is live already (#571). Logs written before it hold such admits, so the rule
// applies only once the log's KindMinReader is this high, and a replay of an older log
// decides as it did. AdmitReader is admitReader, for the service that writes the entry.
const (
	admitReader = 5
	AdmitReader = admitReader
)

// ungrantJoinReader is the reader version from which apply takes an ungrant that names a
// join: the roles an invite gave. Before it an ungrant names a grant entry only, so apply
// refuses one that names a join until the log's KindMinReader is this high, and a node
// that does not know the rule is fenced by that entry and authorizes nothing, never more
// (atlas/rfc/0047, P2, D2). UngrantJoinReader is it, for the service that writes the entry.
const (
	ungrantJoinReader = 6
	UngrantJoinReader = ungrantJoinReader
)

// expiryReader is the reader version from which a grant entry's expires field counts: the
// grant stops giving its roles at that time, in the snapshot every call reads (atlas/rfc/0047,
// D9). Before it apply ignores the field on a grant, as it always did, so an older log
// replays alike; a node that does not know the rule would keep the grant for ever, so the
// service writes KindMinReader at this version before its first expiring grant, which fences
// such a node: it authorizes nothing, never more. ExpiryReader is it, for the service.
const (
	expiryReader = 7
	ExpiryReader = expiryReader
)

// timeReader is the reader version from which the log bounds an entry's time (atlas/rfc/0050,
// Phase 2 step 1): LogV2.append refuses an entry stamped past the reader's clock plus
// WallSkew (it is retried by the next sync, never stored), and a writer never stamps past its
// own clock plus WallSkew. Nothing reads the wall clock on load, Restore or SnapshotAt, and
// apply has no lower bound, so a saved log replays alike on any node at any time. Before it
// the log takes any time not below the last entry's, as it always did, so an older log
// replays as it did. A node that does not know the rule is fenced by the KindMinReader entry
// and authorizes nothing, never more. TimeReader is it, for the service that writes it:
// SetSignInRules writes ssoReader (10), which includes it, and a node refuses a KindMinReader above 10
// (maxReader). That service checks the log's last time first (see seal): a fence over an entry stamped
// past now plus WallSkew would lock every writer out until the clock caught up.
const (
	timeReader = 8
	TimeReader = timeReader
)

const (
	signContextV2 = "ahto/members/v2\x00"
	hdrLen        = 68
	sigLen        = 64    // Ed25519 and P-256
	maxFields     = 5 + 2 // the most a kind carries, then the actor and the note
	maxField      = 4096  // fits an ML-DSA-65 signature, 3309 bytes, and a tagged key
	maxFieldV2    = 1024  // what a reader before mldsaReader takes
	maxEntry      = hdrLen + 1 + maxFields*(2+maxField) + 1 + mldsa.MLDSA65PublicKeySize + mldsa.MLDSA65SignatureSize
)

// fieldCount is how many fields each kind carries; a zero kind or one past the table is
// unknown.
var fieldCount = [...]int{
	KindGenesis: 2, KindAdmit: 3, KindPerson: 2, KindCredential: 4, KindGrant: 2,
	KindUngrant: 2, KindRevokePerson: 2, KindRevokeCredential: 2, KindRevokeNode: 2,
	KindMinReader: 0, KindCheckpoint: 1, KindPolicy: 2, KindDelegate: 1, KindUndelegate: 1,
	KindEpoch: 1, KindInvite: 2, KindJoin: 5, KindRevokeInvite: 1, KindGuardians: 2, KindRehearsal: 2,
	KindQuorumSign: 3, KindQuorumCancel: 1, KindAuthenticators: 1, KindAttestation: 5,
	KindRekey: 1, KindRekeyProof: 2, KindHolders: 1, KindAction: 4, KindApprove: 3,
	KindLink: 3, KindSsoRules: 1, KindSuspend: 2, KindLift: 4,
}

// MaxNote caps the note an entry may carry, such as a revoke's reason. The log keeps it
// for good, so it says why in a few words and never names anyone.
const MaxNote = 200

// Text reports whether v is short free text a person typed, such as a note, a display name
// or a guardian's label: at most limit bytes of valid UTF-8 with no control characters.
func Text(v string, limit int) bool {
	if len(v) > limit || !utf8.ValidString(v) {
		return false
	}
	for _, r := range v {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

func knownKind(k byte) bool { return k != 0 && int(k) < len(fieldCount) }

var errCritical = errors.New("p2p: unknown critical entry kind")

// errStale is the refusal of an entry the log's minimum reader is above this node's reading
// of: the node authorizes nothing and appends nothing until it is upgraded.
var errStale = errors.New("p2p: the log needs a newer reader than this node")

// EntryV2 is a parsed entry: a view whose byte fields are subslices of Raw.
type EntryV2 struct {
	Raw     []byte
	Kind    byte
	Flags   byte
	Index   uint64
	Time    uint64 // unix seconds
	Expires uint64 // unix seconds, 0 never
	Arg     uint64
	Prev    []byte
	N       int
	F       [maxFields][]byte
	Signer  []byte // key type tag, then the key
	Sig     []byte
	body    []byte // what the signature covers
	wide    bool   // an older reader cannot parse it; see mldsaReader
	strong  uint8  // bit i: F[i] passed SigningKey, checked off the serial path; see keyMark
}

// Actor is the credential key of the person who asked for e, nil when e names none. Any
// kind may carry it in the field after its own.
func (e EntryV2) Actor() []byte { return e.extra(0) }

// Note is the few words e carries in the field after the actor, nil for none.
func (e EntryV2) Note() []byte { return e.extra(1) }

func (e EntryV2) extra(i int) []byte {
	if !knownKind(e.Kind) || e.N <= fieldCount[e.Kind]+i {
		return nil
	}
	return e.F[fieldCount[e.Kind]+i]
}

func keyLen(tag byte) int {
	switch tag {
	case KeyEd25519:
		return ed25519.PublicKeySize
	case KeyP256:
		return 65
	case KeyMLDSA65:
		return mldsa.MLDSA65PublicKeySize
	}
	return 0
}

// sigLenOf is the signature size of a key type, 0 for an unknown one.
func sigLenOf(tag byte) int {
	switch tag {
	case KeyEd25519, KeyP256:
		return sigLen
	case KeyMLDSA65:
		return mldsa.MLDSA65SignatureSize
	}
	return 0
}

// KnownSigLen reports whether n is the signature length of some key type, whatever the key:
// a shorter or longer signature (a DER one, say) is no signature at all.
func KnownSigLen(n int) bool { return n == sigLenOf(KeyP256) || n == sigLenOf(KeyMLDSA65) }

// validKey reports whether b is a type tag followed by a key of that type's size.
func validKey(b []byte) bool { return len(b) > 0 && keyLen(b[0]) == len(b)-1 }

// SigningKey is validKey for a key that will sign: an Ed25519 one must also be strong, a
// P-256 one a point on the curve, an ML-DSA-65 one an encoding this build takes.
func SigningKey(b []byte) bool {
	if !validKey(b) {
		return false
	}
	switch b[0] {
	case KeyEd25519:
		return strongKey(b[1:])
	case KeyP256:
		return P256Key(b) != nil
	}
	return MLDSAKey(b) != nil
}

// MLDSAKey is the ML-DSA-65 public key of a tagged key, nil for another type or a build
// that refuses ML-DSA (FIPS 140-3 v1.0 mode). Parsing allocates the key (3 KiB), the one
// allocation of an ML-DSA verify, small beside its 89µs.
func MLDSAKey(b []byte) *mldsa.PublicKey {
	if len(b) == 0 || b[0] != KeyMLDSA65 {
		return nil
	}
	pub, err := mldsa.NewPublicKey(mldsa.MLDSA65(), b[1:])
	if err != nil {
		return nil
	}
	return pub
}

// P256Key is the P-256 public key of a tagged key, nil for another type or a point off the
// curve.
func P256Key(b []byte) *ecdsa.PublicKey {
	if len(b) == 0 || b[0] != KeyP256 {
		return nil
	}
	pub, err := ecdsa.ParseUncompressedPublicKey(elliptic.P256(), b[1:])
	if err != nil {
		return nil
	}
	return pub
}

// keyAt is the field that applying an entry of kind k requires to be a signing key, or -1.
// Load's workers check it in parallel so the serial apply does not; a wrong answer only
// costs speed, because apply checks any field that is not marked.
func keyAt(k byte) int {
	switch k {
	case KindGenesis, KindDelegate:
		return 0
	case KindCredential:
		return 1
	case KindJoin:
		return 2
	}
	return -1
}

// keyMark is e's strong bits: the field keyAt names, when it is a signing key.
func (e EntryV2) keyMark() uint8 {
	if i := keyAt(e.Kind); i >= 0 && SigningKey(e.F[i]) {
		return 1 << i
	}
	return 0
}

// signingKey is SigningKey(e.F[i]), answered from the strong bits when they hold it.
func (e EntryV2) signingKey(i int) bool {
	return e.strong&(1<<i) != 0 || SigningKey(e.F[i])
}

// strongKey reports whether k, 32 bytes, is an Ed25519 public key that binds its holder: a
// curve point in its canonical encoding and not of small order. Go's ed25519.Verify accepts
// the small-order keys, which verify one signature over any message, so a set that names
// them lets anyone sign for it; a non-canonical twin of such a key passes the byte checks
// for distinctness.
func strongKey(k []byte) bool {
	p, err := new(edwards25519.Point).SetBytes(k)
	if err != nil || !bytes.Equal(p.Bytes(), k) {
		return false
	}
	return new(edwards25519.Point).MultByCofactor(p).Equal(edwards25519.NewIdentityPoint()) == 0
}

// ParseV2 reads one entry without copying: a short, long, trailing or reserved-bit input
// is refused. It does not check the signature.
func ParseV2(b []byte) (EntryV2, error) {
	var e EntryV2
	if len(b) < hdrLen+1+sigLen || len(b) > maxEntry {
		return e, fmt.Errorf("p2p: entry of %d bytes", len(b))
	}
	if b[0] != 2 {
		return e, fmt.Errorf("p2p: entry version %d", b[0])
	}
	if b[2]&^FlagNonCritical != 0 {
		return e, errors.New("p2p: reserved entry flags")
	}
	e.Raw, e.Kind, e.Flags = b, b[1], b[2]
	e.Index = binary.BigEndian.Uint64(b[3:])
	e.Time = binary.BigEndian.Uint64(b[11:])
	e.Expires = binary.BigEndian.Uint64(b[19:])
	e.Arg = binary.BigEndian.Uint64(b[27:])
	e.Prev = b[35:67:67]
	if e.N = int(b[67]); e.N > maxFields {
		return e, errors.New("p2p: too many fields")
	}
	p := hdrLen
	for i := 0; i < e.N; i++ {
		if p+2 > len(b) {
			return e, errors.New("p2p: truncated field")
		}
		n := int(binary.BigEndian.Uint16(b[p:]))
		p += 2
		if n > maxField || p+n > len(b) {
			return e, errors.New("p2p: bad field length")
		}
		e.wide = e.wide || n > maxFieldV2
		e.F[i] = b[p : p+n : p+n]
		p += n
	}
	if p >= len(b) {
		return e, errors.New("p2p: no signer")
	}
	kl, sl := keyLen(b[p]), sigLenOf(b[p])
	if kl == 0 || p+1+kl+sl != len(b) {
		return e, errors.New("p2p: bad signer or trailing bytes")
	}
	e.wide = e.wide || b[p] == KeyMLDSA65
	e.Signer = b[p : p+1+kl : p+1+kl]
	e.Sig = b[len(b)-sl:]
	e.body = b[:len(b)-sl]
	return e, nil
}

// domainV2 digests what a signature covers. One is not safe for concurrent use.
type domainV2 struct {
	h      hash.Hash
	prefix []byte
	sum    [sha256.Size]byte
}

func newDomainV2(network string) *domainV2 {
	return &domainV2{h: sha256.New(), prefix: []byte(signContextV2 + network + "\x00")}
}

func (d *domainV2) digest(body []byte) []byte {
	d.h.Reset()
	d.h.Write(d.prefix)
	d.h.Write(body)
	return d.h.Sum(d.sum[:0])
}

// p256HalfN bounds s: of a P-256 signature's two forms, (r, s) and (r, n-s), only the low
// one is valid, so every entry has exactly one encoding and a re-signed twin cannot fork.
var p256HalfN = new(big.Int).Rsh(elliptic.P256().Params().N, 1)

// verify checks e's signature against its own signer key. A P-256 one must be low-s.
func (d *domainV2) verify(e EntryV2) error {
	highS := e.Signer[0] == KeyP256 && new(big.Int).SetBytes(e.Sig[32:]).Cmp(p256HalfN) > 0
	if highS || !VerifyKey(e.Signer, d.digest(e.body), e.Sig) {
		return errors.New("p2p: the signature does not match")
	}
	return nil
}

// VerifyKey checks a signature over digest against a key with its type tag (KeyV2's form):
// ed25519 signs digest itself, P-256 signs it as r || s, either form of s, ML-DSA-65 signs
// digest as the message with an empty context. The log and the device-key sign-in share it.
func VerifyKey(key, digest, sig []byte) bool {
	if !validKey(key) || len(sig) != sigLenOf(key[0]) {
		return false
	}
	switch key[0] {
	case KeyEd25519:
		return ed25519.Verify(key[1:], digest, sig)
	case KeyP256:
		pub := P256Key(key)
		return pub != nil && ecdsa.Verify(pub, digest, new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:]))
	case KeyMLDSA65:
		pub := MLDSAKey(key)
		return pub != nil && mldsa.Verify(pub, digest, sig, nil) == nil
	}
	return false
}

// Draft is what a caller chooses in an entry; the log sets index, prev and the signer.
type Draft struct {
	Kind    byte
	Flags   byte
	Time    uint64 // 0 is now
	Expires uint64
	Arg     uint64
	F       [][]byte
}

// TagEd25519 is a raw Ed25519 public key with its type tag, the form the log keeps it in.
func TagEd25519(pub []byte) []byte { return append([]byte{KeyEd25519}, pub...) }

// KeyV2 is a signer's public key with its type tag: 1 for ed25519, 2 for ECDSA on P-256, 3
// for ML-DSA-65.
func KeyV2(k crypto.Signer) ([]byte, error) {
	switch pub := k.Public().(type) {
	case ed25519.PublicKey:
		return TagEd25519(pub), nil
	case *ecdsa.PublicKey:
		if pub.Curve == elliptic.P256() {
			b, err := pub.Bytes()
			return append([]byte{KeyP256}, b...), err
		}
	case *mldsa.PublicKey:
		if pub.Parameters() == mldsa.MLDSA65() {
			return append([]byte{KeyMLDSA65}, pub.Bytes()...), nil
		}
	}
	return nil, errors.New("p2p: the signer is not ed25519, P-256 or ML-DSA-65")
}

// sign signs digest dg with k, of key type t, through crypto.Signer alone, so a key the
// process never holds (the Secure Enclave, a TPM, a PKCS #11 token) signs as a key in
// memory does: ed25519 and ML-DSA-65 sign dg as the message, P-256 returns ASN.1 DER that
// becomes the entry's r||s with the low s.
func sign(k crypto.Signer, t byte, dg []byte) ([]byte, error) {
	if t != KeyP256 {
		sig, err := k.Sign(rand.Reader, dg, crypto.Hash(0))
		if err == nil && len(sig) != sigLenOf(t) {
			err = fmt.Errorf("p2p: the signer returned %d signature bytes", len(sig))
		}
		return sig, err
	}
	der, err := k.Sign(rand.Reader, dg, crypto.SHA256)
	if err != nil {
		return nil, err
	}
	var rs struct{ R, S *big.Int }
	if rest, err := asn1.Unmarshal(der, &rs); err != nil || len(rest) > 0 || rs.R.Sign() <= 0 || rs.S.Sign() <= 0 {
		return nil, errors.New("p2p: the P-256 signer returned no ASN.1 signature")
	}
	n := elliptic.P256().Params().N
	if rs.R.Cmp(n) >= 0 || rs.S.Cmp(n) >= 0 {
		return nil, errors.New("p2p: the P-256 signer returned no ASN.1 signature")
	}
	if rs.S.Cmp(p256HalfN) > 0 {
		rs.S.Sub(n, rs.S)
	}
	sig := make([]byte, sigLen)
	rs.R.FillBytes(sig[:32])
	rs.S.FillBytes(sig[32:])
	return sig, nil
}

// SignDomain signs msg under a domain prefix: k signs SHA-256(domain || msg) the way
// VerifyKey checks it (ed25519 and ML-DSA-65 sign the digest as the message, P-256 answers
// r || s with the low s). Every signature outside the log that a node key makes goes
// through here, each with a domain of its own, so one cannot pass for another.
func SignDomain(k crypto.Signer, domain string, msg []byte) ([]byte, error) {
	key, err := KeyV2(k)
	if err != nil {
		return nil, err
	}
	dg := DomainDigest(domain, msg)
	return sign(k, key[0], dg[:])
}

// VerifyDomain checks a SignDomain signature against key in KeyV2's form.
func VerifyDomain(key []byte, domain string, msg, sig []byte) bool {
	dg := DomainDigest(domain, msg)
	return VerifyKey(key, dg[:], sig)
}

// DomainDigest is what SignDomain signs: SHA-256 of domain followed by msg.
func DomainDigest(domain string, msg []byte) [sha256.Size]byte {
	h := sha256.New()
	h.Write([]byte(domain))
	h.Write(msg)
	return [sha256.Size]byte(h.Sum(nil))
}

// body encodes d as entry index after prev, up to and with the signer's key: what the
// signature covers.
func (d *domainV2) body(signer []byte, index uint64, prev [32]byte, dr Draft) ([]byte, error) {
	if len(dr.F) > maxFields {
		return nil, errors.New("p2p: too many fields")
	}
	n := hdrLen + 1 + len(signer) + sigLenOf(signer[0])
	for _, f := range dr.F {
		if len(f) > maxField {
			return nil, errors.New("p2p: a field is too long")
		}
		n += 2 + len(f)
	}
	b := make([]byte, hdrLen, n)
	b[0], b[1], b[2] = 2, dr.Kind, dr.Flags
	binary.BigEndian.PutUint64(b[3:], index)
	binary.BigEndian.PutUint64(b[11:], dr.Time)
	binary.BigEndian.PutUint64(b[19:], dr.Expires)
	binary.BigEndian.PutUint64(b[27:], dr.Arg)
	copy(b[35:], prev[:])
	b[67] = byte(len(dr.F))
	for _, f := range dr.F {
		b = binary.BigEndian.AppendUint16(b, uint16(len(f)))
		b = append(b, f...)
	}
	return append(b, signer...), nil
}

// seal encodes d as entry index after prev, signed by k.
func (d *domainV2) seal(k crypto.Signer, index uint64, prev [32]byte, dr Draft) ([]byte, error) {
	signer, err := KeyV2(k)
	if err != nil {
		return nil, err
	}
	b, err := d.body(signer, index, prev, dr)
	if err != nil {
		return nil, err
	}
	sig, err := sign(k, signer[0], d.digest(b))
	if err != nil {
		return nil, err
	}
	b = append(b, sig...)
	return b, nil
}
